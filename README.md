# Juni Optimizer — 소스코드 · 빌드 · 키 관리 가이드

## 구성
| 경로 | 설명 |
|---|---|
| `*.go` (루트) | 클라이언트(Juni Optimizer.exe) — 탭 UI, 최적화 엔진, 정리/진단/시작프로그램/중복파일/블로트웨어, 라이선스 |
| `juni_windows_amd64.syso` | 아이콘(J) + 관리자 권한 매니페스트 (자동 링크됨) |
| `internal/lic` | 클라이언트↔서버 공용 프로토콜 (ed25519 서명) |
| `cmd/keyserver` | 키 서버 + 웹 관리자 페이지 (JuniKeyServer) |
| `pubkey.go` | 클라이언트에 내장된 서버 공개키 |
| `third_party/xsys` | golang.org/x/sys 내장본 (인터넷 없이 빌드) |

## 0. 버전 · 업데이트 이력
현재 버전은 프로그램 **우측 상단(제목줄 "Juni Optimizer vX.Y.Z")**, 라이선스 탭, 로그 첫 줄, exe 속성 → 자세히에 표시됩니다. 버전은 `version.go`(표시용)와 `assets/juni.rc`(exe 속성)에 있습니다.

| 버전 | 내용 |
|---|---|
| 2.0.0 | 탭 UI · 기본/프리미엄 플랜 · 키 서버(하드락, 구매자 메모, 해제/삭제) |
| 2.1.0 | 키 입력칸(직접 입력/Ctrl+V/Enter) · 자동 로그인 · 로그아웃 |
| 2.2.0 | 메모리 압축 항목 수정, DISM 진행 로그, 로그 표기 정리 |
| 2.3.0 | 타이머 0.5ms 유지 · TCP initialRto · Defender 검사 제한 · 그래픽 전력 정책 · C-State(선택) |
| 2.4.0 | 이전 Windows 설치 파일 빠른 삭제(robocopy 백업모드) · 스캔 시간 제한 · 버전 표시 · 전체 패키지 |
| 2.5.0 | **서버 서명 불일치 문제 해결**(exe가 서버 공개키를 자동 인식: `patch`) · 오류 원인 구분 표시 · build.bat 전면 개선 · 키 입력 오작동/UI 정리 |

패치를 적용한 뒤에는 `version.go` 의 `appVersion` 이 올라갔는지 보면 적용 여부를 알 수 있습니다.

## 1. 빌드 (Go 1.23 이상)
전체 패키지 폴더(`source\` 옆에 `server\`가 있는 구조)에서는 `source\build.bat` 한 번이면
- `..\Juni optimizer.exe`
- `..\server\JuniKeyServer.exe` (+ `JuniKeyServer-linux-amd64`)

가 갱신됩니다. (source 폴더만 따로 쓰면 `dist\` 에 만들어집니다.)

Windows (cmd): `build.bat` / Linux·Mac: `./build.sh`

수동:
```
set CGO_ENABLED=0
go build -trimpath -ldflags "-H=windowsgui -s -w" -o "Juni optimizer.exe" .
go build -trimpath -ldflags "-s -w" -o JuniKeyServer.exe ./cmd/keyserver
```
(Linux 크로스 빌드: `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ...`)

> build.bat 이 실행되지 않으면 같은 폴더에 생기는 `build.log` 를 보세요 (Go 미설치/버전 부족/실행 중인 exe 가 대부분의 원인입니다).

> 새로 빌드한 exe 에는 서버 주소가 들어 있지 않습니다. exe 옆에 `server.txt`(주소 한 줄)를 두거나 `JuniKeyServer.exe patch "Juni optimizer.exe" https://내주소` 를 다시 실행하세요.

## 2. 키 서버 운영 (처음 1회)
1. `JuniKeyServer.exe` 가 있는 폴더에 **`server_private.key`** 를 둡니다 (이 파일 = 키 발급의 열쇠, 절대 유출 금지·백업 필수).
   - 새 키쌍이 필요하면 `JuniKeyServer.exe genkey` → 출력된 공개키(64자)를 `pubkey.go` 의 `pubKeyHex` 에 넣고 클라이언트를 다시 빌드.
2. `start-server.bat` 실행 → 콘솔에 **관리자 비밀번호(최초 1회 표시, `admin_password.txt`에도 저장)** 가 나오고 브라우저에 관리자 페이지(http://127.0.0.1:8788)가 열립니다.
3. 고객 PC가 서버에 접속할 수 있어야 합니다 (공개 포트 `8787`):
   - **VPS(권장)**: `JuniKeyServer-linux-amd64` 를 VPS에서 실행 (`./JuniKeyServer-linux-amd64 -nobrowser &`), 포트 8787 개방 → 주소 `http://VPS_IP:8787` (도메인+HTTPS 권장).
   - **내 PC**: 공유기에서 8787 포트포워딩 하거나 `cloudflared tunnel --url http://localhost:8787` 로 https 주소를 얻습니다. 서버 PC가 켜져 있어야 고객이 인증할 수 있습니다.
   - 관리자 페이지(8788)는 내 PC(127.0.0.1)에서만 열리므로 외부에 공개하지 마세요.
4. 배포용 exe에 서버 주소 넣기 (소스 재빌드 불필요):
```
JuniKeyServer.exe patch "Juni optimizer.exe" https://내서버주소
```
→ `Juni optimizer (configured).exe` 가 생성됩니다. 이 파일을 고객에게 배포하세요.
(대안: exe 옆에 `server.txt` 를 두고 주소 한 줄을 적어도 됩니다.)

## 3. 키 발급 · 하드락 해제 · 삭제 (관리자 페이지)
- **발급**: [키 발급] 카드에서 플랜(기본/프리미엄) 선택 → **구매자 메모(이름/연락처) 필수 입력** → 수량 → [키 발급] → `XXXXX-XXXXX-XXXXX-XXXXX-XXXXX` 복사해서 전달.
- **목록**: 키 · 플랜 · 상태 · **하드웨어 코드(HWID)+PC명** · **구매자 메모** · 등록/마지막 접속이 한 줄로 표시됩니다.
- **하드락 해제**: 윈도우 재설치/주요 하드웨어 교체로 인증이 안 될 때 → 구매자 메모/HWID 로 본인 확인 후 해당 행의 [하드락 해제]. 고객이 프로그램에서 키를 다시 입력하면 새 PC에 재등록됩니다.
- **삭제**: 행의 [삭제] → 해당 키는 즉시 무효 (고객 PC는 다음 서버 확인 시 잠김, 오프라인 유예 최대 7일).
- **플랜 변경 / 메모 수정**도 같은 표에서 가능.
- 명령줄: `JuniKeyServer.exe issue premium "홍길동 010-1234-5678" 3` (메모 필수, 3개 발급)

## 4. 고객 사용법
프로그램 실행(관리자 권한 자동 요청) → 키 입력칸에 **직접 입력**(대시 자동) 또는 **Ctrl+V / [붙여넣기]** → Enter 또는 [인증하기]. 한 번 인증되면 키가 저장되어 **다음 실행부터 자동 로그인**됩니다(서버 연결 불가 시 최대 7일 오프라인 유예). 다른 키로 바꾸려면 라이선스 탭 → [로그아웃]. 한 키는 한 PC에서만 인증되며(하드웨어 4요소 중 2개 이상 + MachineGuid/볼륨 일치), 단순 윈도우 업데이트/MAC 변경으로는 풀리지 않습니다.

## 5. 아이콘/매니페스트 다시 만들기 (선택)
`tools/mkicon` 이 `assets/juni.ico` 를 생성하고, `assets/juni.rc` 를 `llvm-rc` + `llvm-cvtres` 로 `.syso` 로 변환합니다 (이미 포함되어 있어 보통 불필요).

## 6. 문제 해결
| 증상 | 원인 / 해결 |
|---|---|
| **"서버 서명이 이 프로그램과 맞지 않습니다"** (예전 문구: 서버 응답 검증 실패) | 서버의 `server_private.key` 와 exe 가 짝이 아님. 새 폴더에서 서버를 처음 켜면 **새 비밀키가 생성**되어 생기는 문제입니다. ① 기존 `server_private.key` 를 서버 폴더에 넣고 서버 재시작 (고객 키 유지) 또는 ② 서버 폴더에서 `JuniKeyServer.exe patch "Juni optimizer.exe" https://주소` 로 새 exe 생성 (공개키 자동 포함, 서버 콘솔의 '공개키 지문' = 프로그램 오류 문구의 '프로그램 공개키' 이면 정상). |
| 서버에 키는 등록(사용중)되는데 프로그램은 인증 실패 | 위와 동일 (서버는 요청을 받아 하드락을 기록하지만, 서명이 달라 프로그램이 거부). 관리자 페이지에서 해당 키 [하드락 해제] 후 재시도 |
| "서버에 연결할 수 없습니다" | 서버 꺼짐 / 포트 8787 미개방 / 터널 주소 변경(`server.txt` 갱신) |
| "다른 PC에 등록되어 있습니다" | 하드락 — 관리자 페이지에서 [하드락 해제] |
| build.bat 이 안 됨 | Go 1.23+ 설치 확인(`go version`), `build.log` 확인 |
