# <img src="../internal/web/static/icons/logo.svg" alt="" width="36" align="absmiddle" /> Tunnel Manager

[English](../README.md) · [日本語](README.ja.md) · [中文](README.zh.md)

![Tunnel Manager: add three service ports and six Hosts, some behind others on a jump route of one or two hops, approve the host keys, give a service port to one more Host from its row, reach the service through the tunnel, add a local forward, see both in the status screen, switch off a jump host, and turn on a SOCKS5 proxy](demo.gif)

**Tunnel Manager 는 서비스에 접속할 수 없는 장비에서 그 서비스를 쓸 수 있게 합니다.** SSH 로 그
장비들에 접속해 포트를 하나씩 열게 하고, 그 포트로 들어온 것을 SSH 연결을 통해 서비스까지
전달합니다. 직접 닿지 않는 장비에는 `ssh -J` 처럼 점프 경로에 적힌 다른 Host 를 한 단계나
여러 단계 거쳐 접속합니다. 그다음에는 터널의 연결을 유지합니다. 끊어진 터널은 다시 연결하고,
터널마다의 상태는 브라우저 화면에 나옵니다.

파일 하나가 전부입니다. 데이터베이스는 프로세스가 스스로 만드는 SQLite 파일이고, 설정은 그
파일 안에 있으며 브라우저에서 고칩니다. UI 와 API 는 바이너리 안에 들어 있습니다. 옆에 따로
설치할 것도, 처음 띄우기 전에 정해 둘 것도 없습니다.

**서비스 포트: Host 가 포트를 엽니다.** 서비스 포트를 담당하는 Host 마다 `local_port` 를 열고,
거기로 들어온 연결을 tunnel-manager 가 `service_address:service_port` 로 전달합니다.

```mermaid
flowchart LR
    client([Host 에 접속할 수 있는 클라이언트])
    subgraph host [Host - 등록한 SSH 서버]
        port[["local_port<br/>SSH 서버가 여는 포트"]]
    end
    subgraph here [Tunnel Manager 서버]
        tm[tunnel-manager]
    end
    service[("service_address:service_port<br/>tunnel-manager 가 접속할 수 있는 주소")]

    tm ==>|"1. SSH 로 접속해 포트 요청"| port
    client -->|"2. local_port 로 접속"| port
    port -->|"3. SSH 연결을 타고"| tm
    tm -->|"4. 서비스로 연결"| service
```

**로컬 포워딩: Tunnel Manager 서버가 포트를 엽니다.** 방향이 반대이며 `ssh -L` 과 같습니다.
tunnel-manager 가 Tunnel Manager 서버에 `local_port` 를 열고, 거기로 온 연결을 Host 의 SSH 연결을 타고 그
Host 가 닿는 주소 `target_address:target_port` 로 나릅니다.

```mermaid
flowchart LR
    client([Tunnel Manager 서버에 접속할 수 있는 클라이언트])
    subgraph here [Tunnel Manager 서버]
        port[["local_port<br/>tunnel-manager 가 여는 포트"]]
        tm[tunnel-manager]
    end
    subgraph host [Host - 등록한 SSH 서버]
        sshd[SSH 서버]
    end
    target[("target_address:target_port<br/>Host 가 접속할 수 있는 주소")]

    tm ==>|"1. local_port 를 연 뒤 SSH 로 접속"| sshd
    client -->|"2. local_port 로 접속"| port
    port -->|"3. SSH 연결을 타고"| sshd
    sshd -->|"4. 대상으로 연결"| target
```

Tunnel Manager 서버에서 도는 것은 세 가지로 이루어집니다. Host 와 서비스 포트는 직접 등록하고, 어느 Host 가 어느
서비스 포트를 담당할지 체크해서 둘을 잇는 할당을 만듭니다. 터널 하나는 할당 하나에서 만들어집니다.

| 구성 요소 | 무엇인가 |
|-----------|----------|
| Host | 접속할 SSH 서버. 주소나 호스트 이름, 포트, 사용자, 그리고 개인키나 비밀번호. 바로 닿지 않으면 거쳐 갈 점프 호스트들 |
| 서비스 포트 | 내보낼 서비스(Tunnel Manager 서버가 접속할 수 있는 주소면 됩니다)와, 이 서비스 포트를 담당하는 Host 에 열 포트 |
| 할당 | 어느 Host 가 어느 서비스 포트를 담당하는지. 활성 Host 의 켜져 있는 할당 하나가 터널 하나 |
| 로컬 포워딩 | Tunnel Manager 서버에 여는 포트. 들어온 연결을 Host 하나를 거쳐 그 Host 가 닿는 주소로 보냄 |

마지막 줄은 없어도 되고, 위의 두 번째 그림이 이것입니다. 로컬 포워딩은 만든 Host 에 딸리며, 그 Host 행의 **Local forwards** 버튼에서 추가합니다.

## 무엇이 다른가

포트 포워딩은 보통 한 번 걸어 두고 끝입니다. `ssh -R`, `-L`, `-D` 명령을 포워딩마다 하나씩,
필요하면 autossh 나 systemd 유닛으로 감싸 둡니다. Tunnel Manager 는 포워딩을 기록으로 저장하고,
기록에 적힌 대로 돌립니다.

- **서비스 포트로 짜는 reverse 터널.** 서비스는 Tunnel Manager 서버에서 닿는 주소와 Host 들이 대신 열
  포트로 한 번만 저장합니다. 그 서비스를 Host 에 할당하면 Host 마다 그 포트를 열고, 들어온
  연결을 `ssh -R` 처럼 서비스로 되돌려 보냅니다. 서비스 하나를 여러 Host 로 내보내고 Host
  하나가 여러 서비스를 싣되, 짝마다 명령을 따로 두지 않습니다.
- **같은 Host 로 로컬 포워딩.** `ssh -L` 방향도 같은 방식으로 관리합니다. Tunnel Manager 서버에 연 포트가
  Host 를 거쳐 그 Host 만 닿는 주소로 이어집니다. 그 Host 에 딸린 기록으로 저장되고, 끊기면
  다시 연결되며, 터널과 같은 상태 표에 나옵니다. Host 를 `ssh -D` 처럼 SOCKS5 프록시로 쓸 수도
  있습니다.
- **다른 Host 뒤에 있는 Host.** Host 마다 점프 경로, 곧 그 Host 로 가는 길에 거쳐 갈 점프 호스트들을
  `ssh -J` 처럼 8개까지 둘 수 있습니다. 그 Host 의 터널, 로컬 포워딩, SOCKS5 프록시가 모두 그
  경로를 타고, 경로 중간에서 멈춘 연결은 어느 Host 에서 왜 멈췄는지 알려줍니다.
- **명령 더미가 아니라 기록.** Host, 서비스 포트, 할당이 데이터베이스의 행입니다. 조정 루프가
  돌고 있는 터널을 저장된 것과 같게 맞추고, 끊어진 터널은 다시 연결합니다. 연달아 실패할 때마다
  기다리는 시간을 두 배로 늘리되 상한을 넘지 않습니다. 상태 화면 하나에 돌아야 할 수, 연결된 수,
  오류 수가 나옵니다.
- **열리는 범위를 포워딩마다 고르고, 실제로 어디에 열렸는지 보여줍니다.** 할당과 로컬 포워딩마다
  포트를 모든 인터페이스에 열지 루프백에만 열지 고릅니다. 터널은 SSH 서버가 무엇이라고 답했는지와
  Host 에서 무엇이 열려 있는지를 상태 화면에 보여줍니다. 어디에 묶을지는 마지막에 SSH 서버가
  정하기 때문입니다 (OpenSSH 의 `GatewayPorts`). 로컬 포워딩은 Host 가 대상에 접속해 보고, 응답했는지를
  그 Host 의 로컬 포워딩 창에 보여줍니다. SOCKS5 프록시는 모든
  인터페이스를 고르지 않으면 루프백에 열리고, 프록시와 로컬 포워딩은 접속을 받을 클라이언트
  주소를 목록으로 제한할 수 있습니다.
- **알림.** 터널, 로컬 포워딩, 프록시가 정해 둔 시간보다 오래 끊겨 있으면 웹훅이나 메일로 알리고,
  다시 연결되면 한 번 더 알립니다.
- **설정이 한곳에.** 설정은 데이터베이스에 있고 브라우저에서 고칩니다. 설정 전체를 비밀번호로
  잠근 파일 하나로 옮기고, 가져오면 그곳에 있던 터널 설정이 파일 내용으로 바뀝니다. SSH
  비밀번호, 개인키, 웹훅과 메일 설정은 Tunnel Manager 서버의 키 파일로 암호화해 둡니다.
- **그 밖에:** 권한 범위가 정해진 API 토큰, `/api/metrics` 의 Prometheus 메트릭, `-install` 로
  스스로 서비스로 설치되는 단일 바이너리, 13개 언어로 된 화면.

## 하는 일

- 할당마다 터널을 하나씩 만들고 지켜보다가, 연결이 끊기면 다시 연결합니다.
- 로컬 포워딩도 엽니다. Tunnel Manager 서버의 포트가 Host 를 거쳐 그 Host 만 닿는 주소로 이어지며, 터널과
  같은 방식으로 연결을 유지합니다.
- `ssh -D` 처럼 Host 를 SOCKS5 프록시로 씁니다. 브라우저가 Tunnel Manager 서버의 포트를 프록시로 쓰면 그
  Host 가 닿는 곳에 닿고, 접속은 허용한 주소에서만 받습니다.
- 점프 경로에 적힌 다른 Host 들을 여러 단계 거쳐 Host 에 접속합니다. 터널, 로컬 포워딩, SOCKS5
  프록시가 모두 같은 경로를 탑니다.
- 터널이 연결되면 포워딩된 포트에 대해 SSH 서버가 무엇이라고 답했는지와 Host 에서 무엇이 열려
  있는지를 알려줍니다. 그 포트를 어느 주소에 묶을지는 그 서버가 정하는 일이기 때문입니다.
- UI 와 API 를 HTTPS 로 제공합니다. 인증서는 첫 기동이 스스로 만들고, 내 인증서를 등록하면
  그때부터 그것으로 제공합니다.
- SSH 비밀번호와 개인키와 인증서의 키를 Tunnel Manager 서버의 키 파일로 암호화해 둡니다.
- 설정 전체를 암호화된 파일 하나에 담아 다른 Tunnel Manager 서버로 옮깁니다. 가져오기는 그곳의 Host,
  서비스 포트, 로컬 포워딩을 전부 파일 내용으로 바꾸고, 바꾸기 전에 무엇이 얼마나 지워지고
  들어오는지 보여줍니다.
- 설정 화면에서 만든 토큰으로 스크립트가 API 를 부를 수 있습니다. 토큰은 만들 때 고른 권한까지만
  닿습니다.
- 터널 상태를 Prometheus 메트릭으로 내보내, Prometheus 나 telegraf 가 읽기 토큰으로 수집할 수
  있습니다.
- 터널, 로컬 포워딩, SOCKS5 프록시가 정해 둔 시간보다 오래 끊겨 있으면 웹훅이나 메일로 알리고,
  다시 연결되면 한 번 더 알립니다.
- 화면을 13개 언어로 보여줍니다. 브라우저 구석에서 고르거나 Tunnel Manager 서버에 정해 둡니다. 로그 파일은
  영어로 남습니다.
- Linux, macOS, Windows 에서 단일 바이너리로 실행됩니다. C 라이브러리도, 따로 둘 데이터베이스
  서버도 필요 없습니다.

## 빨리 시작하기

[릴리즈 페이지](https://github.com/jollaman999/tunnel-manager/releases)에서 플랫폼에 맞는
바이너리를 내려받아 실행 권한을 주고 띄웁니다.

```bash
chmod +x tunnel-manager-linux-amd64
./tunnel-manager-linux-amd64
```

**macOS 에서는 격리 속성도 지워야 합니다.** 브라우저로 내려받은 파일에는
`com.apple.quarantine` 이 붙고, macOS 는 이 속성이 붙은 채 Apple 공증을 받지 않은 바이너리를
실행하지 않습니다. Apple silicon 은 `darwin-arm64`, Intel Mac 은 `darwin-amd64` 바이너리를 받습니다.

```bash
chmod +x tunnel-manager-darwin-arm64
xattr -d com.apple.quarantine tunnel-manager-darwin-arm64
./tunnel-manager-darwin-arm64
```

`curl` 로 받은 파일에는 이 속성이 붙지 않습니다. 그때 `xattr` 가 `No such xattr` 라고 답하는데
무시해도 됩니다.

Windows 에서는 실행 권한을 줄 것이 없습니다. PowerShell 에서 띄웁니다.

```powershell
.\tunnel-manager-windows-amd64.exe
```

첫 기동이 데이터베이스와 계정과 인증서를 만들고, 그 계정의 비밀번호가 어디에 있는지를 로그에
남깁니다.

```text
created the account with an initial password. Read the password from the file, log in with it,
and set a username and a password. The file is written with permission 0600 and holds the only
copy of the password  {"log_id": "account.created_with_initial_password",
"initial_password_file": "<dir>/initial-password"}
```

그 파일이 플랫폼마다 어디에 있고 어떻게 읽는지는 [초기 비밀번호 보기](#초기-비밀번호-보기)에 있습니다.

브라우저로 `https://127.0.0.1:8888/` 를 엽니다. 인증서는 Tunnel Manager 서버가 스스로에게 발급한 것이라
브라우저가 경고합니다. 그 경고에서 확인할 지문은 기동 로그와 Settings 화면에 있습니다.

**사용자명을 비운 채로** 그 파일의 비밀번호로 로그인하고, 계정이 계속 쓸 사용자명과 비밀번호를
정하면 그 파일은 지워집니다. 그다음에 각자의 화면에서 Host 와 서비스 포트를 추가합니다.
터널마다의 상태는 Status 화면에서 확인합니다.

`-db` 로 파일을 지정하지 않으면 데이터베이스는 그 플랫폼이 사용자 데이터를 두는 자리에
생깁니다. Docker Compose 와 systemd 유닛과 소스 빌드는 아래 레퍼런스에 있습니다.

## 서비스로 설치

`-install` 은 이 프로그램을 장비의 서비스로 만듭니다. 실행 파일을 제자리에 놓고, 데이터
디렉터리를 만들고, systemd 나 launchd 나 Windows 서비스 제어 관리자에 서비스를 등록하고
띄웁니다. 그다음부터는 부팅할 때 올라오고, 꺼지면 스스로 다시 뜹니다.

```bash
sudo ./tunnel-manager-linux-amd64 -install
```

Windows 에서는 **관리자 권한으로 실행**한 PowerShell 이나 명령 프롬프트에서 같은 명령을 실행합니다.

```powershell
.\tunnel-manager-windows-amd64.exe -install
```

| 플랫폼 | 실행 파일 | 데이터 |
|--------|-----------|--------|
| Linux | `/usr/local/bin/tunnel-manager` | `/var/lib/tunnel-manager/` |
| macOS | `/usr/local/bin/tunnel-manager` | `/Library/Application Support/tunnel-manager/` |
| Windows | `C:\Program Files\tunnel-manager\tunnel-manager.exe` | `C:\ProgramData\tunnel-manager\` |

**설치되는 바이너리는 최신 릴리즈입니다.** GitHub 에서 내려받고, 그 릴리즈의 `SHA256SUMS` 에
대한 서명(`SHA256SUMS.sig`)을 프로그램에 든 릴리즈 공개키로 확인한 뒤 내려받은 파일을 그
체크섬으로 검증합니다. `SHA256SUMS` 의 첫 줄 `# tunnel-manager vX.Y.Z` 도 함께 서명되어 있고,
릴리즈의 태그와 같은 버전이어야 합니다. 서명이나 버전 줄이나 체크섬이 맞지 않으면 설치를 멈춥니다.
릴리즈에 접속하지 못했거나, 서명하기 전에 만든 릴리즈이거나, 버전 줄이 없는 v5.0.0 까지의
릴리즈이거나, 방금 실행한 파일보다 낮은 버전의 릴리즈여도 실패로 끝나지 않습니다. 그때는 방금 실행한 파일을 대신 설치하고,
둘 중 무엇이 설치됐는지 보고에 찍습니다.

`sudo tunnel-manager -uninstall` 이 다시 걷어냅니다. 서비스를 멈추고, 등록을 지우고, 설치된
실행 파일을 지웁니다. **데이터는 남깁니다.** 어디에 남았는지는 보고에 나옵니다. 데이터
디렉터리까지 지우려면 `-purge` 를 붙이는데, `-purge` 가 지운 것은 되돌릴 수 없습니다.

## 초기 비밀번호 보기

`initial-password` 파일은 데이터베이스 파일이 있는 디렉터리에 생깁니다. 그 디렉터리가 어디인지는
Tunnel Manager 서버를 어떻게 띄웠는지에 따라 다르고, 명령줄에 `-db` 를 주면 그 데이터베이스 파일 옆에
생깁니다.

| 띄운 방법 | 파일 | 읽는 명령 |
|-----------|------|-----------|
| Linux, 직접 실행 | `~/.config/tunnel-manager/initial-password` | `cat ~/.config/tunnel-manager/initial-password` |
| macOS, 직접 실행 | `~/Library/Application Support/tunnel-manager/initial-password` | `cat ~/Library/Application\ Support/tunnel-manager/initial-password` |
| Windows, 직접 실행 | `%AppData%\tunnel-manager\initial-password` | `Get-Content "$env:APPDATA\tunnel-manager\initial-password"` |
| Linux, `-install` | `/var/lib/tunnel-manager/initial-password` | `sudo cat /var/lib/tunnel-manager/initial-password` |
| macOS, `-install` | `/Library/Application Support/tunnel-manager/initial-password` | `sudo cat '/Library/Application Support/tunnel-manager/initial-password'` |
| Windows, `-install` | `C:\ProgramData\tunnel-manager\initial-password` | **관리자 권한으로 실행**한 PowerShell 에서 `Get-Content C:\ProgramData\tunnel-manager\initial-password` |
| Docker Compose | `./_data/initial-password` | `docker compose exec tunnel-manager cat /data/initial-password` |

Linux 에서 `$XDG_CONFIG_HOME` 이 설정돼 있으면 `~/.config/tunnel-manager/` 대신
`$XDG_CONFIG_HOME/tunnel-manager/` 에 생깁니다.

**서비스로 설치하면 그 파일은 root 만 읽을 수 있습니다.** 서비스는 `root`(Windows 는 `LocalSystem`)로
돌고 데이터 디렉터리는 권한 `0700` 으로 만들어지므로, 일반 계정에서 그 디렉터리로 `cd` 하거나 `cat` 하면
`Permission denied` 가 납니다. `sudo cat` 이면 root 셸로 바꾸지 않고도 읽힙니다.
Windows 에서는 그 파일을 소유자와 SYSTEM 과 Administrators 만 읽을 수 있습니다.

## 어디서 더 읽나

[docs/reference.ko.md](reference.ko.md) 에 전부 있습니다.

| 절 | 무엇이 들어 있나 |
|----|------------------|
| [동작 방식](reference.ko.md#동작-방식) | 조정 루프, 할당, 터널 하나가 끝에서 끝까지 동작하는 과정, 로컬 포워딩, Host 의 SOCKS5 프록시, 점프 경로 |
| [설치 및 실행](reference.ko.md#설치-및-실행) | 플래그, 파일이 어디에 생기는지, Docker Compose, systemd, 소스 빌드 |
| [서비스로 설치하기](reference.ko.md#서비스로-설치하기) | 플래그 넷, 이미 설치돼 있을 때 어떻게 되는지, 제거가 경로를 어디서 읽는지 |
| [HTTPS 와 인증서](reference.ko.md#https-와-인증서) | 브라우저 경고, 내 인증서 등록, 갱신, HTTPS 끄기 |
| [첫 기동과 계정 설정](reference.ko.md#첫-기동과-계정-설정) | 임시 비밀번호, 계정 설정, 자격증명 바꾸기 |
| [내장 UI](reference.ko.md#내장-ui) | 화면마다 무엇을 보여주고 무엇을 하는지, 그리고 어떤 언어로 나오는지 |
| [설정](reference.ko.md#설정) | 설정 항목 전부와 언제 반영되는지, 알림, 서버가 안 뜰 때 빠져나오는 길 |
| [API 엔드포인트](reference.ko.md#api-엔드포인트) | 호출 전부와, 스크립트에 필요한 로그인과 CSRF 토큰 |
| [터널 상태 읽기](reference.ko.md#터널-상태-읽기) | 숫자 넷, 상태 값의 뜻, 포워딩된 포트가 어디에 열리는지 |
| [암호화 키](reference.ko.md#암호화-키) | 무엇이 그 키로 암호화되고, 잃어버리면 무엇을 잃는지 |
| [비root로 실행하는 경우](reference.ko.md#비root로-실행하는-경우) | 파일 디스크립터 한도, 포트, 파일 소유권 |

UI 안의 매뉴얼은 그 문서의 앞부분과 같은 내용을 담고 있습니다. 탭으로 따로 있고, 아직 로그인하지
못한 사람을 위해 로그인 화면에서도 패널로 열립니다.

## 라이선스

Copyright 2025-2026 jollaman999. Apache License 2.0. [LICENSE](../LICENSE) 를 보십시오.
