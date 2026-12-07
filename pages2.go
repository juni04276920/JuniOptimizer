//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func startBg() {
	go func() { discoverGames(); gamesReady.Store(true) }()
	go func() { devID = hwidText() }()
	k, _ := loadKey()
	keyMask = maskKey(k)
	go A.refreshSys()
}

func maskKey(k string) string {
	if len(k) < 29 {
		return "등록된 키 없음"
	}
	return k[:5] + "-•••••-•••••-•••••-" + k[24:]
}

func (u *ui) miniCard(c rect, label, val string, col uint32) {
	s := u.s
	u.card(c)
	u.txt(label, rect{c.x + s(16), c.y + s(10), c.w - s(32), s(20)}, fSmall, cMuted, dtL)
	u.txt(val, rect{c.x + s(16), c.y + s(32), c.w - s(32), s(36)}, fBig, col, dtL)
}

func (u *ui) botBar(ct rect) rect {
	s := u.s
	r := rect{ct.x, ct.y + ct.h - s(58), ct.w, s(58)}
	u.card(r)
	u.txt(A.status, rect{r.x + s(18), r.y + s(9), r.w - s(36), s(22)}, fSmall, cMuted, dtL)
	if A.busy || A.cleanBusy || A.bloatBusy || A.diagBusy || A.dupBusy {
		p := A.pct
		if A.cleanBusy || A.bloatBusy {
			p = A.pct
		}
		if A.dupBusy {
			p = A.dupProg
		}
		u.bar(rect{r.x + s(18), r.y + s(38), r.w - s(36), s(8)}, p)
	}
	return r
}

func (u *ui) toolbar(ct rect, y int) rect {
	r := rect{ct.x, y, ct.w, u.s(64)}
	u.card(r)
	return r
}

// ---------------------------------------------------------------------------------------------------------- clean

func (u *ui) pageClean(ct rect) {
	s := u.s
	g := s(12)
	u.head(ct, navs[pgClean].name, pageSub[pgClean])
	y0 := ct.y + s(66)
	cw := (ct.w - 3*g) / 4
	var tot int64
	nsel := 0
	for _, it := range A.clean {
		if it.Size > 0 {
			tot += it.Size
		}
		if it.Sel {
			nsel++
		}
	}
	state := "스캔 전"
	if A.cleanBusy {
		state = "작업 중"
	} else if A.scanned {
		state = "정리 가능"
	}
	last := A.st.Scan
	if last == "" {
		last = "—"
	}
	u.miniCard(rect{ct.x, y0, cw, s(76)}, "스캔된 용량", fmtSize(tot), cCyan)
	u.miniCard(rect{ct.x + cw + g, y0, cw, s(76)}, "마지막 스캔", last, 0xC4B5FD)
	u.miniCard(rect{ct.x + 2*(cw+g), y0, cw, s(76)}, "누적 확보", fmtSize(A.st.Freed), cOK)
	u.miniCard(rect{ct.x + 3*(cw+g), y0, ct.w - 3*(cw+g), s(76)}, "상태", state, 0xF0ABFC)

	bot := u.botBar(ct)
	ly := y0 + s(76) + g
	lw := ct.w*66/100 - g
	lc := rect{ct.x, ly, lw, bot.y - g - ly}
	u.card(lc)
	rx := ct.x + lw + g
	rw := ct.w - lw - g
	dc := rect{rx, ly, rw, s(150)}
	u.card(dc)
	sy := A.sys
	u.txt("드라이브 사용량", rect{dc.x + s(18), dc.y + s(12), dc.w - s(36), s(22)}, fBold, cText, dtL)
	u.txt(strings.SplitN(sy.Disk, " ", 2)[0], rect{dc.x + s(18), dc.y + s(42), dc.w - s(36), s(24)}, fBody, cAccent, dtL)
	u.bar(rect{dc.x + s(18), dc.y + s(74), dc.w - s(36), s(10)}, 1-float64(sy.DiskFreePct)/100)
	u.label(fmt.Sprintf("여유 %.0f GB / 전체 %.0f GB", sy.DiskFreeGB, sy.DiskTotalGB), rect{dc.x + s(18), dc.y + s(92), dc.w - s(36), s(20)}, cMuted)
	u.label(fmt.Sprintf("사용 %d%% · 여유 %d%%", 100-sy.DiskFreePct, sy.DiskFreePct), rect{dc.x + s(18), dc.y + s(114), dc.w - s(36), s(20)}, cDim)
	ac := rect{rx, ly + s(150) + g, rw, lc.h - s(150) - g}
	u.card(ac)
	u.txt("빠른 작업", rect{ac.x + s(18), ac.y + s(12), ac.w - s(36), s(22)}, fBold, cText, dtL)
	busy := A.cleanBusy || A.busy
	u.button(rect{ac.x + s(18), ac.y + s(46), ac.w - s(36), s(42)}, "파일 스캔", 30, true, !busy)
	u.button(rect{ac.x + s(18), ac.y + s(98), ac.w - s(36), s(42)}, "선택 항목 정리", 31, false, !busy && nsel > 0)
	u.button(rect{ac.x + s(18), ac.y + s(150), ac.w - s(36), s(42)}, "전체 선택 / 해제", 20, false, !busy)
	if ac.h > s(250) {
		u.txt("⚠ 표시 항목은 되돌릴 수 없습니다.\n(이전 Windows 폴더 등)", rect{ac.x + s(18), ac.y + s(204), ac.w - s(36), s(48)}, fSmall, cSkipC, dtW)
	}

	u.listView(rect{lc.x + s(10), lc.y + s(8), lc.w - s(20), lc.h - s(16)}, len(A.clean), func(int) int { return s(62) }, func(i int, r rect, id int) {
		it := A.clean[i]
		st := 0
		if it.Sel {
			st = 1
		}
		u.checkbox(rect{r.x + s(10), r.y + (r.h-s(18))/2, s(18), s(18)}, st)
		t := it.Title
		col := uint32(cText)
		if it.Warn {
			t = "⚠ " + t
			col = cSkipC
		}
		u.txtc(t, rect{r.x + s(42), r.y + s(8), r.w - s(190), s(22)}, fBody, col, dtL)
		d := it.Desc
		dc := uint32(cDim)
		if it.Done {
			d = fmt.Sprintf("정리 완료 — %s 확보 %s", fmtSize(it.Freed), it.Err)
			dc = cOK
		}
		u.txtc(d, rect{r.x + s(42), r.y + s(32), r.w - s(190), s(22)}, fSmall, dc, dtL)
		sz := fmtSize(it.Size)
		if it.Approx {
			sz = "≥ " + sz
		}
		u.txtc(sz, rect{r.x + r.w - s(140), r.y, s(128), r.h}, fBold, cAccent, dtR)
	})
}

// ---------------------------------------------------------------------------------------------------------- bloat

func (u *ui) pageBloat(ct rect) {
	s := u.s
	g := s(12)
	u.head(ct, navs[pgBloat].name, pageSub[pgBloat])
	tb := u.toolbar(ct, ct.y+s(66))
	busy := A.bloatBusy || A.busy
	nsel := 0
	for _, b := range A.bloat {
		if b.Sel && !b.Done {
			nsel++
		}
	}
	u.button(rect{tb.x + s(14), tb.y + s(11), s(130), s(42)}, "다시 스캔", 40, false, !busy)
	u.button(rect{tb.x + s(154), tb.y + s(11), s(170), s(42)}, "선택 항목 제거", 41, true, !busy && nsel > 0)
	u.button(rect{tb.x + s(334), tb.y + s(11), s(120), s(42)}, "전체 선택", 20, false, !busy)
	u.txt(fmt.Sprintf("발견 %d개 · 선택 %d개", len(A.bloat), nsel), rect{tb.x + tb.w - s(240), tb.y, s(226), tb.h}, fBold, cAccent, dtR)
	bot := u.botBar(ct)
	ly := tb.y + tb.h + g
	lc := rect{ct.x, ly, ct.w, bot.y - g - ly}
	u.card(lc)
	if len(A.bloat) == 0 {
		msg := "제거할 수 있는 기본 앱을 찾지 못했습니다 (이미 깨끗해요)"
		if !A.bloatOK {
			msg = "설치된 앱을 검색하는 중…"
		}
		u.txt(msg, lc, fBody, cMuted, dtC)
		return
	}
	u.listView(rect{lc.x + s(10), lc.y + s(8), lc.w - s(20), lc.h - s(16)}, len(A.bloat), func(int) int { return s(58) }, func(i int, r rect, id int) {
		b := A.bloat[i]
		st := 0
		if b.Sel {
			st = 1
		}
		u.checkbox(rect{r.x + s(10), r.y + (r.h-s(18))/2, s(18), s(18)}, st)
		u.txtc(b.Name, rect{r.x + s(42), r.y + s(8), r.w - s(260), s(22)}, fBody, cText, dtL)
		sub, col := b.Pkg, uint32(cDim)
		if b.Done {
			sub, col = b.Msg, cOK
			if strings.HasPrefix(b.Msg, "제거 실패") {
				col = cFailC
			}
		}
		u.txtc(sub, rect{r.x + s(42), r.y + s(31), r.w - s(260), s(22)}, fSmall, col, dtL)
		if b.Note != "" {
			u.chipc(rect{r.x + r.w - s(210), r.y + (r.h-s(22))/2, s(196), s(22)}, b.Note, cSkipC)
		}
	})
}

// ---------------------------------------------------------------------------------------------------------- startup

func (u *ui) pageStart(ct rect) {
	s := u.s
	g := s(12)
	u.head(ct, navs[pgStart].name, pageSub[pgStart])
	en := 0
	for _, e := range A.start {
		if e.Enabled {
			en++
		}
	}
	y0 := ct.y + s(66)
	cw := (ct.w - 2*g) / 3
	u.miniCard(rect{ct.x, y0, cw, s(76)}, "전체 시작 프로그램", fmt.Sprint(len(A.start)), cCyan)
	u.miniCard(rect{ct.x + cw + g, y0, cw, s(76)}, "사용 중", fmt.Sprint(en), cOK)
	u.miniCard(rect{ct.x + 2*(cw+g), y0, ct.w - 2*(cw+g), s(76)}, "사용 안 함", fmt.Sprint(len(A.start)-en), cFailC)
	bot := u.botBar(ct)
	ly := y0 + s(76) + g
	lc := rect{ct.x, ly, ct.w, bot.y - g - ly}
	u.card(lc)
	if len(A.start) == 0 {
		msg := "등록된 시작 프로그램이 없습니다"
		if !A.startOK {
			msg = "불러오는 중…"
		}
		u.txt(msg, lc, fBody, cMuted, dtC)
		return
	}
	u.listView(rect{lc.x + s(10), lc.y + s(8), lc.w - s(20), lc.h - s(16)}, len(A.start), func(int) int { return s(60) }, func(i int, r rect, id int) {
		e := A.start[i]
		tc := uint32(cText)
		if !e.Enabled {
			tc = cDim
		}
		u.txtc(e.Name, rect{r.x + s(14), r.y + s(8), r.w - s(330), s(22)}, fBody, tc, dtL)
		sub := e.Cmd
		if e.Note != "" {
			sub = e.Note
		}
		u.txtc(sub, rect{r.x + s(14), r.y + s(32), r.w - s(330), s(22)}, fSmall, cDim, dtL)
		imp := [3]string{"영향 낮음", "영향 중간", "영향 높음"}
		ic := [3]uint32{cOK, cSkipC, cFailC}
		k := min(max(e.Impact, 0), 2)
		u.chipc(rect{r.x + r.w - s(300), r.y + (r.h-s(22))/2, s(86), s(22)}, imp[k], ic[k])
		stt, sc := "사용 안 함", uint32(cDim)
		if e.Enabled {
			stt, sc = "사용 중", cOK
		}
		u.txtc(stt, rect{r.x + r.w - s(206), r.y, s(80), r.h}, fBold, sc, dtC)
		tg := rect{r.x + r.w - s(110), r.y + (r.h-s(26))/2, s(50), s(26)}
		u.toggle(tg, e.Enabled)
		u.hitClip(tg, 20000+i)
	})
}

// ---------------------------------------------------------------------------------------------------------- diagnosis

func (u *ui) pageDiag(ct rect) {
	s := u.s
	g := s(12)
	u.head(ct, navs[pgDiag].name, pageSub[pgDiag])
	bot := u.botBar(ct)
	y0 := ct.y + s(66)
	lw := s(290)
	lc := rect{ct.x, y0, lw, bot.y - g - y0}
	u.card(lc)
	good, warn, bad := 0, 0, 0
	for _, r := range A.diag {
		switch r.Lv {
		case 1:
			good++
		case 2:
			warn++
		case 3:
			bad++
		}
	}
	verdict, vc := "검사 전", uint32(cDim)
	frac := 0.0
	if A.diagOK {
		verdict, vc = "양호", cOK
		if warn > 0 {
			verdict, vc = "주의", cSkipC
		}
		if bad > 0 {
			verdict, vc = "위험", cFailC
		}
		if t := good + warn + bad; t > 0 {
			frac = float64(good) / float64(t)
		}
	}
	cx, cy := float64(lc.x+lc.w/2), float64(lc.y+s(120))
	u.bb.ring(cx, cy, float64(s(66)), float64(s(12)), frac, vc, lerpC(vc, 0xFFFFFF, .3))
	u.txt(verdict, rect{lc.x, int(cy) - s(20), lc.w, s(40)}, fBig, vc, dtC)
	u.label("시스템 상태", rect{lc.x, int(cy) + s(18), lc.w, s(20)}, cMuted)
	u.button(rect{lc.x + s(20), lc.y + s(214), lc.w - s(40), s(42)}, "다시 검사", 60, true, !A.diagBusy)
	for i, v := range []struct {
		l string
		n int
		c uint32
	}{{"양호", good, cOK}, {"주의", warn, cSkipC}, {"위험", bad, cFailC}} {
		yy := lc.y + s(276) + i*s(30)
		u.bb.disc(float64(lc.x+s(34)), float64(yy+s(12)), float64(s(5)), v.c, 1)
		u.txt(v.l, rect{lc.x + s(48), yy, s(100), s(24)}, fBody, cText, dtL)
		u.txt(fmt.Sprint(v.n), rect{lc.x + lc.w - s(90), yy, s(60), s(24)}, fBold, v.c, dtR)
	}
	rc := rect{ct.x + lw + g, y0, ct.w - lw - g, bot.y - g - y0}
	u.card(rc)
	if !A.diagOK {
		u.txt("검사 중…", rc, fBody, cMuted, dtC)
		return
	}
	curRows = curRows[:0]
	last := ""
	for i, r := range A.diag {
		if r.Group != last {
			last = r.Group
			curRows = append(curRows, rowDef{hdr: true, cat: last})
		}
		curRows = append(curRows, rowDef{i: i})
	}
	u.listView(rect{rc.x + s(10), rc.y + s(8), rc.w - s(20), rc.h - s(16)}, len(curRows), func(i int) int {
		if curRows[i].hdr {
			return s(36)
		}
		if A.diag[curRows[i].i].Hint != "" {
			return s(54)
		}
		return s(36)
	}, func(i int, r rect, id int) {
		rd := curRows[i]
		if rd.hdr {
			u.txtc(rd.cat, rect{r.x + s(10), r.y + s(7), r.w - s(20), s(24)}, fCat, cAccent, dtL)
			return
		}
		d := A.diag[rd.i]
		u.bb.disc(float64(r.x+s(18)), float64(r.y+s(18)), float64(s(5)), lvCol(d.Lv), 1)
		u.txtc(d.Name, rect{r.x + s(34), r.y + s(6), s(190), s(24)}, fBody, cText, dtL)
		u.txtc(d.Value, rect{r.x + s(230), r.y + s(6), r.w - s(250), s(24)}, fBody, cMuted, dtL)
		if d.Hint != "" {
			u.txtc(d.Hint, rect{r.x + s(34), r.y + s(29), r.w - s(50), s(22)}, fSmall, lvCol(d.Lv), dtL)
		}
	})
}

// ---------------------------------------------------------------------------------------------------------- duplicates

var dupRoots []string
var dupRows []rowDef

func (u *ui) pageDup(ct rect) {
	s := u.s
	g := s(12)
	u.head(ct, navs[pgDup].name, pageSub[pgDup])
	if dupRoots == nil {
		dupRoots = defaultDupRoots()
	}
	tb := rect{ct.x, ct.y + s(66), ct.w, s(104)}
	u.card(tb)
	var names []string
	for _, r := range dupRoots {
		names = append(names, r)
	}
	rt := "검색 폴더: " + strings.Join(names, "  ·  ")
	if len(names) == 0 {
		rt = "검색할 폴더가 없습니다 — [폴더 추가]를 눌러 주세요"
	}
	u.txt(rt, rect{tb.x + s(16), tb.y + s(10), tb.w - s(32), s(22)}, fSmall, cMuted, dtL)
	busy := A.dupBusy
	by := tb.y + s(46)
	bx := tb.x + s(14)
	nsel := 0
	var gain int64
	for _, gr := range A.dup {
		for _, f := range gr.Files {
			if A.dupSel[f] {
				nsel++
				gain += gr.Size
			}
		}
	}
	add := func(w int, l string, id int, prim, en bool) {
		u.button(rect{bx, by, s(w), s(42)}, l, id, prim, en)
		bx += s(w + 8)
	}
	add(110, "폴더 추가", 70, false, !busy)
	add(110, "기본 폴더", 71, false, !busy)
	if busy {
		add(130, "검색 중지", 73, true, true)
	} else {
		add(130, "검색 시작", 72, true, len(dupRoots) > 0)
	}
	add(110, "자동 선택", 74, false, !busy && len(A.dup) > 0)
	add(100, "선택 해제", 76, false, !busy && nsel > 0)
	add(170, "휴지통으로 삭제", 75, false, !busy && nsel > 0)
	bot := u.botBar(ct)
	ly := tb.y + tb.h + g
	lc := rect{ct.x, ly, ct.w, bot.y - g - ly}
	u.card(lc)
	u.txt(fmt.Sprintf("중복 %d그룹 · 선택 %d개 · 확보 가능 %s", len(A.dup), nsel, fmtSize(gain)), rect{bot.x + bot.w - s(420), bot.y + s(9), s(402), s(22)}, fBold, cAccent, dtR)
	if len(A.dup) == 0 {
		msg := "[검색 시작]을 눌러 중복 파일을 찾아보세요"
		if A.dupDone {
			msg = "중복 파일이 없습니다"
		}
		u.txt(msg, lc, fBody, cMuted, dtC)
		return
	}
	dupRows = dupRows[:0]
	for gi, gr := range A.dup {
		dupRows = append(dupRows, rowDef{hdr: true, i: gi})
		for fi := range gr.Files {
			dupRows = append(dupRows, rowDef{i: gi, n: fi})
		}
	}
	u.listView(rect{lc.x + s(10), lc.y + s(8), lc.w - s(20), lc.h - s(16)}, len(dupRows), func(i int) int {
		if dupRows[i].hdr {
			return s(40)
		}
		return s(34)
	}, func(i int, r rect, id int) {
		rd := dupRows[i]
		gr := A.dup[rd.i]
		if rd.hdr {
			u.txtc(fmt.Sprintf("%s · %d개 동일 파일 · 낭비 %s", fmtSize(gr.Size), len(gr.Files), fmtSize(gr.Size*int64(len(gr.Files)-1))), rect{r.x + s(10), r.y + s(9), r.w - s(20), s(24)}, fCat, cAccent, dtL)
			return
		}
		f := gr.Files[rd.n]
		st := 0
		if A.dupSel[f] {
			st = 1
		}
		u.checkbox(rect{r.x + s(22), r.y + (r.h-s(18))/2, s(18), s(18)}, st)
		u.txtc(f, rect{r.x + s(54), r.y, r.w - s(70), r.h}, fSmall, cText, dtP)
	})
}

// ---------------------------------------------------------------------------------------------------------- license

func (u *ui) pageLic(ct rect) {
	s := u.s
	g := s(12)
	u.head(ct, navs[pgLic].name, pageSub[pgLic])
	c1 := rect{ct.x, ct.y + s(66), ct.w, s(330)}
	u.card(c1)
	col := uint32(cFailC)
	if A.lic.OK {
		col = cCyan
		if A.lic.Premium() {
			col = 0xF0ABFC
		}
	}
	chip, msg := A.lic.Chip, A.lic.Msg
	if licBusy {
		chip, msg, col = "확인 중…", "저장된 라이선스 키로 자동 로그인하고 있습니다", cAccent
	}
	u.txt("현재 플랜", rect{c1.x + s(22), c1.y + s(14), s(200), s(20)}, fSmall, cMuted, dtL)
	u.txt(chip, rect{c1.x + s(22), c1.y + s(36), s(400), s(40)}, fBig, col, dtL)
	u.txt(msg, rect{c1.x + s(22), c1.y + s(78), c1.w - s(44), s(24)}, fBody, cMuted, dtL)
	u.label("라이선스 키 입력 (직접 입력 · Ctrl+V · Enter)", rect{c1.x + s(22), c1.y + s(112), s(500), s(20)}, cDim)
	fw := c1.w - s(44) - s(160)
	u.keyField(rect{c1.x + s(22), c1.y + s(136), fw, s(52)})
	lb := "인증하기"
	if keyBusy {
		lb = "확인 중…"
	}
	u.button(rect{c1.x + s(22) + fw + s(14), c1.y + s(139), s(146), s(46)}, lb, idKeySubmit, true, keyOK())
	u.label("등록된 키 (자동 로그인)", rect{c1.x + s(22), c1.y + s(208), s(300), s(20)}, cDim)
	u.txt(keyMask, rect{c1.x + s(22), c1.y + s(228), s(400), s(26)}, fBold, cText, dtL)
	u.label("프로그램 버전 v"+appVersion+" ("+appBuild+")", rect{c1.x + c1.w - s(300), c1.y + s(14), s(278), s(20)}, cDim)
	u.label("내 하드웨어 코드 (구매자 확인용)", rect{c1.x + c1.w/2, c1.y + s(208), s(300), s(20)}, cDim)
	u.txt(devText(), rect{c1.x + c1.w/2, c1.y + s(228), s(400), s(26)}, fBold, cAccent, dtL)
	bx := c1.x + s(22)
	by := c1.y + c1.h - s(60)
	u.button(rect{bx, by, s(130), s(42)}, "붙여넣기", idKeyPaste, false, keyOK())
	u.button(rect{bx + s(140), by, s(180), s(42)}, "하드웨어 코드 복사", 16, false, true)
	u.button(rect{bx + s(330), by, s(130), s(42)}, "서버 재확인", 17, false, true)
	u.button(rect{bx + s(470), by, s(130), s(42)}, "로그아웃", idKeyLogout, false, true)
	u.button(rect{bx + s(610), by, s(120), s(42)}, "전체 복원", 11, false, !A.busy)
	c2 := rect{ct.x, c1.y + c1.h + g, ct.w, ct.y + ct.h - (c1.y + c1.h + g)}
	u.card(c2)
	half := c2.w / 2
	u.txt("기본 플랜", rect{c2.x + s(22), c2.y + s(14), half - s(30), s(26)}, fBold, cCyan, dtL)
	u.txt("프리미엄 플랜", rect{c2.x + half + s(10), c2.y + s(14), half - s(30), s(26)}, fBold, 0xF0ABFC, dtL)
	basic := []string{"대시보드 · 시스템 정보", "Windows 기본 최적화 (서비스 · 개인정보 · 입력/UI)", "파일 정리 (임시 · 업데이트 찌꺼기 · 이전 Windows · 덤프)", "시스템 검사 · 시작 프로그램 관리 · 블로트웨어 제거", "전체 복원 (언제든)"}
	prem := []string{"기본 플랜 전체 포함", "빠른 최적화 (병렬 실행)", "고급 최적화: GPU/NVIDIA · 네트워크/DNS · 전원/CPU · 메모리 · 타이머", "게임별 최적화: VALORANT · LoL · 오버워치 · 배그 · CS2 · 에이펙스 · 포트나이트", "유니버셜 게임 모드 · 중복 파일 탐색기"}
	for i := range basic {
		yy := c2.y + s(50) + i*s(34)
		u.txt("• "+basic[i], rect{c2.x + s(22), yy, half - s(34), s(30)}, fSmall, cText, dtL)
		u.txt("• "+prem[i], rect{c2.x + half + s(10), yy, half - s(34), s(30)}, fSmall, cText, dtL)
	}
}

// ---------------------------------------------------------------------------------------------------------- input

func (u *ui) gotoPage(p int) {
	A.mu.Lock()
	A.page = p
	A.mu.Unlock()
	u.scroll = 0
	u.baked = map[rect]bool{}
	u.needBake = true
	switch p {
	case pgDash:
		go A.refreshSys()
	case pgClean:
		if !A.scanned {
			go A.doScan()
		}
	case pgBloat:
		if !A.bloatOK {
			go A.doBloatScan()
		}
	case pgStart:
		if !A.startOK {
			go A.loadStartup()
		}
	case pgDiag:
		if !A.diagOK {
			go A.doDiag()
		}
	}
}

func (u *ui) click(id int) {
	switch {
	case id >= 20000:
		i := id - 20000
		A.mu.Lock()
		var e *StartupEntry
		if i < len(A.start) {
			e = A.start[i]
		}
		A.mu.Unlock()
		if e != nil {
			go func() {
				if err := setStartup(e, !e.Enabled); err != nil {
					A.setStatus("변경 실패: " + firstLine(err.Error()))
				}
				l := listStartup()
				A.mu.Lock()
				A.start = l
				A.mu.Unlock()
			}()
		}
		return
	case id >= 1000 && id < 5000:
		u.rowClick(id - 1000)
		return
	case id >= 300 && id < 400:
		gl := gameList()
		if id-300 < len(gl) {
			A.mu.Lock()
			A.gameSel = gl[id-300].ID
			A.mu.Unlock()
			u.scroll = 0
		}
		return
	case id >= 100 && id < 100+nPages:
		u.gotoPage(id - 100)
		return
	}
	switch id {
	case 9001:
		pShowWin.Call(u.hwnd, 6)
	case 9002:
		pPostMsg.Call(u.hwnd, 0x10, 0, 0)
	case 10:
		var sel []*Item
		A.mu.Lock()
		for _, it := range A.items {
			if it.T.Game == "" {
				sel = append(sel, it)
			}
		}
		A.mu.Unlock()
		go A.runItems(sel, "최적화")
	case 18:
		var sel []*Item
		A.mu.Lock()
		for _, it := range A.pageItems() {
			if it.On {
				sel = append(sel, it)
			}
		}
		A.mu.Unlock()
		go A.runItems(sel, "최적화")
	case 19:
		A.mu.Lock()
		gm := A.selGame()
		var sel []*Item
		for _, it := range A.items {
			switch {
			case gm != uni && it.T.Game == gm.ID && it.On:
				sel = append(sel, it)
			case gm == uni && it.T.Game == "" && it.T.Prem:
				sel = append(sel, it)
			case gm == uni && it.T.Game == "uni":
				sel = append(sel, it)
			case gm == uni && it.T.Game != "" && gamesReady.Load():
				for _, g2 := range games {
					if g2.ID == it.T.Game && gameInstalled(g2) {
						sel = append(sel, it)
					}
				}
			}
		}
		A.mu.Unlock()
		go A.runItems(sel, gm.Name+" 최적화")
	case 11:
		if msgBox("적용했던 모든 최적화를 원래 값으로 되돌릴까요?", 0x24) == 6 {
			go A.restore()
		}
	case 12:
		go A.runBench()
	case 13:
		os.MkdirAll(filepath.Join(dataDir(), "logs"), 0o755)
		exec.Command("explorer.exe", filepath.Join(dataDir(), "logs")).Start()
	case 14:
		if msgBox("지금 재부팅할까요? (10초 후 재부팅)", 0x24) == 6 {
			go runCmd(10*time.Second, "shutdown", "/r", "/t", "10", "/c", "Juni Optimizer")
		}
	case 15, idKeyPaste:
		pasteKey()
	case idKeySubmit:
		submitKey()
	case idKeyLogout:
		logoutKey()
	case idKeyField:
	case 16:
		clipSet(devText())
		A.setStatus("하드웨어 코드를 복사했습니다 — 구매처/관리자에게 전달하세요")
	case 17:
		go func() {
			A.setStatus("서버 확인 중…")
			st := checkLicense()
			A.mu.Lock()
			A.lic, A.status = st, st.Msg
			A.mu.Unlock()
		}()
	case 20:
		u.selAll()
	case 21:
		if f := pickFile(u.hwnd, "최적화할 게임 실행 파일 선택", "실행 파일 (*.exe)", "*.exe"); f != "" {
			addCustomExe(f)
			A.setStatus("추가됨: " + f)
		}
	case 30:
		go A.doScan()
	case 31:
		go A.doClean()
	case 40:
		go A.doBloatScan()
	case 41:
		if msgBox("선택한 앱을 제거할까요? (Microsoft Store에서 다시 설치할 수 있어요)", 0x24) == 6 {
			go A.doBloatRemove()
		}
	case 60:
		go A.doDiag()
	case 70:
		if f := pickFolder(u.hwnd, "중복 파일을 검색할 폴더"); f != "" {
			dupRoots = append(dupRoots, f)
		}
	case 71:
		dupRoots = defaultDupRoots()
	case 72:
		go A.doDup(append([]string(nil), dupRoots...))
	case 73:
		A.dupCancel.Store(true)
	case 74:
		A.mu.Lock()
		A.dupSel = map[string]bool{}
		for _, gr := range A.dup {
			keep := 0
			for i, f := range gr.Files {
				if len(f) < len(gr.Files[keep]) {
					keep = i
				}
			}
			for i, f := range gr.Files {
				if i != keep {
					A.dupSel[f] = true
				}
			}
		}
		A.mu.Unlock()
	case 76:
		A.mu.Lock()
		A.dupSel = map[string]bool{}
		A.mu.Unlock()
	case 75:
		A.mu.Lock()
		n := 0
		for _, v := range A.dupSel {
			if v {
				n++
			}
		}
		A.mu.Unlock()
		if n > 0 && msgBox(fmt.Sprintf("선택한 %d개 파일을 휴지통으로 보낼까요?\n(휴지통에서 복원할 수 있습니다)", n), 0x24) == 6 {
			go A.doDupDelete()
		}
	}
}

func (u *ui) selAll() {
	A.mu.Lock()
	defer A.mu.Unlock()
	switch A.page {
	case pgOpt, pgGame:
		items := A.pageItems()
		all := true
		for _, it := range items {
			if A.allowed(it) && !it.On {
				all = false
			}
		}
		for _, it := range items {
			if A.allowed(it) {
				it.On = !all
			}
		}
	case pgClean:
		all := true
		for _, it := range A.clean {
			if !it.Sel && !it.Warn {
				all = false
			}
		}
		for _, it := range A.clean {
			if !it.Warn {
				it.Sel = !all
			}
		}
	case pgBloat:
		all := true
		for _, b := range A.bloat {
			if !b.Sel {
				all = false
			}
		}
		for _, b := range A.bloat {
			b.Sel = !all
		}
	}
}

func (u *ui) rowClick(i int) {
	A.mu.Lock()
	defer A.mu.Unlock()
	switch A.page {
	case pgOpt, pgGame:
		if i >= len(curRows) {
			return
		}
		rd := curRows[i]
		if rd.hdr {
			all := true
			for _, it := range A.pageItems() {
				if it.T.Cat == rd.cat && A.allowed(it) && !it.On {
					all = false
				}
			}
			for _, it := range A.pageItems() {
				if it.T.Cat == rd.cat && A.allowed(it) {
					it.On = !all
				}
			}
		} else if A.allowed(rd.it) {
			rd.it.On = !rd.it.On
		} else {
			A.status = "프리미엄 전용 항목입니다 — 프리미엄 키로 업그레이드하세요"
		}
	case pgClean:
		if i < len(A.clean) && !A.cleanBusy {
			A.clean[i].Sel = !A.clean[i].Sel
		}
	case pgBloat:
		if i < len(A.bloat) && !A.bloatBusy {
			A.bloat[i].Sel = !A.bloat[i].Sel
		}
	case pgDup:
		if i >= len(dupRows) || A.dupBusy {
			return
		}
		rd := dupRows[i]
		gr := A.dup[rd.i]
		if rd.hdr {
			any := false
			for _, f := range gr.Files[1:] {
				if !A.dupSel[f] {
					any = true
				}
			}
			for _, f := range gr.Files[1:] {
				A.dupSel[f] = any
			}
		} else {
			f := gr.Files[rd.n]
			A.dupSel[f] = !A.dupSel[f]
		}
	}
}

// ---------------------------------------------------------------------------------------------------------- background jobs

func (a *App) refreshSys() {
	s := readSysInfo()
	a.mu.Lock()
	a.sys = s
	a.mu.Unlock()
}

func (a *App) begin(flag *bool, status string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.busy || a.cleanBusy || a.bloatBusy || a.dupBusy || !a.lic.OK {
		return false
	}
	*flag = true
	a.status, a.pct = status, 0
	return true
}

func (a *App) doScan() {
	if !a.begin(&a.cleanBusy, "파일 스캔 중…") {
		return
	}
	items := scanClean()
	var tot int64
	for _, it := range items {
		if it.Size > 0 && it.Sel {
			tot += it.Size
		}
	}
	a.mu.Lock()
	a.clean, a.scanned, a.cleanBusy = items, true, false
	a.st.Scan = time.Now().Format("2006-01-02 15:04")
	a.saveState()
	a.status = fmt.Sprintf("스캔 완료 — 기본 선택 항목 %s 정리 가능", fmtSize(tot))
	a.mu.Unlock()
}

func (a *App) doClean() {
	a.mu.Lock()
	var sel []*CleanItem
	for _, it := range a.clean {
		if it.Sel {
			sel = append(sel, it)
		}
	}
	a.mu.Unlock()
	if len(sel) == 0 || !a.begin(&a.cleanBusy, "파일 정리 중…") {
		return
	}
	a.openLog("clean")
	defer a.closeLog()
	var tot int64
	for i, it := range sel {
		a.mu.Lock()
		a.status = fmt.Sprintf("정리 중 (%d/%d) · %s", i+1, len(sel), it.Title)
		a.pct = float64(i) / float64(len(sel))
		a.mu.Unlock()
		runClean(it, func(s string) { a.logLine("%s", s) })
		tot += it.Freed
	}
	a.mu.Lock()
	a.cleanBusy = false
	a.st.Freed += tot
	a.saveState()
	a.status = fmt.Sprintf("정리 완료 — %s 확보", fmtSize(tot))
	a.popup, a.popupF = fmt.Sprintf("파일 정리 완료\n\n총 %s 확보했습니다.\n사용 중인 일부 파일은 건너뛰었을 수 있어요(정상).", fmtSize(tot)), 0x40
	a.mu.Unlock()
	a.refreshSys()
}

func (a *App) doBloatScan() {
	if !a.begin(&a.bloatBusy, "설치된 기본 앱 검색 중…") {
		return
	}
	l := scanBloat()
	a.mu.Lock()
	a.bloat, a.bloatOK, a.bloatBusy = l, true, false
	a.status = fmt.Sprintf("검색 완료 — 제거 가능한 앱 %d개", len(l))
	a.mu.Unlock()
}

func (a *App) doBloatRemove() {
	a.mu.Lock()
	var sel []*Bloat
	for _, b := range a.bloat {
		if b.Sel && !b.Done {
			sel = append(sel, b)
		}
	}
	a.mu.Unlock()
	if len(sel) == 0 || !a.begin(&a.bloatBusy, "앱 제거 중…") {
		return
	}
	for i, b := range sel {
		a.mu.Lock()
		a.status = fmt.Sprintf("제거 중 (%d/%d) · %s", i+1, len(sel), b.Name)
		a.pct = float64(i) / float64(len(sel))
		a.mu.Unlock()
		removeBloat(b)
	}
	a.mu.Lock()
	a.bloatBusy = false
	a.status = fmt.Sprintf("앱 %d개 처리 완료", len(sel))
	a.mu.Unlock()
}

func (a *App) loadStartup() {
	l := listStartup()
	a.mu.Lock()
	a.start, a.startOK = l, true
	a.mu.Unlock()
}

func (a *App) doDiag() {
	a.mu.Lock()
	if a.diagBusy {
		a.mu.Unlock()
		return
	}
	a.diagBusy, a.diagOK = true, false
	a.status = "시스템 검사 중…"
	a.mu.Unlock()
	rows := runDiag()
	a.mu.Lock()
	a.diag, a.diagOK, a.diagBusy = rows, true, false
	a.status = fmt.Sprintf("검사 완료 — %d개 항목", len(rows))
	a.mu.Unlock()
}

func (a *App) doDup(roots []string) {
	if !a.begin(&a.dupBusy, "중복 파일 검색 중…") {
		return
	}
	a.dupCancel.Store(false)
	a.mu.Lock()
	a.dup, a.dupSel, a.dupDone, a.dupProg = nil, map[string]bool{}, false, 0
	a.mu.Unlock()
	res := findDupes(DupOpts{Roots: roots, Cancel: &a.dupCancel}, func(stage string, done, total int) {
		a.mu.Lock()
		a.status = fmt.Sprintf("%s (%d%s)", stage, done, iffs(total > 0, fmt.Sprintf(" / %d", total), ""))
		if total > 0 {
			a.dupProg = float64(done) / float64(total)
		}
		a.mu.Unlock()
	})
	sort.SliceStable(res, func(i, j int) bool {
		return res[i].Size*int64(len(res[i].Files)) > res[j].Size*int64(len(res[j].Files))
	})
	a.mu.Lock()
	a.dup, a.dupDone, a.dupBusy = res, true, false
	a.status = fmt.Sprintf("검색 완료 — 중복 그룹 %d개", len(res))
	a.mu.Unlock()
}

func iffs(c bool, a, b string) string {
	if c {
		return a
	}
	return b
}

func (a *App) doDupDelete() {
	a.mu.Lock()
	if a.dupBusy {
		a.mu.Unlock()
		return
	}
	a.dupBusy = true
	var paths []string
	var freed int64
	for _, gr := range a.dup {
		all := true
		for _, f := range gr.Files {
			if !a.dupSel[f] {
				all = false
			}
		}
		if all { // never delete every copy
			a.dupSel[gr.Files[0]] = false
		}
		for _, f := range gr.Files {
			if a.dupSel[f] {
				paths = append(paths, f)
			}
		}
	}
	a.status = "휴지통으로 이동 중…"
	a.mu.Unlock()
	recycleFiles(paths)
	var keep []DupGroup
	for _, gr := range a.dup {
		ng := DupGroup{Size: gr.Size, Hash: gr.Hash}
		for _, f := range gr.Files {
			if _, err := os.Stat(f); err == nil {
				ng.Files = append(ng.Files, f)
			} else {
				freed += gr.Size
			}
		}
		if len(ng.Files) > 1 {
			keep = append(keep, ng)
		}
	}
	a.mu.Lock()
	a.dup, a.dupSel, a.dupBusy = keep, map[string]bool{}, false
	a.st.Freed += freed
	a.saveState()
	a.status = fmt.Sprintf("%s 확보 (휴지통에서 복원 가능)", fmtSize(freed))
	a.mu.Unlock()
	a.refreshSys()
}
