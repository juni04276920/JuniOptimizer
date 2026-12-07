//go:build windows

package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Game describes a title the optimizer knows how to tune (per-exe tweaks).
type Game struct {
	ID, Name string
	Exes     []string
	Logs     []string // relative to %LOCALAPPDATA%
}

var games = []*Game{
	{"valorant", "VALORANT", []string{"VALORANT-Win64-Shipping.exe", "VALORANT.exe"}, []string{`VALORANT\Saved\Logs`, `VALORANT\Saved\Crashes`, `Riot Games\Riot Client\Logs`}},
	{"lol", "League of Legends", []string{"League of Legends.exe", "LeagueClient.exe", "LeagueClientUx.exe"}, []string{`Riot Games\Riot Client\Logs`}},
	{"ow", "Overwatch 2", []string{"Overwatch.exe"}, nil},
	{"pubg", "PUBG: BATTLEGROUNDS", []string{"TslGame.exe"}, []string{`TslGame\Saved\Logs`, `TslGame\Saved\Crashes`}},
	{"cs2", "Counter-Strike 2", []string{"cs2.exe"}, nil},
	{"apex", "Apex Legends", []string{"r5apex.exe", "r5apex_dx12.exe"}, nil},
	{"fn", "Fortnite", []string{"FortniteClient-Win64-Shipping.exe"}, []string{`FortniteGame\Saved\Logs`, `FortniteGame\Saved\Crashes`}},
}
var uni = &Game{ID: "uni", Name: "유니버셜"}

var (
	gmOnce  sync.Once
	gmFound = map[string][]string{} // game id -> exe paths
)

func fexists(p string) bool { _, err := os.Stat(p); return err == nil }

func gameRoots() []string {
	seen := map[string]bool{}
	var r []string
	add := func(p string) {
		p = strings.TrimRight(p, `\/`)
		k := strings.ToLower(p)
		if p != "" && !seen[k] && fexists(p) {
			seen[k] = true
			r = append(r, p)
		}
	}
	subs := []string{`Riot Games`, `Games`, `Game`, `SteamLibrary\steamapps\common`, `Steam\steamapps\common`, `Epic Games`, `Program Files\Epic Games`, `Program Files (x86)\Steam\steamapps\common`,
		`Program Files\Steam\steamapps\common`, `Program Files (x86)\Overwatch`, `Program Files (x86)\Battle.net`, `Program Files\Battle.net`, `Battle.net`, `Program Files\Riot Games`,
		`Program Files (x86)\Riot Games`, `EA Games`, `Program Files\EA Games`, `Origin Games`, `XboxGames`, `Program Files (x86)\Origin Games`, `Games\Steam\steamapps\common`}
	for l := 'C'; l <= 'Z'; l++ {
		d := fmt.Sprintf(`%c:\`, l)
		if !fexists(d) {
			continue
		}
		for _, s := range subs {
			add(d + s)
		}
	}
	for _, v := range []string{`C:\Program Files (x86)\Steam\steamapps\libraryfolders.vdf`, `C:\Program Files\Steam\steamapps\libraryfolders.vdf`} {
		if b, err := os.ReadFile(v); err == nil {
			for _, m := range regexp.MustCompile(`"path"\s+"([^"]+)"`).FindAllStringSubmatch(string(b), -1) {
				add(filepath.Join(strings.ReplaceAll(m[1], `\\`, `\`), `steamapps\common`))
			}
		}
	}
	for _, rp := range []string{`SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`, `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`} {
		for _, sk := range regSubkeys("HKLM", rp) {
			if l := regStr("HKLM", rp+`\`+sk, "InstallLocation"); l != "" {
				add(l)
			}
		}
	}
	return r
}

func discoverGames() {
	gmOnce.Do(func() {
		want := map[string]*Game{}
		for _, g := range games {
			for _, e := range g.Exes {
				want[strings.ToLower(e)] = g
			}
		}
		add := func(g *Game, p string) {
			for _, x := range gmFound[g.ID] {
				if strings.EqualFold(x, p) {
					return
				}
			}
			gmFound[g.ID] = append(gmFound[g.ID], p)
		}
		sh := &Shared{}
		for _, p := range sh.valorant() {
			add(games[0], p)
		}
		for _, p := range sh.rc {
			add(games[0], p)
		}
		for _, root := range gameRoots() {
			base := strings.Count(root, `\`)
			filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
				if err != nil {
					return nil
				}
				if d.IsDir() {
					if strings.Count(p, `\`)-base > 6 {
						return fs.SkipDir
					}
					return nil
				}
				if g := want[strings.ToLower(d.Name())]; g != nil {
					add(g, p)
				}
				return nil
			})
		}
	})
}

func customExes() []string {
	var r []string
	for _, p := range strings.Split(regStr("HKLM", `SOFTWARE\JuniOptimizer`, "CustomExe"), "|") {
		if p != "" && fexists(p) {
			r = append(r, p)
		}
	}
	return r
}

func addCustomExe(p string) {
	l := customExes()
	for _, x := range l {
		if strings.EqualFold(x, p) {
			return
		}
	}
	regWrite("HKLM", `SOFTWARE\JuniOptimizer`, "CustomExe", regSZ, u16le(strings.Join(append(l, p), "|")))
}

func gameInstalled(g *Game) bool { discoverGames(); return len(gmFound[g.ID]) > 0 }

func exesOf(g *Game) []string {
	discoverGames()
	if g != uni {
		return gmFound[g.ID]
	}
	var r []string
	for _, x := range games {
		r = append(r, gmFound[x.ID]...)
	}
	return append(r, customExes()...)
}

func exeNames(l []string) []string {
	seen := map[string]bool{}
	var r []string
	for _, p := range l {
		n := filepath.Base(p)
		if !seen[strings.ToLower(n)] {
			seen[strings.ToLower(n)] = true
			r = append(r, n)
		}
	}
	return r
}

func gameTweaks(g *Game) []Tweak {
	need := func(c *C) []string {
		l := exesOf(g)
		if len(l) == 0 {
			c.Skip("설치된 게임을 찾지 못함 (설치 후 다시 시도)")
		}
		return l
	}
	mk := func(title string, fn func(c *C, l []string)) Tweak {
		return Tweak{Cat: g.Name, Title: g.Name + " · " + title, Prem: true, Game: g.ID, Run: func(c *C) {
			if l := need(c); len(l) > 0 {
				fn(c, l)
			}
		}}
	}
	t := []Tweak{
		mk("고성능 GPU 고정", func(c *C, l []string) {
			for _, e := range l {
				c.S(`HKCU\Software\Microsoft\DirectX\UserGpuPreferences`, e, "GpuPreference=2;")
			}
		}),
		mk("전체화면 최적화 해제 · 고DPI 처리", func(c *C, l []string) {
			for _, e := range l {
				c.S(`HKCU\Software\Microsoft\Windows NT\CurrentVersion\AppCompatFlags\Layers`, e, "~ DISABLEDXMAXIMIZEDWINDOWEDMODE HIGHDPIAWARE")
			}
		}),
		mk("CPU · I/O 우선순위 High (IFEO)", func(c *C, l []string) {
			for _, n := range exeNames(l) {
				k := `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Image File Execution Options\` + n + `\PerfOptions`
				c.D(k, "CpuPriorityClass", 3)
				c.D(k, "IoPriority", 3)
			}
		}),
		mk("전원 스로틀링 해제 (앱 단위)", func(c *C, l []string) {
			for _, e := range l {
				if _, err := runCmd(30*time.Second, "powercfg", "/powerthrottling", "disable", "/path", e); err == nil {
					c.chg++
					c.undoSh("powercfg", "/powerthrottling", "reset", "/path", e)
				} else {
					c.prot++
				}
			}
		}),
		mk("Defender 실시간 검사 제외 (게임 폴더)", func(c *C, l []string) {
			seen := map[string]bool{}
			var dirs []string
			for _, e := range l {
				d := filepath.Dir(e)
				if !seen[strings.ToLower(d)] {
					seen[strings.ToLower(d)] = true
					dirs = append(dirs, psq(d))
				}
			}
			out, err := runPS(`try{$p=Get-MpPreference}catch{'NODEF';exit 0};try{$cur=@($p.ExclusionPath);foreach($d in @(`+strings.Join(dirs, ",")+`)){if($cur -notcontains $d){Add-MpPreference -ExclusionPath $d -ErrorAction Stop;Write-Output ('X|'+$d)}else{Write-Output 'SAME'}}}catch{Write-Output 'DENY'};exit 0`, 60*time.Second)
			_ = err
			if strings.Contains(out, "NODEF") {
				c.Skip("Windows Defender가 꺼져 있거나 다른 백신 사용 중 — 해당 없음 (정상)")
				return
			}
			for _, ln := range strings.Split(out, "\n") {
				ln = strings.TrimSpace(ln)
				switch {
				case strings.HasPrefix(ln, "X|"):
					c.chg++
					c.undoPS(`Remove-MpPreference -ExclusionPath ` + psq(ln[2:]))
				case ln == "SAME":
					c.same++
				case ln == "DENY":
					c.prot++
				}
			}
		}),
		mk("패킷 우선순위 (DSCP 46 QoS)", func(c *C, l []string) {
			var sb strings.Builder
			sb.WriteString(`$ErrorActionPreference='SilentlyContinue';`)
			for _, n := range exeNames(l) {
				pn := "JuniOptimizer-" + strings.TrimSuffix(n, ".exe")
				sb.WriteString(`if(Get-NetQosPolicy -Name ` + psq(pn) + `){'same'}else{New-NetQosPolicy -Name ` + psq(pn) + ` -AppPathNameMatchCondition ` + psq(n) + ` -DSCPAction 46 -NetworkProfile All|Out-Null;if(Get-NetQosPolicy -Name ` + psq(pn) + `){'add|` + pn + `'}else{'fail'}};`)
			}
			sb.WriteString(`exit 0`)
			out, _ := runPS(sb.String(), 90*time.Second)
			for _, ln := range strings.Split(out, "\n") {
				ln = strings.TrimSpace(ln)
				switch {
				case strings.HasPrefix(ln, "add|"):
					c.chg++
					c.undoPS(`Remove-NetQosPolicy -Name ` + psq(ln[4:]) + ` -Confirm:$false`)
				case ln == "same":
					c.same++
				case ln == "fail":
					c.prot++
				}
			}
			if c.chg+c.same+c.prot == 0 {
				c.Skip("이 PC에서는 QoS 정책을 만들 수 없음 (정상)")
			}
		}),
	}
	if len(g.Logs) > 0 {
		t = append(t, Tweak{Cat: g.Name, Title: g.Name + " · 로그/크래시 정리", Prem: true, Game: g.ID, Run: func(c *C) {
			la := os.Getenv("LOCALAPPDATA")
			var tot int64
			for _, p := range g.Logs {
				f, _ := delTree(filepath.Join(la, p), true)
				tot += f
			}
			c.chg++
			c.Note("%.1f MB 정리", float64(tot)/1048576)
		}})
	}
	return t
}

func init() {
	for _, g := range append(append([]*Game{}, games...), uni) {
		tweaks = append(tweaks, gameTweaks(g)...)
	}
}
