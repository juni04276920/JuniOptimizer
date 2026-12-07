//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// clFastPurge: Windows.old 같은 거대한 폴더를 빠르게 지운다.
//  1. robocopy 빈 폴더 미러(/MIR /B /MT) — 백업 권한으로 ACL을 무시하고 멀티스레드로 삭제 (소유권 획득 전체 순회가 필요 없음)
//  2. 남은 링크/빈 폴더는 네이티브 삭제 (정션은 링크만 제거 — 대상 폴더는 건드리지 않음)
//  3. 그래도 남으면 그때만 소유권 획득(takeown/icacls) 후 재시도
//
// 폴더가 사라졌으면 true.
func clFastPurge(root string, log func(string)) bool {
	clPrivs()
	if !clExists(root) {
		return true
	}
	sd := os.Getenv("SystemDrive")
	if sd == "" {
		sd = "C:"
	}
	empty := filepath.Join(dataDir(), "empty")
	os.MkdirAll(empty, 0o755)
	free0 := clFreeSpace(sd + `\`)
	t0 := time.Now()

	stop := make(chan struct{})
	go func() { // 진행 상황 (여유 공간 증가량 기준, 30초마다)
		tk := time.NewTicker(30 * time.Second)
		defer tk.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tk.C:
				got := clFreeSpace(sd+`\`) - free0
				if got < 0 {
					got = 0
				}
				log(fmt.Sprintf("삭제 진행 중… %.1f GB 확보 · %d초 경과", float64(got)/(1<<30), int(time.Since(t0).Seconds())))
			}
		}
	}()
	// robocopy 종료코드 1~7 은 정상(파일 삭제됨)이라 오류는 무시하고 결과 상태로 판단한다.
	runCmd(45*time.Minute, "robocopy", empty, root, "/MIR", "/B", "/R:0", "/W:0", "/MT:16", "/XJ", "/NFL", "/NDL", "/NJH", "/NJS", "/NP")
	close(stop)

	if clExists(root) { // 정션/잔여 파일/빈 폴더
		clClean(clTarget{root: root}, false)
		clDeleteOne(root)
	}
	if clExists(root) { // 마지막 수단: 소유권 획득 후 재시도 (느림)
		log("일부 항목이 남아 소유권을 가져와 다시 시도합니다…")
		clGrant(root)
		runCmd(30*time.Minute, "robocopy", empty, root, "/MIR", "/B", "/R:0", "/W:0", "/MT:16", "/XJ", "/NFL", "/NDL", "/NJH", "/NJS", "/NP")
		clClean(clTarget{root: root}, false)
		clDeleteOne(root)
	}
	os.Remove(empty)
	return !clExists(root)
}
