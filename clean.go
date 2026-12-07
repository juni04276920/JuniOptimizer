//go:build windows

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	clShell    = windows.NewLazySystemDLL("shell32.dll")
	clQueryRB  = clShell.NewProc("SHQueryRecycleBinW")
	clEmptyRB  = clShell.NewProc("SHEmptyRecycleBinW")
	clPrivOnce sync.Once
)

// ---------------------------------------------------------------- low level deletion helpers

// clPrivs enables the privileges that let an administrator remove files owned by other accounts.
func clPrivs() {
	clPrivOnce.Do(func() {
		var tok windows.Token
		if windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &tok) != nil {
			return
		}
		defer tok.Close()
		for _, n := range []string{"SeTakeOwnershipPrivilege", "SeBackupPrivilege", "SeRestorePrivilege"} {
			var luid windows.LUID
			p, _ := windows.UTF16PtrFromString(n)
			if windows.LookupPrivilegeValue(nil, p, &luid) != nil {
				continue
			}
			tp := windows.Tokenprivileges{PrivilegeCount: 1}
			tp.Privileges[0] = windows.LUIDAndAttributes{Luid: luid, Attributes: windows.SE_PRIVILEGE_ENABLED}
			windows.AdjustTokenPrivileges(tok, false, &tp, 0, nil, nil)
		}
	})
}

// clLP turns an absolute drive path into a \\?\ long path (no MAX_PATH limit).
func clLP(p string) string {
	if strings.HasPrefix(p, `\\`) || len(p) < 3 || p[1] != ':' {
		return p
	}
	return `\\?\` + filepath.Clean(p)
}

func clDenied(err error) bool { return errors.Is(err, windows.ERROR_ACCESS_DENIED) }
func clGone(err error) bool {
	return errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND)
}

func clAbsent(p *uint16) bool {
	_, err := windows.GetFileAttributes(p)
	return err != nil && clGone(err)
}

// clForceDelete deletes with backup/restore semantics (SeRestorePrivilege grants DELETE access regardless of the ACL).
func clForceDelete(p *uint16) bool {
	h, err := windows.CreateFile(p, windows.DELETE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_DELETE_ON_CLOSE, 0)
	if err != nil {
		return false
	}
	windows.CloseHandle(h)
	return clAbsent(p)
}

// clDeleteOne removes one file / empty directory / link. nil means it is really gone.
func clDeleteOne(path string) error {
	p, err := windows.UTF16PtrFromString(clLP(path))
	if err != nil {
		return err
	}
	attr, err := windows.GetFileAttributes(p)
	if err != nil {
		if clGone(err) {
			return nil
		}
		attr = 0
	}
	rm := func() error {
		if attr&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
			return windows.RemoveDirectory(p)
		}
		return windows.DeleteFile(p)
	}
	e := rm()
	if e == nil || clGone(e) {
		return nil
	}
	if attr&(windows.FILE_ATTRIBUTE_READONLY|windows.FILE_ATTRIBUTE_SYSTEM|windows.FILE_ATTRIBUTE_HIDDEN) != 0 || clDenied(e) {
		windows.SetFileAttributes(p, windows.FILE_ATTRIBUTE_NORMAL)
		if e = rm(); e == nil || clGone(e) {
			return nil
		}
	}
	if clDenied(e) && clForceDelete(p) {
		return nil
	}
	return e
}

// clGrant takes ownership and grants Administrators full control (only ever called for cleanup targets).
func clGrant(p string) {
	st, err := os.Stat(p)
	if err != nil {
		return
	}
	ta := []string{"/F", p}
	ia := []string{p, "/grant", "*S-1-5-32-544:F", "/C", "/Q"}
	if st.IsDir() {
		ta = append(ta, "/R", "/D", "Y")
		ia = append(ia, "/T")
	}
	runCmd(180*time.Second, "takeown", ta...)
	runCmd(180*time.Second, "icacls", ia...)
}

func clExists(p string) bool { _, err := os.Lstat(p); return err == nil }

// ---------------------------------------------------------------- target walking

type clTarget struct {
	root    string
	pats    []string      // base-name patterns; nil = everything below root
	minAge  time.Duration // only files older than this
	recurse bool          // with pats: descend into subdirectories
	limit   time.Duration // 측정 시간 제한 (0 = 무제한) — Windows.old 처럼 파일이 매우 많은 폴더용
}

type clStat struct {
	freed, files   int64
	failed, denied int
	cut            bool // limit 초과로 측정을 중단함 (freed 는 최소값)
}

func clMatch(t *clTarget, name string, mt time.Time) bool {
	if t.minAge > 0 && time.Since(mt) < t.minAge {
		return false
	}
	if t.pats == nil {
		return true
	}
	ln := strings.ToLower(name)
	for _, pt := range t.pats {
		if ok, _ := filepath.Match(strings.ToLower(pt), ln); ok {
			return true
		}
	}
	return false
}

// clWalk measures (del=false) or removes (del=true) what the target covers. freed only counts files that are verifiably gone.
func clWalk(t clTarget, del bool) (st clStat) {
	root := t.root
	fi, err := os.Lstat(root)
	if err != nil {
		return
	}
	if fi.Mode()&os.ModeSymlink != 0 || fi.Mode()&os.ModeIrregular != 0 {
		if r, e := filepath.EvalSymlinks(root); e == nil {
			root = r
			if fi, err = os.Lstat(root); err != nil {
				return
			}
		}
	}
	one := func(p string, size int64) {
		st.files++
		if !del {
			st.freed += size
			return
		}
		if e := clDeleteOne(p); e == nil {
			st.freed += size
		} else {
			st.failed++
			if clDenied(e) {
				st.denied++
			}
		}
	}
	if !fi.IsDir() {
		if clMatch(&t, fi.Name(), fi.ModTime()) {
			one(root, fi.Size())
		}
		return
	}
	wr := clLP(root)
	var dirs []string
	var dl time.Time
	if t.limit > 0 {
		dl = time.Now().Add(t.limit)
	}
	filepath.WalkDir(wr, func(p string, d fs.DirEntry, err error) error {
		if !dl.IsZero() && time.Now().After(dl) {
			st.cut = true
			return fs.SkipAll
		}
		if err != nil {
			if d != nil || p != wr {
				st.failed++
				if clDenied(err) {
					st.denied++
				}
			}
			return nil
		}
		if d.IsDir() {
			if p != wr {
				if t.pats != nil && !t.recurse {
					return fs.SkipDir
				}
				if del && t.pats == nil && t.minAge == 0 {
					dirs = append(dirs, p)
				}
			}
			return nil
		}
		info, ie := d.Info()
		if ie != nil {
			return nil
		}
		if !clMatch(&t, d.Name(), info.ModTime()) {
			return nil
		}
		var sz int64
		if info.Mode().IsRegular() {
			sz = info.Size()
		}
		one(p, sz)
		return nil
	})
	for i := len(dirs) - 1; i >= 0; i-- {
		clDeleteOne(dirs[i]) // only succeeds when emptied
	}
	return
}

// clClean empties a target robustly: pass, (grant ownership if access was denied) pass, (short sleep) pass.
func clClean(t clTarget, allowGrant bool) (freed int64, failed int) {
	if !clExists(t.root) {
		return
	}
	st := clWalk(t, true)
	freed = st.freed
	if st.failed > 0 {
		if st.denied > 0 && allowGrant {
			clGrant(t.root)
		} else {
			time.Sleep(400 * time.Millisecond)
		}
		st = clWalk(t, true)
		freed += st.freed
		if st.failed > 0 {
			time.Sleep(700 * time.Millisecond)
			st = clWalk(t, true)
			freed += st.freed
		}
	}
	return freed, st.failed
}

// delTree removes everything below root (and root itself unless keepRoot). Never aborts on a single failure.
// Kept for games.go; it does not change ownership/ACLs.
func delTree(root string, keepRoot bool) (freed int64, skipped int) {
	clPrivs()
	freed, skipped = clClean(clTarget{root: root}, false)
	if !keepRoot && skipped == 0 {
		clDeleteOne(root)
	}
	return
}

// ---------------------------------------------------------------- services

func clSvcRunning(name string) bool {
	m, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return false
	}
	defer windows.CloseServiceHandle(m)
	n, _ := windows.UTF16PtrFromString(name)
	s, err := windows.OpenService(m, n, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return false
	}
	defer windows.CloseServiceHandle(s)
	var st windows.SERVICE_STATUS
	if windows.QueryServiceStatus(s, &st) != nil {
		return false
	}
	return st.CurrentState != windows.SERVICE_STOPPED
}

func clSvcStop(name string) {
	stopSvc(name)
	for i := 0; i < 50 && clSvcRunning(name); i++ {
		time.Sleep(200 * time.Millisecond)
	}
}

func clSvcStart(name string) {
	m, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return
	}
	defer windows.CloseServiceHandle(m)
	n, _ := windows.UTF16PtrFromString(name)
	s, err := windows.OpenService(m, n, windows.SERVICE_START|windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return
	}
	defer windows.CloseServiceHandle(s)
	windows.StartService(s, 0, nil)
}

// ---------------------------------------------------------------- items

type CleanItem struct {
	ID, Title, Desc string
	Size            int64 // bytes found by scan (-1 = unknown)
	Sel             bool  // default checked
	Warn            bool  // irreversible/dangerous
	Done            bool
	Freed           int64
	Err             string
	Approx          bool // 스캔 크기가 일부만 계산된 값(최소값)
	targets         []clTarget
	kind            int // 0 targets, 1 old windows, 2 recycle bin, 3 component store
}

func clBrowserDirs() (ts []clTarget) {
	la := os.Getenv("LOCALAPPDATA")
	for _, ud := range []string{`Google\Chrome\User Data`, `Microsoft\Edge\User Data`, `BraveSoftware\Brave-Browser\User Data`, `Naver\Naver Whale\User Data`} {
		root := filepath.Join(la, ud)
		ents, _ := os.ReadDir(root)
		for _, e := range ents {
			if e.IsDir() && (e.Name() == "Default" || strings.HasPrefix(e.Name(), "Profile ")) {
				for _, s := range []string{"Cache", "Code Cache", "GPUCache", `Service Worker\CacheStorage`} {
					ts = append(ts, clTarget{root: filepath.Join(root, e.Name(), s)})
				}
			}
		}
	}
	m, _ := filepath.Glob(filepath.Join(la, `Mozilla\Firefox\Profiles\*\cache2`))
	for _, d := range m {
		ts = append(ts, clTarget{root: d})
	}
	return
}

// clDedupe drops duplicate targets and targets nested inside another full-wipe target.
func clDedupe(ts []clTarget) []clTarget {
	key := func(p string) string { return strings.ToLower(filepath.Clean(p)) }
	var out []clTarget
	for i, t := range ts {
		k, skip := key(t.root), false
		for j, o := range ts {
			if i == j || o.pats != nil || o.minAge > 0 {
				continue
			}
			ok := key(o.root)
			if ok == k && (j < i || t.pats != nil || t.minAge > 0) || strings.HasPrefix(k, ok+`\`) {
				skip = true
				break
			}
		}
		if !skip {
			out = append(out, t)
		}
	}
	return out
}

func clAll(paths ...string) (ts []clTarget) {
	for _, p := range paths {
		if p != "" {
			ts = append(ts, clTarget{root: p})
		}
	}
	return
}

func clRBInfo() (size int64, ok bool) {
	var b [32]byte
	// SHQUERYRBINFO is packed (20 bytes); retry with the padded 24-byte layout for safety.
	binary.LittleEndian.PutUint32(b[:], 20)
	if r, _, _ := clQueryRB.Call(0, uintptr(unsafe.Pointer(&b[0]))); r == 0 {
		return int64(binary.LittleEndian.Uint64(b[4:])), true
	}
	b = [32]byte{}
	binary.LittleEndian.PutUint32(b[:], 24)
	if r, _, _ := clQueryRB.Call(0, uintptr(unsafe.Pointer(&b[0]))); r == 0 {
		return int64(binary.LittleEndian.Uint64(b[8:])), true
	}
	return 0, false
}

func clFreeSpace(root string) int64 {
	p, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return 0
	}
	var f, t, a uint64
	if windows.GetDiskFreeSpaceEx(p, &f, &t, &a) != nil {
		return 0
	}
	return int64(a)
}

func scanClean() []*CleanItem {
	clPrivs()
	la, pd, sysd := os.Getenv("LOCALAPPDATA"), os.Getenv("ProgramData"), os.Getenv("SystemDrive")
	if sysd == "" {
		sysd = "C:"
	}
	win := os.Getenv("SystemRoot")
	if win == "" {
		win = sysd + `\Windows`
	}
	ex := filepath.Join(la, `Microsoft\Windows\Explorer`)
	its := []*CleanItem{
		{ID: "temp", Title: "임시 파일", Desc: "사용자·시스템 Temp 폴더", Sel: true,
			targets: clDedupe(clAll(os.TempDir(), filepath.Join(la, "Temp"), win+`\Temp`))},
		{ID: "winupdate", Title: "Windows 업데이트 찌꺼기", Desc: "다운로드 캐시 · 배달 최적화 캐시 · 업데이트 로그", Sel: true,
			targets: clAll(win+`\SoftwareDistribution\Download`, win+`\ServiceProfiles\NetworkService\AppData\Local\Microsoft\Windows\DeliveryOptimization\Cache`, win+`\Logs\WindowsUpdate`)},
		{ID: "oldwin", Title: "이전 Windows 설치 파일", Desc: "Windows.old · 업그레이드 임시 폴더 — 삭제하면 이전 버전으로 되돌릴 수 없음", Warn: true, kind: 1,
			targets: clAll(sysd+`\Windows.old`, sysd+`\$Windows.~BT`, sysd+`\$WINDOWS.~WS`, sysd+`\$WinREAgent`)},
		{ID: "dumps", Title: "크래시 덤프 · 오류 보고서", Desc: "Minidump · MEMORY.DMP · LiveKernelReports · WER 보고서", Sel: true,
			targets: clAll(win+`\Minidump`, win+`\MEMORY.DMP`, win+`\LiveKernelReports`, filepath.Join(la, "CrashDumps"),
				pd+`\Microsoft\Windows\WER\ReportArchive`, pd+`\Microsoft\Windows\WER\ReportQueue`, filepath.Join(la, `Microsoft\Windows\WER`))},
		{ID: "logs", Title: "시스템 로그", Desc: "CBS · DISM · 설치(Panther) 로그", Sel: true, targets: []clTarget{
			{root: win + `\Logs\CBS`, pats: []string{"*.log", "*.cab"}, minAge: 24 * time.Hour},
			{root: win + `\Logs\DISM`},
			{root: win + `\Panther`, pats: []string{"*.log"}, recurse: true}}},
		{ID: "thumbs", Title: "썸네일 · 아이콘 캐시", Desc: "탐색기 미리보기 캐시 (다시 자동 생성됨)", Sel: true,
			targets: []clTarget{{root: ex, pats: []string{"thumbcache_*.db", "iconcache_*.db"}}}},
		{ID: "shader", Title: "셰이더 캐시", Desc: "DirectX · NVIDIA · AMD (게임 첫 실행 때 다시 생성되어 잠깐 느릴 수 있음)",
			targets: clAll(filepath.Join(la, "D3DSCache"), filepath.Join(la, `NVIDIA\DXCache`), filepath.Join(la, `NVIDIA\GLCache`),
				pd+`\NVIDIA Corporation\NV_Cache`, filepath.Join(la, `AMD\DxCache`), filepath.Join(la, `AMD\GLCache`))},
		{ID: "browser", Title: "브라우저 캐시", Desc: "Chrome · Edge · Brave · Whale · Firefox 캐시만 삭제 (쿠키·기록·비밀번호는 유지)", targets: clBrowserDirs()},
		{ID: "recycle", Title: "휴지통", Desc: "모든 드라이브의 휴지통 비우기 (복구 불가)", Sel: true, kind: 2},
		{ID: "compstore", Title: "구성 요소 저장소 정리 (DISM)", Desc: "WinSxS의 이전 업데이트 구성 요소 정리 — 수 분 소요", kind: 3},
	}
	var wg sync.WaitGroup
	for _, it := range its {
		wg.Add(1)
		go func(it *CleanItem) {
			defer wg.Done()
			defer func() {
				if recover() != nil {
					it.Size = -1
				}
			}()
			switch it.kind {
			case 0, 1:
				for _, t := range it.targets {
					if it.kind == 1 {
						t.limit = 8 * time.Second // Windows.old 는 파일이 수십만 개 — 크기 측정은 8초만
					}
					st := clWalk(t, false)
					it.Size += st.freed
					if st.cut {
						it.Approx = true
					}
				}
			case 2:
				it.Size, _ = clRBInfo()
			case 3:
				it.Size = -1
			}
		}(it)
	}
	wg.Wait()
	return its
}

func runClean(it *CleanItem, logf func(string)) {
	log := func(s string) {
		if logf != nil {
			func() { defer func() { recover() }(); logf(s) }()
		}
	}
	defer func() {
		if r := recover(); r != nil {
			it.Err = fmt.Sprintf("내부 오류: %v", r)
		}
		it.Done = true
	}()
	clPrivs()
	it.Freed, it.Err = 0, ""
	skipped := 0
	log("[정리] " + it.Title + " 시작")
	switch it.kind {
	case 0:
		if it.ID == "winupdate" {
			var was []string
			for _, s := range []string{"wuauserv", "bits", "dosvc"} {
				if clSvcRunning(s) {
					was = append(was, s)
				}
			}
			defer func() {
				for _, s := range was {
					clSvcStart(s)
					log("서비스 다시 시작: " + s)
				}
			}()
			for _, s := range was {
				log("서비스 중지: " + s)
				clSvcStop(s)
			}
		}
		for _, t := range it.targets {
			f, fail := clClean(t, true)
			it.Freed += f
			skipped += fail
		}
		if it.Freed == 0 && skipped == 0 {
			it.Err = "정리할 파일이 없음"
		}
	case 1:
		sd := os.Getenv("SystemDrive")
		if sd == "" {
			sd = "C:"
		}
		b := clFreeSpace(sd + `\`)
		removed := 0
		for _, t := range it.targets {
			if !clExists(t.root) {
				continue
			}
			log("삭제 중: " + t.root + " (빠른 삭제 — 파일이 많으면 수 분 걸릴 수 있음, 창을 닫지 마세요)")
			if clFastPurge(t.root, log) {
				removed++
				log("삭제 완료: " + t.root)
			} else {
				skipped++
			}
		}
		if a := clFreeSpace(sd + `\`); a > b {
			it.Freed = a - b
		}
		if removed == 0 && skipped == 0 {
			it.Err = "삭제할 폴더가 없음"
		} else if skipped == 0 {
			it.Err = "삭제 완료"
		}
	case 2:
		before, ok := clRBInfo()
		r, _, _ := clEmptyRB.Call(0, 0, 7) // NOCONFIRMATION|NOPROGRESSUI|NOSOUND
		after, ok2 := clRBInfo()
		switch {
		case ok && ok2 && before > after:
			it.Freed = before - after
		case ok && !ok2 && r == 0:
			it.Freed = before
		}
		if r != 0 && it.Freed == 0 && before > 0 {
			it.Err = "휴지통을 비우지 못함"
		} else if it.Freed == 0 {
			it.Err = "휴지통이 이미 비어 있음"
		}
	case 3:
		sd := os.Getenv("SystemDrive")
		if sd == "" {
			sd = "C:"
		}
		b := clFreeSpace(sd + `\`)
		log("DISM 구성 요소 정리 중 (수 분 걸릴 수 있음 — 창을 닫지 마세요)")
		stopHB := make(chan struct{})
		go func() { // 진행 중임을 로그로 남김 (30초마다)
			t0 := time.Now()
			tk := time.NewTicker(30 * time.Second)
			defer tk.Stop()
			for {
				select {
				case <-stopHB:
					return
				case <-tk.C:
					log(fmt.Sprintf("DISM 진행 중… %d초 경과", int(time.Since(t0).Seconds())))
				}
			}
		}()
		dout, err := runCmd(40*time.Minute, "dism.exe", "/Online", "/Cleanup-Image", "/StartComponentCleanup")
		close(stopHB)
		if err != nil {
			it.Err = "DISM 실행 실패: " + firstLine(err.Error())
			if strings.Contains(dout, "0x800f0806") || strings.Contains(dout, "pending") {
				it.Err = "DISM 실패: 재부팅 대기 중인 업데이트가 있습니다 — 재부팅 후 다시 시도하세요"
			}
		} else {
			if a := clFreeSpace(sd + `\`); a > b {
				it.Freed = a - b
			}
			it.Err = "구성 요소 정리 완료"
		}
	}
	if skipped > 0 {
		it.Err = fmt.Sprintf("%d개 파일은 사용 중이라 건너뜀", skipped)
		if it.kind == 1 {
			it.Err = fmt.Sprintf("%d개 폴더는 일부 남음 (시스템이 사용 중 — 재부팅 후 다시 시도)", skipped)
		}
	}
	extra := ""
	if it.Err != "" {
		extra = " · " + it.Err
	}
	log(fmt.Sprintf("[정리] %s — %.1f MB 확보%s", it.Title, float64(it.Freed)/1048576, extra))
}

// ---------------------------------------------------------------- debloat (Appx)

type Bloat struct {
	Pkg, Name, Note string
	Sel             bool
	Done            bool
	Msg             string
}

var bloatDB = []struct{ pkg, name, note string }{
	{"Microsoft.BingNews", "Microsoft 뉴스", ""}, {"Microsoft.BingWeather", "날씨", ""}, {"Microsoft.GetHelp", "도움 받기", ""}, {"Microsoft.Getstarted", "팁", ""},
	{"Microsoft.Microsoft3DViewer", "3D 뷰어", ""}, {"Microsoft.MicrosoftOfficeHub", "Office 허브", ""}, {"Microsoft.MicrosoftSolitaireCollection", "솔리테어 컬렉션", ""},
	{"Microsoft.MixedReality.Portal", "혼합 현실 포털", ""}, {"Microsoft.People", "피플", ""}, {"Microsoft.SkypeApp", "Skype", ""}, {"Microsoft.Todos", "Microsoft To Do", ""},
	{"Microsoft.WindowsFeedbackHub", "피드백 허브", ""}, {"Microsoft.WindowsMaps", "지도", ""}, {"Microsoft.YourPhone", "휴대폰 연결", ""}, {"Microsoft.ZuneMusic", "Groove 음악 / 미디어 플레이어", ""},
	{"Microsoft.ZuneVideo", "영화 및 TV", ""}, {"Microsoft.PowerAutomateDesktop", "Power Automate", ""}, {"Clipchamp.Clipchamp", "Clipchamp", ""}, {"Microsoft.549981C3F5F10", "Cortana", ""},
	{"microsoft.windowscommunicationsapps", "메일 · 캘린더", ""}, {"Microsoft.OneConnect", "모바일 요금제", ""}, {"MicrosoftTeams", "Teams (개인용)", ""},
	{"Microsoft.XboxApp", "Xbox 앱", "Game Pass 사용 시 유지"}, {"Microsoft.XboxGamingOverlay", "Xbox Game Bar", "Game Pass 사용 시 유지"}, {"Microsoft.XboxGameOverlay", "Xbox 게임 오버레이", "Game Pass 사용 시 유지"},
}

func scanBloat() []*Bloat {
	var names []string
	for _, b := range bloatDB {
		names = append(names, psq(b.pkg))
	}
	out, _ := runPS(`$ErrorActionPreference='SilentlyContinue';Get-AppxPackage -AllUsers|Where-Object{@(`+strings.Join(names, ",")+`) -contains $_.Name}|ForEach-Object{$_.Name}|Sort-Object -Unique;exit 0`, 90*time.Second)
	have := map[string]bool{}
	for _, l := range strings.Split(out, "\n") {
		have[strings.ToLower(strings.TrimSpace(l))] = true
	}
	var r []*Bloat
	for _, b := range bloatDB {
		if have[strings.ToLower(b.pkg)] {
			r = append(r, &Bloat{Pkg: b.pkg, Name: b.name, Note: b.note, Sel: b.note == ""})
		}
	}
	return r
}

func removeBloat(b *Bloat) {
	defer func() { b.Done = true }()
	_, err := runPS(`Get-AppxPackage -AllUsers -Name `+psq(b.Pkg)+`|Remove-AppxPackage -AllUsers -ErrorAction Stop;exit 0`, 180*time.Second)
	if err != nil {
		_, err = runPS(`Get-AppxPackage -Name `+psq(b.Pkg)+`|Remove-AppxPackage -ErrorAction Stop;exit 0`, 180*time.Second)
	}
	if err != nil {
		b.Msg = "제거 실패: " + firstLine(err.Error())
	} else {
		b.Msg = "제거됨 (Microsoft Store에서 재설치 가능)"
	}
}
