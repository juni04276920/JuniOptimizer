//go:build windows

package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// StartupEntry is one auto-start item. Kind: 0 HKCU Run, 1 HKLM Run, 2 HKLM WOW6432 Run,
// 3 user Startup folder, 4 common Startup folder. Impact: 0 low, 1 medium, 2 high (heuristic).
type StartupEntry struct {
	Name, Cmd, Where string
	Enabled          bool
	Kind             int
	Note             string
	Impact           int
	stRoot           string // HKCU / HKLM holding the StartupApproved value
	stSub            string // Run / Run32 / StartupFolder
	stVal            string // value name inside StartupApproved
}

const stApprovedKey = `SOFTWARE\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\`

var (
	stAdvapi   = windows.NewLazySystemDLL("advapi32.dll")
	stEnumProc = stAdvapi.NewProc("RegEnumValueW")
)

// stKnown maps lower-case name/command fragments to a Korean hint and an impact level. First match wins, so specific keys go first.
var stKnown = []struct {
	key    string
	note   string
	impact int
}{
	{"securityhealth", "Windows 보안 알림 아이콘 — 끄지 않는 것을 권장", 0},
	{"onedrive", "OneDrive 파일 동기화 — 안 쓰면 꺼도 됨", 1},
	{"msteams", "Microsoft Teams 자동 실행 — 안 쓰면 꺼도 됨", 2},
	{"teams", "Microsoft Teams 자동 실행 — 안 쓰면 꺼도 됨", 2},
	{"discord", "Discord 자동 실행 — 필요할 때 직접 켜도 됨", 2},
	{"steam", "Steam 자동 실행 — 꺼도 게임 실행 시 자동으로 켜짐", 2},
	{"spotify", "Spotify 자동 실행 — 안 쓰면 꺼도 됨", 1},
	{"riotclient", "Riot Client 자동 실행 — 꺼도 게임 실행 시 켜짐", 1},
	{"riot client", "Riot Client 자동 실행 — 꺼도 게임 실행 시 켜짐", 1},
	{"creative cloud", "Adobe Creative Cloud 백그라운드 — 꺼도 됨", 2},
	{"ccxprocess", "Adobe Creative Cloud 백그라운드 — 꺼도 됨", 2},
	{"adobe", "Adobe 백그라운드 구성 요소 — 꺼도 됨", 1},
	{"acrotray", "Adobe Acrobat 보조 프로그램 — 꺼도 됨", 0},
	{"googleupdate", "Google 업데이트 — 꺼도 큰 문제 없음", 0},
	{"google update", "Google 업데이트 — 꺼도 큰 문제 없음", 0},
	{"googlechromeautolaunch", "Chrome 백그라운드 실행 — 꺼도 됨", 1},
	{"microsoftedgeautolaunch", "Edge 시작 부스트 — 꺼도 됨", 1},
	{"msedge", "Edge 시작 부스트 — 꺼도 됨", 1},
	{"kakaotalk", "카카오톡 자동 실행 — 필요할 때 직접 켜도 됨", 1},
	{"kakao", "카카오 프로그램 자동 실행 — 필요할 때 직접 켜도 됨", 1},
	{"whale", "네이버 웨일 백그라운드 — 꺼도 됨", 1},
	{"naver", "네이버 프로그램 자동 실행 — 꺼도 됨", 1},
	{"epicgames", "Epic Games Launcher 자동 실행 — 꺼도 됨", 1},
	{"battle.net", "Battle.net 자동 실행 — 꺼도 게임 실행 시 켜짐", 1},
	{"eadesktop", "EA 앱 자동 실행 — 꺼도 됨", 1},
	{"origin", "Origin 자동 실행 — 꺼도 됨", 1},
	{"ubisoft", "Ubisoft Connect 자동 실행 — 꺼도 됨", 1},
	{"galaxyclient", "GOG Galaxy 자동 실행 — 꺼도 됨", 1},
	{"overwolf", "Overwolf 자동 실행 — 안 쓰면 꺼도 됨", 2},
	{"wallpaper", "Wallpaper Engine — 켜 두면 CPU/GPU를 사용함", 2},
	{"docker", "Docker Desktop 자동 실행 — 개발용이 아니면 꺼도 됨", 2},
	{"zoom", "Zoom 자동 실행 — 꺼도 됨", 1},
	{"slack", "Slack 자동 실행 — 꺼도 됨", 1},
	{"skype", "Skype 자동 실행 — 안 쓰면 꺼도 됨", 1},
	{"dropbox", "Dropbox 동기화 — 안 쓰면 꺼도 됨", 1},
	{"itunes", "iTunes 보조 프로그램 — 꺼도 됨", 1},
	{"teamviewer", "TeamViewer 자동 실행 — 원격 지원이 필요 없으면 꺼도 됨", 1},
	{"lghub", "Logitech G HUB — 마우스/키보드 설정이 필요하면 유지", 1},
	{"logitech", "Logitech 장치 소프트웨어 — 단축키를 쓰면 유지", 1},
	{"synapse", "Razer Synapse — 장치 설정이 필요하면 유지", 1},
	{"icue", "Corsair iCUE — 조명/장치 설정이 필요하면 유지", 1},
	{"afterburner", "MSI Afterburner — 오버클럭/팬 설정을 쓰면 유지", 0},
	{"rtss", "RivaTuner 오버레이 — FPS 표시를 쓰면 유지", 0},
	{"geforce", "GeForce Experience — 안 쓰면 꺼도 됨", 1},
	{"nvbackend", "GeForce Experience 업데이트 — 안 쓰면 꺼도 됨", 1},
	{"nvidia", "NVIDIA 구성 요소 — 보통 유지", 0},
	{"radeon", "AMD Radeon 소프트웨어 — 보통 유지", 1},
	{"realtek", "오디오 관리자 — 보통 유지", 0},
	{"rtkaud", "오디오 관리자 — 보통 유지", 0},
	{"igfx", "Intel 그래픽 구성 요소 — 보통 유지", 0},
	{"ctfmon", "입력 도구(한글 입력) — 유지 권장", 0},
	{"jusched", "Java 업데이트 — 꺼도 됨", 0},
	{"v3", "안랩 V3 — 보안 프로그램, 유지 권장", 1},
	{"alyac", "알약 — 보안 프로그램, 유지 권장", 1},
	{"utorrent", "토렌트 프로그램 자동 실행 — 꺼도 됨", 1},
	{"qbittorrent", "토렌트 프로그램 자동 실행 — 꺼도 됨", 1},
}

// stClassify returns a hint and an impact guess for an entry.
func stClassify(name, cmd string) (string, int) {
	ln, lc := strings.ToLower(name), strings.ToLower(cmd)
	for _, k := range stKnown {
		if strings.Contains(ln, k.key) {
			return k.note, k.impact
		}
	}
	for _, k := range stKnown {
		if strings.Contains(lc, k.key) {
			return k.note, k.impact
		}
	}
	switch {
	case strings.Contains(lc, `\windows\system32\`) || strings.Contains(lc, `\windows\syswow64\`) || strings.Contains(lc, `\windows defender\`) || strings.Contains(lc, `\windowsapps\`):
		return "", 0
	case strings.Contains(ln, "update") || strings.Contains(ln, "updater"):
		return "", 0
	case strings.Contains(ln, "launcher") || strings.Contains(ln, "cloud") || strings.Contains(ln, "sync") || strings.Contains(ln, "agent"):
		return "", 2
	}
	return "", 1
}

// stApproved reads the Task-Manager enable state (missing or even first byte = enabled).
func stApproved(root, sub, name string) bool {
	_, d, ok := regRead(root, stApprovedKey+sub, name)
	return !ok || len(d) == 0 || d[0]&1 == 0
}

func stValueNames(root, path string) []string {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil
	}
	var h windows.Handle
	if windows.RegOpenKeyEx(rootH(root), p, 0, windows.KEY_QUERY_VALUE|windows.KEY_WOW64_64KEY, &h) != nil {
		return nil
	}
	defer windows.RegCloseKey(h)
	var out []string
	buf := make([]uint16, 16384)
	for i := 0; i < 4096; i++ {
		n := uint32(len(buf))
		r, _, _ := stEnumProc.Call(uintptr(h), uintptr(i), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)), 0, 0, 0, 0)
		if r == 259 { // ERROR_NO_MORE_ITEMS
			break
		}
		if r != 0 {
			continue
		}
		if n > 0 {
			out = append(out, windows.UTF16ToString(buf[:n]))
		}
	}
	return out
}

func listStartup() (r []*StartupEntry) {
	defer func() {
		if recover() != nil && r == nil {
			r = []*StartupEntry{}
		}
	}()
	const runKey = `SOFTWARE\Microsoft\Windows\CurrentVersion\Run`
	for _, x := range []struct {
		root, key, sub, where string
		kind                  int
	}{
		{"HKCU", runKey, "Run", "레지스트리 (현재 사용자)", 0},
		{"HKLM", runKey, "Run", "레지스트리 (모든 사용자)", 1},
		{"HKLM", `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Run`, "Run32", "레지스트리 (모든 사용자, 32비트)", 2},
	} {
		for _, n := range stValueNames(x.root, x.key) {
			e := &StartupEntry{Name: n, Cmd: regStr(x.root, x.key, n), Where: x.where, Kind: x.kind, stRoot: x.root, stSub: x.sub, stVal: n}
			e.Enabled = stApproved(x.root, x.sub, n)
			e.Note, e.Impact = stClassify(n, e.Cmd)
			r = append(r, e)
		}
	}
	pd := os.Getenv("ProgramData")
	for i, x := range []struct{ dir, root, where string }{
		{filepath.Join(os.Getenv("APPDATA"), `Microsoft\Windows\Start Menu\Programs\Startup`), "HKCU", "시작 폴더 (현재 사용자)"},
		{filepath.Join(pd, `Microsoft\Windows\Start Menu\Programs\StartUp`), "HKLM", "시작 폴더 (모든 사용자)"},
	} {
		if (i == 0 && os.Getenv("APPDATA") == "") || (i == 1 && pd == "") {
			continue
		}
		ents, _ := os.ReadDir(x.dir)
		for _, f := range ents {
			if f.IsDir() || strings.EqualFold(f.Name(), "desktop.ini") {
				continue
			}
			full := filepath.Join(x.dir, f.Name())
			disp := strings.TrimSuffix(f.Name(), filepath.Ext(f.Name()))
			if disp == "" {
				disp = f.Name()
			}
			e := &StartupEntry{Name: disp, Cmd: full, Where: x.where, Kind: 3 + i, stRoot: x.root, stSub: "StartupFolder", stVal: f.Name()}
			e.Enabled = stApproved(x.root, "StartupFolder", f.Name())
			e.Note, e.Impact = stClassify(disp, full)
			r = append(r, e)
		}
	}
	sort.SliceStable(r, func(i, j int) bool {
		a, b := strings.ToLower(r[i].Name), strings.ToLower(r[j].Name)
		if a != b {
			return a < b
		}
		return r[i].Kind < r[j].Kind
	})
	return r
}

// setStartup flips the Task-Manager switch (StartupApproved). Nothing is deleted, so it is fully reversible.
func setStartup(e *StartupEntry, on bool) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("시작 프로그램 설정 중 오류: %v", r)
		}
	}()
	if e == nil || e.stRoot == "" || e.stVal == "" {
		return fmt.Errorf("시작 프로그램 항목 정보가 올바르지 않습니다")
	}
	b := make([]byte, 12)
	if on {
		b[0] = 0x02
	} else {
		b[0] = 0x03
		ft := windows.NsecToFiletime(time.Now().UnixNano())
		binary.LittleEndian.PutUint32(b[4:], ft.LowDateTime)
		binary.LittleEndian.PutUint32(b[8:], ft.HighDateTime)
	}
	if err = regWrite(e.stRoot, stApprovedKey+e.stSub, e.stVal, regBinary, b); err != nil {
		return fmt.Errorf("시작 프로그램 설정을 저장하지 못했습니다 (관리자 권한 필요): %v", err)
	}
	if stApproved(e.stRoot, e.stSub, e.stVal) != on {
		return fmt.Errorf("시작 프로그램 설정이 반영되지 않았습니다")
	}
	e.Enabled = on
	return nil
}
