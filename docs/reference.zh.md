# Tunnel Manager 参考手册

[回到 README](README.zh.md)

这里是全部内容：安装、设置、API，以及各个页面都做什么。[README](README.zh.md) 是它的简版。

Tunnel Manager 建立 SSH 隧道，并让它们保持连接。你注册它要登录的 SSH 服务器（**Host**）和要
发布的服务（**服务端口**），指定哪台 Host 负责哪个服务端口，它就为每条分配关系建立一条隧道，
并持续维护。REST API、浏览器界面和隧道本身，全都由这一个可执行文件提供。

这里建的是**反向**隧道，也就是说监听套接字开在 Host 上，而不是开在 Tunnel Manager 服务器
上。客户端连接 **Host 的** `local_port`，流量通过 SSH 连接送到 Tunnel Manager，再由它连接
`service_address:service_port`，双向转发数据。只有 Tunnel Manager 能访问的服务，就这样变成从 Host
也能访问。只有[本地转发](#本地转发)和 [Host 的 SOCKS5 代理](#host-的-socks5-代理)方向相反：端口开在
Tunnel Manager 服务器上，连接从 Host 那边发出。

| 你注册的内容 | 字段 | 是什么 |
|--------------|------|--------|
| Host | `address`、`port`、`user`、`private_key`、`key_passphrase`、`password`、`description`、`enabled`、`jump_host_ids`、`socks_enabled`、`socks_port`、`socks_bind_scope`、`socks_allowed_sources` | Tunnel Manager 要登录的 SSH 服务器。可以用私钥登录，可以用密码登录，也可以两个都注册，但至少要有一个。密钥、密钥的密码和登录密码都加密保存。`jump_host_ids` 是不能直接连到时要经由的[跳板路线](#跳板路线)。`socks_` 开头的字段是它可以带的 [SOCKS5 代理](#host-的-socks5-代理)。 |
| 服务端口 | `service_address`、`service_port`、`local_port` | 要发布的服务，以及在负责它的每台 Host 上打开的端口。 |
| 分配关系 | `host_id`、`sp_id`、`bind_scope` | 一台 Host 配一个服务端口，表示这台 Host 负责它。隧道就是根据它建立的，你注册 Host 或服务端口时它会自动生成。`bind_scope` 是请求把转发端口开在 Host 的哪个范围上，取 `loopback` 或 `wildcard`，不给就是通配范围。 |
| 本地转发 | `local_port`、`bind_scope`、`target_address`、`target_port`、`description` | 在Tunnel Manager 服务器打开的端口，连到它的连接通过一台 Host 的 SSH 连接送到 Host 眼中的 `target_address:target_port`。只属于那台 Host。 |

`address`、`service_address` 以及本地转发的 `target_address` 收主机名或 IPv4、IPv6 地址。名字不是在
保存时解析，而是每次建立连接时解析，所以一个名字换了地址，从下一次连接起就跟过去。`address` 和
`service_address` 由Tunnel Manager 服务器解析，`target_address` 由 Host 解析。IPv6 地址照原样写成 `2001:db8::1`，
建立连接时需要的方括号，由用到这个地址的地方自己补上。带 zone 的写法，像 `fe80::1%eth0`，会被拒绝。

**这三个字段在 v3.14.0 之前叫 `ip`、`service_ip` 和 `target_ip`。** 仍然发送旧名字的请求不会被
悄悄丢掉那个字段，而是以 `400` 和 `request.field_renamed` 拒绝，并指出旧字段和新字段的名字。
以前的版本导出的文件仍然可以导入：导入时旧名字也会被读取。

**一条分配关系，只要它本身开着、它的 Host 是启用的，就是一条隧道。** 负责三个服务端口的 Host 运行三条隧道，
一个都不负责的 Host 一条也不运行，保存了多少个服务端口都一样。注册 Host 的请求会把现有的服务端口
全部分配给它；注册服务端口的请求会把它分配给现有的全部 Host，除非请求里另有指定。所以在有分配关系
之前写的脚本，运行的仍是全组合。页面上的添加表单一开始就是另有指定的：全部分配的勾选默认不勾，
在那里添加的 Host 或服务端口，在选择之前什么都不负责。一台 Host 负责什么，用 Hosts 页面上那一行里的
**Service ports** 按钮，或者调用[一台 Host 负责的服务端口](#一台-host-负责的服务端口)修改；哪些 Host
负责一个服务端口，用 Service Ports 页面上那一行里的 **Hosts** 按钮，或者调用
[负责一个服务端口的 Host](#负责一个服务端口的-host)修改。

**登录一台 Host 可以用密钥、用密码，也可以两个都用。** `private_key` 要发 PEM 私钥文件的文本
内容，密钥带密码保护时把 `key_passphrase` 跟它一起发。密钥在注册时就读一遍，所以根本不是密钥
的文件、要密码却没给密码的密钥、打不开密钥的密码，都在那一刻就被拒绝，而不是拖到下一次连接。
两个都注册的话，先用密钥连接，失败后再用密码，所以给一台隧道正在运行的 Host 添加密钥不会中断隧道。
隧道运行期间注册的密钥，从下一次建立连接起使用。

密钥、密钥的密码和登录密码都不会再离开这个进程：任何响应里都没有它们，编辑一台 Host 时这几个
框是空的。框留空表示已保存的值不变，而发送的密钥会把已保存的密钥连同它的密码一起替换。

**除了这个可执行文件，没有别的要装。** 数据库是进程自己创建的 SQLite 文件，设置存在这个文件
里、在浏览器的页面上改，界面编译进了可执行文件。不用数据库服务器，没有配置文件，也没有必须
随它一起迁移的目录。

## 目录

- [运行条件](#运行条件)
- [工作原理](#工作原理)
- [安装与运行](#安装与运行)
- [HTTPS 与证书](#https-与证书)
- [首次启动与账号](#首次启动与账号)
- [内置界面](#内置界面)
- [设置](#设置)
- [卸载](#卸载)
- [在脚本里调用 API](#在脚本里调用-api)
- [OpenAPI 与 Swagger UI](#openapi-与-swagger-ui)
- [API 接口](#api-接口)
- [读懂隧道状态](#读懂隧道状态)
- [加密密钥](#加密密钥)
- [以非 root 用户运行](#以非-root-用户运行)
- [许可证](#许可证)

## 运行条件

运行发布的可执行文件不需要任何准备。SQLite 引擎、界面和它需要的一切都内置在里面。

| 要做的事 | 需要什么 |
|----------|----------|
| 运行发布的可执行文件 | 不需要其他任何东西 |
| 从源码构建 | Go 1.27 或更新的版本 |
| 运行容器 | Docker 和 Docker Compose |

SQLite 驱动是纯 Go 写的（`github.com/glebarez/sqlite` 架在 `modernc.org/sqlite` 上），所以
可执行文件用 `CGO_ENABLED=0` 构建，在任何机器上都不需要 C 库。

### 支持的平台

`make release` 会给下面每一项各构建一个可执行文件。Go 支持的其他平台用 `go build` 也能构建，
只是要留意下面这段。

| 平台 | 发布的可执行文件 |
|------|------------------|
| Linux amd64 | `tunnel-manager-linux-amd64` |
| Linux arm64 | `tunnel-manager-linux-arm64` |
| macOS Intel | `tunnel-manager-darwin-amd64` |
| macOS Apple silicon | `tunnel-manager-darwin-arm64` |
| Windows amd64 | `tunnel-manager-windows-amd64.exe` |

在 Unix 上，进程启动时会自行提高可打开文件描述符的上限，因为每条隧道都要占用好几个。Windows
没有这种按进程计算的上限可提高，那一步在那里什么也不做。除此之外没有别的差别。

所有本地转发、SOCKS5 代理和服务端口承载的连接，合起来被限制在那个软上限减去 256 以内，而且不会少于
64；在 Windows 上这个上限是 65279。那 256 个留给数据库、日志、监听器和 SSH 连接。超过上限到达的
连接一被接受就关闭，并以 `tunnel.connection_limit_reached` 记入日志，每个转发每分钟最多一次，附上
自上一行以来关闭的个数。即便如此，进程或系统的描述符还是用完时，本地端口或代理不会断开 Host 的
转发，而是从 5ms 起翻倍、最多到一秒地等待，然后再接受。

这个上限只看进程自己的限制。在系统总上限 `fs.file-max` 接近 systemd unit 的 `LimitNOFILE=65535`
或 docker-compose.yaml 的 `nofile` 的系统上，tunnel-manager 占满上限时，其他进程可能打不开文件。
这种地方请调低 `LimitNOFILE`。

随附的 systemd unit 是给 Linux 用的。在其他平台上，需要用那个系统自己的方式让进程持续运行。

Linux 和 Windows 的 `amd64` 可执行文件以及 macOS 的两个都实际运行过。Linux 的 `arm64`
只是用对应平台的编译器和 vet 工具构建并检查过，仅此而已。

## 工作原理

### 调谐循环

Tunnel Manager 持续比对期望状态和实际状态。

| 状态 | 是什么 | 从哪里来 |
|------|--------|----------|
| 期望 | 每台启用的 Host 上，每一条开着的分配关系 | `hosts`、`service_ports` 和 `host_service_ports` 里的行 |
| 实际 | 此刻正在运行的隧道 | 进程内部的管理器，以及它写下的 `tunnels` 行 |

一次**调谐**把两边比对一遍，再消除差异：期望有而未运行的就启动，运行中但不再期望的就停止，连接
参数（服务器地址、远端地址、本地端口、用户、密码）和表里不一致的隧道，停止后用新参数重新建立。

现在一个 API 请求是这样走的：

```text
POST /api/service-port
  事务 { INSERT INTO service_ports } 提交
  唤醒调谐循环
  201 Created          <- 响应不等待任何隧道

调谐循环
  期望 = 开着的、Host 处于启用状态的那些分配关系
  实际 = 正在运行的隧道
  期望有而未运行    -> 启动
  运行中但不再期望  -> 停止
  运行中但设置过时  -> 停止后重建
```

调谐在三个时刻各运行一次：

| 什么时候 | 为什么 |
|----------|--------|
| 启动时，在 API 响应任何请求之前 | 第一个请求到达时，表里那些行的隧道已经建立 |
| 一次 `POST`、`PUT` 或 `DELETE` 提交之后立刻 | 改动立刻生效，不用等到下一个周期 |
| 每个调谐间隔，默认 5 秒 | 重试上一次没完成的工作 |

因为响应是在隧道存在之前就发出的，**写请求成功并不等于隧道已建立。** 回答这件事的是
`GET /api/status`。见[读懂隧道状态](#读懂隧道状态)。

### 分配关系

**一条隧道只代表一条分配关系，不代表别的。** `host_service_ports` 表里，一台 Host 配一个服务
端口就是一行，这一对就是这行的全部内容，所以数据库本身就不允许同一条分配关系存两次。

| 发生了什么 | 分配关系会怎样 |
|------------|----------------|
| 注册一台 Host | 那一刻存着的服务端口全部分给它，除非请求把 `assign_all_service_ports` 发成 false |
| 注册一个服务端口 | 那一刻存着的每台 Host 都分到它，除非请求把 `assign_to_all_hosts` 发成 false |
| 停用一台 Host | 分配关系保持不变。它的隧道会停止，重新启用就全部恢复 |
| 关闭一条分配关系 | 它连同范围一起保留。只停它自己的隧道，重新开启就恢复 |
| 删除一台 Host 或一个服务端口 | 涉及它的分配关系在同一个事务里一起删除 |
| 加了这张表的那次升级之后的第一次启动 | 每台 Host 分到每一个服务端口 |

最后一行是为升级准备的。这张表存在之前，调谐循环假定的就是每台 Host 负责每一个服务端口，这件
事从来没有被记录过；而一次把新表留空的启动，读出来就是“没有 Host 负责任何服务端口”，会把所有
隧道都拆除。所以只在创建这张表的那次启动时填一遍，此后再不填：之后的启动会把已经被去掉的分配关系
又加回来，而能去掉它们正是这张表存在的意义。

指向不存在的 Host 或服务端口的分配关系无法建立任何隧道，调谐会直接跳过它。它建不出任何东西：
地址、端口和凭据都在那些已经不存在的行上。

**转发端口能到多远，是分配关系的一部分。**行上的 `bind_scope` 说的是请求把这个端口开在 Host 的
哪些地址上，它指的不是一个地址，而是**成对的一个范围**。

| `bind_scope` | 向 Host 请求的地址 | 用来做什么 |
|--------------|--------------------|------------|
| `loopback` | `127.0.0.1` 和 `::1` | 让这个端口只在 Host 本机上响应 |
| `wildcard`，以及空值 | `0.0.0.0` 和 `::` | 让这个端口在任何能够到达 Host 的地方都响应 |

**选定一个范围，两个地址都会请求。**因为两个地址族谁也代替不了谁：开在 `127.0.0.1` 上的端口，
用 `::1` 连过来的客户端是到不了的，两个通配地址也一样。选范围的人是为这台系统选的，不是为某一个
地址族选的，所以两个都请求，SSH 服务器接受了其中哪一个会写在隧道行上，见
[读懂隧道状态](#读懂隧道状态)。没有手工填地址的框：这个程序从不向 Host 询问它有哪些网卡，所以
写在这里的地址只是猜测，而猜错的结果就是一条永远打不开、也不会出声的转发。

范围由分配关系持有，是因为 Host 和服务端口两边都有发言权。一台 Host 负责好几个服务端口，其中
一个可能只该在这台系统内部使用，而另一个必须从外面够得着；一个服务端口由好几台 Host 负责，其中
只有一部分面向不该让外人进来的网络。放在任何一边，都会把一个答案强加给另一边。

这一列出现之前就存在的分配关系持有空值，而空值就是通配范围，所以升级不会收窄任何正在运行的隧道
的可达范围。在 v3.8.3 里给 **Host** 设过绑定地址的 Tunnel Manager 服务器，那个答案会被带到这台 Host 的每一条分配
关系上：写的是回环地址就变成 `loopback`，其他答案，包括空值和本机某块网卡的地址，一律变成通配
范围。和分配关系本身只填一次一样，它只在添加这一列的那次启动时搬运，此后不再搬运，否则后面的
启动会覆盖掉这期间选定的结果。

### 一条隧道的全过程

```mermaid
sequenceDiagram
    participant Host as Host（SSH 服务器）
    participant Bastion as Tunnel Manager
    participant WAS as 服务

    rect rgb(255, 255, 220)
        Note over Host,WAS: 准备阶段
        Bastion->>Host: SSH 认证（密码）
    end

    rect rgb(255, 255, 220)
        Note over Host,WAS: 建立隧道阶段
        Bastion->>Host: 创建 SSH 隧道
        Note right of Bastion: 每个已分配的服务端口，范围里的两个地址各一条：-R bindAddress:localPort:remoteIP:remotePort
    end

    rect rgb(255, 255, 220)
        Note over Host,WAS: 访问服务阶段
        Host->>Host: 连接 localPort（监听绑在 bindAddress）
        Host->>Bastion: 流量顺着隧道转发过来
        Bastion->>WAS: 转发到 remoteIP:remotePort
        WAS-->>Bastion: 响应
        Bastion-->>Host: 响应顺着隧道回去
    end

    Note over Host,WAS: 监控与自动重连
    loop 每个监控间隔
        Bastion->>Host: keepalive@tunnel 检查
        alt 连接断了
            Bastion->>Host: 重建 SSH 隧道
        end
    end
```

**在这一切之前，先要核对这台 Host 的主机密钥。** 核对是在握手里做的，所以只要不是这台 Host
信任的那台服务器，密码和私钥都不会递过去；没有人批准过密钥的 Host，一条隧道也建不起来。见
[主机密钥的批准](#主机密钥的批准)。

请求的地址是分配关系上 `bind_scope` 指的那两个，什么都没选就是通配地址，见
[分配关系](#分配关系)。两个都在同一条 SSH 连接上请求，所以**一条隧道持有两条转发**。服务器只开
其中一条、拒绝另一条时，这条隧道就只用所请求的一半在跑流量。行仍然只有一行，因为人选的就是一行。

Host 上的监听到底会不会开在所请求的地方，由 Host 上的 SSH 服务器说了算。它的 `GatewayPorts`
关闭时，不管请求的是什么，监听都绑定在回环地址上；打开时，即使选的是回环范围，也照样绑定到每块
网卡。服务器回答了什么、Host 上有什么在监听，都记在状态上，见
[转发端口开在哪里](#转发端口开在哪里)。

Host 送回来的每个连接，都由这一端单独去连服务。连不上服务时只关闭那一个连接，并以
`tunnel.remote_dial_failed` 记入日志，每条隧道每分钟最多一次，附上自上一行以来失败的连接数。

监控间隔和调谐间隔是两件不同的事。监控是检查一条已建立的隧道是否仍然存活，不存活就重连。调谐
循环检查的是应有的那一组隧道是否都存在。

**监控等 keepalive 应答的时间等于监控间隔，最短 3 秒。** SSH 服务器是排在这条连接正在承载的流量
后面回复 keepalive 的，所以在繁忙的线路上，活着的服务器也可能回得慢。**等待期间服务器发来的数据也
算作应答。** 只要这条连接上还在收到数据就继续等，所以慢速线路上的大批量传输把应答压得比监控间隔还久，
也不会断开活着的连接。这段时间内既没有应答也没有收到任何数据，就关掉连接重新建立。经过跳板路线时，
只算从终点 Host 收到的，不算跳板机自己发来的。

**一直失败的连接，每失败一次就多等一些。** 重试之前的第一次等待是监控间隔，之后每连续失败一次，
下一次等待翻倍，直到 `reconnect_max_interval_sec`（默认 60 秒）为止。连接建立后，等待回到监控间隔。
上限小于监控间隔时，每次等待都是监控间隔。本地转发和 SOCKS5 代理也一样。

**同一台 Host 的转发先登录一条，其余的再分批登录。** 每条转发都有自己的连接，启动时和断开恢复后
会同时涌来。先由一条单独登录，连上之后其余的再跟上，同时最多八条，因为尚未登录的连接到了第十条，
OpenSSH 就开始随机断开（`MaxStartups`）。第一条被拒或连不上 Host 时，其余的不再连接，直接采用
这个结果：同一个错误的登录按转发的条数反复出现，服务器就会把这个地址封锁一段时间
（`PerSourcePenalties`），登录改对之后也仍然封着。途中经过的 Host 也是一样。

**有两种失败按各自的规则等待。** [跳板路线](#跳板路线)上的 Host 以 `administratively prohibited`
拒绝打开通往下一跳的通道，就像 `AllowTcpForwarding` 为 `no` 的服务器那样，是那台服务器的配置
决定的，重试多少次都不会变。配置要在那台 Host 上改，Tunnel Manager 服务器无从得知，所以仍会重试，但从第一次
失败起就按上限间隔重试。改好那台 Host 的配置后，在那台 Host 上按 **Reconnect** 就会立即重试，
见[内置界面](#内置界面)。Host 拒绝为隧道打开转发端口，多半是因为这条隧道之前的会话没关就断了，
SSH 服务器还占着那个端口，过一会儿就会放开。所以连续被拒的前 3 次在监控间隔之后重试，翻倍增长的
等待保持不动；从连续第 4 次被拒起，等待从之前那些失败留下的地方接着翻倍。记录尝试失败的那行日志，
在等待属于这两种之一时带有 `retry_reason`，值为 `jump_prohibited` 或 `forward_denied`；按翻倍
等待时没有这个字段。

### 本地转发

**本地转发和隧道方向相反。** 隧道让 Host 打开一个端口，把到达那里的流量送到Tunnel Manager 服务器能访问到的服务。
本地转发则是**Tunnel Manager 服务器**打开 `local_port`，把连到它的每个连接通过 Host 的 SSH 连接送到
`target_address:target_port`，也就是 Host 能访问到的地址。它做的就是 `ssh -L` 做的事，并像隧道一样
持续维护。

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

**本地转发属于一台 Host。** 它自成一行，只由创建它的那台 Host 负责，没有分配关系：服务端口由
负责它的多台 Host 共用，本地转发不是。添加、修改、开启和关闭、删除在 Hosts 页面上那台 Host 所在行的
**Local forwards** 按钮里做，也可以通过 API，见[一台 Host 的本地转发](#一台-host-的本地转发)。
删除 Host 时，它的本地转发在同一个事务里一起删除。

**每个本地转发都带一个编号，编号按 Host 各自发放。** 它就是响应里的 `number`，从 1 数起。一台
Host 的第一个本地转发和另一台 Host 的第一个本地转发同样是 1 号，所以要指到某一个，Host 和编号
缺一不可：`/api/host/1/local-forward/1` 和 `/api/host/2/local-forward/1` 是两个不同的本地转发。
新添加的会拿到**这台 Host 还没用到的最小编号**，删掉留下的空缺由下一个添加的补上，所以一台
Host 的编号是没有缺口的 1、2、3。代价是写在日志或记录里的编号指的是如今占着它的那一行，而不是
当初写下时的那一行。

| 字段 | 是什么 |
|------|--------|
| `local_port` | 在Tunnel Manager 服务器打开的端口，1 到 65535 |
| `bind_scope` | 开在Tunnel Manager 服务器的哪些地址上，见下文。创建时不带或发成空就开在 `loopback` 上，修改时不带或发成空就保持已保存的值 |
| `target_address` | 从 Host 出发连接的地方。由 Host 解析的主机名，或 IPv4、IPv6 地址 |
| `target_port` | 目标的端口，1 到 65535 |
| `description` | 自由文本 |
| `enabled` | 是否运行。创建时不带就是运行的本地转发，修改时不带就保持已保存的值 |
| `allowed_sources` | 允许连到 `local_port` 的地址。留空放行所有地址。创建时不带就是空，修改时不带就保持已保存的值 |

**这里的 `bind_scope` 说的是Tunnel Manager 服务器，不是 Host。** 它和分配关系收同样的两个词，指的也是同样的地址对。

| `bind_scope` | 在Tunnel Manager 服务器的哪里打开 `local_port` |
|--------------|-------------------------------|
| `wildcard`，以及空值 | `0.0.0.0` 和 `::`。没有范围就保存下来的本地转发在这里 |
| `loopback` | `127.0.0.1` 和 `::1`。创建时不带这个字段就是它，通过 API 创建和用页面上的添加表单创建都一样 |

**不带范围添加的本地转发开在 `loopback` 上。** 以前的版本把通过 API 不带 `bind_scope` 添加的本地转发
开在通配范围上，不带 `bind_scope` 的修改也会把本地转发移到通配范围。没有范围就保存下来的本地转发，
也就是在范围以词保存之前存下的那些，留在它一直运行的通配范围上，不带 `bind_scope` 的修改也让它留在那里。

**通配范围会让Tunnel Manager 服务器成为通往 Host 那边网络的一扇门。** 任何能连到Tunnel Manager 服务器 `local_port` 的人，不用登录
Host 就能到达 Host 眼中的 `target_address:target_port`，因为 SSH 登录已经由 tunnel-manager 做过了。
除非Tunnel Manager 服务器以外的地方要用这个转发，否则请选 `loopback`；要用的话，请在这个端口前面加防火墙。

**`allowed_sources` 限定谁能连到通配范围上的本地转发。** 它收的和
[SOCKS5 代理](#host-的-socks5-代理)的 `socks_allowed_sources` 一样：IPv4、IPv6 地址和 CIDR 块，用
逗号或空格隔开，如 `192.0.2.0/24, 198.51.100.7`；读不通的值以 `400` 和
`local_forward.allowed_sources.invalid` 拒绝。留空就放行所有地址，这个字段出现之前保存的本地转发
都是这样。不在列表里的地址来的客户端，在为它连接任何东西之前就被关掉；拒绝记录为
`tunnel.local_forward_source_refused`，每个本地转发每分钟最多一条。列表在两种范围上都生效，但表单
只在通配范围时询问，以 `loopback` 保存会清空列表。

地址对里的两个地址会各按自己的地址族去打开，**只要打开一个就继续**：没有 IPv6 的机器只打开 IPv4
那一半。两个都打不开时，比如端口被别的程序占着，它会报 `error` 并重试。在 Windows 上，wildcard
是用一个同时接收两个地址族的 `::` socket 打开的，所以别的程序不管在哪个地址上占着这个端口，都是 `error`。
用 `loopback` 时，即使别的程序在 wildcard 上占着这个端口，Windows 也会打开 `127.0.0.1`，
这时连到 `127.0.0.1` 的连接会到这个转发，而不是那个程序。

**`local_port` 在所有本地转发和 SOCKS5 代理之间唯一**，不管属于哪台 Host，因为它们都在同一台
Tunnel Manager 服务器上开端口。用已被另一个本地转发或某台 Host 的 [SOCKS5 代理](#host-的-socks5-代理)占用的端口
创建本地转发会被 `409` 拒绝；和本服务器保存下来要监听的端口（`api_port`）相同的也一样，启动时换到
别的端口的话，和现在正在监听的端口相同的也一样。反过来也一样：通过设置页面保存或设置导入修改
`api_port` 时，如果新端口是某个本地转发或 SOCKS5 代理打开的端口，就用 `409` 拒绝，不保存任何内容。
拒绝里带着那个本地转发，或在 `socks_host` 里带着那台 Host，还有 `suggested_port`（比它大、本地
转发、SOCKS5 代理、已保存的 `api_port`、现在正在监听的端口和请求的 `api_port` 都没占用的第一个
端口），设置页面会弹出一个窗口，把本地转发或代理移到别的端口，保存时也可以改为移动 API 端口。对不带 `read`
创建的令牌只用 id 指出 Host，也不说明转发的目标，见[使用 API 令牌](#使用-api-令牌)。1024 以下的
端口由这个进程自己打开，所以适用[以非 root 用户运行](#以非-root-用户运行)里的规则。

**关闭的本地转发仍然占着它的 `local_port`。** 它不开端口，也不建 SSH 连接，但上面的每一项检查都
像对待运行中的一样把它算进去：另一个本地转发、SOCKS5 代理或 `api_port` 要用这个端口，同样会被
`409` 拒绝，再次开启时也不会发现端口已经被别人占了。

**本地转发只在它自己开启、而且它的 Host 启用时运行。** 关闭后，下一次调谐会停掉它：关掉端口，
断开 SSH 连接。调谐循环像对待隧道一样启动、重建和停止本地转发：一行就是
它自己的一条 SSH 连接（繁忙时是几条，见下文），Host、登录凭据、信任的主机密钥、端口、范围、目标、允许的来源地址中任何一个变了，就停掉
再启动。只改描述不会重建任何东西。

**`local_port` 在连接 Host 之前打开，两次尝试之间是关着的。** 每次尝试都先打开端口，再建立 SSH
连接，所以端口被别的程序占着时，尝试在 Tunnel Manager 服务器上就失败了，不会登录 Host，也不会登录
跳板路线上的任何 Host。正在建立 SSH 连接时连进来的客户端会等着，连接建好后被承载，尝试失败则被断开。
尝试失败或连接断开时端口就关掉，所以在两次尝试之间、没有 Host 可以承载时连进来的客户端会被直接
拒绝，而不是先被接受再被断开。连接像隧道一样每个监控间隔检查
一次，断开的连接在同样一个间隔之后重连，尝试一直失败时则等得更久，见
[一条隧道的全过程](#一条隧道的全过程)。

**繁忙的转发会把 SSH 连接增加到 `forward_max_ssh_connections` 条。** SSH 服务器像 OpenSSH 一样
用一个核心处理一条连接，一条连接上的传输共用这个核心：通过一个转发同时下载两个文件，并不比只下载
一个快。所以转发先用它建立的那一条连接，当某一条 SSH 连接上有两个以上的客户端连接在最近 1 秒内
各自传了 1MB 以上时，就在后台再开一条，直到 `forward_max_ssh_connections`（默认 4，见[设置](#设置)）
为止。客户端连接开始时走这类传输最少的那条 SSH 连接，并一直留在那里直到结束：正在进行的传输不会
迁移，所以变快的是并行的多个传输，而不是单个传输。发现转发繁忙的那个客户端不会等附加连接建好，
而是按规则走现有连接中的一条。一分钟内什么都没传的附加连接会再次关闭，所以空闲的转发只持有一条
连接。

附加连接和第一条一样经过整条[跳板路线](#跳板路线)建立，所以 Host 和途经的每个跳板主机上各多一次
登录，并且每个监控间隔用同样的 keepalive 检查。转发以第一条连接为准：`status`、`forward_reach` 和
监控看的都是它，它断开时转发会连同附加连接一起关掉，再按上文重连。附加连接断开或 keepalive 失败时，
只断开它上面的客户端连接。附加连接建不起来时，转发继续用现有的连接，状态不变，并记录为
`tunnel.extra_ssh_connect_failed`；同样的失败反复出现时只记一次，下次遇到繁忙的客户端时再试，但
等待时间从监控间隔起每次加倍，最多到 `reconnect_max_interval_sec`。转发上的 `connections` 是它
现在持有的 SSH 连接数，没有连接时是 0。`forward_max_ssh_connections` 设为 1 时每个转发只用一条
连接。服务端口始终只用一条：SSH 服务器只在一条连接上打开它的端口，第二条
连接再开同一个端口会被拒绝。

**登录被拒和主机密钥被拒时会停下。** 用同样的密码或密钥重试也只会同样失败，所以它会一直等到
构建它的东西有了变化：给 Host 换上新的登录凭据，或者批准密钥，见[主机密钥的批准](#主机密钥的批准)。

`connected` 表示 SSH 连接存在，`local_port` 已打开，不表示目标有应答：每个客户端连接都由 Host
单独去连目标，连不上时只关闭那一个连接，原因以 `tunnel.local_forward_target_dial_failed` 写进
日志，每个转发每分钟最多一次，附上自上一行以来失败的连接数。Host 上的 SSH 服务器也必须允许这个方向的
转发；OpenSSH 在 `AllowTcpForwarding` 为 `no` 或 `remote` 时会拒绝。

| `status` | 含义 |
|----------|------|
| `disabled` | Host 已停用。不管本地转发开启还是关闭，什么都不打开 |
| `off` | Host 已启用，本地转发已关闭，什么都不打开 |
| `stopped` | Host 已启用，本地转发也已开启，但没有在运行的本地转发：调谐循环还没轮到这一行，或者启动失败了，失败的话日志里有 |
| `starting` | 正在建立第一次连接 |
| `connected` | SSH 连接存在，`local_port` 已打开 |
| `reconnecting` | 连接断了或尝试失败了，正在重新连接。`retry_count` 是次数 |
| `error` | 上一次尝试失败了，原因在 `last_error`。登录被拒时会停在这里直到修改 Host；其他情况会在监控间隔之后重试，每连续失败一次等待翻倍，直到 `reconnect_max_interval_sec`。跳板路线上的 Host 拒绝打开通道时，从第一次失败起就在 `reconnect_max_interval_sec` 之后重试，见[一条隧道的全过程](#一条隧道的全过程) |
| `host_key_unapproved`、`host_key_mismatch` | 和隧道一样，主机密钥被拒绝了。会停在这里直到批准密钥 |
| `jump_host_disabled` | Host 的[跳板路线](#跳板路线)上有一台 Host 已停用，所以什么都不连接。启用那台 Host 就会恢复 |

**状态保存在运行本地转发的那个进程的内存里**，本地转发的接口和 `GET /api/status` 都会返回
它。`GET /api/status` 把本地转发和隧道放在一起，并和隧道合在一起统计，见
[读懂隧道状态](#读懂隧道状态)。

**加入 `enabled` 的那次升级让所有本地转发保持开启。** 在它之前保存的本地转发都在运行，所以加上
这一列的那次启动会把它们全部开启，其他启动不会这样做：之后关闭的本地转发，重启后仍然是关闭的。

**加入编号的那次升级会在启动时给已保存的本地转发发放编号。** 按 Host 各自从 1 开始，依创建的
先后发放。列表本来就是照这个顺序画的，所以本地转发仍然出现在它原本所在的位置，除了指到它的方式
之外没有任何东西改变。整件事是一个事务：要么每个本地转发都拿到编号，要么已保存的行原样留着、
启动停下来并说明原因。只有发现旧形状的那次启动会做这件事，所以在同一台机器上把新版本启动两次，
编号也只发放一次。

**导出的文件里带着每台 Host 的本地转发**，写在那台 Host 的 `local_forwards` 里，见
[导出与导入](#导出与导入)。

### Host 的 SOCKS5 代理

**一台 Host 可以带一个 SOCKS5 代理。** 它做的就是 `ssh -D` 做的事，并像本地转发一样持续维护：
**Tunnel Manager 服务器**打开 `socks_port`，设成用它当代理的浏览器用 SOCKS5 的 `CONNECT` 请求某个网站，到那个网站
的连接就通过 Host 的 SSH 连接从 Host 那边发出。目标由浏览器在每个连接上自己指定，所以一个端口就
能到达 Host 能访问到的任何地方。主机名按收到的原样交给 Host，在 Host 那边解析，所以只在 Host
那边网络里认得的名字也能用。

```mermaid
flowchart LR
    browser(["设成使用这个代理的浏览器"])
    subgraph here ["Tunnel Manager 服务器"]
        port[["socks_port<br/>由 tunnel-manager 打开"]]
        tm["tunnel-manager"]
    end
    subgraph host ["Host - 你注册的 SSH 服务器"]
        sshd["SSH 服务器"]
    end
    target[("浏览器请求的网站<br/>主机名由 Host 解析")]

    tm ==>|"1. 打开 socks_port，然后通过 SSH 连接"| sshd
    browser -->|"2. 按主机名或地址发 SOCKS5 CONNECT"| port
    port -->|"3. 顺着 SSH 连接过去"| sshd
    sshd -->|"4. 解析主机名并连接"| target
```

**在 Hosts 页面添加和编辑 Host 的表单里开启。** 勾上 **启用 SOCKS5 代理** 后，会出现端口、开放
范围和 **允许的来源地址** 这几栏，端口预先填着 1080。通过 API 时，把同样四个字段放在 Host 上发送，
见 [Host](#host)。

| 字段 | 是什么 |
|------|--------|
| `socks_enabled` | 这台 Host 是否带代理。不发就是关闭 |
| `socks_port` | 在Tunnel Manager 服务器打开的端口，1 到 65535。代理开启时必填 |
| `socks_bind_scope` | 开在Tunnel Manager 服务器的哪些地址上：`wildcard`（`0.0.0.0` 和 `::`）或 `loopback`（`127.0.0.1` 和 `::1`）。注册 Host 时不给就是 `loopback`。没有范围就保存下来的 Host，代理关闭期间是 `loopback`（见下文） |
| `socks_allowed_sources` | 客户端可以从哪些地址连进来。留空则接受所有地址 |

**默认是 `loopback`，而且代理不要求密码。** 从 v3.13.6 起，不带 `socks_bind_scope` 注册的
Host，以及在 Hosts 页面添加的 Host，代理只开在Tunnel Manager 服务器上；从没写范围的文件导入的 Host
也一样，见[导出与导入](#导出与导入)。在那之前保存的 Host 范围是空的，它的意思取决于代理是否在运行，
也就是是否带着端口开启：

- **没有运行的代理是 `loopback`。** 启动时给每台这样的 Host 保存 `loopback`，并以 info 记录
  `database.socks_scope_narrowed`；Hosts 页面预先选中 `loopback`；不带 `socks_bind_scope` 开启它的
  `PUT /api/host/:id` 也开在 `loopback` 上。以前的版本开启这样的代理时会开在通配范围上。
- **正在运行的代理留在通配范围上。** 它一直在那里运行，这样升级不会切断正在使用它的机器。启动时
  不改这一行，在选定范围之前，每次启动都以警告记录 `database.socks_scope_left_open`。范围可以在
  Hosts 页面选，也可以在 `PUT /api/host/:id` 里发送 `socks_bind_scope`。关闭后按 `loopback` 保存。

代理
通常是给别的机器上的浏览器用的，这就要选 `wildcard`，而这样一来，任何能连到Tunnel Manager 服务器 `socks_port` 的人
都能进入 Host 那边的网络。开在通配范围上的代理，**请填上允许的来源地址**。Chrome 和 Firefox 都没有
地方给 SOCKS5 代理填密码，所以代理靠客户端的来源地址来限制，而不是靠登录；端口前面的防火墙是
另一半。

`socks_allowed_sources` 收 IPv4 和 IPv6 地址以及 CIDR，用逗号或空格分隔，例如
`203.0.113.0/24, 198.51.100.7`。单个地址只代表它自己。写成 IPv6 形式的 IPv4 地址
`::ffff:192.0.2.1` 和 `192.0.2.1` 是同一个。读不懂的值，或者带 zone 的地址（如 `%eth0`），会被
`400` 拒绝，什么都不保存。

**来自列表之外地址的客户端会被立刻关掉**，一个字节都不读，也不回任何 SOCKS 应答。这类拒绝每个
代理每分钟最多记一次 `tunnel.socks_source_refused`，并带上距上一条以来拒绝的次数，所以端口被
扫描时日志也不会被淹没。

代理支持的是不带认证的 SOCKS5 `CONNECT`，目标可以是 IPv4 地址、IPv6 地址或主机名。

| 客户端请求的是 | 得到的是 |
|----------------|----------|
| `CONNECT` | 连接；Host 连不上时是 SOCKS 失败应答 |
| `BIND`、`UDP ASSOCIATE` | “不支持的命令”应答 |
| 用户名和密码，且不接受无认证方式 | 没有可接受方式的应答，随后关闭连接 |
| SOCKS4 或 SOCKS4a | 不回应答，直接关闭连接 |

Host 连不上的目标，会按 SSH 服务器给出的内容回一个 SOCKS 失败应答：连接被拒、网络或主机不可达、
SSH 服务器不允许，其他情况则是一般性失败。从 Host 发起的连接给 10 秒，客户端发来请求也给 10 秒。
这些失败是用浏览器时常有的事，所以只在 `debug` 级别记录。

**`socks_port` 在Tunnel Manager 服务器上唯一。** 开启代理或把它换到别的端口时，如果那个端口是另一台 Host 的代理
打开的、任何一台 Host 的本地转发打开的、本服务器保存下来要监听的（`api_port`），或者现在正在监听
的，就用 `409` 拒绝。开着的代理即使 Host 停用也占着那个端口，因为启用 Host 的那一刻它就会打开。
反过来也一样：本地转发和新的 `api_port` 都不能用代理占着的端口，见[本地转发](#本地转发)。1024
以下的端口适用[以非 root 用户运行](#以非-root-用户运行)里的规则。

**代理在它的 Host 启用**、且代理连同端口一起开启时运行。它用自己的一条 SSH 连接，和同一台 Host
的隧道、本地转发分开，繁忙时像本地转发一样多开几条，见[本地转发](#本地转发)。它由调谐循环像对待本地转发一样启动、重建和停止。代理的端口、范围、允许的
来源地址，或者 Host 的地址、登录凭据、信任的主机密钥变了，就停掉再启动，经过它的连接也随之断开。

**`socks_port` 在连接 Host 之前打开，两次尝试之间是关着的**，和 `local_port` 一样：端口被占着时
这次尝试不登录 Host 就失败，建立连接时连进来的客户端会等着，尝试失败则被断开，尝试失败或连接断开时就关掉，
在监控间隔之后重连，连续失败时和本地转发一样等得更久。登录被拒和主机密钥被拒时，会停下来直到构建它的东西有了变化，见
[主机密钥的批准](#主机密钥的批准)。

状态放在 Host 的 `socks_status` 里，旁边是 `socks_last_error` 和代理持有的 SSH 连接数
`socks_connections`。Hosts 页面在 **SOCKS5 代理** 一栏
里用端口加状态标记显示它。没有代理的 Host 那一栏是 `-`，出错时错误显示在该行下面的一行。

| `socks_status` | 含义 |
|----------------|------|
| `off` | 代理没有开启，什么都不打开 |
| `disabled` | 代理开启了，但 Host 已停用，什么都不打开 |
| `stopped` | Host 已启用，但没有在运行的代理：调谐循环还没轮到它，或者启动失败了，失败的话日志里有 |
| `starting`、`connected`、`reconnecting`、`error`、`host_key_unapproved`、`host_key_mismatch`、`jump_host_disabled` | 运行中的代理报告的值，含义和本地转发相同，见[本地转发](#本地转发) |

`connected` 表示 SSH 连接存在、`socks_port` 已打开，不表示某个网站有应答。状态保存在内存里，
`GET /api/status` 里没有，状态页也不统计。Host 上的 SSH 服务器和本地转发一样，必须允许这个方向
的转发。

**要用它，就让浏览器指向Tunnel Manager 服务器。** 以代理在 `192.0.2.20:1080` 为例：

- Firefox（以英文界面为准）：**Settings**、**Network Settings**、**Manual proxy configuration**。
  在 **SOCKS Host** 和 **Port** 填 `192.0.2.20` 和 `1080`，选 **SOCKS v5**，并勾上
  **Proxy DNS when using SOCKS v5**，这样主机名由 Host 解析，而不是由浏览器所在的机器解析。
- Chrome：在命令行上带着代理启动。

  ```bash
  google-chrome --proxy-server="socks5://192.0.2.20:1080"
  ```

  Chrome 不会把 `127.0.0.1` 这样的回环地址发给代理。要访问 Host 在它自己的回环地址上提供的
  页面，再加上 `--proxy-bypass-list="<-loopback>"`。

**导出的文件里带着每台 Host 的代理**，就是那台 Host 上的上述四个字段。代理出现之前写出的文件，
导入的 Host 没有代理，见[导出与导入](#导出与导入)。

### 跳板路线

**一台 Host 可以经由其他 Host 连接。** 它的跳板路线是去往它时要用的跳板机按顺序排成的列表，
和 `ssh -J` 接收的一样。第一台由Tunnel Manager 服务器直接连接，之后的每一台都通过前一台的通道连接，所以通往
终点 Host 的 SSH 连接，是在通往每一台跳板机的连接里面走的。跳板机上不会打开端口：
它只是把 SSH 连接传过去，看不到里面的内容。没有路线的 Host 直接连接，和有路线之前的所有 Host
一样。

```mermaid
flowchart LR
    subgraph here [Tunnel Manager 服务器]
        tm[tunnel-manager]
    end
    hop1[第 1 站<br/>已注册的 Host]
    hop2[第 2 站<br/>已注册的 Host]
    target[拥有这条路线的 Host]

    tm ==>|"1. SSH，直接连接"| hop1
    hop1 ==>|"2. SSH，经第 1 站的通道"| hop2
    hop2 ==>|"3. SSH，经第 2 站的通道"| target
```

**这台 Host 运行的东西全都走这条路线**：它的隧道、本地转发和 SOCKS5 代理。没有路线时它们各自
打开自己的 SSH 连接，有路线时也各自从头到尾打开整条路线。

**只使用路线上写下的跳板机，并按写下的顺序使用。** 跳板机自己的路线不会被沿用：如果路线上
第一台 Host 本身要经由另一台才能到达，那一台也得写进这条路线。面板可以把某台 Host 平时的路线
放到它前面，这是一次性的复制，之后那台 Host 的路线再改，这条路线也不会变。

**路线上的每台 Host 都是已注册的 Host**，各自用自己的用户和凭据登录，并用自己信任的主机密钥
检查。跳板机出示的密钥如果没人批准过，它等在**那台 Host** 上，而不是终点的 Host 上，也要在
那台 Host 上批准，见[主机密钥的批准](#主机密钥的批准)。一条路线**最多经过 8 台 Host**，因为每台
不应答的 Host 都要各自等完连接超时。路线不能写拥有它的 Host 自己，也不能把同一台 Host 写两次。

**改动跳板机，经过它的东西都会重新连接。** 它的地址、端口、用户、凭据、信任的密钥以及是否
启用，都是这条路线上每一条连接的构成材料，所以其中任何一项改动，路线经过它的每台 Host 的隧道、
本地转发和代理都会停下再重新启动。

**已停用的 Host 也可以放进路线，路线会保留，但在它停用期间，这条路线上什么都不连接**：停用一台
Host 就是说谁也不要连它，而把它当跳板机也是在连它。在这期间，走这条路线的东西会显示
`jump_host_disabled`，并计为错误，见[读懂隧道状态](#读懂隧道状态)；启用那台 Host 就会恢复。
**在别的 Host 的路线上的 Host 不能删除**：删除会被 `409` 拒绝，并指出把它当跳板机的那些 Host。

**在路线上停下的连接会说明停在哪里。** `jump_seq` 是站号，直接连接的 Host 记为 1；
`jump_host_id` 是那一站的 Host；`jump_reason` 是原因。它们出现在状态行和 Host 的本地转发上，
SOCKS5 代理则以 `socks_jump_seq`、`socks_jump_host_id` 和 `socks_jump_reason` 出现在 Host 上。
没有在路线上停下的连接，也就是已建立的连接，或者在终点 Host 上失败的连接，是 `0`、`0` 和 `""`。

| `jump_reason` | 是什么让它停下 |
|---------------|----------------|
| `disabled` | 那一站的 Host 已停用，什么都没有连接 |
| `dial` | 没连到那一站的 Host，或它没在限定时间内完成握手，或它不肯打开通往下一站的通道，比如 `AllowTcpForwarding` 为 `no` 的服务器 |
| `auth` | 那一站的 Host 拒绝了登录 |
| `host_key` | 那一站的 Host 出示的密钥不是它受信任的那把，或者它还没有受信任的密钥 |
| `route` | 路线存得不对：写了不存在的 Host、Host 自己、同一台 Host 两次，或超过 8 台。问题在整条路线的长度时，`jump_seq` 和 `jump_host_id` 为 0 |

界面会在行下面的一行里，按原因写出该做什么，以及在哪台 Host 上做。

**在 Hosts 页面上，路线在表单里和行里设置。** 添加和编辑表单在 SSH 端口和用户下面有
**跳板路线** 一栏，带有 **设置路线**、**修改路线** 和 **清除路线**；正在添加的 Host 的路线在
添加 Host 时一起保存。列表在端口后面有 **跳板路线** 一列，显示 **无**、站数，或者在跳板机
已停用或有密钥在等待时显示带 `!` 的站数，点它会打开同一个面板。面板里有带搜索的可作跳板机的 Host 列表，
以及从Tunnel Manager 服务器到这台 Host 的路线。点一台 Host 再点 **加入路线**，它会放在终点 Host 的正前方；要放到
别的位置，就点路线连线上的 **+ 放在这里**；在桌面上也可以拖过去。↑、↓ 和 ✕ 用来移动和拿掉一站。
列表里没有的 Host，先在 Hosts 页面上添加，**去添加 Host** 会带你过去。

在 API 里，路线就是 Host 上的 `jump_host_ids`，见 [Host](#host)。

## 安装与运行

**tunnel-manager 就是一个文件。** 到发布页面下载对应平台的可执行文件，加上执行权限再启动。数据库
文件、账号和它需要的其他东西，都在第一次启动时创建。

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

发布版本在可执行文件旁边带一个 `SHA256SUMS` 文件，写着每个文件应该是什么。加入这个文件之前做的
发布版本没有它，那时下载下来的文件就没有可以核对的东西。第一次启动之前先核对：中途断掉的下载、
被中间人换掉的文件，看上去也都是可执行文件。
`grep tunnel-manager-linux-amd64 SHA256SUMS | sha256sum -c -` 会回答文件名和 `OK`；macOS 上用
`shasum -a 256 -c -` 代替 `sha256sum -c -`。加 `grep` 是因为文件里列着所有平台，而下载的只是
其中一个；里面的名字不带目录，所以文件放在哪里都能核对。

旁边的 `SHA256SUMS.sig` 说明 `SHA256SUMS` 就是公布的那一份。校验和与可执行文件来自同一个地方，
能换掉可执行文件的人也能换掉描述它的那一行；签名只有用发布私钥才做得出来，而这把私钥不放在发布
版本所在的任何地方。它是对整个 `SHA256SUMS` 做的 ed25519 签名，原样 64 字节，核对用的公钥是：

```text
-----BEGIN PUBLIC KEY-----
MCowBQYDK2VwAyEA57QsNFJidOS2ncMcnBU4nAiWvuw+M1+M9UKsIjdsvLw=
-----END PUBLIC KEY-----
```

把它存成 `tunnel-manager.pub` 后，
`openssl pkeyutl -verify -pubin -inkey tunnel-manager.pub -rawin -in SHA256SUMS -sigfile SHA256SUMS.sig`
会回答 `Signature Verified Successfully`。先核对签名，再核对校验和：从没人担保的文件里读出来的
校验和，只能说明那个文件和下载的文件彼此一致。

`SHA256SUMS` 的第一行用注释写出发布版本的版本号，形如 `# tunnel-manager v5.0.1`，`sha256sum -c`
和 `shasum -c` 会跳过这一行。其余各行只写文件名、不写版本，只签它们的话，把旧的发布版本换个更新的
标签重新上传，签名照样对得上，所以加了这一行。这一行也在签名覆盖的范围内，所以它是发布密钥担保的
版本，必须和发布版本上传时用的标签一致。v5.0.0 及以前的发布版本没有这一行。

命令行参数就这几个：

| 参数 | 做什么 |
|------|--------|
| `-db <path>` | 数据库文件。设置、注册的 Host 和账号都在里面，文件不存在就创建，上层目录也一并创建。含有 `?` 的路径会被拒绝，因为 SQLite 会把它后面的内容当作选项，打开另一个文件 |
| `-install` | 把这个程序装成操作系统的服务然后退出：把可执行文件放到位，建出数据目录，把服务注册成随开机启动、退出后自己回来。需要 root，Windows 上需要管理员。见[作为服务安装](#作为服务安装) |
| `-uninstall` | 停掉服务，删掉它的注册，删掉装上去的可执行文件然后退出。数据保留。见[卸载这套安装](#卸载这套安装) |
| `-bin` | `-install` 把可执行文件放到哪里，以及注册已经没有了的机器上 `-uninstall` 到哪里去找可执行文件。不给的话就是这个平台放管理员所装程序的地方。它和 `-install` 或 `-uninstall` 一起用 |
| `-purge` | 和 `-uninstall` 一起用时，连数据目录一起删掉。它删掉的东西拿不回来 |
| `-y` | 对 `-uninstall` 在删除之前提出的问题回答“是”。将要删除的清单仍会打印出来。标准输入不是终端时，例如从脚本里运行，没有人可以回答，不带这个参数就会被拒绝 |
| `-reset-settings` | 把每一项设置都还原成默认值，打印改了什么然后退出。注册的 Host、服务端口、账号和证书都原样留着。见[服务起不来的时候](#服务起不来的时候) |
| `-trust-proxy-headers` | 信任这台服务器前面那个东西加的 `X-Forwarded-Proto` 和 `X-Forwarded-For` 头。`X-Forwarded-Proto` 让明文到达本进程的连接上的会话 cookie 也标上 `Secure`，`X-Forwarded-For` 最右边的一项就是登录限制计数所按的地址，也是日志里写的地址。不给就是关的，这时地址就是连接的地址。见[放在反向代理后面](#放在反向代理后面) |
| `-version` | 打印版本号后退出 |
| `-help` | 打印参数后退出 |

开关类参数的值要用等号连着写：是 `-purge=false`，不是 `-purge false`。参数之后还有多余内容的命令行，比如这个 `false`，或者漏了短横线的 `install`，会被拒绝，什么都不做，以退出码 2 结束。

### 文件放在哪里

**tunnel-manager 的东西都在一个目录里。** `-db` 指定数据库文件，其他文件都位于这个文件所在的目录。

```text
<数据库文件所在的目录>/
    tunnel-manager.db          设置、Host、服务端口、账号
    tunnel-manager.db-wal      SQLite 在旁边留的预写日志
    tunnel-manager.db-shm      SQLite 在旁边留的共享内存文件
    initial-password           第一次启动时写出，初始化完成后删除
    install.lock               -install 或卸载运行期间持有，结束时删除
    update-install.problem     服务启动的上一次更新失败的原因，下一次安装开始时删除
    update-check.last          上次查看新发布的时间和查到的结果，每次查看时写入
    keys/tunnel-manager.key    用来加密 SSH 密码的密钥
    logs/tunnel-manager.log    日志文件，轮转后的文件也在旁边
```

密钥文件和日志文件是**设置**，不是命令行参数：它们在 Settings 页面上，默认值是
`keys/tunnel-manager.key` 和 `logs/tunnel-manager.log`。**两者都是相对数据库文件所在的目录
来解析的，不是相对当前工作目录。** 工作目录每次都不一样，相对它解析的默认值会让密钥在每台
主机上落在不同的位置。

**两者都必须留在那个目录底下。** 它们收的是相对路径，`logs/a/b/x.log` 或 `x.log` 就是能写的
全部；绝对路径和用 `..` 爬出去的路径，在保存的时候就被拒绝。日志文件由进程创建并往后追加，
Logs 页面又把它的末尾读回来，所以一个能离开那个目录的路径，会让这项设置变成让本进程往机器上
任何一个文件里写、并读取它能打开的任何一个文件的通道。

**密钥文件也不能经由符号链接离开。** 保存时会把正在用的密钥写到密钥文件最终指向的位置，所以路径上
直到最后一个名字的每个链接都会一路跟到最终指向的位置，多级链接、链接目标里的 `..` 和路径深处被
链接的目录也一样；最终位置不在数据库文件所在的目录底下时，保存或导入时会以 `reason_code`
`settings.reason.path_links_out` 拒绝。路径本身里的 `..` 会像进程那样连同前一个名字一起去掉，所以
`keys/../evil/k.key` 就是 `evil/k.key`。那个目录本身也会跟到最终指向的位置，所以数据目录本身就是
链接的安装（比如把 `/var/lib/tunnel-manager` 链接到另一块磁盘）密钥文件照常可用，里面用这两个
路径中任何一个指回该目录的链接也算在里面。这项比较在 Windows 和 macOS 上忽略大小写；在其他系统上，
数据目录旁边只是大小写不同的目录算在外面。互相指向的链接环无法通过它打开任何东西，所以不按这条
规则拒绝。在这条规则出现之前经由这种链接保存的密钥文件，启动时保持原样，因为那里的密钥就是能打开
已存密码的密钥；但在移到里面之前，每次保存和导入都会被拒绝，移动可以在同一次保存里完成。日志文件
不受这条规则约束，链接到 `/var/log` 的 `logs` 目录照常接受。

**两者都不能指向 tunnel-manager 用来存放别的东西的文件：** 数据库文件，它的 `-wal`、`-shm` 和
`-journal`，`initial-password`，`install.lock`，`update-install.problem`，`update-check.last`，`logs/update-install.log`，或者两者中的另一个。比较时忽略大小写，并把 `./x` 和 `x` 当作同一个
文件；数据库文件指的是 `-db` 给的那个文件，不是默认值。日志器在读取密钥之前就打开了，所以指向密钥
文件的日志文件会写进密钥里，下次启动就会停在一个读不了的密钥上。

**用别的名字指向这些文件的路径也会被拒绝。** 路径上的符号链接会一路跟到它最终指向的名字，多级链接
和被链接的目录也一样，不管那个名字下现在有没有文件，所以指向还不存在的 `-journal` 或已被删除的
`-wal` 的链接，也和指向数据库文件的链接一样被拒绝。路径和那个文件都存在时，还会比较是不是同一个
文件，硬链接也就会被拒绝。链接回数据目录的 `logs` 目录同样会被拒绝。这条规则在保存或导入设置时和
启动时都适用，启动时会把违反它的已存路径按下文换回默认值。在 Windows 上，含有 `:` 的路径和名字以点
或空格结尾的路径也会被拒绝：Windows 会去掉名字末尾的点和空格，并把冒号当作文件的流的开头，所以
`tunnel-manager.db.`、`tunnel-manager.db ` 和 `tunnel-manager.db::$DATA` 打开的都是数据库文件。
在 Linux 和 macOS 上，它们是各自独立的名字，照常接受。在 Windows 上导入的文件里如果带着这样的
路径，会改存默认值，并在 `items` 里以 `import.reason.path_windows_name` 说明。

**密钥文件也不能是日志轮转当作轮转后文件的名字。** 轮转把轮转后的文件留在日志文件旁边，名字是日志
文件名去掉扩展名、一个连字符、时间和扩展名（例如 `logs/tunnel-manager-2026-12-19T01-02-03.000.log`），
压缩后再加上 `.gz`。日志器每次打开日志文件时，都会按 `logging_file_compress`、
`logging_file_max_backups` 和 `logging_file_max_age` 压缩这种名字的文件，或者因为太多、太旧把它删掉。
密钥文件放在那里，下次启动之后就没了，再下一次启动会新建一把密钥，然后停在已存的密码上。比较时忽略
大小写，链接到日志文件所在目录的目录、以及指向这种名字的链接密钥文件也一样算。不管保存或导入改的是
两个路径中的哪一个都会被拒绝，`reason_code` 是 `settings.reason.key_file_rotated_log`，日志文件在
`error_args.log` 里。日志文件旁边的其他名字（例如 `logs/tunnel-manager.key`）照常接受。

在还接受的时候把密钥文件存成 `logs/update-install.log` 或这种名字的安装，和上面那些文件不同，启动时
保持原样：前者只有不由 systemd 启动的安装才会清空，后者只按上面三个设置被处理，所以密钥还在那里时
它就是正在用的密钥，换回默认值会让启动新建一把密钥然后停下。在把密钥文件移走之前，每次保存都会被拒绝，可以在同一次保存里移走。

在还接受这种路径的时候存过一个的 Tunnel Manager 服务器，改用默认值启动，并说明它把什么换成了什么。日志文件指向
密钥文件时，被换回去的是日志文件：

```text
warn  a stored path setting names a place outside the directory the database file is in,
      a file this installation keeps something else in, or a name Windows opens as another file,
      which is no longer allowed, and was put back to its default
      {"setting": "logging.file.path", "from": "/var/log/tunnel-manager/x.log",
       "to": "logs/tunnel-manager.log"}
```

**放在数据库文件所在目录之外的密钥，从此不再读取。** 启动会在数据库旁边新建一把，用旧密钥封装的密码在
它下面打不开，[加密密钥](#加密密钥)里启动中止的正是这个。请把密钥文件移进那个目录，并在设置
里写它在那里的位置。

**进程启动时所在的那个目录里，什么都不会创建。**

只有日志是写成文件的，没有像别的东西那样写成数据库里的一行，这有三个原因。日志器必须在数据库
打开之前就先就位，因为打开数据库是最容易出问题的一步，总得有东西能说清它为什么失败。连接池里只有一条连接，
每写一行日志都要排在进程真正要执行的查询后面。而且数据库自己的语句也是通过这个日志器报出来的，
那样写一行日志就会变成一次写一行日志的查询。

不写 `-db` 的话，它由所在平台存放用户数据的位置推算出来。

| 怎么启动的 | `-db` | tunnel-manager 存放文件的目录 |
|------------|-------|----------------------|
| 不带参数，Windows | 没给 | `%AppData%\tunnel-manager\` |
| 不带参数，macOS | 没给 | `~/Library/Application Support/tunnel-manager/` |
| 不带参数，Linux | 没给 | `$XDG_CONFIG_HOME/tunnel-manager/`，这个变量没设时是 `~/.config/tunnel-manager/` |
| 随附的 systemd unit | `/var/lib/tunnel-manager/tunnel-manager.db` | `/var/lib/tunnel-manager/` |
| Docker Compose | `/data/tunnel-manager.db` | `/data/`，compose 文件把它绑到宿主机的 `./_data` |

`$XDG_CONFIG_HOME` 和 `$HOME` 都没有的机器上就没有这样的位置，启动时会明确报错，而不是自己编一个：

```text
Failed to work out where the database file goes: no default location for the database file
is available: neither $XDG_CONFIG_HOME nor $HOME are defined. Give -db an absolute path
```

启动时会把打开的数据库文件、密钥文件和日志文件的绝对路径都记进日志，所以日志里始终写着用的
是哪几个文件。

### 用 Docker Compose 运行

```bash
git clone https://github.com/jollaman999/tunnel-manager.git
cd tunnel-manager
docker compose up -d
```

镜像用 `-db /data/tunnel-manager.db` 启动这个可执行文件，compose 文件把 `/data` 绑到宿主机
的 `./_data`。容器被替换时，数据库、密钥和日志靠它保留下来。

Docker 会保存程序打到控制台的内容：日志文件里也有的日志，以及别处都不保留的每个请求一行。
为了不让它无限增长，compose 文件里的 `logging` 按日志文件默认的轮转大小，把它限制在 5 段、
每段 100 MB 以内。

容器里的程序以 uid `10888`、gid `10888` 运行，不是 root。每次启动时，在程序运行之前，镜像会把
`./_data` 以及其中还不归 `10888:10888` 所有的东西的属主改成这个 uid 和 gid。所以 docker 以 root
创建的目录，以及旧镜像留下的归 root 所有的文件，都不需要手动处理，之后在宿主机上它们归 `10888`
所有。见[以非 root 用户运行](#以非-root-用户运行)。

初始密码文件就写在那个目录里，所以从宿主机也读得到：

```bash
docker compose exec tunnel-manager cat /data/initial-password
```

### 作为 systemd 服务运行

[`-install`](#作为服务安装) 写出的 systemd unit 用绝对路径的 `-db` 启动这个可执行文件：

```ini
ExecStart=/usr/local/bin/tunnel-manager -db /var/lib/tunnel-manager/tunnel-manager.db
StateDirectory=tunnel-manager
```

`StateDirectory=tunnel-manager` 会建出 `/var/lib/tunnel-manager` 并交给 `User=` 里的账号，
数据库、密钥、日志和初始密码全都在里面。写出的 unit 里是 `User=root`，要改的话见
[以非 root 用户运行](#以非-root-用户运行)。

### 作为服务安装

**`-install` 把这个程序装成运行它的那台机器上的服务。** 它把可执行文件放到这个平台存放管理员
所装程序的地方，建出数据目录，向这个平台的服务管理器注册服务并启动它。此后服务随开机启动，
退出了也会自己再起来。

```bash
sudo ./tunnel-manager-linux-amd64 -install
```

在 Windows 上，这条命令要从用**以管理员身份运行**打开的 PowerShell 或命令提示符里执行。从别处
执行的话，安装会拒绝，什么都不碰：

```powershell
.\tunnel-manager-windows-amd64.exe -install
```

不指定路径时，东西放在哪里：

| | Linux | macOS | Windows |
|---|-------|-------|---------|
| 可执行文件 | `/usr/local/bin/tunnel-manager` | `/usr/local/bin/tunnel-manager` | `C:\Program Files\tunnel-manager\tunnel-manager.exe` |
| 数据目录 | `/var/lib/tunnel-manager` | `/Library/Application Support/tunnel-manager` | `C:\ProgramData\tunnel-manager` |
| 服务注册 | systemd unit `/usr/lib/systemd/system/tunnel-manager.service`，不论之前注册在哪里都写在这里。写入时用的是 `/lib/systemd/system`，在合并了 `/usr` 的系统上是同一个目录 | LaunchDaemon `/Library/LaunchDaemons/io.github.jollaman999.tunnel-manager.plist` | 服务控制管理器里的 `tunnel-manager` 服务 |
| 运行用的账号 | `root` | `root` | `LocalSystem` |
| 退出后再起来 | `Restart=always`，5 秒后 | `KeepAlive`，以 0 退出时不再起来 | 5 秒后重启：崩溃时，以及以非 0 退出码停止时 |

`-bin` 把可执行文件放到别处，`-db` 把数据库放到别处。这里给的数据库路径会原样进到服务注册里。
以后在它上面再次 `-install` 时，也要给出同样的两个路径。在 Linux 和 macOS 上，卸载会询问正在运行的
服务打开的是哪个数据库，所以对已停止的服务执行 `-uninstall -purge` 时，要用 `-db` 给出路径。指定路径安装的例子：

```bash
sudo ./tunnel-manager-linux-amd64 -install -bin /opt/tunnel-manager/tunnel-manager \
  -db /opt/tunnel-manager/tunnel-manager.db
```

从更新标签页开始的更新也会把发布放到注册所启动的可执行文件的位置上，所以可执行文件仍留在这里给的
`-bin` 位置（见[安装](#安装)）。

**这两个路径里不能有服务管理器不按字面读取的字符。** 在 Linux 上，含有空格、引号、反斜杠、
换行或制表符之类的控制字符、`%`、`$` 的路径都不接受：unit 会把命令行拆成单词，换行会在 unit 里
另起一行，systemd 会把 `%h` 之类当作说明符、把 `${PATH}` 之类当作环境变量，换成它们的值。
在 Windows 上，含有 `%` 的路径不接受，因为服务控制管理器会把它当作 `%ProgramData%` 这类环境变量
的开头。在 macOS 上，含有控制字符的路径不接受，因为其中大部分 LaunchDaemon 的 plist 根本存不下；
空格、引号、`%`、`$` 在那里没有问题，因为 plist 把每个路径作为一个转义过的字符串保存。在 Linux 和
macOS 上，不是有效 UTF-8 的路径也不接受；在 Windows 上，无法转成保存服务命令行的 UTF-16 的路径也不
接受，因为它们都无法按原样保存这样的路径。在这三个平台上，给 `-db` 的路径都不能含有 `?`，因为 SQLite 会把它
当作选项的开头，服务就无法用这个路径启动。这样的路径在下载、复制或注册任何东西之前就会被拒绝。

**在 Linux 和 macOS 上，放可执行文件的目录及其上面的每一级目录都必须只有 root 能写。** 服务以 root
身份运行这个可执行文件，能写其中任何一个目录的人都能把自己的文件放到它的位置上，root 会在服务下次启动时
运行它。所以从 `/` 到放可执行文件的目录，每一级都必须归 root 所有，而且其他用户不能写。属组只有在是
gid 0（Linux 的 `root`、macOS 的 `wheel`）时才可以写，因为在刚装好的系统里这个组里只有 root；`staff`
这样的其他属组能写就会被拒绝。在 Linux 上还会看目录的访问 ACL：ACL 里点名的用户或组如果经过 mask 后能写，
就必须是 uid 0 或 gid 0；目录的属组按 ACL 里它自己的那一项判断，因为有 ACL 时 `ls -l` 的属组位显示的是 mask。
给 `root:root` `755` 的目录加上 `setfacl -m u:1000:rwx` 后，`ls -l` 显示为 `775`，但会被拒绝。macOS 的
ACL（`chmod +a`）不检查。像 `/tmp` 这样带粘滞位的目录可以人人都能写，因为在那里除了所有者和 root 谁都不能给文件改名。
路上的符号链接（比如 macOS 的 `/var`）会跟过去检查，链接本身也必须归 root 所有。还不存在的目录由安装以
root 身份创建。其他情况都会在停止、复制或注册任何东西之前被拒绝，并写明是哪个目录、归谁所有、谁能写。
从更新页面启动的更新也会同样被拒绝，并在那个页面上说明原因。在 Homebrew 占有 `/usr/local/bin` 的 Intel
Mac 上，或者像 Debian 的 `root:staff` `2775` 这样 gid 0 以外的属组能写这个目录的系统上，默认路径会被拒绝；
像 Ubuntu 那样是 `root:root` `775` 则可以。用 `-bin` 指定一个只有 root 能写的目录，或者把这个目录改成归
root 所有，去掉其他用户的写权限，属组不是 gid 0 时也去掉属组的写权限，ACL 里点名的用户或组不是 uid 0、gid 0
时也去掉那一项的写权限（可以用 `setfacl -x` 删掉那一项）。Windows 不做这项检查。

**在 Windows 上，已经存在的安装文件必须归服务信任的账号所有。** 信任的是 SYSTEM、Administrators、
TrustedInstaller，以及运行这个进程的账号。检查的是数据目录、数据库文件和 SQLite
放在它旁边的 `-wal`、`-shm` 文件、密钥目录和密钥文件、日志目录和日志文件。`C:\ProgramData` 默认允许
所有用户在里面建目录，所以普通用户可以在安装之前建好 `C:\ProgramData\tunnel-manager`，在里面放上
自己的密钥和数据库。文件的所有者随时可以改谁能读它，所以本程序给文件加的收窄 ACL 挡不住所有者；
别的账号写的密钥或数据库，内容是那个账号知道或定下的。所以这样的路径不会把所有权拿过来接着用，而是
拒绝：`-install` 在停止、复制或注册任何东西之前拒绝，服务在读密钥或打开数据库之前中止启动。消息里写明
路径、它的所有者和运行进程的账号。被拒绝的是日志文件时，消息只出现在控制台上。`-install` 在默认位置
检查密钥和日志；保存的设置指向别处的密钥或日志，在服务启动时检查。只检查这些路径，不检查
`C:\ProgramData` 这类上层目录。还不存在的路径由本程序创建，归它自己。如果不是你信任的人建的，删掉后
重新安装。如果确实是这套安装自己的（比如用普通账号手动启动程序时建出来的），在用**以管理员身份运行**
打开的 PowerShell 里把所有者改成 Administrators：

```powershell
icacls "C:\ProgramData\tunnel-manager" /setowner Administrators /T
```

其他语言的 Windows 里组名是翻译过的，用在任何语言下都通用的 `*S-1-5-32-544` 指定：
`/setowner *S-1-5-32-544`。

**装上去的是最新的发布版本，不一定是刚才运行的那个文件。** `-install` 从 GitHub 读取最新的
发布版本，下载对应这个平台和架构的文件。它先用程序里带的发布公钥核对 `SHA256SUMS.sig`，也就是
这个发布版本的 `SHA256SUMS` 的签名，再读出 `SHA256SUMS` 第一行写的版本（见[安装与运行](#安装与运行)），
之后才从 `SHA256SUMS` 里读出这个文件对应的那一行，拿来和下载下来的文件核对。签名对不上、版本行写的
版本和发布版本的标签不同、或版本行不是开头那一行 `# tunnel-manager vX.Y.Z`，连文件都不下载，安装到
此为止；校验和对不上，就不放文件，安装到此为止。其余情况 - 读不到发布版本、发布版本比当前运行的
版本旧或标签读不成版本号、发布版本里没有这个平台的文件、发布版本里没有 `SHA256SUMS` 或
`SHA256SUMS.sig`（开始给校验和签名之前做的发布版本就是这样）、`SHA256SUMS` 里没有版本行（v5.0.0
及以前的发布版本就是这样）、下载失败 - 都改装当前运行的这个文件，并把原因一起打印出来。和当前运行的版本
相同的发布版本照样安装，所以这个版本的可执行文件坏了也能重新放好。从更新页面或由设置启动的安装不这样做：它要么装上发布版本，
要么什么都不装（见[安装](#安装)）。装上的是哪一个，报告里写着：

```text
tunnel-manager install
  executable    /usr/local/bin/tunnel-manager
  taken from    the v3.5.1 release, signature and checksum verified
  md5 before    no file was there
  md5 after     0b7f4b1c9d2e5a6f8c3d1e4b7a9f2c5d
  data          /var/lib/tunnel-manager
  database      /var/lib/tunnel-manager/tunnel-manager.db
  service       /usr/lib/systemd/system/tunnel-manager.service
  registration  new, nothing was registered before
  state         started
```

`make` 构建出的开发用构建（见[从源码构建](#从源码构建)）不校验签名：不管有没有 `SHA256SUMS.sig`，
都只凭校验和安装发布版本，报告里写的是 `checksum verified, signature not checked (a development
build)`。校验和对不上，照样到此为止；版本行也照样读出来，和标签、当前运行的版本比较。

在已经装过一遍的机器上，`-install` 做什么取决于注册里存的路径：

| 注册 | `-install` 做什么 |
|------|-------------------|
| 没有注册过的服务 | 注册服务并启动它 |
| 可执行文件和数据库都是同一个路径 | 停掉服务，覆盖可执行文件，重新注册并启动。覆盖前和覆盖后的 md5 都在报告里 |
| 可执行文件或数据库是别的路径 | 拒绝，把两边的路径都说出来，什么都不碰。先执行 `-uninstall` |

**会把旧的一套留在原地的安装，宁可拒绝也不做。** 注册在别的路径上的那套安装，有这次安装不会
去碰的可执行文件和数据库。新的注册会指向别的文件，旧的那些则留在磁盘上，机器上没有任何东西
指着它们，之后任何一次卸载都找不到。

**同一套安装一次只运行一个安装。** 安装从下载之前直到结束，都在数据目录里持有写着自己进程号的
`install.lock`。在此期间，对同一套安装的第二个 `-install`，无论是在终端里输入的还是从更新页面启动
的，都会被拒绝，什么都不碰。所写进程已经不在运行的锁，也就是被强行结束的安装、或安装途中断电的
机器留下的锁，会被接管。`-uninstall` 运行期间也持有同一把锁，设置页面上的卸载则从密码打开账号的
那一刻起持有到它的进程结束，所以卸载进行时，拒绝可能指向服务的进程。如果拒绝指向的进程既不是安装，也不是卸载，
请删除拒绝中写明的那个文件。

### 卸载这套安装

`-uninstall` 停掉服务，删掉注册，并删掉那份注册所启动的可执行文件。

```bash
sudo tunnel-manager -uninstall
```

**数据保留**，报告里会说留在了哪里：

```text
tunnel-manager uninstall
  taken from    the registration of this system
  executable    /usr/local/bin/tunnel-manager, removed
  data          /var/lib/tunnel-manager, left in place
  database      /var/lib/tunnel-manager/tunnel-manager.db
  service       /usr/lib/systemd/system/tunnel-manager.service, removed
  state         stopped and taken out of the service manager
```

**命令行上不用写路径。** 这个程序不在任何地方留状态文件：注册本身就存着可执行文件的路径和
`-db` 的路径，卸载读的就是这份注册。

| 平台 | 卸载从哪里读出路径 |
|------|--------------------|
| Linux | `systemctl show tunnel-manager -p FragmentPath -p ExecStart` |
| macOS | `/Library/LaunchDaemons/io.github.jollaman999.tunnel-manager.plist` 里的 `ProgramArguments` |
| Windows | 服务控制管理器为 `tunnel-manager` 服务保存的 `BinaryPathName` |

**没有注册的机器上什么都不删。** 说明哪些东西属于这套安装的只有注册，所以在注册已经没有了的
机器上，要用 `-bin` 和 `-db` 指出剩下的东西：

```bash
sudo tunnel-manager -uninstall -bin /usr/local/bin/tunnel-manager \
  -db /var/lib/tunnel-manager/tunnel-manager.db
```

这两个参数只补注册没有说明的部分；注册里有路径的话，以注册为准。反过来听参数的卸载，会删掉
机器上没有任何东西认领的路径，却把注册着的那个留下来。

**安装进行时 `-uninstall` 也不运行。** 卸载在得到肯定的回答之后、停止任何东西之前，拿下数据目录里的
`install.lock`，也就是安装持有的那把锁（见[作为服务安装](#作为服务安装)），并一直持有到结束。同一套安装的
安装正持有它时，卸载会被拒绝，指出持有它的进程，什么都不碰。因为别的原因拿不到这把锁时，会在控制台上
写明，并在没有锁的情况下继续卸载，因为安装同样拿不到这把锁。

`-purge` 连数据目录一起删掉。

```bash
sudo tunnel-manager -uninstall -purge
```

> **`-purge` 删掉的东西拿不回来。** 数据库、里面的每一个 Host 和每一份凭据，连同加密所存密码
> 的密钥，都跟着这个目录一起没了。没有那个密钥文件的数据库备份也不顶用：里面的密码依然读不
> 出来。`-purge` 在删之前会先在屏幕上打出要删的是哪个目录。

`-purge` 交给递归删除的那个目录，是从手打的 `-db`，或者从这个程序未必写过的注册里读出来的
`-db` 推算出来的。所以只要不是某一套安装的数据目录，就拒绝：

| `-purge` 拒绝的 | 为什么 |
|-----------------|--------|
| 不含指定数据库文件的目录 | 那个目录根本就不是这套安装的目录 |
| 不是绝对路径的路径 | 它指哪里取决于命令是在哪里执行的 |
| 文件系统的根，以及直接位于根下面的目录 | `/`、`/var`、`/opt`、`C:\ProgramData` 装着的东西远不止这套安装 |
| `/var/lib`、`/var/log`、`/var/tmp`、`/var/cache`、`/usr/bin`、`/usr/lib`、`/usr/local`、`/usr/share`、`/etc/systemd`、`/Library/Application Support`、`/Library/LaunchDaemons`、`C:\Windows\System32`、`C:\Program Files\Common Files` | 每一个装的都不止一套安装 |
| 家目录，也就是直接位于 `/home` 或 `/Users` 下面的目录 | 某人把数据库文件放在了自己家目录里，不构成删光他全部东西的理由 |

**在 Windows 上删不掉正在运行的可执行文件。** Windows 在进程运行期间一直占着它的映像，而
`-uninstall` 通常就是用装上去的那个可执行文件执行的。这时会把这个文件交给下一次开机去删，
报告里写的也不是 `removed`，而是 `removed at the next reboot of this machine`。

**`-install` 会撤回这些删除预约。** `-install` 把文件放到下次启动时要删除的路径上，那次启动就会把
新文件删掉，服务随后会以 "The system cannot find the file specified" 启动失败。所以 `-install`
在放好可执行文件之后，会从 Windows 存放预约的 `PendingFileRenameOperations` 里去掉可执行文件、
数据目录及其下内容的删除预约，并写进报告：

```text
  at reboot     no longer deleted, which an earlier uninstall had set: C:\Program Files\tunnel-manager\tunnel-manager.exe
```

其他程序放在那里的条目保持原样。撤回不了删除预约时，安装会失败，而不是留下一个从下次启动起就
起不来的服务。

**服务的安装、重启、停止和卸载在三个系统上都实际跑过。** Windows 用的是 Windows Server 2025，
macOS 用的是 Intel 上的 macOS 15 和 Apple Silicon 上的 macOS 26。

### 从源码构建

```bash
git clone https://github.com/jollaman999/tunnel-manager.git
cd tunnel-manager
make
./tunnel-manager
```

`make` 用 `CGO_ENABLED=0` 构建可执行文件，构建出来的是开发用构建：`make`、`make build`、
`make run` 都带 `-tags dev` 构建。**开发用构建不校验发布的签名。** 为了没有发布密钥也能改动更新流程，
它只凭校验和安装更新，并在启动时的日志和更新标签页的版本下方写明这一点。它不是用来部署的构建。
实际使用的机器上跑的应当是 `make release` 或发布页面上的可执行文件，或者容器镜像；它们构建时不带
这个标签，会校验签名。

`make release` 给上面表里的每个平台各构建一个，写出
它们的 `SHA256SUMS`，再对它签名写出 `SHA256SUMS.sig`。`SHA256SUMS` 的第一行是
`# tunnel-manager v` 加上 `main.go` 里的版本，也就是可执行文件自己报的版本；发布版本必须正好用这个
标签上传，版本行写的是别的版本的发布版本，安装会拒绝。签名要用 `RELEASE_SIGNING_KEY` 指向的发布私钥
（PKCS#8 PEM 格式的 ed25519 密钥）。这个文件不在，或者提交上已经有 `v` 标签而其中没有一个是这个
版本的标签，`make release` 在构建任何东西之前就停下；不是程序用来核对发布版本的那把密钥，它不会拿来
签名，不是 `v` 加三个数字的标签、版本行不是这个标签的校验和，它也不签。

## HTTPS 与证书

**API 和界面都通过 HTTPS 提供，使用Tunnel Manager 服务器自签的证书。** 在浏览器里打开
`https://<地址>:<端口>/`。证书在第一次启动时生成，存进数据库文件，所以事前什么都不用准备，
也没有文件要往哪里放。

**端口还是那一个。** 发到这个端口的明文请求，会收到一个 `307`，重定向到同一地址的 `https`
版本，所以还写着 `http://` 的书签或脚本仍然到达它本来的目标。`307` 保留方法和请求体，
`301` 和 `302` 则会把它们变成 `GET`。明文请求的请求体从来不会被读取：它原样留在链路上，
客户端会通过 TLS 重发一次。防火墙上也不用为此多开端口。

| 自己生成的证书 | |
|----------------|--|
| 什么时候生成 | 第一次启动时；已保存的那张无法读取或者过期了，再生成一次 |
| 密钥 | P-256 曲线上的 ECDSA |
| 有效期 | 5 年 |
| 签给谁 | `localhost`、`127.0.0.1`、`::1`、Tunnel Manager 服务器主机名，以及各网卡上的地址 |
| 存在哪 | 数据库文件里，挨着设置。私钥用加密 SSH 密码的那把密钥加密，所以只拿到数据库文件也无法使用它 |
| 谁签的 | 它自己 |

启动时会把指纹写进日志，连同证书覆盖的名字和到期的日子。

### 浏览器的警告

**没有机构为这张证书签名，所以浏览器会警告，脚本会拒绝。** 没有机构签发的证书就长这样，也没有
哪个设置能让这个警告自己消失。

核对这个警告值得用的是指纹。它在启动日志里，登录之后也在 Settings 页面上，写法和
`openssl x509 -fingerprint -sha256` 一样：32 个字节，大写十六进制，用冒号隔开。把浏览器证书
查看器里显示的指纹和它对比。指纹一样，说明连接的就是这台服务器；不一样，说明有其他东西在冒充
它响应。

```bash
openssl s_client -connect 127.0.0.1:8888 </dev/null 2>/dev/null \
  | openssl x509 -noout -fingerprint -sha256
```

不想每次点过警告而是想彻底摆脱它，就把证书装进你用来浏览的那台机器的信任库。
Settings 页面上按 PEM 显示它就是为了这个，那和服务器在握手时发给每个客户端的是同一串字节。另一条路是注册你自己的证书。

`curl` 会拒绝这张证书，退出码 `60`。用 `--cacert <文件>` 把证书指给它，或者用 `-k` 跳过检查。
[在脚本里调用 API](#在脚本里调用-api) 里的例子改成设一次 `CURL_CA_BUNDLE`，那个 shell 里的
每个 `curl` 都会读它。

### 注册自己的证书

**Settings 页面上有两个框，一个放证书，一个放它的私钥，都是 PEM。** 把签发给你的内容粘进去，
按 **Register certificate**。从下一个连接起就使用它，不需要重启进程。从脚本上做同一
件事是 `PUT /api/certificate`。

签发方给了中间证书的话，把它们粘进同一个框里，放在服务器证书下面，按给的顺序排。服务器证书在
最前面，这也是 TLS 本身要求的顺序，整条链会被整个存下来、整个发出去。

私钥和自己生成的那把一样是加密保存的。它不会显示在页面上，也不会被发回来。

**带密码保护的私钥用它的密码打开。** 在私钥下面的 **Private key passphrase** 框里填密码，脚本
则用 `key_passphrase` 发送。私钥在保存之前打开一次，存下来的是打开后的私钥。密码哪里都不保存，
也不会出现在任何应答里。能打开的有两种：

- 用 PBES2 保护的 PKCS#8（`ENCRYPTED PRIVATE KEY`）。PBKDF2 用 HMAC-SHA1、-SHA224、-SHA256、
  -SHA384 或 -SHA512，加密用 CBC 模式的 AES-128、-192 或 -256。`openssl genpkey -aes256` 和
  `openssl pkey -aes256` 写出的就是这种。
- 旧 OpenSSL 格式的 `RSA PRIVATE KEY` 或 `EC PRIVATE KEY` 块，上面带 `Proc-Type: 4,ENCRYPTED`，
  用同样的 AES 模式保护。`openssl pkey -traditional -aes256` 写出的就是这种。

要求 PBKDF2 迭代超过 10,000,000 次的私钥会被拒绝，免得粘进来的一把私钥想让服务器忙多久就忙多久；
`openssl` 写的是 2048。没有密码保护的私钥会忽略 `key_passphrase`。

粘进去的内容在保存之前就先解析一遍，所以内容有误会收到明确的拒绝，而不是被拿去提供服务：

| 粘进去的是什么 | 会怎样 |
|----------------|--------|
| 里面根本没有 PEM 块的文本 | 拒绝，并指出是两个框里的哪一个读出来是这样 |
| 两个框填反了 | 拒绝，并说它看着就是填反了 |
| 带密码保护的私钥，但没给密码 | 以 `400`（`certificate.key_passphrase.required`）拒绝 |
| 打不开私钥的密码 | 以 `400`（`certificate.key_passphrase.wrong`）拒绝 |
| 用别的方式保护的私钥：scrypt、DES 或 3DES、RC2、PBES1，或迭代超过 10,000,000 次 | 拒绝，说明是哪种保护方式，并给出把密码去掉或改用 AES-256 重新保护的那行 `openssl pkey` |
| 属于另一张证书的私钥 | 拒绝 |
| 已经过期的证书 | 拒绝：没有客户端会接受它 |
| 扩展密钥用途里没有 `serverAuth` 的证书 | 拒绝：服务器给出这样的证书，每个客户端都会拒绝，那就连改回来的页面都没有了 |
| 有效期还没开始的证书 | **保存**，并警告它从什么时候起才生效。两台机器的时钟差几分钟是常事，拒绝它会让这种证书根本无法注册 |

被拒绝就什么都没保存，所以正在使用的还是原来那张。

**每次都要求账号密码。** 持有这台服务器所用私钥的人，可以插在浏览器和这台服务器之间，读取并篡改
往来的内容，会话 Cookie 和在页面上输入的每个密码都在其中。页面会弹出密码输入框，脚本则在
`cert_pem`、`key_pem` 旁边用 `account_password` 发送。为空以 `400`
（`certificate.account_password.required`）拒绝，打不开账号以 `401`
（`certificate.account_password.wrong`）拒绝，这种情况太多则以 `429` 拒绝，用的是和登录相同的
计数器。用令牌的请求也要发它。密码先于粘贴的内容核对，所以因密码被拒的应答不会透露证书的任何
情况。下面的 **Make a new certificate** 也要求密码。

### 更换证书

Settings 页面上的 **Make a new certificate** 会把正在使用的那张换成另一张自签证书。这和
第一次启动时生成的是同一套流程，所以新证书签给的是 Tunnel Manager 服务器**现在**响应的那些名字和地址，换了地址的机器要的正是这个。
从脚本上做同一件事是 `POST /api/certificate/renew`。

**每次都要求账号密码。** 新证书会取代正在使用的那张（即使那张是证书颁发机构签名的），而且没有人为它
签名，所以在信任它之前，所有浏览器都会对这台服务器发出警告。访问服务器的人习惯了点过警告，正是想插在
他们和服务器之间的人所需要的。页面在确认之后弹出密码输入框，脚本则在请求体里用 `account_password`
发送。为空以 `400`（`certificate.renew.account_password.required`）拒绝，打不开账号以 `401`
（`certificate.renew.account_password.wrong`）拒绝，这种情况太多则以 `429` 拒绝，用的是和登录相同的
计数器。用令牌的请求也要发它。

```bash
curl -s -b cookies.txt -X POST "$BASE/api/certificate/renew" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"account_password":"<账号密码>"}'
```

**不用重启。** 证书在每次握手时选择，所以下一个连接收到的就是新证书。指纹变了，随之有两件事：

- 按下按钮的那个页面，仍由旧证书提供服务。已建立的连接保持建立时的证书。重新加载页面才
  看得到新证书。
- 每个被告知信任旧证书的浏览器和脚本都会再警告一次，直到新指纹也被信任为止。

换证书时会把新旧两个指纹一起写进日志，这样Tunnel Manager 服务器自己换掉的指纹，和不是它换的，分得出来。

### 关闭 HTTPS

Settings 页面上的 **Serve over HTTPS**，在 API 里是 `api_https_enabled`，决定这件事。和其他设置
一样，它在下一次启动时才生效。关闭它要求账号密码，打开则不要求，参见
[要求账号密码的更改](#要求账号密码的更改)。

关闭之后，那个端口只提供 HTTP。没有证书，也没有重定向，页面发送的一切都是明文，这个账号的
密码和 Host 的 SSH 密码都在其中。关闭时，三个证书接口都返回 `409`，因为那时没有正在使用的
证书可读、可换。

证书仍然留在数据库里。重新打开 HTTPS，使用的还是原来那张，指纹也和原来一样。

之所以留了个能关闭的选项，是因为没有机构签名的证书在有些环境里会造成阻碍，而一个连页面都打不开
的运维人员什么也修不了。

### 放在反向代理后面

前面摆一个终结 TLS、再用明文连到这台服务器的代理，服务器看到的就是一条普通的 HTTP 连接，而
会话 cookie 只有在 TLS 的连接上才会标上 `Secure`。这样一来，浏览器从头到尾都在 HTTPS 上，
cookie 却是不带这个标志跑的。

服务器能看到的地址也只有代理一个，所以每次登录都会记在同一个地址上，每行日志写的都是代理。

`-trust-proxy-headers` 就是用来说明情况不是这样的。加上它，带着 `X-Forwarded-Proto: https`
的请求就被当作从 TLS 上过来的，会话 cookie 会标上 `Secure`。请求的地址是
`X-Forwarded-For` 最右边的一项：登录限制按它计数，访问日志（`remote_ip`）和 API 写的日志行写的
都是它。这个头缺失或最右边一项不是 IP 地址时，用连接的地址。在 API 前面写的日志行，也就是明文
HTTP 请求的重定向以及端口上区分 TLS 和明文 HTTP 的那部分写的行，不管给没给这个参数，写的都是
连接（`remote_addr`）。

```bash
./tunnel-manager -db /var/lib/tunnel-manager/tunnel-manager.db -trust-proxy-headers
```

最右边的一项是前面那个代理追加的，所以这假定前面只有一个代理，而且那个代理必须把连到它的地址
追加到这个头上，而不是把客户端发来的原样转交。在 nginx 里是：

```nginx
proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
proxy_set_header X-Forwarded-Proto $scheme;
```

**不给就是关的，而且它不决定别的任何事情。** 这两个头任何客户端都能发，所以只有在运维自己跑的
代理是唯一能连到这台服务器的东西的地方，它们才值得读。直接暴露在外的服务器就照原样留着：在那里
打开它，等于让客户端把自己的连接标成安全的，并自己挑选登录失败记在哪个地址上。不给这个参数时，
不管 `X-Forwarded-For` 怎么写，地址永远是连接的地址。

它是命令行参数而不是设置，因为它描述的是这个进程周围的部署方式，不是运行期间要改的东西；而且
做成设置，就会把这个问题摆到前面什么都没有的那台 Tunnel Manager 服务器的 Settings 页面上。

## 首次启动与账号

**API 和界面都要先登录才能用。** 账号只有一个，在第一次启动时创建。第一次启动之前先读这一节，
否则可能无法登录。

1. 第一次启动会创建 `user` 表里唯一的那一行。它**还没有用户名**，并被标成待初始化。
2. 初始密码写进一个叫 `initial-password` 的文件，**就放在数据库文件所在的目录里**，权限
   `0600`。在 Windows 上，它创建时不继承目录的 ACL，而是只让所有者、SYSTEM 和 Administrators
   能读取；以前的版本留下的这个文件会在启动时收窄到同样的 ACL。它是 52 个字符的大写字母和数字。
3. **日志里只有路径，从来没有密码。** 日志既打到控制台，也打到一个会保留和轮转的文件里，写在
   那里的密码会在初始化之后继续留在无人关注的地方。那个文件是唯一的一份。
4. 用它登录。这时用户名不校验，发空即可。响应里带有 `"setup_required": true`，界面转到初始化
   页面。在那里设置这个账号今后使用的用户名和密码。
5. **初始化会删除初始密码文件。** 里面那个密码从那一刻起就不能登录了，留着也只是一份可读
   的废弃凭据。用初始密码建立的其他会话同时全部结束，正在做初始化的这个保留。
6. **初始化完成之前，一个会话只能调 `POST /api/setup`，其他都不允许。** `/api` 下面其他路径都
   返回 `403`，写着 `The account setup is not finished`。

初始化时定的密码长度必须在 **8 到 72 字节**之间。是字节不是字符：一个汉字就是三个字节。上限
是 72，因为给密码做哈希的 bcrypt 只读到这里，超出的部分根本不参与登录时的校验。太长的密码会
被拒绝，而不是悄悄截断。

初始化只做**一次**。它不要求当前密码，所以它不是以后用来改凭据的办法；再调一次返回 `409`。

一个会话在最后一次使用后保持 12 小时有效，每个请求都会把这个期限往后推。会话存在内存里，
所以重启一次就全没了，得重新登录。

### 登录失败的限制

输错的密码记在两处：发来的地址和账号。

- **同一个地址 15 分钟内输错五次，这个地址被挡 5 分钟。** IPv6 地址按它所在的 /64 合在一起
  计数，因为一个 /64 里的地址都可以由同一个发送方随意挑选。在代理后面时，按
  [`-trust-proxy-headers`](#放在反向代理后面) 选出的地址计数。
- **不管从哪里来，账号在 15 分钟内被输错三十次，账号被挡 5 分钟。** 分散到很多地址上的猜测
  靠这一条挡住。

被挡的尝试返回 `429` 并带上 `Retry-After` 头，密码根本不校验，正确的也一样。密码正确的登录会
清空这次尝试所记的计数器。卸载、修改账号这类要再次输入账号密码的调用，也记在同一组计数器上，
也一样会被挡。计数器存在内存里，重启后清空。

**以前登录过的浏览器不会被账号计数器挡住。** 能连到这个端口的任何人，输错三十次就能把账号挡住，
所以每次密码正确的登录都会在响应的 `data.device` 里再给一个设备值。界面把它存进浏览器的本地
存储，在之后的每个请求上（包括之后的登录）作为 `X-TM-Device` 头发回来。带着有效设备值的尝试，
记在发来的地址和这个值上，而不记在账号上，所以账号被挡时它也不会被挡。地址的限制照样适用。

- **设备值不放在任何 cookie 里。** 浏览器会把 cookie 发往这个主机名的每一个端口，放在 cookie 里
  的话，另一个端口上的服务就能拿到它，用它输错五次密码，让你的浏览器在它挡住账号期间也不被信任。
  本地存储是浏览器按端口分开保存的。旧版本留下的 `tm_device`、`__Host-tm_device` cookie 不会被
  读取，并在下一个请求时被设为过期，所以升级之后，每个浏览器在下一次输对密码的登录之前都按新浏览器
  计数。
- 设备值用账号的密码哈希签名，从给出它的那次登录起 30 天有效。每次登录都换成新的，所以每月至少
  登录一次的浏览器会一直有。重启后仍然有效。
- **同一个设备值在 15 分钟内输错五次，这个值在 5 分钟内不被信任。** 这段时间里它的尝试和不带
  设备值的一样计数，账号被挡时也会被挡。所以偷到的值在任何人每 5 分钟都能对账号试的三十次之外，
  每 5 分钟最多再多出五次猜测，没有密码它什么也打不开。
- **修改用户名或密码，或者完成初始化之后，之前给出的设备值全部失效。** 响应的 `device` 里带着
  做修改的那个浏览器的新值，界面会把它存下来。
- 退出登录、会话过期都不会删掉设备值。单凭它什么也打不开，它只说明这个浏览器以前输对过密码。

每次运行都沿用 `data.device`、并在登录时作为 `X-TM-Device` 发出去的脚本，也按同样的方式处理。

### 修改用户名和密码

Settings 页面上两个都能改，从脚本上做同一件事是 `PUT /api/account`。把当前密码和要改的那一项
一起发过来：`username`、`new_password`，或者两个都发。没发的那一项保持不动；两个都不发的请求
会被拒绝，发的值和账号现在的一样也会被拒绝。新密码同样限制在 8 到 72 字节。

**每一次都要当前密码**，只改名字的那次也要。要求它，是为了区分本人在修改和有人利用无人看管的
屏幕上留下的会话这两种情况；初始化不能做第二次也是同一个道理。

**其他会话全部下线，只留这一个，并且每个 API 令牌都被吊销。** 不管改的是哪一项，改名也一样：
会话指向的是账号而不是账号的名字，改名却不处理它们，等于换了登录凭据，已经登录的人却仍然留在
里面。想改凭据，一半的理由就是别人可能已经知道了，而知道的人也可能已经建了令牌，所以规则就一条：
凭据变了，那么除了执行这次修改的会话以外，全部作废，每个令牌也一样，包括永不过期的。做这次修改
的会话继续能用，它的 CSRF 令牌也继续有效，这样发起请求的那个页面才能把结果显示出来。响应里
`sessions_ended` 说明有多少个其他客户端被下线了，`tokens_revoked` 说明吊销了多少个令牌。修改之前
给出的设备值也全部失效，响应的 `device` 里带着做修改的那个客户端的新值，见 [登录失败的限制](#登录失败的限制)。

**用令牌的脚本在凭据变了之后就不能用了。** 在给它一个修改之后创建的令牌之前，它的下一个请求会
像被吊销的令牌那样得到 `401`。账号那一行和令牌是一起写入的：保存失败的修改什么也不吊销；因当前
密码不对或者值和账号已有的相同而被拒绝的修改，让所有令牌保持原样。

当前密码不对返回 `401`，什么都不改。页面会让你把新密码输两遍；第二遍从不离开浏览器，因为同一个
字符串发给服务器两次，服务器从第二次里得不到任何新信息。

```bash
curl -s -b cookies.txt -X PUT "$BASE/api/account" \
  -H "X-CSRF-Token: $CSRF" -H 'Content-Type: application/json' \
  -d '{"current_password":"<the password now>","username":"operator"}'
```

```json
{
  "success": true,
  "data": {
    "username": "operator",
    "username_changed": true,
    "password_changed": false,
    "sessions_ended": 1,
    "tokens_revoked": 2
  }
}
```

## 内置界面

在浏览器里打开 `https://<地址>:<端口>/`。`/` 会重定向到 `/ui/`，界面就是从那里提供的。第一次
进去时浏览器会对证书发出警告，核对方法见 [HTTPS 与证书](#https-与证书)。

**界面不用部署。** 这些文件编译进了可执行文件，所以没有哪个目录要跟着它走，也没有路径要配。

| 页面 | 路径 | 显示什么、能做什么 |
|------|------|--------------------|
| Status | `/ui/status` | 四个计数（期望、已连接、重连中、出错，四个都把两种转发合在一起数）、一句话说明它们之间的差是怎么回事，以及两种行各占一行：Host、种类、服务端口、状态、服务器、开在哪、可访问地址、连到哪、重试次数、上次连上的时间。本地转发那一行的服务端口一栏是 `-`。开在哪是打开端口的地址，可访问地址是客户端要连的地址，每个地址旁都有复制按钮：在所有接口上打开的端口是登记的 Host 地址加端口，本地转发是打开这个页面所用的地址，在回环上打开的端口是 `127.0.0.1` 和 `[::1]`，复制回环地址时会提示它只能在 Tunnel Manager 服务器本身上使用。可访问地址只在已连接的行上写出地址，该 Host 的本地转发里的同一栏也一样。关闭、停止、出错、主机密钥被拒、重连中或还没打开的行，那个端口上没有任何东西在监听，所以这一栏是 `-`：本地转发在连接断开时就关掉端口，服务端口的端口随它的连接一起消失。开在哪一栏仍写出端口要打开的地址。在服务端口的行上，如果 Host 已回答这个端口上正在监听什么，打开位置和可访问地址就按这个回答来显示，而不是按请求的值：`GatewayPorts no` 的 SSH 服务器开在回环上的端口显示为回环，`GatewayPorts yes` 开在所有接口上的端口也照实显示。出了问题的隧道会在它下面横跨整张表再加一行写清哪里不对；屏幕比表格窄时，这一行在表格左右滚动时也留在看得见的宽度里，并在其中换行。在跳板路线上停下的，这一行还会写出该去看哪台跳板机、该做什么。SSH 服务器之后出示了另一个密钥的 Host，其立着的行下面会写明：它立在之前批准的密钥上，断开后在新密钥被批准之前不会再连上；这种 Host 正在重连的行下面会写明：它现在没有立着，在新密钥被批准之前不会再连上。两种行末尾都带着 **Approve the host key** 按钮，见[主机密钥的批准](#主机密钥的批准)。已建立的隧道在有与请求不一致之处时，下面会写出关于这条转发的地址已知的信息，把请求过的、SSH 服务器应答的、Host 上正在监听的分开来写；请求所有接口而 Host 在回环上监听，或请求回环而 Host 在所有接口上监听时，还会写明这是 Host 的 SSH 服务器的 `GatewayPorts no` 或 `GatewayPorts yes` 造成的，改成 `GatewayPorts clientspecified` 并再点这台 Host 那一行的 **Reconnect** 后就会按请求打开；它从不说端口是开着的，也不会去连接该端口。本地转发的目标是否应答，在该 Host 的本地转发里。这些行是一页一页出的，一开始每页十行，页大小和页码在表格下方选；计数始终是所有行的计数，不是这一页的。它每 5 秒刷新一次，刷新后仍停在你正在看的那一页。表格上方的搜索框可以缩小行，见[搜索](#搜索)。 |
| Hosts | `/ui/hosts` | 每台 Host 一行，有 ID、地址、端口、跳板路线、用户、描述、是否启用、SOCKS5 代理和更新时间。行是一页一页出的，一开始每页十行，页大小（10、20、30、50 或 100）和页码在表格下方选。这个选择只记在这个页面上，而短到一页最小页大小就放得下的列表，索性连控件都不显示。可以添加 Host、编辑、启用或停用、删除。添加和编辑表单里有粘贴私钥的框、拖放密钥文件的区域，还有给带密码的密钥填密码的框；添加表单里有一个默认不勾的 **Assign all service ports**，它决定这台 Host 一开始负责什么，旁边的 **在 Host 上的可达范围** 列表则是这个勾选所建立的全部分配关系的起点范围。行里的 **Service ports** 会打开一个面板，列出所有服务端口，这台 Host 负责的那些已勾选，每一行旁边还有它的可达范围：可以在上方选一个范围套用到所有勾选的行，也可以单独改一行，没勾的行不会被动；保存时只发送改动过的部分，所以在这个面板里勾选一项，不会影响你没有查看的那些页。行里的 **Reconnect** 会断开这台 Host 以及跳板路线经过它的 Host 的隧道、本地转发和 SOCKS5 代理的全部连接，不改 Host 的任何设置就重新建立；表格上方的 **Reconnect the checked Hosts** 对勾选的每台 Host 做同样的事。SSH 服务器每个连接只读一次配置，所以改了 Host 上 SSH 服务器的设置（包括 GatewayPorts）之后需要的就是它。行里的 **Local forwards** 会打开一个面板，一页一页地列出这台 Host 的本地转发及各自的状态，在那里添加、修改、开启和关闭、删除，可以一行一行地做，也可以对勾选的行一起做，见[本地转发](#本地转发)。添加和编辑表单还能开启这台 Host 的 SOCKS5 代理，那一栏显示端口和状态，见 [Host 的 SOCKS5 代理](#host-的-socks5-代理)。Host 的 SSH 服务器出示了另一个密钥、那个密钥在等待批准时，那一行下面会写明代理立在之前批准的密钥上，正在重连时则写明它现在没有立着，本地转发面板也会在每条立着或正在重连的转发下面写同样的话，每一行末尾都带着 **Approve the host key** 按钮，见[主机密钥的批准](#主机密钥的批准)。添加和编辑表单里有 **跳板路线** 一栏，点一行的跳板路线列会为那台 Host 打开同一个面板，见[跳板路线](#跳板路线)。 |
| Service Ports | `/ui/service-ports` | 每个服务端口一行，有 ID、服务地址、服务端口、本地端口、描述和更新时间。行和 Hosts 一样是一页一页出的，页大小和页码各记各的。可以添加、编辑和删除。添加表单里有一个默认不勾的 **Assign to all hosts**，它决定一开始哪些 Host 负责它，旁边的 **在 Host 上的可达范围** 列表则是这个勾选所建立的分配关系的起点范围；之后哪些 Host 负责它，用这一行的 **Hosts** 按钮修改：它打开一个列出所有 Host 的面板，负责这个服务端口的 Host 已勾上，它和 Host 的 **Service ports** 面板是同一个样子：表头的勾选可以一次勾上或取消这一页，每行有可达范围，可以在上方选一个范围应用到所有勾选的行，也可以单独改一行；每条分配关系各能到多远，在 Hosts 页面上修改。两个列表和两个面板里的描述最多换成两行，更长的在末尾显示 …，点一下就展开全文。Hosts 和 Service Ports 页面的表格上方各有一个搜索框，见[搜索](#搜索)。 |
| Logs | `/ui/logs` | 日志文件的末尾，最新的在最下面，可以按级别过滤，也可以选看多少行。它每 5 秒刷新一次。它读的是进程此刻正在写的那个文件，轮转后的文件不显示。行按页面的语言显示，文件本身还是英文；见[页面的语言](#页面的语言)。 |
| Settings | `/ui/settings` | 分为常规、日志、告警、HTTPS、账户、设置管理、更新、服务几个标签页，打开的标签页记在地址的 `#` 后面，刷新后仍回到它。标签页上方，无论在哪个标签页，都显示已经保存但还没生效的设置，那张卡片里有一个让它们生效的 Restart；所有已保存的设置，以及一次保存改了什么（没选过语言的浏览器看Tunnel Manager 服务器用哪种语言，以及各带一个测试按钮的 webhook 和邮件告警，也在这里，见[告警](#告警)）；正在使用的证书，带一个重新生成它的按钮和两个注册你自己证书的框；这个账号的用户名和密码；把隧道配置和管理器的设置各加密成一个文件导出，以及把这样的文件导回来的导入（隧道配置要先经过一个列出各项要删除多少、写入多少的面板）；一个停止服务再重新启动的 Restart；还有“服务”标签页里的卸载。见[设置](#设置)。 |
| Update | `/ui/settings#update` | 设置里的一个标签页，`/ui/update` 也会打开它。Tunnel Manager 服务器正在运行的版本，与最新发布并排显示，以及决定是否再去查看这两者的两个设置。最新发布是按计时读取的，不是在打开页面时读取，所以打开页面不会给发布 API 带来负担；要立刻读取就按按钮。若发布更新，且本进程是由服务注册启动的，页面会给出安装按钮，它会要求账户密码，并在最后重启服务。参见[更新](#更新)。 |
| Manual | `/ui/manual` | 机器上运行的内容由什么组成，在一个页面上用图和文字讲清楚：它做什么、一条隧道的完整流程、Host 和服务端口以及它们之间的分配关系、转发端口无法连接意味着什么、那两个间隔，还有文件放在哪里。它不向服务器请求任何数据，所以登录页面也能显示同样的内容。 |
| Login | `/ui/login` | 没有会话的客户端会落到这里。第一次登录时用户名留空。账号还没有用户名时，它会把你带到初始化页面。上面的 **Manual** 按钮会把手册作为面板盖在它上面打开，不需要会话，因为最需要手册的时刻，正是什么都还没运行起来的时候。 |

可执行文件的版本号在每个页面的右下角，登录页面也有。

**页面有浅色和深色两套主题**，开关在每个页面的右上角，登录页面也有。按之前由浏览器决定，而
一个页面开着时浏览器从浅色改成深色，页面不用重新加载就跟着变。按下的选择记在那个浏览器的本地
存储里，键是 `tm_theme`，从不发往任何地方：一个页面用哪套主题看，属于这个页面而不属于这台
机器，两个人看同一台服务器可能想要不一样的。

**页面有十三种语言**，选择语言的地方是每个页面右上角、主题开关旁边的那个列表，登录页面也有。
列表里每种语言都用它自己的名字写：English、한국어、日本語、中文、Español、Français、Deutsch、
Português (Brasil)、Русский、العربية、हिन्दी、Tiếng Việt、ไทย。阿拉伯语是从右往左写的，整个
页面会跟着翻转。没选过语言的浏览器看哪种语言，是Tunnel Manager 服务器的一项设置；那项设置和语言按什么
顺序决定，见[页面的语言](#页面的语言)。

表单在发出去之前先检查输入。端口只收数字，必须在 1 到 65535 之间；地址框只收字母、数字、
连字符、点和冒号，而且要能读成主机名、IPv4 或 IPv6 地址。哪里不对就写在哪个字段旁边，改对之前什么都不会离开浏览器。

**拖进来的密钥文件是在浏览器里读的。** 发出去的是密钥的文本，和粘贴进去完全一样；文件本身不会
上传。超过私钥可能大小的文件，或者拖进来的根本不是文件，都会被拒绝，理由写在拖放区
下面。密钥也可以粘贴，密钥在其他终端里时就用粘贴。

界面文件特意不需要会话就提供：它们对每个客户端都是同样的字节，不带任何数据。它们显示的一切
都是从 `/api/**` 取的，而登录保护的正是那里。

### 页面的语言

页面用哪种语言显示，按下面的顺序决定，先找到的那个生效：

1. **这个浏览器角落选择的语言。** 和主题一样，记在那个浏览器的本地存储里，键是 `tm_lang`，
   从不发往任何地方。
2. **Tunnel Manager 服务器设定的语言。** 就是 Settings 页面上的 `ui_default_language`。没有人选择时
   显示给所有人的就是它，有了会话之后才读取。
3. **浏览器请求的语言。** 把它和十三种比对。先比对整个标签，所以设成 `pt-BR` 的浏览器得到巴西
   葡萄牙语的目录；再只比对语言那一段，所以设成 `pt-PT` 的浏览器得到的也是同一份目录，而不是
   英文。
4. 英文。

角落里选的语言优先于设置，这是有意的。设置是给没有做出选择的人看的；选过语言的人，已经在他
正在读的这个页面上表明了选择。

**登录页面不跟随设置。** 读设置要有会话，登录页面没有，所以它按这个浏览器选的语言显示，没选过
就按浏览器请求的语言显示。这不是缺陷，是设计如此：登录一过，设置立刻生效，页面不用重新
加载；保存设置的那一刻也一样。

代码是 `en`、`ko`、`ja`、`zh`、`es`、`fr`、`de`、`pt-BR`、`ru`、`ar`、`hi`、`vi` 和 `th`，
`ui_default_language` 收的就是这些；见[设置](#设置)。

**翻译的是页面显示的一切**，服务器的响应也包括在内。一次拒绝会带一个 `error_code`，还有这句话
里填入的值 `error_args`，页面用自己的语言显示这个代码对应的句子，而 `error` 还是一直
以来那句英文。一行日志会带一个 `log_id`，Logs 页面按这个标识找到句子，用这一行的字段把它
填上。**日志文件本身还是英文。** `grep` 扫的是它，报问题时附上的也是它；文件要是跟着页面变，
就会用最后选择的语言来写。拒绝响应长什么样见[在脚本里调用 API](#在脚本里调用-api)，日志行
长什么样见[设置与卸载](#设置与卸载)。

每种语言是一份目录，从可执行文件里以 `/ui/lang/<code>.json` 提供，所以装在一台无法访问外网
的主机上，十三种语言也一样都在。每份目录的键都一样，页面能显示的每句话一个键；某种语言还
没有翻译的键，显示英文而不是空白。页面只取正在用的语言那份目录和英文那份，其他不取。

**加一种语言**，要改一份目录和四张代码清单。有测试把这五处放在一起比对，所以只加了一处、漏了
其他的，失败的是构建而不是页面：

| 哪里 | 什么 |
|------|------|
| `internal/web/static/lang/<code>.json` | 目录，`en.json` 的每个键都要有 |
| `internal/web/static/app.js` 里的 `languages` | 代码、这种语言叫自己的名字，以及是不是从右往左写 |
| `internal/web/static/index.html` 里的 `codes` 和 `rightToLeft` | 同样两张清单，在取到 `app.js` 之前就在 head 里读 |
| `internal/settings/settings.go` 里的 `uiLanguages` | 检查 `ui_default_language` 时对照的清单 |
| `internal/web/web_test.go` 里的 `catalogCodes` | 测试用来和其他四处比对的清单 |

**翻译还做不到的。** 计数的句子只有一个和多个两种形式，英文是这样，俄语和阿拉伯语不是，每份
目录都是通过斟酌措辞、靠这两种形式应付的。阿拉伯语里，以 `/` 开头的路径，那个斜杠可能被显示得
和后面的内容分开：这是浏览器把从左往右的文字放进从右往左的一行时的排法，路径本身是完整的。
还有，没有一份目录经过母语者审校，读起来别扭的句子欢迎反馈。

## 设置

**没有配置文件。** 每一项设置都是数据库文件里 `settings` 那唯一一行的一列，改它的地方是
Settings 页面。同样的值通过 `GET /api/settings` 和 `PUT /api/settings` 可读可写。

| 页面上叫什么 | API 里的字段 | 报出来时叫什么 | 默认值 | 什么时候生效 |
|--------------|--------------|----------------|--------|--------------|
| API port | `api_port` | `api.port` | `8888` | 下次启动 |
| Serve over HTTPS | `api_https_enabled` | `api.https_enabled` | `true` | 下次启动 |
| Monitoring interval (seconds) | `monitoring_interval_sec` | `monitoring.interval_sec` | `5` | 下次启动 |
| 重连最长等待（秒） | `reconnect_max_interval_sec` | `monitoring.reconnect_max_interval_sec` | `60` | 下次启动 |
| Reconcile interval (seconds) | `reconcile_interval_sec` | `reconcile.interval_sec` | `5` | 下次启动 |
| 每个本地转发或 SOCKS5 代理的最大 SSH 连接数 | `forward_max_ssh_connections` | `tunnel.forward_max_ssh_connections` | `4` | **保存的那一刻** |
| Encryption key file | `security_key_file` | `security.key_file` | `keys/tunnel-manager.key` | 下次启动 |
| Log level | `logging_level` | `logging.level` | `info` | **保存的那一刻** |
| Log format | `logging_format` | `logging.format` | `json` | 下次启动 |
| Log file | `logging_file_path` | `logging.file.path` | `logs/tunnel-manager.log` | 下次启动 |
| Log size before it is rotated (MB) | `logging_file_max_size` | `logging.file.max_size` | `100` | 下次启动 |
| Rotated log files kept | `logging_file_max_backups` | `logging.file.max_backups` | `5` | 下次启动 |
| Days a rotated log file is kept | `logging_file_max_age` | `logging.file.max_age` | `30` | 下次启动 |
| Compress rotated log files | `logging_file_compress` | `logging.file.compress` | `true` | 下次启动 |
| Language this machine shows its screens in | `ui_default_language` | `ui.default_language` | 空，即不指定任何语言 | **保存的那一刻** |
| 查看是否有新发布 | `update_check_enabled` | `update.check_enabled` | `true` | **保存的那一刻** |
| 查看间隔（小时） | `update_check_interval_hours` | `update.check_interval_hours` | `24` | **保存的那一刻** |
| 自动安装新发布 | `update_auto_install` | `update.auto_install` | `false` | **保存的那一刻** |
| 告警等待时间（秒） | `alert_after_sec` | `alert.after_sec` | `300` | **保存的那一刻** |
| Webhook URL | `alert_webhook_url` | `alert.webhook_url` | 空，即 webhook 关闭 | **保存的那一刻** |
| 邮件服务器 | `smtp_host` | `alert.smtp.host` | 空，即邮件关闭 | **保存的那一刻** |
| 邮件服务器端口 | `smtp_port` | `alert.smtp.port` | `465` | **保存的那一刻** |
| 连接安全 | `smtp_security` | `alert.smtp.security` | `tls` | **保存的那一刻** |
| 登录方式 | `smtp_auth` | `alert.smtp.auth` | `login` | **保存的那一刻** |
| 用户名 | `smtp_username` | `alert.smtp.username` | 空 | **保存的那一刻** |
| 密码 | `smtp_password` | `alert.smtp.password` | 无 | **保存的那一刻** |
| 发件地址 | `smtp_from` | `alert.smtp.from` | 空 | **保存的那一刻** |
| 收件地址 | `smtp_to` | `alert.smtp.to` | 空 | **保存的那一刻** |
| 不检查邮件服务器的证书 | `smtp_skip_verify` | `alert.smtp.skip_verify` | `false` | **保存的那一刻** |

**保存的那一刻就生效的设置是：日志级别、语言、三项更新设置、告警设置和转发的 SSH 连接数。** 告警设置每次检查时都重新读取，见[告警](#告警)。
正在运行的本地转发和 SOCKS5 代理每次要多开一条连接时都会读取 `forward_max_ssh_connections`：
调大后，下一个繁忙的转发就能多开；调小后，超出的连接不再接新的客户端，一旦什么都不传就关闭，
不会切断正在进行的传输。 日志级别会传给启动时创建的每一个
日志器，包括数据库用来报告自己语句的那个，而这通常正是开 `debug` 想看的另一半。语言这个进程
本身不读取：是浏览器在读，从保存它的那次请求的响应里读，之后每次读取也都读得到，所以没有什么
需要靠重启来生效。空的语言是一个值，不是没填：它的意思是Tunnel Manager 服务器不指定语言，浏览器显示它自己
请求的语言，也就是这项设置出现之前每个浏览器看到的那样。其余全部只是保存下来，下次启动时才读取；
页面上每个字段都注明了这一点，保存的响应里也把每处改动标成 `now` 或 `restart`。

值不符合规则的保存，在保存之前就被拒绝：

| 设置 | 规则 |
|------|------|
| `api_port` | 1 到 65535。改成某个本地转发或 SOCKS5 代理打开的端口会被 `409` 拒绝，见[本地转发](#本地转发) |
| `monitoring_interval_sec`、`reconcile_interval_sec` | 1 到 3600。以前的版本没有上限，那时存下的大于 3600 的值会在下次启动时降到 3600，并在日志里留下一条警告，写明设置名和前后两个值。设置导入也会这样降低这类值，并列在 `items` 里 |
| `reconnect_max_interval_sec` | 1 到 3600 |
| `forward_max_ssh_connections` | 1 到 8 |
| `security_key_file`、`logging_file_path` | 不能为空，而且要是数据库文件所在的目录底下的路径：绝对路径和用 `..` 爬出去的路径都会被拒绝。两者都不能指向数据库文件、它的 `-wal`、`-shm` 或 `-journal`、`initial-password`、`install.lock`、`update-install.problem`、`update-check.last`、`logs/update-install.log`，或者另一个，比较时忽略大小写，也不能是指向这些文件的链接，不管它们现在是否存在。`security_key_file` 也不能是日志轮转当作轮转后文件的名字，也不能经由符号链接离开那个目录。在 Windows 上，`:` 和以点或空格结尾的名字也会被拒绝。见[文件放在哪里](#文件放在哪里) |
| `logging_level` | `debug`、`info`、`warn`、`error`、`dpanic`、`panic` 或 `fatal` |
| `logging_format` | `json` 或 `console` |
| `logging_file_max_size` | 0 到 1048576（MB），`0` 按 `100` 计。以前的版本没有上限，那时存下的大于 1048576 的值会在下次启动时降到 1048576，并在日志里留下一条警告，写明设置名和前后两个值。设置导入也会这样降低这类值，并列在 `items` 里 |
| `logging_file_max_backups` | 零或更大。`0` 表示不按个数删除轮转后的文件，全部保留；`logging_file_max_age` 按天数删除的照旧 |
| `logging_file_max_age` | 0 到 3650（天）。`0` 表示不按天数删除轮转后的文件。下次启动时和设置导入时会像 `logging_file_max_size` 一样被降低 |
| `ui_default_language` | 空，或者 `en`、`ko`、`ja`、`zh`、`es`、`fr`、`de`、`pt-BR`、`ru`、`ar`、`hi`、`vi`、`th` 中的一个，一字不差：`EN` 和 `ko-KR` 都会被拒绝 |
| `update_check_interval_hours` | 1 到 8760。0 是被拒绝而不是被当作关闭：0 会让计时器以能重新装填的速度不断发出请求，而对面是一个会计数的 API。要关闭请用 `update_check_enabled` |
| `alert_after_sec` | 10 到 86400 |
| `alert_webhook_url` | 空，或不超过 2048 个字符的 `http://` 或 `https://` 地址 |
| `smtp_port` | 1 到 65535 |
| `smtp_security` | `none`、`starttls` 或 `tls` |
| `smtp_auth` | `none`、`plain` 或 `login` |
| `smtp_from`、`smtp_to` | 邮件地址，`smtp_to` 可用逗号隔开写多个。设了 `smtp_host` 时两者都必填；`smtp_auth` 不是 `none` 时 `smtp_username` 也必填 |

**违反其中任何一条的保存会以 `400` 拒绝，不保存任何内容。** 语言和告警设置用各自的代码拒绝，
例如 `settings.ui_language.unsupported` 和 `settings.smtp_port.invalid`，被拒绝的值放在
`error_args` 里。其余的规则都用 `settings.refused` 拒绝：英文句子放在 `error_args.reason`，
旁边写明是哪条规则。`reason_code` 是这句话的代码，句子里写入的值各自按名字给出：`value`
是被拒绝的值，`max` 是数字的上限，`setting` 和 `what` 是句子提到的设置和安装里的文件，
这两者在 `setting_code` 和 `what_code` 里各有自己的代码。界面据此用自己的语言写出原因。
`error` 和 `reason` 仍是原来的英文，按它们匹配的脚本照样能用。

```json
{
  "success": false,
  "error": "The settings are refused: invalid log file path: keys/tunnel-manager.key. It names the encryption key file, which the log would be written into",
  "error_code": "settings.refused",
  "error_args": {
    "reason": "invalid log file path: keys/tunnel-manager.key. It names the encryption key file, which the log would be written into",
    "reason_code": "settings.reason.log_file_names_file",
    "value": "keys/tunnel-manager.key",
    "setting": "log file",
    "setting_code": "settings.name.logging_file_path",
    "what": "the encryption key file",
    "what_code": "settings.file.security_key_file"
  }
}
```

```bash
curl -s -b cookies.txt -X PUT "$BASE/api/settings" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"api_port":9999,"logging_level":"debug"}'
```

```json
{
  "success": true,
  "data": {
    "settings": { "api_port": 9999, "logging_level": "debug", "...": "..." },
    "changes": [
      { "name": "api.port", "from": "8888", "to": "9999", "applied": "restart" },
      { "name": "logging.level", "from": "info", "to": "debug", "applied": "now" }
    ],
    "restart_required": true
  }
}
```

请求体是合并到已保存的值上的，所以只指定部分设置的请求就只改那几项，其余不变。

一次读取返回已保存的设置，并附上这个进程尚未运行的那些：

```bash
curl -s -b cookies.txt -H "X-CSRF-Token: $CSRF" "$BASE/api/settings"
```

```json
{
  "success": true,
  "data": {
    "api_port": 9999,
    "logging_level": "debug",
    "...": "...",
    "pending_restart": [
      { "name": "api.port", "running": "8888", "stored": "9999" }
    ]
  }
}
```

`pending_restart` 是服务器在每次读取时计算的：把它启动时读取的设置和现在保存的比对，
`running` 是这个进程正在运行的值，`stored` 是重启之后会变成的值。它对每个客户端、每个会话都
一样，而重启会自动把它清空，因为进程恢复后运行的就是保存的值。日志级别和语言从不出现
在里面，因为两者保存的那一刻就已经生效了。已保存的设置全部生效的 Tunnel Manager 服务器，得到的是 `[]`。

**保存的 `api_port` 被其他程序占用时，启动不会停下。** 进程改在系统选定的一个端口上监听，
这个端口不会是任何本地转发或 SOCKS5 代理要开的端口，并在日志 `api_server.port_taken_fallback` 里用
`reason`、`stored_port` 和 `port` 记下来。其他程序只在 `0.0.0.0` 上占用的端口也算被占用，
`reason` 为 `in_use`。在 Windows 上，保存的端口若被系统留作自用，比如落在
为 Hyper-V 或 WinNAT 保留的范围里，会以拒绝访问失败，也同样改用别的端口，`reason` 记为 `reserved`。如果是重启，会先再试一次重启前在用的端口，再用系统选定的端口，
落在那个端口上时 `reused_previous` 记为 `true`。这个端口不会被保存：下次启动仍先尝试保存的端口，在那之前
`pending_restart` 会列出 `api.port`，`running` 是实际在用的端口。如果 Docker 按端口号发布了
端口，或者防火墙按端口号放行，改用的端口从外面可能访问不到，这时请腾出保存的端口再重启。

### 要求账号密码的更改

**会降低 Tunnel Manager 服务器保护的保存，会再要求一次账号密码**，和清空日志、导出要求的一样。
属于这类的更改如下：

| 设置 | 要求密码的更改 | 原因 |
|------|----------------|------|
| `api_https_enabled` | 从 `true` 改为 `false` | 在明文 HTTP 下，会话 Cookie 和页面上输入的每个密码都原样传输 |
| `logging_level` | 改为记录更少的级别，顺序是 `debug`、`info`、`warn`、`error`、`dpanic`、`panic`、`fatal` | 少记的那些行，正是能看出一个会话做过什么的行 |
| `logging_file_max_backups`、`logging_file_max_age` | 从 `0` 改为某个数，或改为更小的数 | `0` 不会按这一项删除任何东西，所以任何数都比它保留得少 |
| `logging_file_max_size` | 在 `logging_file_max_backups` 不为 `0` 时改为更小的大小，`0` 按 `100` 计 | 文件个数有上限时，文件越小留下的行越少。没有个数上限时，不论大小所有文件都会留下 |
| `logging_file_path` | 改为任何别的路径 | 一直被关注的那个文件不再收到之后的任何一行。哪个文件有人在看，这边无从得知 |
| `update_auto_install` | 从 `false` 改为 `true` | 它会安装发布并重启服务，这正是 **Install** 要求密码的事 |
| `alert_after_sec` | 在设了 webhook 或邮件服务器时改为更长的时间 | 故障会更晚才知道，若在那之前结束就根本不知道 |
| `alert_webhook_url` | 删除或替换已保存的地址 | 告警不再送到原来的地方 |
| `smtp_host` | 删除或替换已保存的邮件服务器 | 邮件也一样 |
| `smtp_port` | `smtp_host` 不变而改为别的端口 | 一样 |
| `smtp_to` | `smtp_host` 不变而去掉某个地址 | 去掉的地址从此收不到故障告警 |

**反方向的更改不要求密码**：打开 HTTPS、记录更多的级别、保留更多的个数或天数（包括 `0`）、关闭
自动安装、更短的告警时间、在原本没有时设置 webhook 或邮件服务器，以及往 `smtp_to` 里加地址。原样再发
一遍已保存的值也不要求，所以把读到的内容原样发回的卡片（包括 webhook 框留空的情况），不弹输入框就能
保存。更改比较的是请求到达时已保存的值，而不是页面读到的值。发件地址、连接安全、登录方式、邮件密码
等其他邮件设置说的是怎么发而不是发到哪里，不要求密码；会把已保存的邮件密码发到别处的更改，改为要求
`smtp_password`，参见[告警](#告警)。

服务器回答需要密码时，页面会弹出输入框。脚本在同一个请求体里用 `account_password` 发送。不带它时
以 `400`（`settings.account_password.required`）拒绝，并在 `error_args.settings` 里列出相关设置；
打不开账号时以 `401`（`settings.account_password.wrong`）拒绝；这种情况太多则以 `429` 拒绝，用的是
和登录相同的计数器。用令牌的请求也要发它；没有 `read` 的令牌指定新的 webhook、邮件服务器、收件地址或发件地址时，
在要求它之前就被拒绝，见[使用 API 令牌](#使用-api-令牌)。被拒的请求体什么都不保存，一起发来的其他设置也不保存。
违反上面规则的值会先以那条规则的代码被拒。通过的保存会以 `settings.protection_lowered` 写进日志，
而且写在它调高的级别生效之前。

```bash
curl -s -b cookies.txt -X PUT "$BASE/api/settings" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"api_https_enabled":false,"account_password":"<账号密码>"}'
```

设置导入也会和这里已保存的值比较，对同样的更改要求密码，参见[导出与导入](#导出与导入)。
注册自己的证书和重新生成证书每次都要求，参见[注册自己的证书](#注册自己的证书)和[更换证书](#更换证书)。

### 告警

**隧道、本地转发或 SOCKS5 代理在 `alert_after_sec`（默认 300 秒）内一直没有连接时发出告警，重新
连上后再发一次。** 设置在设置页面的 **告警** 卡片里，webhook 和邮件分开开启：保存了 webhook URL
就开启 webhook，填了邮件服务器就开启邮件。两个都没有时，什么都不监视。

监视的是所有正在运行的转发，每 5 秒读一次状态页面显示的同一份状态。`connected` 以外的状态都算
断开，`starting`、`reconnecting`、`error` 和被拒的主机密钥都算。一次断开对应一个 `down` 和一个
`up`。被关闭、被删除或所在 Host 被停用的转发不算断开，不发 `up` 就忘掉。告警用转发的 id，
加上它所经过的 Host 的地址和 SSH 端口，以及它打开的端口，来区分转发。Host 的地址或 SSH 端口改了的
转发，以及删掉 Host 之后新加的 Host 沿用了同一个 id 的转发，都当作新的转发另算断开，之前那个的断开
不发 `up` 就忘掉。发过什么只记在内存里，
所以重启后从头计算：重启后仍断开的转发，等待时间过后会再告警一次；服务停着期间恢复的转发收不到
`up`。告警关闭期间开始的断开，从开启告警那一刻起计算。

**webhook 收到的是这段 JSON**，以 `Content-Type: application/json` POST。2xx 以外的响应算失败，
每次 POST 给 10 秒，不重发，失败记入日志。`307` 和 `308` 会跟随。`301`、`302` 和 `303`
算失败，因为随后发出的是不带告警的 `GET`：请把它指向的地址存为 webhook。

```json
{
  "event": "down",
  "kind": "service_port",
  "host": "192.0.2.10",
  "host_id": 1,
  "host_ssh_port": 22,
  "local_port": 18080,
  "since": "2026-09-26T01:02:03Z",
  "last_error": "<转发最后报告的错误>",
  "installation": "<Tunnel Manager 服务器的主机名>"
}
```

| 字段 | 是什么 |
|------|--------|
| `event` | `down`、`up`，以及测试按钮发的 `test` |
| `kind` | `service_port`、`local_forward` 或 `socks` |
| `host` | 这个转发经过的 Host 的地址 |
| `host_id` | 这个 Host 的 id，即 `GET /api/hosts` 返回的值。`test` 中为 `0` |
| `host_ssh_port` | 这个 Host 的 SSH 端口。同一个 NAT 后面的两个 Host 的 `host` 相同，靠它和 `host_id` 区分。`test` 中为 `0` |
| `local_port` | 这个转发打开的端口：服务端口开在 Host 上，本地转发和 SOCKS5 代理开在Tunnel Manager 服务器 |
| `since` | 第一次看到它没有连接的时间，UTC 的 RFC 3339；`up` 带的是它所对应的 `down` 的同一个时间 |
| `last_error` | 断开期间看到的最后一个错误 |
| `installation` | Tunnel Manager 服务器的主机名，用来区分多台 Tunnel Manager 服务器发到同一处的告警 |

**邮件是带同样字段的纯文本消息**，每个字段一行，写成 `名称: 值`，主题形如
`[tunnel-manager <installation>] DOWN: <kind> <local_port> on <host>`。主题保持只写地址，
让按这个主题写的邮件过滤规则继续生效；`host_id` 和 `host_ssh_port` 写在正文里。测试邮件只带
`event` 和 `installation`。连接安全默认是 465 端口的
`tls`，另有 `starttls`（587）和 `none`（25）；服务器不提供 STARTTLS 时 `starttls` 会失败。在界面上
选一个会把它的端口填进端口框，保存卡片之前什么都不会保存。登录方式默认是 `login`，另有 `plain` 和
`none`。除非邮件服务器就运行在 Tunnel Manager 服务器本身上，否则不会在没有 TLS 的连接上发送密码。
除非打开 `smtp_skip_verify`，否则会检查邮件服务器的证书；打开后，Tunnel Manager 服务器和邮件服务器之间的任何人都能读到
密码。每封邮件给 30 秒。
邮件服务器拒收某个收件人时，其余收件人照样收到邮件，被拒的收件人写在日志或测试按钮的结果里。

**告警发往哪里是加密保存的。** 邮件密码，以及 webhook URL、邮件服务器、它的端口、用户名和两个
地址，都先用[加密密钥](#加密密钥)加密再保存。等待时间、连接安全、登录方式和是否检查证书按原样
保存。

**webhook URL 和邮件密码只能写入。** `GET /api/settings` 以 `alert_webhook_url_set` 和
`smtp_password_set` 代替它们的值返回，保存响应的改动列表里所有加密保存的设置也都被遮住。保存时
不带其中之一或发送空值，保存的值不变；把 `alert_webhook_url_clear` 或 `smtp_password_clear` 设为
true 则删除它。

**改了邮件的发送目标，就要再给一次密码。** 保存着密码时，修改 `smtp_host`、`smtp_port`、
`smtp_username` 或 `smtp_security`，或者打开 `smtp_skip_verify` 的保存或测试，必须同时带上
`smtp_password`，否则以 `400` 和 `settings.smtp_password.required` 拒绝。不这样的话，一个请求体
就能写上别的服务器，让保存的密码发过去。这样的请求体如果关闭了登录或清除了密码，则改为删除保存
的密码。

**两个测试按钮立即发出一条 `test` 告警**：`POST /api/settings/alert/test-webhook` 和
`POST /api/settings/alert/test-smtp`。它们收的请求体和 `PUT /api/settings` 一样，叠加在已保存的
设置上，所以页面上的值可以在保存之前先试，而且什么都不保存。webhook 或邮件服务器没有接收告警时
返回 `502`，原因在 `error_args.reason` 里。

```bash
curl -s -b cookies.txt -X POST "$BASE/api/settings/alert/test-webhook" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"alert_webhook_url":"https://hooks.example.com/tunnel-manager"}'
```

**令牌测试新的地方还需要 `read`。** 测试从这台服务器直接连到请求体里的地址，并返回失败的原因，
从这个原因能看出那个地址上有没有东西在监听、是否用 TLS 应答、返回什么状态码。所以没有 `read` 的令牌
测试已保存的设置不发告警的地方时，会像保存时一样以 `403`（`auth.token.scope_missing`）被拒，
见[使用 API 令牌](#使用-api-令牌)；测试已保存的 webhook 和邮件服务器照常可以，失败时只告诉它是哪一类失败。同时带 `settings` 和
`read` 的令牌能探出这台服务器能到达的网络上哪些端口是开着的，这样的令牌只给你信任的自动化。

设置导出会把告警设置，包括 webhook URL 和邮件密码，以明文放进加密的文件里，和放 Host 的密码一样。

### 重启服务

Settings 页面上有一个 **Restart** 按钮，从脚本上做同一件事是 `POST /api/restart`。要让一项
需要下次启动才生效的设置生效，靠的就是它。API 会停止响应，每条隧道都会断开，恢复时再重建，
所以经过隧道的所有流量在重启期间都是中断的。它不像下面的卸载那样要账号密码：这里没有什么是不可挽回的。

响应先写出，进程大约三秒后才退出，这三秒是留给浏览器把“服务正在恢复”那个页面显示出来的时间。
之后的关闭按收到信号时的顺序进行：先排空 API 服务器，再排空重定向服务器，释放端口，停止调谐
循环，最后逐条断开隧道。这一切全部结束之后，进程才用同样的参数、同样的环境，原地重新运行程序。

**在这次关闭期间到达的停止请求优先。** 重启开始关闭之后，如果收到 SIGTERM 或 SIGINT，或者 Windows
服务控制管理器的停止请求，进程就按停止结束，不会再运行程序。

**还是同一个进程。** Unix 是替换一个正在运行的进程的映像，而不是另起一个，所以 PID 不变，
systemd 和 Docker 看不出发生过什么，没有东西被启动两次，也不会冒出第二个实例来抢端口。端口
在替换映像之前就释放了，因为接替它的程序过一会儿要绑定同一个端口。先把磁盘上的可执行文件换掉再
重启，运行的就是新的：文件是在那一刻读取的。

**Windows 没有 exec。** 在那里重启会结束进程，服务之所以能恢复，是因为服务控制管理器把它重新
启动：进程退出时报告一次失败（退出码 1），而 `-install` 写入的注册会在失败 5 秒后重新启动服务，
不管当天是第几次失败。用 `services.msc` 或 `sc stop` 停止的，以及下面的卸载，报告的是 0，
不会被重新启动。手动启动的进程不会恢复。两种响应里都带有 `comes_back`（是否会自己恢复）和
`in_place`（是否以同一个进程恢复），这样在按下之前页面就能说清 Tunnel Manager 服务器属于三种中的
哪一种，而 `GET /api/restart` 不做任何操作就能返回这个。

**由早先版本注册的 Windows 服务在重启后会一直停着。** 服务控制管理器只有在注册里这样写明时，才会
重新启动一个带着退出码报告已停止的服务，`sc qfailureflag tunnel-manager` 显示为
`FAILURE_ACTIONS_ON_NONCRASH_FAILURES: TRUE`，而本版本之前做的注册里没有这一项。再运行一次
`-install` 就会写入；从更新页面安装的更新也会运行 `-install`，效果相同。在那之前，那里的
`comes_back` 是 `false`，页面会提示服务可能一直停着。

会话存在内存里，所以随进程一起消失。服务恢复之后，页面会重新要求登录。

```bash
curl -s -b cookies.txt -X POST "$BASE/api/restart" \
  -H "X-CSRF-Token: $CSRF"
```

```json
{
  "success": true,
  "data": {
    "exit_in_sec": 3,
    "comes_back": true,
    "in_place": true
  }
}
```

### 服务起不来的时候

从前，一项能让进程无法启动的设置，写在一个你可以直接打开来改的文件里。现在它在数据库里，而能改它的那个页面，
是由那个无法启动的服务器提供的。`-reset-settings` 就是这种情况下的出路。

```bash
./tunnel-manager -db <path> -reset-settings
```

它把每一项设置都还原成默认值，打印改了什么然后退出。下一次启动使用默认值，Settings 页面也
就可以再次打开了。如果有本地转发或 SOCKS5 代理开着默认的 API 端口，下一次启动可能会在另一个
端口上监听，所以会用一条警告（`settings.default_port_held_by_forward` 或
`settings.default_port_held_by_socks`）指出它。

**还原的只有设置。** 注册的 Host、服务端口、账号和证书都在同一个数据库文件里，原样留着：什么
都不用重新注册，你也还是用现有的密码登录。

已保存的设置不符合上面的规则时，它会报错，并指出这个参数：

```text
fatal  failed to read the settings  {"error": "the stored settings are refused: invalid API port: 0.
       Start with -reset-settings to put every setting back to its default"}
```

保存的 API 端口被其他程序占用不属于这种情况：进程会在另一个端口上启动，并在日志里写出这个端口，
见[设置](#设置)。其他打不开端口的原因，比如没有权限却要开 1024 以下的端口，仍然会让启动结束。

## 更新

设置的“更新”标签页说明Tunnel Manager 服务器正在运行什么、最新发布是什么，并且可以安装该发布。

**读取的只有本仓库的发布。** 请求不带任何凭据，因为仓库是公开的；一个需要凭据的请求意味着，
按运维人员机器的方式根本够不到该发布。

### 查看

读取发生在计时器上，而不是打开页面时。两个人同时打开页面不会产生任何请求，他们看到的是上次查看
所得到的结果，以及那次查看的时间。**立即查看** 按钮会重新读取。

`update_check_enabled` 关闭计时器，`update_check_interval_hours` 决定多久触发一次。两者保存即生效：
把间隔从一天改成一小时，不会等完那个已经在走的一天。

**重启不会让间隔重新计算。** 每次查看，不论是计时器还是 **立即查看**，也不论读到了发布还是失败了，
都会把那个时间记在数据库文件旁边的 `update-check.last` 里，重启后的服务器从这个时间开始计算间隔。
每晚关机的服务器在间隔为一天时，依然每天查看一次；如果每次启动都重新计算，就永远不会查看。
文件不存在、读不了，或者里面的时间比时钟还靠后时，从启动时开始计算，第一次查看在启动后一个周期。

**上次查看得到的结果也会在重启后保留。** 它记在 `update-check.last` 中时间下面的第二行，启动时读回，
所以标签页在重启后照样说出重启前说的内容，并带上那次查看的时间：最新发布、失败、更新内容都是如此。
是否更新会与当时正在运行的版本重新比较，所以更新把那个发布装上之后，标签页不会再次推荐它，而是说
已是最新，更新内容也会按那个版本重新挑选。读回的结果不会开始安装：[不询问就安装](#不询问就安装)
只根据计时器刚刚查看的结果行动。像旧版本写的那样只有时间的文件，没有可以读回的内容。第二行读不回
来时会记在日志里，在下次查看之前，标签页会说还没有查看过。

**查看失败与已是最新并不相同**，页面会说明是哪一种。失败会作为失败保留并显示，而不是让上一次的
成功结果继续留在那里。

**读不成三个数字的标签绝不会被当作更新。** 比较只接受 `v3.8.1` 和 `3.8.1`：带后缀的标签、分成四段
的标签、是一个单词的标签，都会得到"无法判断"，页面如此说明，也绝不会因此开始安装。因为"更新"这个
答案本身就是替换一个正在运行的服务的可执行文件的依据。

### 更新内容

每次查看时，除了最新发布，还会读取发布列表：多一个请求，读取最新 30 个发布的更新内容。保留的是
与答案对应的更新内容：有更新的发布时，保留当前版本之后直到该发布的每一个发布的更新内容，从新到旧，
因为更新会带来其间每个发布带来的东西；当前版本已是最新时，保留当前版本自己的。草稿和预发布会被
排除，单个发布的更新内容超过 32 KiB 的部分会被截掉，落后超过 30 个发布的版本得到最新 30 个的更新
内容。`GET /api/update` 以 `notes` 返回它们，每一项有 `tag`、`published_at`、`body` 和 `url`；
没有时是空列表。

标签页在版本卡片正下方的 **更新内容** 卡片里显示它们：每个发布一个折叠项，只展开最新的一个；没有
更新时，是一个折叠着的项，说明当前版本的变化。卡片不会随发布数量变长，而是在卡片内滚动，每个折叠项
末尾有一个指向 GitHub 发布页面的链接。询问是否安装的窗口里有一个链接，会关闭窗口并展开这张卡片。
没有更新内容时就没有这张卡片。

**更新内容按发布原文以英文显示，** 与页面语言无关，并且作为文字显示：标题、列表项及缩进在列表项下的
子列表、用围栏包起来的代码块、表格、**粗体** 和 `代码` 会照样画出，其中任何内容都不会被当作 HTML
读取。http 和 https 地址，无论是直接写出、写在 `<` 和 `>` 之间还是写成
`[文字](地址)`，都会变成在新标签页打开的链接；
其他类型的地址（包括 `javascript:`）和带用户名的地址仍是文字。

发布列表读不了时，只会少了更新内容。最新发布照样读取、比较并提供安装，日志会说明为什么没有更新
内容。无法比较的版本之间没有发布，所以不会请求列表。

### 安装

只有在发布更新、并且本进程是由服务注册启动的情况下，才会给出按钮。它像卸载一样要求账户密码：它
替换可执行文件，并以一次重启收尾，而那会让所有隧道断开。

发布会放到那份注册所启动的可执行文件的位置上，所以用 `-bin` 装到别处的安装就在原处更新。

**它与 `-install` 所做的是同一件事，实际上它就是 `-install`。** 本程序会作为独立进程再次启动，并
带上该标志。一个进程无法在替换掉自己的文件之后再启动自己，所以这项工作交给一个尚未被替换的进程。
发布会被下载、与核对过签名并确认版本行和标签一致的 `SHA256SUMS` 比对、放到位，然后由服务管理器重启服务。
签名或版本行对不上的发布版本，安装到此为止。开发用构建是例外：它不校验签名，会在标签页的版本下方写明，
`GET /api/update` 也会答 `dev_build: true`。见[从源码构建](#从源码构建)。

**更新要么装上发布版本，要么什么都不装。** 在终端里敲的 `-install` 会改装当前运行文件的那些情况 -
开始签名之前做的发布版本，也就是没有 `SHA256SUMS.sig` 的、`SHA256SUMS` 里没有版本行的、比当前运行的版本旧的、没有 `SHA256SUMS` 或其中没有这个平台
那一行的、读不到或下载不下来的 - 更新都会停下。把那个文件放上去，放上的就是服务正在运行的同一个
版本：服务白白停下又重启，更新的发布版本仍然在那里，重启起来的进程过一个周期后又会找到它，
再开始同一次安装，于是服务每个周期都白白停下又重启一次。更新在停止服务之前就停下，所以服务继续运行原来的版本，原因留在更新标签页（见下文）和安装报告里。
安装报告在 systemd 上是日志（journal），其他地方是数据库文件旁边的 `logs/update-install.log`。因为没有
重启，[不询问就安装](#不询问就安装)的循环不会立刻再查，而是过一个周期之后再查。

**响应只说安装已开始，绝不说已完成。** 本该报告结束的那个进程，正是被重启的那个。页面会这样说明，
并提示在服务回来之后重新打开页面：角落里的版本才是真正生效的那个。

**失败的安装会在更新标签页上说明原因。** 由服务启动的安装失败时，会在放开 `install.lock` 之前，
把它结束时的错误写进数据库文件旁边的 `update-install.problem`。服务在安装结束后读取它，
`GET /api/update` 在下一次安装开始之前都会以 `install_problem` 答出它；没有可说的时候这个字段不出现。
按下安装的页面一拿到原因就停止等待，并在标签页上显示这个原因，而不是为一个不会改变的版本等满三分钟。
安装生效时服务会重启，之后应答的进程没有启动过安装，所以这个字段不会出现。
在停止服务之后才失败的安装会在退出时重新启动服务，而启动安装的那个进程那时已经不在了。
改由新启动的进程在安装放开 `install.lock` 之后、于启动时读取原因。重启会结束所有会话，
所以按下安装的页面会等满三分钟后重新加载，重新登录后更新标签页上就会显示原因。

如果本程序是以某人直接启动的方式运行，而不是注册的服务，按钮根本不会出现：`-install` 会去注册一个
服务，而此后没有东西会再次启动该进程。页面会在按钮的位置说明这一点，`POST /api/update/install`
返回 `409`。

API 也按给出按钮的同一条件判断。如果上一次查看没有找到更新的发布、标签无法比较，或者查看失败、尚未
运行过，`POST /api/update/install` 返回 `409` 和 `update.nothing_newer`，不会安装任何东西。`-install`
在最新的发布和正在运行的版本相同时也会把它放上，只有发布更旧或标签无法比较时才改用正在运行的文件，
所以照样继续的话，会把正在运行的版本再放一次，并为此断开所有隧道。

**一次只启动一个安装。** 按下按钮把安装交出去之后，再按一次，以及[不询问就安装](#不询问就安装)
的循环，都会得到 `409` 和 `update.install_running`，在那个安装结束之前什么都不会启动。顺利的安装以重启
结束，被拒绝或失败的安装会给下一次按下让路。在终端里输入的 `-install` 持有同一个锁（见
[作为服务安装](#作为服务安装)），也会得到同样的回答。锁在 30 分钟后仍被持有时，会视为安装已结束并记入
日志；这是安装各步骤时间上限之和的三倍。即便如此，第二个 `-install` 仍会被锁本身拒绝。

**卸载开始后不再启动安装。** 卸载通过密码核对之后（见[卸载](#卸载)），按下按钮会得到 `409` 和
`update.uninstall_running`，循环也什么都不会启动。按下的请求会在查看会话或令牌之前得到回答：用来核对
它们的数据库正在被关闭。此时放行的安装会重新建立数据目录、注册并启动服务，留下一个没有账号的安装。

### 不询问就安装

`update_auto_install` 除非在此开启，否则一直关闭。开启后，被读作更新的发布会在无人按下任何按钮的
情况下被安装。开启它要求 **Install** 所要求的账号密码，参见
[要求账号密码的更改](#要求账号密码的更改)。

**它触发时做的事就是让服务停机。** 无论发布在几点出现，那时所有隧道都会断开并重新建立。这是否可以
接受，取决于那些隧道上跑着什么、当时谁在依赖它们，而这是本程序无法判断的，也正是默认值把它留给运维
人员的原因。

上面所有条件同样适用：查看失败、无法比较的标签、并不更新的发布，都会被放过；tunnel-manager 不是注册服务的机器根本
到不了这一步。

**导出的配置会带上这个设置。** 从开启了它的 Tunnel Manager 服务器导出的文件，会在导入的地方同样把它开启；那里原本关闭时，导入会要求账号密码。参见
[导出与导入](#导出与导入)。

## 卸载

在 Settings 页面的“服务”标签页可以卸载 tunnel-manager。它会停止每条隧道，删除 tunnel-manager 保存的那些文件，
然后结束进程。从脚本上做同一件事是 `POST /api/uninstall`。

> **删除加密密钥是不可挽回的。** 每台 Host 的 SSH 密码都是用那把密钥加密的。事先备份的数据库
> 也无济于事：里面的密码依旧无法读取，每台 Host 都要连同密码在重新安装 tunnel-manager 之后重新注册。

| 会删除 | 进程由服务管理器运行时，还会删除 |
|--------|----------------------------------|
| 数据库文件，以及 SQLite 在旁边留的 `-wal` 和 `-shm` 文件 | 服务的开机启动，最先关掉 |
| 加密密钥文件 | **服务注册**：systemd unit、LaunchDaemon plist 或 Windows 服务 |
| 初始密码文件，如果它还在 | 服务注册启动的那个**程序文件** |
| 日志文件，以及旁边轮转后的日志文件 | **数据目录**，连同里面剩下的东西 |
| 更新在数据库文件旁边留下的文件，如果有的话：`update-install.problem`、`update-check.last` 和 `logs/update-install.log` | |

**用 `-install` 装的服务，卸载后的状态和运行 `-uninstall -purge` 一样**，随后马上可以用
`-install` 重新安装。用到的步骤和 `-uninstall` 相同，只差一点：不停止服务。处理这次请求的进程
就是那个服务，写出响应后片刻它会自己结束。

**手动启动或在容器里运行的进程，程序文件和目录都保留。** 没有谁注册过它，也就没有东西能说明
程序文件和数据库所在的目录属于一个安装：手动运行的可能是工作目录里编译出来的程序，数据库就在
启动时所在的目录里。只删除左栏里的文件。compose 文件请手动删除。

**账号密码会再问一遍**，并在动任何东西之前先核对。否则，一台无人看管的屏幕上留下的会话，
离这件事只有一次点击的距离，而密码正是路过的人给不出的。密码不对返回 `401`，什么也
不会被停止。

**卸载只跑一次。** 在密码能打开账号的调用里，只有第一个会继续往下走；同时发来的，或者在进程
结束前那几秒里发来的其余调用，返回 `409`，`error_code` 是 `uninstall.running`，什么也不会被
停止。这个位置要等密码核对过后才占，所以错误的密码不会占住它：在它之后或同时发来的正确密码
照样能走通。一个卸载正在进行时，每个 `POST /api/uninstall` 都会在查看会话或令牌之前返回
`409`，两者都没带的调用也一样：用来核对它们的数据库正在被关闭。

**安装进行时不卸载。** 由更新标签页或循环启动的更新安装正在进行时，或者在终端里输入的 `-install`
持有安装锁时，即使密码能打开账号，卸载也会返回 `409`，`error_code` 是 `uninstall.install_running`，
什么也不会被停止。安装在它自己的进程里继续进行，与这个进程无关，而它下载之后要做的，正是重新建立数据目录、
注册并启动服务。安装结束之后（无论是否以重启结束），再次发来的卸载会照常进行。

**卸载进行时也不安装。** 卸载在询问安装是否持有锁的同一步里自己拿下这套安装的锁，并一直持有到它的
进程结束，所以卸载进行时在终端里输入的 `-install` 会被拒绝，什么都不碰（见[作为服务安装](#作为服务安装)）。
在 Windows 上，它在把服务从系统中删除之前放开这把锁，因为一个仍被打开的文件会让数据目录留到系统下次重启。
不是因为安装持有、而是因为别的原因拿不到这把锁时，会以 `uninstall.install_lock_failed` 写进日志，并在没有锁的
情况下继续卸载，因为安装同样拿不到这把锁。

顺序是有讲究的，而且固定：先停止调谐循环，因为它是会重新启动隧道的那个；然后逐条断开隧道，
这样远端主机上不会留下无人管理的监听；再关闭数据库、删除文件；再把服务从系统中删除；再写出响应；
进程大约三秒后结束，好让浏览器有时间收到它。

**服务在最后一步删除**，在删除文件之后、写出响应之前：

| | 开机启动 | 服务注册 | 程序文件 |
|---|----------|----------|----------|
| Linux | `systemctl disable tunnel-manager.service`，不带 `--now` | 删除 unit 文件，再运行 `systemctl daemon-reload` | 删除 |
| macOS | `launchctl disable system/io.github.jollaman999.tunnel-manager` | 删除 plist。不用 `bootout`，因为它会在写出响应之前把进程停掉；所以 launchd 在下次开机前会一直留着一个没有进程的 job，`-install` 在加载新的 plist 之前会先把它卸掉 | 删除 |
| Windows | 把服务的启动类型设为禁用 | `DeleteService`。正在运行的服务只会被标记为待删除，进程结束后由服务控制管理器删除 | 正在运行的进程的映像无法删除，所以交给 Windows 在下次重启时删除 (`MoveFileEx`) |

数据目录会先按 `-purge` 的方式检查，再连同里面的东西一起删除。装着不止这个安装的目录
（磁盘的根目录、`/var/lib`、家目录）会保留，原因写在响应里。

删不掉的会连同原因一起告知，其余的照样删除。只有一个例外：服务注册还在时，程序文件也保留。
运行 `-uninstall` 的正是这个程序，而删除剩下的注册的正是 `-uninstall`。

**服务管理器不会再把它拉起来。** 在服务注册被删除之前，以及在 macOS 和 Windows 上进程结束之前，
服务管理器可能在几秒后用空数据库和新的初始密码把 tunnel-manager 再启动一次。所以进程按
`-install` 写的注册里标明“不要再拉起”的那一种方式结束：

| | 进程怎么结束 | 服务注册里写的是什么 |
|---|--------------|----------------------|
| Linux | 退出码 5 | `Restart=always` 旁边的 `RestartPreventExitStatus=5` |
| macOS | 退出码 0 | `SuccessfulExit` 为 false 的 `KeepAlive`：只在没有成功退出时才重新拉起 |
| Windows | 服务报告自己以退出码 0 停止 | 重启动作，只对崩溃和以非 0 退出码的停止生效，对这一种不生效 |

在 macOS 上，不只是这一种情况，凡是以 0 退出的都不会再被拉起。用 `kill` (SIGTERM) 停下的进程
以 0 结束关闭流程，在 `launchctl kickstart` 或下次开机之前一直停着。失败、崩溃和 `kill -9`
仍然会被重新拉起。

- **以前的版本写的服务注册，在没能删除时可能会把它拉起来。** 上面那几行是从写入它们的版本起才进到
  注册里的。再运行一次 `-install` 会换成现在的注册；在更新页面安装的更新也会运行 `-install`，效果一样。
- **Docker Compose 会把容器再拉起来。** compose 文件里的 `restart: always` 不论以什么结束都会
  重新拉起，所以卸载完成后请运行 `docker compose down`。
- **在 Windows 上，请在进程结束之后再重新安装。** 在那之前服务注册还占着这个名字。程序文件和交给
  下次重启的数据目录会在那次重启时按路径删除，但 `-install` 会撤回这些删除预约，所以在重启之前
  安装，也不会被那次重启删掉。

在重启真正执行前等待的那几秒里按下卸载，卸载会取代重启：进程按卸载的方式结束，不会再运行程序。

**有卸载正在进行时，停止会等它结束。** 卸载正在断开隧道或删除文件时，如果进程收到停止请求，或者
先前请求的重启开始执行，进程会等卸载结束并写出响应之后才退出。从停止请求算起最多等 75 秒，短于
systemd 单元给停止的 90 秒。超过这个时间，它会在日志里写下 `shutdown.uninstall_timed_out`，留着没删完的
东西退出。对用 `-install` 注册的服务，剩下的用 `-uninstall -purge` 删除，服务注册已经删掉时再用 `-db`
指明数据库；手动启动的进程留下的东西要手动删除。如果在那之前强行结束进程，卸载也会就此中断：
macOS 26 不管服务注册里写了多长时间，60 秒后就会强行结束进程；
`docker stop` 在没有用 `-t` 给出更长时间时，10 秒后就会强行结束进程。

```bash
curl -s -b cookies.txt -X POST "$BASE/api/uninstall" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"password":"<your-password>"}'
```

```json
{
  "success": true,
  "data": {
    "removed": [
      { "path": "/var/lib/tunnel-manager/tunnel-manager.db", "what": "the database" },
      { "path": "/var/lib/tunnel-manager/keys/tunnel-manager.key", "what": "the encryption key" },
      { "path": "/var/lib/tunnel-manager/logs/tunnel-manager.log", "what": "the log file" }
    ],
    "failed": [],
    "service": {
      "state": "disabled",
      "registration": { "path": "/usr/lib/systemd/system/tunnel-manager.service", "state": "removed" },
      "executable": { "path": "/usr/local/bin/tunnel-manager", "state": "removed" },
      "data_dir": { "path": "/var/lib/tunnel-manager", "state": "removed" }
    },
    "exit_in_sec": 3
  }
}
```

无法删除的文件会连同原因一起列在 `failed` 里，留在磁盘上由你处置。它不会阻止其余的步骤，
所以不会因为一个删不掉的文件把数据库和密钥也留在原地。

**日志文件最后删除，删除之前先关闭。** 在那之前卸载做过的事都写在日志文件里，关闭之后的日志只
输出到控制台：systemd 下是 journal，Windows 服务则哪里都不留。Windows 不删除打开着的文件，正是
这个打开着的日志文件让日志文件和数据目录都留了下来。在 Linux 和 macOS 上打开着的文件照样会被
删除，关闭它不会带来任何看得见的变化。

**在 Windows 上，还被别的程序打开着的文件会在下次重启时删除。** 跟着读日志的查看器、检查文件的
杀毒软件打开着它，关闭之后它也还在。这样的文件会交给 Windows 在下次重启时删除（`MoveFileEx`），
并带着 `"at_reboot": true` 列在 `removed` 里。数据目录里剩下的东西也一样交出去，这时
`service.data_dir` 为 `removed_at_reboot`。

`service.state` 说明开机启动变成了什么样：

| `state` | 含义 |
|---------|------|
| `disabled` | 这个进程所属的服务开机时不再启动。其余部分怎样了，看下面三项 |
| `none` | 没有服务管理器在运行这个进程。服务相关的东西都没动，程序文件和数据目录保留 |
| `disable_failed` | 没能关掉，或者没能向服务管理器问清这个进程是不是它的服务。原因在 `service.error` 里。后一种情况下没有下面那几项，服务相关的东西都没动；下次开机可能会用新的初始密码启动一个空的安装，请运行 `-uninstall` |

`service.registration`、`service.executable` 和 `service.data_dir` 只在这个进程就是那个服务时出现，
各自带着所指的 `path` 和 `state`：

| `state` | 含义 |
|---------|------|
| `removed` | 已删除。服务注册删除后，不论 `service.state` 是什么，开机启动也一起没了 |
| `removed_at_reboot` | 在 Windows 上于下次重启时删除：程序文件，以及还留着被别的程序打开的文件的数据目录 |
| `failed` | 没能删除。原因在 `error` 里，剩下的由 `-uninstall` 删除 |
| `kept` | 有意保留，原因在 `error` 里：服务注册还在时的程序文件，或者 `-purge` 也会拒绝的数据目录 |

## 在脚本里调用 API

**`/api` 下面的每条路径都需要会话，而带着会话 cookie 的每个请求，包括 `GET`，还需要会话密钥。**

1. 用用户名和密码调 `POST /api/login`。把它设下的 cookie 留着。走 HTTPS 时它叫
   `__Host-tm_session`，走明文 HTTP 时叫 `tm_session`。`__Host-` 是告诉浏览器这个 cookie
   只属于这台主机的记号，而浏览器只在标了 `Secure` 的 cookie 上接受这个名字，所以关掉了
   HTTPS 的机器拿到的是不带前缀的名字。cookie jar 会把来的那个原样存下来，脚本不需要知道是
   哪一个。登录设下的 cookie 只有会话 cookie 这一个。
2. 从响应里取出 `data.csrf_token`。这就是会话密钥，除了登录的响应，哪里都不会给出它，
   cookie 里也没有。在**每一个**请求上，包括 `GET`，作为 `X-CSRF-Token` 头发出去。
3. 响应里的 `data.device` 也要留着，一次运行接着一次运行地保存。这是设备值，同样不在任何
   cookie 里。下一次登录时把它作为 `X-TM-Device` 头带上，那次登录就不会被账号的封锁挡住，
   见[登录失败的限制](#登录失败的限制)。初始化和 `PUT /api/account` 会回一个新的，用它替换
   保存着的那个。
4. 只带会话 cookie 而没有密钥，或者带的不是这个会话的密钥的请求，和没有会话的请求一样，
   返回 `401 Authentication required`。只凭 cookie 就接受的只有 `POST /api/logout`。

**让会话 cookie 单独什么都做不了的，就是这个密钥。** cookie 不带端口（RFC 6265 第 8.5 节）：
浏览器会把会话 cookie 发往访问 Tunnel Manager 所用主机名的每一个端口，所以同一主机名另一个
端口上的服务能从收到的请求里读到它。密钥不在 cookie 里，界面把它放在浏览器的本地存储
（local storage）里，而浏览器按端口分开保存本地存储，所以那个服务拿到的 cookie 什么也打不开。
在同一个地址上刷新或者开新标签页，登录状态都还在。

同一个头也挡住跨站请求伪造（CSRF）：别的站点让你的浏览器带着你的 cookie 发请求。那个站点读不到
你登录的响应，也设置不了这个头。

**同一个主机名上跑着你不信任的服务时，它仍然能收到 cookie，也能设置同名的 cookie。** 任何
cookie 属性都挡不住这一点，`__Host-` 前缀只挡得住别的主机名和明文 HTTP 改写它们。它用不了
会话，但能让浏览器退出登录。这种情况下给 Tunnel Manager 一个专用的主机名。

服务器根本不发 `Access-Control-Allow-Origin` 头。那是浏览器施加在页面上的规则，不是这台
服务器做的检查，所以 `curl`、脚本和服务器之间的调用都不受影响；在另一个源上的页面则不行。

下面的例子是一个完整的会话。它用了一个 cookie jar 文件：`-c` 写入服务器设置的 cookie，`-b` 把
它们发回去。

```bash
BASE=https://127.0.0.1:8888

# 证书是自签的，所以告诉 curl 去哪里找它。Settings 页面按 PEM 显示证书；
# 换成每次调用都加 -k 则是跳过检查。
# 见 [HTTPS 与证书](#https-与证书)。
export CURL_CA_BUNDLE=tm-cert.pem

# 1. 登录。-c 把会话 cookie 按回来的名字存进 cookies.txt。
# device.txt 是上一次运行保存的设备值，没有就发出空值。
curl -s -c cookies.txt -X POST "$BASE/api/login" \
  -H 'Content-Type: application/json' \
  -H "X-TM-Device: $(cat device.txt 2>/dev/null)" \
  -d '{"username":"operator","password":"<your-password>"}' > login.json

# {"success":true,"data":{"setup_required":false,"csrf_token":"<token>","device":"<device value>"}}

# 2. 从响应里取出会话密钥，把设备值存下来给下一次运行用。
CSRF=$(python3 -c 'import json; print(json.load(open("login.json"))["data"]["csrf_token"])')
python3 -c 'import json; print(json.load(open("login.json"))["data"]["device"])' > device.txt

# 3. 读操作要 cookie 和这个头。
curl -s -b cookies.txt -H "X-CSRF-Token: $CSRF" "$BASE/api/status"

# 4. 写操作也一样。
curl -s -b cookies.txt -X POST "$BASE/api/host" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"address":"192.0.2.10","port":22,"user":"ubuntu","password":"<host-password>","description":"example"}'

curl -s -b cookies.txt -X POST "$BASE/api/service-port" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"service_address":"198.51.100.20","service_port":8080,"local_port":18080}'

# 5. 脚本结束时退出登录。
curl -s -b cookies.txt -X POST "$BASE/api/logout" -H "X-CSRF-Token: $CSRF"
```

第一次登录时，用空用户名和初始密码登录，然后先完成初始化再做其他操作。`initial-password`
就在数据库文件所在的目录里。

```bash
curl -s -c cookies.txt -X POST "$BASE/api/login" \
  -H 'Content-Type: application/json' \
  -d "{\"username\":\"\",\"password\":\"$(cat initial-password)\"}" > login.json

CSRF=$(python3 -c 'import json; print(json.load(open("login.json"))["data"]["csrf_token"])')

curl -s -b cookies.txt -X POST "$BASE/api/setup" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"username":"operator","password":"<your-password>"}' > setup.json

# 登录给的设备值是用初始密码签名的，改存初始化回的那个。
python3 -c 'import json; print(json.load(open("setup.json"))["data"]["device"])' > device.txt
```

可能出现的错误，以及它们的形式：

| 响应 | 是什么意思 |
|------|------------|
| `401 Authentication required` | 没有发送会话 cookie，会话已经过期，或者没带 `X-CSRF-Token` 头、带错了。把登录响应里的 `data.csrf_token` 发过来，或者重新登录。 |
| `403 The account setup is not finished...` | 账号还没有用户名。先调 `POST /api/setup`。 |
| `401 Invalid username or password` | 登录被拒。它故意不说是两者中的哪一个错了。 |
| `400 The settings are refused: ...` | 某项设置违反了上面的规则。没有保存任何内容。 |
| `400 The field ip was renamed to address. Send address instead` | 请求体仍用 v3.14.0 之前的名字（`ip`、`service_ip` 或 `target_ip`）写字段，`error_code` 是 `request.field_renamed`。没有保存任何内容。 |
| `401 The password does not open this account` | 卸载时密码错误。没有停止任何隧道，也没有删除任何文件。 |
| `409 Another uninstall is already under way...` | 另一个卸载先通过了密码核对，正在进行，`error_code` 是 `uninstall.running`。这次调用没有停止任何隧道，也没有删除任何文件；进程会在几秒后由另一个卸载结束。 |
| `409 An install of an update is running...` | 在更新安装进行时请求了卸载，`error_code` 是 `uninstall.install_running`。没有停止任何隧道，也没有删除任何文件。安装结束时服务会重启，等页面重新响应后再发一次。 |

每个响应的结构都一样：`{"success":true,"data":...}` 或 `{"success":false,"error":"..."}`。
拒绝的响应还多两个字段：`error_code` 是这次拒绝的名字，`error_args` 包含填入那句话的值，
用的就是句子里的名字，没有值时不出现。不管页面是哪种语言，`error` 都是那句英文，所以一直在
读它的脚本照样能运行；页面翻译的是代码，脚本也应该判断代码而不是文字。

```json
{
  "success": false,
  "error": "No such service port: 99",
  "error_code": "assignment.service_port.not_found",
  "error_args": { "ids": "99" }
}
```

### 使用 API 令牌

独立运行的脚本，比如监控检查或部署脚本，不必保存密码和 cookie 文件。**在设置页面创建 API
令牌，用 `Authorization: Bearer <token>` 发送。** 带令牌的请求既不需要会话 cookie，也不需要
`X-CSRF-Token`：浏览器不会自己加上这个头，所以带这个头的请求是持有令牌的一方自己写的。

令牌只在创建时显示一次。Tunnel Manager 服务器只保存令牌的 SHA-256，丢失的令牌无法再次显示，请吊销后重新创建。

令牌只能访问创建时所选权限范围对应的路径：

| 权限范围 | 开放的内容 |
|----------|------------|
| `read` | 除 `GET /api/account` 以外的所有 `GET`。默认勾选 |
| `hosts` | `POST /api/host`，`PUT` 和 `DELETE /api/host/:id` |
| `tunnels` | `/api/service-port` 的 `POST`、`PUT`、`DELETE`，`PUT /api/host/:id/service-port`，`POST /api/host/:id/reconnect`，`/api/host/:id/local-forward` 的 `POST`、`PUT`、`DELETE` |
| `host-keys` | `POST /api/host/:id/host-key`，`POST /api/host-key` |
| `settings` | `PUT /api/settings`，`POST /api/settings/alert/test-webhook`，`POST /api/settings/alert/test-smtp`，`POST /api/certificate/renew`，`PUT /api/certificate`。要让告警发往新的地方，还需要 `read` |
| `transfer` | `/api/export/*`，`/api/import/*`。`POST /api/import/settings` 还需要 `settings` |
| `operations` | `POST /api/restart`、`/api/update/check`、`/api/update/install`、`/api/uninstall`、`/api/logs/clear` |

**`POST /api/import/settings` 同时需要 `transfer` 和 `settings`。** 文件用发送方自选的密码加密，
且只有会降低 Tunnel Manager 服务器保护的文件才要求账号密码，若只凭 `transfer` 就能调用，令牌就能导入自己制作的文件，改掉 `settings` 所保护的其余全部设置。
缺少其中任何一个的令牌会收到 `403`，其中写明缺少的权限范围。

**没有 `read` 的令牌不能让告警发往新的地方。** 告警里有 Host 的地址、SSH 端口和 id、转发打开的端口
以及最后一次错误，这些正是 `read` 所保护的。所以 `PUT /api/settings` 或 `POST /api/import/settings`
若在原本为空时设置或替换 `alert_webhook_url` 或 `smtp_host`，在 `smtp_host` 不变时修改 `smtp_port`，
往 `smtp_to` 里加地址，或在原本为空时设置或替换 `smtp_from`，还需要 `read`。邮件服务器可能把投递
不了的告警连同告警内容退回给发件地址，所以 `smtp_from` 也算在内。只有大小写不同的地址算作另一个地址，
只差前后空格的不算修改。没有它时，在要求账号密码之前就以 `403`
（`auth.token.scope_missing`，权限范围为 `read`）拒绝，请求体里的设置一个也不保存。删除 webhook、
邮件服务器、收件地址或发件地址，按已保存的值原样再发，以及其他设置，都不需要 `read`；会话不受这条规则限制。
两个测试按钮在各自测试的那一侧也受这条规则限制：`test-webhook` 看 `alert_webhook_url`，`test-smtp` 看
`smtp_host`、`smtp_port`、`smtp_to` 和 `smtp_from`。测试告警不含 Host 的信息，但失败的测试返回的原因能看出发往的地方
有什么在监听，而邮件服务器投递不了的邮件会退回发件地址；测试已保存的地方不需要 `read`。

`GET` 和 `PUT /api/account`、`/api/token`、`POST /api/setup` 和 `POST /api/logout` 不对任何权限范围开放：
令牌不能读取或修改账号信息，不能再创建令牌，也不能换成会话。像卸载这样需要再次输入账号密码的调用，
用令牌调用时仍然要输入密码。

**对没有 `read` 的令牌，修改的响应不返回要靠读取才能得到的信息。** 修改的响应本来是修改后的整行或全部设置，
里面有请求没有发送的值。照此下去，被 `GET /api/host/:id` 拒绝的令牌也能用请求体为空的
`PUT /api/host/:id` 读出所有 Host。所以对不带 `read` 创建的令牌，`POST /api/host`、
`PUT /api/host/:id`、`POST /api/host/:id/host-key`、`POST /api/service-port` 和
`PUT /api/service-port/:id` 的 `data` 里只有 `id`，`POST /api/host/:id/local-forward` 和
`PUT /api/host/:id/local-forward/:number` 只有 `host_id` 和 `number`，`PUT /api/settings`、
`POST /api/import/settings`、`PUT /api/host/:id/service-port`、`POST /api/host/:id/reconnect`、
`POST /api/update/check`、`POST /api/update/install`、`POST /api/restart` 和 `POST /api/logs/clear` 的响应不带 `data`。
向 `POST /api/host/:id/host-key` 或 `POST /api/host-key` 发送和在等的那个不一样的指纹时，仍以同样的
`host.host_key.fingerprint_changed` 和状态码拒绝，但 `error_args.waiting` 里放的不是指纹，而是
`error_args.waiting_code` 所指的短语：在等的密钥列表属于读取的信息，核对指纹是为了只让看过密钥的人批准。
`POST /api/host`、`PUT /api/host/:id`、`POST /api/host/:id/local-forward`、
`PUT /api/host/:id/local-forward/:number`、`PUT /api/settings` 或 `POST /api/import/settings`
要用的端口已被其他 Host 的本地转发或 SOCKS5 代理打开时，仍以同样的代码和状态码拒绝，但 `error_args.host`
用 id 而不是地址指出那台 Host；若是本地转发，`error_args.target` 里放的不是转发目标，而是
`error_args.target_code` 所指的短语。`data` 里的 `host_address`、`target_address` 和 `target_port`
为空，移动转发或代理时要用的编号、Host id 和端口照常保留。以 `host.delete.used_as_jump` 拒绝的
`DELETE /api/host/:id` 只在 `host_ids` 里用 id 指出经过它的那些 Host，`error_args.hosts` 里放的不是地址，
而是 `error_args.hosts_code` 所指的短语，
`data` 里每台 Host 只有 `id`，`address` 和 `port` 为空。
对已保存的 webhook 或邮件服务器的 `POST /api/settings/alert/test-webhook` 或
`POST /api/settings/alert/test-smtp` 失败时，照样以 `settings.alert_test.failed` 和 `502` 应答，但
`error_args.reason` 里只说是哪一类失败，这一类由 `error_args.reason_code` 指出：`settings.alert_test.reason.`
后面接 `refused`、`timed_out`、`no_route`、`name_not_resolved`、`tls`、`status`、`reply` 或 `withheld`，
webhook 返回的状态码或邮件服务器返回的应答码放在 `error_args.status` 里。连接失败的地址和端口（包括
webhook 重定向去的地方）、收件地址，以及证书或服务器说的话都会透露告警发往哪里，而这正是
`GET /api/settings` 对这个令牌隐藏的内容。
`POST /api/logs/clear` 没能清空文件时，照样以 `logs.clear.failed` 和 `500` 应答，但 `error_args.path` 和
`error_args.reason` 里放的不是日志文件的位置和系统给出的原因，而是 `error_args.path_code` 和
`error_args.reason_code` 所指的短语。
`PUT /api/settings` 或 `POST /api/import/settings` 因密钥文件路径上已有别的东西而被拒绝时，
`POST /api/update/check` 失败时，以及 `POST /api/update/install` 无法开始安装时，`error_args.reason` 里放的
同样是 `error_args.reason_code` 所指的短语：原本的原因会带出数据目录或可执行文件的路径，或者对外连接所经过的
代理或域名服务器的地址。原因会记在日志里。
修改本身照常进行，会话和带 `read` 的令牌收到的仍是整行或全部设置。

令牌的有效期是 30、90、365 天或永不过期，默认 90 天。**修改账号的用户名或密码会吊销每个令牌**，
见[修改用户名和密码](#修改用户名和密码)，所以改了其中任何一个之后，脚本都需要一个新令牌。用令牌
做的修改会以令牌名称记入日志。

```bash
TOKEN=tm_...

# 读取需要 read 权限范围。
curl -s -H "Authorization: Bearer $TOKEN" "$BASE/api/status"

# 修改需要对应领域的权限范围，不需要 X-CSRF-Token。
curl -s -X POST "$BASE/api/host" \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"address":"192.0.2.10","port":22,"user":"ubuntu","password":"<host-password>"}'
```

也可以用会话调用 `POST`、`GET`、`DELETE /api/token` 来创建、列出和吊销令牌。`POST /api/token`
收 `name`、`scopes`、`expires_in_days` 和 `account_password`，也就是再问一次的账号密码：令牌在有效
期内不用密码就能打开它的权限范围所打开的东西，所以只有一个打开的会话不足以创建令牌。空的
`account_password` 以 `400` 拒绝，打不开账号的以 `401` 拒绝，这种情况太多则以 `429` 拒绝，用的是和
登录相同的计数器。

```bash
curl -s -b cookies.txt -X POST "$BASE/api/token" \
  -H "X-CSRF-Token: $CSRF" -H 'Content-Type: application/json' \
  -d '{"name":"monitoring","scopes":["read"],"expires_in_days":90,"account_password":"<the password of your account>"}' |
jq -r '.data.token'
```

| 响应 | 含义 |
|------|------|
| `401 The API token is not one this server made, or it was revoked` | 令牌错误或已被吊销。错误的令牌和登录失败一样按来源地址计数，15 分钟内 5 次会把该地址挡 5 分钟，期间该地址的登录和错误令牌都得到 `429`。正确的令牌既不计数，也不会被挡。 |
| `401 The API token ran out at ...` | 令牌已过期，请重新创建。 |
| `403 The API token was not made with the ... scope` | 令牌没有这个路径所需的权限范围。 |
| `403 ... cannot be reached with an API token` | 这个路径不对任何令牌开放，请使用会话。 |

### 指标

**`GET /api/metrics` 以 Prometheus 文本格式返回。** Prometheus、telegraf 等能读这种格式的采集工具
可以直接采集。它和其他读取一样：带 `read` 权限范围的令牌可以访问，已登录的浏览器也能打开。

| 指标 | 含义 |
|------|------|
| `tunnel_manager_info{version}` | 版本，值恒为 `1` |
| `tunnel_manager_forwards{kind,status}` | 按状态统计的运行中转发数。`kind` 为 `service_port`、`local_forward` 或 `socks`。前两种里 `connected`、`reconnecting`，以及加上 `jump_host_disabled` 的 `error` 相加，等于 `GET /api/status` 返回的计数 |
| `tunnel_manager_forwards_desired{kind}` | 截至上一轮调谐应当运行的数量，即按种类拆开的 `GET /api/status` 的 `desired_tunnels` |
| `tunnel_manager_forward_up{kind,host,host_id,local_port,remote}` | 运行中的转发已连接为 `1`，否则为 `0`。每个运行中的转发一条时间序列，已关闭的转发没有 |
| `tunnel_manager_forward_retries{kind,host,host_id,local_port}` | 该转发自上次连上以来的重试次数 |
| `tunnel_manager_host_keys_waiting{reason}` | 等待批准 Host 密钥的 Host 数，`unapproved` 或 `mismatched` |
| `tunnel_manager_host_info{host,host_id,description}` | 每台 Host 的描述，值恒为 `1`，按 `host_id` 关联 |

`host` 是 Host 的地址，`host_id` 是 Host 的 id。可能有地址相同、只有 SSH 端口不同的 Host，
所以关联和分组请用 `host_id`。从没有 `host_id` 的版本升级后，这三个指标会多出这个标签，
时间序列按新的标签组合重新开始；按 `host` 过滤的查询照常可用。

如果没有注册自己的证书，用的就是自签名证书，请把设置页面上的 PEM 交给采集工具。这张证书签给
`localhost`、Tunnel Manager 服务器主机名以及各网卡上的地址，请用其中之一来采集。Prometheus 的 `scrape_config`：

```yaml
scrape_configs:
  - job_name: tunnel-manager
    scheme: https
    metrics_path: /api/metrics
    authorization:
      type: Bearer
      credentials_file: /etc/prometheus/tunnel-manager.token
    tls_config:
      ca_file: /etc/prometheus/tunnel-manager.pem
    static_configs:
      - targets: ["tm.example.com:8888"]
```

telegraf：

```toml
[[inputs.prometheus]]
  urls = ["https://192.0.2.10:8888/api/metrics"]
  bearer_token = "/etc/telegraf/tunnel-manager.token"
  tls_ca = "/etc/telegraf/tunnel-manager.pem"
```

## OpenAPI 与 Swagger UI

**用浏览器打开 `https://<这台服务器>:8888/ui/api-docs/`。** 下面表里的每个调用都在那一页
上，连同它接受的字段和给出的回答，每个调用上的 **Try it out** 按钮会向这台服务器发出真实
的请求。

这一页和那些界面一样来自二进制本身。画它不需要从网络上取任何东西，所以在一台只能连到这台
服务器、别处都到不了的机器上也能打开。页面本身不需要会话：它显示的内容对每台机器都一样，
而且就写在你正在读的这份文档里。需要会话的是它发出的那些调用。

**那些请求是真的。** 在那一页上按 `POST /api/uninstall` 会卸载 tunnel-manager，按
`DELETE /api/host/{id}` 会把 Host 删掉。按钮后面没有演练场。

### 在那一页上登录

**已经在界面上登录过的浏览器，在这里也是登录着的。** 这一页和界面来自同一个地址，所以浏览器
发来的是同一个会话 cookie；这一页从界面存放会话密钥的地方读出密钥，在发往这台服务器的每个
调用上，包括 `GET`，作为 `X-CSRF-Token` 头带上。界面保存的设备值也作为 `X-TM-Device` 头一起
带上，所以从这一页发的登录和从界面发的一样，不会被账号的封锁挡住。不需要粘贴任何东西。

否则，找到 `POST /api/login`，按 **Try it out**，把用户名和密码填进请求体，按 **Execute**。
回答设下的 cookie 由浏览器保存，回答里的 `data.csrf_token` 和 `data.device` 由这一页放到界面
存放它们的同一个地方。所以之后的调用都会带着密钥发出去，另一个标签页里的界面也用同一个会话
登录着。从这一页发的初始化和 `PUT /api/account` 也同样保存回答里的设备值。在这一页上调
`POST /api/logout` 会把密钥删掉，设备值留着。

在页面顶部的 **Authorize** 里粘贴的密钥，会在声明了它的调用上代替这一页保存的密钥发出去。
没带与会话相符的密钥发出去的调用会收到 `401 Authentication required`，和脚本因为同样的原因
收到的是同一个拒绝。见[在脚本里调用 API](#在脚本里调用-api)。

### 描述文件

这一页是根据一份描述 `/api` 下每条路径的文件画出来的。它是 OpenAPI 2.0，从源码生成、提交
进仓库、并编进二进制，所以下面这两处是同一个文件：

| 在哪里 | 读什么 |
|--------|--------|
| 仓库里 | `internal/web/static/openapi.json` |
| 运行中的服务器 | `https://<这台服务器>:8888/ui/openapi.json` |

```bash
curl -sk https://127.0.0.1:8888/ui/openapi.json > openapi.json
```

这个也不需要会话。仓库里有一个测试：路由里注册了描述文件里没有的路径，或者描述文件里留着
没有任何路由回答的路径，它都会失败，所以两边不会悄悄对不上。

### 放进工具里

**Postman**：*Import*，选这个文件，每个调用都会变成集合里的一个请求。**Insomnia**：
*Import From* → *File*。两个都不会替你登录。先调 `POST /api/login`，之后 cookie 就留在
客户端里了；每个调用都要加上 `X-CSRF-Token` 头，值就是登录回答里的那个密钥。描述文件把这个头
声明成了名为 `CSRFToken` 的 API key，所以会读安全定义的工具会给你一个填它的地方。要不被账号的
封锁挡住，就在登录时把上一次登录的 `data.device` 作为 `X-TM-Device` 头带上。

**生成客户端**：`openapi-generator` 直接就能读这个文件。

```bash
openapi-generator-cli generate -i openapi.json -g python -o ./client
```

生成出来的代码知道路径、请求体和回答，但不知道会话在 cookie 和头里。把它所基于的那个 HTTP 库
的 cookie 保存打开，并在每个调用上加 `X-CSRF-Token` 头，否则登录之后的每个调用都会收到 `401`。

## API 接口

`/api` 下面的一切都需要会话，只有 `POST /api/login` 和 `GET /api/setup` 例外。带着会话
cookie 的每个请求，包括 `GET`，还需要 `X-CSRF-Token` 头，只有 `POST /api/logout` 例外。带 API 令牌的请求两者都不需要，见[使用 API 令牌](#使用-api-令牌)。

### 分页

`GET /api/host`、`GET /api/service-port` 和 `GET /api/status` 一次返回一页。一次返回全部的列表会
随保存的内容一起增长：响应本身、构造它用的内存、容纳它的页面，都随行数增长，而这些没有一个
是一眼能看完的。

| 参数 | 默认值 | 收什么 |
|------|--------|--------|
| `page` | `1` | 页码，从 1 数起。小于 1 当作 1，超过最后一页的页码返回的是**最后一页**，而不是报错 |
| `size` | `10` | 一页放多少行。只能是 `10`、`20`、`30`、`50` 和 `100` 之一；其他值返回 `400` |

超过末尾的页码不算错，是因为页面打开着的时候行会被删除：客户端停在的那一页，等它再请求一次时
可能已经不在了，那里报错会让本该显示剩余行的页面变成空白。一个什么都没存的列表，就是第 1 页
加一个空的 `items`。

`size` 只从那个清单里取，而不是任意数字，因为可以随意指定大小就等于可以要求把所有行放进一个
响应里，而分页正是为了防止这件事。

**`/api/host` 和 `/api/service-port` 的结构变了。** `data` 从前是行的数组，现在是一个包含
这一页的对象：

```json
{
  "success": true,
  "data": {
    "items": [ "..." ],
    "total": 25,
    "page": 2,
    "size": 10
  }
}
```

`items` 是这一页，`total` 是一共有多少行，`page` 和 `size` 是实际返回的页码和页大小，
它们不总等于请求要的。原来读 `data[0]` 的客户端，现在读 `data.items[0]`。

`GET /api/host/:id/local-forward` 原来也用这样的数组返回这台 Host 的全部本地转发，现在收 `page` 和
`size`，并用这个形状作答，见[一台 Host 的本地转发](#一台-host-的本地转发)。

`/api/status` 本来就是个对象。`tunnels` 现在是状态行的一页，两种转发同在一个列表里，`page`
和 `size` 排在它旁边，而**计数是对所有行算的，不是对这一页算的**：它们说的是Tunnel Manager 服务器在做什么，
不是眼前这一页上有什么。

```bash
# 二十台一页的 Host 的第二页，以及状态行的最后一页：超过末尾会返回最后一页，
# 所以写一个很大的数就是在要最后一页。
curl -s -b cookies.txt -H "X-CSRF-Token: $CSRF" "$BASE/api/host?page=2&size=20"
curl -s -b cookies.txt -H "X-CSRF-Token: $CSRF" "$BASE/api/status?page=99999&size=10"
```

### 搜索

**`q` 把同样这三个列表缩小到包含这段文字的行。** 没有 `q` 或 `q` 为空时不缩小。ASCII 字母不分
大小写；端口按写出来的文字匹配，所以 `22` 也能找到 `2222` 端口的 Host；`%` 和 `_` 按字面处理，
不是通配符。Hosts、Service Ports 和状态页面表格上方的搜索框发送的就是它。

| 列表 | 在哪里找 `q` |
|------|--------------|
| `GET /api/host` | 地址、用户、描述和 SSH 端口 |
| `GET /api/service-port` | 服务地址、服务端口、本地端口和描述 |
| `GET /api/status` | Host 的地址和描述，以及这一行的开在哪、连到哪两个地址 |

页是从匹配的行里切出来的，所以前两个列表的 `total` 和状态的 `total_rows` 是匹配的行数。
`GET /api/status` 的四个计数仍然是所有行的计数。

```bash
curl -s -b cookies.txt -H "X-CSRF-Token: $CSRF" "$BASE/api/host?q=example&page=1&size=20"
```

### 账号

| 方法 | 路径 | 做什么 |
|------|------|--------|
| `POST` | `/api/login` | 收 `username` 和 `password`，以及 `X-TM-Device` 里上一次登录的设备值，设置会话 cookie，响应里带有 `setup_required`、会话密钥 `csrf_token` 和设备值 `device`，两者都不放在任何 cookie 里 |
| `POST` | `/api/logout` | 销毁会话，并让会话 cookie 过期。不需要 `X-CSRF-Token`。客户端保存的设备值继续有效 |
| `GET` | `/api/setup` | 说明账号是否还没有用户名和密码。登录页要用，所以不需要会话也会响应 |
| `POST` | `/api/setup` | 给还没有用户名和密码的账号设置一次用户名和密码，并回一个用新凭据签名的 `device` |
| `GET` | `/api/account` | 这个账号叫什么 |
| `PUT` | `/api/account` | 收 `current_password`，以及 `username`、`new_password` 或两者，修改它们，让其他会话全部下线并吊销每个 API 令牌，并回一个新的 `device` |

### Host

| 方法 | 路径 | 做什么 |
|------|------|--------|
| `POST` | `/api/host` | 创建一台 Host。`enabled` 可以不填，未指定时 Host 为启用状态；`bind_scope` 是这次请求所建立的分配关系开在哪个范围上 |
| `GET` | `/api/host` | Host 的一页，旧的在前。收 `page` 和 `size`，见[分页](#分页)；也收 `q`，见[搜索](#搜索)；按 id 列表读 Host 用 `ids` |
| `GET` | `/api/host/:id` | 读一台 Host |
| `PUT` | `/api/host/:id` | 更新一台 Host。每个字段都可以不填；`enabled` 为 false 会停止它的隧道 |
| `DELETE` | `/api/host/:id` | 删除一台 Host，以及涉及它的分配关系、它的本地转发和它的跳板路线。在别的 Host 的跳板路线上的 Host 会被 `409` 拒绝 |
| `GET` | `/api/host/:id/service-port` | 服务端口的一页，附带这台 Host 的分配关系，见[一台 Host 负责的服务端口](#一台-host-负责的服务端口) |
| `PUT` | `/api/host/:id/service-port` | 为这台 Host 添加和移除分配关系 |
| `GET` | `/api/host/:id/local-forward` | 这台 Host 的本地转发及其状态的一页，见[一台 Host 的本地转发](#一台-host-的本地转发) |
| `POST` | `/api/host/:id/local-forward` | 给这台 Host 添加一个本地转发 |

创建和更新的请求体收这些字段。

| 字段 | 创建时 | 更新时 |
|------|--------|--------|
| `address`、`port`、`user` | 必填。`address` 是主机名或 IP 地址 | 可不填；没写的保持原样 |
| `private_key` | PEM 私钥文件的文本内容。给了 `password` 就可以不填 | 空的或者没发，保留已保存的密钥。发送的密钥会把已保存的密钥连同它的密码一起替换 |
| `key_passphrase` | 只有带密码保护的密钥才要填 | 跟着它所属的密钥一起发。单独发而没有 `private_key`，会被拒绝 |
| `password` | 给了 `private_key` 就可以不填 | 空的或者没发，保留已保存的密码 |
| `bind_scope` | 可不填。取 `loopback` 或 `wildcard`，不填或发成空就是通配范围 | 不读。Host 本身不持有范围；单条分配关系的范围通过 `PUT /api/host/:id/service-port` 修改 |
| `description`、`enabled` | 可不填 | 可不填 |
| `assign_all_service_ports` | 可不填。不填的话，现存的服务端口全部分给这台 Host。发成 false 则注册一台不负责任何服务端口的 Host | 不读取。一台 Host 负责什么，通过 `PUT /api/host/:id/service-port` 修改 |
| `socks_enabled`、`socks_port` | 可不填。`socks_enabled` 为 true 时 `socks_port` 必填 | 可不填；没写的保持原样 |
| `socks_bind_scope` | 可不填。取 `loopback` 或 `wildcard`，不填或发成空就是 `loopback` | 可不填；不填或发成空，保留已保存的范围。没有范围就保存下来的 Host，只有修改前后代理都在运行时才保持不变，其余情况按 `loopback` 保存 |
| `socks_allowed_sources` | 可不填。留空则接受所有地址 | 可不填；不填则保留已保存的列表，发成 `""` 则接受所有地址 |
| `jump_host_ids` | 可选。用作跳板机的已注册 Host 的 id，按顺序，最多 8 个。不给或给 `[]` 就直接连接 | 可选；不给或给 `null` 保留已保存的路线，给 `[]` 则清除路线 |
| `account_password` | 不读 | 是**这个账号**的密码，不是 Host 的密码。修改一台没有已批准主机密钥、又保存着密码或私钥的 Host 的 `address`、`port` 或 `jump_host_ids` 时需要，见下文 |

既没有密钥又没有密码的创建会被拒绝，无法使用的密钥也一样。拒绝时会说明是哪一种：这个值不是
PEM、密钥有密码保护但没把密码发来、或者密码打不开这把密钥。这几种情况下什么都不会被保存。

**任何响应里都不会有 `private_key`、`key_passphrase` 或 `password`**，包括这里的。保存的
内容是否正确，由 Host 是否连接成功来确认，状态里有记录。

**`bind_scope` 是这一次请求所建立的那批分配关系开在哪个范围上。**它只对这一批生效，别处不读。
Host 是在逐个决定服务端口之前注册的，所以这里给的这一个答案就是这一批的起点。请求把
`assign_all_service_ports` 发成 false 时不会建立分配关系，这个字段也就什么都不决定。它只收
`loopback` 和 `wildcard`，其他值以 `400` 拒绝，不填就是通配范围，这也是这套机制出现之前每条
转发所请求的值。

Host 本身不持有范围，所以 `PUT /api/host/:id` 不读这个字段，任何响应里也不会带它。单条分配关系
开在哪个范围上，在[一台 Host 负责的服务端口](#一台-host-负责的服务端口)里读取和修改；两个范围
各是什么意思，见[分配关系](#分配关系)。`socks_bind_scope` 是另一回事：它是 Host 的 SOCKS5 代理开在
Tunnel Manager 服务器的哪里。

把一条分配关系移到别的范围，只会重建这条分配关系的那一条隧道，因为范围是构成一条隧道的值的
一部分。同一台 Host 的其他分配关系继续照常运行。

```bash
# 一台用密钥登录的 Host。密钥是按文件的文本内容发的，所以里面的换行必须原样保留：
# 这里用 jq 来读文件。
jq -n --arg key "$(cat ~/.ssh/id_ed25519)" \
  '{address:"192.0.2.10",port:22,user:"ubuntu",private_key:$key,description:"example"}' |
curl -s -b cookies.txt -X POST "$BASE/api/host" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  --data-binary @-
```

**SOCKS5 字段是构建 Host 代理的材料**，见 [Host 的 SOCKS5 代理](#host-的-socks5-代理)。开启代理却
不给端口，或允许的来源地址读不懂，会被 `400` 拒绝。开启或换到另一台 Host 的代理、某个本地转发或
本服务器占着的端口，会被 `409` 拒绝。两种情况都不保存任何内容。凡是带着 Host 的响应，都带着保存
下来的这四个字段、总是写成单词的 `socks_bind_scope`、`socks_status` 和 `socks_last_error`，像
`last_error_code` 和 `last_error_args` 那样指明这句话的 `socks_last_error_code` 和
`socks_last_error_args`（见[读懂隧道状态](#读懂隧道状态)），以及说明代理在跳板路线上哪里停下的
`socks_jump_seq`、`socks_jump_host_id` 和 `socks_jump_reason`，见[跳板路线](#跳板路线)。`socks_open_reach` 是正在运行的代理打开了 `socks_bind_scope` 两个地址中的
哪一个，见[本地转发或代理打开了哪一半](#本地转发或代理打开了哪一半)。`socks_connections` 是正在
运行的代理持有的 SSH 连接数，不在运行时是 0，见[本地转发](#本地转发)。

```bash
# 在端口 1080 上开启 Host 3 的 SOCKS5 代理，只接受两个来源。
curl -s -b cookies.txt -X PUT "$BASE/api/host/3" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"socks_enabled":true,"socks_port":1080,"socks_allowed_sources":"203.0.113.0/24, 198.51.100.7"}'
```

**`jump_host_ids` 是 Host 的跳板路线**，见[跳板路线](#跳板路线)。凡是带着 Host 的响应都带着它，
直接连接的 Host 是 `[]`。路线写了未注册的 Host（`host.jump.unknown`）、Host 自己
（`host.jump.self`）、同一台 Host 两次（`host.jump.repeated`）或超过 8 台 Host
（`host.jump.too_many`）时，会被 `400` 拒绝，不保存任何内容。已停用的 Host 可以写进去，路线会等它
重新启用。

```bash
# 依次经由 Host 2 和 Host 3 连接 Host 5。
curl -s -b cookies.txt -X PUT "$BASE/api/host/5" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"jump_host_ids":[2,3]}'
```

**迁移一台没有已批准主机密钥的 Host，需要账号密码。** 一台保存着密码或私钥、又还没有信任任何
主机密钥的 Host，修改它的 `address`、`port` 或 `jump_host_ids` 的请求，不带 `account_password` 就会
被拒绝：没给或给空值时以 `host.update.account_password.required` 返回 `400`，密码与账号不符时以
`host.update.account_password.wrong` 返回 `401`，错得太多次时按登录用的同一套计数返回 `429`。这些
情况下都不保存任何内容。服务器第一次出示的密钥凭会话就能批准（见[主机密钥的批准](#主机密钥的批准)），
所以没有这项检查的话，只有会话的人就能把 Host 指向自己的服务器，批准那台服务器的密钥，让隧道用
保存的密码登录过去。跳板机就在登录信息经过的路上，能顶替 Host 应答，所以路线和地址同样对待。原样
重发已保存的值不算修改，信任着密钥的 Host 和没有登录信息的 Host 都不会被要求输入。

```bash
# 把还没批准过主机密钥的 Host 4 迁到另一个地址。
curl -s -b cookies.txt -X PUT "$BASE/api/host/4" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"address":"192.0.2.20","account_password":"<账号密码>"}'
```

**在别的 Host 的跳板路线上的 Host 不会被删除。** 删除会以 `host.delete.used_as_jump` 被 `409`
拒绝：`error_args` 里的 `host_ids` 和 `hosts` 指出经过它的那些 Host，`data` 把它们写成
`[{"id":..., "address":..., "port":...}]`，让界面能指到那些行。对不带 `read` 创建的令牌只给出 id，
见[使用 API 令牌](#使用-api-令牌)。请先把它从那些路线上拿掉。

**两台 Host 只要 SSH 端口不同，就可以用同一个地址**，因为同一个私有地址，经由不同的 Host 到达的
是不同的机器。把 Host 注册或改到另一台 Host 的地址和 SSH 端口上的请求，会以 `host.address.taken`
被 `409` 拒绝，`error_args` 里带着 `address`、`port`，以及占着它们的那台 Host 的 `host_id`。地址
比较时不区分大小写，也不管 IP 地址怎么写，所以 `2001:DB8::1` 和 `2001:db8:0::1` 是同一个地址，
`Example.com` 和 `example.com` 也是。

**`ids` 一次读出一个 id 列表所指的 Host**，界面就是这样读它所画路线上的 Host 的。它接收最多 1000
个用逗号分隔的正整数。其中已注册的全部按 id 顺序在一页里返回，不读 `page` 和 `size`；没注册的
id 会被略过；`q` 像缩小列表一样缩小它们。像 `?ids=2&ids=3` 这样把 `ids` 写多次时，写过的值
全部当作一个列表来读；1000 个的上限是在把重复的 id 合成一个之前，把所有值合在一起数的，所以写了
两次的 id 算两个。不是这种列表的值会以 `host.list.ids_invalid` 被 `400` 拒绝。

```bash
curl -s -b cookies.txt -H "X-CSRF-Token: $CSRF" "$BASE/api/host?ids=2,3"
```

### 一台 Host 负责的服务端口

**`GET /api/host/:id/service-port` 返回的是服务端口的一页，每一项上带有 `assigned`**，说明
这台 Host 是否负责它。分页是在服务端口上分的，不是在分配关系上分的，排序和
`GET /api/service-port` 一样按 id 来，所以不管这台 Host 是否负责，同一行在两个列表里都落在
同一页上。它收 `page` 和 `size`，见[分页](#分页)。不存在的 Host 返回 `404`，而不是把所有
服务端口都列出来、一个都没分配，因为后者正是一台不负责任何服务端口的 Host 的样子。

```json
{
  "success": true,
  "data": {
    "items": [
      { "id": 1, "service_address": "198.51.100.20", "service_port": 8080,
        "local_port": 18080, "description": "", "assigned": true,
        "bind_scope": "wildcard", "enabled": true }
    ],
    "total": 1,
    "page": 1,
    "size": 10
  }
}
```

行上的 `bind_scope` 是这台 Host 的这条分配关系开在哪个范围上。**这台 Host 不负责的行上它是
空值**：范围由分配关系持有，所以没有分配关系的服务端口就没有范围，界面在那里将要建立的行，在你
另选之前从通配范围出发。`enabled` 是这条分配关系的隧道是否运行，在这台 Host 不负责的行上是 false。

**`PUT /api/host/:id/service-port` 收的是改动，不是整套。** 列表是一页一页提供的，客户端手里
只有一页，对没读到的那些页上的行一无所知；从那里发出的“整套”只能包含这一页，而这一页之外的
分配关系，会被一个本意只是勾选一项的请求全部删除。

```bash
curl -s -b cookies.txt -X PUT "$BASE/api/host/1/service-port" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"add":[1,3],"remove":[2],"rescope":[1],"bind_scope":"loopback"}'
```

```json
{ "success": true, "data": { "added": 2, "removed": 1, "rescoped": 1, "switched": 0 } }
```

| 字段 | 做什么 |
|------|--------|
| `add` | 要交给这台 Host 的服务端口。新建的分配关系按 `bind_scope` 写入 |
| `remove` | 要从这台 Host 拿走的服务端口 |
| `rescope` | 要移到 `bind_scope` 上的分配关系，同样按 id 指定。这台 Host 不负责的 id 不会移动任何行 |
| `bind_scope` | 取 `loopback` 或 `wildcard`，不填就是通配范围。它是 `add` 写入的行的起点，也是 `rescope` 指名的行要移到的地方 |
| `switch` | 要切换到 `enabled` 的分配关系，同样按 id 指定。这台 Host 不负责的 id 不会切换任何行，不带 `enabled` 的请求也不会切换任何行 |
| `enabled` | `add` 写入的行是否运行，以及 `switch` 指名的行要切换成什么。不填时 `add` 的行运行，不切换任何行 |

**已经存在的分配关系，除非 `rescope` 指名，否则保持它现在的范围。**这也是把两个列表分开的原因。
反过来的话，一个把本来就勾着的框又勾了一次的客户端，或者一个在这套机制出现之前写成的客户端，
就会把别人钉在回环上的分配关系放宽成通配范围。一个根本没提到它的请求把可达范围放宽出去，是无论
如何都不能发生的事。`add` 不放宽任何东西。界面上的批量应用是按勾选的内容而不是按列出的内容来填
`rescope` 的，所以你没勾的行不会被动。

**分配关系可以关掉而不拿走。** 关掉的分配关系连同范围一起保留，只是不运行隧道；重新开启就回到
同一条隧道。这个功能只在 API 里：页面上的面板不关掉分配关系，而是取消分配再重新分配。
和范围一样，只有 `switch` 指名的行才会变，所以再次添加一个已分配的服务端口的请求，不会让别人暂停的
隧道跑起来。

```bash
# 在 Host 1 上暂停服务端口 3，但不拿走它。
curl -s -b cookies.txt -X PUT "$BASE/api/host/1/service-port" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"switch":[3],"enabled":false}'
```

`added`、`removed`、`rescoped` 和 `switched` 数的是行，不是请求里的项：已经分配过的服务端口再要
一次，不会写新行；本来就没分配的被移除，也不会有行消失；把这台 Host 不负责的分配关系写进
`rescope` 或 `switch`，也不会有行改变。四个列表都可以不填，什么都不改的请求会正常响应，而不是被
拒绝。

| 发来的是什么 | 会怎样 |
|--------------|--------|
| 同一个服务端口既在 `add` 又在 `remove` 里 | `400`，并指出它。无论哪个优先都是在猜这个请求的意图，而它决定的是一条隧道是否运行 |
| 一个没保存过的服务端口 id | `400`，并指出它。不写入任何内容 |
| 既不是 `loopback` 也不是 `wildcard` 的 `bind_scope` | `400`，并指出是哪个字段。不写入任何内容 |
| 一个没保存过的 Host id | `404` |

这次改动要么全部生效，要么完全不生效；提交之后会唤醒调谐循环，所以隧道随即跟进。

### 负责一个服务端口的 Host

**`GET /api/service-port/:id/host` 是从另一侧看同一张列表。** 它按 `GET /api/host`
的 id 顺序返回一页 Host，每行的 `assigned` 表示这台 Host 是否负责这个服务端口。它接受
`page` 和 `size`（见[分页](#分页)），不存在的服务端口返回 `404`。服务端口页面上每行的
**Hosts** 按钮打开的就是这张列表。

```json
{
  "success": true,
  "data": {
    "items": [
      { "id": 1, "address": "198.51.100.10", "port": 22, "user": "demo",
        "description": "", "host_enabled": true, "assigned": true,
        "bind_scope": "wildcard", "enabled": true }
    ],
    "total": 1,
    "page": 1,
    "size": 10
  }
}
```

每行只带能认出 Host 的值，不带密码、私钥和主机密钥。`host_enabled` 表示 Host 本身是否启用。
`assigned`、`bind_scope` 和 `enabled` 是分配关系的值，含义与
`GET /api/host/:id/service-port` 中相同。这个路径下没有写操作：分配关系通过
`PUT /api/host/:id/service-port` 逐台 Host 修改，面板也是这样发送的。

### 主机密钥的批准

**一台 Host 在它 SSH 服务器的密钥被批准之前，哪里也到不了。** 这项检查在握手里做，早于任何
认证，所以没通过检查的服务器，拿不到这台 Host 的 SSH 密码，也拿不到它的私钥。服务器出示的密钥
会被记下来，因为总要有个东西可以比对、可以批准；但它绝不会被记成受信任的密钥：哪把密钥才是对
的，这边看得见的东西说了不算，能说了算的只有亲自去服务器上读过指纹的人。

凡是带 Host 的响应都带 `host_key_fingerprint` 和 `pending_host_key_fingerprint`。前者是这台
Host 信任的密钥，后者是某台服务器在一次被拒绝的连接里出示的密钥。两者都是 SHA256 指纹，不是
密钥本身：指纹正是 `ssh` 首次连接时打印的东西，也是 `ssh-keygen -lf` 对服务器上那个主机密钥
文件报出来的东西，所以它是这把密钥唯一能拿去和机器本身核对的形式。还没有受信任密钥的 Host，
前者是空的；没有东西在等的 Host，后者是空的。改了 `address`、`port` 或 `jump_host_ids` 的更新，
会在同一次写入里清空后者，因为在等的那把密钥是旧地址、旧路线上应答的服务器出示的；新路线上的
第一次连接会记下它那时看到的密钥。按存着的值原样再发一遍，不算改动。

在等的 Host 处于两种状态之一，这两种不是同一个问题。是哪一种，写在那台 Host 的隧道行的
`status` 里，也写在下面这个列表的 `mismatch` 里。

| 状态 | 是什么 |
|------|--------|
| `host_key_unapproved` | 这台 Host 没有受信任的密钥。每台 Host 都从这里开始，在这项检查出现之前注册的 Host，升级之后也全都落在这里 |
| `host_key_mismatch` | 这台 Host 有受信任的密钥，而服务器出示了另一把。要么是服务器被重建过、换了新密钥，要么是这条连接根本没有到那台服务器，这两种在这边分不出来 |

| 方法 | 路径 | 做什么 |
|------|------|--------|
| `GET` | `/api/host-key` | 有密钥在等批准的 Host 的一页，覆盖所有行。接受 `page` 和 `size`，见[分页](#分页) |
| `POST` | `/api/host/:id/host-key` | 批准一台 Host 上在等的密钥 |
| `POST` | `/api/host/:id/reconnect` | 断开这台 Host 以及跳板路线经过它的 Host 的隧道、本地转发和 SOCKS5 代理的全部连接，由下一轮调和重新建立。Host 的设置不变。返回当时经过它在运行的数量，经过它的 Host 的也算在内：`tunnels`、`local_forwards` 和 `socks`；停用的或没有任何东西经过它运行的 Host 全是 0 |
| `POST` | `/api/host-key` | 一次请求批准多台 Host 的密钥 |

列表的每一行只带比对要用的东西，Host 的其他字段一概不带：一个面板一次放一百行，端口、用户和
说明在那里是一百行没人看的内容。

```json
{
  "success": true,
  "data": {
    "items": [
      { "host_id": 1, "address": "192.0.2.10", "mismatch": true,
        "fingerprint": "SHA256:<服务器出示的密钥>",
        "trusted_fingerprint": "SHA256:<这台 Host 信任的密钥>" }
    ],
    "total": 1,
    "page": 1,
    "size": 10
  }
}
```

从未被批准过的 Host，`trusted_fingerprint` 是空的，`mismatch` 是 false。之所以单独带上
`mismatch`，是为了不让客户端拿那个字段去和空字符串比：批准时要不要问账号密码，就看它。

```bash
# 批准一台 Host 上在等的密钥。指纹要一起发回去，这样在列表读出来之后 SSH 服务器才出示的密钥，
# 就不会被一次冲着屏幕上那把密钥去的操作批准掉。
curl -s -b cookies.txt -X POST "$BASE/api/host/1/host-key" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"fingerprint":"SHA256:<屏幕上的指纹>","password":"<账号密码>"}'
```

| 字段 | 接受什么 |
|------|----------|
| `fingerprint` | 必填。拿去和服务器核对过的那个指纹。只有在它仍然是这一行持有的密钥时，批准才会通过 |
| `password` | 是**这个账号**的密码，不是 Host 的密码。只有这台 Host 已经持有受信任的密钥时才需要，别处不读它 |

**还没有密钥的 Host，凭会话就能批准**，因为没有需要推翻的信任，而且这一下操作本来就在注册每台
Host 的路上。换掉一把受信任的密钥是另一回事：没有密码的话，一个开着没人看的会话，一下操作就会
让人去信任那个顶替服务器在应答的东西。还没有密钥的 Host 要求密码的时候，是迁移它的时候，也就是
修改它的地址、SSH 端口或跳板路线时，见 [Host](#host)。

`POST /api/host-key` 就是把同一个批准施加到一个列表上，它的存在是因为升级之后的样子：在这项
检查出现之前注册的 Host，会在同一刻全都等着第一次批准。一台 Host 的指纹说明不了另一台，所以
请求里的每台 Host 各带自己的指纹；而密码是整个请求问一次，不是每台 Host 问一次。

```bash
curl -s -b cookies.txt -X POST "$BASE/api/host-key" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"hosts":[{"host_id":2,"fingerprint":"SHA256:<屏幕上的指纹>"}]}'
```

```json
{
  "success": true,
  "data": {
    "approved": 1,
    "refused": 0,
    "hosts": [
      { "host_id": 2, "approved": true,
        "fingerprint": "SHA256:<这台 Host 从此信任的密钥>" }
    ]
  }
}
```

**一台被拒绝的 Host 不会把列表里其余的一起拖下水。** 它会回到 `hosts` 里，`approved` 是
false，并带上这次拒绝：`error`、`error_code`，句子里有值的还带 `error_args`，和一个说不的响应
带拒绝信息的形式一样；列表里其余的照常通过。一次请求最多列 **1000 台 Host**：请求里的每台 Host 都在同一个事务里读写，
而数据库只用一条连接跑，所以列表有多长，别的什么都得不到应答的时间就有多长。

| 发了什么 | 会怎么样 |
|----------|----------|
| 和在等的那个不一样的指纹 | `409`，并说明在等的是哪一个；对不带 `read` 创建的令牌不说明（见[使用 API 令牌](#使用-api-令牌)）。什么都不写；在批量批准里，这只是那一台 Host 的拒绝 |
| 换受信任的密钥时没给密码，或者密码不对 | `401`。请求里的任何一台 Host 都不写 |
| 没有密钥在等的 Host | `409`。要么已经批准过了，要么自上次批准以来没有任何东西连过这台 Host |
| 没有保存过的 Host id | 单台批准是 `404`；批量批准里只是那一台 Host 的拒绝 |
| 一次请求里 Host 超过 1000 台 | `400`。什么都不读 |

批准会唤醒调谐循环，所以那台 Host 的隧道是当场重建，而不是等下一轮。只要还有东西在等，状态页
就会在表格上方挂一行，那一行是用 `GET /api/status` 里的两个计数画的，按下去打开的就是这个
列表。

**服务器换了密钥，立着的连接也不会断。** 密钥是在建立连接时检查的，所以在 SSH 服务器出示另一个
密钥之前就立着的隧道、本地转发和 SOCKS5 代理，会继续用之前批准的密钥运行，显示为已连接。它断开
之后重建的连接，在等待中的密钥被批准之前都会被拒绝。一台信任某个密钥的 Host 有另一个密钥在等时，
界面会在这台 Host 已连接或正在重连的每条连接下面说明这一点：状态页在那一行下面，Host 的本地转发
面板在那条转发下面，主机列表在 SOCKS5 代理已连接或正在重连的期间写在那台 Host 下面。已连接的下面
写明它立在之前批准的密钥上，断开后在新密钥被批准之前不会再连上。正在重连的，连接已经断了，没有立着的
东西，所以下面写明它现在没有立着，在新密钥被批准之前不会再连上。这些行末尾都带着
**Approve the host key** 按钮，和被拒绝的连接旁边的按钮一样打开等待中的密钥，批准后这些行就消失。还没有
信任任何密钥的 Host 没有立着的、也没有正在回来的东西，所以不写。

### 一台 Host 的本地转发

| 方法 | 路径 | 作用 |
|------|------|------|
| `GET` | `/api/host/:id/local-forward` | 这台 Host 的本地转发及其状态的一页，旧的在前。收 `page` 和 `size`，见[分页](#分页) |
| `POST` | `/api/host/:id/local-forward` | 给这台 Host 添加一个本地转发 |
| `GET` | `/api/host/:id/local-forward/:number` | 读取这台 Host 的一个本地转发 |
| `PUT` | `/api/host/:id/local-forward/:number` | 修改一个本地转发，用 `enabled` 开启或关闭。它所属的 Host 不变，编号也不变 |
| `DELETE` | `/api/host/:id/local-forward/:number` | 删除一个本地转发 |

**一个本地转发要用 Host 加编号一起指。** `:number` 是那一行的 `number`，不是另外一个 id。编号
按 Host 各自发放，所以 `/api/host/1/local-forward/1` 和 `/api/host/2/local-forward/1` 是两个不同
的本地转发，只给编号指不到任何一个。本地转发是什么、编号怎么发放、状态是什么意思，见
[本地转发](#本地转发)。

**这三个路径以前是 `/api/local-forward/:id`**，那时 id 跨所有 Host 只有一个；调用旧路径时，路由
会答 `404`。

```bash
curl -s -b cookies.txt -X POST "$BASE/api/host/1/local-forward" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"local_port":15432,"bind_scope":"loopback","target_address":"db.example.com","target_port":5432,"description":"database"}'
```

```json
{
  "success": true,
  "data": {
    "items": [
      { "host_id": 1, "number": 1, "bind_scope": "loopback", "local_port": 15432,
        "target_address": "db.example.com", "target_port": 5432, "description": "database",
        "enabled": true, "allowed_sources": "",
        "status": "connected", "last_error": "", "last_error_code": "", "retry_count": 0,
        "last_connected_at": "<连接建立的时间>", "forward_reach": "reachable",
        "open_reach": "both", "connections": 1,
        "jump_seq": 0, "jump_host_id": 0, "jump_reason": "",
        "created_at": "<...>", "updated_at": "<...>" }
    ],
    "total": 1,
    "page": 1,
    "size": 10
  }
}
```

这是之后 `GET /api/host/1/local-forward` 的返回：一页，形状和其他分页的列表一样，见[分页](#分页)。
创建、读取和修改都用一个和 `items` 里一样的对象作答。响应里的 `bind_scope` 总是 `loopback` 或
`wildcard`，不会是空的。`forward_reach` 是目标有没有应答，没在运行的转发不带这个字段，见
[本地转发能不能到达目标](#本地转发能不能到达目标)。`open_reach` 是正在运行的转发打开了
`bind_scope` 两个地址中的哪一个，见[本地转发或代理打开了哪一半](#本地转发或代理打开了哪一半)。
`connections` 是正在运行的转发持有的 SSH 连接数：通常是 1，繁忙时更多，没有连接和不在运行时是 0，
见[本地转发](#本地转发)。
`jump_seq`、`jump_host_id` 和 `jump_reason` 说明转发在 Host 的跳板路线上哪里停下，见
[跳板路线](#跳板路线)。
`last_error_code` 和 `last_error_args` 是 `last_error` 是哪一句话以及写进去的值，让界面能用
自己的语言说出它，见[读懂隧道状态](#读懂隧道状态)。

**这个列表以前返回全部行，`data` 就是它们的数组。** 现在分页了，`data` 是上面的对象，原来读
`data[0]` 的客户端现在读 `data.items[0]`。

创建和修改的请求体收同样的字段，而且修改要收全部字段：两者都必须有 `local_port`、`target_address` 和
`target_port`。`bind_scope`、`enabled` 和 `allowed_sources` 是修改时不带也能保持的字段：不带时，
范围照旧，开启还是关闭都照旧，列表也照旧；创建时不带，就是开在 `loopback` 上、放行所有地址、正在运行的
本地转发。`bind_scope` 发成空，在两者中都按不带处理。

```bash
# 关闭 Host 1 的 1 号本地转发。修改要收全部字段，所以要保持的值也再发一次。
curl -s -b cookies.txt -X PUT "$BASE/api/host/1/local-forward/1" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"local_port":15432,"bind_scope":"loopback","target_address":"db.example.com","target_port":5432,"description":"database","enabled":false}'
```

写操作的响应是在调谐循环轮到这一行之前生成的，所以里面的状态可能是本地转发启动或重建之前的。要看
结果，请重新读列表。

| 发送了什么 | 会怎样 |
|------------|--------|
| 1 到 65535 之外的端口、既不是主机名也不是 IP 地址的 `target_address`、既不是 `loopback` 也不是 `wildcard` 的 `bind_scope` | `400`，什么都不写 |
| 读不通的 `allowed_sources` | `400`，`local_forward.allowed_sources.invalid`，什么都不写 |
| 用 `target_ip` 代替 `target_address` | `400`，`request.field_renamed`，什么都不写 |
| 另一个本地转发已在用的 `local_port` | `409`，指出这个端口 |
| 与本服务器保存下来要监听的端口相同的 `local_port` | `409`，指出这个端口 |
| 没有保存过的 Host id，或者这台 Host 上没有的编号 | `404` |

### 服务端口

| 方法 | 路径 | 做什么 |
|------|------|--------|
| `POST` | `/api/service-port` | 创建一个服务端口。`assign_to_all_hosts` 可以不填：不填时，现存的每台 Host 都分到它；发成 false 则注册成没有 Host 负责。`bind_scope` 是这次请求所建立的分配关系开在哪个范围上 |
| `GET` | `/api/service-port` | 服务端口的一页，旧的在前。收 `page` 和 `size`，见[分页](#分页)；也收 `q`，见[搜索](#搜索) |
| `GET` | `/api/service-port/:id` | 读一个服务端口 |
| `PUT` | `/api/service-port/:id` | 更新一个服务端口。`service_address`、`service_port` 和 `local_port` 都是必填的 |
| `DELETE` | `/api/service-port/:id` | 删除一个服务端口，以及涉及它的分配关系 |
| `GET` | `/api/service-port/:id/host` | Host 的一页，附带这个服务端口的分配关系，见[负责一个服务端口的 Host](#负责一个服务端口的-host) |

创建时的 `bind_scope` 是 `assign_to_all_hosts` 所建立的那批分配关系开在哪个范围上，和
`POST /api/host` 一样；`PUT /api/service-port/:id` 不收它。一个答案之所以能代表一批横跨所有
Host 的分配关系，是因为这两个词在任何一台系统上的意思都相同。这也是没有手工填地址的框的另一个
理由：地址指的是某一台机器的网卡，其余的机器就会被要求在自己没有的地址上打开端口。

**两个服务端口不能共用服务地址和服务端口，也不能共用本地端口。** 把服务端口创建或改到另一个服务
端口的服务地址和服务端口上的请求，会以 `service_port.address.taken` 被 `409` 拒绝，`error_args`
里带着 `service_address`、`service_port`，以及占着它们的那个服务端口的 `service_port_id`。地址和
Host 的地址一样，比较时不区分大小写，也不管 IP 地址怎么写。创建或改到另一个服务端口的本地端口上的
请求，会以 `service_port.local_port.taken` 被 `409` 拒绝，`error_args` 里带着 `local_port` 和
`service_port_id`。两种情况都不保存任何内容。

### 状态

| 方法 | 路径 | 做什么 |
|------|------|--------|
| `GET` | `/api/status` | Tunnel Manager 服务器的几个计数，以及状态行的一页：服务端口的隧道和本地转发一起返回，每一行都带着 `kind`。收 `page` 和 `size`，见[分页](#分页)；也收 `q`，见[搜索](#搜索) |
| `GET` | `/api/status/:hostId` | 这台 Host 和它的隧道。不分页：一台 Host 负责几个服务端口就有几条隧道 |
| `GET` | `/api/metrics` | 同样的状态，以 Prometheus 文本格式返回。见[指标](#指标) |

### 设置与卸载

| 方法 | 路径 | 做什么 |
|------|------|--------|
| `GET` | `/api/settings` | 已保存的设置，以及 `pending_restart` 里这个进程尚未运行的那些 |
| `PUT` | `/api/settings` | 把请求体里的设置合并到已保存的设置上，响应里说明改了什么、是否需要重启 |
| `POST` | `/api/settings/alert/test-webhook` | 把请求体里的设置叠加到已保存的设置上，向 webhook 发一条 `test` 告警。什么都不保存，见[告警](#告警) |
| `POST` | `/api/settings/alert/test-smtp` | 用同样的方式通过邮件发一条 `test` 告警 |
| `GET` | `/api/certificate` | 正在使用的证书：指纹、主体、签发者、覆盖的名字、有效期和剩余天数 |
| `POST` | `/api/certificate/renew` | 接收 `account_password`，重新生成一张自签证书，从下一个连接起使用它 |
| `PUT` | `/api/certificate` | 收 `cert_pem`、`key_pem`、带密码保护的私钥的 `key_passphrase` 和 `account_password`，保存并从下一个连接起使用它们 |
| `GET` | `/api/restart` | 在这里重启会发生什么：服务多久之后停，以及它会不会自己回来 |
| `POST` | `/api/restart` | 按顺序停止服务，在有 exec 的平台上原地重新运行程序 |
| `POST` | `/api/uninstall` | 收 `password`，卸载 tunnel-manager 并结束进程 |
| `GET` | `/api/logs` | 日志文件的末尾。`lines` 说要多少行，最多 2000 |
| `POST` | `/api/logs/clear` | 接收 `password`，清空当前正在写入的日志文件，旁边已轮转的文件不动 |
| `GET` | `/api/update` | 上次查看的结果：正在运行的版本、最新发布、它是否更新、发布的更新内容（`notes`）、能否从这里开始安装，从这里启动的上一次安装为什么没有生效（`install_problem`），以及这是不是不校验发布签名的开发用构建（`dev_build`） |
| `POST` | `/api/update/check` | 立刻读取最新发布，并返回 `GET /api/update` 随后会返回的内容 |
| `POST` | `/api/update/install` | 接收 `password` 并开始安装。它只回答安装已开始，绝不回答已完成：安装最后做的事，正是重启那个在回答本请求的服务 |

`api_https_enabled` 关闭时，三个证书接口都返回 `409`，因为那时没有正在使用的证书。无论是
更换证书的响应还是读取的响应，都不带私钥：它是用加密 SSH 密码的那把密钥加密保存的，从不离开
这个进程。`cert_pem` 可以是一条链，服务器证书在最前面，中间证书跟在后面。

换上的证书从下一个连接起生效，已建立的连接不受影响：TLS 在握手时就把证书定下来了，之后
连接不会再更换。所以重新生成证书的响应是通过旧证书发回的，浏览器也会一直显示旧指纹，直到
页面重新加载。换证书时，新旧两个指纹都会写进日志。

`/api/logs` 的响应带有这些行，也带有读取它们的信息：`path` 是它读的文件，`requested` 和
`max_lines` 说明要的是多少、上限是多少，`capped` 说明这次是否达到了上限，`size` 和 `read` 是
文件的大小和从末尾读了多少。文件是从末尾读的，所以文件再大 `read` 也还是小的。

每一行返回时都解析成 `level`、`time`、`caller`、`message` 和 `extra`，`raw` 里是这行原始
的内容，`parsed` 说明是否解析成功。解析失败的行照样会返回，只是 `parsed` 是 false：看着不对劲
的那一行，恰恰是最值得读的。

`message` 是文件里写的那句英文，`extra` 的字段里有一个 `log_id`，是这一行的名字，形如
`tunnel.connected`：Logs 页面用它查到句子，用自己的语言显示，值取自同一行的其他字段。还没有
名字的老版本写的行，或者其他程序写进这个文件的行，没有 `log_id`，就按原样显示。

### 导出与导入

| 方法 | 路径 | 做什么 |
|------|------|--------|
| `POST` | `/api/export/tunnels` | 收 `password` 和 `account_password`，把每台 Host（连同它的本地转发和跳板路线）和每个服务端口加密成一个文件返回 |
| `POST` | `/api/import/tunnels` | 收 `password`、`file`、`account_password` 和 `dry_run`，用文件里的内容替换这里保存的隧道配置 |
| `POST` | `/api/export/settings` | 收 `password` 和 `account_password`，把已保存的设置加密成一个文件返回 |
| `POST` | `/api/import/settings` | 收 `password` 和 `file`，文件会降低 Tunnel Manager 服务器的保护时还收 `account_password`，保存文件里的设置 |

这四个接口把配置从一台 Tunnel Manager 服务器迁移到另一台。导出生成一个文件，导入接收一个文件，所以文件放在哪里、
保留多久由你决定，两台 Tunnel Manager 服务器之间也不需要互相访问。

`password` 是文件的密码，`account_password` 是再问一次的账号密码。两个导出和隧道导入要收它，
是因为导出以明文带出数据库加密保存的东西，而导入会替换信任 Host 所用的主机密钥，
所以两者都不能只靠一个打开的会话或一个令牌。用令牌的请求也要发它。空的以 `400` 拒绝，打不开账号的
以 `401` 拒绝，这种情况太多则以 `429` 拒绝，用的是和登录相同的计数器。设置导入只在文件会降低
Tunnel Manager 服务器的保护时才收它，规则与保存时相同（参见[要求账号密码的更改](#要求账号密码的更改)），
比较的是这里已保存的值：不带它时以 `import.settings.account_password.required` 拒绝，并在
`error_args.settings` 里列出相关设置；打不开账号时以 `import.account_password.wrong` 拒绝。不会降低
保护的文件，包括导回原服务器的文件，不带它就能导入。

**导出生成的是一行文本。** 开头是 `tmpwenc:v1:` 这个标记，后面全是 base64，所以整个文件都是
ASCII，粘到输入框、消息或者工单里也不会因为换行而损坏。里面包含派生密钥时用的参数、盐、
随机数，以及加密后的配置。参数和盐不加密，只做防篡改校验，这样才能区分密码错误和文件损坏
并告诉你。文件里没有任何一处是人能直接读的。导入界面接收的是长长的一行，把文件拖进去和把内容
粘进去是同一件事，原因都在这里。

**隧道导入会替换整套隧道配置。** 这里保存的所有 Host、服务端口、分配关系、本地转发和跳板路线都会
被删除，文件里的内容写到它们的位置上，这在一个事务里完成。在这里有而文件里没有的 Host，导入之后
就不在了。账号、设置、会话和 API 令牌不受影响。隧道本身不随文件走，因为调谐循环会根据 Host、
服务端口和它们之间的分配关系建立隧道：Host 和服务端口以相同的 id 仍然存在的隧道交给调谐循环，
其余的连同它们所代表的配置一起删除。

**`overwrite` 已经没有了。** 以前的导入会把这里没有的添加进来，已经有的跳过，带上 `overwrite`
则替换。仍然带着这个字段的请求，不论值是什么，哪怕是 `null`，都会以 `import.overwrite.removed`
被 `400` 拒绝，免得照以前的导入写的脚本在不知情的情况下替换掉配置。

**`dry_run` 设为 true 时只打开并检查文件，什么都不写。** 两种情况下响应都一样：`current` 是这里
保存的数量，也就是导入要删除的；`file` 是文件里的数量，也就是导入要写入的。`jump_hosts` 是有
跳板路线的 Host 的数量。

```json
{
  "success": true,
  "data": {
    "dry_run": true,
    "current": { "hosts": 3, "service_ports": 2, "assignments": 6, "local_forwards": 1, "jump_hosts": 1 },
    "file": { "hosts": 2, "service_ports": 2, "assignments": 4, "local_forwards": 0, "jump_hosts": 0 }
  }
}
```

Settings 页面会先这样做：用 `dry_run` 发送文件，按类别列出要从这里删除多少、要从文件导入多少，
只有按下 **替换** 才真正替换配置。会被拒绝的文件，在询问之前就在这次检查里被拒绝了。

**文件里带着每一行的 id**，从 `format_version` 2 开始，所以单凭这个文件就能把配置恢复成原样。
导入按文件给出的 id 和编号写入各行，按 id 指向 Host 的跳板路线，以及按 Host 和编号来指称的
本地转发，才能继续指向原来指向的东西。

| 文件里 | 带着什么 |
|--------|----------|
| 每台 Host | `id`、`created_at`、`updated_at`、凭据、`host_key`、`pending_host_key`、`jump_host_ids`、四个 `socks_` 字段、`assignments` 和 `local_forwards` |
| Host 上的 `assignments` | 它负责的每个服务端口一条：`service_port_id`、`bind_scope`、`enabled` 和 `created_at` |
| Host 上的 `local_forwards` | 每个转发一条，除了它的字段，还有 `number`、`created_at` 和 `updated_at` |
| 每个服务端口 | 除了它的字段，还有 `id`、`created_at` 和 `updated_at` |

**以前的版本写出的文件照样可以导入。** 那样的文件没有 id，所以 Host 和服务端口按文件里的顺序从 1
开始分配 id，每台 Host 的本地转发也同样从 1 开始编号，而且没有任何 Host 有跳板路线。那样的文件把
Host 负责的服务端口按本地端口写在 `assigned_local_ports` 里，旁边是以同一个本地端口作键的
`assigned_bind_scopes` 和 `assigned_enabled`。没有 `assigned_local_ports` 的 Host 负责文件里的
每一个服务端口，因为分配关系被保存之前写出的文件就是这个意思；`[]` 则什么都不负责。没有范围的
分配关系是通配范围，没有 `enabled` 的分配关系会运行。v3.8.3 的文件里没有范围，而是每台 Host 一个
`bind_address`：写的是回环地址时，那台 Host 的每一条分配关系都成为 `loopback`，其他答案一律成为
通配范围。没有 `local_forwards` 的文件导入的 Host 没有本地转发，没有 `enabled` 的本地转发按开启
保存，没有 `allowed_sources` 的放行所有地址，一个 `socks_` 字段都没有的文件导入的 Host 没有代理。

**没有范围的代理按 `loopback` 导入。** 不论文件来自哪个版本、代理是否开启都一样。从一个让代理不带
范围在通配范围上运行的安装导出的文件也是如此（见 [Host 的 SOCKS5 代理](#host-的-socks5-代理)）：那里
保留它，是为了升级不切断正在使用它的机器，而接收文件的安装还没有任何机器在用。要在那里也开在通配
范围上，导入后为它选择 `wildcard`。

**每台 Host 信任的那把密钥也跟着一起走**，写在 `host_key` 里，所以搬一套配置不会把这份信任
扔掉，接收文件的那台 Tunnel Manager 服务器不必把每台 Host 重新批准一遍就能连上。它是公钥，所以不加密，行里怎么
存就怎么写。某台服务器在被拒绝的连接里出示的那把密钥也写在 `pending_host_key` 里一起走，所以
原本在等人处理的问题，导入之后仍然在等。

**整个文件用导出时给的那个密码加密，这个密码是文件唯一的保护。** 文件内部，每台 Host 的 SSH
密码、私钥和密钥密码都是以明文写入的。这正是它的用途：数据库保存它们时用的是保存它们那台
Tunnel Manager 服务器的加密密钥，而这把密钥从不离开那台服务器，文件里若带着用那把密钥加密后的内容，换到其他
任何 Tunnel Manager 服务器都读不出来。所以它们在导出时被解密，再用接收方 Tunnel Manager 服务器的密钥重新加密。请把导出的文件
当作它里面每台 Host 的凭据来对待。

导出用 `POST` 而不是 `GET`，因为密码在请求体里。放在 URL 里，它会被写进这台服务器的访问日志，
也会进发起请求的那个浏览器的历史记录。这个密码同样限制在账号密码那样的 8 到 72 字节，而且哪里
都不保存：密码忘了的文件，谁也打不开，这个程序自己也打不开。

**文件里有一行通不过创建时的规则，或者文件本身前后对不上时，导入会被拒绝，什么都不写。**

| 文件里有什么 | 拒绝代码 |
|--------------|----------|
| 同一个 SSH 端口上的同一台 Host 出现两次，地址比较时不区分大小写，也不管 IP 地址怎么写 | `import.host.duplicate` |
| id 为 0 或与文件里另一行相同的 Host 或服务端口，编号为 0 或与这台 Host 的另一个转发相同的本地转发 | `import.host.id_invalid`、`import.service_port.id_invalid`、`import.local_forward.number_invalid` |
| 服务地址和端口相同，或本地端口相同的两个服务端口 | `import.service_port.duplicate` |
| 指向文件里没有的服务端口的分配关系 | `import.assignment.unknown_service_port`、`import.assignment.unknown_local_port` |
| 在本地转发和 SOCKS5 代理之间被打开两次的端口 | `import.local_forward.duplicate`、`import.socks.duplicate` |
| 打开本服务器保存下来要监听的端口或现在监听的端口的本地转发或代理 | `409`，`import.local_forward.local_port.api_port` 和 `import.socks.socks_port.api_port` |
| 写了文件里没有的 Host、Host 自己、同一台 Host 两次或超过 8 台的跳板路线 | `import.jump.unknown_host`、`import.jump.self`、`import.jump.duplicate`、`import.jump.too_many` |

设置的导入把设置**保存下来**，并且只把保存时就立即生效的那些设置应用到正在运行的进程上：日志级别、
语言、更新设置、告警设置和 `forward_max_ssh_connections`，也就是 [设置](#设置) 中标为**保存的那一刻**的设置，
它们的变更标为 `now`。其余的设置，包括 `api_port` 和 `api_https_enabled`，保存的是下次启动使用的值，
在那之前 `GET /api/settings` 会把差别报在 `pending_restart` 里，所以一次导入不会把正在处理它的那个请求所用的端口改掉。设置不符合 Settings
页面那些规则的文件会被拒绝，不保存任何内容；`api_port` 要改成这里某个本地转发打开的端口的文件也一样，
和保存一样用 `409` 拒绝。因违反规则而被拒绝的文件，不论违反的是哪条规则（语言和告警设置也一样），
都用 `import.settings.refused` 拒绝，并像用 `settings.refused` 拒绝的保存那样在 `error_args` 里
附带 `reason_code` 和句子里写入的值。设置导入没有照文件原样保存的路径、间隔、日志大小和保留天数会列在 `items` 里，那里英文句子形式的
`reason` 会附带 `reason_code` 与 `reason_values`，界面据此用自己的语言写出这句话。

打不开的文件会说明是四种情况里的哪一种：密码错误、这不是这个程序写出来的文件、文件损坏了，或者
它包含的是另一种内容。

```bash
# 导出，文件请存放在保管机密的地方。
curl -s -b cookies.txt -X POST "$BASE/api/export/tunnels" \
  -H "X-CSRF-Token: $CSRF" -H 'Content-Type: application/json' \
  -d '{"password":"<the password that encrypts the file>","account_password":"<the password of your account>"}' |
jq -r '.data.file' > tunnels.tmexport

# 在另一台 Tunnel Manager 服务器上，先看导入会替换什么。
jq -n --arg file "$(cat tunnels.tmexport)" \
  '{password:"<the same password>",file:$file,dry_run:true,account_password:"<the password of your account>"}' |
curl -s -b cookies.txt -X POST "$BASE/api/import/tunnels" \
  -H "X-CSRF-Token: $CSRF" -H 'Content-Type: application/json' \
  --data-binary @-

# 然后替换。
jq -n --arg file "$(cat tunnels.tmexport)" \
  '{password:"<the same password>",file:$file,account_password:"<the password of your account>"}' |
curl -s -b cookies.txt -X POST "$BASE/api/import/tunnels" \
  -H "X-CSRF-Token: $CSRF" -H 'Content-Type: application/json' \
  --data-binary @-
```

### 界面

| 方法 | 路径 | 做什么 |
|------|------|--------|
| `GET` | `/` | 用 `302` 重定向到 `/ui/` |
| `GET` | `/ui` | 用 `302` 重定向到 `/ui/` |
| `GET` | `/ui/version.json` | 可执行文件的版本号，形如 `{"version":"3.0.0"}` |
| `GET` | `/ui/lang/<code>.json` | 一种语言的目录，从 `en` 到 `th`；见[页面的语言](#页面的语言) |
| `GET` | `/ui/openapi.json` | `/api` 的 OpenAPI 描述；见 [OpenAPI 与 Swagger UI](#openapi-与-swagger-ui) |
| `GET` | `/ui/api-docs/` | 用那份描述画出来的 Swagger UI |
| `GET` | `/ui/*` | 从可执行文件里提供界面 |

`/ui/version.json` 和 `/ui/` 下面其余的内容一样，不需要会话。登录页面上也显示版本号，何况
在一个公开仓库里，这个号在发布页面上本来就看得到。

Host 的 SSH 密码和账号的密码哈希，在任何响应里都不会出现。

## 读懂隧道状态

```bash
curl -s -b cookies.txt -H "X-CSRF-Token: $CSRF" https://127.0.0.1:8888/api/status
```

```json
{
  "success": true,
  "data": {
    "connected_tunnels": 2,
    "desired_tunnels": 2,
    "error_tunnels": 0,
    "host_keys_mismatched": 0,
    "host_keys_unapproved": 0,
    "page": 1,
    "reconnecting_tunnels": 0,
    "size": 10,
    "total_rows": 2,
    "tunnels": [
      {
        "host_id": 1,
        "status": "connected",
        "last_error": "",
        "last_error_code": "",
        "retry_count": 0,
        "last_connected_at": "2026-09-24T23:18:56.203964519+09:00",
        "server": "192.0.2.10:2222",
        "local": "0.0.0.0:8080",
        "remote": "198.51.100.20:18080",
        "server_banner": "SSH-2.0-OpenSSH_9.9",
        "error_kind": "",
        "jump_seq": 0,
        "jump_host_id": 0,
        "jump_reason": "",
        "open_reach": "ipv4",
        "listen_addresses": "0.0.0.0,::",
        "kind": "service_port",
        "sp_id": 1
      },
      {
        "host_id": 1,
        "status": "connected",
        "last_error": "",
        "last_error_code": "",
        "retry_count": 0,
        "last_connected_at": "2026-09-24T23:18:56.120064834+09:00",
        "server": "192.0.2.10:2222",
        "local": "127.0.0.1:15432",
        "remote": "198.51.100.30:80",
        "server_banner": "",
        "error_kind": "",
        "jump_seq": 0,
        "jump_host_id": 0,
        "jump_reason": "",
        "open_reach": "both",
        "listen_addresses": "",
        "kind": "local_forward",
        "sp_id": null,
        "number": 1,
        "connections": 1
      }
    ]
  }
}
```

`tunnels` 里**两种转发放在一起**：服务端口的隧道和本地转发同在一个列表里，是哪一种由 `kind`
说，`service_port` 或者 `local_forward`。排序是先按 Host，再按种类，再按隧道的服务端口或本地
转发的编号，所以同一台 Host 的行会聚在一处。`page` 和 `size` 说明这是多大的第几页，而页是从
`total_rows` 上切下来的，那是两种加起来的数。见[分页](#分页)。

**`local` 和 `remote` 在两种行之间是反过来的，读的时候要对着 `kind` 看。** 在服务端口的行上，
`local` 是在 **Host** 上打开的地址，`remote` 是这边替它连上的服务；在本地转发的行上正好相反，
`local` 是在**Tunnel Manager 服务器**上打开的地址，`remote` 是从 Host 那边连到的目标。两者都是一个地址加一个
端口，看上去一模一样，上面的例子里是 `0.0.0.0:18080` 和 `127.0.0.1:15432`，除了 `kind` 没有
别的东西说得出这一行讲的是哪一台机器。`server` 是底下那条 SSH 连接，两种行上的意思相同。

**本地转发的行只填对它有意义的字段，其余留空。** 没有服务端口承载它，所以 `sp_id` 不是数字而
是 `null`；顶替它位置的 `number` 说这一行是这台 Host 的第几个本地转发，也就是
[一台 Host 的本地转发](#一台-host-的本地转发)里用来指到某一个的那个编号。隧道的行上根本没有
`number`：它不是发成 0，而是整个字段都不发，所以有 `host_id` 和 `number` 的是本地转发的行，有
`host_id` 和 `sp_id` 的是隧道的行。`connections` 也一样，隧道的行上不发，本地转发的行上是这个
转发持有的 SSH 连接数，见[本地转发](#本地转发)。本地转发的目标是否应答不在这个响应里，而在它所属 Host 的
本地转发上，见[下文](#本地转发能不能到达目标)。`server_banner`、`error_kind` 和
`listen_addresses` 只在服务端口的行上填，本地转发的行上都是空的：本地转发不在 Host 上开端口，这些
字段没有可说的对象。`open_reach` 两种行上都填：在本地转发的行上，它是范围的两个地址中哪一个在
Tunnel Manager 服务器上打开了；只打开了 IPv6 那一个时，`local` 也是那个地址，见
[本地转发或代理打开了哪一半](#本地转发或代理打开了哪一半)。

计数是对所有行算的，不是对这一页算的：一台有二十五行的 Tunnel Manager 服务器，在十行一页上报出来的还是二十五，
而 `connected_tunnels` 数的是Tunnel Manager 服务器连上的隧道，不是恰好落在这一页上的那些。

**计数一共四个，四个都把两种转发合在一起数。** 在读这份答复的人看来，本地转发也是隧道，所以
这四个数说的是：Tunnel Manager 服务器运行的东西里有多少在跑、有多少正在自己回来、有多少在等人，不分它是哪一种。

| 计数 | 数的是什么 |
|------|------------|
| `desired_tunnels` | 两种合起来**应该**运行多少行：Host 处于启用状态的那些分配关系，加上开着的、Host 处于启用状态的本地转发 |
| `connected_tunnels` | 有多少行写着 `connected` |
| `reconnecting_tunnels` | 有多少行写着 `reconnecting`：没人动手也会自己回来的那些 |
| `error_tunnels` | 有多少行写着 `error` 或 `jump_host_disabled`：在等人的那些 |
| `total_rows` | 两种的行加起来的数，页就是从它上面切下来的 |

**把 `reconnecting` 和 `error` 分开数，是因为要人做的事不一样。** 重连中的行是自己在往回走，
出错的行是在等人；把两者合成一个数，就说不出眼前看到的是哪一种了。

**四个数彼此加不起来，本来也不是为了加起来。** `starting` 的行，以及卡在主机密钥上的行，三个
状态计数里哪一个都不算；后者由下面那两个 Host 的计数来回答。下面这些数是从一台有六行的 Tunnel Manager 服务器上取
回来的，其中一行在重连，两行出错。

```json
{
  "connected_tunnels": 3,
  "desired_tunnels": 6,
  "error_tunnels": 2,
  "host_keys_mismatched": 0,
  "host_keys_unapproved": 0,
  "page": 1,
  "reconnecting_tunnels": 1,
  "size": 10,
  "total_rows": 6
}
```

这些数之间值得比的有三处。

| 比较 | 是什么意思 |
|------|------------|
| `desired_tunnels` 大于 `connected_tunnels` | 本该转发流量的没有在转发。其中多少在自己往回走、多少在等你，由 `reconnecting_tunnels` 和 `error_tunnels` 说明，原因写在各自那一行的 `status` 和 `last_error` 里 |
| `error_tunnels` 大于零 | 有些行放着不管不会自己好。被拒绝的登录和被拒绝的主机密钥会一直停在那里，直到构成它的某样东西发生变化。要动手处理的东西，数的就是这个计数 |
| `total_rows` 大于 `desired_tunnels` | 存着一些谁都不想让它运行的行：关掉的本地转发写着 `off`，禁用 Host 的本地转发写着 `disabled`，两者都作为行留着，除了 `total_rows` 不进任何计数。禁用 Host 的隧道行不会留着：调谐会把它们删掉，所以它们也从 `total_rows` 里消失 |

**v3.13.0 给过的四个计数没有了，名字留下来的两个数的东西变多了。**`total_tunnels`、
`total_local_forwards`、`connected_local_forwards` 和 `desired_local_forwards` 只在这份答复里
待了一个版本，现在没有了；原本只数服务端口隧道的 `desired_tunnels` 和 `connected_tunnels`，
现在把本地转发也一起数。读这两个的脚本读到的会比以前大，读那没了的四个的脚本什么也读不到。
`GET /api/status/:hostId` 是另一个调用，仍然按一台 Host 的隧道返回 `total_tunnels` 和
`connected_tunnels`。

**它们旁边还有两个计数，这两个数的是 Host，不是隧道。**

| 计数 | 数的是什么 |
|------|------------|
| `host_keys_unapproved` | SSH 服务器出示了主机密钥，而自己还没有已批准密钥的 Host 有多少台 |
| `host_keys_mismatched` | 持有受信任密钥、却被出示了另一把的 Host 有多少台 |

这两个也是对所有行算的，不是对这一页算的。理由和前面那些计数一样，另外还多一条：一台负责四个
服务端口的 Host 会因为同一把密钥被拒绝四次，按页来数，同一个问题就会出现四遍。在等的是这两个
数加起来的那个数，它们背后的列表是 `GET /api/host-key`，见[主机密钥的批准](#主机密钥的批准)。

`status` 是下面几种之一：

| 值 | 含义 |
|----|------|
| `starting` | 行已写入，SSH 连接正在建立 |
| `connected` | Host 上的监听已打开 |
| `reconnecting` | 连接断开，或者一次 keepalive 没有响应，正在重建 |
| `error` | 这次尝试失败了。`last_error` 里写着原因 |
| `host_key_unapproved` | SSH 服务器出示了主机密钥，而这台 Host 没有已批准的密钥，连接被拒绝。见[主机密钥的批准](#主机密钥的批准) |
| `host_key_mismatch` | SSH 服务器出示的密钥不是这台 Host 信任的那把，连接被拒绝。见[主机密钥的批准](#主机密钥的批准) |
| `jump_host_disabled` | 这台 Host 的跳板路线上有一台 Host 已停用，什么都没有连接。计入 `error_tunnels`。见[跳板路线](#跳板路线) |

上面这些是**服务端口**的行会写的值。本地转发的行写的是本地转发报告的值，`disabled`、`off`、
`stopped` 也在其中，见[本地转发](#本地转发)。

`error_kind` 是给 `last_error` 属于哪一类失败起的名字，只给有地方可去的那一类：`forward_denied`
是 SSH 服务器拒绝打开转发端口。其余的失败，以及所有不是错误的行，这里都是空的。
它只说发生了什么，从不说为什么：让服务器拒绝的那几个设置，从这边看都
一模一样。

`jump_seq`、`jump_host_id` 和 `jump_reason` 在两种行上都说明连接在 Host 的跳板路线上哪里、为什么
停下，没有在路线上停下的行是 `0`、`0` 和 `""`。每个原因的含义见[跳板路线](#跳板路线)。

**`last_error_code` 和 `last_error_args` 让界面能用自己的语言说出 `last_error`。**
`last_error_code` 指明 `last_error` 是哪一句话，例如 `tunnel.error.local_bind_v4_failed`，
`last_error_args` 是这句话里写入的值，按句子称呼它们的名字给出。把这些值写进那句话的英文，得到的
就是 `last_error`，一字不差，所以读 `last_error` 的脚本读到的和以前一样，英文界面显示的也和以前
一样。本身就是一句话的值，比如跳板路线某一步失败里面的那个失败 `error`，或者绑定范围的一个地址为什么
没打开的 `v4_error`、`v6_error`，会在名字后面加 `_code` 的位置附上那句话的代码，界面先说它。连接被拒、
超时、名字解析失败、没有路由、登录被拒是网络或 SSH 库的失败：它们的代码说明是哪一种，英文原文整句
放在 `detail` 里。其余的失败，以及所有不是错误的行，`last_error_code` 为空，也完全不带
`last_error_args`。两种行都带着它们，Host 的 SOCKS5 代理也以 `socks_last_error_code` 和
`socks_last_error_args` 带着。告警里没有它们，告警只带英文的 `last_error`。

```json
{
  "status": "error",
  "last_error": "the IPv4 address of the bind scope could not be opened on the Tunnel Manager server, and the IPv6 one is not opened alone over it since a program holding the IPv4 address would be reached by what connects to it (127.0.0.1:15432: listen tcp4 127.0.0.1:15432: bind: address already in use)",
  "last_error_code": "tunnel.error.local_bind_v4_failed",
  "last_error_args": {
    "v4": "127.0.0.1:15432",
    "v4_error": "listen tcp4 127.0.0.1:15432: bind: address already in use",
    "v4_error_code": "tunnel.error.v4_address_in_use",
    "v4_detail": "listen tcp4 127.0.0.1:15432: bind: address already in use"
  }
}
```

### 转发端口开在哪里

写着 `connected` 的隧道，说明 SSH 连接已建立。这不等于转发端口可以连接：监听是由 **SSH
服务器**打开的，它绑定哪个地址是那台服务器的决定，不是这边的。tunnel-manager 请求的是分配关系
的绑定范围所指的那两个地址，没有选回环范围时，那就是通配地址 `0.0.0.0` 和 `::`。

**SSH 服务器对一次请求的应答，不是对它绑定了什么的测量。**转发请求的应答里只带端口，不带地址，
而这个程序也不会向那边问什么。决定绑定到哪里的，OpenSSH 是 `sshd_config` 里的 `GatewayPorts`，
Dropbear 是命令行上的 `-a` 标志。下面是对着 OpenSSH 实测的结果：

| `GatewayPorts` | 请求的地址 | 服务器实际绑定的 | 第二次请求 |
|----------------|------------|------------------|------------|
| `clientspecified` | `0.0.0.0` | `0.0.0.0` | `::` 成功打开 |
| `yes` | `0.0.0.0` | `0.0.0.0` 和 `::` | 拒绝 |
| `yes` | `127.0.0.1` | `0.0.0.0` 和 `::`，即所选的范围被忽略 | 拒绝 |
| `no` | `0.0.0.0` | `127.0.0.1` 和 `::1`，即所选的范围被忽略 | 拒绝 |

`man 5 sshd_config` 把 `yes` 写作 "force remote port forwardings to bind to the wildcard
address"，把 `no` 写作 "force ... available to the local host only"。**两者都是强制，都不问
客户端**，所选的范围能原样生效的设置只有 `clientspecified` 一个。拒绝也同样不等于端口是关着的：
在第一次请求里就把两个地址族都绑定了的服务器会拒绝第二次，完全没有 IPv6 的服务器也会拒绝，从
这里看是同一个应答。

每条隧道行上有三个字段，说明对这件事已知的信息。

| 字段 | 里面是什么 |
|------|------------|
| `server_banner` | SSH 服务器在握手时发送的版本标识，比如 `SSH-2.0-OpenSSH_10.5p1 Ubuntu-1ubuntu2`。它告诉你面前是哪一种服务器，而要在上面改什么，各家不一样 |
| `open_reach` | 两次请求里 SSH 服务器答应了哪一次：`both`；只收下 IPv4 而拒绝 IPv6 时是 `ipv4`，反过来是 `ipv6`；还什么都没测过，或者隧道因主机密钥或登录被拒而不再重试时是空值。两次都被拒绝的连接不是只到一半的隧道，而是失败的隧道，和其他失败一样记在 `status` 和 `last_error` 上 |
| `listen_addresses` | **Host 自己回答的**该端口正在哪些地址上等待连接，以逗号分隔，例如 `0.0.0.0,::`。转发打开之后，通过同一条 SSH 连接询问一次。即使服务器忽略了所选范围，这也是唯一还能说明问题的读数 - `GatewayPorts yes` 的 Host 对第二个请求回答否，却会在这里回答两个地址族。**空表示没有得到回答，而不是表示没有任何东西在监听。**没有 shell 的账户、既没有 `ss` 也没有本程序能读的 `netstat` 的 Host、以及尚未询问过的连接，都会让它为空 |

三者都在隧道建立时测一次，此后每次重连再测一次，而不是每读一次状态就测：决定这件事的是 SSH
服务器的配置，而配置在连接保持期间不会变化。

断了正在重试的隧道，在下一条连接立起来之前，带的是上一条连接得到的值。因主机密钥或登录被拒而不再
重试的隧道既不带 `open_reach` 也不带 `listen_addresses`，`local` 回到当初请求的 IPv4 地址：在有人
答复这次拒绝之前，Host 上什么都没打开。

**tunnel-manager 不会自己去连转发端口。** SSH 服务器不肯打开的端口，会让隧道处于错误状态，
`error_kind` 为 `forward_denied`；端口开在了哪里，由 `listen_addresses` 说明。请求的是什么，就是
分配关系的范围；服务器对一次请求答应或拒绝，并不等于端口开着或关着，所以状态界面从不说端口是开着的。

### 本地转发或代理打开了哪一半

本地转发和 SOCKS5 代理在 Tunnel Manager 服务器上，在范围的两个地址上都打开端口。它们在两个地址上
都立住，或者只在这台机器拥有的那一个地址上立住，也就是另一个根本不是能打开的地址时：没有 IPv6 的
机器上没有 `::1` 和 `::`，于是 IPv4 这一半单独立住。打开的是哪一个，记在转发的 `open_reach` 上
（状态行和 `GET /api/host/:id/local-forward`），代理的记在 Host 的 `socks_open_reach` 上：`both`；
只打开了 `127.0.0.1` 或 `0.0.0.0` 时是 `ipv4`；只打开了 `::1` 或 `::` 时是 `ipv6`；没有在运行，
或者第一次连接还没打开端口时是空值。只打开这台机器拥有的那一半不是出错的转发，记在 `status` 和
`last_error` 上。

**这里是测量值，而不是服务器的答复。** 端口由这台服务器自己打开，缺的那一半就是那个地址族在这台
机器上根本没有的那一半，比如没有 IPv6 的机器上的 `::1`。别的程序已经占着某一个地址上的端口则是
另一回事：那一半不打开，另一半也不立住，因为连到被占地址的客户端会连到那个程序，而不是这个转发。
这样的转发会像整个端口被占时一样整体失败，并把被占的地址写进 `last_error`。

这样的转发，状态行会像隧道行一样在 `local` 里写打开的那一半，状态界面在可连接地址一栏只画那个地址，
并在行下说明哪个地址没能打开。每次转发连接时都会重新测量，断开后正在重试的转发在 `open_reach` 里保留上一次连接打开的
结果，但在重新连上之前，状态界面在可连接地址一栏画 `-`。因主机密钥或登录被拒而不再重试的转发和代理不带这个值：在有人答复这次拒绝之前什么都没打开，
`open_reach` 和 `socks_open_reach` 是空值。

### 本地转发能不能到达目标

只有本地转发这一种会去试它的目标。本地转发的 `connected` 只说明 SSH 连接立着、本地端口开着，
对目标什么也没说，所以它一连上，就让 Host 通过这个转发的客户端所走的那条连接去连目标。拿回来的，
就是客户端过一会儿会被告知的结果：`GET /api/host/:id/local-forward` 里这条转发的 `forward_reach`
为 `reachable` 或 `unreachable`，这台 Host 的本地转发面板在“目标可达”一栏里显示它。一条既是
`connected` 又是 `unreachable` 的转发什么也运不了：端口在这边开着，到达它的每一条连接都被 Host 关掉。

转发连上之后量一次，连接立着而且值不是 `reachable` 的时候每个监控间隔再量一次，所以转发连上之后
才起来的目标，一个间隔之内就读成 `reachable`。转发的客户端也会立刻改这个值：连到了目标就是
`reachable`，连不到就是 `unreachable`。值是 `reachable` 的目标不会每个间隔都去连，所以后来停掉的
目标要等下一个客户端连不上时才读成停掉，在有客户端去连之前一直是 `reachable`。每个间隔都去连的话，
目标每次都会看到一条连接刚接受就在什么都没发的情况下被关掉，按来源地址数这种连接的服务（比如
MariaDB 的 `max_connect_errors`）攒够了就会把 Host 挡掉。日志里的警告在值变成 `unreachable` 时
写一次，值不变的时候不会每个间隔都写。连接一立起来，这个值就回到 `unknown`，直到这条连接被量过，
所以 `unknown` 是刚连上的转发，不是量出来的结果。断了正在重连的转发，在下一条连接立起来之前，
带的是上一条连接量到的值。什么都没在跑的转发根本没有这个值：关掉的转发，以及 Host 被禁用的转发，
不带 `forward_reach`，而不是把它还在跑时量到的值摆出来。因主机密钥或登录被拒而不再重试的转发也不带，
在有人答复这次拒绝之前它什么也运不了。

`GET /api/status/:hostId` 返回按这台 Host 算的 `total_tunnels` 和 `connected_tunnels`，
这两个只数这台 Host 的隧道，不数它的本地转发，这个调用本来也不带本地转发；把两种合在一起数的
是 `GET /api/status` 的那四个。`desired_tunnels` 和两个主机密钥计数都不带，另外还带上 Host
本身。它不分页，这台 Host 的每条隧道都在里面。

## 加密密钥

Host 的 SSH 密码在保存之前，用 AES-256-GCM 加密；它的私钥和私钥密码、证书的私钥、邮件密码，以及决定告警发往哪里的设置（见[告警](#告警)）也一样。密钥从 **Encryption key file** 这项设置
指定的文件里读，默认是 `keys/tunnel-manager.key`。那个文件不存在的话，第一次启动会生成一把 32
字节的密钥，权限 `0600`；已经存在的话，照原样读。

> **密钥丢了，已保存的密码和私钥就再也无法读取。** 除了把每台 Host 重新注册一遍，或者导入之前
> 导出的文件，没有别的办法。请把密钥文件和数据库文件一起备份，否则两者会对不上。

密钥文件如果同组或其他人读得到，启动会拒绝继续。用 `chmod 600` 把权限收窄再启动。在 Windows 上，
创建和读取密钥文件时都会调整 ACL，使只有所有者、SYSTEM 和 Administrators 能读取；数据库文件、日志文件
以及本程序为它们创建的目录也一样。归别的账号所有的密钥文件或密钥目录会被拒绝，因为它的所有者不管
ACL 怎么写都能读（见[作为服务安装](#作为服务安装)）。

启动时会用这把密钥去解密每台 Host 的密码、私钥和私钥密码。如果一个都无法解密，而其中至少有一个
被标记为加密过的，启动就会中止，而不是提供一个看起来正常、却无法连接任何一台 Host 的 API；只用私钥、
没有密码注册的 Host 也和有密码的 Host 一样会中止。请把保存它们时用的密钥文件放回原处。如果是这项
设置被改到了别的文件，请带 `-reset-settings` 启动一次（见[服务起不来的时候](#服务起不来的时候)）：它会把
所有设置恢复为默认值，其中密钥文件为 `keys/tunnel-manager.key`，Host 保持不变。密钥放回去之前
API 不会起来，所以那个文件真的丢了的话，只能把数据库文件挪开、重新启动，然后把 Host 重新注册一遍，
或者导入导出的文件（见[导出与导入](#导出与导入)）：导出文件是用另设的密码加密的，不是用这把密钥。
如果能解密一部分、无法解密另一部分，无法解密的那些 Host 会在一条警告里列出，它们的隧道不会建立，
已保存的值保持不变：一个无法解密的值，别处再也没有副本，被覆盖就丢失了。请通过 API 重新设置那几个。
服务运行期间，这样的值在隧道第一次用到它时记一次日志，在它被替换之前不会每一轮调谐都再记。

这项设置里的路径，是相对数据库文件所在的目录来解析的，所以默认值把密钥放在数据库旁边的
`keys/` 里。它必须留在那个目录底下：绝对路径会被拒绝，还接受的时候存下来的那种，会在下次启动
时被放回默认值。启动时会把打开的那个文件的绝对路径记进日志，所以日志里写着读的是哪把密钥。
见[文件放在哪里](#文件放在哪里)。

**改这项设置，密钥会跟着过去。** 改 `security_key_file` 的保存和设置导入，在保存任何东西之前，
先把当前所用的密钥以权限 `0600` 写到新路径，需要的上级目录也一并创建，所以下次启动读到的是能打开
已保存密码的那把密钥。那里已经有文件的话，只有它存的就是当前所用的密钥时才接受，用另一种写法指向
同一个文件的路径就属于这种情况。存的是别的东西的话，那个文件保持原样，这次修改以 `400` 和
`settings.security_key_file.another_key`（导入为 `import.settings.security_key_file.another_key`）
拒绝；密钥写不进去的话，以 `500` 和 `settings.security_key_file.write_failed`（导入为
`import.settings.security_key_file.write_failed`）回应。无论哪种情况，都不会保存任何东西。旧路径上
的文件保持不动。

## 以非 root 用户运行

这个进程不用 root 也能启动。它会记一条 `not running as root` 的警告，然后尽可能提高上限。

- 它会尝试把文件描述符上限提高到 65535。没有 root 时，软上限最多只能提高到硬上限，而硬上限更低
  时，它会记一条 `max ulimit is low` 然后继续运行。要运行很多隧道的话，请事先把硬上限调高。
- 1024 以下的 API 端口，非 root 进程无法绑定。请用 1024 或更大的端口，或者给可执行文件加上
  `CAP_NET_BIND_SERVICE`。本地转发的 `local_port` 也由这个进程自己打开，所以同样适用。
- 这个进程必须**能写数据库文件所在的那个目录**。初始密码文件在第一次启动时写到那里，无法写入
  的目录会让启动中止，因为一个谁也读不到密码的账号，就是一个谁也登不进去的 API。

`service_ports.local_port` 小于 1024 的话，Host 上的 sshd 不会打开它。那个监听是 sshd 创建
的，不是 Tunnel Manager 创建的，所以这条限制针对的是为这台 Host 注册的那个 SSH 账号，而不是
Tunnel Manager 自己在哪个账号下运行。正如 ssh(1) 所说，特权端口只为 root 用户转发。Host 上的
SSH 账号不是 root 的话，请把 `local_port` 留在 1024 或更大。

### 文件归属与服务账号

没有第二个目录要安排。密钥和日志默认落在数据库文件所在目录下的 `keys/` 和 `logs/` 里，所以
一个有权写那个目录的账号，需要的就都齐了。日志文件无法创建不会让启动中止：文件日志关闭，
控制台照样什么都有，原因写在 `logging to file is disabled` 这条警告里。例外是在 Windows 上，已经存在
的日志目录或日志文件归服务不信任的账号所有时，启动会中止（见[作为服务安装](#作为服务安装)）。

用 systemd 的话，`-install` 写出的 unit 里是 `User=root`。改账号时
别动 `StateDirectory=`：

```ini
[Service]
User=tunnel-manager
Group=tunnel-manager
```

`StateDirectory=tunnel-manager` 会让 `/var/lib/tunnel-manager` 归 `User=`/`Group=` 所有，
本来就在那里、属于 root 的目录也会跟着换主。已有的密钥文件也得让那个账号读得到，所以请改它的
属主，权限还留在 `0600`。

容器以 `tm`（uid `10888`、gid `10888`）运行程序。镜像以 root 启动只是为了交出 `/data`：`/data`
不存在就创建它，把 `/data` 以及其中还不是 `10888:10888` 的每个文件的属主改掉，然后在启动程序之前
切换到 `tm`。docker 以 root 创建的新 `./_data`，和旧镜像留下的归 root 所有的目录，都这样起来，
宿主机上什么都不用做，第一次之后的启动什么也不改。权限不动，所以 `keys/` 和 `logs/` 仍是
`0700`，程序写的文件仍是 `0600`。要回到以 root 运行的镜像，什么都不用改，因为 root 能读归
`10888` 所有的文件；要把文件交给宿主机上的另一个账号，请手动 `chown`。

想以另一个账号运行，给 docker-compose.yaml 里的服务加上 uid 不是 `0` 的 `user: "<uid>:<gid>"`。
这时镜像不改任何属主，直接以那个账号启动程序，所以宿主机上的 `./_data` 必须已经归那个 uid 所有。
root 的 `user:`（`"0:0"` 或 `root`）和不写一样：属主会被改掉，程序以 `tm` 运行。文件描述符上限来自
docker-compose.yaml 里的 `ulimits`，和容器里用哪个账号没有关系。

## 许可证

Apache License 2.0
