# <img src="../internal/web/static/icons/logo.svg" alt="" width="36" align="absmiddle" /> Tunnel Manager

[English](../README.md) · [한국어](README.ko.md) · [日本語](README.ja.md)

![Tunnel Manager: add three service ports and six Hosts, some behind others on a jump route of one or two hops, approve the host keys, give a service port to one more Host from its row, reach the service through the tunnel, add a local forward, see both in the status screen, switch off a jump host, and turn on a SOCKS5 proxy](demo.gif)

**Tunnel Manager 把一个服务发布到本来没有路由能到达它的机器上。** 它通过 SSH 连接这些机器，
让每台机器各打开一个本地端口，再把到达本地端口的流量通过 SSH 连接转发回服务。直接连不上的
机器，它会像 `ssh -J` 那样经过跳板路线上的其他 Host 去连接，一站或多站都可以。之后它持续维护
这些隧道：断开的会重新建立，浏览器里的页面显示每条隧道正在做什么。

整个程序就是一个文件。数据库是它自己创建的 SQLite 文件，设置存在这个 SQLite 文件里、
在浏览器里改，界面和 API 都编译进了可执行文件。旁边不需要安装其他组件，第一次启动前也没有
什么需要配置。

**服务端口：由 Host 打开端口。** 负责服务端口的每台 Host 各打开 `local_port`，tunnel-manager
把到达那里的每个连接送到 `service_address:service_port`。

```mermaid
flowchart LR
    client(["能访问到 Host 的客户端"])
    subgraph host ["Host - 你注册的 SSH 服务器"]
        port[["local_port<br/>由 SSH 服务器打开"]]
    end
    subgraph here ["Tunnel Manager 服务器"]
        tm["tunnel-manager"]
    end
    service[("service_address:service_port<br/>tunnel-manager 能访问到的任意地址")]

    tm ==>|"1. 通过 SSH 连接并申请端口"| port
    client -->|"2. 连接 local_port"| port
    port -->|"3. 顺着 SSH 连接过来"| tm
    tm -->|"4. 连接服务"| service
```

**本地转发：由Tunnel Manager 服务器打开端口。** 方向相反，和 `ssh -L` 一样。tunnel-manager 在Tunnel Manager 服务器打开
`local_port`，把连到它的每个连接通过 Host 的 SSH 连接送到 `target_address:target_port`，也就是这台
Host 能访问到的地址。

```mermaid
flowchart LR
    client(["能访问到Tunnel Manager 服务器的客户端"])
    subgraph here ["Tunnel Manager 服务器"]
        port[["local_port<br/>由 tunnel-manager 打开"]]
        tm["tunnel-manager"]
    end
    subgraph host ["Host - 你注册的 SSH 服务器"]
        sshd["SSH 服务器"]
    end
    target[("target_address:target_port<br/>Host 能访问到的任意地址")]

    tm ==>|"1. 打开 local_port，然后通过 SSH 连接"| sshd
    client -->|"2. 连接 local_port"| port
    port -->|"3. 顺着 SSH 连接过去"| sshd
    sshd -->|"4. 连接目标"| target
```

Tunnel Manager 服务器上运行的内容由三样东西组成。你注册 Host 和服务端口，勾选哪台 Host 负责哪个服务端口，
由此建立两者之间的分配关系，一条隧道就是根据一条分配关系建立的。

| 组成 | 是什么 |
|------|--------|
| Host | 要连接的 SSH 服务器：地址或主机名、端口、用户，以及私钥或密码；不能直接连到时，还有要用的跳板机 |
| 服务端口 | 要发布的服务，可以在Tunnel Manager 服务器能访问到的任意地址上，以及要在负责这个服务的每台 Host 上打开的端口 |
| 分配关系 | 哪台 Host 负责哪个服务端口。一条分配关系，只要它本身开着、它的 Host 是启用的，就是一条隧道 |
| 本地转发 | 在Tunnel Manager 服务器打开的端口，进来的连接经由一台 Host 转发到这台 Host 能访问到的地址 |

最后一行是可选的，就是上面的第二张图。本地转发属于创建它的那台 Host，在那台 Host 所在行的 **Local forwards** 按钮里添加。

## 有什么不同

端口转发通常是设好就不管了：每个转发一条 `ssh -R`、`-L` 或 `-D` 命令，或许再套上 autossh
或一个 systemd 单元。Tunnel Manager 把转发保存成记录，并按记录去运行。

- **用服务端口组织反向隧道。** 一个服务只保存一次：Tunnel Manager 服务器访问它的地址，以及各 Host 替它开放的
  端口。把它分配给 Host，每个 Host 就开放该端口，并像 `ssh -R` 那样把进来的连接送回服务。一个
  服务可以经多个 Host 发布，一个 Host 也可以承载多个服务，不需要为每一对各写一条命令。
- **在同一批 Host 上做本地转发。** `ssh -L` 方向也用同样方式管理：Tunnel Manager 服务器开放的端口经 Host 通到
  只有该 Host 能访问的地址。它作为该 Host 的记录保存，断开后重新建立，并和隧道列在同一张状态
  表里。Host 也可以像 `ssh -D` 那样作为 SOCKS5 代理。
- **藏在其他 Host 后面的 Host。** 每台 Host 可以有一条跳板路线，也就是去往它时要用的跳板机，
  像 `ssh -J` 那样，最多 8 台。这台 Host 的隧道、本地转发和 SOCKS5 代理都走这条路线，在路线上
  停下的连接会说明停在哪台 Host、为什么停下。
- **是记录，不是一堆命令。** Host、服务端口和分配关系都是数据库里的行。协调循环让正在运行的
  隧道与保存的保持一致，断开的会重新建立；连续失败时每次把等待时间加倍，直到上限。一个状态
  页面显示期望运行的数量、已连接的数量和出错的数量。
- **开放范围按转发选择，并显示实际开在哪里。** 每条分配关系和每个本地转发都可以选择在所有接口上
  开端口，还是只在回环地址上开。隧道会在状态页面显示 SSH 服务器怎么回答、Host 上有什么在监听，
  因为最终绑定到哪里由 SSH 服务器决定（OpenSSH 的 `GatewayPorts`）；本地转发由 Host 去连接目标，
  是否应答显示在该 Host 的本地转发里。
  SOCKS5 代理除非选了所有接口，否则开在回环地址上；代理和本地转发都可以用一个列表限制允许
  连接的客户端地址。
- **告警。** 隧道、本地转发或代理断开超过你设定的时间时，通过 Webhook 或邮件告警，恢复后再发
  一次。
- **设置集中在一处。** 设置存在数据库里，在浏览器里改。整套配置可以作为一个用密码加密的文件
  迁移，导入时那边原有的隧道配置会被文件内容替换。SSH 密码、私钥以及 Webhook 和邮件设置都用
  Tunnel Manager 服务器的密钥文件加密保存。
- **另外：** 限定权限范围的 API 令牌、`/api/metrics` 上的 Prometheus 指标、用 `-install`
  把自己安装成服务的单个可执行文件、十三种语言的页面。

## 它做什么

- 为每条分配关系建立一条隧道，持续监控，连接断开就重新建立。
- 也能开本地转发：Tunnel Manager 服务器的一个端口经由 Host 通到只有这台 Host 能访问到的地址，同样持续维护。
- 像 `ssh -D` 那样把 Host 当作 SOCKS5 代理：浏览器把Tunnel Manager 服务器的一个端口设为代理，就能访问这台 Host
  能访问到的地方，连接只接受你允许的地址。
- 沿着跳板路线，经过写在上面的其他 Host 连接一台 Host，可以经过多站。隧道、本地转发和 SOCKS5
  代理都走同一条路线。
- 隧道建立后，报告 SSH 服务器对转发端口怎么回答、Host 上有什么在监听。监听绑定哪个地址，由 SSH
  服务器自己决定。
- 通过 HTTPS 提供界面和 API。证书在第一次启动时自签一张，你注册了自己的证书后就使用你的。
- 把 SSH 密码、私钥和证书私钥都用Tunnel Manager 服务器的密钥文件加密保存。
- 把整套配置加密成一个文件，迁移到另一台 Tunnel Manager 服务器。导入会把那边所有的 Host、服务端口和本地转发都
  换成文件里的内容，替换之前先列出各项要删除多少、导入多少。
- 脚本可以用在设置页面创建的令牌调用 API，令牌只能访问创建时选定的权限范围。
- 把隧道状态作为 Prometheus 指标输出，Prometheus 或 telegraf 用只读令牌即可采集。
- 隧道、本地转发或 SOCKS5 代理断开超过你设定的时间时，通过 Webhook 或邮件发出告警，恢复连接后再发一次。
- 页面有十三种语言，在浏览器角落选择，或者为Tunnel Manager 服务器设置一个默认语言。日志文件还是英文。
- 在 Linux、macOS 和 Windows 上都是单个可执行文件，不依赖 C 库，也不需要数据库服务器。

## 快速开始

到[发布页面](https://github.com/jollaman999/tunnel-manager/releases)下载对应平台的可执行
文件，加上执行权限再启动。

```bash
chmod +x tunnel-manager-linux-amd64
./tunnel-manager-linux-amd64
```

**在 macOS 上还要去掉隔离属性。** 用浏览器下载的文件会带上 `com.apple.quarantine`，
带着这个属性又没有经过 Apple 公证的可执行文件，macOS 不让它运行。Apple 芯片用 `darwin-arm64`，
Intel Mac 用 `darwin-amd64`：

```bash
chmod +x tunnel-manager-darwin-arm64
xattr -d com.apple.quarantine tunnel-manager-darwin-arm64
./tunnel-manager-darwin-arm64
```

用 `curl` 下载的文件不会带这个属性，这时 `xattr` 会回答 `No such xattr`，不用理会。

Windows 上不需要加执行权限，在 PowerShell 里启动：

```powershell
.\tunnel-manager-windows-amd64.exe
```

第一次启动会创建数据库、账号和证书，并告诉你这个账号的密码写在哪里：

```text
created the account with an initial password. Read the password from the file, log in with it,
and set a username and a password. The file is written with permission 0600 and holds the only
copy of the password  {"log_id": "account.created_with_initial_password",
"initial_password_file": "<dir>/initial-password"}
```

这个文件在各个平台上的位置和读取方法见[查看初始密码](#查看初始密码)。

在浏览器里打开 `https://127.0.0.1:8888/`。证书是Tunnel Manager 服务器自签的，所以浏览器会警告；核对这个
警告要用的指纹在启动日志里，登录之后也在 Settings 页面上。

**用户名留空**，用初始密码文件里的密码登录，然后设置这个账号今后使用的用户名和密码，
初始化完成时初始密码文件会被删除。接着在各自的页面上添加 Host 和服务端口。Status 页面显示
每条隧道的状态。

没有用 `-db` 指定文件的话，数据库放在所在平台的用户数据目录下。Docker Compose、systemd unit
和从源码构建都写在下面的参考手册里。

## 作为服务安装

`-install` 把这个程序装成机器上的服务：把可执行文件放到位，建出数据目录，向 systemd、launchd
或 Windows 服务控制管理器注册服务并启动它。此后它随开机启动，退出了也会自己再起来。

```bash
sudo ./tunnel-manager-linux-amd64 -install
```

在 Windows 上，用**以管理员身份运行**打开的 PowerShell 或命令提示符执行同一条命令：

```powershell
.\tunnel-manager-windows-amd64.exe -install
```

| 平台 | 可执行文件 | 数据 |
|------|------------|------|
| Linux | `/usr/local/bin/tunnel-manager` | `/var/lib/tunnel-manager/` |
| macOS | `/usr/local/bin/tunnel-manager` | `/Library/Application Support/tunnel-manager/` |
| Windows | `C:\Program Files\tunnel-manager\tunnel-manager.exe` | `C:\ProgramData\tunnel-manager\` |

**装上去的是最新的发布版本**，从 GitHub 下载；先用程序里带的发布公钥核对这个发布版本
`SHA256SUMS` 的签名（`SHA256SUMS.sig`），再拿里面的校验和核对下载下来的文件。`SHA256SUMS` 的第一行
`# tunnel-manager vX.Y.Z` 也在签名范围内，必须和发布版本的标签是同一个版本。签名、版本行或校验和对不上，
安装到此为止。连不上发布页面、开始签名之前做的发布版本、没有版本行的 v5.0.0 及以前的发布版本、或是比当前运行的文件旧的发布版本，都不算失败：那时改装当前运行的这个
文件，报告里会说装上的是哪一个。

`sudo tunnel-manager -uninstall` 把它撤掉：停掉服务，删掉注册，删掉装上去的可执行文件。
**数据保留**，报告里会说留在哪里。要把数据目录也删掉就加 `-purge`，`-purge` 删掉的东西拿不
回来。

## 查看初始密码

`initial-password` 文件写在数据库文件所在的目录里。这个目录在哪里，取决于Tunnel Manager 服务器是
怎么启动的；命令行上给了 `-db` 的话，它就写在那个数据库文件旁边。

| 启动方式 | 文件 | 读取命令 |
|----------|------|----------|
| Linux，直接运行 | `~/.config/tunnel-manager/initial-password` | `cat ~/.config/tunnel-manager/initial-password` |
| macOS，直接运行 | `~/Library/Application Support/tunnel-manager/initial-password` | `cat ~/Library/Application\ Support/tunnel-manager/initial-password` |
| Windows，直接运行 | `%AppData%\tunnel-manager\initial-password` | `Get-Content "$env:APPDATA\tunnel-manager\initial-password"` |
| Linux，`-install` | `/var/lib/tunnel-manager/initial-password` | `sudo cat /var/lib/tunnel-manager/initial-password` |
| macOS，`-install` | `/Library/Application Support/tunnel-manager/initial-password` | `sudo cat '/Library/Application Support/tunnel-manager/initial-password'` |
| Windows，`-install` | `C:\ProgramData\tunnel-manager\initial-password` | 在用**以管理员身份运行**打开的 PowerShell 里执行 `Get-Content C:\ProgramData\tunnel-manager\initial-password` |
| Docker Compose | `./_data/initial-password` | `docker compose exec tunnel-manager cat /data/initial-password` |

在 Linux 上设置了 `$XDG_CONFIG_HOME` 的话，文件写在 `$XDG_CONFIG_HOME/tunnel-manager/`，而不是
`~/.config/tunnel-manager/`。

**作为服务安装后，这个文件只有 root 能读。** 服务以 `root`（Windows 上是 `LocalSystem`）运行，
数据目录以权限 `0700` 创建，所以普通账号 `cd` 进去或者 `cat` 都会得到 `Permission denied`。
用 `sudo cat` 就能读，不必切换到 root 的 shell。
在 Windows 上，这个文件只有所有者、SYSTEM 和 Administrators 能读。

## 更多内容在哪里

[docs/reference.zh.md](reference.zh.md) 是全部内容。

| 章节 | 里面写了什么 |
|------|--------------|
| [工作原理](reference.zh.md#工作原理) | 调谐循环、分配关系、一条隧道的完整流程、本地转发、Host 的 SOCKS5 代理，以及跳板路线 |
| [安装与运行](reference.zh.md#安装与运行) | 命令行参数、文件放在哪里、Docker Compose、systemd、从源码构建 |
| [作为服务安装](reference.zh.md#作为服务安装) | 四个参数、已经装过一遍时会怎样、卸载从哪里读出路径 |
| [HTTPS 与证书](reference.zh.md#https-与证书) | 浏览器的警告、注册你自己的证书、更换证书、关闭 HTTPS |
| [首次启动与账号](reference.zh.md#首次启动与账号) | 初始密码、初始化，以及之后怎么改凭据 |
| [内置界面](reference.zh.md#内置界面) | 每个页面显示什么、能做什么，以及有哪些语言 |
| [设置](reference.zh.md#设置) | 每一项设置、它什么时候生效、告警，以及服务无法启动时的恢复办法 |
| [API 接口](reference.zh.md#api-接口) | 每个调用，连同脚本需要的登录和 CSRF 令牌 |
| [读懂隧道状态](reference.zh.md#读懂隧道状态) | 四个计数、每种状态的含义，以及转发端口开在哪里 |
| [加密密钥](reference.zh.md#加密密钥) | 它加密了什么，丢失后会怎样 |
| [以非 root 用户运行](reference.zh.md#以非-root-用户运行) | 文件描述符上限、端口、文件的归属 |

界面里自带的手册讲的和这份文件前几章一样。手册自己占一个标签页；尚未登录的人也能从登录页面把它
作为面板打开。

## 许可证

Copyright 2025-2026 jollaman999。Apache License 2.0。见 [LICENSE](../LICENSE)。
