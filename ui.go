//go:build windows

package main

import (
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32     = windows.NewLazySystemDLL("user32.dll")
	gdi32      = windows.NewLazySystemDLL("gdi32.dll")
	pRegClass  = user32.NewProc("RegisterClassExW")
	pCreateWin = user32.NewProc("CreateWindowExW")
	pDefProc   = user32.NewProc("DefWindowProcW")
	pGetMsg    = user32.NewProc("GetMessageW")
	pTransMsg  = user32.NewProc("TranslateMessage")
	pDispMsg   = user32.NewProc("DispatchMessageW")
	pPostQuit  = user32.NewProc("PostQuitMessage")
	pShowWin   = user32.NewProc("ShowWindow")
	pBeginPt   = user32.NewProc("BeginPaint")
	pEndPt     = user32.NewProc("EndPaint")
	pInval     = user32.NewProc("InvalidateRect")
	pSetTimer  = user32.NewProc("SetTimer")
	pLoadCur   = user32.NewProc("LoadCursorW")
	pSetCur    = user32.NewProc("SetCursor")
	pSetCap    = user32.NewProc("SetCapture")
	pRelCap    = user32.NewProc("ReleaseCapture")
	pTrackME   = user32.NewProc("TrackMouseEvent")
	pMsgBox    = user32.NewProc("MessageBoxW")
	pDrawText  = user32.NewProc("DrawTextW")
	pGetDC     = user32.NewProc("GetDC")
	pRelDC     = user32.NewProc("ReleaseDC")
	pDPIAware  = user32.NewProc("SetProcessDPIAware")
	pSysMet    = user32.NewProc("GetSystemMetrics")
	pDestroyW  = user32.NewProc("DestroyWindow")
	pCreateDC  = gdi32.NewProc("CreateCompatibleDC")
	pDIB       = gdi32.NewProc("CreateDIBSection")
	pSelObj    = gdi32.NewProc("SelectObject")
	pDelObj    = gdi32.NewProc("DeleteObject")
	pDelDC     = gdi32.NewProc("DeleteDC")
	pBitBlt    = gdi32.NewProc("BitBlt")
	pFont      = gdi32.NewProc("CreateFontW")
	pBkMode    = gdi32.NewProc("SetBkMode")
	pTxtCol    = gdi32.NewProc("SetTextColor")
	pDevCaps   = gdi32.NewProc("GetDeviceCaps")
	pFlush     = gdi32.NewProc("GdiFlush")
	pCharExtra = gdi32.NewProc("SetTextCharacterExtra")
	pTxtExt    = gdi32.NewProc("GetTextExtentPoint32W")
	pRgn       = gdi32.NewProc("CreateRectRgn")
	pClipRgn   = gdi32.NewProc("SelectClipRgn")
	pScr2Cli   = user32.NewProc("ScreenToClient")
	pPostMsg   = user32.NewProc("PostMessageW")
	pLoadIcon  = user32.NewProc("LoadIconW")
)

type rc32 struct{ L, T, R, B int32 }
type pt32 struct{ X, Y int32 }
type msg32 struct {
	Hwnd uintptr
	Msg  uint32
	W, L uintptr
	Time uint32
	Pt   pt32
}
type paint32 struct {
	Hdc     uintptr
	Erase   int32
	Rc      rc32
	Rest, I int32
	Res     [32]byte
}
type wcex struct {
	Size, Style               uint32
	Proc                      uintptr
	ClsExtra, WndExtra        int32
	Inst, Icon, Cursor, Brush uintptr
	Menu, Class               *uint16
	IconSm                    uintptr
}
type bmih struct {
	Size          uint32
	W, H          int32
	Planes, Bits  uint16
	Comp, SizeImg uint32
	XP, YP        int32
	ClrU, ClrI    uint32
}
type tme struct {
	Size, Flags uint32
	Hwnd        uintptr
	Hover       uint32
}

func ptrFrom(u uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&u)) }

var keep []*uint16

func up(s string) uintptr {
	p, _ := windows.UTF16PtrFromString(s)
	keep = append(keep, p)
	return uintptr(unsafe.Pointer(p))
}

const (
	fTitle = iota
	fSub
	fBody
	fSmall
	fBold
	fCat
	fBtn
	fChip
	fIcon
	fNum
	fBig
	nFonts
)

const (
	cText   = 0xEDE9FE
	cMuted  = 0xA9A3CF
	cDim    = 0x7C77A6
	cAccent = 0xC4B5FD
	cCyan   = 0x5EEAD4
	cOK     = 0x4ADE80
	cFailC  = 0xFB7185
	cSkipC  = 0xFACC15
	cPartC  = 0xFB923C
	cSameC  = 0x7DD3FC
	cViolet = 0x7C4DFF
	cPink   = 0xEC4899
)

type hit struct {
	r  rect
	id int
}
type textOp struct {
	s    string
	r    rect
	f    int
	col  uint32
	fl   uint32
	clip *rect
}
type particle struct {
	x, y, vx, vy, r, ph float64
	col                 uint32
}

type ui struct {
	hwnd, mdc, bm, oldBm uintptr
	w, h                 int
	sc                   float64
	bb                   buf
	bg0, layer           []uint32
	baked                map[rect]bool
	cards                []rect
	needBake             bool
	fonts                [nFonts]uintptr
	hits                 []hit
	ops                  []textOp
	hover, down          int
	scroll               float64
	total                int
	rowY                 []int
	dragY                int
	dragS                float64
	parts                []particle
	t                    float64
	hand, arrow          uintptr
	tracking             bool
	vp                   rect
	curClip              rect
	tick                 int
	icon                 uintptr
}

var U = &ui{baked: map[rect]bool{}}

func (u *ui) s(n int) int { return int(float64(n)*u.sc + 0.5) }

func init() { runtime.LockOSThread() }

func msgBox(text string, flags uint32) int {
	r, _, _ := pMsgBox.Call(U.hwnd, up(text), up("Juni Optimizer"), uintptr(flags))
	return int(r)
}

func runUI() {
	pDPIAware.Call()
	initCOM()
	A.init()
	startBg()
	hdc, _, _ := pGetDC.Call(0)
	dpi, _, _ := pDevCaps.Call(hdc, 88)
	pRelDC.Call(0, hdc)
	U.sc = float64(dpi) / 96
	if U.sc < 1 {
		U.sc = 1
	}
	mk := func(px, wt int, face string) uintptr {
		f, _, _ := pFont.Call(uintptr(-px), 0, 0, 0, uintptr(wt), 0, 0, 0, 1, 0, 0, 4, 0, up(face))
		return f
	}
	U.fonts = [nFonts]uintptr{mk(U.s(50), 300, "Segoe UI Light"), mk(U.s(14), 400, "Malgun Gothic"), mk(U.s(15), 400, "Malgun Gothic"), mk(U.s(13), 400, "Malgun Gothic"),
		mk(U.s(16), 700, "Malgun Gothic"), mk(U.s(14), 700, "Malgun Gothic"), mk(U.s(14), 700, "Malgun Gothic"), mk(U.s(12), 700, "Malgun Gothic"),
		mk(U.s(17), 400, "Segoe MDL2 Assets"), mk(U.s(30), 600, "Segoe UI"), mk(U.s(24), 700, "Malgun Gothic")}
	U.hand, _, _ = pLoadCur.Call(0, 32649)
	U.arrow, _, _ = pLoadCur.Call(0, 32512)
	inst, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW").Call(0)
	U.icon, _, _ = pLoadIcon.Call(inst, 1)
	cn := up("JuniOptimizerWnd")
	wc := wcex{Style: 3, Proc: windows.NewCallback(wndProc), Inst: inst, Icon: U.icon, IconSm: U.icon, Cursor: U.arrow, Class: (*uint16)(ptrFrom(cn))}
	wc.Size = uint32(unsafe.Sizeof(wc))
	if r, _, e := pRegClass.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		msgBox(fmt.Sprintf("창 클래스 등록 실패: %v", e), 0x10)
		return
	}
	sw, _, _ := pSysMet.Call(0)
	sh, _, _ := pSysMet.Call(1)
	W, H := U.s(1180), U.s(800)
	if W > int(sw) {
		W = int(sw) - 20
	}
	if H > int(sh) {
		H = int(sh) - 50
	}
	// WS_POPUP | WS_THICKFRAME | WS_MINIMIZEBOX | WS_SYSMENU | WS_VISIBLE : frameless, custom title bar
	hw, _, e := pCreateWin.Call(0, cn, up("Juni Optimizer"), 0x80000000|0x00040000|0x00020000|0x00080000|0x10000000, uintptr((int(sw)-W)/2), uintptr((int(sh)-H)/2), uintptr(W), uintptr(H), 0, 0, inst, 0)
	if hw == 0 {
		msgBox(fmt.Sprintf("창 생성 실패: %v", e), 0x10)
		return
	}
	pShowWin.Call(hw, 1)
	var m msg32
	for {
		r, _, _ := pGetMsg.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		pTransMsg.Call(uintptr(unsafe.Pointer(&m)))
		pDispMsg.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func loword(l uintptr) int { return int(int16(l & 0xFFFF)) }
func hiword(l uintptr) int { return int(int16((l >> 16) & 0xFFFF)) }

func wndProc(hwnd, msg, wp, lp uintptr) uintptr {
	u := U
	switch msg {
	case 0x1: // WM_CREATE
		u.hwnd = hwnd
		pSetTimer.Call(hwnd, 1, 33, 0)
		return 0
	case 0x83: // WM_NCCALCSIZE: no non-client area
		return 0
	case 0x84: // WM_NCHITTEST
		pt := pt32{int32(loword(lp)), int32(hiword(lp))}
		pScr2Cli.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
		x, y := int(pt.X), int(pt.Y)
		bd := u.s(6)
		l, r, t, b := x < bd, x >= u.w-bd, y < bd, y >= u.h-bd
		switch {
		case t && l:
			return 13
		case t && r:
			return 14
		case b && l:
			return 16
		case b && r:
			return 17
		case l:
			return 10
		case r:
			return 11
		case t:
			return 12
		case b:
			return 15
		}
		if y < u.s(46) && u.hitAt(x, y) == 0 {
			return 2
		}
		return 1
	case 0x5: // WM_SIZE
		w, h := loword(lp), hiword(lp)
		if w > 0 && h > 0 && (w != u.w || h != u.h) {
			u.w, u.h = w, h
			u.rebuild()
		}
		return 0
	case 0x14:
		return 1
	case 0xF: // WM_PAINT
		var ps paint32
		hdc, _, _ := pBeginPt.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		if u.mdc != 0 {
			u.render()
			pBitBlt.Call(hdc, 0, 0, uintptr(u.w), uintptr(u.h), u.mdc, 0, 0, 0x00CC0020)
		}
		pEndPt.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	case 0x113: // WM_TIMER
		u.t += 0.033
		u.tick++
		if u.tick%9000 == 0 {
			go func() {
				st := checkLicense()
				A.mu.Lock()
				A.lic = st
				A.mu.Unlock()
			}()
		}
		u.step()
		pInval.Call(hwnd, 0, 0)
		A.mu.Lock()
		p, f := A.popup, A.popupF
		A.popup = ""
		A.mu.Unlock()
		if p != "" {
			msgBox(p, f)
		}
		return 0
	case 0x200: // WM_MOUSEMOVE
		x, y := loword(lp), hiword(lp)
		if !u.tracking {
			t := tme{Flags: 2, Hwnd: hwnd}
			t.Size = uint32(unsafe.Sizeof(t))
			pTrackME.Call(uintptr(unsafe.Pointer(&t)))
			u.tracking = true
		}
		if u.down == 5000 {
			ratio := float64(u.total) / float64(max(u.vp.h, 1))
			u.scroll = u.dragS + float64(y-u.dragY)*ratio
			u.clampScroll()
		}
		u.hover = u.hitAt(x, y)
		return 0
	case 0x2A3: // WM_MOUSELEAVE
		u.tracking, u.hover = false, 0
		return 0
	case 0x20: // WM_SETCURSOR
		if loword(lp) == 1 {
			if u.hover != 0 {
				pSetCur.Call(u.hand)
			} else {
				pSetCur.Call(u.arrow)
			}
			return 1
		}
	case 0x102: // WM_CHAR (라이선스 키 입력)
		if keyChar(rune(wp)) {
			return 0
		}
	case 0x20A: // WM_MOUSEWHEEL
		d := float64(int16(wp >> 16))
		u.scroll -= d / 120 * float64(u.s(76))
		u.clampScroll()
		return 0
	case 0x201: // WM_LBUTTONDOWN
		x, y := loword(lp), hiword(lp)
		u.down = u.hitAt(x, y)
		if u.down == 5000 {
			u.dragY, u.dragS = y, u.scroll
		}
		if u.down == 5001 {
			if y < int(u.thumbY()) {
				u.scroll -= float64(u.vp.h) * 0.9
			} else {
				u.scroll += float64(u.vp.h) * 0.9
			}
			u.clampScroll()
			u.down = 0
		}
		pSetCap.Call(hwnd)
		return 0
	case 0x202: // WM_LBUTTONUP
		pRelCap.Call()
		x, y := loword(lp), hiword(lp)
		d := u.down
		u.down = 0
		if d != 0 && d != 5000 && d == u.hitAt(x, y) {
			u.click(d)
		}
		return 0
	case 0x24: // WM_GETMINMAXINFO
		p := (*[10]int32)(ptrFrom(lp))
		p[6], p[7] = int32(u.s(1060)), int32(u.s(780))
		return 0
	case 0x10: // WM_CLOSE
		A.mu.Lock()
		busy := A.busy || A.cleanBusy || A.bloatBusy
		A.mu.Unlock()
		if busy {
			msgBox("작업이 진행 중입니다. 완료될 때까지 기다려 주세요.", 0x30)
			return 0
		}
		pDestroyW.Call(hwnd)
		return 0
	case 0x2:
		pPostQuit.Call(0)
		return 0
	}
	r, _, _ := pDefProc.Call(hwnd, msg, wp, lp)
	return r
}

func (u *ui) rebuild() {
	if u.mdc != 0 {
		pSelObj.Call(u.mdc, u.oldBm)
		pDelObj.Call(u.bm)
		pDelDC.Call(u.mdc)
	}
	hdc, _, _ := pGetDC.Call(u.hwnd)
	u.mdc, _, _ = pCreateDC.Call(hdc)
	bi := bmih{W: int32(u.w), H: -int32(u.h), Planes: 1, Bits: 32}
	bi.Size = uint32(unsafe.Sizeof(bi))
	var bits unsafe.Pointer
	u.bm, _, _ = pDIB.Call(hdc, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	pRelDC.Call(u.hwnd, hdc)
	u.oldBm, _, _ = pSelObj.Call(u.mdc, u.bm)
	pBkMode.Call(u.mdc, 1)
	u.bb = buf{w: u.w, h: u.h, pix: unsafe.Slice((*uint32)(bits), u.w*u.h)}
	u.bb.noclip()
	u.bg0 = genBG(u.w, u.h)
	u.layer = make([]uint32, len(u.bg0))
	copy(u.layer, u.bg0)
	u.baked = map[rect]bool{}
	u.needBake = true
	if len(u.parts) == 0 {
		cols := []uint32{0xFFFFFF, 0xC4B5FD, 0x5EEAD4, 0xF0ABFC, 0x93C5FD}
		for i := 0; i < 54; i++ {
			u.parts = append(u.parts, particle{x: rand.Float64(), y: rand.Float64(), vx: (rand.Float64() - .5) * 0.00012, vy: -0.00008 - rand.Float64()*0.00022,
				r: 0.8 + rand.Float64()*2.2, ph: rand.Float64() * 6.28, col: cols[rand.Intn(len(cols))]})
		}
	}
}

// bake re-renders the static glass layer for the cards of the current page.
func (u *ui) bake(cards []rect) {
	copy(u.layer, u.bg0)
	tmp := buf{w: u.w, h: u.h, pix: u.layer}
	tmp.noclip()
	u.baked = map[rect]bool{}
	for _, c := range cards {
		glass(&tmp, c, float64(u.s(18)), 1)
		u.baked[c] = true
	}
	tmp.rr(0, 0, u.w, 1, 0, 0xFFFFFF, 0xFFFFFF, 0.12, false)
	tmp.rr(0, u.h-1, u.w, 1, 0, 0xFFFFFF, 0xFFFFFF, 0.12, false)
	tmp.rr(0, 0, 1, u.h, 0, 0xFFFFFF, 0xFFFFFF, 0.12, false)
	tmp.rr(u.w-1, 0, 1, u.h, 0, 0xFFFFFF, 0xFFFFFF, 0.12, false)
}

func (u *ui) card(r rect) {
	u.cards = append(u.cards, r)
	if !u.baked[r] {
		u.needBake = true
	}
}

func (u *ui) step() {
	for i := range u.parts {
		p := &u.parts[i]
		p.x += p.vx
		p.y += p.vy
		if p.y < -0.02 {
			p.y, p.x = 1.02, rand.Float64()
		}
		if p.x < -0.02 {
			p.x = 1.02
		} else if p.x > 1.02 {
			p.x = -0.02
		}
	}
}

func (u *ui) hitAt(x, y int) int {
	for i := len(u.hits) - 1; i >= 0; i-- {
		h := u.hits[i]
		if x >= h.r.x && y >= h.r.y && x < h.r.x+h.r.w && y < h.r.y+h.r.h {
			return h.id
		}
	}
	return 0
}

func (u *ui) clampScroll() {
	mx := float64(max(0, u.total-u.vp.h))
	u.scroll = math.Max(0, math.Min(mx, u.scroll))
}

func (u *ui) thumbY() float64 {
	if u.total <= u.vp.h {
		return float64(u.vp.y)
	}
	th := math.Max(float64(u.s(34)), float64(u.vp.h)*float64(u.vp.h)/float64(u.total))
	return float64(u.vp.y) + (float64(u.vp.h)-th)*u.scroll/float64(u.total-u.vp.h)
}

func ptrU16(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }

func (u *ui) txt(s string, r rect, f int, col uint32, fl uint32) {
	u.ops = append(u.ops, textOp{s: s, r: r, f: f, col: col, fl: fl})
}

// txtc draws text clipped to the current list viewport.
func (u *ui) txtc(s string, r rect, f int, col uint32, fl uint32) {
	c := u.curClip
	u.ops = append(u.ops, textOp{s: s, r: r, f: f, col: col, fl: fl, clip: &c})
}

func (u *ui) tw(f int, s string) int {
	pSelObj.Call(u.mdc, u.fonts[f])
	var sz [2]int32
	p, _ := windows.UTF16FromString(s)
	pTxtExt.Call(u.mdc, uintptr(unsafe.Pointer(&p[0])), uintptr(len(p)-1), uintptr(unsafe.Pointer(&sz[0])))
	return int(sz[0])
}

const (
	dtC  = 1 | 4 | 0x20 | 0x800
	dtL  = 0 | 4 | 0x20 | 0x800 | 0x8000
	dtR  = 2 | 4 | 0x20 | 0x800 | 0x8000
	dtLn = 0 | 4 | 0x20 | 0x800
	dtW  = 0x10 | 0x800 // wrap, top-left
)

func (u *ui) button(r rect, label string, id int, primary, enabled bool) {
	b := &u.bb
	hov := enabled && u.hover == id
	prs := enabled && u.down == id
	al := 1.0
	if !enabled {
		al = 0.4
	}
	rad := float64(r.h) / 2
	if primary {
		for i := 3; i >= 1; i-- {
			g := u.s(i * 3)
			b.rr(r.x-g, r.y-g, r.w+2*g, r.h+2*g, rad+float64(g), cViolet, cPink, 0.06*al*(1+0.5*math.Sin(u.t*2)*0.3), false)
		}
		c1, c2 := uint32(cViolet), uint32(cPink)
		if hov {
			c1, c2 = lerpC(c1, 0xFFFFFF, .15), lerpC(c2, 0xFFFFFF, .15)
		}
		if prs {
			c1, c2 = lerpC(c1, 0, .2), lerpC(c2, 0, .2)
		}
		b.rr(r.x, r.y, r.w, r.h, rad, c1, c2, 0.95*al, false)
		b.stroke(r.x, r.y, r.w, r.h, rad, 0xFFFFFF, 0.35*al)
	} else {
		a := 0.07
		if hov {
			a = 0.15
		}
		if prs {
			a = 0.22
		}
		b.rr(r.x, r.y, r.w, r.h, rad, 0xFFFFFF, 0xC4B5FD, a*al, true)
		b.stroke(r.x, r.y, r.w, r.h, rad, 0xFFFFFF, 0.20*al)
	}
	col := uint32(0xFFFFFF)
	if !enabled {
		col = cDim
	}
	u.txt(label, r, fBtn, col, dtC)
	if enabled {
		u.hits = append(u.hits, hit{r, id})
	}
}

func (u *ui) chip(r rect, label string, col uint32) {
	u.bb.rr(r.x, r.y, r.w, r.h, float64(r.h)/2, col, col, 0.16, false)
	u.bb.stroke(r.x, r.y, r.w, r.h, float64(r.h)/2, col, 0.45)
	u.txt(label, r, fChip, col, dtC)
}

func (u *ui) chipc(r rect, label string, col uint32) {
	u.bb.rr(r.x, r.y, r.w, r.h, float64(r.h)/2, col, col, 0.16, false)
	u.bb.stroke(r.x, r.y, r.w, r.h, float64(r.h)/2, col, 0.45)
	u.txtc(label, r, fChip, col, dtC)
}

func (u *ui) toggle(r rect, on bool) {
	b := &u.bb
	if on {
		b.rr(r.x, r.y, r.w, r.h, float64(r.h)/2, cViolet, 0x22D3EE, 0.95, false)
	} else {
		b.rr(r.x, r.y, r.w, r.h, float64(r.h)/2, 0xFFFFFF, 0xFFFFFF, 0.16, false)
		b.stroke(r.x, r.y, r.w, r.h, float64(r.h)/2, 0xFFFFFF, 0.3)
	}
	kx := r.x + r.h/2
	if on {
		kx = r.x + r.w - r.h/2
	}
	b.disc(float64(kx), float64(r.y+r.h/2), float64(r.h)/2-float64(u.s(3)), 0xFFFFFF, 1)
}

func (u *ui) checkbox(cb rect, state int) {
	b := &u.bb
	s := u.s
	if state > 0 {
		b.rr(cb.x, cb.y, cb.w, cb.h, float64(s(6)), cViolet, 0x22D3EE, 0.95, false)
		if state == 1 {
			b.line(float64(cb.x+s(4)), float64(cb.y+s(9)), float64(cb.x+s(8)), float64(cb.y+s(13)), float64(s(2)), 0xFFFFFF, 1)
			b.line(float64(cb.x+s(8)), float64(cb.y+s(13)), float64(cb.x+s(14)), float64(cb.y+s(5)), float64(s(2)), 0xFFFFFF, 1)
		} else {
			b.line(float64(cb.x+s(5)), float64(cb.y+s(9)), float64(cb.x+s(13)), float64(cb.y+s(9)), float64(s(2)), 0xFFFFFF, 1)
		}
	} else {
		b.stroke(cb.x, cb.y, cb.w, cb.h, float64(s(6)), 0xFFFFFF, 0.45)
	}
}

// logo draws the "J" app mark.
func (u *ui) logo(x, y, n int) {
	b := &u.bb
	b.rr(x, y, n, n, float64(n)*0.28, cViolet, cPink, 1, true)
	f := func(v float64) float64 { return float64(n) * v }
	fx, fy := float64(x), float64(y)
	th := f(0.125)
	b.line(fx+f(.585), fy+f(.255), fx+f(.585), fy+f(.60), th, 0xFFFFFF, 1)
	b.line(fx+f(.40), fy+f(.255), fx+f(.735), fy+f(.255), th, 0xFFFFFF, 1)
	px, py := fx+f(.585), fy+f(.60)
	for i := 1; i <= 10; i++ {
		a := math.Pi * float64(i) / 10
		qx, qy := fx+f(.435)+f(.15)*math.Cos(a), fy+f(.60)+f(.15)*math.Sin(a)
		b.line(px, py, qx, qy, th, 0xFFFFFF, 1)
		px, py = qx, qy
	}
}

// listView renders a scrollable list; draw gets the row rect (already offset) and a hit id (1000+i).
func (u *ui) listView(vp rect, n int, hOf func(i int) int, draw func(i int, r rect, id int)) {
	b := &u.bb
	s := u.s
	u.vp = vp
	u.curClip = vp
	u.rowY = u.rowY[:0]
	y := 0
	for i := 0; i < n; i++ {
		u.rowY = append(u.rowY, y)
		y += hOf(i)
	}
	u.total = y
	u.clampScroll()
	b.clip(vp)
	for i := 0; i < n; i++ {
		h := hOf(i)
		y0 := vp.y + u.rowY[i] - int(u.scroll)
		if y0+h < vp.y || y0 > vp.y+vp.h {
			continue
		}
		id := 1000 + i
		rr := rect{vp.x, y0, vp.w - s(14), h}
		hy0, hy1 := max(rr.y, vp.y), min(rr.y+rr.h, vp.y+vp.h)
		if hy1 > hy0 {
			u.hits = append(u.hits, hit{rect{rr.x, hy0, rr.w, hy1 - hy0}, id})
		}
		if u.hover == id {
			b.rr(rr.x, rr.y+1, rr.w, rr.h-2, float64(s(10)), 0xFFFFFF, 0xFFFFFF, 0.06, false)
		}
		draw(i, rr, id)
	}
	b.noclip()
	if u.total > vp.h {
		tx := vp.x + vp.w - s(6)
		b.rr(tx, vp.y, s(4), vp.h, float64(s(2)), 0xFFFFFF, 0xFFFFFF, 0.06, false)
		th := int(math.Max(float64(s(34)), float64(vp.h)*float64(vp.h)/float64(u.total)))
		ty := int(u.thumbY())
		a := 0.28
		if u.hover == 5000 || u.down == 5000 {
			a = 0.55
		}
		b.rr(tx-1, ty, s(6), th, float64(s(3)), 0xC4B5FD, 0xC4B5FD, a, false)
		u.hits = append(u.hits, hit{rect{tx - s(5), ty, s(14), th}, 5000})
		u.hits = append(u.hits, hit{rect{tx - s(5), vp.y, s(14), vp.h}, 5001})
	}
}

func cref(c uint32) uintptr { return uintptr((c&255)<<16 | c&0xFF00 | c>>16&255) }

func (u *ui) flush() {
	pFlush.Call()
	cur := -1
	var rgn uintptr
	for _, o := range u.ops {
		if o.f != cur {
			pSelObj.Call(u.mdc, u.fonts[o.f])
			cur = o.f
		}
		if o.clip != nil {
			rgn, _, _ = pRgn.Call(uintptr(o.clip.x), uintptr(o.clip.y), uintptr(o.clip.x+o.clip.w), uintptr(o.clip.y+o.clip.h))
			pClipRgn.Call(u.mdc, rgn)
		}
		pTxtCol.Call(u.mdc, cref(o.col))
		r := rc32{int32(o.r.x), int32(o.r.y), int32(o.r.x + o.r.w), int32(o.r.y + o.r.h)}
		p, _ := windows.UTF16FromString(o.s)
		pDrawText.Call(u.mdc, uintptr(unsafe.Pointer(&p[0])), ^uintptr(0), uintptr(unsafe.Pointer(&r)), uintptr(o.fl))
		if o.clip != nil {
			pClipRgn.Call(u.mdc, 0)
			pDelObj.Call(rgn)
		}
	}
}

var _ = strings.TrimSpace
var _ = os.Getenv
var _ = filepath.Join
