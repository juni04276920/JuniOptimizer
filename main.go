//go:build windows

package main

import (
	"os"

	"golang.org/x/sys/windows"
)

func main() {
	if !windows.GetCurrentProcessToken().IsElevated() {
		exe, _ := os.Executable()
		if err := windows.ShellExecute(0, ptrU16("runas"), ptrU16(exe), nil, nil, 1); err != nil {
			windows.MessageBox(0, ptrU16("관리자 권한이 필요합니다.\n프로그램을 우클릭 → '관리자 권한으로 실행'을 선택해 주세요."), ptrU16("Juni optimizer"), 0x10)
		}
		return
	}
	runUI()
}
