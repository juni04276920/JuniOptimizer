//go:build windows

package main

import (
	"encoding/binary"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// DiagRow is one line of the diagnosis report. Lv: 0 info, 1 good, 2 warn, 3 bad.
type DiagRow struct {
	Group, Name, Value string
	Lv                 int
	Hint               string
}

// SysInfo is the quick hardware/OS summary for the dashboard. Cores = physical cores.
type SysInfo struct {
	OS, Build, PC, Board, CPU string
	Cores                     int
	RAMGB                     float64
	RAMUsedPct                int
	GPU, GPUDriver            string
	Disk                      string // system drive, e.g. "C: 여유 120GB / 476GB"
	DiskFreePct               int
	DiskFreeGB, DiskTotalGB   float64
	Uptime                    string
	SSD                       bool
}

var (
	dgKernel   = windows.NewLazySystemDLL("kernel32.dll")
	dgTick     = dgKernel.NewProc("GetTickCount64")
	dgLPIEx    = dgKernel.NewProc("GetLogicalProcessorInformationEx")
	dgIphlp    = windows.NewLazySystemDLL("iphlpapi.dll")
	dgIcmpNew  = dgIphlp.NewProc("IcmpCreateFile")
	dgIcmpSend = dgIphlp.NewProc("IcmpSendEcho")
	dgIcmpDone = dgIphlp.NewProc("IcmpCloseHandle")
	dgGuidRx   = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)
)

const dgCurVer = `SOFTWARE\Microsoft\Windows NT\CurrentVersion`

func dgDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}

func dgIf(c bool, s string) string {
	if c {
		return s
	}
	return ""
}

func dgDword(root, path, name string) (uint32, bool) {
	t, d, ok := regRead(root, path, name)
	if !ok || t != regDWord || len(d) < 4 {
		return 0, false
	}
	return binary.LittleEndian.Uint32(d), true
}

func dgKeyExists(root, path string) bool {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	var h windows.Handle
	if windows.RegOpenKeyEx(rootH(root), p, 0, windows.KEY_QUERY_VALUE|windows.KEY_WOW64_64KEY, &h) != nil {
		return false
	}
	windows.RegCloseKey(h)
	return true
}

// dgOEM blanks the placeholder strings that cheap boards leave in the BIOS tables.
func dgOEM(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	l := strings.ToLower(s)
	for _, j := range []string{"o.e.m", "system product name", "system manufacturer", "default string", "to be filled", "not applicable", "type1productconfigid"} {
		if strings.Contains(l, j) {
			return ""
		}
	}
	return s
}

func dgDisk(root string) (freeGB, totalGB float64) {
	p, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return
	}
	var avail, total, free uint64
	if windows.GetDiskFreeSpaceEx(p, &avail, &total, &free) != nil {
		return
	}
	return float64(avail) / (1 << 30), float64(total) / (1 << 30)
}

func dgSysDrive() string {
	sd := os.Getenv("SystemDrive")
	if len(sd) < 2 || sd[1] != ':' {
		sd = "C:"
	}
	return sd[:2]
}

// dgIsSSD asks the volume whether it incurs a seek penalty (false = SSD/NVMe).
func dgIsSSD(drive string) bool {
	p, err := windows.UTF16PtrFromString(`\\.\` + drive)
	if err != nil {
		return false
	}
	h, err := windows.CreateFile(p, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var in [12]byte // STORAGE_PROPERTY_QUERY{PropertyId=StorageDeviceSeekPenaltyProperty(7), QueryType=PropertyStandardQuery(0)}
	binary.LittleEndian.PutUint32(in[:], 7)
	var out [16]byte // DEVICE_SEEK_PENALTY_DESCRIPTOR{Version, Size, IncursSeekPenalty}
	var n uint32
	if windows.DeviceIoControl(h, 0x2D1400, &in[0], uint32(len(in)), &out[0], uint32(len(out)), &n, nil) != nil || n < 9 {
		return false
	}
	return out[8] == 0
}

func dgPhysCores() int {
	var n uint32
	dgLPIEx.Call(0, 0, uintptr(unsafe.Pointer(&n))) // RelationProcessorCore, size probe
	if n == 0 || n > 1<<20 {
		return runtime.NumCPU()
	}
	buf := make([]byte, n)
	if r, _, _ := dgLPIEx.Call(0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n))); r == 0 {
		return runtime.NumCPU()
	}
	cnt := 0
	for off := uint32(0); off+8 <= n; {
		sz := binary.LittleEndian.Uint32(buf[off+4:])
		if sz == 0 {
			break
		}
		if binary.LittleEndian.Uint32(buf[off:]) == 0 {
			cnt++
		}
		off += sz
	}
	if cnt == 0 {
		return runtime.NumCPU()
	}
	return cnt
}

type dgGPU struct {
	name, ver string
	date      time.Time
}

// dgGPUs lists real display adapters from the display class key (best candidate first).
func dgGPUs() []dgGPU {
	cls := `SYSTEM\CurrentControlSet\Control\Class\{4d36e968-e325-11ce-bfc1-08002be10318}`
	var out []dgGPU
	for _, sk := range regSubkeys("HKLM", cls) {
		if len(sk) != 4 || strings.Trim(sk, "0123456789") != "" {
			continue
		}
		k := cls + `\` + sk
		n := strings.TrimSpace(regStr("HKLM", k, "DriverDesc"))
		l := strings.ToLower(n)
		if n == "" {
			continue
		}
		skip := false
		for _, j := range []string{"basic display", "basic render", "remote", "virtual", "indirect", "parsec", "citrix", "hyper-v", "displaylink", "meta "} {
			if strings.Contains(l, j) {
				skip = true
			}
		}
		if skip {
			continue
		}
		g := dgGPU{name: n, ver: regStr("HKLM", k, "DriverVersion")}
		if d, err := time.Parse("1-2-2006", regStr("HKLM", k, "DriverDate")); err == nil {
			g.date = d
		}
		if strings.Contains(l, "nvidia") {
			g.ver = dgNvVer(g.ver)
		}
		out = append(out, g)
	}
	score := func(g dgGPU) int {
		l := strings.ToLower(g.name)
		switch {
		case strings.Contains(l, "nvidia") || strings.Contains(l, "geforce") || strings.Contains(l, "radeon rx") || strings.Contains(l, "radeon pro") || strings.Contains(l, "arc "):
			return 3
		case strings.Contains(l, "radeon") || strings.Contains(l, "amd"):
			return 2
		}
		return 1
	}
	sort.SliceStable(out, func(i, j int) bool { return score(out[i]) > score(out[j]) })
	return out
}

// dgNvVer converts the Windows driver version 31.0.15.3623 to NVIDIA's 536.23.
func dgNvVer(v string) string {
	p := strings.Split(v, ".")
	if len(p) != 4 {
		return v
	}
	s := p[2] + p[3]
	if len(s) < 5 {
		return v
	}
	s = s[len(s)-5:]
	return s[:3] + "." + s[3:]
}

func dgUptime() (string, float64) {
	ms, _, _ := dgTick.Call()
	d := time.Duration(ms) * time.Millisecond
	h := int(d.Hours())
	if h >= 24 {
		return fmt.Sprintf("%d일 %d시간", h/24, h%24), d.Hours() / 24
	}
	return fmt.Sprintf("%d시간 %d분", h, int(d.Minutes())%60), d.Hours() / 24
}

func dgOSName() (name, ver, build string) {
	name = regStr("HKLM", dgCurVer, "ProductName")
	build = regStr("HKLM", dgCurVer, "CurrentBuild")
	ver = regStr("HKLM", dgCurVer, "DisplayVersion")
	if ver == "" {
		ver = regStr("HKLM", dgCurVer, "ReleaseId")
	}
	if b, _ := strconv.Atoi(build); b >= 22000 {
		name = strings.Replace(name, "Windows 10", "Windows 11", 1)
	}
	if u, ok := dgDword("HKLM", dgCurVer, "UBR"); ok {
		build += "." + strconv.Itoa(int(u))
	}
	return
}

func readSysInfo() (s SysInfo) {
	defer func() { recover() }()
	s.OS, _, s.Build = dgOSName()
	bk := `HARDWARE\DESCRIPTION\System\BIOS`
	s.PC = strings.TrimSpace(dgOEM(regStr("HKLM", bk, "SystemManufacturer")) + " " + dgOEM(regStr("HKLM", bk, "SystemProductName")))
	if s.PC == "" {
		s.PC = "조립 PC"
	}
	s.Board = strings.TrimSpace(dgOEM(regStr("HKLM", bk, "BaseBoardManufacturer")) + " " + dgOEM(regStr("HKLM", bk, "BaseBoardProduct")))
	s.CPU = strings.Join(strings.Fields(regStr("HKLM", `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, "ProcessorNameString")), " ")
	s.Cores = dgPhysCores()
	total, availMB := memInfo()
	s.RAMGB = total
	if total > 0 {
		s.RAMUsedPct = int((total*1024-availMB)/(total*1024)*100 + 0.5)
		if s.RAMUsedPct < 0 {
			s.RAMUsedPct = 0
		}
	}
	if g := dgGPUs(); len(g) > 0 {
		s.GPU, s.GPUDriver = g[0].name, g[0].ver
	}
	sd := dgSysDrive()
	s.DiskFreeGB, s.DiskTotalGB = dgDisk(sd + `\`)
	if s.DiskTotalGB > 0 {
		s.DiskFreePct = int(s.DiskFreeGB / s.DiskTotalGB * 100)
	}
	s.Disk = fmt.Sprintf("%s 여유 %.0fGB / %.0fGB", sd, s.DiskFreeGB, s.DiskTotalGB)
	s.Uptime, _ = dgUptime()
	s.SSD = dgIsSSD(sd)
	return
}

// ---------------------------------------------------------------- network

func dgPingOnce(h uintptr, ip uint32) (float64, bool) {
	data := []byte("JuniDiagPing")
	rep := make([]byte, 256)
	r, _, _ := dgIcmpSend.Call(h, uintptr(ip), uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), 0, uintptr(unsafe.Pointer(&rep[0])), uintptr(len(rep)), 1000)
	if r > 0 && binary.LittleEndian.Uint32(rep[4:]) == 0 { // IP_SUCCESS
		return float64(binary.LittleEndian.Uint32(rep[8:])), true
	}
	return 0, false
}

// dgPing returns the median RTT in ms of 3 echoes (ok=false when none answered).
func dgPing(ip uint32) (ms float64, ok bool) {
	h, _, _ := dgIcmpNew.Call()
	if h == 0 || h == ^uintptr(0) {
		return 0, false
	}
	defer dgIcmpDone.Call(h)
	var v []float64
	for i := 0; i < 3; i++ {
		if x, o := dgPingOnce(h, ip); o {
			v = append(v, x)
		}
	}
	if len(v) == 0 {
		return 0, false
	}
	sort.Float64s(v)
	return v[len(v)/2], true
}

// ---------------------------------------------------------------- helpers for runDiag

// dgTempSize sums the temp folders but gives up after the deadline (capped=true).
func dgTempSize(limit time.Duration) (n int64, capped bool) {
	la, win := os.Getenv("LOCALAPPDATA"), os.Getenv("SystemRoot")
	if win == "" {
		win = `C:\Windows`
	}
	deadline := time.Now().Add(limit)
	for _, t := range clDedupe(clAll(os.TempDir(), filepath.Join(la, "Temp"), win+`\Temp`)) {
		filepath.WalkDir(clLP(t.root), func(_ string, d fs.DirEntry, err error) error {
			if time.Now().After(deadline) {
				capped = true
				return fs.SkipAll
			}
			if err == nil && !d.IsDir() {
				if i, e := d.Info(); e == nil && i.Mode().IsRegular() {
					n += i.Size()
				}
			}
			return nil
		})
		if capped {
			break
		}
	}
	return
}

func dgPlan() (name string, good, ok bool) {
	out, err := runCmd(4*time.Second, "powercfg", "/getactivescheme")
	if err != nil || out == "" {
		return
	}
	g := strings.ToLower(dgGuidRx.FindString(out))
	name = out
	if i := strings.LastIndex(out, "("); i >= 0 {
		name = strings.Trim(out[i:], "() *\r\n")
	}
	l := strings.ToLower(name)
	good = g == "8c5e7fda-e8bf-4a96-9a85-a6e23a8c635c" || g == "e9a42b02-d5df-448d-aa00-03f14749eb61" ||
		strings.Contains(l, "high perf") || strings.Contains(l, "ultimate") || strings.Contains(l, "juni") ||
		strings.Contains(name, "고성능") || strings.Contains(name, "최고 성능") || strings.Contains(name, "최고의 성능")
	return name, good, true
}

func dgGameDVROn() bool {
	if v, ok := dgDword("HKLM", `SOFTWARE\Policies\Microsoft\Windows\GameDVR`, "AllowGameDVR"); ok && v == 0 {
		return false
	}
	if v, ok := dgDword("HKCU", `System\GameConfigStore`, "GameDVR_Enabled"); ok && v == 0 {
		return false
	}
	if v, ok := dgDword("HKCU", `Software\Microsoft\Windows\CurrentVersion\GameDVR`, "AppCaptureEnabled"); ok && v == 0 {
		return false
	}
	return true
}

func dgRebootPending() []string {
	var r []string
	if dgKeyExists("HKLM", `SOFTWARE\Microsoft\Windows\CurrentVersion\WindowsUpdate\Auto Update\RebootRequired`) {
		r = append(r, "Windows 업데이트")
	}
	if dgKeyExists("HKLM", `SOFTWARE\Microsoft\Windows\CurrentVersion\Component Based Servicing\RebootPending`) {
		r = append(r, "구성 요소 설치")
	}
	if _, d, ok := regRead("HKLM", `SYSTEM\CurrentControlSet\Control\Session Manager`, "PendingFileRenameOperations"); ok && len(d) > 4 {
		r = append(r, "파일 교체 예약")
	}
	return r
}

// ---------------------------------------------------------------- diagnosis

func runDiag() (rows []DiagRow) {
	add := func(g, n, v string, lv int, h string) { rows = append(rows, DiagRow{g, n, v, lv, h}) }
	defer func() {
		if r := recover(); r != nil {
			add("시스템", "진단 오류", fmt.Sprint(r), 2, "일부 항목을 읽지 못했습니다")
		}
	}()

	// slow probes run concurrently so the whole report stays below ~5 s
	var (
		wg       sync.WaitGroup
		ping1    float64
		ok1      bool
		ping2    float64
		ok2      bool
		planName string
		planGood bool
		planOK   bool
		tmpSize  int64
		tmpCap   bool
		startup  []*StartupEntry
		si       SysInfo
	)
	go1 := func(f func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { recover() }()
			f()
		}()
	}
	go1(func() { ping1, ok1 = dgPing(0x01010101) })
	go1(func() { ping2, ok2 = dgPing(0x08080808) })
	go1(func() { planName, planGood, planOK = dgPlan() })
	go1(func() { tmpSize, tmpCap = dgTempSize(2 * time.Second) })
	go1(func() { startup = listStartup() })
	go1(func() { si = readSysInfo() })
	wg.Wait()

	// 시스템
	osn, dv, build := dgOSName()
	arch := map[string]string{"amd64": "64비트", "arm64": "ARM64", "386": "32비트"}[runtime.GOARCH]
	osv := osn
	if dv != "" {
		osv += " " + dv
	}
	add("시스템", "운영체제", fmt.Sprintf("%s · 빌드 %s · %s", dgDash(osv), dgDash(build), dgDash(arch)), 0, "")
	add("시스템", "PC 모델", dgDash(si.PC), 0, "")
	add("시스템", "메인보드", dgDash(si.Board), 0, "")
	up, days := dgUptime()
	if days > 7 {
		add("시스템", "가동 시간", up, 2, "'다시 시작'으로 재부팅하면 시스템이 정리됩니다")
	} else {
		add("시스템", "가동 시간", up, 1, "")
	}
	if p := dgRebootPending(); len(p) > 0 {
		add("시스템", "재부팅 대기", "필요 ("+strings.Join(p, ", ")+")", 2, "작업을 저장하고 재부팅해 주세요")
	} else {
		add("시스템", "재부팅 대기", "없음", 1, "")
	}

	// CPU
	add("CPU", "프로세서", dgDash(si.CPU), 0, "")
	add("CPU", "코어 / 스레드", fmt.Sprintf("%d코어 / %d스레드", si.Cores, runtime.NumCPU()), 0, "")
	if planOK {
		add("CPU", "전원 계획", planName, dgLv(planGood), dgIf(!planGood, "성능 탭에서 고성능 전원 계획을 적용하세요"))
	} else {
		add("CPU", "전원 계획", "확인 불가", 0, "")
	}

	// 메모리
	add("메모리", "설치 용량", fmt.Sprintf("%.0f GB", si.RAMGB), 0, "")
	lv, h := 1, ""
	if si.RAMUsedPct > 92 {
		lv, h = 3, "메모리가 거의 가득 찼습니다. 안 쓰는 프로그램을 종료하세요"
	} else if si.RAMUsedPct > 80 {
		lv, h = 2, "메모리 사용량이 높습니다"
	}
	add("메모리", "사용률", fmt.Sprintf("%d%% (사용 가능 %.1f GB)", si.RAMUsedPct, si.RAMGB*float64(100-si.RAMUsedPct)/100), lv, h)

	// 디스크
	mask, _ := windows.GetLogicalDrives()
	sd := dgSysDrive()
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		root := string(rune('A'+i)) + `:\`
		p, _ := windows.UTF16PtrFromString(root)
		if windows.GetDriveType(p) != windows.DRIVE_FIXED {
			continue
		}
		f, t := dgDisk(root)
		if t <= 0 {
			continue
		}
		pc := f / t * 100
		lv, h := 1, ""
		if pc < 8 {
			lv, h = 3, "여유 공간이 매우 부족합니다. 파일 정리를 실행하세요"
		} else if pc < 15 {
			lv, h = 2, "여유 공간이 부족합니다. 파일 정리를 권장합니다"
		}
		add("디스크", root[:2]+" 드라이브", fmt.Sprintf("여유 %.0f GB / %.0f GB (%.0f%%)", f, t, pc), lv, h)
	}
	if si.SSD {
		add("디스크", sd+" 종류", "SSD", 1, "")
	} else {
		add("디스크", sd+" 종류", "HDD 또는 확인 불가", 0, "게임을 SSD에 설치하면 로딩이 크게 빨라집니다")
	}

	// 그래픽
	if g := dgGPUs(); len(g) > 0 {
		add("그래픽", "GPU", g[0].name, 0, "")
		lv, h := 0, ""
		val := dgDash(g[0].ver)
		if !g[0].date.IsZero() {
			val += " (" + g[0].date.Format("2006-01-02") + ")"
			if time.Since(g[0].date) > 540*24*time.Hour {
				lv, h = 2, "그래픽 드라이버가 오래되었습니다. 최신 버전으로 업데이트하세요"
			} else {
				lv = 1
			}
		}
		add("그래픽", "드라이버", val, lv, h)
	} else {
		add("그래픽", "GPU", "확인 불가 (기본 디스플레이 어댑터)", 2, "그래픽 드라이버가 설치되지 않았을 수 있습니다")
	}

	// 네트워크
	for _, x := range []struct {
		n  string
		v  float64
		ok bool
	}{{"Cloudflare 1.1.1.1 핑", ping1, ok1}, {"Google 8.8.8.8 핑", ping2, ok2}} {
		switch {
		case !x.ok:
			add("네트워크", x.n, "응답 없음", 3, "인터넷 연결 또는 방화벽을 확인하세요")
		case x.v < 30:
			add("네트워크", x.n, fmt.Sprintf("%.0f ms", x.v), 1, "")
		case x.v < 80:
			add("네트워크", x.n, fmt.Sprintf("%.0f ms", x.v), 2, "유선 연결이나 네트워크 최적화로 개선할 수 있습니다")
		default:
			add("네트워크", x.n, fmt.Sprintf("%.0f ms", x.v), 3, "지연이 큽니다. 공유기와 회선 상태를 점검하세요")
		}
	}

	// 게임 설정
	const gh = "성능 탭에서 적용하세요"
	gm, gmOK := dgDword("HKCU", `Software\Microsoft\GameBar`, "AutoGameModeEnabled")
	if !gmOK || gm != 0 { // default is on
		add("게임 설정", "게임 모드", "켜짐", 1, "")
	} else {
		add("게임 설정", "게임 모드", "꺼짐", 2, gh)
	}
	switch hw, ok := dgDword("HKLM", `SYSTEM\CurrentControlSet\Control\GraphicsDrivers`, "HwSchMode"); {
	case !ok:
		add("게임 설정", "GPU 하드웨어 가속 스케줄링", "지원 안 함 / 기본값", 0, "")
	case hw == 2:
		add("게임 설정", "GPU 하드웨어 가속 스케줄링", "켜짐", 1, "")
	default:
		add("게임 설정", "GPU 하드웨어 가속 스케줄링", "꺼짐", 2, gh)
	}
	if dgGameDVROn() {
		add("게임 설정", "Game DVR (백그라운드 녹화)", "켜짐", 2, gh)
	} else {
		add("게임 설정", "Game DVR (백그라운드 녹화)", "꺼짐", 1, "")
	}

	// 보안
	if clSvcRunning("WinDefend") {
		if v, ok := dgDword("HKLM", `SOFTWARE\Microsoft\Windows Defender\Real-Time Protection`, "DisableRealtimeMonitoring"); ok && v == 1 {
			add("보안", "Windows Defender", "실행 중 (실시간 보호 꺼짐)", 2, "실시간 보호가 꺼져 있습니다")
		} else {
			add("보안", "Windows Defender", "실행 중", 1, "")
		}
	} else {
		add("보안", "Windows Defender", "꺼짐 (다른 백신 사용 중일 수 있음)", 0, "")
	}
	vbs, _ := dgDword("HKLM", `SYSTEM\CurrentControlSet\Control\DeviceGuard`, "EnableVirtualizationBasedSecurity")
	hvci, _ := dgDword("HKLM", `SYSTEM\CurrentControlSet\Control\DeviceGuard\Scenarios\HypervisorEnforcedCodeIntegrity`, "Enabled")
	switch {
	case hvci == 1:
		add("보안", "VBS / 메모리 무결성", "켜짐", 0, "일부 게임에서 성능이 낮아질 수 있습니다")
	case vbs == 1:
		add("보안", "VBS / 메모리 무결성", "VBS 켜짐", 0, "일부 게임에서 성능이 낮아질 수 있습니다")
	default:
		add("보안", "VBS / 메모리 무결성", "꺼짐", 0, "")
	}
	if sb, ok := dgDword("HKLM", `SYSTEM\CurrentControlSet\Control\SecureBoot\State`, "UEFISecureBootEnabled"); ok && sb == 1 {
		add("보안", "보안 부팅", "켜짐", 1, "")
	} else {
		b, _ := strconv.Atoi(strings.SplitN(build, ".", 2)[0])
		add("보안", "보안 부팅", "꺼짐 / 미지원", dgLvIf(b >= 22000), dgIf(b >= 22000, "Windows 11에서 일부 게임(VALORANT 등)은 보안 부팅이 필요합니다"))
	}

	// 정리
	ts := fmt.Sprintf("%.0f MB", float64(tmpSize)/1048576)
	if tmpSize >= 1<<30 {
		ts = fmt.Sprintf("%.1f GB", float64(tmpSize)/(1<<30))
	}
	if tmpCap {
		ts = "최소 " + ts + " (일부만 측정)"
	}
	if tmpSize > 1<<30 {
		add("정리", "임시 파일", ts, 2, "파일 정리 탭에서 지울 수 있습니다")
	} else {
		add("정리", "임시 파일", ts, 1, "")
	}
	if fexists(sd + `\Windows.old`) {
		add("정리", "이전 Windows 설치", "Windows.old 있음", 2, "파일 정리에서 삭제하면 수 GB를 확보할 수 있습니다")
	} else {
		add("정리", "이전 Windows 설치", "없음", 1, "")
	}

	// 시작 프로그램
	en, hi := 0, 0
	for _, e := range startup {
		if e.Enabled {
			en++
			if e.Impact >= 2 {
				hi++
			}
		}
	}
	if en > 12 {
		add("시작 프로그램", "활성 항목", fmt.Sprintf("%d개 (전체 %d개)", en, len(startup)), 2, "시작 프로그램 탭에서 안 쓰는 항목을 끄세요")
	} else {
		add("시작 프로그램", "활성 항목", fmt.Sprintf("%d개 (전체 %d개)", en, len(startup)), 1, "")
	}
	add("시작 프로그램", "부팅 영향이 큰 항목", fmt.Sprintf("%d개", hi), dgLvIf(hi >= 4), dgIf(hi >= 4, "영향이 큰 항목부터 꺼 보세요"))
	return
}

func dgLv(good bool) int {
	if good {
		return 1
	}
	return 2
}

func dgLvIf(warn bool) int {
	if warn {
		return 2
	}
	return 1
}
