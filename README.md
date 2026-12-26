# <img src="internal/web/static/icons/logo.svg" alt="" width="36" align="absmiddle" /> Tunnel Manager

[한국어](docs/README.ko.md) · [日本語](docs/README.ja.md) · [中文](docs/README.zh.md)

![Tunnel Manager: add three service ports and six Hosts, some behind others on a jump route of one or two hops, approve the host keys, give a service port to one more Host from its row, reach the service through the tunnel, add a local forward, see both in the status screen, switch off a jump host, and turn on a SOCKS5 proxy](docs/demo.gif)

**Tunnel Manager publishes a service on machines that have no route to it.** It
connects to those machines over SSH, has each of them open a port, and carries
whatever arrives on that port back through the SSH connection to the service.
A machine it cannot reach directly is reached through other Hosts on a jump
route, one hop or several, the way `ssh -J` does. It then keeps the tunnels up:
one that drops is built again, and a screen in the browser shows what each of
them is doing.

It is one file. The database is a SQLite file it creates itself, the settings
are in that file and are changed in the browser, and the UI and the API are
compiled into the binary. There is nothing to install beside it and nothing to
configure before the first start.

**Service port: the Host opens the port.** Each Host that carries a service
port opens `local_port`, and tunnel-manager carries every connection that
arrives there to `service_address:service_port`.

```mermaid
flowchart LR
    client([A client that reaches the Host])
    subgraph host [Host - an SSH server you register]
        port[["local_port<br/>opened by the SSH server"]]
    end
    subgraph here [Tunnel Manager server]
        tm[tunnel-manager]
    end
    service[("service_address:service_port<br/>any address tunnel-manager can reach")]

    tm ==>|"1. connects over SSH and asks for the port"| port
    client -->|"2. connects to local_port"| port
    port -->|"3. through the SSH connection"| tm
    tm -->|"4. connects to the service"| service
```

**Local forward: the Tunnel Manager server opens the port.** It runs the other
way, the way `ssh -L` does. tunnel-manager opens `local_port` on the Tunnel
Manager server and carries
every connection to it over the SSH connection of a Host to
`target_address:target_port`, an address that Host reaches.

```mermaid
flowchart LR
    client([A client that reaches the Tunnel Manager server])
    subgraph here [Tunnel Manager server]
        port[["local_port<br/>opened by tunnel-manager"]]
        tm[tunnel-manager]
    end
    subgraph host [Host - an SSH server you register]
        sshd[SSH server]
    end
    target[("target_address:target_port<br/>any address the Host can reach")]

    tm ==>|"1. opens local_port, then connects over SSH"| sshd
    client -->|"2. connects to local_port"| port
    port -->|"3. through the SSH connection"| sshd
    sshd -->|"4. connects to the target"| target
```

What the Tunnel Manager server runs is made of three things. You register a Host and a
service port, tick which Hosts carry which service port, and one assignment is
what one tunnel is built from.

| Part | What it is |
|------|------------|
| Host | An SSH server to connect to: address or host name, port, user, and a private key or a password, and the jump hosts it is reached through when it is not reached directly |
| Service port | The service to publish, at any address the Tunnel Manager server can reach, and the port to open on the Hosts that carry it |
| Assignment | Which Host carries which service port. One assignment that is switched on, on a Host that is enabled, is one tunnel |
| Local forward | A port opened on the Tunnel Manager server, carried through one Host to an address that Host reaches |

The last row is optional and is the second picture above. A local forward
belongs to the Host it is made on and is added from the **Local forwards** button
in the row of that Host.

## How it differs

A port forward is usually set up once and left alone: an `ssh -R`, `-L` or
`-D` command, perhaps under autossh or in a systemd unit, one per forward.
Tunnel Manager keeps the forwards as records and runs what the records say.

- **Reverse tunnels built from service ports.** A service is stored once, as
  the address it answers on from the Tunnel Manager server and the port the
  Hosts open for
  it. Assigning it to Hosts makes each of them open that port and carry what
  arrives back to the service, the way `ssh -R` does, so one service is
  published through several Hosts and one Host carries several services,
  without a command for every pair.
- **Local forwards on the same Hosts.** The `ssh -L` direction is kept the
  same way: a port opened on the Tunnel Manager server that reaches, through a
  Host, an
  address only that Host reaches. It is stored with its Host, built again when
  it drops, and listed in the same status table as the tunnels. A Host can also
  be a SOCKS5 proxy, the way `ssh -D` does.
- **Hosts behind other Hosts.** A Host can carry a jump route, the jump hosts
  to reach it through, the way `ssh -J` does, up to 8 of them. Its
  tunnels, its local forwards and its SOCKS5 proxy all take the route, and a
  connection that stops on it says at which Host and why.
- **Records, not a pile of commands.** Hosts, service ports and assignments are
  rows in the database. A reconcile pass keeps the running tunnels equal to the
  stored ones and builds a dropped one again, doubling the wait after each
  failure in a row up to a ceiling. One status screen shows how many should be
  running, how many are connected and how many are in error.
- **Reach chosen per forward, and shown where it landed.** Each assignment and
  each local forward opens its port on every interface or on loopback alone.
  For a tunnel, the status shows what the SSH server answered and what the Host
  has listening, since that server has the last word on the bind (`GatewayPorts`
  on OpenSSH); for a local forward, the Host tries the target and the local
  forwards of the Host show whether it answered. A SOCKS5 proxy opens on loopback unless
  you pick every interface, and the proxy and the local forwards can be limited
  to a list of client addresses.
- **Alerts.** A webhook or a mail when a tunnel, a local forward or a proxy
  stays down past a delay you set, and another when it comes back.
- **Settings in one place.** The settings are in the database and are changed
  in the browser. The whole configuration moves as one file sealed with a
  password, and importing it replaces the tunnel configuration that was there.
  SSH passwords, private keys and the webhook and mail settings are
  kept encrypted with the key file of the Tunnel Manager server.
- **Also:** API tokens limited to their scopes, Prometheus metrics at
  `/api/metrics`, one binary that installs itself as a service with
  `-install`, and screens in thirteen languages.

## What it does

- Builds a tunnel for every assignment, watches it, and builds it again when the
  connection drops.
- Opens local forwards as well: a port on the Tunnel Manager server that
  reaches, through a Host, an address only that Host can reach. They are kept up the same way.
- Turns a Host into a SOCKS5 proxy, the way `ssh -D` does: a browser pointed at
  a port on the Tunnel Manager server reaches whatever that Host reaches, limited to the
  client addresses you allow.
- Reaches a Host through other Hosts along its jump route, several hops deep,
  for its tunnels, its local forwards and its SOCKS5 proxy alike.
- Says what the SSH server answered for the forwarded port and what the Host
  has listening once the tunnel is up, since which address the port is bound to
  is that server's decision.
- Serves the UI and the API over HTTPS, with a certificate it makes on the first
  start and one of your own once you register it.
- Keeps the SSH passwords, the private keys and the certificate key encrypted
  with a key file of the Tunnel Manager server.
- Carries the whole configuration to another Tunnel Manager server as one
  encrypted file.
  An import replaces every Host, service port and local forward there with what
  the file holds, after showing how much of each would go and come in.
- Lets a script call the API with a token made on the Settings screen, limited
  to the scopes it was made with.
- Serves the tunnel status as Prometheus metrics, for Prometheus or telegraf to
  scrape with a read token.
- Sends an alert to a webhook or by mail when a tunnel, a local forward or a
  SOCKS5 proxy stays down past a delay you set, and again when it comes back.
- Shows the screens in thirteen languages, picked in the corner of the browser
  or set for the Tunnel Manager server. The log file stays English.
- Runs on Linux, macOS and Windows as a single binary, with no C library and no
  database server behind it.

## Quick start

Download the binary for your platform from the
[releases page](https://github.com/jollaman999/tunnel-manager/releases), make it
executable and start it.

```bash
chmod +x tunnel-manager-linux-amd64
./tunnel-manager-linux-amd64
```

**On macOS, remove the quarantine attribute as well.** A file downloaded with a
browser carries `com.apple.quarantine`, and macOS refuses to start a binary that
carries it and is not notarized by Apple. Take the `darwin-arm64` binary on
Apple silicon and the `darwin-amd64` one on an Intel Mac:

```bash
chmod +x tunnel-manager-darwin-arm64
xattr -d com.apple.quarantine tunnel-manager-darwin-arm64
./tunnel-manager-darwin-arm64
```

A file fetched with `curl` carries no such attribute, and `xattr` then answers
`No such xattr`, which can be ignored.

On Windows there is nothing to make executable. Start it from a PowerShell:

```powershell
.\tunnel-manager-windows-amd64.exe
```

The first start creates the database, the account and the certificate, and
writes where the password of that account is:

```text
created the account with an initial password. Read the password from the file, log in with it,
and set a username and a password. The file is written with permission 0600 and holds the only
copy of the password  {"log_id": "account.created_with_initial_password",
"initial_password_file": "<dir>/initial-password"}
```

Where that file is on each platform, and how to read it, is in
[Reading the initial password](#reading-the-initial-password).

Open `https://127.0.0.1:8888/` in a browser. The certificate is one the
Tunnel Manager server signed for itself, so the browser warns about it; the fingerprint
to check that warning against is in the startup log and on the Settings screen.

Log in with an **empty username** and the password from that file, choose the
username and password the account will keep, and the setup deletes the file.
Then add a Host and a service port on their screens. The Status screen says what
each tunnel is doing.

The database goes under the user data directory of the platform unless `-db`
names a file. Docker Compose, the systemd unit and building from source are in
the reference below.

## Install as a service

`-install` makes this a service of the machine: the executable is put in place,
the data directory is made, the service is registered with systemd, launchd or
the Windows service control manager, and it is started. It comes up at boot from
then on, and is started again on its own when it exits.

```bash
sudo ./tunnel-manager-linux-amd64 -install
```

On Windows, run the same command from a PowerShell or a Command Prompt
started with **Run as administrator**:

```powershell
.\tunnel-manager-windows-amd64.exe -install
```

| Platform | Executable | Data |
|----------|------------|------|
| Linux | `/usr/local/bin/tunnel-manager` | `/var/lib/tunnel-manager/` |
| macOS | `/usr/local/bin/tunnel-manager` | `/Library/Application Support/tunnel-manager/` |
| Windows | `C:\Program Files\tunnel-manager\tunnel-manager.exe` | `C:\ProgramData\tunnel-manager\` |

**What is installed is the latest release**, downloaded from GitHub and checked
against the `SHA256SUMS` of that release, once the signature over that file
(`SHA256SUMS.sig`) has been checked against the release key the program
carries. The first line of `SHA256SUMS`, `# tunnel-manager vX.Y.Z`, is signed
with it and has to name the tag of the release. A signature, a version line or
a checksum that does not match stops the install. A release that cannot be
reached, one made before releases were signed, one up to v5.0.0, which carries
no version line, or one older than the executable that was run, is not a
failure: the executable that was run is installed instead, and the report says
which of the two landed.

`sudo tunnel-manager -uninstall` takes it away again. The service is stopped, the
registration goes and the installed executable is removed. **The data is kept**,
and the report says where it was left. `-purge` removes the data directory as
well, and what `-purge` removes cannot be brought back.

## Reading the initial password

The file `initial-password` is written in the directory the database file is
in. Which directory that is depends on how the Tunnel Manager server was
started; a `-db` given on the command line puts it beside that database file.

| How it was started | The file | Read it with |
|--------------------|----------|--------------|
| Linux, started directly | `~/.config/tunnel-manager/initial-password` | `cat ~/.config/tunnel-manager/initial-password` |
| macOS, started directly | `~/Library/Application Support/tunnel-manager/initial-password` | `cat ~/Library/Application\ Support/tunnel-manager/initial-password` |
| Windows, started directly | `%AppData%\tunnel-manager\initial-password` | `Get-Content "$env:APPDATA\tunnel-manager\initial-password"` |
| Linux, `-install` | `/var/lib/tunnel-manager/initial-password` | `sudo cat /var/lib/tunnel-manager/initial-password` |
| macOS, `-install` | `/Library/Application Support/tunnel-manager/initial-password` | `sudo cat '/Library/Application Support/tunnel-manager/initial-password'` |
| Windows, `-install` | `C:\ProgramData\tunnel-manager\initial-password` | `Get-Content C:\ProgramData\tunnel-manager\initial-password`, from a PowerShell started with **Run as administrator** |
| Docker Compose | `./_data/initial-password` | `docker compose exec tunnel-manager cat /data/initial-password` |

On Linux, `$XDG_CONFIG_HOME/tunnel-manager/` takes the place of
`~/.config/tunnel-manager/` when that variable is set.

**An installed service keeps the file where only root reads it.** The service
runs as `root` (`LocalSystem` on Windows), and the data directory is made with
permission `0700`, so `cd` into it or `cat` from an ordinary account answers
`Permission denied`. `sudo cat` reads the file without switching to a root shell.
On Windows the file lets only its owner, SYSTEM and Administrators read it.

## Where to read more

[docs/reference.md](docs/reference.md) is the whole of it.

| Section | What is in it |
|---------|---------------|
| [How it works](docs/reference.md#how-it-works) | The reconcile loop, the assignments, one tunnel end to end, local forwards, the SOCKS5 proxy of a Host, jump routes |
| [Install and run](docs/reference.md#install-and-run) | The flags, where the files go, Docker Compose, systemd, from source |
| [Installing as a service](docs/reference.md#installing-as-a-service) | The four flags, what an install does over one that is already there, what a removal reads the paths from |
| [HTTPS and the certificate](docs/reference.md#https-and-the-certificate) | The browser warning, registering a certificate of your own, renewing, turning HTTPS off |
| [First startup and the account](docs/reference.md#first-startup-and-the-account) | The initial password, the setup, changing the credentials |
| [The built-in UI](docs/reference.md#the-built-in-ui) | What each screen shows and does, and the languages it comes in |
| [Settings](docs/reference.md#settings) | Every setting, what it applies at, the alerts, and the way back when the server will not start |
| [API endpoints](docs/reference.md#api-endpoints) | Every call, with the login and the CSRF token a script needs |
| [Reading the tunnel status](docs/reference.md#reading-the-tunnel-status) | The four counts, what a status means, and where the forwarded port is opened |
| [Encryption key](docs/reference.md#encryption-key) | What it encrypts and what losing it costs |
| [Running as a non-root user](docs/reference.md#running-as-a-non-root-user) | The file descriptor limit, the ports, the ownership of the files |

The manual inside the UI says the same as the first sections of that file. It is
a tab of its own, and the login screen opens it in a panel for somebody who
cannot sign in yet.

## License

Copyright 2025-2026 jollaman999. Apache License 2.0. See [LICENSE](LICENSE).
