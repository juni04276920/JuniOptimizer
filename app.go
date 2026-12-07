//go:build windows

package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type Item struct {
	T   Tweak
	On  bool
	St  int
	Msg string
}

type Bench struct {
	Avg, Max, Jit float64
	Loss, Procs   int
	FreeMB        float64
	OK            bool
}

type State struct {
	Applied []string `json:"applied"`
	Last    string   `json:"last"`
	Runs    int      `json:"runs"`
	Freed   int64    `json:"freed"`
	Scan    string   `json:"scan"`
}

type App struct {
	mu      sync.Mutex
	logMu   sync.Mutex
	items   []*Item
	page    int
	busy    bool
	status  string
	pct     float64
	cur     int
	j       *Journal
	sh      *Shared
	hasJ    int
	reboot  bool
	popup   string
	popupF  uint32
	bench   []string
	osName  string
	logFile *os.File
	lic     LicState
	st      State
	sys     SysInfo
	sysOK   bool

	clean     []*CleanItem
	cleanBusy bool
	scanned   bool
	start     []*StartupEntry
	startOK   bool
	diag      []DiagRow
	diagBusy  bool
	diagOK    bool
	bloat     []*Bloat
	bloatBusy bool
	bloatOK   bool
	dup       []DupGroup
	dupSel    map[string]bool
	dupBusy   bool
	dupDone   bool
	dupStage  string
	dupProg   float64
	dupCancel atomic.Bool
	gameSel   string
}

func statePath() string { return filepath.Join(dataDir(), "state.json") }

func (a *App) loadState() {
	if b, err := os.ReadFile(statePath()); err == nil {
		json.Unmarshal(b, &a.st)
	}
}

func (a *App) saveState() {
	os.MkdirAll(dataDir(), 0o755)
	b, _ := json.Marshal(a.st)
	os.WriteFile(statePath(), b, 0o644)
}

func (a *App) allowed(it *Item) bool { return !it.T.Prem || a.lic.Premium() }

var A = &App{cur: -1}

func (a *App) init() {
	a.j = loadJournal()
	a.sh = &Shared{}
	a.dupSel = map[string]bool{}
	a.loadState()
	for _, t := range tweaks {
		a.items = append(a.items, &Item{T: t, On: t.Lv < 4}) // Lv4 = 발열/전력 부담이 큰 선택 항목 (기본 꺼짐)
	}
	ord := func(c string) int {
		for i, x := range catOrder {
			if x == c {
				return i
			}
		}
		return 99
	}
	sort.SliceStable(a.items, func(i, j int) bool { return ord(a.items[i].T.Cat) < ord(a.items[j].T.Cat) })
	a.lic = evalCached()
	a.hasJ = a.j.count()
	a.status = "준비 완료"
	if a.hasJ > 0 {
		a.status = fmt.Sprintf("이전 최적화 기록 %d건이 있습니다 — [전체 복원]으로 되돌릴 수 있어요", a.hasJ)
	}
	a.sys = readSysInfo()
	a.sysOK = true
	k := `SOFTWARE\Microsoft\Windows NT\CurrentVersion`
	a.osName = fmt.Sprintf("%s · %s", a.sys.OS, regStr("HKLM", k, "CurrentBuild"))
	// 자동 로그인: 저장된 키가 있으면 서버에 재인증 (실패 시 3회 재시도, 오프라인이면 저장된 토큰 사용)
	if k, _ := loadKey(); k != "" {
		licBusy = !a.lic.OK
		go func() {
			st := checkLicense()
			a.mu.Lock()
			a.lic = st
			licBusy = false
			if st.Premium() && regDWordOf("HKLM", `SYSTEM\CurrentControlSet\Control\Session Manager\kernel`, "GlobalTimerResolutionRequests") == 1 {
				holdTimerRes() // 이전에 적용한 0.5ms 타이머 해상도를 실행 중 계속 유지
			}
			if st.OK {
				a.status = "자동 로그인 완료 — " + st.Chip
			}
			a.mu.Unlock()
			if !st.OK {
				prefillKey()
			}
		}()
	}
}

func (a *App) logLine(f string, x ...interface{}) {
	a.logMu.Lock()
	defer a.logMu.Unlock()
	if a.logFile != nil {
		fmt.Fprintf(a.logFile, "%s  %s\r\n", time.Now().Format("15:04:05"), fmt.Sprintf(f, x...))
	}
}

func (a *App) setStatus(s string) { a.mu.Lock(); a.status = s; a.mu.Unlock() }

func (a *App) openLog(kind string) {
	d := filepath.Join(dataDir(), "logs")
	os.MkdirAll(d, 0o755)
	f, err := os.Create(filepath.Join(d, time.Now().Format("20060102_150405")+"_"+kind+".log"))
	if err == nil {
		a.logFile = f
		a.logLine("Juni optimizer v%s (%s) · %s", appVersion, appBuild, a.osName)
	}
}

func (a *App) closeLog() {
	if a.logFile != nil {
		a.logFile.Close()
		a.logFile = nil
	}
}

func classify(c *C) (int, string) {
	if c.skip != "" {
		return stSkip, c.skip
	}
	extra := ""
	if c.prot > 0 {
		c.note = append(c.note, fmt.Sprintf("시스템 보호 항목 %d개 제외", c.prot))
		if c.chg+c.same == 0 && len(c.errs) == 0 {
			return stSkip, "시스템이 보호하는 항목이라 변경할 수 없음 (정상)"
		}
	}
	if len(c.note) > 0 {
		extra = " · " + strings.Join(c.note, " · ")
	}
	if len(c.errs) > 0 {
		e := firstLine(c.errs[0])
		if c.chg+c.same > 0 {
			return stPartial, fmt.Sprintf("%d개 적용, %d개 실패: %s", c.chg+c.same, len(c.errs), e)
		}
		return stFail, e
	}
	if c.chg > 0 {
		return stOK, fmt.Sprintf("%d개 변경%s", c.chg, extra)
	}
	if c.same > 0 {
		return stSame, "이미 최적 상태" + extra
	}
	return stSkip, "변경할 대상 없음"
}

func (a *App) runOne(it *Item) (st int, msg string, c *C) {
	c = &C{j: a.j, sh: a.sh}
	func() {
		defer func() {
			if r := recover(); r != nil {
				c.fail("내부 오류: %v", r)
			}
		}()
		it.T.Run(c)
	}()
	a.j.save()
	st, msg = classify(c)
	return
}

func laneOf(it *Item) int {
	switch it.T.Cat {
	case cPow:
		return 1
	case cNet:
		return 2
	case cGpu, cSch, cBoot, cSec:
		return 3
	}
	return 0
}

// runItems applies the given tweaks. Premium plans run independent lanes in parallel ("빠른 최적화").
func (a *App) runItems(sel []*Item, label string) {
	a.mu.Lock()
	if a.busy {
		a.mu.Unlock()
		return
	}
	if !a.lic.OK {
		a.status = "라이선스 인증이 필요합니다 — " + a.lic.Msg
		a.mu.Unlock()
		return
	}
	var run []*Item
	locked := 0
	for _, it := range sel {
		if a.allowed(it) {
			run = append(run, it)
			it.St, it.Msg = stPending, ""
		} else {
			locked++
		}
	}
	if len(run) == 0 {
		if locked > 0 {
			a.status = "프리미엄 플랜 전용 항목입니다 — 프리미엄 키로 업그레이드하세요"
		} else {
			a.status = "선택된 항목이 없습니다"
		}
		a.mu.Unlock()
		return
	}
	fast := a.lic.Premium()
	a.busy, a.pct, a.reboot, a.bench = true, 0, false, nil
	a.mu.Unlock()
	defer func() { a.mu.Lock(); a.busy, a.cur = false, -1; a.mu.Unlock() }()

	a.openLog("apply")
	defer a.closeLog()
	a.setStatus("복원 지점 생성 중…")
	if _, err := runPS(`Enable-ComputerRestore -Drive ($env:SystemDrive+'\');New-ItemProperty -Path 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\SystemRestore' -Name SystemRestorePointCreationFrequency -Value 0 -PropertyType DWord -Force|Out-Null;Checkpoint-Computer -Description 'Juni optimizer' -RestorePointType MODIFY_SETTINGS`, 180*time.Second); err != nil {
		a.logLine("복원 지점 생성 실패(계속 진행): %v", err)
	} else {
		a.logLine("복원 지점 생성 완료")
	}
	a.setStatus("기준 성능 측정 중…")
	before := measure()

	var cnt [7]int
	done := 0
	exec := func(it *Item) {
		a.mu.Lock()
		it.St = stRunning
		a.status = fmt.Sprintf("%s 중 (%d/%d) · %s", label, done+1, len(run), it.T.Title)
		a.mu.Unlock()
		st, msg, c := a.runOne(it)
		a.mu.Lock()
		it.St, it.Msg = st, msg
		done++
		cnt[st]++
		a.pct = float64(done) / float64(len(run))
		a.mu.Unlock()
		a.logLine("[%s] %s — %s", stName[st], it.T.Title, msg)
		for _, e := range c.errs {
			a.logLine("    ! %s", e)
		}
	}
	if fast {
		lanes := map[int][]*Item{}
		for _, it := range run {
			lanes[laneOf(it)] = append(lanes[laneOf(it)], it)
		}
		var wg sync.WaitGroup
		for _, l := range lanes {
			wg.Add(1)
			go func(l []*Item) {
				defer wg.Done()
				for _, it := range l {
					exec(it)
				}
			}(l)
		}
		wg.Wait()
	} else {
		for _, it := range run {
			exec(it)
		}
	}
	a.setStatus("결과 측정 중…")
	after := measure()
	a.mu.Lock()
	a.bench = benchLines(before, after)
	a.hasJ = a.j.count()
	a.reboot = true
	have := map[string]bool{}
	for _, t := range a.st.Applied {
		have[t] = true
	}
	for _, it := range run {
		if (it.St == stOK || it.St == stSame || it.St == stPartial) && !have[it.T.Title] {
			a.st.Applied = append(a.st.Applied, it.T.Title)
		}
	}
	a.st.Last, a.st.Runs = time.Now().Format("2006-01-02 15:04"), a.st.Runs+1
	a.saveState()
	extra := ""
	if locked > 0 {
		extra = fmt.Sprintf(" · 프리미엄 전용 %d개 제외", locked)
	}
	a.status = fmt.Sprintf("완료 — 적용 %d · 이미 적용 %d · 일부 %d · 실패 %d · 건너뜀 %d%s  (재부팅하면 완전히 적용됩니다)", cnt[stOK], cnt[stSame], cnt[stPartial], cnt[stFail], cnt[stSkip], extra)
	a.popup = fmt.Sprintf("최적화 완료\n\n적용 %d · 이미 적용 %d · 일부 실패 %d · 실패 %d · 건너뜀 %d%s\n\n항목별 결과는 목록의 상태 칩과 메시지에서 확인하세요.\n일부 항목은 재부팅 후 완전히 적용됩니다.", cnt[stOK], cnt[stSame], cnt[stPartial], cnt[stFail], cnt[stSkip], extra)
	a.popupF = 0x40
	a.mu.Unlock()
}

func indexOf(l []*Item, it *Item) int {
	for i, x := range l {
		if x == it {
			return i
		}
	}
	return -1
}

var stName = [7]string{"대기", "진행", "완료", "이미적용", "일부실패", "실패", "건너뜀"}

func (a *App) restore() {
	a.mu.Lock()
	if a.busy {
		a.mu.Unlock()
		return
	}
	a.busy, a.pct = true, 0
	a.mu.Unlock()
	defer func() { a.mu.Lock(); a.busy = false; a.mu.Unlock() }()
	a.openLog("restore")
	defer a.closeLog()
	a.setStatus("원래 설정으로 복원 중…")
	ok, failed := a.j.restore(func(s string) { a.logLine("%s", s) })
	a.mu.Lock()
	if len(failed) == 0 {
		os.Remove(jpath())
		a.j = &Journal{Meta: map[string]string{}, seen: map[string]bool{}}
		a.sh = &Shared{}
	} else {
		a.j.E = failed
		a.j.save()
	}
	for _, it := range a.items {
		it.St, it.Msg = stPending, ""
	}
	if len(failed) == 0 {
		a.st.Applied = nil
		a.saveState()
	}
	a.hasJ, a.pct, a.bench, a.reboot = a.j.count(), 0, nil, true
	if len(failed) == 0 {
		a.status = fmt.Sprintf("복원 완료 — %d개 항목을 원래대로 되돌렸습니다 (재부팅 권장)", ok)
		a.popup = fmt.Sprintf("복원 완료\n\n%d개 변경 사항을 원래 값으로 되돌렸습니다.\n일부 항목(부팅/서비스)은 재부팅 후 완전히 반영됩니다.", ok)
		a.popupF = 0x40
	} else {
		a.status = fmt.Sprintf("복원 %d건 성공, %d건 실패 — 실패 항목은 다시 시도할 수 있어요", ok, len(failed))
		a.popup = fmt.Sprintf("일부 복원 실패\n\n성공 %d건 / 실패 %d건\n실패 항목은 기록에 남아 있으니 [전체 복원]을 다시 누르면 재시도합니다.\n상세 내용은 로그 폴더를 확인하세요.", ok, len(failed))
		a.popupF = 0x30
	}
	a.mu.Unlock()
}

func (a *App) runBench() {
	a.mu.Lock()
	if a.busy {
		a.mu.Unlock()
		return
	}
	a.busy = true
	a.status = "벤치마크 측정 중… (약 5초)"
	a.mu.Unlock()
	b := measure()
	a.mu.Lock()
	a.bench = []string{fmt.Sprintf("핑(1.1.1.1) 평균 %.1f ms · 최대 %.0f ms", b.Avg, b.Max), fmt.Sprintf("지터 %.1f ms · 손실 %d/12", b.Jit, b.Loss), fmt.Sprintf("프로세스 %d개 · 여유 RAM %.0f MB", b.Procs, b.FreeMB)}
	if !b.OK {
		a.bench[0] = "핑 측정 실패 (인터넷 연결 확인)"
	}
	a.busy = false
	a.status = "벤치마크 완료"
	a.mu.Unlock()
}

func benchLines(b, a Bench) []string {
	l := []string{"핑 측정 실패 (인터넷 연결 확인)", "", ""}
	if b.OK && a.OK {
		l[0] = fmt.Sprintf("핑 평균 %.1f → %.1f ms · 최대 %.0f → %.0f ms", b.Avg, a.Avg, b.Max, a.Max)
		l[1] = fmt.Sprintf("지터 %.1f → %.1f ms · 손실 %d → %d", b.Jit, a.Jit, b.Loss, a.Loss)
	}
	l[2] = fmt.Sprintf("프로세스 %d → %d · 여유 RAM %.0f → %.0f MB", b.Procs, a.Procs, b.FreeMB, a.FreeMB)
	return l
}

var (
	iphlp      = windows.NewLazySystemDLL("iphlpapi.dll")
	pIcmpNew   = iphlp.NewProc("IcmpCreateFile")
	pIcmpSend  = iphlp.NewProc("IcmpSendEcho")
	pIcmpClose = iphlp.NewProc("IcmpCloseHandle")
)

func measure() Bench {
	var b Bench
	b.Procs = procCount()
	_, b.FreeMB = memInfo()
	h, _, _ := pIcmpNew.Call()
	if h == 0 || h == ^uintptr(0) {
		return b
	}
	defer pIcmpClose.Call(h)
	data := []byte("JuniOptimizerPing")
	rep := make([]byte, 256)
	var rt []float64
	for i := 0; i < 12; i++ {
		r, _, _ := pIcmpSend.Call(h, 0x01010101, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), 0, uintptr(unsafe.Pointer(&rep[0])), uintptr(len(rep)), 1000)
		if r > 0 && binary.LittleEndian.Uint32(rep[4:]) == 0 {
			rt = append(rt, float64(binary.LittleEndian.Uint32(rep[8:])))
		}
		time.Sleep(200 * time.Millisecond)
	}
	b.Loss = 12 - len(rt)
	if len(rt) == 0 {
		return b
	}
	var s float64
	for _, v := range rt {
		s += v
		b.Max = math.Max(b.Max, v)
	}
	b.Avg = s / float64(len(rt))
	for _, v := range rt {
		b.Jit += (v - b.Avg) * (v - b.Avg)
	}
	b.Jit = math.Sqrt(b.Jit / float64(len(rt)))
	b.OK = true
	return b
}

func procCount() int {
	s, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(s)
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	n := 0
	for e := windows.Process32First(s, &pe); e == nil; e = windows.Process32Next(s, &pe) {
		n++
	}
	return n
}
