//go:build windows

package main

import (
	"fmt"
	"math"
	"strings"
	"sync/atomic"
	"time"

	"valotune/internal/lic"
)

const (
	pgDash = iota
	pgOpt
	pgGame
	pgClean
	pgDup
	pgStart
	pgBloat
	pgDiag
	pgLic
	nPages
)

type navDef struct {
	name, icon string
	prem       bool
}

var navs = [nPages]navDef{
	{"대시보드", "", false}, {"Windows 최적화", "", false}, {"게임 최적화", "", true}, {"파일 정리", "", false}, {"중복 파일", "", true},
	{"시작 프로그램", "", false}, {"블로트웨어 제거", "", false}, {"시스템 검사", "", false}, {"라이선스", "", false},
}

var pageSub = [nPages]string{
	"내 PC 상태를 한눈에 확인하고 원클릭으로 최적화합니다", "윈도우 기본 설정부터 고급 튜닝까지 항목별로 적용 · 언제든 복원", "게임별 전용 최적화와 모든 게임에 적용되는 유니버셜 모드",
	"임시 파일 · 윈도우 업데이트 찌꺼기 · 이전 Windows · 크래시 덤프를 스캔하고 정리", "같은 내용의 파일을 찾아 휴지통으로 정리 (삭제는 항상 복구 가능)", "부팅 시 자동 실행되는 프로그램을 켜고 끕니다",
	"잘 쓰지 않는 기본 앱을 선택해서 제거합니다", "PC 상태를 점검하고 개선 방법을 알려드립니다", "플랜 · 하드웨어 코드 · 키 등록",
}

var (
	gamesReady atomic.Bool
	devID      = ""
	keyMask    = ""
	curRows    []rowDef
)

type rowDef struct {
	hdr bool
	cat string
	n   int
	it  *Item
	i   int // generic index into a page-specific slice
}

func statusColor(st int) uint32 {
	switch st {
	case stRunning:
		return cCyan
	case stOK:
		return cOK
	case stSame:
		return cSameC
	case stPartial:
		return cPartC
	case stFail:
		return cFailC
	case stSkip:
		return cSkipC
	}
	return cDim
}

func lvCol(lv int) uint32 {
	switch lv {
	case 1:
		return cOK
	case 2:
		return cSkipC
	case 3:
		return cFailC
	}
	return cDim
}

func fmtSize(n int64) string {
	switch {
	case n < 0:
		return "측정 불가"
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	}
	return fmt.Sprintf("%d B", n)
}

func (u *ui) hitClip(r rect, id int) {
	v := u.vp
	x0, y0, x1, y1 := max(r.x, v.x), max(r.y, v.y), min(r.x+r.w, v.x+v.w), min(r.y+r.h, v.y+v.h)
	if x1 > x0 && y1 > y0 {
		u.hits = append(u.hits, hit{rect{x0, y0, x1 - x0, y1 - y0}, id})
	}
}

func (u *ui) bar(r rect, frac float64) {
	b := &u.bb
	b.rr(r.x, r.y, r.w, r.h, float64(r.h)/2, 0xFFFFFF, 0xFFFFFF, 0.10, false)
	w := int(float64(r.w) * math.Max(0, math.Min(1, frac)))
	if w > r.h {
		b.rr(r.x, r.y, w, r.h, float64(r.h)/2, cViolet, 0x22D3EE, 0.95, false)
	} else if w > 0 {
		b.rr(r.x, r.y, r.h, r.h, float64(r.h)/2, cViolet, cViolet, 0.95, false)
	}
}

func (u *ui) head(ct rect, title, sub string) {
	s := u.s
	u.txt(title, rect{ct.x + s(6), ct.y, ct.w - s(12), s(34)}, fBig, cText, dtL)
	u.txt(sub, rect{ct.x + s(6), ct.y + s(36), ct.w - s(12), s(22)}, fSmall, cMuted, dtL)
}

func (u *ui) label(txt string, r rect, c uint32) { u.txt(txt, r, fSmall, c, dtL) }

// ---------------------------------------------------------------------------------------------------------- frame

func (u *ui) render() {
	A.mu.Lock()
	defer A.mu.Unlock()
	keyVisible = false // 입력칸이 이번 프레임에 그려질 때만 키 입력을 받는다
	b := &u.bb
	s := u.s
	if u.needBake {
		u.bake(append([]rect(nil), u.cards...))
		u.needBake = false
	}
	copy(b.pix, u.layer)
	b.noclip()
	for _, p := range u.parts {
		a := 0.16 + 0.14*math.Sin(u.t*1.3+p.ph)
		b.disc(p.x*float64(u.w), p.y*float64(u.h), p.r*u.sc, p.col, a)
	}
	u.hits, u.ops, u.cards = u.hits[:0], u.ops[:0], u.cards[:0]

	// content first (so hits of the chrome win), then chrome
	ct := rect{s(236), s(54), u.w - s(236) - s(14), u.h - s(68)}
	switch {
	case A.page == pgLic:
		u.pageLic(ct)
	case !A.lic.OK:
		u.lockCard(ct, "라이선스 인증이 필요합니다", A.lic.Msg)
	case navs[A.page].prem && !A.lic.Premium():
		u.head(ct, navs[A.page].name, pageSub[A.page])
		u.lockCard(ct, "프리미엄 전용 기능입니다", "현재 "+A.lic.Chip+" — 프리미엄 키를 등록하면 바로 사용할 수 있습니다")
	default:
		switch A.page {
		case pgDash:
			u.pageDash(ct)
		case pgOpt, pgGame:
			u.pageOpt(ct)
		case pgClean:
			u.pageClean(ct)
		case pgDup:
			u.pageDup(ct)
		case pgStart:
			u.pageStart(ct)
		case pgBloat:
			u.pageBloat(ct)
		case pgDiag:
			u.pageDiag(ct)
		}
	}
	u.chrome()
	if len(u.cards) != len(u.baked) {
		u.needBake = true
	}
	u.flush()
}

func (u *ui) chrome() {
	b := &u.bb
	s := u.s
	// title bar (blends with the background)
	u.logo(s(16), s(9), s(28))
	u.txt("Juni Optimizer", rect{s(54), s(9), s(190), s(28)}, fBold, cText, dtL)
	cw := u.tw(fChip, A.lic.Chip) + s(26)
	col := uint32(cDim)
	if A.lic.OK {
		col = cCyan
		if A.lic.Premium() {
			col = 0xF0ABFC
		}
	}
	vx := s(54) + u.tw(fBold, "Juni Optimizer") + s(10)
	vt := "v" + appVersion
	vw := u.tw(fSmall, vt)
	u.txt(vt, rect{vx, s(13), vw + s(4), s(22)}, fSmall, cMuted, dtL)
	u.chip(rect{vx + vw + s(14), s(13), cw, s(22)}, A.lic.Chip, col)
	for i, g := range []string{"", ""} {
		r := rect{u.w - s(46)*(2-i), 0, s(46), s(42)}
		id := 9001 + i
		if u.hover == id {
			if i == 1 {
				b.rr(r.x, r.y, r.w, r.h, 0, 0xE81123, 0xE81123, 0.85, false)
			} else {
				b.rr(r.x, r.y, r.w, r.h, 0, 0xFFFFFF, 0xFFFFFF, 0.12, false)
			}
		}
		u.txt(g, r, fIcon, cText, dtC)
		u.hits = append(u.hits, hit{r, id})
	}
	// sidebar
	sb := rect{s(14), s(54), s(208), u.h - s(68)}
	u.card(sb)
	for i := 0; i < nPages; i++ {
		r := rect{sb.x + s(10), sb.y + s(12) + i*s(44), sb.w - s(20), s(40)}
		act := A.page == i
		if act {
			b.rr(r.x, r.y, r.w, r.h, float64(s(12)), cViolet, cPink, 0.42, false)
			b.stroke(r.x, r.y, r.w, r.h, float64(s(12)), 0xFFFFFF, 0.30)
		} else if u.hover == 100+i {
			b.rr(r.x, r.y, r.w, r.h, float64(s(12)), 0xFFFFFF, 0xFFFFFF, 0.08, false)
		}
		c := uint32(cMuted)
		if act {
			c = 0xFFFFFF
		}
		u.txt(navs[i].icon, rect{r.x + s(8), r.y, s(30), r.h}, fIcon, c, dtC)
		u.txt(navs[i].name, rect{r.x + s(42), r.y, r.w - s(46), r.h}, fBtn, c, dtL)
		if navs[i].prem {
			pc := uint32(0xF0ABFC)
			if !A.lic.Premium() {
				pc = cDim
			}
			u.chip(rect{r.x + r.w - s(40), r.y + s(10), s(34), s(20)}, "PRO", pc)
		}
		u.hits = append(u.hits, hit{r, 100 + i})
	}
	u.txt("Made by Jurim(@quraito)", rect{sb.x, sb.y + sb.h - s(34), sb.w, s(20)}, fSmall, cDim, dtC)
}

func (u *ui) lockCard(ct rect, title, msg string) {
	s := u.s
	w, h := min(s(640), ct.w-s(20)), s(440)
	r := rect{ct.x + (ct.w-w)/2, max(ct.y+s(70), ct.y+(ct.h-h)/2), w, h}
	u.card(r)
	col := uint32(cMuted)
	if licBusy {
		title, msg = "자동 로그인 중…", "저장된 라이선스 키로 서버에 인증하고 있습니다"
	} else if A.lic.Msg != "" && !strings.Contains(msg, "입력해 주세요") && !strings.Contains(msg, "키를 등록하면") {
		col = cFailC
	}
	u.txt("\ue72e", rect{r.x, r.y + s(18), r.w, s(40)}, fIcon, cAccent, dtC)
	u.txt(title, rect{r.x, r.y + s(62), r.w, s(34)}, fBig, cText, dtC)
	u.txt(msg, rect{r.x + s(30), r.y + s(100), r.w - s(60), s(44)}, fBody, col, dtWC)
	u.label("라이선스 키", rect{r.x + s(40), r.y + s(156), s(200), s(20)}, cDim)
	u.keyField(rect{r.x + s(40), r.y + s(180), r.w - s(80), s(54)})
	lb := "인증하기"
	if keyBusy {
		lb = "확인 중…"
	}
	bw := s(210) + s(12) + s(150)
	bx := r.x + (r.w-bw)/2
	u.button(rect{bx, r.y + s(252), s(210), s(46)}, lb, idKeySubmit, true, keyOK())
	u.button(rect{bx + s(222), r.y + s(252), s(150), s(46)}, "붙여넣기", idKeyPaste, false, keyOK())
	u.bb.rr(r.x+s(40), r.y+s(322), r.w-s(80), 1, 0, 0xFFFFFF, 0xFFFFFF, 0.14, false)
	u.txt("내 하드웨어 코드 (구매자 확인용)", rect{r.x, r.y + s(334), r.w, s(20)}, fSmall, cDim, dtC)
	u.txt(devText(), rect{r.x, r.y + s(356), r.w, s(26)}, fBold, cAccent, dtC)
	u.button(rect{r.x + r.w/2 - s(95), r.y + s(388), s(190), s(36)}, "하드웨어 코드 복사", 16, false, true)
}

func devText() string {
	if devID == "" {
		return "계산 중…"
	}
	return devID
}

// ---------------------------------------------------------------------------------------------------------- dashboard

func (u *ui) ringCard(c rect, title string, frac float64, big, sub, foot string, c1, c2 uint32) {
	s := u.s
	u.card(c)
	u.txt(title, rect{c.x + s(18), c.y + s(14), c.w - s(36), s(22)}, fBold, cText, dtL)
	cx, cy := float64(c.x+c.w/2), float64(c.y+s(108))
	u.bb.ring(cx, cy, float64(s(58)), float64(s(11)), frac, c1, c2)
	u.txt(big, rect{c.x, int(cy) - s(26), c.w, s(34)}, fNum, cText, dtC)
	u.txt(sub, rect{c.x, int(cy) + s(8), c.w, s(20)}, fSmall, cMuted, dtC)
	u.txt(foot, rect{c.x + s(14), c.y + c.h - s(34), c.w - s(28), s(22)}, fSmall, cDim, dtC)
}

func (u *ui) statCard(c rect, tag, val, foot string, col uint32) {
	s := u.s
	u.card(c)
	u.chip(rect{c.x + c.w - s(86), c.y + s(10), s(74), s(20)}, tag, col)
	u.txt(val, rect{c.x + s(18), c.y + s(14), c.w - s(100), s(34)}, fBig, col, dtL)
	u.txt(foot, rect{c.x + s(18), c.y + s(52), c.w - s(30), s(22)}, fSmall, cMuted, dtL)
}

func (a *App) globalItems() (n, applied int) {
	have := map[string]bool{}
	for _, t := range a.st.Applied {
		have[t] = true
	}
	for _, it := range a.items {
		if it.T.Game == "" && a.allowed(it) {
			n++
			if have[it.T.Title] {
				applied++
			}
		}
	}
	return
}

func (u *ui) pageDash(ct rect) {
	s := u.s
	g := s(12)
	u.head(ct, "대시보드", pageSub[pgDash])
	cw := (ct.w - 2*g) / 3
	y0 := ct.y + s(66)
	h1 := s(196)
	n, ap := A.globalItems()
	frac := 0.0
	if n > 0 {
		frac = float64(ap) / float64(n)
	}
	u.ringCard(rect{ct.x, y0, cw, h1}, "적용된 최적화", frac, fmt.Sprintf("%d / %d", ap, n), fmt.Sprintf("%d%%", int(frac*100+.5)), "현재 플랜에서 적용 가능한 항목 비율", cViolet, 0x22D3EE)
	last, days := "기록 없음", -1
	if t, err := time.ParseInLocation("2006-01-02 15:04", A.st.Last, time.Local); err == nil {
		days = int(time.Since(t).Hours() / 24)
		last = A.st.Last[:10]
	}
	big, ff := "—", 0.0
	if days >= 0 {
		big = fmt.Sprintf("%d일 전", days)
		if days == 0 {
			big = "오늘"
		}
		ff = 1 - math.Min(float64(days), 30)/30
	}
	u.ringCard(rect{ct.x + cw + g, y0, cw, h1}, "마지막 최적화", ff, big, last, "30일 이내 최적화를 권장합니다", 0xEC4899, 0xFACC15)
	sy := A.sys
	pf := float64(sy.DiskFreePct) / 100
	u.ringCard(rect{ct.x + 2*(cw+g), y0, ct.w - 2*(cw+g), h1}, "메인 드라이브 여유 공간", pf, fmt.Sprintf("%d%%", sy.DiskFreePct), fmt.Sprintf("%.0f GB / %.0f GB", sy.DiskFreeGB, sy.DiskTotalGB), "시스템 드라이브 기준", 0x22D3EE, 0x4ADE80)

	y1 := y0 + h1 + g
	h2 := s(80)
	freed := fmtSize(A.st.Freed)
	u.statCard(rect{ct.x, y1, cw, h2}, "License", A.lic.Chip, A.lic.Msg, cCyan)
	u.statCard(rect{ct.x + cw + g, y1, cw, h2}, "Performance", fmt.Sprintf("%d회", A.st.Runs), "누적 최적화 실행 횟수", 0xC4B5FD)
	u.statCard(rect{ct.x + 2*(cw+g), y1, ct.w - 2*(cw+g), h2}, "Disk Cleanup", freed, "누적 정리로 확보한 용량", 0xF0ABFC)

	y2 := y1 + h2 + g
	h3 := s(170)
	r3 := rect{ct.x, y2, ct.w, h3}
	u.card(r3)
	u.txt("시스템 정보", rect{r3.x + s(18), r3.y + s(12), s(300), s(22)}, fBold, cText, dtL)
	st := "HDD"
	if sy.SSD {
		st = "SSD"
	}
	info := [][2]string{{"프로세서", fmt.Sprintf("%s (%d코어)", sy.CPU, sy.Cores)}, {"그래픽", sy.GPU}, {"메모리", fmt.Sprintf("%.0f GB · 사용 %d%%", sy.RAMGB, sy.RAMUsedPct)}, {"메인보드", sy.Board},
		{"운영체제", fmt.Sprintf("%s (빌드 %s)", sy.OS, sy.Build)}, {"저장소", fmt.Sprintf("%s · %s", sy.Disk, st)}, {"PC", sy.PC}, {"가동 시간", sy.Uptime}}
	half := (r3.w - s(36)) / 2
	for i, kv := range info {
		cx := r3.x + s(18) + (i/4)*half
		cy := r3.y + s(42) + (i%4)*s(30)
		u.label(kv[0], rect{cx, cy, s(70), s(26)}, cDim)
		u.txtc2(kv[1], rect{cx + s(72), cy, half - s(84), s(26)}, fBody, cText)
	}

	y3 := y2 + h3 + g
	r4 := rect{ct.x, y3, ct.w, ct.y + ct.h - y3}
	u.card(r4)
	bx := r4.x + s(18)
	by := r4.y + s(16)
	u.button(rect{bx, by, s(180), s(42)}, "원클릭 최적화", 10, true, !A.busy)
	bx += s(192)
	for _, bt := range []struct {
		l  string
		id int
		w  int
	}{{"전체 복원", 11, 110}, {"벤치마크", 12, 110}, {"로그 폴더", 13, 110}} {
		u.button(rect{bx, by, s(bt.w), s(42)}, bt.l, bt.id, false, !A.busy)
		bx += s(bt.w + 10)
	}
	if A.reboot {
		u.button(rect{bx, by, s(110), s(42)}, "재부팅", 14, false, true)
	}
	u.txt(A.status, rect{r4.x + s(18), by + s(52), r4.w - s(36), s(22)}, fSmall, cMuted, dtL)
	if A.busy {
		u.bar(rect{r4.x + s(18), by + s(80), r4.w - s(36), s(8)}, A.pct)
	} else if len(A.bench) > 0 && r4.h > s(120) {
		u.txt(A.bench[0], rect{r4.x + s(18), by + s(76), r4.w - s(36), s(22)}, fSmall, cCyan, dtL)
	}
}

// txtc2 draws single-line text with ellipsis (no clip region).
func (u *ui) txtc2(sv string, r rect, f int, col uint32) { u.txt(sv, r, f, col, dtL) }

// ---------------------------------------------------------------------------------------------------------- optimize + games

func gameList() []*Game { return append(append([]*Game{}, games...), uni) }

func (a *App) pageItems() []*Item {
	var l []*Item
	for _, it := range a.items {
		switch {
		case a.page == pgOpt && it.T.Game == "":
			l = append(l, it)
		case a.page == pgGame && it.T.Game == a.gameSel:
			l = append(l, it)
		}
	}
	return l
}

func (a *App) selGame() *Game {
	for _, g := range gameList() {
		if g.ID == a.gameSel {
			return g
		}
	}
	return games[0]
}

func (u *ui) pageOpt(ct rect) {
	s := u.s
	g := s(12)
	isGame := A.page == pgGame
	u.head(ct, navs[A.page].name, pageSub[A.page])
	y := ct.y + s(66)
	if isGame {
		gl := gameList()
		cols := 4
		bw := (ct.w - s(28) - (cols-1)*s(10)) / cols
		rows := (len(gl) + cols - 1) / cols
		gc := rect{ct.x, y, ct.w, s(24) + rows*s(52)}
		u.card(gc)
		for i, gm := range gl {
			r := rect{gc.x + s(14) + (i%cols)*(bw+s(10)), gc.y + s(12) + (i/cols)*s(52), bw, s(42)}
			name := gm.Name
			u.button(r, name, 300+i, A.gameSel == gm.ID, true)
			if gm != uni && gamesReady.Load() {
				col := uint32(cDim)
				if gameInstalled(gm) {
					col = cOK
				}
				u.bb.disc(float64(r.x+r.w-s(14)), float64(r.y+r.h/2), float64(s(4)), col, 1)
			}
		}
		y += gc.h + g
	}
	tb := rect{ct.x, y, ct.w, s(64)}
	u.card(tb)
	items := A.pageItems()
	nsel, nall := 0, 0
	for _, it := range items {
		if A.allowed(it) {
			nall++
			if it.On {
				nsel++
			}
		}
	}
	bx := tb.x + s(14)
	runID := 18
	runLbl := "선택 항목 실행"
	if isGame {
		runID, runLbl = 19, A.selGame().Name+" 최적화 실행"
		if A.selGame() == uni {
			runLbl = "유니버셜 최적화 실행"
		}
	}
	rw := s(170)
	if isGame {
		rw = s(230)
	}
	u.button(rect{bx, tb.y + s(11), rw, s(42)}, runLbl, runID, true, !A.busy)
	bx += rw + s(10)
	u.button(rect{bx, tb.y + s(11), s(110), s(42)}, "전체 선택", 20, false, true)
	bx += s(120)
	u.button(rect{bx, tb.y + s(11), s(90), s(42)}, "복원", 11, false, !A.busy)
	bx += s(100)
	if isGame && A.selGame() == uni {
		u.button(rect{bx, tb.y + s(11), s(150), s(42)}, "게임 파일 추가", 21, false, !A.busy)
		bx += s(160)
	} else if !isGame {
		u.button(rect{bx, tb.y + s(11), s(100), s(42)}, "벤치마크", 12, false, !A.busy)
		bx += s(110)
	}
	u.txt(fmt.Sprintf("선택 %d / %d", nsel, nall), rect{tb.x + tb.w - s(150), tb.y, s(136), tb.h}, fBold, cAccent, dtR)

	bot := rect{ct.x, ct.y + ct.h - s(64), ct.w, s(64)}
	u.card(bot)
	u.txt(A.status, rect{bot.x + s(18), bot.y + s(10), bot.w - s(36), s(22)}, fSmall, cMuted, dtL)
	if A.busy {
		u.bar(rect{bot.x + s(18), bot.y + s(42), bot.w - s(36), s(8)}, A.pct)
	} else if len(A.bench) > 0 {
		u.txt(strings.Join(A.bench[:1], ""), rect{bot.x + s(18), bot.y + s(34), bot.w - s(36), s(22)}, fSmall, cCyan, dtL)
	}
	if isGame {
		gm := A.selGame()
		var info string
		if gm == uni {
			info = "유니버셜: 프리미엄 전체 항목 + 설치된 모든 게임 + 직접 추가한 실행 파일에 적용됩니다"
			if n := len(customExes()); n > 0 {
				info += fmt.Sprintf(" (추가 %d개)", n)
			}
		} else if gamesReady.Load() {
			if l := gmFound[gm.ID]; len(l) > 0 {
				info = "발견: " + l[0]
			} else {
				info = "설치된 게임을 찾지 못했습니다 — 설치 후 다시 시도하세요"
			}
		} else {
			info = "설치된 게임을 검색하는 중…"
		}
		u.txt(info, rect{tb.x + s(14), tb.y + tb.h + s(2), tb.w - s(28), s(20)}, fSmall, cDim, dtL)
		y += s(0)
	}
	ly := tb.y + tb.h + g + iff(isGame, s(18), 0)
	lc := rect{ct.x, ly, ct.w, bot.y - g - ly}
	u.card(lc)

	// rows
	curRows = curRows[:0]
	last := ""
	for _, it := range items {
		if it.T.Cat != last {
			last = it.T.Cat
			n := 0
			for _, x := range items {
				if x.T.Cat == last {
					n++
				}
			}
			curRows = append(curRows, rowDef{hdr: true, cat: last, n: n})
		}
		curRows = append(curRows, rowDef{it: it})
	}
	u.listView(rect{lc.x + s(10), lc.y + s(8), lc.w - s(20), lc.h - s(16)}, len(curRows), func(i int) int {
		if curRows[i].hdr {
			return s(38)
		}
		return s(52)
	}, func(i int, r rect, id int) {
		rd := curRows[i]
		if rd.hdr {
			u.txtc(rd.cat, rect{r.x + s(10), r.y + s(8), r.w - s(120), s(26)}, fCat, cAccent, dtL)
			u.txtc(fmt.Sprintf("%d개", rd.n), rect{r.x + r.w - s(100), r.y + s(8), s(90), s(26)}, fSmall, cDim, dtR)
			return
		}
		it := rd.it
		ok := A.allowed(it)
		cb := rect{r.x + s(10), r.y + (r.h-s(18))/2, s(18), s(18)}
		if ok {
			stt := 0
			if it.On {
				stt = 1
			}
			u.checkbox(cb, stt)
		} else {
			u.txtc("", rect{cb.x - s(2), cb.y - s(2), s(22), s(22)}, fIcon, cDim, dtC)
		}
		tc := uint32(cText)
		if !ok {
			tc = cDim
		}
		tw := r.w - s(48) - s(120)
		if it.Msg == "" {
			u.txtc(it.T.Title, rect{r.x + s(42), r.y, tw, r.h}, fBody, tc, dtL)
		} else {
			u.txtc(it.T.Title, rect{r.x + s(42), r.y + s(6), tw, s(22)}, fBody, tc, dtL)
			u.txtc(it.Msg, rect{r.x + s(42), r.y + s(27), tw, s(20)}, fSmall, statusColor(it.St), dtL)
		}
		if !ok {
			u.chipc(rect{r.x + r.w - s(86), r.y + (r.h-s(22))/2, s(74), s(22)}, "PREMIUM", cDim)
		} else {
			u.chipc(rect{r.x + r.w - s(86), r.y + (r.h-s(22))/2, s(74), s(22)}, stName[it.St], statusColor(it.St))
		}
	})
}

func iff(c bool, a, b int) int {
	if c {
		return a
	}
	return b
}

var _ = lic.PlanBasic

const dtWC = 1 | 0x10 | 0x800
const dtP = 0 | 4 | 0x20 | 0x800 | 0x4000
