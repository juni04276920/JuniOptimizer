//go:build windows

package main

// 라이선스 키 입력칸 (직접 입력 / Ctrl+V / 붙여넣기 버튼 / Enter) + 로그아웃.

import (
	"math"
	"regexp"
	"strings"
	"sync"
)

const (
	idKeyField  = 14001 // 입력칸 (클릭용)
	idKeySubmit = 14002 // 인증하기
	idKeyPaste  = 14003 // 붙여넣기
	idKeyLogout = 14004 // 키 삭제 / 로그아웃
)

var (
	keyMu      sync.Mutex
	keyBuf     string // 영문/숫자만, 최대 25자 (대시는 화면 표시 때만 붙임)
	keyBusy    bool   // 인증 요청 진행 중
	keyVisible bool   // 이번 프레임에 입력칸이 그려졌는지 (WM_CHAR 처리 여부)
	licBusy    bool   // 시작 시 자동 로그인 진행 중 (A.mu 로 보호)
)

var keyRe = regexp.MustCompile(`[A-Za-z0-9]{5}(?:-[A-Za-z0-9]{5}){4}`)

// cleanKey: 붙여넣은 텍스트에서 키만 뽑는다.
func cleanKey(s string) string {
	if m := keyRe.FindString(s); m != "" {
		s = m
	}
	var b strings.Builder
	for _, c := range strings.ToUpper(s) {
		if c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' {
			b.WriteRune(c)
		}
	}
	return b.String()
}

func formatKey(raw string) string {
	var b strings.Builder
	for i, c := range raw {
		if i > 0 && i%5 == 0 {
			b.WriteByte('-')
		}
		b.WriteRune(c)
	}
	return b.String()
}

func keyAdd(s string) {
	keyMu.Lock()
	raw := keyBuf + cleanKey(s)
	if len(raw) > 25 {
		raw = raw[:25]
	}
	keyBuf = raw
	keyMu.Unlock()
}

func keyClear() { keyMu.Lock(); keyBuf = ""; keyMu.Unlock() }

// prefillKey: 자동 로그인에 실패했을 때, 저장돼 있던 키를 입력칸에 채워 둔다.
func prefillKey() {
	if k, _ := loadKey(); k != "" {
		keyMu.Lock()
		keyBuf = cleanKey(k)
		keyMu.Unlock()
	}
}

// keyChar: WM_CHAR 처리. 처리했으면 true.
func keyChar(r rune) bool {
	if !keyVisible {
		return false
	}
	switch {
	case r == 8: // Backspace
		keyMu.Lock()
		if n := len(keyBuf); n > 0 {
			keyBuf = keyBuf[:n-1]
		}
		keyMu.Unlock()
	case r == 0x7F: // Ctrl+Backspace
		keyClear()
	case r == 13: // Enter
		submitKey()
	case r == 27: // Esc
		keyClear()
	case r == 0x16: // Ctrl+V
		pasteKey()
	case r >= '0' && r <= '9', r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z':
		keyAdd(string(r))
	}
	return true
}

func pasteKey() {
	t := clipGet()
	if cleanKey(t) == "" {
		A.setStatus("클립보드에 키가 없습니다 — 키를 복사한 뒤 다시 눌러 주세요")
		return
	}
	keyClear()
	keyAdd(t)
	keyMu.Lock()
	n := len(keyBuf)
	keyMu.Unlock()
	if n == 25 {
		submitKey() // 25자리가 다 채워졌으면 바로 인증
	}
}

func submitKey() {
	keyMu.Lock()
	raw, busy := keyBuf, keyBusy
	keyMu.Unlock()
	if busy {
		return
	}
	if len(raw) != 25 {
		A.mu.Lock()
		A.popup, A.popupF = "키 25자리를 모두 입력해 주세요 (현재 "+itoa(len(raw))+"/25)", 0x30
		A.mu.Unlock()
		return
	}
	keyMu.Lock()
	keyBusy = true
	keyMu.Unlock()
	go func() {
		A.setStatus("라이선스 확인 중…")
		st := activate(formatKey(raw))
		k, _ := loadKey()
		keyMask = maskKey(k)
		keyMu.Lock()
		keyBusy = false
		keyMu.Unlock()
		A.mu.Lock()
		A.lic, A.status = st, st.Msg
		if st.OK {
			A.popup, A.popupF = "라이선스가 등록되었습니다 — "+st.Chip+"\n다음 실행부터는 자동으로 로그인됩니다.", 0x40
		} else {
			A.popup, A.popupF = st.Msg, 0x30
		}
		A.mu.Unlock()
	}()
}

func logoutKey() {
	if msgBox("저장된 키를 삭제하고 로그아웃할까요?\n(다음 실행부터 자동 로그인되지 않습니다)", 0x24) != 6 {
		return
	}
	clearKey()
	keyClear()
	keyMask = maskKey("")
	A.mu.Lock()
	A.lic = noLic("로그아웃되었습니다 — 다른 키를 입력해 주세요")
	A.status = A.lic.Msg
	A.mu.Unlock()
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

// keyField: 유리 느낌의 입력칸. 포커스 글로우 + 깜빡이는 커서 + 자릿수 표시.
func (u *ui) keyField(r rect) {
	s := u.s
	b := &u.bb
	keyVisible = true
	keyMu.Lock()
	raw, busy := keyBuf, keyBusy
	keyMu.Unlock()
	rad := float64(s(14))
	for i := 3; i >= 1; i-- {
		g := s(i * 2)
		b.rr(r.x-g, r.y-g, r.w+2*g, r.h+2*g, rad+float64(g), cViolet, cPink, 0.05+0.02*math.Sin(u.t*2.4), false)
	}
	b.rr(r.x, r.y, r.w, r.h, rad, 0x07061A, 0x14103A, 0.66, true)
	b.stroke(r.x, r.y, r.w, r.h, rad, lerpC(cViolet, cAccent, 0.5+0.4*math.Sin(u.t*2.4)), 0.85)

	tx := r.x + s(18)
	if raw == "" {
		u.txt("XXXXX-XXXXX-XXXXX-XXXXX-XXXXX", rect{tx, r.y, r.w - s(110), r.h}, fBold, cDim, dtL)
	} else {
		shown := formatKey(raw)
		u.txt(shown, rect{tx, r.y, r.w - s(110), r.h}, fBold, cText, dtL)
	}
	cnt := uint32(cDim)
	if len(raw) == 25 {
		cnt = cCyan
	}
	u.txt(itoa(len(raw))+" / 25", rect{r.x + r.w - s(96), r.y, s(80), r.h}, fSmall, cnt, dtR)
	if !busy && int(u.t*2.2)%2 == 0 {
		cx := tx + s(1)
		if raw != "" {
			cx += u.tw(fBold, formatKey(raw)) + s(2)
		}
		b.rr(cx, r.y+s(13), s(2), r.h-s(26), 0, cText, cText, 0.9, false)
	}
	u.hits = append(u.hits, hit{r, idKeyField})
}

// keyOK: 인증 버튼 활성 여부
func keyOK() bool {
	keyMu.Lock()
	defer keyMu.Unlock()
	return !keyBusy && !licBusy
}
