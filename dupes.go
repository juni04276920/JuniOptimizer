//go:build windows

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// DupGroup is a set of byte-identical files (hardlinks to the same data are listed once).
type DupGroup struct {
	Size  int64
	Files []string
	Hash  string
}

// DupOpts configures findDupes. MinSize 0 means 100 KB. Cancel may be nil.
type DupOpts struct {
	Roots   []string
	MinSize int64
	Cancel  *atomic.Bool
}

const dpChunk = 64 << 10 // size of the head/tail sample used for the quick comparison

var dpSkipAnywhere = map[string]bool{"$recycle.bin": true, "system volume information": true, "appdata": true, "node_modules": true, ".git": true}

// defaultDupRoots returns the existing personal folders (known-folder aware, so OneDrive-redirected ones work).
func defaultDupRoots() []string {
	type kf struct {
		id   *windows.KNOWNFOLDERID
		name string
	}
	up := os.Getenv("USERPROFILE")
	seen := map[string]bool{}
	var r []string
	for _, k := range []kf{{windows.FOLDERID_Downloads, "Downloads"}, {windows.FOLDERID_Documents, "Documents"}, {windows.FOLDERID_Pictures, "Pictures"},
		{windows.FOLDERID_Videos, "Videos"}, {windows.FOLDERID_Desktop, "Desktop"}, {windows.FOLDERID_Music, "Music"}} {
		p, err := windows.KnownFolderPath(k.id, 0)
		if err != nil || p == "" {
			p = filepath.Join(up, k.name)
		}
		if st, err := os.Stat(p); err == nil && st.IsDir() && !seen[strings.ToLower(p)] {
			seen[strings.ToLower(p)] = true
			r = append(r, p)
		}
	}
	return r
}

// ---------------------------------------------------------------- progress / pool helpers

type dpProg struct {
	mu   sync.Mutex
	last time.Time
	fn   func(string, int, int)
}

// emit forwards progress at most ~10 times per second (force=true always passes).
func (p *dpProg) emit(stage string, done, total int, force bool) {
	if p.fn == nil {
		return
	}
	p.mu.Lock()
	if !force && time.Since(p.last) < 100*time.Millisecond {
		p.mu.Unlock()
		return
	}
	p.last = time.Now()
	p.mu.Unlock()
	func() { defer func() { recover() }(); p.fn(stage, done, total) }()
}

// dpPool runs work(0..n-1) on min(NumCPU,8) goroutines and stops early on cancel. A panic only loses that one item.
func dpPool(n int, cancelled func() bool, work func(i int)) {
	w := min(runtime.NumCPU(), 8)
	if w < 1 {
		w = 1
	}
	var next int64 = -1
	var wg sync.WaitGroup
	for k := 0; k < w; k++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(atomic.AddInt64(&next, 1))
				if i >= n || cancelled() {
					return
				}
				func() { defer func() { recover() }(); work(i) }()
			}
		}()
	}
	wg.Wait()
}

// ---------------------------------------------------------------- hashing

type dpID struct{ vol, hi, lo uint32 }

// dpSample hashes the first and last 64 KB. For files <= 128 KB that covers every byte (so it is the full hash).
// id is non-zero only for hardlinked files (NumberOfLinks > 1).
func dpSample(path string, size int64, buf []byte) (h string, id dpID, linked bool, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	var bi windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &bi) == nil && bi.NumberOfLinks > 1 && (bi.FileIndexHigh|bi.FileIndexLow) != 0 {
		id, linked = dpID{bi.VolumeSerialNumber, bi.FileIndexHigh, bi.FileIndexLow}, true
	}
	hs := sha256.New()
	n := int64(len(buf))
	if size < n {
		n = size
	}
	if k, e := f.ReadAt(buf[:n], 0); int64(k) != n && e != nil {
		return
	}
	hs.Write(buf[:n])
	if size > dpChunk {
		if k, e := f.ReadAt(buf[:dpChunk], size-dpChunk); k != dpChunk && e != nil {
			return
		}
		hs.Write(buf[:dpChunk])
	}
	return hex.EncodeToString(hs.Sum(nil)), id, linked, true
}

func dpFull(path string, buf []byte, cancelled func() bool, onBytes func(int64)) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	h := sha256.New()
	for {
		n, e := f.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
			onBytes(int64(n))
		}
		if e == io.EOF {
			break
		}
		if e != nil || cancelled() {
			return "", false
		}
	}
	return hex.EncodeToString(h.Sum(nil)), true
}

// ---------------------------------------------------------------- scanning

func dpAttrs(i fs.FileInfo) uint32 {
	if s, ok := i.Sys().(*syscall.Win32FileAttributeData); ok {
		return s.FileAttributes
	}
	return 0
}

func dpSkipDir(p string, d fs.DirEntry) bool {
	n := strings.ToLower(d.Name())
	if dpSkipAnywhere[n] {
		return true
	}
	if filepath.Dir(p) == filepath.VolumeName(p)+`\` && (n == "windows" || n == "programdata" || strings.HasPrefix(n, "program files")) {
		return true
	}
	if i, err := d.Info(); err == nil {
		a := dpAttrs(i)
		if a&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || a&(windows.FILE_ATTRIBUTE_HIDDEN|windows.FILE_ATTRIBUTE_SYSTEM) == windows.FILE_ATTRIBUTE_HIDDEN|windows.FILE_ATTRIBUTE_SYSTEM {
			return true
		}
	}
	return false
}

type dpCand struct {
	path string
	size int64
}

// findDupes finds byte-identical files. Stages: walk -> bucket by size -> head/tail hash -> full SHA-256 for survivors.
// progress(stage, done, total): total==0 means unknown; the last stage counts MB. On cancel it returns the groups
// already verified by full hash.
func findDupes(o DupOpts, progress func(stage string, done, total int)) (out []DupGroup) {
	defer func() {
		if recover() != nil && out == nil {
			out = []DupGroup{}
		}
	}()
	if o.MinSize <= 0 {
		o.MinSize = 100 << 10
	}
	cancelled := func() bool { return o.Cancel != nil && o.Cancel.Load() }
	pr := &dpProg{fn: progress}

	// 1) walk
	const st1, st2, st3 = "파일 검색 중", "빠른 비교 중 (일부 내용)", "정밀 비교 중 (전체 내용)"
	bySize := map[int64][]string{}
	seen := map[string]struct{}{}
	count := 0
	const badAttr = windows.FILE_ATTRIBUTE_REPARSE_POINT | windows.FILE_ATTRIBUTE_SYSTEM | windows.FILE_ATTRIBUTE_OFFLINE |
		windows.FILE_ATTRIBUTE_RECALL_ON_OPEN | windows.FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS
	for _, root := range o.Roots {
		root = filepath.Clean(root)
		if st, err := os.Stat(root); err != nil || !st.IsDir() {
			continue
		}
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if cancelled() {
				return fs.SkipAll
			}
			if err != nil {
				if d != nil && d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				if p != root && dpSkipDir(p, d) {
					return fs.SkipDir
				}
				return nil
			}
			info, e := d.Info()
			if e != nil || !info.Mode().IsRegular() || info.Size() < o.MinSize || dpAttrs(info)&badAttr != 0 {
				return nil
			}
			k := strings.ToLower(p)
			if _, dup := seen[k]; dup {
				return nil
			}
			seen[k] = struct{}{}
			bySize[info.Size()] = append(bySize[info.Size()], p)
			count++
			pr.emit(st1, count, 0, false)
			return nil
		})
	}
	pr.emit(st1, count, 0, true)
	seen = nil
	if cancelled() {
		return []DupGroup{}
	}

	// 2) head/tail hash for every file that shares its size with another
	var cands []dpCand
	for sz, l := range bySize {
		if len(l) > 1 {
			for _, p := range l {
				cands = append(cands, dpCand{p, sz})
			}
		}
	}
	bySize = nil
	sort.Slice(cands, func(i, j int) bool { return strings.ToLower(cands[i].path) < strings.ToLower(cands[j].path) })
	type part struct {
		h      string
		id     dpID
		linked bool
		ok     bool
	}
	parts := make([]part, len(cands))
	var done2 int64
	bufs := sync.Pool{New: func() any { b := make([]byte, dpChunk); return &b }}
	dpPool(len(cands), cancelled, func(i int) {
		bp := bufs.Get().(*[]byte)
		defer bufs.Put(bp)
		h, id, linked, ok := dpSample(cands[i].path, cands[i].size, *bp)
		parts[i] = part{h, id, linked, ok}
		pr.emit(st2, int(atomic.AddInt64(&done2, 1)), len(cands), false)
	})
	pr.emit(st2, len(cands), len(cands), true)
	if cancelled() {
		return []DupGroup{}
	}
	type skey struct {
		size int64
		h    string
	}
	groups := map[skey][]int{}
	for i, c := range cands {
		if parts[i].ok {
			k := skey{c.size, parts[i].h}
			groups[k] = append(groups[k], i)
		}
	}
	type job struct {
		size int64
		path string
		gi   int
	}
	type cg struct {
		size int64
		h    string // sample hash, final for files <= 2 chunks
		full bool   // needs the full hash
	}
	var jobs []job
	var cgs []cg
	var res []DupGroup
	var totalBytes int64
	for k, idx := range groups {
		if len(idx) < 2 {
			continue
		}
		// hardlinks count once
		links := map[dpID]bool{}
		var uniq []int
		for _, i := range idx {
			if parts[i].linked {
				if links[parts[i].id] {
					continue
				}
				links[parts[i].id] = true
			}
			uniq = append(uniq, i)
		}
		if len(uniq) < 2 {
			continue
		}
		if k.size <= 2*dpChunk { // the sample covered every byte
			g := DupGroup{Size: k.size, Hash: k.h}
			for _, i := range uniq {
				g.Files = append(g.Files, cands[i].path)
			}
			res = append(res, g)
			continue
		}
		gi := len(cgs)
		cgs = append(cgs, cg{size: k.size, h: k.h, full: true})
		for _, i := range uniq {
			jobs = append(jobs, job{k.size, cands[i].path, gi})
			totalBytes += k.size
		}
	}
	groups = nil

	// 3) full hash of the survivors
	hashes := make([]string, len(jobs))
	var doneBytes int64
	tot := int(totalBytes >> 20)
	if tot < 1 {
		tot = 1
	}
	bigBufs := sync.Pool{New: func() any { b := make([]byte, 1<<20); return &b }}
	dpPool(len(jobs), cancelled, func(i int) {
		bp := bigBufs.Get().(*[]byte)
		defer bigBufs.Put(bp)
		h, ok := dpFull(jobs[i].path, *bp, cancelled, func(n int64) {
			pr.emit(st3, int(atomic.AddInt64(&doneBytes, n)>>20), tot, false)
		})
		if ok {
			hashes[i] = h
		}
	})
	pr.emit(st3, tot, tot, true)
	type fk struct {
		gi int
		h  string
	}
	full := map[fk][]string{}
	for i, j := range jobs {
		if hashes[i] != "" {
			k := fk{j.gi, hashes[i]}
			full[k] = append(full[k], j.path)
		}
	}
	for k, l := range full {
		if len(l) > 1 {
			res = append(res, DupGroup{Size: cgs[k.gi].size, Hash: k.h, Files: l})
		}
	}
	for i := range res {
		sort.Slice(res[i].Files, func(a, b int) bool {
			return strings.ToLower(res[i].Files[a]) < strings.ToLower(res[i].Files[b])
		})
	}
	waste := func(g DupGroup) int64 { return g.Size * int64(len(g.Files)-1) }
	sort.Slice(res, func(i, j int) bool {
		if wi, wj := waste(res[i]), waste(res[j]); wi != wj {
			return wi > wj
		}
		return res[i].Hash < res[j].Hash
	})
	if len(res) > 2000 {
		res = res[:2000]
	}
	return res
}

// ---------------------------------------------------------------- recycle bin

// dpFileOp mirrors SHFILEOPSTRUCTW on 64-bit Windows (56 bytes, natural alignment).
type dpFileOp struct {
	Hwnd    uintptr
	Func    uint32
	From    *uint16
	To      *uint16
	Flags   uint16
	Aborted int32
	Map     uintptr
	Title   *uint16
}

var (
	dpShell    = windows.NewLazySystemDLL("shell32.dll")
	dpFileOpFn = dpShell.NewProc("SHFileOperationW")
)

var (
	_ [unsafe.Sizeof(dpFileOp{}) - 56]byte
	_ [56 - unsafe.Sizeof(dpFileOp{})]byte
)

const (
	dpFoDelete    = 3
	dpFofSilent   = 0x4
	dpFofNoConf   = 0x10
	dpFofUndo     = 0x40
	dpFofNoErrUI  = 0x400
	dpBinKey      = `SOFTWARE\Microsoft\Windows\CurrentVersion\Explorer\BitBucket`
	dpBinMaxRatio = 20 // without a MaxCapacity setting, refuse files above 1/20 of the volume
)

// dpBinLimit decides whether SHFileOperation would really send this file to the Recycle Bin. SHFileOperation with
// NOCONFIRMATION silently deletes permanently when the bin is disabled or the file is too big, so those are refused.
func dpBinProblem(path string, size int64, vol map[string]string) string {
	root := filepath.VolumeName(path) + `\`
	if len(root) != 3 {
		return "네트워크/특수 경로는 휴지통을 쓸 수 없음"
	}
	if r, _ := windows.UTF16PtrFromString(root); windows.GetDriveType(r) != windows.DRIVE_FIXED {
		return "고정 드라이브가 아니라 휴지통을 쓸 수 없음"
	}
	guid, ok := vol[root]
	if !ok {
		buf := make([]uint16, 64)
		r, _ := windows.UTF16PtrFromString(root)
		if windows.GetVolumeNameForVolumeMountPoint(r, &buf[0], uint32(len(buf))) == nil {
			s := windows.UTF16ToString(buf) // \\?\Volume{GUID}\
			if i, j := strings.IndexByte(s, '{'), strings.IndexByte(s, '}'); i >= 0 && j > i {
				guid = s[i : j+1]
			}
		}
		vol[root] = guid
	}
	if v, ok := dgDword("HKCU", dpBinKey, "NukeOnDelete"); ok && v == 1 {
		return "휴지통이 꺼져 있어 영구 삭제됨"
	}
	limit := int64(0)
	if guid != "" {
		k := dpBinKey + `\Volume\` + guid
		if v, ok := dgDword("HKCU", k, "NukeOnDelete"); ok && v == 1 {
			return "이 드라이브는 휴지통이 꺼져 있어 영구 삭제됨"
		}
		if v, ok := dgDword("HKCU", k, "MaxCapacity"); ok && v > 0 {
			limit = int64(v) << 20
		}
	}
	if limit == 0 {
		if _, total := dgDisk(root); total > 0 {
			limit = int64(total*(1<<30)) / dpBinMaxRatio
		}
	}
	if limit > 0 && size > limit {
		return "휴지통 용량보다 커서 영구 삭제될 수 있음"
	}
	return ""
}

// recycleFiles moves files to the Recycle Bin (reversible). ok counts files verified gone afterwards.
// Files that SHFileOperation would delete permanently (bin disabled / too large / network / path > MAX_PATH) are skipped.
func recycleFiles(paths []string) (ok int, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("휴지통 이동 중 오류: %v", r)
		}
	}()
	vol := map[string]string{}
	var todo []string
	skipped := map[string]int{}
	for _, p := range paths {
		p = filepath.Clean(p)
		st, e := os.Lstat(p)
		switch {
		case e != nil:
			if os.IsNotExist(e) {
				ok++ // already gone
			} else {
				skipped["파일에 접근할 수 없음"]++
			}
			continue
		case !filepath.IsAbs(p) || strings.HasPrefix(p, `\\`):
			skipped["지원하지 않는 경로"]++
			continue
		case len(p) >= 259:
			skipped["경로가 너무 길어 휴지통으로 보낼 수 없음"]++
			continue
		}
		if why := dpBinProblem(p, st.Size(), vol); why != "" {
			skipped[why]++
			continue
		}
		todo = append(todo, p)
	}
	for i := 0; i < len(todo); i += 50 {
		chunk := todo[i:min(i+50, len(todo))]
		var u []uint16
		for _, p := range chunk {
			x, e := windows.UTF16FromString(p)
			if e != nil {
				continue
			}
			u = append(u, x...) // x already ends with its NUL
		}
		u = append(u, 0) // list terminator (double NUL)
		op := dpFileOp{Func: dpFoDelete, From: &u[0], Flags: dpFofUndo | dpFofNoConf | dpFofSilent | dpFofNoErrUI}
		dpFileOpFn.Call(uintptr(unsafe.Pointer(&op)))
		runtime.KeepAlive(u)
		for _, p := range chunk {
			if _, e := os.Lstat(p); e != nil {
				ok++
			} else {
				skipped["삭제하지 못함 (사용 중이거나 권한 없음)"]++
			}
		}
	}
	if len(skipped) > 0 {
		var parts []string
		for why, n := range skipped {
			parts = append(parts, fmt.Sprintf("%d개: %s", n, why))
		}
		sort.Strings(parts)
		err = fmt.Errorf("일부 파일을 휴지통으로 보내지 못했습니다 (%s)", strings.Join(parts, " / "))
	}
	return
}
