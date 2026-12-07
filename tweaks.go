//go:build windows

package main

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

type Tweak struct {
	Cat, Title string
	Lv         int
	Prem       bool
	Game       string
	Run        func(c *C)
}

type rv struct {
	k, n string
	v    uint32
}

const (
	cVal  = "VALORANT 전용"
	cGpu  = "그래픽 · GPU"
	cNet  = "네트워크 · 핑"
	cPow  = "전원 · CPU"
	cSch  = "스케줄러 · 메모리"
	cBoot = "부팅 · 타이머"
	cSvc  = "서비스"
	cTask = "작업 스케줄러"
	cPriv = "개인정보 · 텔레메트리"
	cIn   = "입력 · UI"
	cCl   = "정리"
	cSec  = "보안 완화"
)

const cWin = "Windows 기본"

var catOrder = []string{cWin, cSvc, cTask, cPriv, cIn, cGpu, cNet, cPow, cSch, cBoot, cSec}
var tweaks []Tweak

func add(cat string, lv int, title string, fn func(c *C)) {
	prem := cat != cWin && cat != cSvc && cat != cTask && cat != cPriv && cat != cIn
	tweaks = append(tweaks, Tweak{Cat: cat, Title: title, Lv: lv, Prem: prem, Run: fn})
}

func (c *C) Ds(l []rv) {
	for _, r := range l {
		c.D(r.k, r.n, r.v)
	}
}

func svcTweak(cat string, lv int, title string, start uint32, names ...string) {
	add(cat, lv, title, func(c *C) {
		n := 0
		for _, s := range names {
			if c.svc(s, start) {
				n++
			}
		}
		if n == 0 {
			c.Skip("대상 서비스가 시스템에 없음")
			return
		}
		c.Note("서비스 %d개", n)
	})
}

func needValo(c *C) []string {
	v := c.sh.valorant()
	if len(v) == 0 {
		c.Skip("VALORANT 설치를 찾지 못함")
	}
	return v
}

const (
	wuKey   = `HKLM\SOFTWARE\Policies\Microsoft\Windows`
	cuKey   = `HKCU\Software\Microsoft\Windows\CurrentVersion`
	clsNet  = `SYSTEM\CurrentControlSet\Control\Class\{4d36e972-e325-11ce-bfc1-08002be10318}`
	clsDisp = `SYSTEM\CurrentControlSet\Control\Class\{4d36e968-e325-11ce-bfc1-08002be10318}`
	ifaces  = `SYSTEM\CurrentControlSet\Services\Tcpip\Parameters\Interfaces`
	mmKey   = `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Multimedia\SystemProfile`
	memKey  = `HKLM\SYSTEM\CurrentControlSet\Control\Session Manager\Memory Management`
)

func hasVal(root, path, name string) bool {
	_, d, ok := regRead(root, path, name)
	return ok && len(d) > 4
}

func init() {
	// ------------------------------------------------------------ Windows basics
	add(cWin, 1, "Game Mode 켜기 · Game DVR/Game Bar 끄기", func(c *C) {
		gb, gc := `HKCU\Software\Microsoft\GameBar`, `HKCU\System\GameConfigStore`
		c.Ds([]rv{{gb, "AllowAutoGameMode", 1}, {gb, "AutoGameModeEnabled", 1}, {gb, "ShowStartupPanel", 0}, {gb, "UseNexusForGameBarEnabled", 0},
			{gc, "GameDVR_Enabled", 0}, {gc, "GameDVR_FSEBehaviorMode", 2}, {gc, "GameDVR_HonorUserFSEBehaviorMode", 1},
			{gc, "GameDVR_DXGIHonorFSEWindowsCompatible", 1}, {gc, "GameDVR_EFSEFeatureFlags", 0},
			{cuKey + `\GameDVR`, "AppCaptureEnabled", 0}, {wuKey + `\GameDVR`, "AllowGameDVR", 0}})
	})

	// ------------------------------------------------------------ GPU
	add(cGpu, 1, "NVIDIA 텔레메트리 · 오버레이 수집 끄기", func(c *C) {
		k := `HKLM\SOFTWARE\NVIDIA Corporation\Global\FTS`
		c.Ds([]rv{{k, "EnableRID44231", 0}, {k, "EnableRID64640", 0}, {k, "EnableRID66610", 0}})
	})
	add(cGpu, 1, "Windows Update의 GPU 드라이버 자동 교체 차단", func(c *C) {
		c.D(wuKey+`\WindowsUpdate`, "ExcludeWUDriversInQualityUpdate", 1)
	})
	add(cGpu, 2, "하드웨어 가속 GPU 스케줄링 (HAGS) 켜기", func(c *C) { c.D(`HKLM\SYSTEM\CurrentControlSet\Control\GraphicsDrivers`, "HwSchMode", 2) })
	add(cGpu, 2, "DirectX 플립 모델 업그레이드 (창모드 지연 감소)", func(c *C) {
		c.S(`HKCU\Software\Microsoft\DirectX\UserGpuPreferences`, "DirectXUserGlobalSettings", "SwapEffectUpgradeEnable=1;")
	})
	add(cGpu, 2, "NVIDIA 최대 성능 P-State 고정 (PowerMizer)", func(c *C) {
		n := 0
		for _, sk := range regSubkeys("HKLM", clsDisp) {
			if len(sk) != 4 || !strings.Contains(strings.ToUpper(regStr("HKLM", clsDisp+`\`+sk, "DriverDesc")), "NVIDIA") {
				continue
			}
			k := `HKLM\` + clsDisp + `\` + sk
			c.Ds([]rv{{k, "PerfLevelSrc", 0x2222}, {k, "PowerMizerEnable", 1}, {k, "PowerMizerLevel", 1}, {k, "PowerMizerLevelAC", 1}, {k, "DisableDynamicPstate", 1}})
			n++
		}
		if n == 0 {
			c.Skip("NVIDIA GPU를 찾지 못함")
		}
	})
	add(cGpu, 3, "MSI(메시지 시그널 인터럽트) 모드 — GPU · 랜카드", func(c *C) {
		n := 0
		for _, dev := range regSubkeys("HKLM", `SYSTEM\CurrentControlSet\Enum\PCI`) {
			for _, in := range regSubkeys("HKLM", `SYSTEM\CurrentControlSet\Enum\PCI\`+dev) {
				base := `SYSTEM\CurrentControlSet\Enum\PCI\` + dev + `\` + in
				cl, cg := regStr("HKLM", base, "Class"), strings.ToLower(regStr("HKLM", base, "ClassGUID"))
				if cl == "Display" || cl == "Net" || strings.Contains(cg, "4d36e968") || strings.Contains(cg, "4d36e972") {
					c.D(`HKLM\`+base+`\Device Parameters\Interrupt Management\MessageSignaledInterruptProperties`, "MSISupported", 1)
					n++
				}
			}
		}
		if n == 0 {
			c.Skip("PCI GPU/NIC 없음")
		}
	})
	add(cGpu, 3, "MPO(멀티플레인 오버레이) 끄기 — 스터터/깜빡임 완화", func(c *C) { c.D(`HKLM\SOFTWARE\Microsoft\Windows\Dwm`, "OverlayTestMode", 5) })

	// ------------------------------------------------------------ Network
	add(cNet, 1, "TCP 스택 저지연 설정 (netsh)", func(c *C) {
		first := c.j.Meta["tcp2"] == "" // netsh 는 현재값 비교가 어려워, 처음 적용만 '변경'으로 집계
		n := 0
		for _, a := range []string{"autotuninglevel=normal", "rss=enabled", "rsc=disabled", "ecncapability=disabled", "timestamps=disabled", "nonsackrttresiliency=disabled"} {
			if _, err := c.run("netsh", "int", "tcp", "set", "global", a); err == nil {
				n++
			}
		}
		if _, err := c.run("netsh", "int", "tcp", "set", "heuristics", "disabled"); err == nil {
			n++
		}
		// 연결 첫 패킷 유실 시 재전송 대기 3000ms → 2000ms (접속/매칭 지연 감소). 지원 안 하는 빌드는 조용히 건너뜀
		if _, err := runCmd(30*time.Second, "netsh", "int", "tcp", "set", "global", "initialRto=2000"); err == nil {
			n++
			c.undoSh("netsh", "int", "tcp", "set", "global", "initialRto=3000")
		}
		c.undoSh("netsh", "int", "tcp", "set", "heuristics", "enabled")
		c.undoSh("netsh", "int", "tcp", "set", "global", "rsc=enabled")
		if first {
			c.chg += n
			c.j.Meta["tcp2"] = "1"
			c.j.save()
		} else {
			c.same++
		}
	})
	add(cNet, 2, "TCP/AFD 레지스트리 · DNS 해석 우선순위", func(c *C) {
		tp, sp := `HKLM\SYSTEM\CurrentControlSet\Services\Tcpip\Parameters`, `HKLM\SYSTEM\CurrentControlSet\Services\Tcpip\ServiceProvider`
		afd := `HKLM\SYSTEM\CurrentControlSet\Services\AFD\Parameters`
		c.Ds([]rv{{tp, "TcpTimedWaitDelay", 30}, {tp, "MaxUserPort", 65534}, {tp, "EnablePMTUDiscovery", 1}, {tp, "EnablePMTUBHDetect", 0},
			{tp, "SackOpts", 1}, {tp, "TcpMaxDataRetransmissions", 5}, {afd, "FastSendDatagramThreshold", 64000}, {afd, "FastCopyReceiveThreshold", 64000},
			{sp, "LocalPriority", 4}, {sp, "HostsPriority", 5}, {sp, "DnsPriority", 6}, {sp, "NetbtPriority", 7}})
	})
	add(cNet, 2, "Nagle 알고리즘 끄기 (활성 어댑터)", func(c *C) {
		n := 0
		for _, g := range regSubkeys("HKLM", ifaces) {
			if !hasVal("HKLM", ifaces+`\`+g, "DhcpIPAddress") && !hasVal("HKLM", ifaces+`\`+g, "IPAddress") {
				continue
			}
			k := `HKLM\` + ifaces + `\` + g
			c.Ds([]rv{{k, "TcpAckFrequency", 1}, {k, "TCPNoDelay", 1}, {k, "TcpDelAckTicks", 0}})
			n++
		}
		if n == 0 {
			c.Skip("IP가 할당된 어댑터 없음")
		}
	})
	add(cNet, 2, "랜카드 절전/EEE/인터럽트 조절/오프로드 해제 (재연결 발생)", func(c *C) {
		kw := []string{"*EEE", "EEELinkAdvertisement", "EnableGreenEthernet", "GreenEthernet", "EnablePME", "*FlowControl", "*InterruptModeration", "*LsoV2IPv4",
			"*LsoV2IPv6", "*WakeOnMagicPacket", "*WakeOnPattern", "ULPMode", "EnableSavePowerNow", "PowerSavingMode", "GigaLite", "AdvancedEEE", "*PMARPOffload", "*PMNSOffload"}
		n := 0
		for _, sk := range regSubkeys("HKLM", clsNet) {
			p := clsNet + `\` + sk
			id := strings.ToLower(regStr("HKLM", p, "ComponentId"))
			if !strings.HasPrefix(id, `pci\`) && !strings.HasPrefix(id, `usb\`) {
				continue
			}
			n++
			for _, k := range kw {
				if _, _, ok := regRead("HKLM", p, k); ok {
					c.S(`HKLM\`+p, k, "0")
				}
			}
		}
		if n == 0 {
			c.Skip("물리 네트워크 어댑터 없음")
			return
		}
		if c.chg > 0 {
			c.ps(`$ErrorActionPreference='SilentlyContinue';Get-NetAdapter -Physical|Where-Object Status -eq 'Up'|Restart-NetAdapter;$t=0;while($t -lt 25 -and -not (Get-NetAdapter -Physical|Where-Object Status -eq 'Up')){Start-Sleep 1;$t++};exit 0`)
		}
	})
	add(cNet, 2, "DNS 1.1.1.1 / 1.0.0.1 (Cloudflare) 적용", func(c *C) {
		out, err := c.ps(`$ErrorActionPreference='SilentlyContinue';$t=0;while($t -lt 25 -and -not (Get-NetAdapter -Physical|Where-Object Status -eq 'Up')){Start-Sleep 1;$t++};foreach($a in (Get-NetAdapter -Physical|Where-Object Status -eq 'Up')){$ns=(Get-ItemProperty ('HKLM:\SYSTEM\CurrentControlSet\Services\Tcpip\Parameters\Interfaces\'+$a.InterfaceGuid)).NameServer;Write-Output ('A|'+$a.ifIndex+'|'+$ns);Set-DnsClientServerAddress -InterfaceIndex $a.ifIndex -ServerAddresses ('1.1.1.1','1.0.0.1')};Clear-DnsClientCache;exit 0`)
		if err != nil {
			return
		}
		n := 0
		for _, ln := range strings.Split(out, "\n") {
			f := strings.Split(strings.TrimSpace(ln), "|")
			if len(f) >= 2 && f[0] == "A" {
				ns := ""
				if len(f) > 2 {
					ns = strings.TrimSpace(f[2])
				}
				if ns == "" {
					c.undoPS(`Set-DnsClientServerAddress -InterfaceIndex ` + f[1] + ` -ResetServerAddresses`)
				} else {
					var q []string
					for _, s := range strings.FieldsFunc(ns, func(r rune) bool { return r == ',' || r == ' ' }) {
						q = append(q, psq(s))
					}
					c.undoPS(`Set-DnsClientServerAddress -InterfaceIndex ` + f[1] + ` -ServerAddresses (` + strings.Join(q, ",") + `)`)
				}
				n++
			}
		}
		if n == 0 {
			c.Skip("연결된 어댑터 없음")
			return
		}
		c.chg += n
	})
	add(cNet, 2, "IPv4 우선 (듀얼스택 지연 방지)", func(c *C) {
		c.D(`HKLM\SYSTEM\CurrentControlSet\Services\Tcpip6\Parameters`, "DisabledComponents", 0x20)
	})
	add(cNet, 3, "Teredo · 6to4 · ISATAP 터널 끄기", func(c *C) {
		for _, a := range [][]string{{"interface", "teredo", "set", "state", "disabled"}, {"interface", "6to4", "set", "state", "disabled"}, {"interface", "isatap", "set", "state", "disabled"}} {
			if _, err := runCmd(30*time.Second, "netsh", a...); err == nil {
				c.chg++
				u := append([]string{}, a...)
				u[len(u)-1] = "default"
				c.undoSh(append([]string{"netsh"}, u...)...)
			} else {
				c.Note("%s 미지원 PC라 건너뜀", a[1])
			}
		}
		if c.chg == 0 {
			c.Skip("이 PC는 터널 어댑터 설정을 지원하지 않음 (정상)")
		}
	})
	add(cNet, 3, "NetBIOS · LLMNR 잡음 트래픽 차단", func(c *C) {
		for _, g := range regSubkeys("HKLM", `SYSTEM\CurrentControlSet\Services\NetBT\Parameters\Interfaces`) {
			c.D(`HKLM\SYSTEM\CurrentControlSet\Services\NetBT\Parameters\Interfaces\`+g, "NetbiosOptions", 2)
		}
		c.D(`HKLM\SOFTWARE\Policies\Microsoft\Windows NT\DNSClient`, "EnableMulticast", 0)
	})
	add(cWin, 1, "DNS 캐시 초기화", func(c *C) {
		if _, err := c.run("ipconfig", "/flushdns"); err == nil {
			c.chg++
		}
	})

	// ------------------------------------------------------------ Power / CPU
	add(cPow, 1, "얼티메이트 퍼포먼스 전원 계획 생성·적용", func(c *C) {
		if _, ok := c.plan(); ok {
			c.chg++
		}
	})
	add(cPow, 2, "코어 파킹 해제 · CPU 100% 고정 · 부스트 공격적 · EPP 성능", func(c *C) {
		for _, s := range [][3]string{{"SUB_PROCESSOR", "CPMINCORES", "100"}, {"SUB_PROCESSOR", "CPMAXCORES", "100"}, {"SUB_PROCESSOR", "PROCTHROTTLEMIN", "100"},
			{"SUB_PROCESSOR", "PROCTHROTTLEMAX", "100"}, {"SUB_PROCESSOR", "PERFBOOSTMODE", "2"}, {"SUB_PROCESSOR", "SYSCOOLPOL", "1"},
			{"SUB_PROCESSOR", "36687f9e-e3a5-4dbf-b1dc-15eb381c6863", "0"}} {
			var v int
			fmt.Sscan(s[2], &v)
			c.pcfg(s[0], s[1], v)
		}
		if g, ok := c.plan(); ok {
			runCmd(20e9, "powercfg", "-setactive", g)
		}
	})
	add(cPow, 1, "USB 선택적 절전 · PCIe 링크 절전 · 디스크 절전 · Wi-Fi 절전 해제", func(c *C) {
		c.pcfg("2a737441-1930-4402-8d77-b2bebba308a3", "48e6b7a6-50f5-4782-a5d4-53bb8f07e226", 0)
		c.pcfg("SUB_PCIEXPRESS", "ASPM", 0)
		c.pcfg("SUB_DISK", "DISKIDLE", 0)
		c.pcfg("19cbb8fa-5279-450e-9fac-8a3d5fedd0c1", "12bbebe6-58d6-4636-95bb-3217ef867c1a", 0)
		if g, ok := c.plan(); ok {
			runCmd(20e9, "powercfg", "-setactive", g)
			runCmd(20e9, "powercfg", "-change", "-standby-timeout-ac", "0")
		}
	})
	add(cPow, 1, "전원 스로틀링(EcoQoS) 전역 해제", func(c *C) {
		c.D(`HKLM\SYSTEM\CurrentControlSet\Control\Power\PowerThrottling`, "PowerThrottlingOff", 1)
	})
	add(cPow, 2, "내장/하이브리드 그래픽 전력 정책 최대 성능 (Intel · AMD)", func(c *C) {
		n := 0
		for _, x := range []struct {
			sub, set string
			v        int
		}{
			{"44f3beca-a7c0-460e-9df2-bb8b99e0cba6", "3619c3f2-afb2-4afc-b0e9-e7fef372de36", 2}, // Intel Graphics Power Plan → Maximum Performance
			{"e276e160-7cb0-43c6-b20b-73f5dce39954", "a1662ab2-9d34-4e53-ba8b-2639b9e20857", 3}, // AMD Power Slider → Best Performance
		} {
			if c.pcfgOpt(x.sub, x.set, x.v) {
				n++
			}
		}
		if n == 0 {
			c.Skip("이 PC에는 해당 그래픽 전력 설정이 없음")
			return
		}
		if g, ok := c.plan(); ok {
			runCmd(20e9, "powercfg", "-setactive", g)
		}
	})
	add(cPow, 4, "CPU 유휴 상태(C-State) 끄기 — 데스크톱 전용 · 발열/전력 증가 (선택)", func(c *C) {
		out, _ := runPS(`if(Get-CimInstance Win32_Battery -ErrorAction SilentlyContinue){'B'}else{'D'}`, 30*time.Second)
		if strings.Contains(out, "B") {
			c.Skip("노트북(배터리) 감지 — 발열/배터리 때문에 건너뜀")
			return
		}
		if !c.pcfgOpt("SUB_PROCESSOR", "5d76a2ca-e8c0-402f-a133-2158492d58ad", 1) {
			c.Skip("이 PC의 전원 설정이 지원하지 않음")
			return
		}
		if g, ok := c.plan(); ok {
			runCmd(20e9, "powercfg", "-setactive", g)
		}
	})
	add(cWin, 2, "빠른 시작 끄기 · 최대 절전(hiberfil) 해제", func(c *C) {
		c.D(`HKLM\SYSTEM\CurrentControlSet\Control\Session Manager\Power`, "HiberbootEnabled", 0)
		if _, _, ok := regRead("HKLM", `SYSTEM\CurrentControlSet\Control\Power`, "HibernateEnabled"); ok && regDWordOf("HKLM", `SYSTEM\CurrentControlSet\Control\Power`, "HibernateEnabled") == 1 {
			if _, err := c.run("powercfg", "-h", "off"); err == nil {
				c.chg++
				c.undoSh("powercfg", "-h", "on")
			}
		}
	})
	add(cPow, 2, "USB · 장치 절전(WMI) 일괄 해제", func(c *C) {
		out, err := c.ps(`$ErrorActionPreference='SilentlyContinue';Get-CimInstance -Namespace root\wmi -ClassName MSPower_DeviceEnable|Where-Object Enable|ForEach-Object{$_.Enable=$false;Set-CimInstance -InputObject $_;Write-Output $_.InstanceName};exit 0`)
		if err != nil {
			return
		}
		var q []string
		for _, ln := range strings.Split(out, "\n") {
			if s := strings.TrimSpace(ln); s != "" {
				q = append(q, psq(s))
			}
		}
		if len(q) == 0 {
			c.same++
			return
		}
		c.chg += len(q)
		c.undoPS(`$n=@(` + strings.Join(q, ",") + `);Get-CimInstance -Namespace root\wmi -ClassName MSPower_DeviceEnable|Where-Object{$n -contains $_.InstanceName}|ForEach-Object{$_.Enable=$true;Set-CimInstance -InputObject $_}`)
	})

	// ------------------------------------------------------------ Scheduler / memory
	add(cWin, 1, "포그라운드 우선순위 (Win32PrioritySeparation)", func(c *C) {
		c.D(`HKLM\SYSTEM\CurrentControlSet\Control\PriorityControl`, "Win32PrioritySeparation", 38)
	})
	add(cSch, 1, "MMCSS 게임 프로파일 · 네트워크 스로틀링 해제", func(c *C) {
		g := mmKey + `\Tasks\Games`
		c.Ds([]rv{{mmKey, "NetworkThrottlingIndex", 0xffffffff}, {mmKey, "SystemResponsiveness", 0}, {g, "GPU Priority", 8}, {g, "Priority", 6}})
		c.S(g, "Scheduling Category", "High")
		c.S(g, "SFIO Priority", "High")
		c.S(g, "Background Only", "False")
	})
	add(cSch, 2, "커널/드라이버 메모리 상주 · 시스템 캐시 조정", func(c *C) {
		c.D(memKey, "LargeSystemCache", 0)
		if c.ram() >= 15.5 {
			c.D(memKey, "DisablePagingExecutive", 1)
		} else {
			c.Note("RAM 16GB 미만 — 커널 상주는 건너뜀")
		}
	})
	add(cSch, 2, "메모리 압축 · 페이지 결합 끄기 (RAM 16GB+)", func(c *C) {
		if c.ram() < 15.5 {
			c.Skip("RAM 16GB 미만 — 유지가 유리함")
			return
		}
		// 1) 먼저 현재 상태만 읽는다 (이미 꺼져 있으면 아무것도 건드리지 않음)
		q, err := runPS(`$m=Get-MMAgent;Write-Output ('Q'+[int]$m.MemoryCompression+[int]$m.PageCombining)`, 60*time.Second)
		if err != nil {
			c.fail("%v", err)
			return
		}
		if !strings.Contains(q, "Q1") && !strings.Contains(q, "Q01") && !strings.Contains(q, "Q11") {
			c.same++
			return
		}
		// 2) Disable-MMAgent 는 SysMain 서비스가 살아 있어야 동작한다 (앞 단계에서 SysMain 을 끈 경우 "restart operation failed").
		//    → 잠깐 켜고 실행한 뒤 시작 유형을 레지스트리 값으로 정확히 되돌린다.
		const smk = `SYSTEM\CurrentControlSet\Services\SysMain`
		oldStart := regDWordOf("HKLM", smk, "Start")
		out, err := runPS(`$svc=Get-Service SysMain -ErrorAction SilentlyContinue;$stop=$false;$o='';$e=''
if($svc){
 if($svc.StartType -eq 'Disabled'){try{Set-Service SysMain -StartupType Manual}catch{}}
 if($svc.Status -ne 'Running'){$stop=$true;try{Start-Service SysMain;Start-Sleep -Milliseconds 800}catch{}}
}
try{
 $m=Get-MMAgent
 if($m.MemoryCompression){Disable-MMAgent -MemoryCompression;$o+='M'}
 if($m.PageCombining){Disable-MMAgent -PageCombining;$o+='P'}
}catch{$e=($_.Exception.Message -replace '\s+',' ')}
if($svc -and $stop){try{Stop-Service SysMain -Force}catch{}}
Write-Output ('R'+$o)
if($e){Write-Output ('E'+$e)}`, 120*time.Second)
		if regDWordOf("HKLM", smk, "Start") != oldStart { // SysMain 시작 유형 원복 보장
			regWrite("HKLM", smk, "Start", regDWord, dwb(oldStart))
		}
		if err != nil {
			c.fail("%v", err)
			return
		}
		var flags, emsg string
		for _, ln := range strings.Split(out, "\n") {
			ln = strings.TrimSpace(ln)
			switch {
			case strings.HasPrefix(ln, "R"):
				flags = ln[1:]
			case strings.HasPrefix(ln, "E"):
				emsg = ln[1:]
			}
		}
		if strings.Contains(flags, "M") {
			c.chg++
			c.undoPS(`Enable-MMAgent -MemoryCompression`)
		}
		if strings.Contains(flags, "P") {
			c.chg++
			c.undoPS(`Enable-MMAgent -PageCombining`)
		}
		switch {
		case flags == "" && emsg != "":
			c.Skip("이 PC에서는 지금 적용할 수 없어 기본값 유지 (오류 아님)")
		case flags == "":
			c.same++
		case emsg != "":
			c.Note("일부 항목은 적용하지 못함")
		}
	})
	add(cSch, 2, "Prefetch · Superfetch 끄기 (SSD 전용)", func(c *C) {
		if c.hasHDD() {
			c.Skip("HDD 감지 — 유지")
			return
		}
		k := memKey + `\PrefetchParameters`
		c.Ds([]rv{{k, "EnablePrefetcher", 0}, {k, "EnableSuperfetch", 0}})
	})
	add(cWin, 1, "NTFS 최종 액세스 기록 끄기 · TRIM 확인", func(c *C) {
		if _, err := c.run("fsutil", "behavior", "set", "disablelastaccess", "1"); err == nil {
			c.chg++
			c.undoSh("fsutil", "behavior", "set", "disablelastaccess", "2")
		}
		c.run("fsutil", "behavior", "set", "DisableDeleteNotify", "0")
	})
	add(cSch, 2, "대기 메모리(Standby List) 비우기", func(c *C) {
		if err := purgeStandby(); err != nil {
			c.fail("대기 메모리 정리: %v", err)
			return
		}
		c.chg++
	})
	add(cSch, 2, "Defender 예약 검사 CPU 부하 제한 (게임 중 끊김 방지)", func(c *C) {
		out, err := runPS(`try{$p=Get-MpPreference;Write-Output ('V|'+$p.ScanAvgCPULoadFactor+'|'+[int]$p.ScanOnlyIfIdleEnabled)}catch{Write-Output 'X'}`, 45*time.Second)
		f := strings.Split(strings.TrimSpace(out), "|")
		if err != nil || len(f) < 3 || f[0] != "V" {
			c.Skip("Windows Defender를 사용하지 않거나 접근할 수 없음")
			return
		}
		if f[1] != "" && f[1] != "50" && f[2] == "1" {
			var cur int
			if _, e := fmt.Sscan(f[1], &cur); e == nil && cur <= 15 {
				c.same++
				return
			}
		}
		idle := "$false"
		if f[2] == "1" {
			idle = "$true"
		}
		old := f[1]
		if old == "" {
			old = "50"
		}
		if _, err := runPS(`try{Set-MpPreference -ScanAvgCPULoadFactor 10 -ScanOnlyIfIdleEnabled $true}catch{exit 3}`, 45*time.Second); err != nil {
			c.Skip("시스템 보호로 변경할 수 없음 (정상)")
			return
		}
		c.chg++
		c.undoPS(`Set-MpPreference -ScanAvgCPULoadFactor ` + old + ` -ScanOnlyIfIdleEnabled ` + idle)
	})

	// ------------------------------------------------------------ Boot / timer
	add(cBoot, 2, "동적 틱 비활성 · TSC 동기 향상 · HPET 강제 해제", func(c *C) {
		c.bcd("disabledynamictick", "yes")
		c.bcd("tscsyncpolicy", "enhanced")
		if id, out, ok := bcdRun("/enum"); ok && strings.Contains(strings.ToLower(out), "useplatformclock") {
			a := []string{"/deletevalue"}
			if id != "" {
				a = append(a, id)
			}
			if _, err := runCmd(20*time.Second, "bcdedit", append(a, "useplatformclock")...); err == nil {
				c.chg++
				u := []string{"bcdedit", "/set"}
				if id != "" {
					u = append(u, id)
				}
				c.undoSh(append(u, "useplatformclock", "yes")...)
			}
		}
	})
	add(cBoot, 2, "글로벌 타이머 해상도 요청 허용", func(c *C) {
		c.D(`HKLM\SYSTEM\CurrentControlSet\Control\Session Manager\kernel`, "GlobalTimerResolutionRequests", 1)
	})
	add(cBoot, 2, "타이머 해상도 0.5ms 유지 (프로그램을 켜 둔 동안)", func(c *C) {
		c.D(`HKLM\SYSTEM\CurrentControlSet\Control\Session Manager\kernel`, "GlobalTimerResolutionRequests", 1)
		if timerHeld.Load() {
			c.same++
			return
		}
		ms, ok := holdTimerRes()
		if !ok {
			c.Skip("이 PC에서는 타이머 해상도를 변경할 수 없음")
			return
		}
		c.chg++
		c.Note("현재 %.2fms — Juni Optimizer를 켜 둔 동안 유지됩니다", ms)
	})
	add(cWin, 1, "부팅 메뉴 대기 시간 단축", func(c *C) {
		if _, err := c.run("bcdedit", "/timeout", "3"); err == nil {
			c.chg++
			c.undoSh("bcdedit", "/timeout", "30")
		}
	})

	// ------------------------------------------------------------ Services
	svcTweak(cSvc, 1, "텔레메트리 서비스 (DiagTrack · dmwappush)", 4, "DiagTrack", "dmwappushservice")
	svcTweak(cSvc, 1, "진단 · 오류 보고 서비스 (DPS · Wdi · PcaSvc · WerSvc)", 4, "DPS", "WdiServiceHost", "WdiSystemHost", "diagnosticshub.standardcollector.service", "PcaSvc", "WerSvc")
	svcTweak(cSvc, 1, "NVIDIA 텔레메트리 컨테이너", 4, "NvTelemetryContainer")
	svcTweak(cSvc, 2, "불필요/레거시 서비스 일괄 비활성", 4, "Fax", "RetailDemo", "WMPNetworkSvc", "PhoneSvc", "SEMgrSvc", "SmsRouter", "WalletService", "icssvc", "TrkWks", "ALG", "AJRouter",
		"CscService", "SCardSvr", "ScDeviceEnum", "SCPolicySvc", "NetTcpPortSharing", "wisvc", "WpcMonSvc", "workfolderssvc", "stisvc", "RemoteRegistry", "RemoteAccess", "MapsBroker",
		"lfsvc", "MixedRealityOpenXRSvc", "spectrum", "perceptionsimulation", "SharedRealitySvc", "GraphicsPerfSvc", "CDPSvc")
	svcTweak(cSvc, 2, "사용자 세션 서비스 템플릿 (CDP · OneSync · Unistore 등)", 4, "CDPUserSvc", "OneSyncSvc", "PimIndexMaintenanceSvc", "UnistoreSvc", "UserDataSvc", "MessagingService", "BcastDVRUserService")
	svcTweak(cSvc, 2, "Windows Search 인덱서 수동 전환", 3, "WSearch")
	add(cSvc, 2, "SysMain(Superfetch) 비활성 (SSD 전용)", func(c *C) {
		if c.hasHDD() {
			c.Skip("HDD 감지 — 유지")
			return
		}
		if !c.svc("SysMain", 4) {
			c.Skip("서비스 없음")
		}
	})
	svcTweak(cSvc, 3, "Xbox 서비스 (게임패스 사용 시 복원 필요)", 4, "XblAuthManager", "XblGameSave", "XboxNetApiSvc")

	// ------------------------------------------------------------ Scheduled tasks
	add(cTask, 1, "텔레메트리 · 진단 예약 작업 비활성", func(c *C) {
		const ae, ce = `\Microsoft\Windows\Application Experience\`, `\Microsoft\Windows\Customer Experience Improvement Program\`
		names := []string{ae + "Microsoft Compatibility Appraiser", ae + "ProgramDataUpdater", ae + "StartupAppTask", ce + "Consolidator", ce + "KernelCeipTask", ce + "UsbCeip",
			`\Microsoft\Windows\DiskDiagnostic\Microsoft-Windows-DiskDiagnosticDataCollector`, `\Microsoft\Windows\Feedback\Siuf\DmClient`, `\Microsoft\Windows\Feedback\Siuf\DmClientOnScenarioDownload`,
			`\Microsoft\Windows\Windows Error Reporting\QueueReporting`, `\Microsoft\Windows\Autochk\Proxy`, `\Microsoft\Windows\Maps\MapsUpdateTask`, `\Microsoft\Windows\Maps\MapsToastTask`,
			`\Microsoft\Windows\NetTrace\GatherNetworkInfo`, `\Microsoft\Windows\Power Efficiency Diagnostics\AnalyzeSystem`, `\Microsoft\Windows\DiskFootprint\Diagnostics`}
		res := make([]int, len(names)) // 0 missing, 1 disabled-now, 2 already, 3 denied
		var wg sync.WaitGroup
		for i, n := range names {
			wg.Add(1)
			go func(i int, n string) {
				defer wg.Done()
				x, err := runCmd(20*time.Second, "schtasks", "/Query", "/TN", n, "/XML")
				if err != nil && !strings.Contains(x, "<Task") {
					return
				}
				if strings.Contains(x, "<Enabled>false</Enabled>") {
					res[i] = 2
					return
				}
				if _, err := runCmd(20*time.Second, "schtasks", "/Change", "/TN", n, "/DISABLE"); err != nil {
					res[i] = 3
					return
				}
				res[i] = 1
			}(i, n)
		}
		wg.Wait()
		for i, r := range res {
			switch r {
			case 1:
				c.chg++
				c.undoSh("schtasks", "/Change", "/TN", names[i], "/ENABLE")
			case 2:
				c.same++
			case 3:
				c.prot++
			}
		}
		if c.chg+c.same+c.prot == 0 {
			c.Skip("이 PC에는 해당 예약 작업이 없음")
		}
	})

	// ------------------------------------------------------------ Privacy
	add(cPriv, 1, "텔레메트리 · 피드백 · 진단 로그 수집 정책", func(c *C) {
		k := wuKey + `\DataCollection`
		c.Ds([]rv{{k, "AllowTelemetry", 0}, {k, "DoNotShowFeedbackNotifications", 1}, {k, "LimitDiagnosticLogCollection", 1}, {wuKey + `\CloudContent`, "DisableWindowsConsumerFeatures", 1},
			{`HKCU\Software\Microsoft\Siuf\Rules`, "NumberOfSIUFInPeriod", 0}, {`HKCU\Software\Policies\Microsoft\Windows\CloudContent`, "DisableTailoredExperiencesWithDiagnosticData", 1}})
	})
	add(cPriv, 1, "Cortana · Bing 검색 · 뉴스/관심사 · 활동 기록 끄기", func(c *C) {
		c.Ds([]rv{{wuKey + `\Windows Search`, "AllowCortana", 0}, {wuKey + `\Windows Search`, "ConnectedSearchUseWeb", 0}, {wuKey + `\System`, "EnableActivityFeed", 0},
			{wuKey + `\System`, "PublishUserActivities", 0}, {wuKey + `\System`, "UploadUserActivities", 0}, {wuKey + `\Windows Feeds`, "EnableFeeds", 0},
			{cuKey + `\Search`, "BingSearchEnabled", 0}, {cuKey + `\Search`, "CortanaConsent", 0}, {cuKey + `\Feeds`, "ShellFeedsTaskbarViewMode", 2}})
	})
	add(cPriv, 1, "광고 ID · 추천 앱 · 잠금화면 광고 끄기", func(c *C) {
		k := cuKey + `\ContentDeliveryManager`
		l := []rv{{cuKey + `\AdvertisingInfo`, "Enabled", 0}}
		for _, n := range []string{"SubscribedContent-338387Enabled", "SubscribedContent-338388Enabled", "SubscribedContent-338389Enabled", "SubscribedContent-310093Enabled",
			"SubscribedContent-353694Enabled", "SubscribedContent-353696Enabled", "SilentInstalledAppsEnabled", "SystemPaneSuggestionsEnabled", "OemPreInstalledAppsEnabled",
			"PreInstalledAppsEnabled", "SoftLandingEnabled", "RotatingLockScreenOverlayEnabled"} {
			l = append(l, rv{k, n, 0})
		}
		c.Ds(l)
	})
	add(cPriv, 1, "Windows 오류 보고 · 배달 최적화(P2P) 끄기", func(c *C) {
		c.Ds([]rv{{`HKLM\SOFTWARE\Microsoft\Windows\Windows Error Reporting`, "Disabled", 1}, {wuKey + `\DeliveryOptimization`, "DODownloadMode", 0}})
	})
	add(cPriv, 1, "백그라운드 앱 · Edge 시작 부스트 끄기", func(c *C) {
		c.Ds([]rv{{wuKey + `\AppPrivacy`, "LetAppsRunInBackground", 2}, {cuKey + `\BackgroundAccessApplications`, "GlobalUserDisabled", 1},
			{`HKLM\SOFTWARE\Policies\Microsoft\Edge`, "StartupBoostEnabled", 0}, {`HKLM\SOFTWARE\Policies\Microsoft\Edge`, "BackgroundModeEnabled", 0}})
	})

	// ------------------------------------------------------------ Input / UI
	add(cIn, 1, "마우스 가속 끄기 · 감도 1:1", func(c *C) {
		k := `HKCU\Control Panel\Mouse`
		for _, n := range []string{"MouseSpeed", "MouseThreshold1", "MouseThreshold2"} {
			c.S(k, n, "0")
		}
		c.S(k, "MouseSensitivity", "10")
	})
	add(cIn, 1, "키보드 반복 최속 · 고정키/필터키 팝업 제거", func(c *C) {
		c.S(`HKCU\Control Panel\Keyboard`, "KeyboardDelay", "0")
		c.S(`HKCU\Control Panel\Keyboard`, "KeyboardSpeed", "31")
		c.S(`HKCU\Control Panel\Accessibility\StickyKeys`, "Flags", "506")
		c.S(`HKCU\Control Panel\Accessibility\Keyboard Response`, "Flags", "122")
		c.S(`HKCU\Control Panel\Accessibility\ToggleKeys`, "Flags", "58")
	})
	add(cIn, 1, "셸 반응성 (메뉴 지연 0 · 종료 대기 단축 · 시작 지연 제거)", func(c *C) {
		d := `HKCU\Control Panel\Desktop`
		c.S(d, "MenuShowDelay", "0")
		c.S(d, "AutoEndTasks", "1")
		c.S(d, "HungAppTimeout", "1000")
		c.S(d, "WaitToKillAppTimeout", "2000")
		c.S(`HKLM\SYSTEM\CurrentControlSet\Control`, "WaitToKillServiceTimeout", "2000")
		c.D(cuKey+`\Explorer\Serialize`, "StartupDelayInMSec", 0)
	})
	add(cIn, 2, "시각 효과 · 애니메이션 · 투명도 최소화", func(c *C) {
		c.B(`HKCU\Control Panel\Desktop`, "UserPreferencesMask", []byte{0x90, 0x12, 0x03, 0x80, 0x10, 0, 0, 0})
		c.S(`HKCU\Control Panel\Desktop\WindowMetrics`, "MinAnimate", "0")
		c.Ds([]rv{{cuKey + `\Explorer\VisualEffects`, "VisualFXSetting", 2}, {cuKey + `\Explorer\Advanced`, "TaskbarAnimations", 0}, {cuKey + `\Explorer\Advanced`, "ListviewAlphaSelect", 0},
			{cuKey + `\Explorer\Advanced`, "ListviewShadow", 0}, {cuKey + `\Themes\Personalize`, "EnableTransparency", 0}})
	})

	// ------------------------------------------------------------ Security trade-offs
	add(cSec, 3, "CPU 취약점 완화 끄기 (Spectre/Meltdown)", func(c *C) {
		c.D(memKey, "FeatureSettingsOverride", 3)
		c.D(memKey, "FeatureSettingsOverrideMask", 3)
	})
	add(cSec, 3, "VBS · 메모리 무결성(HVCI) 끄기", func(c *C) {
		c.D(`HKLM\SYSTEM\CurrentControlSet\Control\DeviceGuard\Scenarios\HypervisorEnforcedCodeIntegrity`, "Enabled", 0)
		c.D(`HKLM\SYSTEM\CurrentControlSet\Control\DeviceGuard`, "EnableVirtualizationBasedSecurity", 0)
	})
	add(cSec, 3, "하이퍼바이저 비활성 (WSL2·가상머신 사용 불가)", func(c *C) { c.bcd("hypervisorlaunchtype", "off") })
}

func regDWordOf(root, path, name string) uint32 {
	t, d, ok := regRead(root, path, name)
	if !ok || t != regDWord || len(d) < 4 {
		return 0
	}
	return uint32(d[0]) | uint32(d[1])<<8 | uint32(d[2])<<16 | uint32(d[3])<<24
}
