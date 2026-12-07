//go:build windows

package main

import (
	"sync/atomic"
	"unsafe"
)

var (
	pSetTimerRes   = ntdll.NewProc("NtSetTimerResolution")
	pQueryTimerRes = ntdll.NewProc("NtQueryTimerResolution")
	timerHeld      atomic.Bool
)

// holdTimerRes: 시스템 타이머 해상도를 가능한 최소(보통 0.5ms)로 요청하고 프로세스가 살아 있는 동안 유지한다.
// (GlobalTimerResolutionRequests=1 이어야 다른 프로세스(게임)에도 전역 적용됨 — 해당 팁은 별도 항목에서 설정)
func holdTimerRes() (ms float64, ok bool) {
	var minR, maxR, cur uint32
	pQueryTimerRes.Call(uintptr(unsafe.Pointer(&minR)), uintptr(unsafe.Pointer(&maxR)), uintptr(unsafe.Pointer(&cur)))
	target := maxR // 가장 촉촉한(작은) 주기, 100ns 단위 (5000 = 0.5ms)
	if target == 0 || target > 10000 {
		target = 5000
	}
	r, _, _ := pSetTimerRes.Call(uintptr(target), 1, uintptr(unsafe.Pointer(&cur)))
	if r != 0 {
		return 0, false
	}
	timerHeld.Store(true)
	return float64(cur) / 10000, true
}
