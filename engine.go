//go:build windows

package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	advapi32        = windows.NewLazySystemDLL("advapi32.dll")
	pRegSetValueEx  = advapi32.NewProc("RegSetValueExW")
	pRegDeleteValue = advapi32.NewProc("RegDeleteValueW")
	pRegCreateKeyEx = advapi32.NewProc("RegCreateKeyExW")
	ntdll           = windows.NewLazySystemDLL("ntdll.dll")
	pNtSetSysInfo   = ntdll.NewProc("NtSetSystemInformation")
	guidRx          = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)
)

const (
	regSZ     = 1
	regBinary = 3
	regDWord  = 4
)

func dataDir() string {
	d := os.Getenv("ProgramData")
	if d == "" {
		d = `C:\ProgramData`
	}
	return filepath.Join(d, "JuniOptimizer")
}

func rootH(r string) windows.Handle {
	if strings.EqualFold(r, "HKCU") {
		return windows.Handle(windows.HKEY_CURRENT_USER)
	}
	return windows.Handle(windows.HKEY_LOCAL_MACHINE)
}

func splitRoot(k string) (string, string) {
	i := strings.IndexByte(k, '\\')
	if i < 0 {
		return k, ""
	}
	return k[:i], k[i+1:]
}

func regRead(root, path, name string) (typ uint32, data []byte, found bool) {
	p, _ := windows.UTF16PtrFromString(path)
	var h windows.Handle
	if windows.RegOpenKeyEx(rootH(root), p, 0, windows.KEY_QUERY_VALUE|windows.KEY_WOW64_64KEY, &h) != nil {
		return
	}
	defer windows.RegCloseKey(h)
	n, _ := windows.UTF16PtrFromString(name)
	var sz uint32
	if windows.RegQueryValueEx(h, n, nil, &typ, nil, &sz) != nil {
		return
	}
	buf := make([]byte, sz+4)
	sz2 := uint32(len(buf))
	if windows.RegQueryValueEx(h, n, nil, &typ, &buf[0], &sz2) != nil {
		return
	}
	return typ, buf[:sz2], true
}

func regWrite(root, path, name string, typ uint32, data []byte) error {
	p, _ := windows.UTF16PtrFromString(path)
	var h uintptr
	r, _, _ := pRegCreateKeyEx.Call(uintptr(rootH(root)), uintptr(unsafe.Pointer(p)), 0, 0, 0,
		uintptr(windows.KEY_SET_VALUE|windows.KEY_CREATE_SUB_KEY|windows.KEY_WOW64_64KEY), 0, uintptr(unsafe.Pointer(&h)), 0)
	if r != 0 {
		return syscall.Errno(r)
	}
	defer windows.RegCloseKey(windows.Handle(h))
	n, _ := windows.UTF16PtrFromString(name)
	var dp uintptr
	if len(data) > 0 {
		dp = uintptr(unsafe.Pointer(&data[0]))
	}
	r, _, _ = pRegSetValueEx.Call(h, uintptr(unsafe.Pointer(n)), 0, uintptr(typ), dp, uintptr(len(data)))
	if r != 0 {
		return syscall.Errno(r)
	}
	return nil
}

func regDel(root, path, name string) error {
	p, _ := windows.UTF16PtrFromString(path)
	var h windows.Handle
	if e := windows.RegOpenKeyEx(rootH(root), p, 0, windows.KEY_SET_VALUE|windows.KEY_WOW64_64KEY, &h); e != nil {
		return nil
	}
	defer windows.RegCloseKey(h)
	n, _ := windows.UTF16PtrFromString(name)
	r, _, _ := pRegDeleteValue.Call(uintptr(h), uintptr(unsafe.Pointer(n)))
	if r != 0 && r != 2 {
		return syscall.Errno(r)
	}
	return nil
}

func regSubkeys(root, path string) []string {
	p, _ := windows.UTF16PtrFromString(path)
	var h windows.Handle
	if windows.RegOpenKeyEx(rootH(root), p, 0, windows.KEY_ENUMERATE_SUB_KEYS|windows.KEY_WOW64_64KEY, &h) != nil {
		return nil
	}
	defer windows.RegCloseKey(h)
	var out []string
	for i := uint32(0); ; i++ {
		buf := make([]uint16, 256)
		n := uint32(len(buf))
		if windows.RegEnumKeyEx(h, i, &buf[0], &n, nil, nil, nil, nil) != nil {
			break
		}
		out = append(out, windows.UTF16ToString(buf[:n]))
	}
	return out
}

func regStr(root, path, name string) string {
	t, d, ok := regRead(root, path, name)
	if !ok || (t != regSZ && t != 2) || len(d) < 2 {
		return ""
	}
	u := make([]uint16, len(d)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(d[i*2:])
	}
	return strings.TrimRight(windows.UTF16ToString(u), "\x00")
}

func u16le(s string) []byte {
	u := utf16.Encode([]rune(s + "\x00"))
	b := make([]byte, len(u)*2)
	for i, w := range u {
		binary.LittleEndian.PutUint16(b[i*2:], w)
	}
	return b
}

func oemDecode(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	n, _ := windows.MultiByteToWideChar(1, 0, &b[0], int32(len(b)), nil, 0)
	if n <= 0 {
		return string(b)
	}
	w := make([]uint16, n)
	windows.MultiByteToWideChar(1, 0, &b[0], int32(len(b)), &w[0], n)
	return string(utf16.Decode(w))
}

func runCmd(timeout time.Duration, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	if err := cmd.Start(); err != nil {
		return "", err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var err error
	select {
	case err = <-done:
	case <-time.After(timeout):
		cmd.Process.Kill()
		<-done
		err = errors.New("시간 초과")
	}
	out := strings.TrimSpace(oemDecode(buf.Bytes()))
	if err != nil {
		return out, fmt.Errorf("%v %s", err, firstLine(out))
	}
	return out, nil
}

func runPS(script string, timeout time.Duration) (string, error) {
	full := "[Console]::OutputEncoding=[Text.Encoding]::UTF8;$ProgressPreference='SilentlyContinue';$ErrorActionPreference='Stop';" + script
	u := utf16.Encode([]rune(full))
	b := make([]byte, 0, len(u)*2)
	for _, w := range u {
		b = append(b, byte(w), byte(w>>8))
	}
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-InputFormat", "None", "-OutputFormat", "Text", "-ExecutionPolicy", "Bypass", "-EncodedCommand", base64.StdEncoding.EncodeToString(b))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	if err := cmd.Start(); err != nil {
		return "", err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var err error
	select {
	case err = <-done:
	case <-time.After(timeout):
		cmd.Process.Kill()
		<-done
		err = errors.New("시간 초과")
	}
	out := cleanPS(buf.String())
	if err != nil {
		return out, fmt.Errorf("PowerShell: %s", firstLine(out))
	}
	return out, nil
}

var clixS = regexp.MustCompile(`(?s)<S S="[A-Za-z]+">(.*?)</S>`)

// cleanPS strips "#< CLIXML" serialization noise from PowerShell stderr and keeps the readable text.
func cleanPS(s string) string {
	s = strings.TrimSpace(s)
	if strings.Contains(s, "#< CLIXML") || strings.Contains(s, "<Objs ") {
		var parts []string
		for _, m := range clixS.FindAllStringSubmatch(s, -1) {
			t := strings.NewReplacer("_x000D__x000A_", " ", "_x000D_", "", "_x000A_", " ", "&lt;", "<", "&gt;", ">", "&amp;", "&", "&quot;", `"`, "&apos;", "'").Replace(m[1])
			if t = strings.TrimSpace(t); t != "" {
				parts = append(parts, t)
			}
		}
		if len(parts) == 0 {
			return ""
		}
		return strings.Join(parts, " ")
	}
	return s
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	if len(s) > 160 {
		s = s[:160]
	}
	return s
}

func psq(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func stopSvc(name string) {
	m, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return
	}
	defer windows.CloseServiceHandle(m)
	n, _ := windows.UTF16PtrFromString(name)
	s, err := windows.OpenService(m, n, windows.SERVICE_STOP|windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return
	}
	defer windows.CloseServiceHandle(s)
	var st windows.SERVICE_STATUS
	windows.ControlService(s, windows.SERVICE_CONTROL_STOP, &st)
}

func purgeStandby() error {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &tok); err != nil {
		return err
	}
	defer tok.Close()
	var luid windows.LUID
	pn, _ := windows.UTF16PtrFromString("SeProfileSingleProcessPrivilege")
	if err := windows.LookupPrivilegeValue(nil, pn, &luid); err != nil {
		return err
	}
	tp := windows.Tokenprivileges{PrivilegeCount: 1}
	tp.Privileges[0] = windows.LUIDAndAttributes{Luid: luid, Attributes: windows.SE_PRIVILEGE_ENABLED}
	if err := windows.AdjustTokenPrivileges(tok, false, &tp, 0, nil, nil); err != nil {
		return err
	}
	cmd := uint32(4)
	r, _, _ := pNtSetSysInfo.Call(80, uintptr(unsafe.Pointer(&cmd)), 4)
	if r != 0 {
		return fmt.Errorf("NTSTATUS 0x%X", uint32(r))
	}
	return nil
}

// ---------------------------------------------------------------- journal

type JE struct {
	K    string   `json:"k"`
	Root string   `json:"r,omitempty"`
	Path string   `json:"p,omitempty"`
	Name string   `json:"n,omitempty"`
	Had  bool     `json:"h,omitempty"`
	Typ  uint32   `json:"t,omitempty"`
	Dat  string   `json:"d,omitempty"`
	Argv []string `json:"a,omitempty"`
	PS   string   `json:"s,omitempty"`
}

type Journal struct {
	mu   sync.Mutex
	Made string            `json:"made"`
	Meta map[string]string `json:"meta"`
	E    []JE              `json:"e"`
	seen map[string]bool
}

func jpath() string { return filepath.Join(dataDir(), "journal.json") }

func loadJournal() *Journal {
	j := &Journal{Meta: map[string]string{}, seen: map[string]bool{}}
	if b, err := os.ReadFile(jpath()); err == nil {
		json.Unmarshal(b, j)
		if j.Meta == nil {
			j.Meta = map[string]string{}
		}
	}
	for _, e := range j.E {
		if e.K == "reg" {
			j.seen[strings.ToLower(e.Root+"|"+e.Path+"|"+e.Name)] = true
		}
	}
	return j
}

func (j *Journal) save() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.Made == "" {
		j.Made = time.Now().Format("2006-01-02 15:04:05")
	}
	os.MkdirAll(dataDir(), 0o755)
	b, _ := json.MarshalIndent(j, "", " ")
	os.WriteFile(jpath(), b, 0o644)
}

func (j *Journal) count() int { j.mu.Lock(); defer j.mu.Unlock(); return len(j.E) }

func (j *Journal) addReg(root, path, name string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	k := strings.ToLower(root + "|" + path + "|" + name)
	if j.seen[k] {
		return false
	}
	j.seen[k] = true
	t, d, ok := regRead(root, path, name)
	j.E = append(j.E, JE{K: "reg", Root: root, Path: path, Name: name, Had: ok, Typ: t, Dat: base64.StdEncoding.EncodeToString(d)})
	return true
}

func (j *Journal) drop(root, path, name string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	k := strings.ToLower(root + "|" + path + "|" + name)
	for i := len(j.E) - 1; i >= 0; i-- {
		x := j.E[i]
		if x.K == "reg" && strings.ToLower(x.Root+"|"+x.Path+"|"+x.Name) == k {
			j.E = append(j.E[:i], j.E[i+1:]...)
			break
		}
	}
	delete(j.seen, k)
}

func (j *Journal) addUndo(e JE) { j.mu.Lock(); j.E = append(j.E, e); j.mu.Unlock() }

func (j *Journal) restore(logf func(string)) (ok int, failed []JE) {
	for i := len(j.E) - 1; i >= 0; i-- {
		e := j.E[i]
		var err error
		switch e.K {
		case "reg":
			if e.Had {
				d, _ := base64.StdEncoding.DecodeString(e.Dat)
				err = regWrite(e.Root, e.Path, e.Name, e.Typ, d)
			} else {
				err = regDel(e.Root, e.Path, e.Name)
			}
		case "sh":
			if len(e.Argv) > 0 {
				_, err = runCmd(60*time.Second, e.Argv[0], e.Argv[1:]...)
			}
		case "ps":
			_, err = runPS(e.PS, 120*time.Second)
		}
		if err != nil && e.K == "reg" {
			// access denied / already equal -> not a real failure
			if t, cur, ok := regRead(e.Root, e.Path, e.Name); e.Had && ok && t == e.Typ && base64.StdEncoding.EncodeToString(cur) == e.Dat || !e.Had && !ok {
				err = nil
			} else if en, ok2 := err.(syscall.Errno); ok2 && en == 5 {
				err = nil
				logf(fmt.Sprintf("시스템이 보호하는 항목이라 건너뜀: %s", e.Name))
			}
		}
		if err != nil {
			failed = append([]JE{e}, failed...)
			logf(fmt.Sprintf("복원 실패 [%s %s]: %v", e.K, e.Name, err))
		} else {
			ok++
		}
	}
	return
}

// ---------------------------------------------------------------- tweak context

const (
	stPending = iota
	stRunning
	stOK
	stSame
	stPartial
	stFail
	stSkip
)

type Shared struct {
	mu    sync.Mutex
	plan  string
	hdd   int
	ramGB float64
	valo  []string
	rc    []string
	done  bool
}

type C struct {
	j    *Journal
	sh   *Shared
	chg  int
	same int
	prot int
	errs []string
	skip string
	note []string
}

func (c *C) fail(f string, a ...interface{}) { c.errs = append(c.errs, fmt.Sprintf(f, a...)) }
func (c *C) Skip(why string)                 { c.skip = why }
func (c *C) Note(f string, a ...interface{}) { c.note = append(c.note, fmt.Sprintf(f, a...)) }

func (c *C) set(root, path, name string, typ uint32, data []byte) {
	t0, old, ok := regRead(root, path, name)
	if ok && t0 == typ && bytes.Equal(old, data) {
		c.same++
		return
	}
	if c.j.addReg(root, path, name) {
		c.j.save()
	}
	if err := regWrite(root, path, name, typ, data); err != nil {
		c.j.drop(root, path, name)
		if en, ok := err.(syscall.Errno); ok && en == 5 {
			c.prot++
			return
		}
		c.fail("%s\\%s: %v", path, name, err)
		return
	}
	c.chg++
}

func dwb(v uint32) []byte { b := make([]byte, 4); binary.LittleEndian.PutUint32(b, v); return b }

func (c *C) D(k, n string, v uint32) { r, p := splitRoot(k); c.set(r, p, n, regDWord, dwb(v)) }
func (c *C) S(k, n, v string)        { r, p := splitRoot(k); c.set(r, p, n, regSZ, u16le(v)) }
func (c *C) B(k, n string, v []byte) { r, p := splitRoot(k); c.set(r, p, n, regBinary, v) }

func (c *C) exists(k string) bool {
	r, p := splitRoot(k)
	pp, _ := windows.UTF16PtrFromString(p)
	var h windows.Handle
	if windows.RegOpenKeyEx(rootH(r), pp, 0, windows.KEY_READ|windows.KEY_WOW64_64KEY, &h) != nil {
		return false
	}
	windows.RegCloseKey(h)
	return true
}

func (c *C) svc(name string, start uint32) bool {
	k := `HKLM\SYSTEM\CurrentControlSet\Services\` + name
	if !c.exists(k) {
		return false
	}
	r, p := splitRoot(k)
	old := regDWordOf(r, p, "Start")
	if old == start {
		c.same++
	} else {
		c.j.addReg(r, p, "Start")
		c.j.save()
		if err := regWrite(r, p, "Start", regDWord, dwb(start)); err == nil {
			c.chg++
		} else {
			c.j.drop(r, p, "Start")
			modes := map[uint32]string{0: "boot", 1: "system", 2: "auto", 3: "demand", 4: "disabled"}
			if _, e2 := runCmd(30*time.Second, "sc", "config", name, "start=", modes[start]); e2 != nil {
				c.prot++
			} else {
				c.chg++
				om := modes[old]
				if old == 2 && regDWordOf(r, p, "DelayedAutostart") == 1 {
					om = "delayed-auto"
				}
				c.undoSh("sc", "config", name, "start=", om)
			}
		}
	}
	if start == 4 {
		stopSvc(name)
	}
	return true
}

func (c *C) run(name string, args ...string) (string, error) {
	out, err := runCmd(90*time.Second, name, args...)
	if err != nil {
		c.fail("%s: %v", name, err)
	}
	return out, err
}

func (c *C) ps(script string) (string, error) {
	out, err := runPS(script, 180*time.Second)
	if err != nil {
		c.fail("%v", err)
	}
	return out, err
}

func (c *C) undoSh(argv ...string) { c.j.addUndo(JE{K: "sh", Argv: argv}); c.j.save() }
func (c *C) undoPS(s string)       { c.j.addUndo(JE{K: "ps", PS: s}); c.j.save() }

func (c *C) hasHDD() bool {
	c.sh.mu.Lock()
	defer c.sh.mu.Unlock()
	if c.sh.hdd == 0 {
		out, err := runPS(`@(Get-PhysicalDisk | Where-Object MediaType -eq 'HDD').Count`, 60*time.Second)
		if err == nil && strings.TrimSpace(out) == "0" {
			c.sh.hdd = 2
		} else {
			c.sh.hdd = 1
		}
	}
	return c.sh.hdd == 1
}

type memStatus struct {
	Length, Load         uint32
	TotalPhys, AvailPhys uint64
	TotalPage, AvailPage uint64
	TotalVirt, AvailVirt uint64
	AvailExtVirt         uint64
}

var pGlobalMem = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

func memInfo() (total, avail float64) {
	var m memStatus
	m.Length = uint32(unsafe.Sizeof(m))
	if r, _, _ := pGlobalMem.Call(uintptr(unsafe.Pointer(&m))); r != 0 {
		return float64(m.TotalPhys) / (1 << 30), float64(m.AvailPhys) / (1 << 20)
	}
	return 0, 0
}

func (c *C) ram() float64 { t, _ := memInfo(); return t }

func (c *C) plan() (string, bool) {
	c.sh.mu.Lock()
	defer c.sh.mu.Unlock()
	if c.sh.plan != "" {
		return c.sh.plan, true
	}
	list, _ := runCmd(20*time.Second, "powercfg", "/list")
	if g := c.j.Meta["plan"]; g != "" && strings.Contains(strings.ToLower(list), strings.ToLower(g)) {
		c.sh.plan = g
		return g, true
	}
	cur, _ := runCmd(20*time.Second, "powercfg", "/getactivescheme")
	old := guidRx.FindString(cur)
	if old == "" {
		old = "381b4222-f694-41f0-9685-ff5bb260df2e"
	}
	for _, src := range []string{"e9a42b02-d5df-448d-aa00-03f14749eb61", "8c5e7fda-e8bf-4a96-9a85-a6e23a8c635c"} {
		out, _ := runCmd(30*time.Second, "powercfg", "-duplicatescheme", src)
		g := guidRx.FindString(out)
		if g == "" {
			continue
		}
		c.j.Meta["plan"] = g
		c.undoSh("powercfg", "-delete", g)
		c.undoSh("powercfg", "-setactive", old)
		runCmd(20*time.Second, "powercfg", "-changename", g, "Juni Optimizer", "VALORANT performance plan")
		if _, err := runCmd(20*time.Second, "powercfg", "-setactive", g); err != nil {
			c.fail("전원 계획 활성화 실패: %v", err)
		}
		c.sh.plan = g
		return g, true
	}
	c.fail("전원 계획을 만들 수 없음 (powercfg)")
	return "", false
}

var hex8Rx = regexp.MustCompile(`0x[0-9a-fA-F]{8}`)

// pcfgCur: 현재 AC 설정값 (powercfg -query 출력에서 뒤에서 두 번째 0x........ 값). ok=false 면 설정 자체가 없거나 읽지 못함.
func (c *C) pcfgCur(g, sub, set string) (int, bool) {
	out, err := runCmd(20*time.Second, "powercfg", "-query", g, sub, set)
	if err != nil {
		return 0, false
	}
	m := hex8Rx.FindAllString(out, -1)
	if len(m) < 2 {
		return 0, false
	}
	var v uint64
	if _, err := fmt.Sscanf(m[len(m)-2], "0x%x", &v); err != nil {
		return 0, false
	}
	return int(v), true
}

// pcfgOpt: 없을 수도 있는 설정 (실패해도 오류로 치지 않음). exists=이 PC에 설정이 있음.
func (c *C) pcfgOpt(sub, set string, v int) (exists bool) {
	g, ok := c.plan()
	if !ok {
		return false
	}
	cur, ok := c.pcfgCur(g, sub, set)
	if !ok {
		return false
	}
	if cur == v {
		c.same++
		return true
	}
	if _, err := runCmd(20*time.Second, "powercfg", "-setacvalueindex", g, sub, set, fmt.Sprint(v)); err != nil {
		return false
	}
	c.chg++
	return true
}

func (c *C) pcfg(sub, set string, v int) {
	g, ok := c.plan()
	if !ok {
		return
	}
	if cur, ok := c.pcfgCur(g, sub, set); ok && cur == v {
		c.same++
		return
	}
	if _, err := runCmd(20*time.Second, "powercfg", "-setacvalueindex", g, sub, set, fmt.Sprint(v)); err != nil {
		c.fail("powercfg %s: %v", set, err)
		return
	}
	c.chg++
}

// bcdRun tries {current}, {default} and finally the implicit entry; returns the id that worked.
func bcdRun(args ...string) (id string, out string, ok bool) {
	for _, id := range []string{"{current}", "{default}", ""} {
		a := []string{}
		if len(args) > 0 {
			a = append(a, args[0])
		}
		if id != "" {
			a = append(a, id)
		}
		a = append(a, args[1:]...)
		o, err := runCmd(20*time.Second, "bcdedit", a...)
		if err == nil {
			return id, o, true
		}
	}
	return "", "", false
}

func (c *C) bcd(name, val string) {
	id, out, ok := bcdRun("/enum")
	if !ok {
		c.prot++
		c.Note("부팅 구성(BCD)에 접근할 수 없는 PC")
		return
	}
	old, had := "", false
	for _, ln := range strings.Split(out, "\n") {
		f := strings.Fields(ln)
		if len(f) >= 2 && strings.EqualFold(f[0], name) {
			had, old = true, f[1]
			break
		}
	}
	if had && strings.EqualFold(old, val) {
		c.same++
		return
	}
	set := func(a ...string) error {
		x := []string{"/set"}
		if id != "" {
			x = append(x, id)
		}
		_, err := runCmd(20*time.Second, "bcdedit", append(x, a...)...)
		return err
	}
	if err := set(name, val); err != nil {
		c.prot++
		c.Note("%s 설정을 이 PC의 부팅 구성이 허용하지 않음", name)
		return
	}
	c.chg++
	mk := func(a ...string) []string {
		x := []string{"bcdedit", a[0]}
		if id != "" {
			x = append(x, id)
		}
		return append(x, a[1:]...)
	}
	if !had {
		c.undoSh(mk("/deletevalue", name)...)
		return
	}
	switch old {
	case "예":
		old = "yes"
	case "아니요", "아니오":
		old = "no"
	}
	c.undoSh(mk("/set", name, old)...)
}

// ---------------------------------------------------------------- game discovery

var valoRx = regexp.MustCompile(`product_install_full_path:\s*"?([^"\r\n]+)`)
var rcRx = regexp.MustCompile(`"rc_(?:default|live)"\s*:\s*"([^"]+)"`)

func (s *Shared) valorant() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done {
		return s.valo
	}
	s.done = true
	const rel = `ShooterGame\Binaries\Win64\VALORANT-Win64-Shipping.exe`
	pd := os.Getenv("ProgramData")
	if b, err := os.ReadFile(filepath.Join(pd, `Riot Games\Metadata\valorant.live\valorant.live.product_settings.yaml`)); err == nil {
		if m := valoRx.FindSubmatch(b); m != nil {
			d := strings.ReplaceAll(strings.TrimSpace(string(m[1])), "/", `\`)
			for _, sub := range []string{rel, `live\` + rel} {
				if _, e := os.Stat(filepath.Join(d, sub)); e == nil {
					s.valo = append(s.valo, filepath.Join(d, sub))
					break
				}
			}
		}
	}
	if len(s.valo) == 0 {
		for l := 'C'; l <= 'Z'; l++ {
			p := fmt.Sprintf(`%c:\Riot Games\VALORANT\live\%s`, l, rel)
			if _, e := os.Stat(p); e == nil {
				s.valo = append(s.valo, p)
			}
		}
	}
	if b, err := os.ReadFile(filepath.Join(pd, `Riot Games\RiotClientInstalls.json`)); err == nil {
		for _, m := range rcRx.FindAllSubmatch(b, -1) {
			p := strings.ReplaceAll(string(m[1]), `\\`, `\`)
			p = strings.ReplaceAll(p, "/", `\`)
			if _, e := os.Stat(p); e == nil {
				s.rc = append(s.rc, p)
			}
		}
	}
	return s.valo
}

func gameRoot(exe string) string {
	d := exe
	for i := 0; i < 4; i++ {
		d = filepath.Dir(d)
	}
	return d
}

func dirSize(p string) (n int64) {
	filepath.Walk(p, func(_ string, i os.FileInfo, err error) error {
		if err == nil && !i.IsDir() {
			n += i.Size()
		}
		return nil
	})
	return
}

func wipe(p string) int64 {
	n := dirSize(p)
	ents, err := os.ReadDir(p)
	if err != nil {
		return 0
	}
	for _, e := range ents {
		os.RemoveAll(filepath.Join(p, e.Name()))
	}
	return n - dirSize(p)
}
