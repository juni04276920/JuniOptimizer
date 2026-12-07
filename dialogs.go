//go:build windows

package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	ole32       = windows.NewLazySystemDLL("ole32.dll")
	comdlg32    = windows.NewLazySystemDLL("comdlg32.dll")
	pCoInit     = ole32.NewProc("CoInitializeEx")
	pCoFree     = ole32.NewProc("CoTaskMemFree")
	pBrowse     = clShell.NewProc("SHBrowseForFolderW")
	pPathFromID = clShell.NewProc("SHGetPathFromIDListW")
	pOpenFile   = comdlg32.NewProc("GetOpenFileNameW")
)

func initCOM() { pCoInit.Call(0, 2) }

type browseInfo struct {
	Owner       uintptr
	Root        uintptr
	DisplayName *uint16
	Title       *uint16
	Flags       uint32
	Fn          uintptr
	LParam      uintptr
	Image       int32
}

func pickFolder(owner uintptr, title string) string {
	name := make([]uint16, 520)
	t, _ := windows.UTF16PtrFromString(title)
	bi := browseInfo{Owner: owner, DisplayName: &name[0], Title: t, Flags: 0x1 | 0x40}
	id, _, _ := pBrowse.Call(uintptr(unsafe.Pointer(&bi)))
	if id == 0 {
		return ""
	}
	defer pCoFree.Call(id)
	p := make([]uint16, 520)
	if r, _, _ := pPathFromID.Call(id, uintptr(unsafe.Pointer(&p[0]))); r == 0 {
		return ""
	}
	return windows.UTF16ToString(p)
}

type openFileName struct {
	StructSize                 uint32
	Owner, Inst                uintptr
	Filter                     *uint16
	CustomFilter               *uint16
	MaxCustFilter, FilterIndex uint32
	File                       *uint16
	MaxFile                    uint32
	FileTitle                  *uint16
	MaxFileTitle               uint32
	InitialDir, Title          *uint16
	Flags                      uint32
	FileOffset, FileExtension  uint16
	DefExt                     *uint16
	CustData                   uintptr
	Hook                       uintptr
	TemplateName               *uint16
	PvReserved                 uintptr
	DwReserved, FlagsEx        uint32
}

func pickFile(owner uintptr, title, filterName, filterPat string) string {
	f := append(append(append(windows.StringToUTF16(filterName), windows.StringToUTF16(filterPat)...), 0), 0)
	file := make([]uint16, 1040)
	t, _ := windows.UTF16PtrFromString(title)
	o := openFileName{Owner: owner, Filter: &f[0], FilterIndex: 1, File: &file[0], MaxFile: uint32(len(file)), Title: t, Flags: 0x1000 | 0x800 | 0x8}
	o.StructSize = uint32(unsafe.Sizeof(o))
	if r, _, _ := pOpenFile.Call(uintptr(unsafe.Pointer(&o))); r == 0 {
		return ""
	}
	return windows.UTF16ToString(file)
}
