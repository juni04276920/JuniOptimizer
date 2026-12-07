//go:build windows

package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"valotune/internal/lic"
)

// LicState is the current license status shown in the UI.
type LicState struct {
	OK   bool
	Plan string // lic.PlanBasic / lic.PlanPremium
	Msg  string
	Chip string
}

func (l LicState) Premium() bool { return l.OK && l.Plan == lic.PlanPremium }

const licReg = `SOFTWARE\JuniOptimizer`
const graceDays = 7

var (
	k32     = windows.NewLazySystemDLL("kernel32.dll")
	pGAlloc = k32.NewProc("GlobalAlloc")
	pGLock  = k32.NewProc("GlobalLock")
	pGUnlk  = k32.NewProc("GlobalUnlock")
	pOpenCB = user32.NewProc("OpenClipboard")
	pCloseC = user32.NewProc("CloseClipboard")
	pGetCB  = user32.NewProc("GetClipboardData")
	pSetCB  = user32.NewProc("SetClipboardData")
	pEmptyC = user32.NewProc("EmptyClipboard")
)

// urlBlob is patched by `JuniKeyServer patch` with the license server address.
var urlBlob = [lic.BlobSize]byte{'J', 'U', 'N', 'I', '-', 'U', 'R', 'L', '-', 'B', 'L', 'O', 'B', ':'}

func serverURL() string {
	b := urlBlob[len(lic.BlobMagic):]
	if i := bytes.IndexByte(b, 0); i >= 0 {
		b = b[:i]
	}
	if u := strings.TrimSpace(string(b)); u != "" {
		return strings.TrimRight(u, "/")
	}
	if exe, err := os.Executable(); err == nil {
		if d, err := os.ReadFile(filepath.Join(filepath.Dir(exe), "server.txt")); err == nil {
			return strings.TrimRight(strings.TrimSpace(string(d)), "/")
		}
	}
	return ""
}

// pubBlob is patched by `JuniKeyServer patch` with the server's public key (hex). Empty = use the compiled-in pubKeyHex.
var pubBlob = [lic.BlobSize]byte{'J', 'U', 'N', 'I', '-', 'P', 'U', 'B', '-', 'B', 'L', 'O', 'B', ':'}

func pubHexActive() string {
	b := pubBlob[len(lic.PubMagic):]
	if i := bytes.IndexByte(b, 0); i >= 0 {
		b = b[:i]
	}
	if h := strings.TrimSpace(string(b)); len(h) == 64 {
		if _, err := hex.DecodeString(h); err == nil {
			return strings.ToLower(h)
		}
	}
	return pubKeyHex
}

func pubFP() string { return pubHexActive()[:8] }

func pubKey() ed25519.PublicKey {
	b, _ := hex.DecodeString(pubHexActive())
	return ed25519.PublicKey(b)
}

func h8(s string) string {
	h := sha256.Sum256([]byte("juni-hw-v2|" + s))
	return hex.EncodeToString(h[:8])
}

// hwParts: [MachineGuid, system volume serial, CPU+board model, BIOS/system info]
func hwParts() []string {
	var vs uint32
	root, _ := windows.UTF16PtrFromString(os.Getenv("SystemDrive") + `\`)
	windows.GetVolumeInformation(root, nil, 0, &vs, nil, nil, nil, 0)
	bios := `HARDWARE\DESCRIPTION\System\BIOS`
	return []string{
		h8("g|" + regStr("HKLM", `SOFTWARE\Microsoft\Cryptography`, "MachineGuid")),
		h8("v|" + strconv.FormatUint(uint64(vs), 16)),
		h8("c|" + regStr("HKLM", `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, "ProcessorNameString") + regStr("HKLM", bios, "BaseBoardManufacturer") + regStr("HKLM", bios, "BaseBoardProduct")),
		h8("b|" + regStr("HKLM", bios, "BIOSVendor") + regStr("HKLM", bios, "BIOSVersion") + regStr("HKLM", bios, "SystemManufacturer") + regStr("HKLM", bios, "SystemProductName")),
	}
}

func hwidText() string { return lic.DevID(hwParts()) }

func readSeen() int64 {
	var n int64
	fmt.Sscan(regStr("HKLM", licReg, "Seen"), &n)
	if b, err := os.ReadFile(filepath.Join(dataDir(), ".seen")); err == nil {
		var m int64
		fmt.Sscan(string(b), &m)
		n = max(n, m)
	}
	return n
}

func writeSeen(n int64) {
	s := strconv.FormatInt(n, 10)
	regWrite("HKLM", licReg, "Seen", regSZ, u16le(s))
	os.MkdirAll(dataDir(), 0o755)
	os.WriteFile(filepath.Join(dataDir(), ".seen"), []byte(s), 0o644)
}

func loadKey() (key, tok string) {
	key, tok = regStr("HKLM", licReg, "Key"), regStr("HKLM", licReg, "Token")
	if key == "" {
		if b, err := os.ReadFile(filepath.Join(dataDir(), "license.dat")); err == nil {
			p := strings.SplitN(string(b), "\n", 2)
			key = strings.TrimSpace(p[0])
			if len(p) > 1 {
				tok = strings.TrimSpace(p[1])
			}
		}
	}
	return
}

func saveKey(key, tok string) {
	regWrite("HKLM", licReg, "Key", regSZ, u16le(key))
	regWrite("HKLM", licReg, "Token", regSZ, u16le(tok))
	os.MkdirAll(dataDir(), 0o755)
	os.WriteFile(filepath.Join(dataDir(), "license.dat"), []byte(key+"\n"+tok), 0o644)
}

func clearKey() {
	regDel("HKLM", licReg, "Key")
	regDel("HKLM", licReg, "Token")
	os.Remove(filepath.Join(dataDir(), "license.dat"))
}

func planName(p string) string {
	if p == lic.PlanPremium {
		return "프리미엄"
	}
	return "기본"
}

func okState(p lic.Payload, note string) LicState {
	return LicState{OK: true, Plan: p.Plan, Chip: planName(p.Plan) + " 플랜", Msg: note}
}

func noLic(msg string) LicState { return LicState{Chip: "미인증", Msg: msg} }

// evalCached validates the stored server-signed token offline (no network).
func evalCached() LicState {
	key, tok := loadKey()
	if key == "" {
		return noLic("라이선스 키를 입력해 주세요")
	}
	var r lic.Response
	if json.Unmarshal([]byte(tok), &r) != nil {
		return noLic("서버 확인이 필요합니다")
	}
	p, err := lic.Verify(pubKey(), r)
	if err != nil || !p.OK || p.KeyHash != lic.KeyHash(key) || p.Dev != lic.DevID(hwParts()) {
		return noLic("서버 확인이 필요합니다")
	}
	now := time.Now().Unix()
	if seen := readSeen(); now+3600 < seen || p.TS > now+86400 {
		return noLic("시스템 시계가 변경되었습니다 — 인터넷에 연결해 확인하세요")
	}
	if now-p.TS > graceDays*86400 {
		return noLic("오프라인 유효 기간이 지났습니다 — 인터넷에 연결해 주세요")
	}
	writeSeen(max(now, readSeen()))
	return okState(p, "라이선스 확인됨")
}

// connErr: 네트워크/서버 일시 오류 (재시도 대상). 서명 불일치 같은 영구 오류와 구분한다.
type connErr struct{ msg string }

func (e connErr) Error() string { return e.msg }

func callServer(key string) (lic.Payload, string, error) {
	var zero lic.Payload
	url := serverURL()
	if url == "" {
		return zero, "", connErr{"서버 주소가 설정되지 않았습니다 (exe 옆 server.txt 또는 patch 필요)"}
	}
	host, _ := os.Hostname()
	req := lic.Request{Key: key, Parts: hwParts(), Nonce: lic.NewNonce(), Host: host, Ver: "2"}
	b, _ := json.Marshal(req)
	cl := &http.Client{Timeout: 10 * time.Second}
	resp, err := cl.Post(url+"/api/v1/check", "application/json", bytes.NewReader(b))
	if err != nil {
		return zero, "", connErr{"서버에 연결할 수 없습니다"}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
	if resp.StatusCode != 200 {
		return zero, "", connErr{fmt.Sprintf("서버 응답 오류 (%d)", resp.StatusCode)}
	}
	var r lic.Response
	if json.Unmarshal(body, &r) != nil {
		return zero, "", connErr{"서버 응답 형식 오류"}
	}
	p, err := lic.Verify(pubKey(), r)
	if err != nil {
		return zero, "", fmt.Errorf("서버 서명이 이 프로그램과 맞지 않습니다 (프로그램 공개키 %s) — 서버의 server_private.key 와 exe 가 짝이 아닙니다. 관리자에게 문의하세요", pubFP())
	}
	if p.Nonce != req.Nonce || p.KeyHash != lic.KeyHash(key) {
		return zero, "", fmt.Errorf("서버 응답이 요청과 일치하지 않습니다 (중간 프록시/캐시 확인)")
	}
	return p, string(body), nil
}

// refreshLicense contacts the server (blocking). Definitive denials wipe the cached key.
func refreshLicense(key string) LicState {
	st, _ := refreshLicense2(key)
	return st
}

// refreshLicense2: (상태, 네트워크 오류 여부)
func refreshLicense2(key string) (LicState, bool) {
	p, tok, err := callServer(key)
	if err != nil {
		if st := evalCached(); st.OK {
			return st, true
		}
		_, isConn := err.(connErr)
		return noLic(err.Error()), isConn
	}
	return refreshWith(key, p, tok), false
}

func refreshWith(key string, p lic.Payload, tok string) LicState {
	if p.OK {
		saveKey(key, tok)
		writeSeen(max(time.Now().Unix(), readSeen()))
		return okState(p, "서버 인증 완료")
	}
	switch p.Code {
	case lic.CodeLocked:
		return noLic("이 키는 다른 PC에 등록되어 있습니다 (하드락). 관리자에게 하드락 해제를 요청하세요")
	case lic.CodeInvalid:
		clearKey()
		return noLic("유효하지 않거나 삭제된 키입니다")
	}
	return noLic("인증 실패")
}

func checkLicense() LicState {
	key, _ := loadKey()
	if key == "" {
		return noLic("라이선스 키를 입력해 주세요")
	}
	var st LicState
	for i := 0; i < 3; i++ { // 일시적인 네트워크 오류는 재시도 (키는 지우지 않음)
		var netErr bool
		st, netErr = refreshLicense2(key)
		if st.OK || !netErr {
			return st
		}
		time.Sleep(2 * time.Second)
	}
	return st
}

// activate validates a pasted key against the server.
func activate(text string) LicState {
	key, ok := lic.NormalizeKey(strings.TrimSpace(text))
	if !ok {
		return noLic("키 형식이 올바르지 않습니다 (XXXXX-XXXXX-XXXXX-XXXXX-XXXXX) — 키를 복사한 뒤 눌러 주세요")
	}
	return refreshLicense(key)
}

func clipGet() string {
	if r, _, _ := pOpenCB.Call(0); r == 0 {
		return ""
	}
	defer pCloseC.Call()
	h, _, _ := pGetCB.Call(13)
	if h == 0 {
		return ""
	}
	p, _, _ := pGLock.Call(h)
	if p == 0 {
		return ""
	}
	defer pGUnlk.Call(h)
	var u []uint16
	for i := 0; i < 4096; i++ {
		c := *(*uint16)(ptrFrom(p + uintptr(i*2)))
		if c == 0 {
			break
		}
		u = append(u, c)
	}
	return windows.UTF16ToString(u)
}

func clipSet(s string) {
	u, _ := windows.UTF16FromString(s)
	if r, _, _ := pOpenCB.Call(0); r == 0 {
		return
	}
	defer pCloseC.Call()
	h, _, _ := pGAlloc.Call(2, uintptr(len(u)*2))
	if h == 0 {
		return
	}
	p, _, _ := pGLock.Call(h)
	if p == 0 {
		return
	}
	copy(unsafe.Slice((*uint16)(ptrFrom(p)), len(u)), u)
	pGUnlk.Call(h)
	pEmptyC.Call()
	pSetCB.Call(13, h)
}
