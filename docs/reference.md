# Tunnel Manager reference

[Back to the README](../README.md)

This is everything: the install, the settings, the API and what the screens do.
The [README](../README.md) is the short version.

Tunnel Manager opens SSH tunnels and keeps them open. You register the SSH
servers it should log in to (a **Host**) and the services it should publish (a
**service port**), say which Host carries which service port, and it builds one
tunnel per assignment and watches it from then on. It is a single binary that
serves a REST API, a browser UI and the tunnels themselves.

The tunnels are **reverse** tunnels, which means the listening socket is opened
on the Host and not on the Tunnel Manager server. A client that
connects to `local_port` **on the Host** is carried through the SSH connection to
Tunnel Manager, which then connects to `service_address:service_port` and copies the
bytes in both directions. That is how a service only Tunnel Manager can reach is
made reachable from the Host. A [local forward](#local-forwards) and the
[SOCKS5 proxy of a Host](#a-socks5-proxy-on-a-host) are the two things that run
the other way: the port is opened on the Tunnel Manager server and the
connection is made
from the Host.

| What you register | Fields | What it is |
|-------------------|--------|------------|
| Host | `address`, `port`, `user`, `private_key`, `key_passphrase`, `password`, `description`, `enabled`, `jump_host_ids`, `socks_enabled`, `socks_port`, `socks_bind_scope`, `socks_allowed_sources` | An SSH server Tunnel Manager logs in to. It logs in with a private key, with a password, or with both; at least one of the two is required. The key, its passphrase and the password are all stored encrypted. `jump_host_ids` is the [jump route](#a-jump-route) it is reached through, when it is not reached directly. The `socks_` fields are the [SOCKS5 proxy](#a-socks5-proxy-on-a-host) it may carry. |
| Service port | `service_address`, `service_port`, `local_port` | The service to publish, and the port opened on every Host that carries it. |
| Assignment | `host_id`, `sp_id`, `bind_scope` | One Host paired with one service port: this Host is to carry it. It is what a tunnel is built from, and it is made for you as a Host or a service port is registered. `bind_scope` is how far its forwarded port is asked to reach on the Host, `loopback` or `wildcard`, and the wildcard where it is not given. |
| Local forward | `local_port`, `bind_scope`, `target_address`, `target_port`, `description` | A port opened on the Tunnel Manager server, whose connections are carried through the SSH connection of one Host to `target_address:target_port` as the Host sees it. It belongs to that Host alone. |

`address`, `service_address` and the `target_address` of a local forward take a
host name or an IPv4 or IPv6 address. A name is looked up each time a
connection is made and not when it is stored, so a name that moves to another
address is followed from the next connection on. `address` and
`service_address` are looked up by the Tunnel Manager server, and
`target_address` by the
Host. An IPv6 address is written plainly, as `2001:db8::1`, and the brackets a
dialer needs are put on where the address is used. A zone, as in
`fe80::1%eth0`, is refused.

**These three fields were `ip`, `service_ip` and `target_ip` before v3.14.0.** A
request that still sends an old name is refused with `400` under
`request.field_renamed`, naming the old field and the new one, rather than
having the field dropped without a word. A file exported by an earlier release
still imports: the old names are read there.

**One assignment that is switched on, on a Host that is enabled, is one tunnel.** A Host that carries
three service ports runs three tunnels, and a Host that carries none runs none
however many service ports are stored. A request that registers a Host assigns
it every service port there is, and one that registers a service port assigns it
to every Host there is, unless the request says otherwise, so a script written
before the assignments existed still runs every combination. The add forms on
the screen say otherwise to begin with: their tick that assigns everything is
clear, so a Host or a service port added there carries nothing until it is
picked. What a Host carries is changed with the **Service ports** button in its
row on the Hosts screen and through
[the service ports a Host carries](#the-service-ports-a-host-carries), and which
Hosts carry a service port with the **Hosts** button in its row on the Service
Ports screen and through
[the Hosts that carry a service port](#the-hosts-that-carry-a-service-port).

**A Host is logged in to with a key, with a password, or with both.** Send
`private_key` as the text of a PEM private key file, and `key_passphrase` next to
it when the key is protected by one. The key is read as it is registered, so a
file that is not a key, a key that needs a passphrase that was not given, and a
passphrase that does not open the key are all refused there and then instead of
at the next connection. Where both are registered the key is offered first and
the password is what the connection falls back to, so putting a key on a Host
whose tunnels are running cannot take them down. A key registered while those
tunnels are up is used the next time the connection is made.

Neither the key, nor its passphrase, nor the password ever leaves the process
again: no answer carries them, and a Host that is edited comes back with those
boxes empty. An empty box leaves what is stored as it is, and a key that is sent
replaces the stored key and its passphrase together.

**There is nothing to install beside the binary.** The database is a SQLite file
the process creates itself, the settings are kept in that file and are changed on
a screen in the browser, and the UI is compiled into the executable. No database
server, no configuration file, no directory that has to travel next to it.

## Contents

- [Requirements](#requirements)
- [How it works](#how-it-works)
- [Install and run](#install-and-run)
- [HTTPS and the certificate](#https-and-the-certificate)
- [First startup and the account](#first-startup-and-the-account)
- [The built-in UI](#the-built-in-ui)
- [Settings](#settings)
- [Updates](#updates)
- [Uninstall](#uninstall)
- [Calling the API from a script](#calling-the-api-from-a-script)
- [OpenAPI and the Swagger UI](#openapi-and-the-swagger-ui)
- [API endpoints](#api-endpoints)
- [Reading the tunnel status](#reading-the-tunnel-status)
- [Encryption key](#encryption-key)
- [Running as a non-root user](#running-as-a-non-root-user)
- [License](#license)

## Requirements

To run a release binary: nothing. It carries the SQLite engine, the UI and
everything else it needs.

| To do this | You need |
|------------|----------|
| Run a release binary | Nothing else |
| Build from source | Go 1.27 or newer |
| Run the container | Docker and Docker Compose |

The SQLite driver is a pure Go one (`github.com/glebarez/sqlite` over
`modernc.org/sqlite`), so the binaries are built with `CGO_ENABLED=0` and need no
C library on the machine they land on.

### Platforms

`make release` builds a binary for each of these. `go build` works on anything
else Go supports, with the note below.

| Platform | Release binary |
|----------|----------------|
| Linux amd64 | `tunnel-manager-linux-amd64` |
| Linux arm64 | `tunnel-manager-linux-arm64` |
| macOS Intel | `tunnel-manager-darwin-amd64` |
| macOS Apple silicon | `tunnel-manager-darwin-arm64` |
| Windows amd64 | `tunnel-manager-windows-amd64.exe` |

On Unix the process raises its own limit on open file descriptors at startup,
because every tunnel holds several of them. Windows has no such per process
limit to raise, so that step does nothing there. Nothing else differs.

The connections carried by every local forward, SOCKS5 proxy and service port
together are held to that soft limit less 256, and never fewer than 64; on
Windows the ceiling is 65279. The 256 are left to the database, the log, the
listeners and the SSH connections. A connection that arrives over the ceiling is
closed as soon as it is accepted, and is logged as
`tunnel.connection_limit_reached` at most once a minute for each forward, with
the number closed since the line before. When the process or the system runs
out of descriptors anyway, a local port or a proxy waits and accepts again, from
5ms doubling up to a second, rather than dropping the forwards of the Host.

The ceiling comes from the limit of the process alone. On a system whose own
limit, `fs.file-max`, is close to the `LimitNOFILE=65535` of the systemd unit or
the `nofile` of docker-compose.yaml, tunnel-manager filling up to its ceiling can
leave other processes unable to open a file. Lower `LimitNOFILE` there.

The bundled systemd unit is for Linux. On the other platforms the process has to
be kept running by whatever that system uses.

The Linux and Windows `amd64` executables and both macOS ones have been run. The
Linux `arm64` one is built and checked by the compiler and the vet tool for its
platform, and no more than that.

## How it works

### The reconcile loop

Tunnel Manager holds two pictures of the world and keeps comparing them.

| Picture | What it is | Where it comes from |
|---------|------------|---------------------|
| Desired | Every assignment that is switched on, on every Host that is enabled | The `hosts`, `service_ports` and `host_service_ports` rows |
| Actual | The tunnels that are running right now | The manager inside the process, and the `tunnels` rows it writes |

A **reconcile pass** compares the two and closes the gap: what is desired but not
running is started, what is running but no longer desired is stopped, and a
tunnel whose connection settings (server address, remote address, local port,
user, password) no longer match the rows is stopped and started again with the
new ones.

This is what an API request does now:

```text
POST /api/service-port
  transaction { INSERT INTO service_ports } commit
  wake the reconcile loop
  201 Created          <- the answer does not wait for any tunnel

reconcile loop
  desired = the assignments switched on whose Host is enabled
  actual  = the running tunnels
  desired but not running  -> start
  running but not desired  -> stop
  running with stale settings -> stop and start again
```

A pass runs at three moments:

| When | Why |
|------|-----|
| At startup, before the API answers anything | The tunnels of the stored rows are up by the time the first request can ask about them |
| Right after a `POST`, `PUT` or `DELETE` is committed | The change takes effect at once instead of waiting for the next tick |
| Every reconcile interval, 5 seconds by default | Anything a failed pass left undone is tried again |

Because the answer is sent before the tunnel exists, **a write that succeeds does
not mean the tunnel came up.** `GET /api/status` is what answers that. See
[Reading the tunnel status](#reading-the-tunnel-status).

### Assignments

**A tunnel stands for an assignment and for nothing else.** The
`host_service_ports` table holds one row per pair of a Host and a service port,
and the pair is the whole of the row, so the database itself refuses to hold the
same assignment twice.

| What happens | What becomes of the assignments |
|--------------|---------------------------------|
| A Host is registered | It is given every service port that is stored at that moment, unless the request sends `assign_all_service_ports` as false |
| A service port is registered | Every Host that is stored at that moment is given it, unless the request sends `assign_to_all_hosts` as false |
| A Host is disabled | They stay where they are. Its tunnels are stopped, and enabling it again brings them back |
| One assignment is switched off | It stays, with its scope. Its tunnel alone is stopped, and switching it on again brings it back |
| A Host or a service port is deleted | The assignments naming it go in the same transaction |
| The first startup after the upgrade that added the table | Every Host is given every service port |

The last row is what an upgrade needs. Every Host carrying every service port
was what the reconcile loop assumed before the table existed, so it was stored
nowhere, and a startup that left the new table empty would read as "no Host
carries anything" and take every tunnel down. It is filled in on the startup
that creates the table and on no other: a later startup would put back the
assignments that have since been taken away, which is the whole of what the
table is for.

An assignment naming a Host or a service port that is not there builds nothing
and is passed over by a reconcile pass. Nothing can be built from it: the
address, the port and the credentials all sit on the rows that are gone.

**How far the forwarded port reaches is part of the assignment.** `bind_scope`
on the row says which addresses on the Host the port is asked to be opened on,
and it names a pair of them rather than one.

| `bind_scope` | What is asked for on the Host | What it is for |
|--------------|-------------------------------|----------------|
| `loopback` | `127.0.0.1` and `::1` | The port is to answer on the Host itself and nowhere else |
| `wildcard`, and the empty value | `0.0.0.0` and `::` | The port is to answer wherever the Host can be reached |

**Both addresses of the pair are asked for**, because neither address family
stands in for the other: a client that connects to `::1` does not reach a port
opened on `127.0.0.1`, and the same holds for the two wildcards. Whoever picks a
scope picks it for the machine and not for one family, so both are asked for and
the tunnel row says which of them the SSH server took, see
[Reading the tunnel status](#reading-the-tunnel-status). There is no box for an
address typed in by hand: this program never asks a Host what interfaces it has,
so an address written here would be a guess, and a wrong guess is a forward that
never opens and says nothing.

The scope is held by the assignment because the Host and the service port both
have a say in it. One Host carries several service ports, and one of them may be
meant for that machine alone while the next is to be reached from elsewhere; one
service port is carried by several Hosts, and only some of them face a network
nobody else should reach in over. Either end on its own forces one answer on the
other.

An assignment stored before the column existed holds the empty value, which is
the wildcard, so an upgrade takes reach away from nothing that is running. A
Tunnel Manager server that set a bind address on the **Host** in v3.8.3 has that answer
carried onto every assignment of that Host: a loopback address there becomes
`loopback`, and every other answer, the empty one and an address of an interface
of the machine among them, becomes the wildcard. It is carried on the startup
that adds the column and on no other, the way the assignments themselves are
filled in once, or a later startup would write over what has been chosen since.

### A single tunnel

```mermaid
sequenceDiagram
    participant Host as Host (SSH server)
    participant Bastion as Tunnel Manager
    participant WAS as Service

    rect rgb(255, 255, 220)
        Note over Host,WAS: Initial Setup Phase
        Bastion->>Host: SSH Authentication (Password)
    end

    rect rgb(255, 255, 220)
        Note over Host,WAS: Tunnel Creation Phase
        Bastion->>Host: Create SSH Tunnel
        Note right of Bastion: For each assigned service port, both addresses of its bind scope: -R bindAddress:localPort:remoteIP:remotePort
    end

    rect rgb(255, 255, 220)
        Note over Host,WAS: Service Access Phase
        Host->>Host: Connect to localPort (listener bound to bindAddress)
        Host->>Bastion: Forward Traffic through tunnel
        Bastion->>WAS: Forward to remoteIP:remotePort
        WAS-->>Bastion: Response
        Bastion-->>Host: Response through tunnel
    end

    Note over Host,WAS: Monitoring & Auto-reconnect
    loop Every monitoring interval
        Bastion->>Host: keepalive@tunnel check
        alt Connection Lost
            Bastion->>Host: Reconnect SSH Tunnel
        end
    end
```

**The host key of the Host is checked before any of this.** The check runs
inside the handshake, so a server that is not the one the Host is trusted on is
never offered the password or the private key, and a Host whose key nobody has
approved builds no tunnel at all. See [Host keys](#host-keys).

Which addresses are asked for is `bind_scope` on the assignment, the wildcards
where nothing was chosen, see [Assignments](#assignments). Both of them are
asked for over the one SSH connection, so **one tunnel holds two forwards**, and
a server that opens one and refuses the other leaves the tunnel carrying traffic
over half of what was asked for. The row stays one row, because one row is what
somebody chose.

Whether a listener on the Host really opens where it was asked for is up to the
SSH server on the Host. When its `GatewayPorts` is off, the listeners are bound
to the loopback addresses whatever was asked for, and when it is on they are
bound to every interface even where the loopback scope was chosen. What the
server answered and what the Host has listening are on the status, see
[Where the forwarded port is opened](#where-the-forwarded-port-is-opened).

Every connection the Host carries back is dialled to the service from here on
its own. A service that cannot be reached closes that one connection, and the
failure is logged as `tunnel.remote_dial_failed` at most once a minute for each
tunnel, with the number of connections that failed since the line before.

The monitoring interval and the reconcile interval are two different jobs. The
monitor asks a tunnel that is already up whether it is still alive and reconnects
it when it is not. The reconcile loop asks whether the right set of tunnels
exists at all.

**The monitor waits as long as the monitoring interval for the keepalive
reply**, and never less than 3 seconds. The SSH server answers the keepalive
behind whatever traffic the connection is carrying, so a live server on a busy
link can take a while. **What the server sends meanwhile counts as an answer
as well**: the wait goes on while data keeps arriving on the connection, so a
bulk transfer on a slow link that holds the reply back for longer than the
interval does not drop a connection that is alive. When neither the reply nor
anything else has arrived for that long, the connection is closed and built
again. Over a jump route only what arrives from the Host at the end counts, not
what a jump host sends.

**A connection that keeps failing waits longer each time.** The first wait
before it is tried again is the monitoring interval, and every failure in a row
doubles the next one up to `reconnect_max_interval_sec`, 60 seconds by default,
where it stays. A connection that stands puts the wait back to the monitoring
interval. A ceiling below the monitoring interval leaves every wait at the
interval. The same holds for local forwards and SOCKS5 proxies.

**The forwards of a Host log in one first and then a few at a time.** Each of
them has a connection of its own, and all of them come at once at a start and
after an outage. The first logs in alone, and once it stands the others follow,
eight at the most at the same time, since OpenSSH drops connections at random
from the tenth that has not logged in yet (`MaxStartups`). When the first is
refused, or does not reach the Host, the others take that for their answer and
do not ask: a server that sees the same wrong login once for every forward shuts
the address out for a while (`PerSourcePenalties`), after the login was put right
as well. A Host passed through on the way is held to the same.

**Two failures are waited out by rules of their own.** A Host on the
[jump route](#a-jump-route) that refuses to open the channel to the next hop as
`administratively prohibited`, as a server where `AllowTcpForwarding` is `no`
does, refuses by its configuration, and no number of attempts changes that. It
is still tried again, since the change is made on that Host and nothing here
hears of it, but at the ceiling from the first failure. **Reconnect** on that
Host once its configuration is put right tries what runs through it again at
once, see [The built-in UI](#the-built-in-ui). A Host that refuses to open the
forwarded port of a tunnel most often still holds it for a session of
this tunnel that went away without closing, and lets it go moments later, so
the first three refusals in a row are tried again at the monitoring interval and
leave the doubling where it was. From the fourth refusal in a row the wait
doubles on from where the failures before them had left it. The log line that
says an attempt failed carries `retry_reason`, `jump_prohibited` or
`forward_denied`, when the wait was one of these, and no such field when it was
the doubling.

### Local forwards

**A local forward runs the other way from a tunnel.** A tunnel has the Host open
a port and carries what arrives there to a service the Tunnel Manager server
reaches. A local forward has **the Tunnel Manager server** open `local_port`, and carries every connection to
it over the SSH connection of a Host to `target_address:target_port`, an address the
Host reaches. It is what `ssh -L` does, kept up the way a tunnel is.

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

**A local forward belongs to one Host.** It is a row of its own, carried by the
Host it was made on and by no other, and there is no assignment for it: a
service port is shared by the Hosts that carry it, a local forward is not. It is
added, changed, switched off and on, and deleted from the **Local forwards**
button in the row of that Host on the Hosts screen, or through the API, see
[The local forwards of a Host](#the-local-forwards-of-a-host). Deleting the Host
deletes its local forwards in the same transaction.

**Every forward carries a number, and the numbers are handed out per Host.** It
is `number` in every answer, it counts from 1, and the first forward of one Host
and the first forward of another are both number 1, so a forward is named by the
Host and the number together: `/api/host/1/local-forward/1` and
`/api/host/2/local-forward/1` are two different forwards. A forward that is
added is given **the lowest number that Host is not already using**, so the gap a
delete leaves is what the next one added is given and the numbers of a Host run
1, 2, 3 with nothing missing. What that costs is that a number written down
somewhere else, in a log line or in a note, names the row that holds it now
rather than the row it was written about.

| Field | What it is |
|-------|------------|
| `local_port` | The port opened on the Tunnel Manager server, 1 to 65535 |
| `bind_scope` | Which addresses of the Tunnel Manager server it is opened on, see below. A create that leaves it out or sends it empty opens on `loopback`, and an update that leaves it out or sends it empty keeps what is stored |
| `target_address` | Where a connection goes from the Host: a host name, which the Host looks up, or an IPv4 or an IPv6 address |
| `target_port` | The port of the target, 1 to 65535 |
| `description` | Free text |
| `allowed_sources` | The addresses a client may connect to `local_port` from. Empty lets every address in. A create that leaves it out makes it empty, and an update that leaves it out keeps what is stored |
| `enabled` | Whether it runs. A create that leaves it out makes a forward that runs, and an update that leaves it out keeps what is stored |

**`bind_scope` here is about the Tunnel Manager server, not the Host.** It takes the same two
words an assignment does and names the same pairs of addresses.

| `bind_scope` | Where `local_port` is opened on the Tunnel Manager server |
|--------------|-----------------------------------------------------------|
| `wildcard`, and the empty value | `0.0.0.0` and `::`. A forward stored with no scope is on it |
| `loopback` | `127.0.0.1` and `::1`. This is what a create that leaves the field out gets, from the API and from the add form on the screen alike |

**A forward added without a scope is opened on `loopback`.** Earlier releases
opened one the API added without `bind_scope` on the wildcard, and an update
that left `bind_scope` out moved the forward onto the wildcard. A forward
stored with no scope, which is one stored before the scope was written as a
word, stays on the wildcard where it has been running, and an update that
leaves `bind_scope` out leaves it there.

**The wildcard makes the Tunnel Manager server a door into the network of the
Host.** Anybody who can reach the Tunnel Manager server on `local_port` reaches `target_address:target_port` as the
Host sees it without logging in to the Host, because the SSH login is the one
tunnel-manager made. Choose `loopback` unless something other than the
Tunnel Manager server is meant to use the forward, and put a firewall in front of the port if
something is.

**`allowed_sources` limits who may connect to a forward on the wildcard.** It
takes what `socks_allowed_sources` of a
[SOCKS5 proxy](#a-socks5-proxy-on-a-host) takes, IPv4 and IPv6 addresses and
CIDR blocks separated by commas or spaces, as `192.0.2.0/24, 198.51.100.7`,
and a value that does not read is refused with `400` under
`local_forward.allowed_sources.invalid`. Empty lets every address in, which is
what every forward stored before the field existed does. A client from an
address that is not on the list is closed before anything is dialled for it,
and the refusals are logged as `tunnel.local_forward_source_refused` at most
once a minute for each forward. The list is held on either scope; the form asks
for it only on the wildcard, and a save from the form on `loopback` empties it.

Both addresses of the pair are tried, each in its own address family, and **one
of them opening is enough**: a machine without IPv6 opens the IPv4 half alone.
Where neither opens, a port another program holds for instance, the forward
reports `error` and tries again. On Windows the wildcard is opened as one
socket on `::` that takes both families instead, so a port another program
holds on any address is `error` there. On `loopback` Windows opens `127.0.0.1`
over a program that holds the port on the wildcard, and what connects to
`127.0.0.1` then reaches the forward and not that program.

**`local_port` is unique across every local forward and every SOCKS5 proxy**,
whichever Host carries them, because every one of them opens its port on the
same Tunnel Manager server. A second forward on a port that another forward or the
[SOCKS5 proxy](#a-socks5-proxy-on-a-host) of a Host takes is refused with
`409`, and so is a forward on
the port this server is stored to listen on (`api_port`) or on the port it
listens on now, when a start moved to another one. The same check is made
the other way when `api_port` changes, by a save on the Settings screen or by a
settings import: a port a forward or a SOCKS5 proxy opens is refused with `409`
and nothing is stored. The refusal carries that forward, or that Host in
`socks_host`, and `suggested_port`, the first port above it that no forward, no
SOCKS5 proxy, the stored `api_port`, the port listened on now and the asked for
one hold, and
the Settings screen answers it with a panel that moves the forward or the proxy
to another port, or on a save the API port instead. A token made without `read`
is told the Host by its id and not where the forward reaches, see
[With an API token](#with-an-api-token). A port below 1024 is opened by this process itself, so it is held to
the rule in [Running as a non-root user](#running-as-a-non-root-user).

**A forward that is switched off still holds its `local_port`.** It opens no
port and makes no SSH connection, but every check above counts it as it counts
one that runs, so another forward, a SOCKS5 proxy or `api_port` is refused that
port with `409` all the same, and switching it on again never finds its port
given away.

**A local forward runs while it is switched on and its Host is enabled**, and on
no other Host. Switching it off stops it on the next reconcile pass: its port is
closed and its SSH connection is dropped. The
reconcile loop starts, rebuilds and stops local forwards the way it does tunnels:
one row is an SSH connection of its own, or a few while it is busy (below), and
a forward whose Host, credentials,
trusted host key, port, scope, target or allowed sources changed is stopped and
started again. A change to the description alone rebuilds nothing.

**`local_port` is opened before the Host is dialled, and is closed between
attempts.** Each attempt opens the port first and makes the SSH connection after
it, so a port that another program holds fails the attempt on the Tunnel
Manager server, and neither the Host nor any Host of its jump route is logged
in to. A client that
connects while the SSH connection is being made waits, and is carried once the
connection stands or cut off when the attempt fails. The port is closed whenever
an attempt fails or the connection drops, so a client that connects between
attempts, while there is no Host to carry it, is refused outright rather than
accepted and dropped. The connection is checked every monitoring interval, the
way a tunnel is, and a forward whose connection dropped is connected again after
that same interval, or after a longer wait when the attempts keep failing, see
[A single tunnel](#a-single-tunnel).

**A busy forward opens more SSH connections, up to
`forward_max_ssh_connections`.** An SSH server serves each connection on one
core, as OpenSSH does, and the transfers on one connection share that core: two
downloads through one forward run no faster together than one does alone. So a
forward starts on the one connection it connected with, and opens one more in
the background when two or more of the client connections on one of its SSH
connections each moved a megabyte or more in the last second, until it holds
`forward_max_ssh_connections`, 4 by default, see [Settings](#settings). A
client connection goes on the SSH connection that carries the fewest such
transfers when it starts, and stays there until it ends: a transfer under way
does not move, so what gets faster is transfers that run side by side, not one
transfer on its own. The client that found the forward busy is not held up
while the extra connection is made; it goes where the rule puts it among the
connections there are. An extra connection that carries nothing for a minute is
closed again, so a forward that is quiet holds its one connection.

Each extra connection is made over the whole [jump route](#a-jump-route), as
the first one is, so it is one more login on the Host and on every jump host on
the way, and it is checked every monitoring interval with the same keepalive.
The first connection is the forward: `status`, `forward_reach` and the monitor
are about it, and when it drops the forward closes the extra ones with it and
reconnects as described above. An extra connection that drops or fails its
keepalive ends the client connections on it and nothing else. One that cannot
be made leaves the forward on what it has and its status as it was, is logged
as `tunnel.extra_ssh_connect_failed`, once for a failure that repeats, and is
tried again on a later busy client after a wait that doubles from the
monitoring interval up to `reconnect_max_interval_sec`. `connections` on the
forward says how many SSH connections it holds, and 0 while none stands. A
`forward_max_ssh_connections` of 1 keeps every forward on one connection. A
service port is always carried
on one: the SSH server opens its port on a single connection and refuses a
second the same port.

**A refused login and a refused host key stop it.** Trying again with the same
password or key would only fail the same way, so the forward waits until
something it is built from changes: new credentials on the Host, or the key
approved, see [Host keys](#host-keys).

`connected` says the SSH connection stands and `local_port` is open. It does not
say the target answers: every client connection is dialled from the Host on its
own, a target that cannot be reached closes that one connection, and the reason
goes to the log as `tunnel.local_forward_target_dial_failed`, at most once a
minute for each forward, with the number of connections that failed since the
line before. The SSH server on the Host also has to allow forwarding in this
direction; OpenSSH refuses it where `AllowTcpForwarding` is `no` or `remote`.

| `status` | What it means |
|----------|---------------|
| `disabled` | The Host is disabled. Nothing is opened, whether the forward is switched on or off |
| `off` | The Host is enabled and the forward is switched off. Nothing is opened |
| `stopped` | The Host and the forward are both on and no forward runs: the reconcile loop has not reached the row yet, or it failed to start it, which the log says |
| `starting` | The first connection is being made |
| `connected` | The SSH connection stands and `local_port` is open |
| `reconnecting` | The connection dropped or an attempt failed, and it is being made again. `retry_count` counts these |
| `error` | The last attempt failed, and `last_error` says why. After a refused login it stays here until the Host is changed; otherwise it is tried again after the monitoring interval, and each failure in a row doubles the wait up to `reconnect_max_interval_sec`. A Host on the jump route that refuses to open the channel is tried again at `reconnect_max_interval_sec` from the first failure, see [A single tunnel](#a-single-tunnel) |
| `host_key_unapproved`, `host_key_mismatch` | The host key was refused, as on a tunnel. It stays here until the key is approved |
| `jump_host_disabled` | A Host on the [jump route](#a-jump-route) of the Host is disabled, so nothing is connected. Enabling that Host brings it back |

**The status is kept in memory**, by the process that runs the forward, and is
answered by the local forward calls and by `GET /api/status`, which carries the
local forwards beside the tunnels and counts them together with them; see
[Reading the tunnel status](#reading-the-tunnel-status).

**The upgrade that added `enabled` leaves every local forward switched on.**
Every forward stored before it was running, so the startup that adds the column
switches all of them on, and no other startup does: a forward switched off since
stays off across a restart.

**The startup after the upgrade that added the numbers gives one to every
stored forward.** Each Host is numbered from 1, in the order its forwards were
made in, which is the order the list was already drawn in, so a forward comes
out at the place it was already shown at and nothing about it changes but the
way it is named. The whole of it is one transaction: either every forward is
numbered or the rows are left exactly as they were and the startup stops and
says why. It runs on the startup that finds the old shape and on no other, so
starting the new version twice on one machine numbers it once.

**An export carries the local forwards of each Host**, in `local_forwards` on
that Host. See [Export and import](#export-and-import).

### A SOCKS5 proxy on a Host

**A Host can carry a SOCKS5 proxy.** It is what `ssh -D` does, kept up the way
a local forward is: **the Tunnel Manager server** opens `socks_port`, a browser set to use
it asks for a site with a SOCKS5 `CONNECT`, and the connection to that site is
made from the Host over its SSH connection. The browser names the target on
every connection, so one port reaches whatever the Host reaches. A name is
passed to the Host as it was sent and is resolved there, so a name only the
network of the Host knows works as well.

```mermaid
flowchart LR
    browser([A browser set to use the proxy])
    subgraph here [Tunnel Manager server]
        port[["socks_port<br/>opened by tunnel-manager"]]
        tm[tunnel-manager]
    end
    subgraph host [Host - an SSH server you register]
        sshd[SSH server]
    end
    target[("The site the browser asked for<br/>a name is resolved by the Host")]

    tm ==>|"1. opens socks_port, then connects over SSH"| sshd
    browser -->|"2. SOCKS5 CONNECT to a name or an address"| port
    port -->|"3. through the SSH connection"| sshd
    sshd -->|"4. resolves the name and connects"| target
```

**It is switched on in the add and edit forms of a Host** on the Hosts screen,
with the **Turn on a SOCKS5 proxy** tick. The port, where it is opened and the
**Allowed client addresses** box appear once the tick is on, and the port starts
at 1080. Through the API the same four fields are sent on the Host, see
[Hosts](#hosts).

| Field | What it is |
|-------|------------|
| `socks_enabled` | Whether the Host carries a proxy. Off unless it is sent |
| `socks_port` | The port opened on the Tunnel Manager server, 1 to 65535. Required while the proxy is on |
| `socks_bind_scope` | Which addresses of the Tunnel Manager server it is opened on: `wildcard` (`0.0.0.0` and `::`) or `loopback` (`127.0.0.1` and `::1`). Left out when the Host is registered, it is `loopback`. A Host stored with no scope is `loopback` while its proxy is off, see below |
| `socks_allowed_sources` | The addresses a client may connect from. Empty lets every address in |

**The default is `loopback`, and the proxy asks for no password.** Since
v3.13.6 a Host registered without `socks_bind_scope`, and one added on the Hosts
screen, opens its proxy on the Tunnel Manager server alone, and so does one
imported from a file that names no scope, see
[Export and import](#export-and-import). A Host stored before then holds no
scope, and what that means depends on whether its proxy runs, that is whether
it is switched on with a port:

- **A proxy that does not run is `loopback`.** The startup writes `loopback`
  into it and logs `database.socks_scope_narrowed` at info for each such Host,
  the Hosts screen preselects `loopback` for it, and a `PUT /api/host/:id` that
  switches it on without `socks_bind_scope` opens it on `loopback`. Earlier
  releases opened such a proxy on the wildcard when it was switched on.
- **A proxy that runs stays on the wildcard**, where it has been running, so an
  upgrade does not cut off the machines that use it. The startup leaves the
  row as it is and logs `database.socks_scope_left_open` as a warning for it
  on every start, until a scope is chosen for it: on the Hosts screen, or with
  `socks_bind_scope` in a `PUT /api/host/:id`. Switching it off stores it on
  `loopback`.

A browser on another machine, which is what a
proxy is usually for, reaches it only once `wildcard` is chosen, and that makes
it an open door into the network of the Host for anybody who reaches the
Tunnel Manager server on `socks_port`. **Fill in the allowed client
addresses** for a proxy on the wildcard. Chrome and Firefox have no place to give
a SOCKS5 proxy a password, so the source address of the client is what the proxy is
limited by instead of a login, and a firewall in front of the port is the other
half of it.

`socks_allowed_sources` takes IPv4 and IPv6 addresses and CIDR blocks,
separated by commas or spaces, as `203.0.113.0/24, 198.51.100.7`. An address
stands for itself alone. An IPv4 address written in its IPv6 form,
`::ffff:192.0.2.1`, is the same as `192.0.2.1`. A value that does not read, or
an address with a zone such as `%eth0`, is refused with `400` and nothing is
stored.

**A client from an address that is not on the list is closed at once**, before
a byte is read from it and without a SOCKS answer. The refusals are logged as
`tunnel.socks_source_refused` at most once a minute for each proxy, with the
number refused since the line before, so a port that is scanned does not fill
the log.

What the proxy speaks is the `CONNECT` of SOCKS5 without authentication, to an
IPv4 address, an IPv6 address or a name.

| A client that asks for | Gets |
|------------------------|------|
| `CONNECT` | The connection, or a SOCKS failure reply when the Host cannot make it |
| `BIND`, `UDP ASSOCIATE` | The reply "command not supported" |
| A username and a password, and no way without | The answer that no method is acceptable, then the connection is closed |
| SOCKS4 or SOCKS4a | The connection is closed without an answer |

A target the Host cannot reach is answered with a SOCKS failure reply, picked
from what the SSH server said: the connection was refused, the network or the
host cannot be reached, the SSH server does not allow it, or a general failure
for anything else.
The connection from the Host is given 10 seconds, and so is a client to send
its request. These failures are what a browser meets in the ordinary course of
things, so they are logged at the `debug` level only.

**`socks_port` is unique on the Tunnel Manager server.** A port that the proxy of another
Host opens, that a local forward of any Host opens, that this server is stored
to listen on (`api_port`) or that it listens on now is refused with `409`, when
the proxy is switched on or moved to another port. A proxy that is on holds its
port whether its Host is enabled or not, since enabling the Host is what opens
it. The same holds the other way: a local forward and a new `api_port` are
refused a port a proxy holds, see [Local forwards](#local-forwards). A port
below 1024 is held to the rule in
[Running as a non-root user](#running-as-a-non-root-user).

**The proxy runs while its Host is enabled** and the proxy is on with a port. It
is an SSH connection of its own, apart from the tunnels and the local forwards
of the same Host, and opens a few more while it is busy the way a local forward
does, see [Local forwards](#local-forwards). It is started, rebuilt and stopped by the reconcile loop
the way a local forward is. A change to the port, the scope or the allowed
addresses of the proxy, or to the address, the credentials or the trusted host
key of the Host, stops it and starts it again, and the connections through it
end with it.

**`socks_port` is opened before the Host is dialled, and is closed between
attempts**, as `local_port` is: a port that is held fails the attempt without
logging in to the Host, a client that connects while the connection is being
made waits for it and is cut off if the attempt fails, the port is closed when
an attempt fails or the connection drops, and the
connection is made again after the monitoring interval, waiting longer after
each failure in a row as a local forward does. A refused login and a
refused host key stop it until something it is built from changes, see
[Host keys](#host-keys).

The status is answered on the Host, in `socks_status`, with `socks_last_error`
beside it and `socks_connections`, how many SSH connections the proxy holds,
and the Hosts screen shows it in the **SOCKS5 proxy** column as the
port and a badge. A Host without a proxy shows `-` there, and an error is shown
on a line under the row.

| `socks_status` | What it means |
|----------------|---------------|
| `off` | The proxy is not switched on. Nothing is opened |
| `disabled` | The proxy is on and the Host is disabled. Nothing is opened |
| `stopped` | The Host is enabled and no proxy runs: the reconcile loop has not reached it yet, or it failed to start it, which the log says |
| `starting`, `connected`, `reconnecting`, `error`, `host_key_unapproved`, `host_key_mismatch`, `jump_host_disabled` | What the running proxy reports, with the meanings they have for a local forward, see [Local forwards](#local-forwards) |

`connected` says the SSH connection stands and `socks_port` is open, not that a
site answers. The status is kept in memory, is not in `GET /api/status` and is
not counted on the Status screen. The SSH server on the Host has to allow
forwarding in this direction, as for a local forward.

**To use it, point the browser at the Tunnel Manager server.** With the proxy on
`192.0.2.20:1080`:

- Firefox: **Settings**, **Network Settings**, **Manual proxy configuration**.
  Put `192.0.2.20` and `1080` in **SOCKS Host** and **Port**, pick
  **SOCKS v5**, and tick **Proxy DNS when using SOCKS v5**, so that names are
  resolved by the Host and not by the machine the browser runs on.
- Chrome, started with the proxy on its command line:

  ```bash
  google-chrome --proxy-server="socks5://192.0.2.20:1080"
  ```

  Chrome does not send a loopback address such as `127.0.0.1` to a proxy. To
  reach a page the Host serves on its own loopback address, add
  `--proxy-bypass-list="<-loopback>"`.

**An export carries the proxy of each Host**, in the four fields above on that
Host. A file from before the proxy existed imports the Host with none.
See [Export and import](#export-and-import).

### A jump route

**A Host can be reached through other Hosts.** Its jump route is the list of
jump hosts it is reached through, in order, the way `ssh -J` takes one. The
first of them is connected to straight from the Tunnel Manager server, and each
one after it is connected to through a channel of the one before, so the SSH
connection to the Host at the end runs inside the connection to every jump host.
No port is opened on a jump host: it passes the SSH connection on and cannot
see inside it. A Host with no route is connected to directly, as every Host was
before the route existed.

```mermaid
flowchart LR
    subgraph here [Tunnel Manager server]
        tm[tunnel-manager]
    end
    hop1[Hop 1<br/>a registered Host]
    hop2[Hop 2<br/>a registered Host]
    target[The Host the route belongs to]

    tm ==>|"1. SSH, connected directly"| hop1
    hop1 ==>|"2. SSH, through a channel of hop 1"| hop2
    hop2 ==>|"3. SSH, through a channel of hop 2"| target
```

**Everything the Host runs takes the route**: its tunnels, its local forwards and
its SOCKS5 proxy. Each of them opens the whole route on its own, the way each of
them opens an SSH connection of its own without one.

**Only the jump hosts written on the route are used, in the order they are
written.** The route of a jump host is not followed: if the
first Host on the route is itself reached through another, that one has to be
written on this route too. The panel offers to put the usual route of a Host in
front of it, which copies it once; a later change to the route of that Host does
not change this one.

**Every Host on the route is a registered Host**, logged in to with its own user
and credentials and checked against its own trusted host key. A key that a jump
host presents and nobody has approved is waiting on **that Host**, not on
the one at the end, and is approved there, see [Host keys](#host-keys). A route
has **8 jump hosts at most**, since every one of them waits out the
connection timeout on its own when it does not answer. It cannot name the Host
it belongs to, nor one Host twice.

**A change to a jump host rebuilds what goes through it.** Its address,
port, user, credentials, trusted key and whether it is enabled are part of what
every connection over the route is built from, so a change to any of them stops
and starts again the tunnels, local forwards and proxies of every Host whose
route uses it as a jump host.

**A disabled Host can be put on a route**, and the route is kept, but nothing is
connected over it while that Host is off: disabling a Host means nobody is to
connect to it, and being a jump host is being connected to. What goes over the
route reads `jump_host_disabled` meanwhile and is counted as an error, see
[Reading the tunnel status](#reading-the-tunnel-status), and enabling the Host
brings it back. **A Host that is on the route of another cannot be deleted**:
the delete is refused with `409`, naming the Hosts that use it as a jump host.

**A connection that stops on its route says where.** `jump_seq` is the hop,
counted from 1 at the Host connected to directly, `jump_host_id` is the Host at
that hop, and `jump_reason` is why. They are on the status rows, on the local
forwards of a Host, and on a Host for its SOCKS5 proxy as `socks_jump_seq`,
`socks_jump_host_id` and `socks_jump_reason`. A connection that did not stop on
its route, one that stands or one that failed at the Host at the end, carries
`0`, `0` and `""`.

| `jump_reason` | What stopped it |
|---------------|-----------------|
| `disabled` | The Host at that hop is disabled, and nothing was connected |
| `dial` | The Host at that hop was not reached, did not finish its handshake in time, or refused to open the channel to the next hop, as a server where `AllowTcpForwarding` is `no` does |
| `auth` | The Host at that hop refused the login |
| `host_key` | The Host at that hop presented a key it is not trusted on, or it is trusted on none yet |
| `route` | The route is stored wrong: it names a Host that is not there, the Host itself, one Host twice, or more than 8. `jump_seq` and `jump_host_id` are 0 where it is about the length of the whole route |

The screens say what to do about each on a line under the row, and name the Host
to do it on.

**On the Hosts screen the route is set in the form and from the row.** The add
and edit forms have a **Jump route** field under the SSH port and the user, with
**Set a route**, **Edit the route** and **Clear the route**, and the route of a
Host being added is stored when the Host is. The list has a **Jump route**
column after the port, which reads **None**, the number of hops, or the number
of hops with `!` when a jump host is disabled or has a key waiting, and a
press on it opens the same panel. The panel lists the Hosts to use as jump
hosts, with a search, and the route from the Tunnel Manager server to the Host. Press a Host and
then **Add to the route** to put it just before the Host at the end, or
**+ Put it here** on a link of the route to put it anywhere else; on a desktop
it can be dragged there too. ↑, ↓ and ✕ move a hop and take it off. A Host that
is not in the list is added on the Hosts screen first, which **Go and add a
Host** leads to.

Through the API the route is `jump_host_ids` on a Host, see [Hosts](#hosts).

## Install and run

**tunnel-manager is one file.** Download the binary for your platform from the
releases page, make it executable and start it. It creates the database file, the
account and everything else it needs on the first startup.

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

A release carries a `SHA256SUMS` file beside the binaries, and it says what
each download should be. Releases made before that file was added carry none,
and there is then nothing to check a download against. Check it before the first start: a download that was
cut short, or served by something in the middle, still looks like a binary.
`grep tunnel-manager-linux-amd64 SHA256SUMS | sha256sum -c -` answers with the
file name and `OK`, and macOS has `shasum -a 256 -c -` in place of
`sha256sum -c -`. The `grep` is there because the file lists every platform
while only one of them was downloaded, and the names in it carry no directory,
so the check runs wherever the files were put.

`SHA256SUMS.sig` beside it is what says `SHA256SUMS` is the one that was
published. The checksums come from the same place as the binaries, so whoever
could replace a binary could replace the line that describes it too; the
signature can only be made with the private release key, which is not kept
anywhere a release is. It is the raw 64-byte ed25519 signature over the whole of
`SHA256SUMS`, and the public key it checks against is:

```text
-----BEGIN PUBLIC KEY-----
MCowBQYDK2VwAyEA57QsNFJidOS2ncMcnBU4nAiWvuw+M1+M9UKsIjdsvLw=
-----END PUBLIC KEY-----
```

With that saved as `tunnel-manager.pub`,
`openssl pkeyutl -verify -pubin -inkey tunnel-manager.pub -rawin -in SHA256SUMS -sigfile SHA256SUMS.sig`
answers `Signature Verified Successfully`. Check the signature first and the
checksum after it: a checksum read out of a file nobody vouched for says only
that the file and the download agree.

The first line of `SHA256SUMS` names the version of the release, as a comment:
`# tunnel-manager v5.0.1`. `sha256sum -c` and `shasum -c` pass over it. It is
there because the rest of the file names files and no version, so a signature
over it alone would stay good for an old release put up again under a newer
tag. The line is inside what the signature covers, so it is the version the
release key vouched for, and it has to be the tag the release is published
under. Releases up to v5.0.0 carry no such line.

The flags are all of them:

| Flag | What it does |
|------|--------------|
| `-db <path>` | The database file. It holds the settings, the registered hosts and the account, and it is created, directories above it included, if it is not there. A path with a `?` in it is refused, since SQLite would read what follows as options and open another file |
| `-install` | Installs this program as a service of the operating system and exits: the executable is put in place, the data directory is made, and the service is registered to start at boot and to come back on its own. It needs root, or an administrator on Windows. See [Installing as a service](#installing-as-a-service) |
| `-uninstall` | Stops the service, takes its registration out, removes the installed executable and exits. The data is kept. See [Removing the installation](#removing-the-installation) |
| `-bin` | Where `-install` puts the executable, and where `-uninstall` looks for one on a machine that has no registration left. Left out, it is the place this platform keeps programs an administrator installed. It goes with `-install` or with `-uninstall` |
| `-purge` | With `-uninstall`, removes the data directory as well. What it removes cannot be brought back |
| `-y` | With `-uninstall`, answers yes to the question it asks before it removes anything. The list of what would go is still printed. An uninstall whose standard input is not a terminal, one run from a script for example, has nobody to ask and is refused without it |
| `-reset-settings` | Puts every stored setting back to its default, prints what it changed and exits. The registered hosts, the service ports, the account and the certificate are left as they are. See [If the server will not start](#if-the-server-will-not-start) |
| `-trust-proxy-headers` | Believes the `X-Forwarded-Proto` and `X-Forwarded-For` headers of whatever is in front of this server. `X-Forwarded-Proto` marks the session cookies `Secure` on a connection that reaches this process in the clear, and the rightmost `X-Forwarded-For` entry is the address the login limit counts by and the logs write. Off unless it is given, and then the address is the one of the connection. See [Behind a reverse proxy](#behind-a-reverse-proxy) |
| `-version` | Prints the version and exits |
| `-help` | Prints the flags and exits |

A flag that turns something on or off takes its value after an equals sign: `-purge=false`, not `-purge false`. A command line with anything left over after the flags, such as that `false` or an `install` without its dash, is refused with exit status 2 before anything is done.

### Where the files go

**One directory holds everything tunnel-manager keeps.** `-db`
names the database file, and everything else sits in the directory that file is
in.

```text
<the directory the database file is in>/
    tunnel-manager.db          the settings, the hosts, the service ports, the account
    tunnel-manager.db-wal      the write ahead log SQLite keeps beside it
    tunnel-manager.db-shm      the shared memory file SQLite keeps beside it
    initial-password           written on the first startup, deleted by the setup
    install.lock               held by an -install or an uninstall while it runs, removed when it ends
    update-install.problem     why the last update the service started failed, removed when the next install starts
    update-check.last          when the last look for a newer release was made and what it found, written at every look
    keys/tunnel-manager.key    the key the SSH passwords are encrypted with
    logs/tunnel-manager.log    the log file and the rotated files beside it
```

The key file and the log file are **settings**, not flags: they are on the
Settings screen, and their defaults are `keys/tunnel-manager.key` and
`logs/tunnel-manager.log`. **Both are read against the directory the database
file is in, and not against the working directory.** The working directory is
never the same twice, so a relative default read against it would put the key
somewhere different on every host.

**Both have to stay under that directory.** A relative path is what they take,
and `logs/a/b/x.log` or `x.log` is as free as it gets; an absolute path and a
path that climbs out with `..` are refused when they are saved. The process
creates the log file and appends to it, and the Logs screen reads its tail
back, so a path that could leave that directory made the setting a way to
have this process write into any file on the machine and read any file it can
open.

**Nor may a symbolic link lead the key file out.** A save writes the key in
use where the key file ends, so every link on the way, the last name included,
is followed to where it ends, through a chain of links, a `..` in the target
of a link and a linked directory deeper in the path, and a key file that ends
outside the directory the database file is in is refused when it is saved or
imported, with `reason_code` `settings.reason.path_links_out`. A `..` in the
path itself is taken away with the name before it, as the process does, so
`keys/../evil/k.key` is `evil/k.key`. That directory is followed to where it
ends as well, so an installation whose data directory is itself a link, such
as `/var/lib/tunnel-manager` linked onto another disk, keeps its key file, and
a link inside it that names that directory by either of its paths stays
inside. The case is ignored in that comparison on Windows and macOS; elsewhere
a directory beside the data directory under its name in another case is
outside it. A loop of links is not refused under this rule, since nothing can
be opened through it. A key file stored through such a link while it was
accepted is left as it is at the start, because the key there is the key the
stored passwords open with, and every save and import is refused until it is
moved inside, which the same save may do. The log file is not held to this
rule: a `logs` directory linked onto `/var/log` is taken.

**Neither may name a file tunnel-manager keeps something else in:** the
database file, its `-wal`, `-shm` and `-journal`, `initial-password`,
`install.lock`, `update-install.problem`, `update-check.last`, `logs/update-install.log`, or the other of the two. The comparison ignores case and reads `./x` and `x` as the
same file, and the database file is named by the file `-db` names, not by the
default. The logger is opened before the key is read, so a log file on the key
file writes into the key and the next start stops on a key it cannot read.

**Another name for one of those files is refused as well.** A symbolic link on
the way is followed to the name it ends at, through a chain of links and a
linked directory as well, whether or not a file is there under that name yet,
so a link to a `-journal` that is not there or to a `-wal` that was removed is
refused like a link to the database file. When the path and the file are both
there, they are also compared as files, which is what catches a hard link. A
`logs` directory linked back onto the data directory is refused the same way.
This holds when the setting is saved or imported and at the start, which puts
a stored path that breaks it back to its default as described below. On Windows a path with a `:` in it and a name that ends with a dot or a
space are refused too: Windows drops a dot or a space at the end of a name and
reads a colon as the start of a stream of the file, so `tunnel-manager.db.`,
`tunnel-manager.db ` and `tunnel-manager.db::$DATA` all open the database file.
On Linux and macOS those are names of their own and are taken. An imported
file that carries one on Windows has the default stored in its place, and
`items` says so under `import.reason.path_windows_name`.

**Nor may the key file be a name the log rotation takes for a file it
rotated.** The rotation keeps those beside the log file under its name without
the extension, a dash, the time and the extension, such as
`logs/tunnel-manager-2026-12-19T01-02-03.000.log`, with `.gz` after it once
compressed. Whenever the logger opens the log file it compresses what it finds
under such a name, or removes it as one too many or too old, as
`logging_file_compress`, `logging_file_max_backups` and `logging_file_max_age`
say; a key file there is gone after the next start, and the start after that
makes a new key and stops on the stored passwords. The case is ignored, and a
directory linked onto the one the log file is in, or a key file that is a link
to such a name, counts the same. The save or import is refused whichever of the
two paths it changes, with `reason_code` `settings.reason.key_file_rotated_log`
and the log file in `error_args.log`. Any other name beside the log file, such
as `logs/tunnel-manager.key`, is taken.

A key file stored on `logs/update-install.log` or on such a name while either
was accepted is left where it is at the start, unlike the files above: only an
install that systemd does not start empties the one, and the other is taken
away only as far as those three settings say, so while the key is there it is
the key in use, and the default would have the start make a new key and stop.
Every save is refused until the key file is moved off it, which the same save
may do.

A Tunnel Manager server that stored such a path while it was still accepted
comes up on
the default instead and says what it replaced. When the log file names the key
file it is the log file that is put back:

```text
warn  a stored path setting names a place outside the directory the database file is in,
      a file this installation keeps something else in, or a name Windows opens as another file,
      which is no longer allowed, and was put back to its default
      {"setting": "logging.file.path", "from": "/var/log/tunnel-manager/x.log",
       "to": "logs/tunnel-manager.log"}
```

**A key that was kept outside the directory the database file is in is not read
after that.** The startup creates a new one beside the database, and the passwords
sealed with the old key do not open under it, which is what stops the startup
in [Encryption key](#encryption-key). Move the key file into that
directory and name it there.

**Nothing is created in the directory the process was started from.**

The log is the one thing that is a file rather than a row in that database, and
for three reasons. The logger has to stand before the database is open, because
opening it is the step most likely to fail and something has to be able to say
why. The pool holds a single connection, so every log line would queue behind
the queries the process is actually there to run. And the database reports its
own statements through that logger, which would make writing a log line a query
that writes a log line.

Left out, `-db` is worked out from the place the platform keeps user data in.

| Started | `-db` | The directory tunnel-manager keeps its files in |
|---------|-------|------------------------------------------|
| No flags, Windows | Not given | `%AppData%\tunnel-manager\` |
| No flags, macOS | Not given | `~/Library/Application Support/tunnel-manager/` |
| No flags, Linux | Not given | `$XDG_CONFIG_HOME/tunnel-manager/`, or `~/.config/tunnel-manager/` when that variable is not set |
| The bundled systemd unit | `/var/lib/tunnel-manager/tunnel-manager.db` | `/var/lib/tunnel-manager/` |
| Docker Compose | `/data/tunnel-manager.db` | `/data/`, which the compose file binds to `./_data` on the host |

A machine with neither `$XDG_CONFIG_HOME` nor `$HOME` has no such place, and the
startup says so rather than inventing one:

```text
Failed to work out where the database file goes: no default location for the database file
is available: neither $XDG_CONFIG_HOME nor $HOME are defined. Give -db an absolute path
```

The startup logs the absolute path of the database file, of the key file and of
the log file it opened, so the log always says which files are in use.

### With Docker Compose

```bash
git clone https://github.com/jollaman999/tunnel-manager.git
cd tunnel-manager
docker compose up -d
```

The image starts the binary with `-db /data/tunnel-manager.db`, and the compose
file binds `/data` to `./_data` on the host. That is what keeps the database,
the key and the logs when the container is replaced.

Docker keeps what the program prints to the console: the log, which the log
file has as well, and a line for every request served, which is kept nowhere
else. `logging` in the compose file holds it to five pieces of 100 MB, the sizes
the log file rotates at by default, so that it does not grow without end.

The program in the container runs as uid `10888`, gid `10888`, and not as root.
Each start, before the program runs, the image changes the owner of `./_data`,
and of whatever in it is not already owned by `10888:10888`, to that uid and
gid. A directory docker made as root, and files an older image left owned by
root, therefore need nothing done by hand, and they stay owned by `10888` on the
host afterwards. See [Running as a non-root user](#running-as-a-non-root-user).

The initial password file is written inside that directory, so it is readable
from the host as well:

```bash
docker compose exec tunnel-manager cat /data/initial-password
```

### As a systemd service

[`-install`](#installing-as-a-service) writes a systemd unit that starts the
binary with an absolute `-db`:

```ini
ExecStart=/usr/local/bin/tunnel-manager -db /var/lib/tunnel-manager/tunnel-manager.db
StateDirectory=tunnel-manager
```

`StateDirectory=tunnel-manager` makes `/var/lib/tunnel-manager` and hands it to
the account in `User=`, and the database, the key, the logs and the initial
password all sit in it. The unit is written with `User=root`; see
[Running as a non-root user](#running-as-a-non-root-user) to change that.

### Installing as a service

**`-install` makes this program a service of the machine it is run on.** It puts
the executable where this platform keeps programs an administrator installed,
makes the data directory, registers the service with the service manager of the
platform and starts it. From then on the service comes up at boot, and is started
again on its own when it exits.

```bash
sudo ./tunnel-manager-linux-amd64 -install
```

On Windows the same command is run from a PowerShell or a Command Prompt started
with **Run as administrator**. Started any other way, the install refuses and
touches nothing:

```powershell
.\tunnel-manager-windows-amd64.exe -install
```

Where things go when no path is given:

| | Linux | macOS | Windows |
|---|-------|-------|---------|
| Executable | `/usr/local/bin/tunnel-manager` | `/usr/local/bin/tunnel-manager` | `C:\Program Files\tunnel-manager\tunnel-manager.exe` |
| Data directory | `/var/lib/tunnel-manager` | `/Library/Application Support/tunnel-manager` | `C:\ProgramData\tunnel-manager` |
| Registration | a systemd unit at `/usr/lib/systemd/system/tunnel-manager.service`, whatever was registered before. It is written as `/lib/systemd/system`, which is the same directory on a system that merged `/usr` | the LaunchDaemon `/Library/LaunchDaemons/io.github.jollaman999.tunnel-manager.plist` | the `tunnel-manager` service of the service control manager |
| The account it runs as | `root` | `root` | `LocalSystem` |
| Started again when it exits | `Restart=always`, 5 seconds later | `KeepAlive`, unless it exited with 0 | a restart 5 seconds later, after a crash and after a stop with an exit code other than 0 |

`-bin` puts the executable somewhere else and `-db` puts the database somewhere
else. The database path given here is the one the registration passes to the
service. A later `-install` over it has to name the same two paths. On Linux and
macOS a removal asks the running service which database it has open, so
`-uninstall -purge` of a service that is stopped wants the path with `-db`. An
install at paths of its own:

```bash
sudo ./tunnel-manager-linux-amd64 -install -bin /opt/tunnel-manager/tunnel-manager \
  -db /opt/tunnel-manager/tunnel-manager.db
```

An update started from the Update tab puts the release at the executable the
registration starts, so the executable stays at the `-bin` given here (see
[Installing](#installing)).

**Some characters cannot be in these two paths, because the service manager
would not read them as themselves.** On Linux a path may not hold a space, a
quote, a backslash, a control character such as a line break or a tab, a `%`
or a `$`: the unit splits its command line into words, a line break would start
a line of the unit of its own, and systemd reads `%h` and the like as a
specifier and `${PATH}` and the like as a variable and puts their values in
their place. On Windows a path may not hold a `%`, which the service control
manager reads as the start of an environment variable such as `%ProgramData%`.
On macOS a path may not hold a control character, most of which a
LaunchDaemon plist cannot carry at all; a space, a quote, a `%` and a `$` are
fine there, since the plist carries each path as one escaped string. On Linux
and macOS a path that is not valid UTF-8 is refused as well, and on Windows a
path that cannot be carried in UTF-16, which is where the command line of the
service is kept; none of them would carry such a path as itself. On all three the
path given to `-db` may not hold a `?`, which SQLite reads as the start of its
options, so the service would not start with it. Such a path is refused before
anything is downloaded, copied or registered.

**On Linux and macOS, only root may be able to write to the directory the
executable goes in, or to any directory above it.** The service runs the
executable as root, and whoever can write to one of those directories can put a
file of their own in its place, which root then runs the next time the service
starts. So every directory from `/` down to the one the executable goes in has to
be owned by root and not be writable by other users. Its group may write to it
only when that group is gid 0 (`root` on Linux, `wheel` on macOS), which holds
nobody but root on a system as it comes; any other group, such as `staff`, is
refused. On Linux the access ACL of a directory counts as well: a user or a
group it names that it lets write, under its mask, has to be uid 0 or gid 0, and
the group that owns the directory is judged by its own ACL entry, since `ls -l`
then shows the mask in the group bits. `setfacl -m u:1000:rwx` on a `root:root`
`755` directory, which `ls -l` then shows as `775`, is refused. The ACLs macOS
keeps (`chmod +a`) are not looked at. A directory with the sticky bit, such as `/tmp`, may be writable
by everybody, since there nobody but its owner and root can rename a file. A
symbolic link on the way, such as `/var` on macOS, is followed, and the link has
to be owned by root as well. A directory that does not exist yet is made by the
install, as root. Anything else is refused, naming the directory, its owner and
what can write to it, before anything is stopped, copied or registered, and an
update started from the Update screen is refused the same way and says why
there. This refuses the default `/usr/local/bin` on an Intel Mac where Homebrew
owns it, and on a system where it is writable by a group other than gid 0, such
as Debian's `root:staff` `2775`; a `root:root` `775` one, as on Ubuntu, is
allowed. Name a directory only root can write to with `-bin`, or make the
directory owned by root and not writable by other users, nor by its group unless
that group is gid 0, nor by a user or a group its ACL names unless that is uid 0
or gid 0 (`setfacl -x` takes such an entry out). Windows is not checked this way.

**On Windows, the files of the installation that are already there have to be
owned by an account the service trusts.** Those are SYSTEM, Administrators,
TrustedInstaller and the account the process runs as. What is looked at is the
data directory, the database file and the `-wal` and `-shm` files SQLite keeps
beside it, the key directory and the key file, and the log directory and the
log file. Every user may make a directory
in `C:\ProgramData` by default, so an ordinary user could make
`C:\ProgramData\tunnel-manager` before the install, with a key and a database of
their own in it. The owner of a file can always change who may read it, so the
narrow ACL this program puts on the file keeps nobody out who owns it, and a key
or a database somebody else wrote is one whose contents that account knows or
chose. Such a path is refused rather than taken over: `-install` refuses before
anything is stopped, copied or registered, and the service refuses to start
before it reads the key or opens the database. The message names the path, its
owner and the account the process runs as. When it is the log file that is
refused, the message goes to the console only. `-install` looks at the key and
the log at their default places; a key or a log the stored settings put
elsewhere is looked at when the service starts. Only these paths are looked at,
not the directories above them such as `C:\ProgramData`. A path that does not
exist yet is made by the program and is its own. If nobody you trust made what
is there, remove it and install again. If it is this installation's own, for
example one made when the program was started by hand from an ordinary account,
make Administrators its owner from a PowerShell started with **Run as
administrator**:

```powershell
icacls "C:\ProgramData\tunnel-manager" /setowner Administrators /T
```

On a Windows in another language the group has a translated name, and
`*S-1-5-32-544` names it in any language: `/setowner *S-1-5-32-544`.

**The binary that is installed is the latest release, and not necessarily the
file that was run.** `-install` reads the newest release from GitHub and
downloads the asset for this platform and architecture. First it checks
`SHA256SUMS.sig`, the signature of the release's `SHA256SUMS`, against the
release key the program carries, then reads the version the first line of
`SHA256SUMS` names (see [Install and run](#install-and-run)), and only then reads the line
for that asset out of `SHA256SUMS` and checks the download against it. A
signature that does not match, or a version line that names another version
than the tag of the release, or one that is not the single
`# tunnel-manager vX.Y.Z` line at the top, stops the install before the asset is
downloaded at all, and a checksum that does not match stops it rather than
putting the file in place. Everything else - a release that cannot be read, a
release older than the version that runs or with a tag that cannot be read as a
version, a release with no asset for this platform, a release with no
`SHA256SUMS` or no `SHA256SUMS.sig`, which is what releases made before the
checksums were signed look like, a release whose `SHA256SUMS` has no version
line, which is what releases up to v5.0.0 look like, a download that failed -
installs the executable of the running process instead, with the reason. A
release of the version that runs is installed, so an executable of that version
that was damaged can be put right. An install started from the Update screen, or by the settings, does not:
it installs the release or nothing (see [Installing](#installing)). Which of the
two landed is in the report:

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

The development build that `make` makes (see [From source](#from-source)) does
not check the signature. It installs a release on its checksum alone, with or
without `SHA256SUMS.sig`, and the report says `checksum verified, signature not
checked (a development build)`. A checksum that does not match still stops it,
and the version line is still read and held to the tag and to the version that
runs.

What an install does on a machine that already carries one depends on the paths
the registration holds:

| The registration | What `-install` does |
|------------------|----------------------|
| There is none | Registers the service and starts it |
| Holds the same executable and the same database | Stops the service, writes the executable over, registers again and starts it. The md5 before and the md5 after are both in the report |
| Holds another executable, or another database | Refuses, names both, and touches nothing. Run `-uninstall` first |

**An install that would leave an older one behind is refused rather than made.**
An installation registered at other paths owns an executable and a database this
install would not touch: the new registration would name other files, and the old
ones would sit on disk with nothing on the machine naming them, which no
uninstall afterwards can find.

**One install of an installation runs at a time.** An install holds
`install.lock` in the data directory, with its process id in it, from before the
download until it ends. A second `-install` of the same installation, typed at a
terminal or started from the Update screen, is refused while the first holds it
and touches nothing. A lock whose process is no longer running, which is what an
install that was killed or a machine that lost power during one leaves behind,
is taken over. An `-uninstall` holds the same lock while it runs, and so does the
uninstall on the Settings screen, from the moment its password opens the account
until its process ends, so a refusal may name the process of the service while it
uninstalls. Where the refusal names a process that is neither an install nor an
uninstall, remove the file it names.

### Removing the installation

`-uninstall` stops the service, takes the registration out and removes the
executable that registration was started from.

```bash
sudo tunnel-manager -uninstall
```

**The data is kept**, and the report says where it was left:

```text
tunnel-manager uninstall
  taken from    the registration of this system
  executable    /usr/local/bin/tunnel-manager, removed
  data          /var/lib/tunnel-manager, left in place
  database      /var/lib/tunnel-manager/tunnel-manager.db
  service       /usr/lib/systemd/system/tunnel-manager.service, removed
  state         stopped and taken out of the service manager
```

**Nothing has to be named on the command line.** This program keeps no state file
anywhere: the registration itself holds both the executable path and the `-db`
path, so the registration is what a removal reads.

| Platform | What the removal reads the paths out of |
|----------|------------------------------------------|
| Linux | `systemctl show tunnel-manager -p FragmentPath -p ExecStart` |
| macOS | the `ProgramArguments` of `/Library/LaunchDaemons/io.github.jollaman999.tunnel-manager.plist` |
| Windows | the `BinaryPathName` the service control manager holds for the `tunnel-manager` service |

**A machine with no registration has nothing removed.** The registration is the
only thing that says what belongs to this installation, so on a machine whose
registration is already gone, `-bin` and `-db` name what is left:

```bash
sudo tunnel-manager -uninstall -bin /usr/local/bin/tunnel-manager \
  -db /var/lib/tunnel-manager/tunnel-manager.db
```

The two flags fill in what the registration does not name, and a registration
that names a path wins over them. A removal that took the flags instead would
remove a path nothing on the machine claims and leave the registered one behind.

**No `-uninstall` runs beside an install.** Once it has been answered yes and
before it stops anything, it takes `install.lock` in the data directory, the lock
an install holds (see [Installing as a service](#installing-as-a-service)), and
holds it until it ends. While an install of the same installation holds it, the
uninstall is refused, names the process that holds it, and touches nothing. A
lock it cannot take for another reason is said on the console and the uninstall
goes on without it, since an install cannot take that lock either.

`-purge` removes the data directory as well.

```bash
sudo tunnel-manager -uninstall -purge
```

> **What `-purge` removes cannot be brought back.** The database, every Host and
> every credential in it, and the key the stored passwords are encrypted with,
> all go with the directory. A backup of the database taken without that key file
> does not help: the passwords in it stay unreadable. `-purge` names the
> directory on the console before removing it.

The directory `-purge` hands to a recursive removal is worked out from a `-db`
that was either typed by hand or read out of a registration this program did not
necessarily write. So anything that is not the data directory of one installation
is refused:

| `-purge` refuses | Why |
|------------------|-----|
| A directory the named database file is not in | It is then not the directory of this installation at all |
| A path that is not absolute | What it means depends on where the command was run from |
| The root of the filesystem, or a directory directly under it | `/`, `/var`, `/opt` and `C:\ProgramData` hold far more than this installation |
| `/var/lib`, `/var/log`, `/var/tmp`, `/var/cache`, `/usr/bin`, `/usr/lib`, `/usr/local`, `/usr/share`, `/etc/systemd`, `/Library/Application Support`, `/Library/LaunchDaemons`, `C:\Windows\System32`, `C:\Program Files\Common Files` | Each of them holds more than one installation |
| A home directory, which is one directory under `/home` or under `/Users` | A database file somebody kept in their home is no reason to remove everything they have |

**On Windows the executable that is running cannot be deleted.** Windows holds
the image of a running process open, and `-uninstall` is normally run from the
very executable that was installed. The file is then handed to the next boot to
be removed, and the report says `removed at the next reboot of this machine`
in place of `removed`.

**`-install` takes those deletions back.** A file it puts at a path the next boot
is set to delete would be deleted by that boot, and the service would then fail
to start with "The system cannot find the file specified". So once the executable
is in place, `-install` takes the deletions of the executable, of the data
directory and of anything under it out of `PendingFileRenameOperations`, where
Windows keeps them, and says so in the report:

```text
  at reboot     no longer deleted, which an earlier uninstall had set: C:\Program Files\tunnel-manager\tunnel-manager.exe
```

The entries other programs keep there are left as they were. An install that
cannot take the deletions back fails rather than leave a service that stops
starting at the next boot.

**The service has been installed, restarted, stopped and removed on all three.**
On Windows that was Windows Server 2025, and on macOS it was macOS 15 on Intel
and macOS 26 on Apple Silicon.

### From source

```bash
git clone https://github.com/jollaman999/tunnel-manager.git
cd tunnel-manager
make
./tunnel-manager
```

`make` builds the binary with `CGO_ENABLED=0`, and it is the development build:
`make`, `make build` and `make run` build with `-tags dev`. **The development
build does not check the signature of a release.** It installs an update on its
checksum alone, so that the update path can be worked on without the release
key, and it says so in its log as it starts and under the version on the Update
tab. It is not a build to deploy. What runs on a machine that is used is a
binary from `make release` or from a release page, or the container image,
which are built without the tag and check the signature.

`make release` builds one for every platform in the table above, writes `SHA256SUMS` for them and signs it
into `SHA256SUMS.sig`. The first line it writes into `SHA256SUMS` is
`# tunnel-manager v` and the version in `main.go`, the version the binaries say
they are, and the release has to go up under exactly that tag: an install
refuses a release whose version line names another one. Signing takes the
private release key, a PKCS#8 PEM ed25519 key named by `RELEASE_SIGNING_KEY`,
and `make release` stops before it builds anything when that file is not there,
or when the commit already carries `v` tags and none of them is the one the
version names. It refuses to sign with a key that is not the one the program
checks releases against, under a tag that is not `v` and three numbers, and
checksums whose version line is not that tag.

## HTTPS and the certificate

**The API and the UI are served over HTTPS, with a certificate the Tunnel
Manager server makes for itself.** Open `https://<address>:<port>/` in a browser. The first
startup generates the certificate and stores it in the database file, so there
is nothing to prepare beforehand and no file to put anywhere.

**It is still one port.** A request that arrives in the clear on it is answered
with a `307` redirect to the same address under `https`, so a bookmark or a
script that still says `http://` lands where it meant to. `307` keeps the method
and the body, which `301` and `302` turn into a `GET`. The body of a request
that arrived in the clear is never read: it is on the wire as it was written, and
the client sends it again over TLS. Nothing has to be opened in a firewall that
was not open before.

| The generated certificate | |
|---------------------------|--|
| Made | On the first startup, and again when the stored one cannot be read or has run out |
| Key | ECDSA on the P-256 curve |
| Good for | 5 years |
| Made out to | `localhost`, `127.0.0.1`, `::1`, the host name of the machine and the addresses of its interfaces |
| Stored | In the database file, next to the settings. The private key is encrypted with the same key that encrypts the SSH passwords, so a copy of the database file alone does not carry it |
| Signed by | Itself |

The startup writes the fingerprint to the log, with the names the certificate
covers and the day it runs out.

### The browser warning

**Nobody signed for this certificate, so a browser warns about it and a script
refuses it.** That is what a certificate no authority issued looks like, and no
setting makes the warning go away on its own.

The fingerprint is what the warning is worth checking against. It is in the
startup log, and on the Settings screen once you are in, written the way
`openssl x509 -fingerprint -sha256` writes it: 32 bytes in upper case hex
separated by colons. Hold what the browser shows in its certificate viewer
against it. The same fingerprint means the connection is to this server; a
different one means something is answering in its place.

```bash
openssl s_client -connect 127.0.0.1:8888 </dev/null 2>/dev/null \
  | openssl x509 -noout -fingerprint -sha256
```

To be rid of the warning rather than clicking through it, take the certificate
into the trust store of the machine you browse from. The Settings screen shows
it as PEM for that, which is the same bytes the server hands to every client
during the handshake. The other way out is to register a certificate of your own.

`curl` refuses the certificate with exit code `60`. Point it at the certificate
with `--cacert <file>`, or skip the check with `-k`. The example under
[Calling the API from a script](#calling-the-api-from-a-script) sets
`CURL_CA_BUNDLE` once instead, which every `curl` in that shell then reads.

### Registering a certificate of your own

**The Settings screen has two boxes, the certificate and its private key, both
as PEM.** Paste what you were issued and press Register certificate. It is
served from the next connection on, and the process is not restarted.
`PUT /api/certificate` is the same thing from a script.

If the issuer gave you intermediates, paste them into the same box, below the
server certificate and in the order they were given. The server certificate goes
first, which is the order TLS itself requires, and the chain is stored and served
whole.

The private key is stored encrypted, the same as the generated one. It is never
shown on the screen and never sent back.

**A private key that is protected by a passphrase is opened with it.** Type the
passphrase into **Private key passphrase** under the key; a script sends it as
`key_passphrase`. The key is opened once, before it is stored, and what is
stored is the key as it opened: the passphrase is stored nowhere and is never in
an answer. Two kinds of lock are opened:

- PKCS#8 (`ENCRYPTED PRIVATE KEY`) under PBES2, with PBKDF2 over HMAC-SHA1,
  -SHA224, -SHA256, -SHA384 or -SHA512 and AES-128, -192 or -256 in CBC mode.
  This is what `openssl genpkey -aes256` and `openssl pkey -aes256` write.
- An `RSA PRIVATE KEY` or `EC PRIVATE KEY` block of the old OpenSSL format,
  with `Proc-Type: 4,ENCRYPTED` above it, under one of the same AES modes. This
  is what `openssl pkey -traditional -aes256` writes.

A lock that asks for more than 10,000,000 rounds of PBKDF2 is refused, so that
a pasted key cannot keep the server busy for as long as it likes; `openssl`
writes 2048. For a key that is not locked `key_passphrase` is ignored.

What is pasted is read before it is stored, so a mistake is answered rather than
served:

| What was pasted | What happens |
|-----------------|--------------|
| Text with no PEM block in it | Refused, naming which of the two boxes it read that way |
| The two boxes filled the other way round | Refused, and it says that is what it looks like |
| A private key that is protected by a passphrase, with no passphrase | Refused with `400` under `certificate.key_passphrase.required` |
| A private key with a passphrase that does not open it | Refused with `400` under `certificate.key_passphrase.wrong` |
| A private key locked some other way: scrypt, DES or 3DES, RC2, PBES1, or more than 10,000,000 rounds | Refused, naming the lock, with the `openssl pkey` line that takes the passphrase off or locks the key again with AES-256 |
| A private key that belongs to another certificate | Refused |
| A certificate that has run out | Refused: nothing would connect to it |
| A certificate whose extended key usage leaves `serverAuth` out | Refused: every client refuses such a certificate from a server, and there would be no screen left to correct it from |
| A certificate whose validity has not started yet | **Stored**, with a warning that says from when it works. Two clocks a few minutes apart are ordinary, and refusing it would make such a certificate impossible to install at all |

A refusal stores nothing, so what is being served is still what was there.

**It asks for the password of your account**, every time. Whoever holds the
private key this server is served with can stand between a browser and it, and
read and change what passes, the session cookie and every password typed into
the screens among it. The screen puts up a box for it; a script sends it as
`account_password` beside `cert_pem` and `key_pem`. An empty one is refused with
`400` under `certificate.account_password.required`, one that does not open the
account with `401` under `certificate.account_password.wrong`, and too many of
those with `429`, on the counters the login uses. A token sends it too. The
password is checked before what was pasted is read, so a refusal of it says
nothing about the certificate. **Make a new certificate** below asks for it as
well.

### Renewing the certificate

**Make a new certificate** on the Settings screen replaces the one in use with
another self-signed one. It is the same generation the first startup performs, so
the new certificate is made out to the names and addresses the Tunnel Manager
server answers to **now**, which is what a machine that was given another address needs.
`POST /api/certificate/renew` is the same thing from a script.

**It asks for the password of your account**, every time. The new certificate
takes the place of the one being served, one an authority signed included, and
nobody signs it, so every browser warns about this server until it is trusted:
a warning the people who reach the server learn to click through is what
somebody standing between them and it needs. The screen puts up a box for it
after the confirmation; a script sends it as `account_password` in the body. An
empty one is refused with `400` under
`certificate.renew.account_password.required`, one that does not open the
account with `401` under `certificate.renew.account_password.wrong`, and too
many of those with `429`, on the counters the login uses. A token sends it too.

```bash
curl -s -b cookies.txt -X POST "$BASE/api/certificate/renew" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"account_password":"<the password of your account>"}'
```

**No restart.** The certificate is chosen per handshake, so the next connection
is served the new one. Two things follow from a fingerprint that changed:

- The page the button was pressed on is still being served the old certificate.
  A connection that is already open keeps the one it was opened under. Load the
  page again to see the new one.
- Every browser and every script that was told to trust the old certificate warns
  once more, until the new fingerprint is trusted as well.

A replacement is written to the log with both fingerprints, the old and the new,
so a fingerprint the Tunnel Manager server changed can be told apart from one it
did not.

### Turning HTTPS off

**Serve over HTTPS** on the Settings screen, `api_https_enabled` in the API, is
what decides it. Like the other settings it is taken up at the next start.
Turning it off asks for the password of your account, see
[Changes that ask for the password of the account](#changes-that-ask-for-the-password-of-the-account);
turning it on does not.

With it off the port speaks HTTP and nothing else. There is no certificate and no
redirect, and everything the screens send travels as it was written, the password
of this account and the SSH password of a Host among it. The three certificate
calls answer `409` while it is off, because there is no certificate in use to
read or to replace.

The certificate stays in the database. Turning HTTPS on again serves the one that
was there, with the same fingerprint it had.

It can be turned off because a certificate nobody signed for gets in the way in
some places, and an operator who cannot reach the screen cannot fix anything from
it.

### Behind a reverse proxy

A proxy that terminates TLS and reaches this server in the clear leaves the
server looking at a plain HTTP connection, and the session cookies are marked
`Secure` only on a connection that is TLS. The cookies would then travel
without that flag although the browser is on HTTPS throughout.

The proxy is also the only address the server sees, so every login would be
counted against one address and every log line would name the proxy.

`-trust-proxy-headers` is what says otherwise. With it, a request that carries
`X-Forwarded-Proto: https` is treated as having arrived over TLS, and the
session cookie is marked `Secure`. The address of the request is the
rightmost `X-Forwarded-For` entry: the login limit counts by it, and the access
log (`remote_ip`) and the log lines the API writes name it. Where that header is
missing or its rightmost entry is not an IP address, the address of the
connection is used. The log lines written in front of the API, by the redirect
of a plain HTTP request and by the split between TLS and plain HTTP on the
port, name the connection (`remote_addr`) whether the flag is given or not.

```bash
./tunnel-manager -db /var/lib/tunnel-manager/tunnel-manager.db -trust-proxy-headers
```

The rightmost entry is the one the proxy in front appended, so this takes one
proxy in front, and that proxy has to append the address it was reached from
to the header rather than pass on what the client sent. In nginx that is:

```nginx
proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
proxy_set_header X-Forwarded-Proto $scheme;
```

**It is off unless it is given, and it decides nothing else.** Both headers
are ones any client can send, so they are worth reading only where a proxy the
operator runs is the only thing that can reach this server. A server that is
exposed directly is left as it is: turning this on there would let a client
mark its own connection as secure and pick the address its failed logins are
counted against. Without the flag the address is always the one of the
connection, whatever `X-Forwarded-For` says.

It is a flag and not a setting because it describes the deployment around this
process rather than something to change while it runs, and because a setting
would put the question on the Settings screen of a Tunnel Manager server that
has nothing in front of it.

## First startup and the account

**The API and the UI are behind a login.** There is one account, and it is
created on the first startup. Read this section before the first startup, or you
will not be able to log in.

1. The first startup creates the single row of the `user` table. It has **no
   username yet** and is marked as needing setup.
2. The initial password is written to a file named `initial-password` **in the
   directory the database file is in**, with permission `0600`. On Windows it
   is created with an ACL that lets only its owner, SYSTEM and Administrators
   read it, instead of the ACL of its directory, and one that an earlier
   release left there is narrowed to that ACL at startup. It is 52
   characters of upper case letters and digits.
3. **The log holds the path, never the password.** The log goes to the console
   as well as to a file that is kept and rotated, so a password written there
   would outlive the setup in places nobody is watching. The file is the only
   copy.
4. Log in with it. The username is ignored at this point, so send it empty. The
   answer carries `"setup_required": true`, and the UI moves to the setup screen.
   There you choose the username and the password the account keeps.
5. **The setup deletes the initial password file.** The password in it stops
   opening the account at that moment, so what is left would be nothing but a
   readable copy of a dead credential. Every other session that was opened with
   the initial password is dropped at the same time; the one doing the setup is
   kept.
6. **Until the setup is done, a session may call `POST /api/setup` and nothing
   else.** Every other path under `/api` answers `403` with `The account setup is
   not finished`.

The password chosen at the setup has to be **8 to 72 bytes** long. Bytes, not
characters: one Hangul syllable is three of them. The upper limit is 72 because
bcrypt, which hashes the password, reads no further than that, and anything past
the limit would not be part of what the login checks. A password that is too
long is refused rather than silently cut.

The setup runs **once**. It asks for no current password, so it is not a way to
change the credentials later; a second call answers `409`.

A session lives for 12 hours after the last request that used it, and every
request pushes that deadline out. Sessions are kept in memory, so a restart ends
all of them and you log in again.

### Failed sign-ins

Wrong passwords are counted twice, against the address they came from and
against the account:

- **Five wrong passwords from one address in 15 minutes hold that address for 5
  minutes.** An IPv6 address is counted by the /64 it is in, because every
  address of a /64 is the same sender's to choose. Behind a proxy the address is
  the one [`-trust-proxy-headers`](#behind-a-reverse-proxy) picks.
- **Thirty wrong passwords against the account in 15 minutes, from wherever
  they come, hold the account for 5 minutes.** This is what stops guessing that
  is spread over many addresses.

A held attempt is answered `429` with a `Retry-After` header, and its password is
not checked at all, the right one included. A login that gets the password right
clears the counters it was counted on. The calls that ask for the account
password again, the uninstall and the account change among them, count on the
same counters and are held the same way. The counters are kept in memory, so a
restart clears them.

**A browser that has signed in before is not held out by the account counter.**
Anyone who can reach the port can hold the account with thirty wrong passwords,
so every login that gets the password right also answers with a device value in
`data.device`. The screens keep it in the local storage of the browser and send
it back in an `X-TM-Device` header on every request, the logins after it
included. An attempt that carries a valid one is counted against its address
and against that value instead of against the account, so a hold on the account
does not reach it. The address limit still applies to it.

- **The value is in no cookie.** A browser sends cookies to every port of the
  host name, so a service on another port would be handed it, and could spend
  five wrong passwords on it so that your browser is not trusted while it holds
  the account. Local storage is kept apart for every port. A `tm_device` or
  `__Host-tm_device` cookie left by an earlier version is not read and is
  expired on the next request, so every browser counts as a new one until its
  next login that gets the password right.
- The value is signed with the password hash of the account and holds for 30
  days from the login that handed it out. Every login replaces it, so a browser
  you sign in from at least once a month keeps one. It survives a restart.
- **A device value that carries five wrong passwords in 15 minutes is not
  trusted for 5 minutes.** Until then its attempts are counted like any other
  and meet a hold on the account. A stolen value therefore adds at most five
  guesses every five minutes to the thirty that anyone gets against the
  account in those five minutes, and without the password it opens nothing.
- **Changing the username or the password, or finishing the setup, ends every
  device value handed out before it.** The answer carries a new one for the
  browser that made the change in `device`, and the screens keep it.
- Logging out leaves the value, and so does a session that runs out. It opens
  nothing on its own; it only says that this browser got the password right
  before.

A script that keeps `data.device` from one run to the next and sends it as
`X-TM-Device` on its logins is treated the same way.

### Changing the username and the password

The Settings screen changes both, and `PUT /api/account` is the same thing from a
script. Send the current password together with whichever of the two is changing:
`username`, `new_password` or both. A value that is not sent is left as it is,
and a request that sends neither is refused, as is one that sends the value the
account already has. The new password is held to the same 8 to 72 bytes the
setup holds it to.

**The current password is required every time**, the change that only renames the
account included. That is what tells a change apart from a session left open on
an unattended screen, and it is the same reason the setup cannot be run twice.

**Every other session is signed out, this one excepted, and every API token is
revoked.** It happens whichever of the two was changed, the rename included:
sessions point at the account rather than at its name, so a rename that left them
alone would change what you sign in with and leave whoever is already signed in
exactly where they were. Half the reason to change credentials is that somebody
else may know them, and whoever knew them could have made a token as well, so the
rule is one rule: the credentials changed, therefore every session but the one
that changed them is gone, and so is every token, the ones that never run out
included. The session that made the change keeps working, including the CSRF
token it already holds, so the screen that asked for it can show what happened.
The answer says how many other clients were signed out in `sessions_ended` and
how many tokens were revoked in `tokens_revoked`. Every device value handed out
before the change stops counting as well, and the answer carries a new one for
the client that made the change in `device`; see
[Failed sign-ins](#failed-sign-ins).

**A script that uses a token stops working when the credentials change.** Its next
request is answered `401`, the way a revoked token is, until it is given a token
made after the change. The account row and the tokens are written together: a
change that fails to store revokes nothing, and a change that is refused, for a
wrong current password or for a value the account already has, leaves every token
as it was.

A wrong current password answers `401` and changes nothing. The screen asks for
the new password twice; the second copy never leaves the browser, because a
server handed the same string twice learns nothing from the second one.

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

## The built-in UI

Open `https://<address>:<port>/` in a browser. `/` answers with a redirect to
`/ui/`, which is where the UI is served from. The browser warns about the
certificate the first time; see [HTTPS and the certificate](#https-and-the-certificate)
for what to check it against.

**There is nothing to deploy for it.** The files are compiled into the binary, so
no directory travels next to it and no path has to be configured.

| Screen | Path | What it shows and does |
|--------|------|------------------------|
| Status | `/ui/status` | Four counts, each over both sorts of forward together (desired, connected, reconnecting, errors), a sentence about the difference between them, and one line per row of either sort: Host, kind, service port, status, server, opened, reachable at, reaches, retries, last connected. The service port of a local forward is a dash. Opened is the address the port was opened on, and Reachable at is where a client connects to it, with a copy button on each address: the registered address of the Host with the port for a port opened on every interface, the address this page was loaded from for a local forward, and `127.0.0.1` and `[::1]` for a port opened on loopback, whose copy says that it works only on the Tunnel Manager server itself. Reachable at holds an address only on a row that is connected, and so does the same column on the local forwards of a Host. A row that is off, stopped, in error, refused its host key, reconnecting or not up yet has nothing listening on its port, since a local forward closes its port when its connection drops and the port of a service port goes with its connection, and its cell is a dash; Opened still names the address the port is to be opened on. Where the Host has said what is listening on the port of a service port row, Opened and Reachable at are drawn from that answer rather than from what was asked for, so a port that an SSH server with `GatewayPorts no` put on the loopback reads as the loopback, and one that `GatewayPorts yes` opened on every interface reads as that. A tunnel with something wrong carries what went wrong on a line under it, across the whole table; on a screen narrower than the table that line stays inside the width that shows and wraps there while the table scrolls sideways. One that stopped on its jump route says there which jump host to look at and what to do about it. One that is up on a Host whose SSH server has since presented another key says that it stands on the key approved before and does not connect again once it drops until the new key is approved, and one that is reconnecting on such a Host says that it is not up and does not connect again until the new key is approved, either with **Approve the host key** at the end of the line; see [Host keys](#host-keys). A tunnel that is up carries under it what is known about the addresses of its forward where something differs from what was asked: what was asked for, what the SSH server answered, and what the Host has listening. Where the Host listens at the loopback although every interface was asked for, or at every interface although the loopback was, the box says that `GatewayPorts no` or `GatewayPorts yes` on the SSH server of the Host does that, and that `GatewayPorts clientspecified` and pressing **Reconnect** in the row of the Host make it follow what was asked. It never says a port is open, and it does not try the port; whether the target of a local forward answers is on the local forwards of its Host. The rows come a page at a time, ten to a page to begin with, with the size and the page chosen below the table; the counts stay counts of every row and not of the page. It asks again every 5 seconds and comes back on the page being read. A search box above the table narrows the rows, see [Searching](#searching). |
| Hosts | `/ui/hosts` | One row per Host with ID, address, port, jump route, user, description, enabled, SOCKS5 proxy and updated. The rows come a page at a time, ten to a page to begin with, with the size (10, 20, 30, 50 or 100) and the page chosen below the table. The choice is remembered for this screen on its own, and a list short enough to fit a page of the smallest size carries no controls at all. Add a Host, edit one, enable or disable one, delete one. The add and edit forms have a box to paste a private key into, an area to drop the key file onto, and a box for the passphrase of a key that has one, and the add form has an **Assign all service ports** tick, off by default, that says what the Host starts out carrying, with a **Reach on the Host** list beside it that every assignment that tick makes starts on. **Service ports** in a row opens a panel of every service port with a tick against the ones this Host carries, and a reach beside each row: pick a reach above and apply it to everything ticked, or set one row on its own, and a row that was not ticked is left alone. Only what was changed is sent when it is saved, so a tick made there leaves the pages that were not read alone. **Reconnect** in a row drops every connection of that Host, its tunnels, its local forwards and its SOCKS5 proxy, and those of every Host whose jump route passes through it, and makes them again without changing anything about the Host, and **Reconnect the checked Hosts** above the table does it for every Host ticked; it is what a change to the SSH server of a Host, GatewayPorts among them, needs, since the server reads its configuration once for each connection. **Local forwards** in a row opens a panel of the local forwards of that Host with the status of each, a page at a time, where they are added, changed, switched off and on, and deleted, one row at a time or the ticked rows together; see [Local forwards](#local-forwards). The add and edit forms also switch on the SOCKS5 proxy of the Host, and its column shows the port and the status; see [A SOCKS5 proxy on a Host](#a-socks5-proxy-on-a-host). While the SSH server of a Host has presented another key that waits to be approved, the line under its row says that its proxy stands on the key approved before, or that it is not up while it is reconnecting, and the Local forwards panel says the same under each forward that is up or reconnecting, each line with **Approve the host key** at its end; see [Host keys](#host-keys). The add and edit forms have a **Jump route** field, and the jump route column of a row opens the same panel for that Host; see [A jump route](#a-jump-route). |
| Service Ports | `/ui/service-ports` | One row per service port with ID, service address, service port, local port, description and updated. The rows come a page at a time the same way the Hosts do, with a size and a page of their own. Add, edit and delete. The add form has an **Assign to all hosts** tick, off by default, that says which Hosts carry it from the start, with a **Reach on the Host** list beside it that the assignments that tick makes start on; which Hosts carry it after that is changed with the **Hosts** button in its row, which opens a panel of every Host with a tick against the ones that carry it, the tick in the head of the table that takes and releases the page, and a reach beside each row, the way the **Service ports** panel of a Host has them: pick a reach above and apply it to everything ticked, or set one row on its own; what each of those assignments reaches is changed from the Hosts screen. In both lists and in both panels a description wraps onto two lines at most; a longer one ends in an ellipsis and opens whole when it is pressed. The Hosts and Service Ports screens each have a search box above the table, see [Searching](#searching). |
| Logs | `/ui/logs` | The end of the log file, newest last, with a level filter and a count to show. It asks again every 5 seconds. It reads the file the process is writing now; rotated files are not shown. The lines are shown in the language of the screen while the file stays English; see [The language of the screens](#the-language-of-the-screens). |
| Settings | `/ui/settings` | Cut into the tabs General, Logging, Alerts, HTTPS, Account, Manage settings, Update and Service, and the tab that is open is kept after the `#` of the address, so a reload comes back to it. Above the tabs, on every one of them, is what is stored but not being run on yet, with a Restart in that card that puts it into place. On the tabs are every stored setting and what a save changed, among them the language the Tunnel Manager server shows a browser that has picked none and the alerts by webhook and mail with a test button for each (see [Alerts](#alerts)), the certificate being served with a button to renew it and boxes to register one of your own, the username and the password of this account, an export of the tunnel configuration and of the settings of this manager into one encrypted file each and an import that takes such a file back, the tunnel configuration after a panel that says how much of each it deletes and writes, a Restart that takes the service down and brings it back, and the Uninstall on the Service tab. See [Settings](#settings). |
| Update | `/ui/settings#update` | A tab of Settings; `/ui/update` still opens it. What the Tunnel Manager server is running beside what the newest release is, and the two settings that decide whether either is looked at again. The reading is taken on a timer rather than when the screen is drawn, so opening it costs the release API nothing; a press takes it now. Where the release is newer and this process is what a service registration starts, a press installs it, which takes the password of the account and ends with the service restarting. See [Updates](#updates). |
| Manual | `/ui/manual` | What runs on the Tunnel Manager server and what it is made of, drawn and said on one screen: what this does, one tunnel end to end, Hosts and service ports and the assignments between them, what an unreached port means, the two intervals, and where the files go. It asks the server for nothing, which is what lets the login screen show the same thing. |
| Login | `/ui/login` | Where a client without a session lands. Leave the username empty on the first sign in. It leads to the setup screen while the account still needs one. A **Manual** button opens the manual as a panel over it, without a session, because the state it is most needed in is the one where nothing works yet. |

The version of the binary is in the bottom right corner of every screen, the
login one included.

**The screens come in a light theme and a dark one**, and the switch is in the
top right corner of every screen, the login one included. Until it is pressed
the browser decides, and a browser that is changed from light to dark while a
screen is open is followed without the page being loaded again. A press is kept
in the local storage of that browser under `tm_theme` and is never sent
anywhere: which theme a screen is read in belongs to the screen and not to the
machine, and two people reading the same server may want different ones.

**The screens come in thirteen languages**, and the switch is the list in the
top right corner of every screen, beside the theme switch, the login one
included. Each language is listed under its own name: English, 한국어, 日本語,
中文, Español, Français, Deutsch, Português (Brasil), Русский, العربية, हिन्दी,
Tiếng Việt and ไทย. Arabic is written right to left, and the whole page turns
round with it. Which language a browser that has picked none is shown is a
setting of the Tunnel Manager server; see
[The language of the screens](#the-language-of-the-screens) for that and for
the order in which the language is settled.

The forms check what is typed before anything is sent. A port takes digits only
and has to be between 1 and 65535; an address field takes only letters, digits,
hyphens, dots and colons, and has to read as a host name, an IPv4 address or an
IPv6 address. What is wrong is said
next to the field it is wrong in, and nothing leaves the browser until it is
right.

**A key file that is dropped is read in the browser.** What is sent is the text
of the key, exactly as a paste would be; the file itself is not uploaded, and a
file larger than a private key ever is, or anything dropped that is not a file,
is refused with a line under the drop area. The key can be pasted instead, which
is what a key that is in a terminal somewhere else wants.

The UI files are served without a session on purpose: they are the same bytes for
every client and carry no data. Everything they show is fetched from `/api/**`,
and that is what the login guards.

### The language of the screens

The language a screen is drawn in is settled in this order, and the first
answer that is there wins:

1. **What was picked in the corner of this browser.** The pick is kept in the
   local storage of that browser under `tm_lang`, as the theme is, and is never
   sent anywhere.
2. **What the Tunnel Manager server was set to show**: the `ui_default_language`
   setting, on the Settings screen. It is what everybody who has said nothing
   is shown, and it is read once there is a session.
3. **What the browser asks for**, matched against the thirteen. A tag is
   matched whole first, so a browser set to `pt-BR` gets the Brazilian catalog,
   and then by its language alone, so one set to `pt-PT` gets that same catalog
   rather than English.
4. English.

A pick in the corner wins over the setting on purpose. The setting is what the
Tunnel Manager server shows to somebody who has said nothing about it, and somebody who
has picked a language has said something, on the very screen they are reading.

**The login screen does not follow the setting.** Reading a setting needs a
session and the login screen has none, so it is drawn in what this browser
picked or, failing that, in what the browser asks for. That is how it is meant
to work and not something to report: the setting takes hold the moment the
login succeeds, without the page being loaded again, and again the moment it is
saved.

The codes are `en`, `ko`, `ja`, `zh`, `es`, `fr`, `de`, `pt-BR`, `ru`, `ar`,
`hi`, `vi` and `th`, and they are what `ui_default_language` takes; see
[Settings](#settings).

**What is translated is everything the screens say**, what the server answers
included. A refusal comes with a code in `error_code` and the values of its
sentence in `error_args`, and the screen draws the sentence for that code in
its own language, while `error` stays the English sentence it always was. A log
line comes with a `log_id`, and the Logs screen draws the sentence for that
identifier out of the fields of the line. **The log file itself stays
English.** It is what a `grep` runs over and what a support request carries,
and a file that followed the screen would be written in whatever language was
picked last. See [Calling the API from a script](#calling-the-api-from-a-script)
for the shape of a refusal and [Settings and uninstall](#settings-and-uninstall)
for the shape of a log line.

Each language is one catalog, served out of the binary as
`/ui/lang/<code>.json`, so a machine that reaches nothing else
still has all thirteen. Every catalog carries the same keys, one per sentence
the screens can show, and a key a language has no words for is drawn in English
rather than left blank. The page fetches the catalog of the language in use and
the English one, and nothing else.

**Adding a language** is one catalog and four lists of codes, and a test holds
the five together, so a code added to one place and not to the others fails
the build rather than the page:

| Where | What |
|-------|------|
| `internal/web/static/lang/<code>.json` | The catalog, with every key of `en.json` |
| `internal/web/static/app.js`, `languages` | The code, the name the language calls itself, and whether it runs right to left |
| `internal/web/static/index.html`, `codes` and `rightToLeft` | The same two lists, read in the head before `app.js` is fetched |
| `internal/settings/settings.go`, `uiLanguages` | What `ui_default_language` is held against |
| `internal/web/web_test.go`, `catalogCodes` | The list the tests compare the other four with |

**What the translations do not do yet.** A count comes in two forms, one and
many, which is how English works and not how Russian or Arabic does, and each
catalog is worded to get by with the two. In Arabic a path that begins with `/`
can be drawn with that slash away from the rest of it: it is how a browser lays
left to right text into a right to left line, and the path itself is whole. And
none of the catalogs has been read by a native speaker yet, so a sentence that
reads oddly is worth a report.

## Settings

**There is no configuration file.** Every setting is a column of the one
`settings` row in the database file, and the Settings screen is where it is
changed. The same values are readable and writable through `GET /api/settings`
and `PUT /api/settings`.

| On the screen | Field in the API | Reported as | Default | When it applies |
|---------------|------------------|-------------|---------|-----------------|
| API port | `api_port` | `api.port` | `8888` | At the next start |
| Serve over HTTPS | `api_https_enabled` | `api.https_enabled` | `true` | At the next start |
| Monitoring interval (seconds) | `monitoring_interval_sec` | `monitoring.interval_sec` | `5` | At the next start |
| Longest wait before reconnecting (seconds) | `reconnect_max_interval_sec` | `monitoring.reconnect_max_interval_sec` | `60` | At the next start |
| Reconcile interval (seconds) | `reconcile_interval_sec` | `reconcile.interval_sec` | `5` | At the next start |
| Most SSH connections per local forward or SOCKS5 proxy | `forward_max_ssh_connections` | `tunnel.forward_max_ssh_connections` | `4` | **The moment it is saved** |
| Encryption key file | `security_key_file` | `security.key_file` | `keys/tunnel-manager.key` | At the next start |
| Log level | `logging_level` | `logging.level` | `info` | **The moment it is saved** |
| Log format | `logging_format` | `logging.format` | `json` | At the next start |
| Log file | `logging_file_path` | `logging.file.path` | `logs/tunnel-manager.log` | At the next start |
| Log size before it is rotated (MB) | `logging_file_max_size` | `logging.file.max_size` | `100` | At the next start |
| Rotated log files kept | `logging_file_max_backups` | `logging.file.max_backups` | `5` | At the next start |
| Days a rotated log file is kept | `logging_file_max_age` | `logging.file.max_age` | `30` | At the next start |
| Compress rotated log files | `logging_file_compress` | `logging.file.compress` | `true` | At the next start |
| Language the Tunnel Manager server shows its screens in | `ui_default_language` | `ui.default_language` | empty, which names none | **The moment it is saved** |
| Look for a newer release | `update_check_enabled` | `update.check_enabled` | `true` | **The moment it is saved** |
| How often to look (hours) | `update_check_interval_hours` | `update.check_interval_hours` | `24` | **The moment it is saved** |
| Install a newer release on its own | `update_auto_install` | `update.auto_install` | `false` | **The moment it is saved** |
| Alert after (seconds) | `alert_after_sec` | `alert.after_sec` | `300` | **The moment it is saved** |
| Webhook URL | `alert_webhook_url` | `alert.webhook_url` | empty, which is the webhook off | **The moment it is saved** |
| Mail server | `smtp_host` | `alert.smtp.host` | empty, which is mail off | **The moment it is saved** |
| Mail server port | `smtp_port` | `alert.smtp.port` | `465` | **The moment it is saved** |
| Connection security | `smtp_security` | `alert.smtp.security` | `tls` | **The moment it is saved** |
| Login method | `smtp_auth` | `alert.smtp.auth` | `login` | **The moment it is saved** |
| User name | `smtp_username` | `alert.smtp.username` | empty | **The moment it is saved** |
| Password | `smtp_password` | `alert.smtp.password` | none | **The moment it is saved** |
| Sender address | `smtp_from` | `alert.smtp.from` | empty | **The moment it is saved** |
| Recipient addresses | `smtp_to` | `alert.smtp.to` | empty | **The moment it is saved** |
| Do not check the certificate of the mail server | `smtp_skip_verify` | `alert.smtp.skip_verify` | `false` | **The moment it is saved** |

**The log level, the language, the three update settings, the alert settings
and the SSH connections of a forward take hold as they are saved.** The alerts
are read on every scan, see [Alerts](#alerts). The running local forwards and
SOCKS5 proxies read `forward_max_ssh_connections` every time one of them would
open one more connection, so a raised number lets the next busy one open more,
and a lowered one takes no new client onto the connections over it and closes
them as soon as they carry nothing, without cutting a transfer. The level reaches every logger that was handed out at startup, the
one the database writes its statements through included, which is the half of
`debug` it is usually turned on for. The language is never read by this process
at all: the browser reads it, out of the answer to the save that stored it and
out of every read after that, so there is nothing a restart could put into
place. An empty language is a value and not a gap: it says the Tunnel Manager
server names none, and a browser is shown what it asks for, which is what every browser
was shown before the setting existed. Everything else is stored and read at the
next start; the screen says so per field, and the answer to a save marks each
change as `now` or `restart`.

A save is refused before it is stored when a value would not hold:

| Setting | Rule |
|---------|------|
| `api_port` | 1 to 65535. A new port a local forward or a SOCKS5 proxy opens is refused with `409`, see [Local forwards](#local-forwards) |
| `monitoring_interval_sec`, `reconcile_interval_sec` | 1 to 3600. An earlier version held them to no ceiling, and one it stored above 3600 is lowered to 3600 at the next start, with a warning in the log that names the setting and both values. A settings import lowers one the same way and lists it in `items` |
| `reconnect_max_interval_sec` | 1 to 3600 |
| `forward_max_ssh_connections` | 1 to 8 |
| `security_key_file`, `logging_file_path` | Not empty, and a path under the directory the database file is in: an absolute path and one that climbs out with `..` are refused. Neither may name the database file, its `-wal`, `-shm` or `-journal`, `initial-password`, `install.lock`, `update-install.problem`, `update-check.last`, `logs/update-install.log`, or the other one, with the case ignored, nor be a link to one of them, whether or not it is there yet. `security_key_file` may not be a name the rotation of the log file takes for a file it rotated, nor lead out of that directory through a symbolic link. On Windows a `:` and a name that ends with a dot or a space are refused as well. See [Where the files go](#where-the-files-go) |
| `logging_level` | `debug`, `info`, `warn`, `error`, `dpanic`, `panic` or `fatal` |
| `logging_format` | `json` or `console` |
| `logging_file_max_size` | 0 to 1048576 (MB), with `0` read as `100`. An earlier version held it to no ceiling, and one it stored above 1048576 is lowered to 1048576 at the next start, with a warning in the log that names the setting and both values. A settings import lowers one the same way and lists it in `items` |
| `logging_file_max_backups` | Zero or more. `0` removes no rotated file for how many there are: all of them are kept, unless `logging_file_max_age` removes them for their age |
| `logging_file_max_age` | 0 to 3650 (days). `0` removes no rotated file for its age. It is lowered at the next start and by a settings import the way `logging_file_max_size` is |
| `ui_default_language` | Empty, or one of `en`, `ko`, `ja`, `zh`, `es`, `fr`, `de`, `pt-BR`, `ru`, `ar`, `hi`, `vi` and `th`, written exactly so: `EN` and `ko-KR` are refused |
| `update_check_interval_hours` | 1 to 8760. Zero is refused rather than read as off, because a zero would be a timer rearming as fast as it can against an API that counts requests; `update_check_enabled` is what turns it off |
| `alert_after_sec` | 10 to 86400 |
| `alert_webhook_url` | Empty, or an `http://` or `https://` address of at most 2048 characters |
| `smtp_port` | 1 to 65535 |
| `smtp_security` | `none`, `starttls` or `tls` |
| `smtp_auth` | `none`, `plain` or `login` |
| `smtp_from`, `smtp_to` | Mail addresses; `smtp_to` takes several separated by commas. While `smtp_host` is set, both are required, and so is `smtp_username` unless `smtp_auth` is `none` |

**A save that breaks one of them is answered `400` and stores nothing.** The
language and the alert settings are refused under codes of their own, such as
`settings.ui_language.unsupported` and `settings.smtp_port.invalid`, with the
refused value in `error_args`. Every other rule is refused under
`settings.refused`, with the English sentence in `error_args.reason` and the
rule named beside it: `reason_code` is the code of that sentence, and the
values it is written with come under their own names. `value` is the value
that was refused, `max` the bound a number is held to, and `setting` and `what`
the setting and the file of the installation the sentence names, each with a
code of its own in `setting_code` and `what_code`. The screen says the reason
from these in its own language, and `error` and `reason` stay the English they
were, so a script that matches them goes on matching.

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

The body is bound onto what is stored, so a request that names some of the
settings changes those and leaves the rest alone.

A read answers with the stored settings and, beside them, the ones this process
is not running on:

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

`pending_restart` is what the server works out on every read, by holding the
settings it read when it started against the ones that are stored: `running` is
the value this process is on and `stored` is the one a restart would bring it
to. It is the same for every client and for every session, and a restart empties
it without anything being cleared, since the process comes back running on what
is stored. Neither the log level nor the language is ever in it, because both
are in place the moment they are saved. A Tunnel Manager server that is running
on everything it has stored gets `[]`.

**A stored `api_port` that another program holds does not stop the start.** The
process listens on a port the system picks instead, one no local forward and no
SOCKS5 proxy opens,
and logs it under `api_server.port_taken_fallback` with `reason`, `stored_port`
and `port`. A port another program holds on any address, `0.0.0.0` alone
included, counts as held, and `reason` is `in_use`.
On Windows a stored port the system keeps for itself, such as one in a range
reserved for Hyper-V or WinNAT, is refused with an access error and passed over
the same way, with `reason` as `reserved`.
A restart tries the port it was running on first, before one the system picks,
and logs `reused_previous` as `true` when it lands there.
That port is not stored: the next start tries the stored one again, and until
then `pending_restart` lists `api.port` with the port in use as `running`. Where
Docker publishes the port or a firewall opens it by number, the port picked
instead may not be reachable from outside, so free the stored port and restart.

### Changes that ask for the password of the account

**A save that leaves the Tunnel Manager server less protected asks for the
password of your account again**, the way emptying the log and the exports do.
These are the changes that do:

| Setting | The change that asks | Why |
|---------|----------------------|-----|
| `api_https_enabled` | `true` to `false` | Over plain HTTP the session cookie and every password typed into the screens travel as they were written |
| `logging_level` | A level that writes fewer lines, in the order `debug`, `info`, `warn`, `error`, `dpanic`, `panic`, `fatal` | The lines left out are the ones that would show what a session did |
| `logging_file_max_backups`, `logging_file_max_age` | `0` to a number, or a number to a smaller one | `0` deletes nothing on its own account, so any number keeps less than it does |
| `logging_file_max_size` | A smaller size while `logging_file_max_backups` is not `0`, with `0` read as `100` | With a count of files, smaller files keep fewer lines. With no count every file is kept whatever its size |
| `logging_file_path` | Any other path | The file that is watched gets none of the lines that follow. This end cannot tell a file somebody watches from one nobody does |
| `update_auto_install` | `false` to `true` | It installs a release and restarts the service, which **Install** asks the password for |
| `alert_after_sec` | A longer delay while a webhook or a mail server is set | An outage is heard of later, or not at all if it ends first |
| `alert_webhook_url` | A stored address removed or replaced | The alerts no longer reach where they went |
| `smtp_host` | A stored mail server removed or replaced | The same, for mail |
| `smtp_port` | Another port while `smtp_host` stays | The same |
| `smtp_to` | An address left out while `smtp_host` stays | That address hears of no outage from then on |

**The other way round asks for nothing**: turning HTTPS on, a level that writes
more, a count or an age that keeps more, `0` among them, turning the install
off, a shorter delay, a webhook or a mail server set where none was, and an
address added to `smtp_to`. Neither does a value sent again as it is stored, so
a card that sends back what it read, the webhook box left empty among it, is
saved without the box. What a change is held against is what is stored when it
arrives, not what the screen read. The other mail settings, the sender, the
security, the login and the mail password, say how a message is sent rather
than where to, and do not ask; the ones that move a stored mail password ask
for `smtp_password` instead, see [Alerts](#alerts).

On the screen a box asks for the password when the server answers that it wants
one. From a script, send it as `account_password` in the same body. Without it
the save is refused with `400` under `settings.account_password.required`, with
the settings it is about in `error_args.settings`; with one that does not open
the account with `401` under `settings.account_password.wrong`; and after too
many of those with `429`, on the counters the login uses. A token sends it too;
one made without `read` is refused a new webhook, mail server, recipient or
sender before it is asked, see [With an API token](#with-an-api-token).
Nothing of a refused body is stored, the other settings in it included. A value
that breaks one of the rules above is refused under its own code first. A save
that goes through is written to the log under `settings.protection_lowered`,
before a level it raises takes hold.

```bash
curl -s -b cookies.txt -X PUT "$BASE/api/settings" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"api_https_enabled":false,"account_password":"<the password of your account>"}'
```

The settings import is held to the same changes against what is stored here,
see [Export and import](#export-and-import). Registering a certificate of your
own and making a new one ask for it every time, see
[Registering a certificate of your own](#registering-a-certificate-of-your-own)
and [Renewing the certificate](#renewing-the-certificate).

### Alerts

**An alert is sent when a tunnel, a local forward or a SOCKS5 proxy has been
without a connection for `alert_after_sec`, 300 seconds by default, and once
more when it is connected again.** The **Alerts** card of the Settings screen
holds the settings, and the webhook and mail are turned on apart: a stored
webhook URL turns the webhook on, and a mail server turns mail on. With neither,
nothing is watched.

What is watched is every forward that runs, read every 5 seconds from the same
state the Status screen shows. Any status other than `connected` counts as
down, `starting`, `reconnecting`, `error` and a refused host key among them.
One outage is one `down` and one `up`. A forward that is switched off, removed
or on a Host that was disabled is not an outage and is forgotten without an
`up`. A forward is known to the alerts by its id together with the address and
the SSH port of the Host it goes through and the port it opens. One whose Host
was changed to another address or SSH port, or one whose id was given again to
a Host added after another was removed, is a new forward whose outage is
counted apart, and the outage of the one before is forgotten without an `up`. What was sent is kept in memory, so a restart counts again from the
start: a forward still down after it is reported again once the delay has
passed, and one that came back while the service was away is never reported
as `up`. An outage that began while alerts were off is counted from the moment
they are turned on.

**The webhook is posted this JSON**, with `Content-Type: application/json`.
An answer outside 2xx is a failure, the post is given 10 seconds, and nothing
is sent again; the failure goes to the log. A `307` or a `308` is followed. A
`301`, a `302` or a `303` is a failure, since what follows it is a `GET` without
the alert: store the address it leads to.

```json
{
  "event": "down",
  "kind": "service_port",
  "host": "192.0.2.10",
  "host_id": 1,
  "host_ssh_port": 22,
  "local_port": 18080,
  "since": "2026-09-26T01:02:03Z",
  "last_error": "<the last error the forward reported>",
  "installation": "<the host name of the Tunnel Manager server>"
}
```

| Field | What it is |
|-------|------------|
| `event` | `down`, `up`, or `test` for the test button |
| `kind` | `service_port`, `local_forward` or `socks` |
| `host` | The address of the Host the forward goes through |
| `host_id` | The id of that Host, as `GET /api/hosts` answers it. `0` in a `test` |
| `host_ssh_port` | The SSH port of that Host. Two Hosts behind one NAT share `host`, and this and `host_id` tell them apart. `0` in a `test` |
| `local_port` | The port the forward opens: on the Host for a service port, on the Tunnel Manager server for a local forward and a SOCKS5 proxy |
| `since` | When the forward was first seen without a connection, RFC 3339 in UTC. An `up` carries the same time as the `down` it answers |
| `last_error` | The last error seen during the outage |
| `installation` | The host name of the Tunnel Manager server, so that alerts from several Tunnel Manager servers sent to one place can be told apart |

**Mail is a plain text message** with the same fields, one `name: value` line
each, under a subject such as
`[tunnel-manager <installation>] DOWN: <kind> <local_port> on <host>`. The
subject names the address alone and is kept that way, so that a mail filter
written for it keeps matching; `host_id` and `host_ssh_port` are in the body. A
test message carries only `event` and `installation`. The
connection security is `tls` on port 465 by default, and `starttls` (587) and
`none` (25) are the others; `starttls` fails when the server does not offer it.
Picking one on the screen puts its port in the port box, and nothing is stored
until the card is saved. The login is `login` by default, and `plain` and
`none` are the others. A password
is never sent over a connection without TLS unless the mail server runs on the
Tunnel Manager server itself. The certificate of the mail server is checked unless
`smtp_skip_verify` is on, and with it on anybody between the Tunnel Manager
server and the mail server can read the password. One message is given 30 seconds.
A recipient the mail server refuses does not keep the message from the others:
it goes to the ones that were taken, and the log, or the test button, names the
one that was refused.

**Where an alert goes is stored encrypted.** The mail password, and the webhook
URL together with the mail server, its port, the user name and the two
addresses, are encrypted with the [encryption key](#encryption-key) before they
are stored. The delay, the connection security, the login method and the
certificate check are stored as they are.

**The webhook URL and the mail password are write-only.** `GET /api/settings`
answers `alert_webhook_url_set` and `smtp_password_set` in their place and
never the values, and the changes a save answers with show every one of the
encrypted settings masked. A save that leaves either out, or sends it empty,
keeps what is stored; `alert_webhook_url_clear` and `smtp_password_clear` set to
true remove it.

**A changed mail target asks for the password again.** While a password is
stored, a save or a test that changes `smtp_host`, `smtp_port`,
`smtp_username` or `smtp_security`, or turns `smtp_skip_verify` on, has to carry
`smtp_password`, or it is refused with `400` under
`settings.smtp_password.required`. Without that, a body could name another
server and have the stored password sent to it. Such a body that turns the login
off or clears the password removes the stored one instead.

**The two test buttons send a `test` alert at once**:
`POST /api/settings/alert/test-webhook` and `POST /api/settings/alert/test-smtp`.
They take the body `PUT /api/settings` takes, laid over the stored settings, so
what is on the screen is tested before it is saved, and they store nothing. A
webhook or mail server that did not take the alert is answered `502` with the
reason in `error_args.reason`.

```bash
curl -s -b cookies.txt -X POST "$BASE/api/settings/alert/test-webhook" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"alert_webhook_url":"https://hooks.example.com/tunnel-manager"}'
```

**A test somewhere new needs `read` from a token.** A test connects from this
server to the address in the body and answers with the reason it failed, which
says whether anything listens there, whether it speaks TLS and what status it
answers with. So a token without `read` is answered `403` under
`auth.token.scope_missing` for a test that goes where the stored settings do not
send the alerts, the way a save is, see
[With an API token](#with-an-api-token), and it can still test the stored
webhook and mail server, told only what sort of failure stopped the test. A
token with `settings` and `read` can tell which ports
are open on the networks this server reaches: give it only to automation you
trust.

A settings export carries the alert settings, the webhook URL and the mail
password among them, in the clear inside the encrypted file, the way it carries
the passwords of the Hosts.

### Restarting the service

The Settings screen has a **Restart** button, and `POST /api/restart` is the same
thing from a script. It is what puts a stored setting that waits for a start into
place. The API stops answering, every tunnel comes down and is built again on the
way back, so everything going through a tunnel is cut for as long as the restart
takes. The password of the account is not asked for, unlike the uninstall below:
nothing here is final.

The answer is written first and the process goes about three seconds later, which
is the time the browser has to draw the screen that says the service is coming
back. Then the shutdown runs in the order a signal runs it in: the API server is
drained, the redirect server after it, the port is released, the reconcile loop
is stopped and the tunnels come down. Only once all of that has ended does the
process run the program again in place of itself, with the same arguments and the
same environment.

**A stop that arrives during that shutdown wins.** A SIGTERM or a SIGINT, or a
stop from the Windows service manager, that comes in after the restart began to
shut down ends the process as a stop does, and the program is not run again.

**It is the same process.** Unix replaces the image of a running process rather
than starting another one, so the PID does not change, systemd and Docker see
nothing happen, nothing is started twice and there is no second instance to fight
over the port. The port is released before the image is replaced, because the
program that replaces it binds that same port a moment later. Replacing the
binary on disk and then restarting is what runs the new one: the file is read at
that moment.

**Windows has no exec.** There the restart ends the process, and a service comes
back because the service control manager starts it again: the process reports a
failure on the way out (exit code 1), and the registration `-install` writes
restarts the service 5 seconds after one, however many there have been that day.
A stop from `services.msc` or `sc stop`, and the uninstall below, report 0 and
stay down. A process that was started by hand does not come back. Both answers
carry `comes_back`, whether it comes back on its own, and `in_place`, whether it
comes back as the same process, so that the screen can say which of the three the
Tunnel Manager server is before anything is pressed, and `GET /api/restart`
answers that without doing anything.

**A Windows service registered by an earlier release stays down after a
restart.** The service control manager restarts a service that reported it
stopped with an exit code only where the registration says so, which
`sc qfailureflag tunnel-manager` shows as
`FAILURE_ACTIONS_ON_NONCRASH_FAILURES: TRUE`, and a registration made before this
release does not. Running `-install` again writes it, and so does an update
installed from the Update screen, since it runs `-install`. Until then
`comes_back` is `false` there and the screen says the service may stay down.

The sessions are held in memory, so they go with the process. The screen asks for
the login again once the service is back.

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

### If the server will not start

A setting that keeps the process from starting used to be a file you could edit.
It is in the database now, and the screen that would change it is served by the
server that will not start. `-reset-settings` is the way out.

```bash
./tunnel-manager -db <path> -reset-settings
```

It puts every setting back to its default, prints what it changed and exits. The
next start runs on the defaults, and the Settings screen is reachable again. A
local forward or a SOCKS5 proxy that opens the default API port is named in a
warning (`settings.default_port_held_by_forward` or
`settings.default_port_held_by_socks`), since the next start may listen on
another port.

**Only the settings go back.** The registered hosts, the service ports, the
account and the certificate are in the same database file and are left as they
are: nothing has to be registered again, and you log in with the password you
already have.

A stored set that does not pass the rules above says so and names this flag:

```text
fatal  failed to read the settings  {"error": "the stored settings are refused: invalid API port: 0.
       Start with -reset-settings to put every setting back to its default"}
```

A stored API port that another program holds does not keep the process from
starting: it starts on another port and names it in the log, see
[Settings](#settings). Any other failure to open the port, one below 1024
without the privilege for it for instance, still ends the start.

## Updates

The Update tab of Settings says what the Tunnel Manager server is running and what
the newest
release is, and it can install that release.

**What is read is the releases of this repository, and nothing else.** The
requests carry no credentials, because the repository is public; a request that
needed them would mean the release is not reachable the way an operator's
machine reaches it.

### Looking

The reading is taken on a timer, not when the screen is opened. Two people
opening the screen make no requests at all, and what they see is what the last
look found, with the time it was taken. The **Look now** button takes it again.

`update_check_enabled` turns the timer off and `update_check_interval_hours`
says how often it fires. Both take hold as they are saved: an interval changed
from a day to an hour does not wait out the day that was already running.

**A restart does not start the interval again.** The time of every look, by the
timer or by **Look now**, whether it read a release or failed, is kept in
`update-check.last` beside the database file, and a server that restarts counts
the interval from it. A server stopped every night still looks once a day with
the interval at a day; counted from every start, it would never look at all.
Where the file is not there, cannot be read or holds a time ahead of the clock,
the interval is counted from the start, and the first look is one interval
after it.

**What the last look found outlives a restart as well.** It is kept on the
second line of `update-check.last`, under the time, and read back at startup, so
the tab says after a restart what it said before it, with the time of that look:
the newest release, a failure, and the notes. Whether the release is newer is
worked out again against the version that is running then, so once an update
has put that release in place the tab says the version is up to date rather
than offering it again, and the notes are picked again for it. What is read back
never starts an install: [Installing without being asked](#installing-without-being-asked)
acts only on a look the loop has just made. A file that holds the time alone, as
one written by an earlier version does, has nothing to read back. One whose
second line cannot be read back is said in the log, and the tab says nothing
has been looked at yet until the next look.

**A check that failed is not the same as being up to date**, and the screen says
which of the two it is. A failure is kept and drawn as a failure rather than
leaving the last good answer standing.

**A tag that does not read as three numbers is never treated as newer.** The
comparison takes `v3.8.1` and `3.8.1` and nothing else: a tag with a suffix, a
tag with four parts and a tag that is a word all answer "cannot tell", which the
screen says and which never starts an install. An answer of newer is what
replaces the executable of a running service, so a version this does not
understand is not grounds for one.

### Release notes

Every look reads the release list as well as the newest release, one more
request, for the notes of the 30 newest releases. What is kept is the notes that
go with the answer: where a newer release is out, those of every release after
the one running up to it, newest first, since an update brings what each of them
brought; where the one running is the newest, its own. Drafts and prereleases
are left out, the notes of one release are cut after 32 KiB, and a version more
than 30 releases behind gets the notes of the 30 newest. `GET /api/update`
answers them as `notes`, each with `tag`, `published_at`, `body` and `url`, and
as an empty list where there are none.

The tab shows them in a **Changes** card under the versions: one fold for each
release with the newest open, or, where nothing is newer, one closed fold that
says what changed in the version running. The card scrolls on its own rather
than growing with the number of releases, and each fold ends with a link to the
release page on GitHub. The panel that asks before an install has a link that
closes it and opens the card. There is no card where there are no notes.

**The notes are shown as the release wrote them, in English,** whatever the
language of the page, and as text: headings, lists and the lists indented under
their items, fenced blocks of code, tables, **bold** and `code` are drawn, and
nothing in them is read as HTML. An http or https address, written bare, between
`<` and `>` or as `[text](address)`, is a link that opens in a new tab; one of
any other kind, `javascript:` among them, or one with a user name in it, stays
text.

A list that cannot be read leaves the notes out and nothing else. The newest
release is still read, compared and offered, and the log says why the notes are
missing. Versions that cannot be compared have no releases between them, and the
list is not asked for.

### Installing

The press is offered where the release is newer and where this process is what a
service registration starts. It takes the password of the account, the way the
uninstall does: it replaces the executable and ends with a restart that drops
every tunnel.

The release goes where that registration starts the executable, so an
installation put somewhere else with `-bin` is updated where it is.

**It is the same work `-install` does**, because it is `-install`: the program is
run again as a process of its own, with the flag. A process cannot replace its
own file and then run itself again, so the work is handed to one that has not.
The release is downloaded, checked against the `SHA256SUMS` the release
publishes once the signature over that file has been checked and its version
line has been found to name the tag, put in place, and the service manager
restarts the service. A release whose signature or version line does not match
stops the install. The development build is the exception: it does not
check the signature, says so under the version on the tab, and
`GET /api/update` answers it with `dev_build: true`. See [From source](#from-source).

**An update installs the release or nothing.** Where `-install` typed at a
terminal would put the running executable in place instead - a release made
before releases were signed, which carries no `SHA256SUMS.sig`, a release whose
`SHA256SUMS` has no version line, a release older than the version that runs, a
release with no `SHA256SUMS` or no line in it for this platform, a release that
cannot be read or downloaded - the update stops. Put in place, that executable is the
version the service already runs: the service would be stopped and started
again for nothing, the newer release would still be there, and the process the
restart started would find it again one interval later and start the same
install, so the service would go down and up for nothing once every interval.
The update stops before the service is stopped, so the service goes on
running the version it had, and the reason is on the Update tab (see below) and
in the report of the install: the journal on systemd, `logs/update-install.log`
beside the database file elsewhere. With nothing restarted, the loop under
[Installing without being asked](#installing-without-being-asked) looks again
one interval later, not at once.

**The answer says the install started and never that it finished.** The process
that would report the end is the one being restarted. The screen says so and
says to load the page again once the service is back, where the version in the
corner is what went through.

**An install that fails says why on the Update tab.** An install the service
started leaves the error it ended with in `update-install.problem` beside the
database file before it lets `install.lock` go. The service reads it once the
install is over, and `GET /api/update` answers it as `install_problem` until the
next install starts; the field is left out where there is nothing to say. The
page that pressed stops waiting as soon as the reason is there and draws the tab
with it, rather than waiting out the three minutes for a version that is not
going to change. An install that went through restarts the service, and the
process that answers after it has started no install, so the field is not there.
An install that fails after it has stopped the service starts the service again
on its way out, and the process that started it is gone by then. The process
that comes up reads the reason at startup instead, once the install has let
`install.lock` go. The restart ends every session, so the page that pressed
waits out the three minutes and loads again, and the reason is on the Update tab
once you log in again.

Where this program is running as something somebody started rather than as a
registered service, the press is not offered at all: `-install` would register
one, and nothing would start the process again afterwards. The screen says that
in place of the button, and `POST /api/update/install` answers `409`.

The call asks what the press is offered on. Where the last check found nothing
newer, found a tag that cannot be compared, failed, or has not run yet,
`POST /api/update/install` answers `409` with `update.nothing_newer` and
installs nothing. `-install` puts the newest release in place when it is the
version that runs as well, and turns to the running executable only when the
release is older or its tag cannot be compared, so a call that went through
there would put the version that runs in place again and take every tunnel down
to do so.

**One install is started at a time.** Once a press has handed an install over,
another press, and the loop under [Installing without being asked](#installing-without-being-asked),
is answered `409` with `update.install_running` and starts nothing until that
install is over: one that goes well ends with the restart, and one that is
refused or fails makes way for the next press. An install typed as `-install` at a
terminal holds the same lock (see [Installing as a service](#installing-as-a-service))
and is answered the same way. An install whose lock is still held after thirty
minutes, three times what the bounds on its steps add up to, is taken as over
and the log says so; a second `-install` is still refused by the lock itself.

**No install starts behind an uninstall.** Once an uninstall has got past its
password (see [Uninstall](#uninstall)), a press is
answered `409` with `update.uninstall_running` and the loop starts nothing. The
press is answered before its session or its token is looked at, since the
database they are checked against is being closed. An install let through then
would make the data directory again, register the service and start it, which
is an installation with no account in it.

### Installing without being asked

`update_auto_install` is off unless it is turned on. With it on, a release that
is read as newer is installed with nobody pressing anything. Turning it on asks
for the password of your account, the one **Install** asks for, see
[Changes that ask for the password of the account](#changes-that-ask-for-the-password-of-the-account).

**What it does when it acts is take the service down.** Every tunnel comes down
and is built again, at whatever hour the release appears. Whether that is
acceptable depends on what runs over those tunnels and who is relying on them at
the time, which is not something this program can work out, which is why the
default leaves it with the operator.

It is subject to everything above: a check that failed, a tag that cannot be
compared and a release that is not newer all leave it alone, and a machine
where tunnel-manager is not a registered service never reaches it.

**An exported configuration carries this setting.** A file exported from a
Tunnel Manager server that has it on turns it on wherever the file is taken in,
and the import asks for the password of the account where it is off; see
[Export and import](#export-and-import).

## Uninstall

The Service tab of the Settings screen uninstalls tunnel-manager. It stops every
tunnel, deletes the files tunnel-manager keeps and ends the process.
`POST /api/uninstall` is the same thing from a script.

> **Removing the encryption key cannot be undone.** The SSH password of every
> Host is encrypted with that key. A backup of the database taken beforehand does
> not help: the passwords in it stay unreadable, and every Host has to be
> registered again with its password once tunnel-manager is installed afresh.

| Removed | Removed as well where a service manager runs the process |
|---------|-----------------------------------------------------------|
| The database file, with the `-wal` and `-shm` files SQLite keeps beside it | The start at boot of the service, turned off first |
| The encryption key file | **The service entry**: the systemd unit, the LaunchDaemon plist or the Windows service |
| The initial password file, if it is still there | **The program file** the entry starts |
| The log file and the rotated log files beside it | **The data directory**, with whatever is left under it |
| What the updates leave beside the database file, where there is any: `update-install.problem`, `update-check.last` and `logs/update-install.log` | |

**A service installed with `-install` is left the way `-uninstall -purge` leaves
it**, and `-install` installs it again straight away. The pieces are the ones
`-uninstall` uses, with one difference: the service is not stopped, because the
process asking is the service, and it ends on its own a moment after the answer.

**A process started by hand or in a container keeps its program file and its
directories.** Nothing registered it, so nothing says the program file and the
directory the database is in belong to an installation: a run by hand may be a
build in a working copy, with its database in the directory it was started from.
Only the files in the left column go. A compose file is removed by hand.

The **password of the account is asked for again** and checked before anything is
touched. A session left open on an unattended screen is otherwise one press away
from this, and a password is the one thing a passer-by cannot supply. A wrong one
answers `401` and stops nothing.

**One uninstall runs.** Of the calls whose password opens the account, the first
goes on and every other one, sent beside it or in the seconds before the process
ends, answers `409` with `error_code` `uninstall.running` and stops nothing. The
place is taken only once the password has been checked, so a wrong password
never holds it: the right one sent after it, or at the same moment, still goes
through. Once one is under way, every `POST /api/uninstall` is answered `409`
before its session or its token is looked at, and so is one that carries
neither: the database they would be checked against is being closed.

**No uninstall runs beside an install.** While an install of an update started
from the Update tab or by the loop is running, or an `-install` typed at a
terminal holds the lock of the installation, an uninstall whose password opens
the account answers `409` with `error_code` `uninstall.install_running` and
stops nothing. The install goes on in a process of its own whatever happens to
this one, and what it does after the download is make the data directory again,
register the service and start it. Once the install has ended, with the restart
or without it, the uninstall goes through when it is asked again.

**No install starts behind an uninstall either.** The uninstall takes the lock
of the installation itself, in the same step it asks whether an install holds
it, and holds it until its process ends, so an `-install` typed at a terminal
while it runs is refused and touches nothing (see
[Installing as a service](#installing-as-a-service)). On Windows it lets the
lock go right before the service is taken off the system, since a file that is
held open keeps the data directory there until the next restart of the system. A
lock it cannot take for another reason than an install holding it is written to
the log as `uninstall.install_lock_failed` and the uninstall goes on without it:
an install cannot take that lock either.

The order matters and is fixed: the reconcile loop is stopped first, because it
is what starts tunnels again; then the tunnels come down, so no listener is left
behind on a remote host; then the database is closed and the files go; then the
service is taken off the system; then the answer is written; and the process ends
about three seconds later, so the browser has the time to receive it.

**The service is taken off the system** as the last step, after the files are
gone and before the answer:

| | Start at boot | Service entry | Program file |
|---|---------------|---------------|--------------|
| Linux | `systemctl disable tunnel-manager.service`, without `--now` | the unit file is removed and `systemctl daemon-reload` run | removed |
| macOS | `launchctl disable system/io.github.jollaman999.tunnel-manager` | the plist is removed. `bootout` is not used, since it would take the process down before the answer, so launchd holds the job with no process until the next boot; `-install` boots it out before it loads the new plist | removed |
| Windows | the start type of the service, set to disabled | `DeleteService`. A running service is marked for deletion, and the service control manager removes it once the process has ended | handed to Windows to delete at the next restart (`MoveFileEx`), since the image of a running process cannot be deleted |

The data directory is checked the way `-purge` checks it and is then removed with
everything under it. A directory that holds more than this installation - the
root of a disk, `/var/lib`, a home directory - is kept, and the reason is in the
answer.

What could not go is listed with the reason, and the rest goes all the same. The
one exception is the program file, which stays while the service entry does: it
is the program `-uninstall` is run with, and `-uninstall` is what removes an
entry that is left.

**The service manager does not start it again.** Until the entry is gone, and on
macOS and Windows until the process has ended, the service manager could start
tunnel-manager again a few seconds later on an empty database with a new initial
password. So the process ends the one way the entry `-install` writes is told to
leave down:

| | The process ends with | What the service entry says |
|---|-----------------------|-----------------------------|
| Linux | exit status 5 | `RestartPreventExitStatus=5` beside `Restart=always` |
| macOS | exit status 0 | `KeepAlive` with `SuccessfulExit` false: started again only after an exit that was not successful |
| Windows | the service reporting that it stopped, with exit code 0 | the restart actions, which apply to a crash and to a stop with an exit code other than 0, and not to this one |

On macOS this leaves down every exit with 0, not only this one: a process stopped
with `kill` (SIGTERM) ends its shutdown with 0 and stays down until
`launchctl kickstart` or the next boot. A failure, a crash and a `kill -9` are
still started again.

- **A service entry written by an earlier release may start it again** where the
  entry could not be removed. Those lines are in the entry from the release that
  wrote them on. Running `-install` again writes the current entry, and so does
  an update installed from the Update screen, since it runs `-install`.
- **Docker Compose starts the container again.** `restart: always` in the
  compose file starts it whatever it exited with, so run `docker compose down`
  once the uninstall is over.
- **On Windows, install again once the process has ended.** Until then the
  service entry still holds its name. The program file, and a data directory
  left for the next restart, are deleted at that restart by their paths, and
  `-install` takes those deletions back, so an install before the restart is
  not undone by it.

An uninstall pressed in the seconds a restart waits before it goes takes the
place of the restart: the process ends as an uninstall ends and does not run the
program again.

**A stop waits for an uninstall that is under way.** Where the process is asked
to stop, or a restart asked for earlier begins, while the uninstall is taking the
tunnels down or removing files, the process ends once the uninstall is over and
its answer has been written. It waits for up to 75 seconds from the stop, which is
under the 90 seconds the systemd unit gives a stop. Past that it writes
`shutdown.uninstall_timed_out` to the log and ends with what is left still there.
For a service `-install` registered, `-uninstall -purge` removes it, with `-db`
naming the database where the service entry is gone already; what a process
started by hand left is deleted by hand. Whatever kills the process sooner cuts
the uninstall off all the same: `docker stop` does so after 10 seconds unless it
is given a longer `-t`, and macOS 26 after 60 seconds, whatever the service entry
asks for.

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

A file that could not be removed is reported under `failed` with the reason and
is left on disk for you to deal with. It does not stop the rest, so one file that
cannot go does not leave the database and the key behind with it.

**The log file goes last, and is closed right before it goes.** Everything else
the uninstall did is in it until then, and what is logged after the close reaches
the console alone: the journal under systemd, nothing for a Windows service.
Windows does not delete a file that is open, and the open log file is what kept
it, and with it the data directory, behind. On Linux and macOS an open file is
removed all the same, and the close changes nothing that can be seen.

**On Windows a file some other program still holds open goes at the next
restart.** A viewer following the log or a virus scanner reading a file keeps it
there after the close. Such a file is handed to Windows to delete at the next
restart (`MoveFileEx`), listed under `removed` with `"at_reboot": true`, and so is
what is left of the data directory: `service.data_dir` is then
`removed_at_reboot`.

`service.state` says what became of the start at boot:

| `state` | Meaning |
|---------|---------|
| `disabled` | The service this process ran as no longer starts at boot. The three parts below say what became of the rest of it |
| `none` | No service manager ran this process. Nothing of a service was touched, and the program file and the data directory stay |
| `disable_failed` | It could not be turned off, or the service manager could not be asked whether this process is its service. `service.error` says why. In the second case there are no parts below and nothing of the service was touched: the next boot may start an empty installation with a new initial password, so run `-uninstall` |

`service.registration`, `service.executable` and `service.data_dir` are there
when this process was the service, each with the `path` it is about and a
`state`:

| `state` | Meaning |
|---------|---------|
| `removed` | It went. A service entry that went takes the start at boot with it, whatever `service.state` says |
| `removed_at_reboot` | On Windows, deleted at the next restart: the program file, and a data directory that still holds a file some other program keeps open |
| `failed` | It could not be removed. `error` says why; `-uninstall` removes what is left |
| `kept` | It was left on purpose, and `error` says why: the program file while the service entry is still there, or a data directory `-purge` would refuse as well |

## Calling the API from a script

**Every path under `/api` needs a session, and every request the session cookie
is sent with needs the key of the session as well, `GET` included.**

1. `POST /api/login` with the username and the password. Keep the cookie it
   sets. Over HTTPS it is named `__Host-tm_session`; over plain HTTP it is
   `tm_session`. The `__Host-` prefix is what tells a browser that the cookie
   belongs to this host alone, and a browser only takes that name from a
   cookie marked `Secure`, so a machine with HTTPS turned off is served the
   name without it. A cookie jar keeps whichever arrived, so a script that uses
   one does not have to know which. The session cookie is the one cookie the
   login sets.
2. Read `data.csrf_token` out of the answer. That is the key of the session,
   and the answer of the login is the only place it is handed out: it is in no
   cookie. Send it as an `X-CSRF-Token` header on **every** request, `GET`
   included.
3. Keep `data.device` of the answer as well, from one run to the next. It is
   the device value, in no cookie either, and sent as an `X-TM-Device` header
   on the next login it lets that login past a hold on the account: see
   [Failed sign-ins](#failed-sign-ins). The setup and `PUT /api/account` answer
   with a new one, which takes the place of the one kept.
4. A request that brings the session cookie without the key, or with a key that
   is not the one of that session, is answered `401 Authentication required`,
   the same as no session at all. `POST /api/logout` is the one call that takes
   the cookie alone.

**The key is what keeps the session cookie from being enough on its own.**
Cookies carry no port (RFC 6265, section 8.5): a browser sends the session
cookie to every port of the host name it reached Tunnel Manager by, so a service
on another port of that name reads it off the requests it gets. The key is not
in a cookie, and the screens keep it in the local storage of the browser, which
a browser keeps apart for every port, so that service gets a cookie that opens
nothing. A reload or a new tab on the same address stays signed in.

The same header stops cross site request forgery: another site making your
browser send a request with your cookies attached. That site cannot read the
answer of your login and cannot set the header.

**If a service you do not trust runs on the same host name, it still receives
the cookies and can set cookies of the same names**, and no cookie attribute
changes that: the `__Host-` prefix only keeps other host names and plain HTTP
from writing them. It cannot use the session, but it can sign the browser out
of it. Give Tunnel Manager a host name of its own in that case.

The server sends no `Access-Control-Allow-Origin` header at all. That is a rule
browsers apply to pages, not a check this server performs, so `curl`, scripts and
server to server calls are untouched; a page on another origin is not.

The example below is a complete session. It uses a cookie jar file: `-c` writes
the cookies the server sets, `-b` sends them back.

```bash
BASE=https://127.0.0.1:8888

# The certificate is the self-signed one, so curl is told where to find it. The
# Settings screen shows it as PEM; -k on every call skips the check instead.
# See [HTTPS and the certificate](#https-and-the-certificate).
export CURL_CA_BUNDLE=tm-cert.pem

# 1. Log in. -c stores the session cookie in cookies.txt, under the name it came
# back with. device.txt is the device value a run before this one kept, if any.
curl -s -c cookies.txt -X POST "$BASE/api/login" \
  -H 'Content-Type: application/json' \
  -H "X-TM-Device: $(cat device.txt 2>/dev/null)" \
  -d '{"username":"operator","password":"<your-password>"}' > login.json

# {"success":true,"data":{"setup_required":false,"csrf_token":"<token>","device":"<device value>"}}

# 2. Take the key of the session out of the answer, and keep the device value
# for the next run.
CSRF=$(python3 -c 'import json; print(json.load(open("login.json"))["data"]["csrf_token"])')
python3 -c 'import json; print(json.load(open("login.json"))["data"]["device"])' > device.txt

# 3. A read needs the cookie and the header.
curl -s -b cookies.txt -H "X-CSRF-Token: $CSRF" "$BASE/api/status"

# 4. So does a write.
curl -s -b cookies.txt -X POST "$BASE/api/host" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"address":"192.0.2.10","port":22,"user":"ubuntu","password":"<host-password>","description":"example"}'

curl -s -b cookies.txt -X POST "$BASE/api/service-port" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"service_address":"198.51.100.20","service_port":8080,"local_port":18080}'

# 5. Log out when the script is done.
curl -s -b cookies.txt -X POST "$BASE/api/logout" -H "X-CSRF-Token: $CSRF"
```

On the very first sign in, log in with an empty username and the initial
password, then finish the setup before anything else. `initial-password` sits in
the directory the database file is in.

```bash
curl -s -c cookies.txt -X POST "$BASE/api/login" \
  -H 'Content-Type: application/json' \
  -d "{\"username\":\"\",\"password\":\"$(cat initial-password)\"}" > login.json

CSRF=$(python3 -c 'import json; print(json.load(open("login.json"))["data"]["csrf_token"])')

curl -s -b cookies.txt -X POST "$BASE/api/setup" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"username":"operator","password":"<your-password>"}' > setup.json

# The device value the login answered with was signed under the initial
# password. Keep the one the setup answers with instead.
python3 -c 'import json; print(json.load(open("setup.json"))["data"]["device"])' > device.txt
```

What goes wrong, and what it looks like:

| Answer | What it means |
|--------|---------------|
| `401 Authentication required` | No session cookie was sent, the session has run out, or the request carried no `X-CSRF-Token` header or the wrong one. Send `data.csrf_token` from the login, or log in again. |
| `403 The account setup is not finished...` | The account still has no username. Call `POST /api/setup` first. |
| `401 Invalid username or password` | The login was refused. It does not say which of the two was wrong, on purpose. |
| `400 The settings are refused: ...` | A setting broke one of the rules above. Nothing was stored. |
| `400 The field ip was renamed to address. Send address instead` | The body still names a field by the name it had before v3.14.0 (`ip`, `service_ip` or `target_ip`), and `error_code` is `request.field_renamed`. Nothing was stored. |
| `401 The password does not open this account` | The uninstall carried the wrong password. Nothing was stopped and nothing was removed. |
| `409 Another uninstall is already under way...` | Another uninstall got past its password first, and `error_code` is `uninstall.running`. This one stopped nothing and removed nothing; the other one ends the process a few seconds later. |
| `409 An install of an update is running...` | The uninstall was asked for while an install of an update runs, and `error_code` is `uninstall.install_running`. It stopped nothing and removed nothing. The install restarts the service at its end; ask again once the page answers. |

Every answer has the same shape: `{"success":true,"data":...}` or
`{"success":false,"error":"..."}`. An answer that says no carries two fields
more: `error_code` names the refusal, and `error_args` holds the values its
sentence was written with, under the names the sentence uses, and is left out
when there are none. `error` is the English sentence whatever language the
screen is in, so a script that has been reading it goes on working; the code is
what the screen translates, and what a script should match on rather than the
words.

```json
{
  "success": false,
  "error": "No such service port: 99",
  "error_code": "assignment.service_port.not_found",
  "error_args": { "ids": "99" }
}
```

### With an API token

A script that runs on its own, a monitoring check or a deployment, does not have
to keep a password and a cookie jar. **Make an API token on the Settings screen
and send it as `Authorization: Bearer <token>`.** A request that carries one needs
no session cookie and no `X-CSRF-Token`: a browser never adds that header by
itself, so a request that has it was written by something that holds the token.

The token is shown once, when it is made. What the Tunnel Manager server keeps is
its SHA-256, so a lost token cannot be shown again; revoke it and make another.

A token reaches only the routes of the scopes it was made with:

| Scope | What it opens |
|-------|---------------|
| `read` | Every `GET` but `GET /api/account`. Ticked by default |
| `hosts` | `POST /api/host`, `PUT` and `DELETE /api/host/:id` |
| `tunnels` | The `POST`, `PUT` and `DELETE` of `/api/service-port`, `PUT /api/host/:id/service-port`, `POST /api/host/:id/reconnect`, and the `POST`, `PUT` and `DELETE` of `/api/host/:id/local-forward` |
| `host-keys` | `POST /api/host/:id/host-key`, `POST /api/host-key` |
| `settings` | `PUT /api/settings`, `POST /api/settings/alert/test-webhook`, `POST /api/settings/alert/test-smtp`, `POST /api/certificate/renew`, `PUT /api/certificate`. Sending the alerts somewhere new needs `read` as well |
| `transfer` | `/api/export/*`, `/api/import/*`. `POST /api/import/settings` needs `settings` as well |
| `operations` | `POST /api/restart`, `/api/update/check`, `/api/update/install`, `/api/uninstall`, `/api/logs/clear` |

**`POST /api/import/settings` needs both `transfer` and `settings`.** The file is
sealed with a password the sender picks and the account password is asked for
only where the file leaves the Tunnel Manager server less protected, so with
`transfer` alone a token could change every other setting `settings` guards by
importing a file it made itself. A token that lacks either is answered
`403` with the scope it lacks.

**A token without `read` cannot send the alerts somewhere new.** An alert
carries the address, the SSH port and the id of a Host, the port the forward
opens and the last error it failed with, which is what `read` guards. So a
`PUT /api/settings` or `POST /api/import/settings` that sets `alert_webhook_url`
or `smtp_host` where none was or replaces it, changes `smtp_port` while
`smtp_host` stays, adds an address to `smtp_to`, or sets `smtp_from` where none
was or replaces it needs `read` as well. `smtp_from` counts because a mail
server that cannot deliver an alert may send a report back to the sender with
the alert in it. An address that differs only in upper and lower case is
another address, and spaces round it are not a change. Without `read` the
change is answered `403` under
`auth.token.scope_missing` with `read` as the scope, before the account password
is asked for, and nothing in the body is stored. Removing a webhook, a mail
server, a recipient or the sender, sending one again as it is stored, and every
other setting need no `read`, and a session is not held to any of this. The two
test buttons are held to the same rule for what they test: `test-webhook` to
`alert_webhook_url`, and `test-smtp` to `smtp_host`, `smtp_port`, `smtp_to` and
`smtp_from`. A test alert names no Host, but the reason a failed test answers
with says what listens where it went, and the sender is where the mail server
sends what it could not deliver; a test of the stored places needs no `read`.

No scope opens `GET` and `PUT /api/account`, `/api/token`, `POST /api/setup` or
`POST /api/logout`: a token cannot read or change the credentials, make another
token or turn itself into a session. The calls that ask for the account password again,
the uninstall among them, still ask for it with a token.

**A token without `read` is not handed by a change what it would have to read.** The
answer to a change is otherwise the row or the settings as the change left them,
which carry what the request did not send, so a token could read every Host with
`PUT /api/host/:id` and an empty body while `GET /api/host/:id` refuses it. To a
token made without `read`, `POST /api/host`, `PUT /api/host/:id`,
`POST /api/host/:id/host-key`, `POST /api/service-port` and
`PUT /api/service-port/:id` answer `data` with the `id` alone,
`POST /api/host/:id/local-forward` and `PUT /api/host/:id/local-forward/:number`
with `host_id` and `number` alone, and `PUT /api/settings`,
`POST /api/import/settings`, `PUT /api/host/:id/service-port`,
`POST /api/host/:id/reconnect`, `POST /api/update/check`, `POST /api/update/install`,
`POST /api/restart` and `POST /api/logs/clear` with no `data`. A fingerprint sent to
`POST /api/host/:id/host-key` or `POST /api/host-key` that is not the one waiting
is refused under the same `host.host_key.fingerprint_changed` and status, but
`error_args.waiting` carries a phrase named by `error_args.waiting_code` in place
of the fingerprint: the keys waiting are a read, and the comparison is there so
that a key is approved only by someone who has seen it. A port that a local
forward or the SOCKS5 proxy of another Host opens, asked for by `POST /api/host`,
`PUT /api/host/:id`, `POST /api/host/:id/local-forward`,
`PUT /api/host/:id/local-forward/:number`, `PUT /api/settings` or
`POST /api/import/settings`, is refused under the same code and status, but
`error_args.host` names that Host by its id and not by its address, and of a local
forward `error_args.target` carries a phrase named by `error_args.target_code` in
place of where it reaches. In `data`, `host_address`, `target_address` and
`target_port` are left empty, and the number, the Host id and the ports, which the
forward or the proxy is moved with, stay. A `DELETE /api/host/:id` refused under
`host.delete.used_as_jump` names the Hosts that go through it by their ids in
`host_ids` alone: `error_args.hosts` carries a phrase named by
`error_args.hosts_code` in place of their addresses, and `data` carries each with
its `id` alone, `address` and `port` left empty. A test of the stored webhook or mail
server with `POST /api/settings/alert/test-webhook` or
`POST /api/settings/alert/test-smtp` that fails is answered `502` under the same
`settings.alert_test.failed`, but `error_args.reason` says only what sort of
failure it was, named by `error_args.reason_code`: `settings.alert_test.reason.`
followed by `refused`, `timed_out`, `no_route`, `name_not_resolved`, `tls`,
`status`, `reply` or `withheld`, with the status the webhook answered or the code
the mail server replied with in `error_args.status`. The address and the port a
dial failed on, the one a webhook redirected to among them, the recipients and
what a certificate or the server said name where the alerts go, which
`GET /api/settings` keeps from that token. A `POST /api/logs/clear` that could not
empty the file is answered `500` under the same `logs.clear.failed`, but
`error_args.path` and `error_args.reason` carry phrases named by
`error_args.path_code` and `error_args.reason_code` in place of where the log file
is and what the system said about it. `error_args.reason` likewise carries a phrase
named by `error_args.reason_code` when `PUT /api/settings` or
`POST /api/import/settings` is refused over a key file path that is already taken,
when `POST /api/update/check` fails and when `POST /api/update/install` cannot start
the install: the reason names the data directory, the executable, or the proxy or
the name server the way out goes through. It is in the log. The change is made the same way either
way, and a session and a token with `read` are answered with the whole of it.

A token lives 30, 90 or 365 days, or never runs out; 90 is the default. **Changing
the username or the password of the account revokes every token**, see
[Changing the username and the password](#changing-the-username-and-the-password),
so a script needs a new token after either. A change made with a token is logged
under its name.

```bash
TOKEN=tm_...

# A read needs the read scope.
curl -s -H "Authorization: Bearer $TOKEN" "$BASE/api/status"

# A change needs the scope of its area, and no X-CSRF-Token.
curl -s -X POST "$BASE/api/host" \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"address":"192.0.2.10","port":22,"user":"ubuntu","password":"<host-password>"}'
```

The tokens are made, listed and revoked with `POST`, `GET` and
`DELETE /api/token` as well, by a session. `POST /api/token` takes `name`,
`scopes`, `expires_in_days` and `account_password`, the password of the account
asked for again: a token opens what its scopes open with no password in front of
it for as long as it lives, so an open session alone is not enough to make one.
An empty `account_password` is refused with `400`, one that does not open the
account with `401`, and too many of those with `429`, the same counters the login
uses.

```bash
curl -s -b cookies.txt -X POST "$BASE/api/token" \
  -H "X-CSRF-Token: $CSRF" -H 'Content-Type: application/json' \
  -d '{"name":"monitoring","scopes":["read"],"expires_in_days":90,"account_password":"<the password of your account>"}' |
jq -r '.data.token'
```

| Answer | What it means |
|--------|---------------|
| `401 The API token is not one this server made, or it was revoked` | The token is wrong or was revoked. Wrong tokens count against the address they came from, the way failed logins do, and five in a quarter of an hour hold that address for five minutes: its logins and its wrong tokens are answered `429`. A token that is found is never counted and never held, whatever the address has piled up. |
| `401 The API token ran out at ...` | The token has expired. Make a new one. |
| `403 The API token was not made with the ... scope` | The route needs a scope the token does not have. |
| `403 ... cannot be reached with an API token` | The route is one no token reaches. Use a session. |

### Metrics

**`GET /api/metrics` answers in the Prometheus text format**, so Prometheus,
telegraf and anything else that reads that format can scrape it as it is. It is
a read like any other: a token with the `read` scope reaches it, and so does a
logged-in browser.

| Metric | What it says |
|--------|--------------|
| `tunnel_manager_info{version}` | The version, always `1` |
| `tunnel_manager_forwards{kind,status}` | How many running forwards are in each status. `kind` is `service_port`, `local_forward` or `socks`. Over the first two, `connected`, `reconnecting`, and `error` together with `jump_host_disabled`, add up to the counts `GET /api/status` answers with |
| `tunnel_manager_forwards_desired{kind}` | What should be running as of the last reconcile pass: `desired_tunnels` of `GET /api/status`, by kind |
| `tunnel_manager_forward_up{kind,host,host_id,local_port,remote}` | `1` for a running forward that is connected, `0` for one that is not. One series per running forward; one that is switched off has none |
| `tunnel_manager_forward_retries{kind,host,host_id,local_port}` | How many times that forward has retried since it last connected |
| `tunnel_manager_host_keys_waiting{reason}` | Hosts waiting for a host key approval, `unapproved` or `mismatched` |
| `tunnel_manager_host_info{host,host_id,description}` | The description of each Host, always `1`, to join on `host_id` |

`host` is the address of the Host and `host_id` is its id. Two Hosts can share an
address and differ by SSH port, so join and group on `host_id`. Upgrading from a
version without `host_id` adds the label to these three metrics, so their series
start again under the new label sets; a query that filters on `host` works as
before.

The certificate is the self-signed one unless you registered your own, so give
the scraper the PEM from the Settings screen. It is made out to `localhost`, the
host name of the machine and the addresses of its interfaces, so scrape it by
one of those. A Prometheus `scrape_config`:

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

And telegraf:

```toml
[[inputs.prometheus]]
  urls = ["https://192.0.2.10:8888/api/metrics"]
  bearer_token = "/etc/telegraf/tunnel-manager.token"
  tls_ca = "/etc/telegraf/tunnel-manager.pem"
```

## OpenAPI and the Swagger UI

**Open `https://<this server>:8888/ui/api-docs/` in a browser.** Every call in
the tables below is on that page, with the fields it takes and the answers it
gives, and the **Try it out** button on each of them sends a real request to
this server.

The page comes out of the binary, the way the screens do. Nothing is fetched
from the network to draw it, so it comes up on a machine that reaches this
server and nowhere else. It needs no session of its own: what it shows is the
same on every machine and is in the reference you are reading. It is the
calls it sends that need one.

**Those calls are the real thing.** `POST /api/uninstall` on that page uninstalls
tunnel-manager and `DELETE /api/host/{id}` deletes the Host. There is nothing
practising behind the button.

### Logging in on that page

**A browser already logged in to the screens is logged in here too.** The page
is served from the same address as the screens, so the browser sends it the same
session cookie, and the page reads the key of the session from where the screens
keep it and puts it on every call it makes to this server as an `X-CSRF-Token`
header, `GET` included. The device value the screens keep goes along as an
`X-TM-Device` header, so a login sent from the page is let past a hold on the
account the way one from the screens is. Nothing has to be pasted.

Otherwise, find `POST /api/login`, press **Try it out**, put your username and
password into the body and press **Execute**. The browser keeps the cookie the
answer sets, and the page keeps the `data.csrf_token` and the `data.device` of
the answer where the screens keep theirs, so every call after it goes out with
the key, and the screens in another tab are signed in with the same session.
The setup and `PUT /api/account` sent from the page keep the device value they
answer with the same way. `POST /api/logout` from the page drops the key again
and leaves the device value.

A key pasted into **Authorize** at the top of the page is sent in place of the
one the page keeps, on the calls that declare it. A call that goes out without a
key that matches the session comes back `401 Authentication required`, which is
the same refusal a script gets for the same reason. See
[Calling the API from a script](#calling-the-api-from-a-script).

### The description file

The page is drawn from a description of every path under `/api`. It is OpenAPI
2.0, generated from the source, committed, and built into the binary, so these
two are the same file:

| Where | What to read |
|-------|--------------|
| In the repository | `internal/web/static/openapi.json` |
| From a running server | `https://<this server>:8888/ui/openapi.json` |

```bash
curl -sk https://127.0.0.1:8888/ui/openapi.json > openapi.json
```

That one needs no session either. A test in this repository fails when a route
is registered that the description does not carry, and when the description
carries one no route answers, so the two do not drift apart quietly.

### Putting it into a tool

**Postman**: *Import*, then the file. Every call arrives as a request in a
collection. **Insomnia**: *Import From*, then *File*. Neither of them carries
the login. Call `POST /api/login` first and the cookies stay in the client from
then on; on every call, add the `X-CSRF-Token` header with the key that login
answered with. The description declares that header as an API key named
`CSRFToken`, so a tool that reads security definitions gives you a field to put
it in. To be let past a hold on the account, send the `data.device` of an
earlier login as an `X-TM-Device` header on the login.

**Generating a client**: `openapi-generator` reads the file as it stands.

```bash
openapi-generator-cli generate -i openapi.json -g python -o ./client
```

What comes out knows the paths, the bodies and the answers. It does not know
that the session lives in a cookie and a header, so turn on the cookie jar of
whatever HTTP library it was generated against and add the `X-CSRF-Token` header
to every call, or every call after the login is answered `401`.

## API endpoints

Everything under `/api` requires a session, except `POST /api/login` and
`GET /api/setup`. Every request the session cookie is sent with requires the
`X-CSRF-Token` header as well, `GET` included, except `POST /api/logout`. A
request with an API token needs neither, see
[With an API token](#with-an-api-token).

### Paging

`GET /api/host`, `GET /api/service-port` and `GET /api/status` answer one page
at a time. A list that answers with everything grows with what is stored: the
answer, the memory it is built in and the screen that holds it grow with the
number of rows, none of which is looked at at once.

| Parameter | Default | What it takes |
|-----------|---------|---------------|
| `page` | `1` | The page, counted from 1. Below 1 is read as 1, and a page past the last one is answered with the **last page** rather than refused |
| `size` | `10` | How many rows a page holds. One of `10`, `20`, `30`, `50` and `100`; anything else is refused with `400` |

A page past the end is not an error because rows are deleted while a screen is
open: the page a client sits on can be gone by the time it asks again, and an
error there would leave that screen empty where the rows that are left belong. A
list with nothing stored is page 1 with an empty `items`.

`size` is taken from that list rather than as any number, because a size a
request can pick freely is a way to ask for every row in one answer, which is
what the paging is here to prevent.

**`/api/host` and `/api/service-port` changed shape.** `data` used to be the
array of rows and is now an object carrying the page:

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

`items` is the page, `total` is how many rows there are in all, and `page` and
`size` are what was answered, which is not always what was asked for. A client
reading `data[0]` reads `data.items[0]` now.

`GET /api/host/:id/local-forward` answered every local forward of the Host as
that array too, and takes `page` and `size` and answers in this shape now, see
[The local forwards of a Host](#the-local-forwards-of-a-host).

`/api/status` was an object already. `tunnels` is one page of the status rows
now, both sorts of forward in the one list, and `page` and `size` stand beside
it, while **the counts are over every row and not over the page**: they say what
the Tunnel Manager server is doing, not what is on the page being looked at.

```bash
# The second page of twenty Hosts, and the last page of the status rows: a page
# past the end comes back as the last one, so a large number asks for it.
curl -s -b cookies.txt -H "X-CSRF-Token: $CSRF" "$BASE/api/host?page=2&size=20"
curl -s -b cookies.txt -H "X-CSRF-Token: $CSRF" "$BASE/api/status?page=99999&size=10"
```

### Searching

**`q` narrows the same three lists to the rows that hold a text.** No `q`, or an
empty one, narrows nothing. ASCII letters match in either case, a port is
matched as the text it is written as, so `22` finds a Host on `2222`, and `%`
and `_` are taken as written rather than as wildcards. The search boxes above
the Hosts, Service Ports and Status screens send it.

| List | What `q` is looked for in |
|------|---------------------------|
| `GET /api/host` | The address, the user, the description and the SSH port |
| `GET /api/service-port` | The service address, the service port, the local port and the description |
| `GET /api/status` | The address and the description of the Host, and the opened and reaches addresses of the row |

The page is cut from the rows that match, so `total` on the first two and
`total_rows` on the status are counts of what matched. The four counts of
`GET /api/status` stay over every row.

```bash
curl -s -b cookies.txt -H "X-CSRF-Token: $CSRF" "$BASE/api/host?q=example&page=1&size=20"
```

### Account

| Method | Path | What it does |
|--------|------|--------------|
| `POST` | `/api/login` | Takes `username` and `password`, and the device value of an earlier login in `X-TM-Device`, sets the session cookie, answers with `setup_required`, `csrf_token`, the key of the session, and `device`, the device value. Neither is in a cookie |
| `POST` | `/api/logout` | Drops the session and expires the session cookie. Needs no `X-CSRF-Token`. The device value the client keeps goes on holding |
| `GET` | `/api/setup` | Says whether the account still needs its username and password. Answers without a session, for the login screen |
| `POST` | `/api/setup` | Sets the username and the password once, on the account that still needs them, and answers with a new `device` under them |
| `GET` | `/api/account` | What the account is called |
| `PUT` | `/api/account` | Takes `current_password` and `username`, `new_password` or both, changes them, signs out every other session and revokes every API token, and answers with a new `device` |

### Hosts

| Method | Path | What it does |
|--------|------|--------------|
| `POST` | `/api/host` | Creates a Host. `enabled` is optional and a Host that does not say is enabled, and `bind_scope` is what the assignments this request makes are opened to |
| `GET` | `/api/host` | One page of the Hosts, oldest first. Takes `page` and `size`, see [Paging](#paging), and `q`, see [Searching](#searching), or `ids` for the Hosts a list of ids names |
| `GET` | `/api/host/:id` | Reads one Host |
| `PUT` | `/api/host/:id` | Updates a Host. Every field is optional; `enabled` false stops its tunnels |
| `DELETE` | `/api/host/:id` | Deletes a Host, the assignments naming it, its local forwards and its jump route. A Host on the jump route of another is refused with `409` |
| `GET` | `/api/host/:id/service-port` | One page of the service ports with the assignments of this Host laid over them, see [The service ports a Host carries](#the-service-ports-a-host-carries) |
| `PUT` | `/api/host/:id/service-port` | Adds and removes assignments of this Host |
| `GET` | `/api/host/:id/local-forward` | One page of the local forwards of this Host with their status, see [The local forwards of a Host](#the-local-forwards-of-a-host) |
| `POST` | `/api/host/:id/local-forward` | Adds a local forward to this Host |

The body of a create and of an update takes these fields.

| Field | On create | On update |
|-------|-----------|-----------|
| `address`, `port`, `user` | Required. `address` is a host name or an IP address | Optional; what is left out stays as it is |
| `private_key` | The text of a PEM private key file. Optional if a `password` is given | An empty or missing value keeps the stored key. A key that is sent replaces the stored key and its passphrase together |
| `key_passphrase` | Required only for a key that is protected by one | Sent with the key it belongs to. On its own, without `private_key`, it is refused |
| `password` | Optional if a `private_key` is given | An empty or missing value keeps the stored password |
| `bind_scope` | Optional. `loopback` or `wildcard`, and left out or sent empty it is the wildcard | Not read. A Host holds no scope; the scope of one assignment is changed through `PUT /api/host/:id/service-port` |
| `description`, `enabled` | Optional | Optional |
| `assign_all_service_ports` | Optional. Left out, and the Host is given every service port that is stored. Send it as false to register a Host that carries none | Not read. What a Host carries is changed through `PUT /api/host/:id/service-port` |
| `socks_enabled`, `socks_port` | Optional. `socks_port` is required when `socks_enabled` is true | Optional; what is left out stays as it is |
| `socks_bind_scope` | Optional. `loopback` or `wildcard`, and left out or sent empty it is `loopback` | Optional; left out or sent empty, the stored scope stays. A Host stored with no scope keeps that only while its proxy runs before and after the change, and is stored on `loopback` otherwise |
| `socks_allowed_sources` | Optional. Empty lets every address in | Optional; left out, the stored list stays, and sent as `""` it lets every address in |
| `jump_host_ids` | Optional. The ids of the registered Hosts to use as jump hosts, in order, at most 8. Left out or `[]`, the Host is reached directly | Optional; left out or `null`, the stored route stays, and `[]` takes it away |
| `account_password` | Not read | The password of **this account**, not of the Host. Asked for on a change of `address`, `port` or `jump_host_ids` of a Host that has no approved host key and carries a password or a private key, see below |

A create that carries neither a key nor a password is refused, and so is a key
that cannot be used. The refusal says which of them it is: that the value is not
PEM, that the key is protected by a passphrase that was not sent, or that the
passphrase does not open the key. Nothing is stored in any of those cases.

**No answer ever carries `private_key`, `key_passphrase` or `password`**, this
one included. What was stored is confirmed by the Host connecting, which the
status says.

**`bind_scope` is what the assignments this one request makes are opened to**,
the batch of them, and it is read nowhere else. A Host is registered before
anything has been said about its service ports one at a time, so the one answer
given here is what the whole batch starts on. Where the request sends
`assign_all_service_ports` as false no assignment is made and the field decides
nothing. It takes `loopback` or `wildcard` and nothing else, a third word is
refused with `400`, and left out it is the wildcard, which is what every forward
asked for before any of this existed.

The Host itself holds no scope, so `PUT /api/host/:id` does not take the field
and no answer carries it. `socks_bind_scope` is a different thing: it is where
the SOCKS5 proxy of the Host is opened on the Tunnel Manager server. What one assignment is opened to afterwards is read
and changed through
[the service ports a Host carries](#the-service-ports-a-host-carries), and what
the two scopes mean is in [Assignments](#assignments).

Moving an assignment to another scope rebuilds the tunnel of that assignment
alone, because the scope is part of what a tunnel is built from. The other
assignments of the same Host are left running.

```bash
# A Host that is logged in to with a key. The key is sent as the text of the
# file, so the newlines in it have to survive: this reads the file with jq.
jq -n --arg key "$(cat ~/.ssh/id_ed25519)" \
  '{address:"192.0.2.10",port:22,user:"ubuntu",private_key:$key,description:"example"}' |
curl -s -b cookies.txt -X POST "$BASE/api/host" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  --data-binary @-
```

**The SOCKS5 fields are what the proxy of the Host is built from**, see
[A SOCKS5 proxy on a Host](#a-socks5-proxy-on-a-host). A proxy switched on
without a port, or with allowed addresses that do not read, is refused with
`400`. One switched on or moved to a port that the proxy of another Host, a
local forward or this server holds is refused with `409`. Nothing is stored in
either case. Every answer that carries a Host carries the four fields as they
are stored, `socks_bind_scope` as a word every time, `socks_status` and
`socks_last_error` with `socks_last_error_code` and `socks_last_error_args`,
which name its sentence the way `last_error_code` and `last_error_args` do, see
[Reading the tunnel status](#reading-the-tunnel-status), and `socks_jump_seq`,
`socks_jump_host_id` and `socks_jump_reason`, which say where on its jump route
the proxy stopped, see [A jump route](#a-jump-route). `socks_open_reach` says which of the two
addresses of `socks_bind_scope` the running proxy opened, see
[Which half of a local forward or proxy opened](#which-half-of-a-local-forward-or-proxy-opened).
`socks_connections` is how many SSH connections the running proxy holds, and 0
while none runs, see [Local forwards](#local-forwards).

```bash
# Switch on the SOCKS5 proxy of Host 3 on port 1080, for two sources only.
curl -s -b cookies.txt -X PUT "$BASE/api/host/3" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"socks_enabled":true,"socks_port":1080,"socks_allowed_sources":"203.0.113.0/24, 198.51.100.7"}'
```

**`jump_host_ids` is the jump route of the Host**, see
[A jump route](#a-jump-route). Every answer that carries a Host carries it, `[]`
for a Host reached directly. A route is refused with `400`, and nothing is
stored, when it names a Host that is not registered (`host.jump.unknown`), the
Host itself (`host.jump.self`), one Host twice (`host.jump.repeated`) or more
than 8 Hosts (`host.jump.too_many`). A disabled Host is taken, and the route
waits for it to be enabled again.

```bash
# Reach Host 5 through Host 2 and then Host 3.
curl -s -b cookies.txt -X PUT "$BASE/api/host/5" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"jump_host_ids":[2,3]}'
```

**Moving a Host that has no approved host key asks for the password of the
account.** Where a Host carries a stored password or private key and trusts no
host key yet, an update that changes `address`, `port` or `jump_host_ids` is
refused unless it carries `account_password`: with `400` under
`host.update.account_password.required` when that is left out or empty, with
`401` under `host.update.account_password.wrong` when it does not open the
account, and with `429` after too many of those, on the counters the login uses.
Nothing is stored in any of those cases. The first key a server presents is
approved on the session alone, see [Host keys](#host-keys), so without this a
session could point the Host at a server of its own, approve the key of that
server and have the tunnel log in to it with the stored password. A jump host is
on the path the login travels and can answer in place of the Host, so the route
counts as the address does. A value sent again as it is stored is not a change,
and a Host that trusts a key, or carries no login, is not asked.

```bash
# Move Host 4, which has not had a host key approved yet, to another address.
curl -s -b cookies.txt -X PUT "$BASE/api/host/4" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"address":"192.0.2.20","account_password":"<the account password>"}'
```

**A Host on the jump route of another is not deleted.** The delete is refused
with `409` under `host.delete.used_as_jump`: `error_args` names the Hosts that
use it as a jump host in `host_ids` and `hosts`, and `data` carries them as
`[{"id":..., "address":..., "port":...}]`, so that a screen can point at the
rows. A token made without `read` is told the ids alone, see
[With an API token](#with-an-api-token). Take it off those routes first.

**Two Hosts may share an address on different SSH ports**, since the same
private address is a different machine behind each Host it is reached through.
A create or an update that puts a Host on the address and the SSH port of
another is refused with `409` under `host.address.taken`, with `address`,
`port` and `host_id`, the Host that holds them, in `error_args`. The addresses
are compared without regard to case or to how an IP address is written, so
`2001:DB8::1` and `2001:db8:0::1` are one address, as are `Example.com` and
`example.com`.

**`ids` reads the Hosts a list of ids names in one request**, which is how the
screens read the Hosts on the routes they draw. It takes up to 1000 positive
whole numbers separated by commas. Every one of them that is registered is
answered on one page, in the order of their ids, with `page` and `size` left
unread; an id that is not registered is left out, and `q` narrows them as it
narrows the list. `ids` written more than once, as `?ids=2&ids=3`, is read as
one list of every value it is written with, and the 1000 are counted over all
of them before an id named twice is read once, so an id named twice counts
twice. A value that is not such a list is refused with `400` under
`host.list.ids_invalid`.

```bash
curl -s -b cookies.txt -H "X-CSRF-Token: $CSRF" "$BASE/api/host?ids=2,3"
```

### The service ports a Host carries

**`GET /api/host/:id/service-port` answers one page of the service ports with
`assigned` on each of them**, saying whether this Host carries it. The page is
taken over the service ports and not over the assignments, and ordered by id the
way `GET /api/service-port` is, so a row sits on the same page of both lists
whether the Host carries it or not. It takes `page` and `size`, see
[Paging](#paging). A Host that is not there is answered with `404` rather than
with every service port and nothing assigned, which is what a Host carrying
none looks like.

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

`bind_scope` on a row is what the assignment of this Host is opened to. It is
**empty on a row this Host does not carry**: the scope is held by the assignment,
so a service port that is not assigned has none, and the row the screen would
make starts on the wildcard until something else is chosen. `enabled` is whether
the tunnel of the assignment runs, and is false on a row this Host does not
carry.

**`PUT /api/host/:id/service-port` takes a change and not the whole set.** The
list is served a page at a time, so a client holds one page and knows nothing of
the rows on the pages it has not read; a whole set sent from there would name
that page alone, and every assignment outside it would be deleted by a request
meant to tick one box.

```bash
curl -s -b cookies.txt -X PUT "$BASE/api/host/1/service-port" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"add":[1,3],"remove":[2],"rescope":[1],"bind_scope":"loopback"}'
```

```json
{ "success": true, "data": { "added": 2, "removed": 1, "rescoped": 1, "switched": 0 } }
```

| Field | What it does |
|-------|--------------|
| `add` | The service ports to give this Host. A new assignment is written on `bind_scope` |
| `remove` | The service ports to take away from it |
| `rescope` | The assignments to move to `bind_scope`, named the same way. An id this Host does not carry moves nothing |
| `bind_scope` | `loopback` or `wildcard`, and left out it is the wildcard. It is what the rows in `add` are written on and what the rows in `rescope` are moved to |
| `switch` | The assignments to switch to `enabled`, named the same way. An id this Host does not carry switches nothing, and so does a request that leaves `enabled` out |
| `enabled` | Whether the rows in `add` run, and what the rows in `switch` are switched to. Left out, the rows in `add` run and nothing is switched |

**An assignment that is already there is left on the scope it holds unless
`rescope` names it.** That is why the two are separate lists. Read the other way,
a client that ticks a box which was ticked already, or one written before any of
this existed, would widen to the wildcard an assignment somebody had pinned to
the loopback, and reach handed out by a request that did not mention it is the
one thing this must not do. `add` widens nothing; the bulk apply on the screen
fills `rescope` from what was ticked, so a row you did not tick is left alone.

**An assignment can be switched off without being taken away.** It stays
assigned, with its scope, and runs no tunnel; switching it on again brings the
same tunnel back. It is there for the API alone: the panels on the screen take
an assignment away and give it again rather than switch it. Like the scope, it
is changed only for the rows `switch` names, so a request that adds a service
port already assigned does not start a tunnel somebody paused.

```bash
# Pause service port 3 on Host 1 without taking it away.
curl -s -b cookies.txt -X PUT "$BASE/api/host/1/service-port" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"switch":[3],"enabled":false}'
```

`added`, `removed`, `rescoped` and `switched` count the rows and not the
request: a service port that is already assigned is asked for again without a
row being written, one that is not assigned is removed without a row going, and
an id in `rescope` or `switch` that names an assignment this Host does not carry
changes nothing. All four lists are optional and a request that changes nothing
is answered, not refused.

| What was sent | What happens |
|---------------|--------------|
| The same service port in `add` and in `remove` | `400`, naming it. Which of the two would win is a guess at what the request meant, and what it decides is whether a tunnel runs |
| A service port id that is not stored | `400`, naming it. Nothing is written |
| A `bind_scope` that is neither `loopback` nor `wildcard` | `400`, naming the field. Nothing is written |
| A Host id that is not stored | `404` |

The whole of the change lands or none of it does, and the reconcile loop is
woken once it is committed, so the tunnels follow within the moment.

### The Hosts that carry a service port

**`GET /api/service-port/:id/host` is the same list from the other side**: one
page of the Hosts, ordered by id the way `GET /api/host` is, with `assigned` on
each saying whether that Host carries this service port. It takes `page` and
`size`, see [Paging](#paging), and a service port that is not there is answered
with `404`. It is what the **Hosts** button of a row on the Service Ports screen
opens.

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

A row names the Host and no more of it: no password, key or host key.
`host_enabled` is whether the Host is enabled. `assigned`, `bind_scope` and
`enabled` are the assignment, and mean what they mean on
`GET /api/host/:id/service-port`. There is no write under this path: the
assignments are changed through `PUT /api/host/:id/service-port`, one request
per Host, which is what the panel sends.

### Host keys

**A Host reaches nothing until the key of its SSH server has been approved.**
The check runs inside the handshake, before any authentication, so a server that
fails it is never offered the SSH password or the private key of the Host.
Whatever it presented is written down so that there is something to compare and
to approve, and it is never written down as trusted: nothing this end can see
makes a key the right one, and the only thing that does is a person who read the
fingerprint off the server itself.

Every answer that carries a Host carries `host_key_fingerprint`, the key that
Host is trusted on, and `pending_host_key_fingerprint`, the key some server
presented on a connection that was refused. Both are the SHA256 fingerprint and
never the key itself: the fingerprint is what `ssh` prints on a first connection
and what `ssh-keygen -lf` reports for the host key file on the server, so it is
the one form of the key that can be compared against the machine itself. A Host
that carries no trusted key yet is empty in the first, and one with nothing
waiting is empty in the second. An update that changes `address`, `port` or
`jump_host_ids` empties the second in the same write, because the key waiting was
presented by whatever answered at the old ones; the first connection on the new
path writes down what it is shown. A value sent again as it is stored is not a
change.

A Host that is waiting is in one of two states, and they are not the same
question. Which of the two it is is on the tunnel rows of that Host, in
`status`, and on the list below, in `mismatch`.

| State | What it is |
|-------|------------|
| `host_key_unapproved` | The Host carries no trusted key. It is where every Host starts, and where an upgrade leaves every Host that was registered before this check existed |
| `host_key_mismatch` | The Host is trusted on one key and was presented another. Either the server was rebuilt and given a new key, or the connection is not reaching that server at all, and the two cannot be told apart from here |

| Method | Path | What it does |
|--------|------|--------------|
| `GET` | `/api/host-key` | One page of the Hosts that have a key waiting, across every Host. Takes `page` and `size`, see [Paging](#paging) |
| `POST` | `/api/host/:id/host-key` | Approves the key waiting on one Host |
| `POST` | `/api/host/:id/reconnect` | Drops every connection of this Host and of the Hosts that pass through it on their jump route, their tunnels, local forwards and SOCKS5 proxies, and has the next reconcile pass make them again. Nothing about the Host changes. It answers how many of each were running over it, its own and those of the Hosts reached through it: `tunnels`, `local_forwards` and `socks`, all zero for a Host that is disabled or that nothing runs over |
| `POST` | `/api/host-key` | Approves the keys of several Hosts in one request |

A row of the list carries the comparison and nothing else of the Host: a panel
holds a hundred of them at a time, and the port, the user and the description
are a hundred rows of what nobody is reading there.

```json
{
  "success": true,
  "data": {
    "items": [
      { "host_id": 1, "address": "192.0.2.10", "mismatch": true,
        "fingerprint": "SHA256:<the key the server presented>",
        "trusted_fingerprint": "SHA256:<the key this Host is trusted on>" }
    ],
    "total": 1,
    "page": 1,
    "size": 10
  }
}
```

`trusted_fingerprint` is empty on a Host that has never been approved, and
`mismatch` is false there. `mismatch` is carried rather than left to a client
comparing that field with the empty string, because it is what decides whether
the approval asks for the password of the account.

```bash
# Approve the key waiting on one Host. The fingerprint goes back with the
# approval, so a key the SSH server presented after the list was read is not
# approved by a press meant for the one on the screen.
curl -s -b cookies.txt -X POST "$BASE/api/host/1/host-key" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"fingerprint":"SHA256:<the fingerprint on the screen>","password":"<the account password>"}'
```

| Field | What it takes |
|-------|---------------|
| `fingerprint` | Required. The fingerprint that was compared against the server. The approval goes through only while that is still the key the row holds |
| `password` | The password of **this account**, not of the Host. Required where the Host already carries a trusted key, and read nowhere else |

**A Host that carries no key yet is approved on the session alone**, because
there is no trust to overturn and because that press is on the path of
registering every Host. Replacing a trusted key is the other thing: without the
password, a session left open on an unattended screen would be one press away
from trusting whatever is answering in place of the server. What asks for the
password on a Host that carries no key yet is moving it: a change of its
address, its SSH port or its jump route, see [Hosts](#hosts).

`POST /api/host-key` is the same approval given over a list, and it is there for
what an upgrade looks like: every Host that was registered before this check
existed is waiting for a first approval at the same moment. Every Host in the
request carries its own fingerprint, since the fingerprint of one says nothing
about another, and the password is asked for once for the whole request rather
than once per Host.

```bash
curl -s -b cookies.txt -X POST "$BASE/api/host-key" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"hosts":[{"host_id":2,"fingerprint":"SHA256:<the fingerprint on the screen>"}]}'
```

```json
{
  "success": true,
  "data": {
    "approved": 1,
    "refused": 0,
    "hosts": [
      { "host_id": 2, "approved": true,
        "fingerprint": "SHA256:<what this Host is trusted on from here on>" }
    ]
  }
}
```

**A Host that is refused does not take the rest of the list down with it.** It
comes back in `hosts` with `approved` false and the refusal on it: `error`,
`error_code`, and `error_args` where the sentence has values in it, the way an
answer that says no carries one. The rest of the list goes through. One request may name **1000 Hosts** at most: every
Host of a request is read and written inside a single transaction, and the
database is run on one connection, so the length of the list is the length of
time nothing else is served.

| What was sent | What happens |
|---------------|--------------|
| A fingerprint that is not the one waiting | `409`, naming the one that is waiting, except to a token made without `read`, see [With an API token](#with-an-api-token). Nothing is written, and on the bulk approval it is that Host's refusal alone |
| No password, or a wrong one, where a trusted key is being replaced | `401`. Nothing is written, on any Host of the request |
| A Host that has no key waiting | `409`. Either it has been approved already, or nothing has connected to it since the last one was |
| A Host id that is not stored | `404` on the single approval, and that Host's refusal alone on the bulk one |
| More than 1000 Hosts in one request | `400`. Nothing is read |

An approval wakes the reconcile loop, so the tunnels of that Host are built
again within the moment rather than at the next pass. The Status screen carries
one line over the table while anything is waiting, drawn from the two counts in
`GET /api/status`, and the press on it opens this list.

**A connection that stands is not dropped when the server changes its key.** The
key is checked as a connection is made, so a tunnel, a local forward or a SOCKS5
proxy that was up before the SSH server presented another key keeps running on
the key approved before, and reads as connected. The connection that replaces it
once it drops is refused until the key waiting is approved. While a Host trusted
on one key has another waiting, the screens say so under each of its
connections that is connected or reconnecting: the Status screen under its rows,
the Local forwards panel of the Host under its forwards, and the Hosts list
under the Host while its SOCKS5 proxy is connected or reconnecting. Under one
that is connected the line says that it stands on the key approved before and
does not connect again once it drops until the new key is approved. One that is
reconnecting stands on nothing, since its connection has dropped, so the line
under it says that it is not up and does not connect again until the new key is
approved. Each of those lines ends in **Approve the host key**, which opens the
key waiting the way the press beside a refused connection does, and the lines go
once it is approved. A Host that trusts no key yet has nothing up or on its way
back to say it of.

### The local forwards of a Host

| Method | Path | What it does |
|--------|------|--------------|
| `GET` | `/api/host/:id/local-forward` | One page of the local forwards of this Host with what each reports, oldest first. Takes `page` and `size`, see [Paging](#paging) |
| `POST` | `/api/host/:id/local-forward` | Adds a local forward to this Host |
| `GET` | `/api/host/:id/local-forward/:number` | Reads one local forward of this Host |
| `PUT` | `/api/host/:id/local-forward/:number` | Updates a local forward, and switches it on or off with `enabled`. The Host it belongs to is not changed, and neither is its number |
| `DELETE` | `/api/host/:id/local-forward/:number` | Deletes a local forward |

**A forward is named by the Host and its number together.** `:number` is the
`number` of the row and not an id of its own: numbers are handed out per Host,
so `/api/host/1/local-forward/1` and `/api/host/2/local-forward/1` are two
different forwards and a number on its own names none. What a local forward is,
how the numbers are given out and what its status means are in
[Local forwards](#local-forwards).

**These three paths used to be `/api/local-forward/:id`**, with one id across
every Host, and a client on the old paths is answered `404` by the router.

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
        "last_connected_at": "<when the connection was made>", "forward_reach": "reachable",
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

That is what `GET /api/host/1/local-forward` answers afterwards: one page, in
the shape every paged list is answered in, see [Paging](#paging). A create, a
read and an update answer with one object like those in `items`. `bind_scope` in
an answer is always `loopback` or `wildcard`, never empty. `forward_reach` is
whether the target answered, and a forward that is not running leaves it out,
see [Whether a local forward reaches its target](#whether-a-local-forward-reaches-its-target).
`open_reach` is which of the two addresses of `bind_scope` the running forward
opened, see
[Which half of a local forward or proxy opened](#which-half-of-a-local-forward-or-proxy-opened).
`connections` is how many SSH connections the running forward holds: 1, more
while it is busy, and 0 while none stands and while it does not run, see
[Local forwards](#local-forwards).
`jump_seq`, `jump_host_id` and `jump_reason` say where on the jump route of the
Host the forward stopped, see [A jump route](#a-jump-route).
`last_error_code` and `last_error_args` name the sentence `last_error` is and
the values it is written with, so that a screen can say it in its own language,
see [Reading the tunnel status](#reading-the-tunnel-status).

**This list used to answer every row, with `data` the array of them.** It is
paged now and `data` is the object above, so a client reading `data[0]` reads
`data.items[0]`.

The body of a create and of an update takes the same fields, and an update
takes the whole of them: `local_port`, `target_address` and `target_port` are
required on both. `bind_scope`, `enabled` and `allowed_sources` are the
fields an update can leave out and keep: left out, the forward stays on the
scope it is on, stays on or off as it is and keeps its list, while a create
that leaves them out makes a forward on `loopback` that runs and lets every
address in. `bind_scope` sent empty is read as left out on both.

```bash
# Switch forward 1 of Host 1 off. The update takes the whole of the fields, so
# the ones it keeps are sent again.
curl -s -b cookies.txt -X PUT "$BASE/api/host/1/local-forward/1" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"local_port":15432,"bind_scope":"loopback","target_address":"db.example.com","target_port":5432,"description":"database","enabled":false}'
```

The answer to a write is made before the reconcile loop has reached the row, so
the status in it can be from before the forward was started or rebuilt. Read the
list again to see what it did.

| What was sent | What happens |
|---------------|--------------|
| A port outside 1 to 65535, a `target_address` that is neither a host name nor an IP address, or a `bind_scope` that is neither `loopback` nor `wildcard` | `400`. Nothing is written |
| An `allowed_sources` that does not read | `400`, under `local_forward.allowed_sources.invalid`. Nothing is written |
| `target_ip` in place of `target_address` | `400`, under `request.field_renamed`. Nothing is written |
| A `local_port` another local forward opens | `409`, naming the port |
| A `local_port` that is the port this server is stored to listen on | `409`, naming the port |
| A Host id that is not stored, or a number that Host carries no forward on | `404` |

### Service ports

| Method | Path | What it does |
|--------|------|--------------|
| `POST` | `/api/service-port` | Creates a service port. `assign_to_all_hosts` is optional: left out, every stored Host is given it, and sent as false it is registered carried by none. `bind_scope` is what the assignments it makes are opened to |
| `GET` | `/api/service-port` | One page of the service ports, oldest first. Takes `page` and `size`, see [Paging](#paging), and `q`, see [Searching](#searching) |
| `GET` | `/api/service-port/:id` | Reads one service port |
| `PUT` | `/api/service-port/:id` | Updates a service port. `service_address`, `service_port` and `local_port` are all required |
| `DELETE` | `/api/service-port/:id` | Deletes a service port, and the assignments naming it |
| `GET` | `/api/service-port/:id/host` | One page of the Hosts with the assignments of this service port laid over them, see [The Hosts that carry a service port](#the-hosts-that-carry-a-service-port) |

`bind_scope` on the create is what the batch of assignments `assign_to_all_hosts`
makes is opened to, the way it is on `POST /api/host`, and
`PUT /api/service-port/:id` does not take it. One answer can stand for a batch
that reaches every Host because the two words mean the same on every machine,
which is the other reason there is no box for an address typed in: an address
names an interface of one machine, and the rest would be asked to open a port on
an address they do not have.

**Two service ports do not share a service address and service port, or a local
port.** A create or an update that puts a service port on the service address
and the service port of another is refused with `409` under
`service_port.address.taken`, with `service_address`, `service_port` and
`service_port_id`, the service port that holds them, in `error_args`. The
addresses are compared the way the addresses of Hosts are, without regard to
case or to how an IP address is written. One on the local port of another is
refused with `409` under `service_port.local_port.taken`, with `local_port` and
`service_port_id`. Nothing is stored in either case.

### Status

| Method | Path | What it does |
|--------|------|--------------|
| `GET` | `/api/status` | The counts of the Tunnel Manager server and one page of the status rows, the service port tunnels and the local forwards together with `kind` on each. Takes `page` and `size`, see [Paging](#paging), and `q`, see [Searching](#searching) |
| `GET` | `/api/status/:hostId` | The Host and the tunnels of that Host. Not paged: a Host holds one tunnel per service port it carries |
| `GET` | `/api/metrics` | The same state in the Prometheus text format. See [Metrics](#metrics) |

### Settings and uninstall

| Method | Path | What it does |
|--------|------|--------------|
| `GET` | `/api/settings` | The stored settings, and in `pending_restart` the ones this process is not running on |
| `PUT` | `/api/settings` | Stores the settings in the body over the stored ones, and answers with what changed and whether a restart is needed |
| `POST` | `/api/settings/alert/test-webhook` | Posts a `test` alert to the webhook, with the settings in the body laid over the stored ones. Stores nothing; see [Alerts](#alerts) |
| `POST` | `/api/settings/alert/test-smtp` | Sends a `test` alert by mail the same way |
| `GET` | `/api/certificate` | The certificate being served: fingerprint, subject, issuer, the names it covers, the validity and the days left |
| `POST` | `/api/certificate/renew` | Takes `account_password`, makes another self-signed certificate and serves it from the next connection on |
| `PUT` | `/api/certificate` | Takes `cert_pem`, `key_pem`, `key_passphrase` for a key that is protected by one, and `account_password`, stores them and serves them from the next connection on |
| `GET` | `/api/restart` | What a restart would do here: how long before the service goes and whether it comes back on its own |
| `POST` | `/api/restart` | Takes the service down in order and runs the program again in place of this process, where the platform has exec |
| `POST` | `/api/uninstall` | Takes `password`, uninstalls tunnel-manager and ends the process |
| `GET` | `/api/logs` | The end of the log file. `lines` says how many, up to 2000 |
| `POST` | `/api/logs/clear` | Takes `password`, empties the file the log is being written to and leaves the rotated files beside it alone |
| `GET` | `/api/update` | What the last look found: the version running, the newest release, whether it is newer, the release notes (`notes`), whether an install can be started from here, why the last install started from here did not go through (`install_problem`), and whether this is the development build, which does not check the signature of a release (`dev_build`) |
| `POST` | `/api/update/check` | Reads the newest release now and answers what `GET /api/update` would then answer |
| `POST` | `/api/update/install` | Takes `password` and starts the install. It answers that the install started and never that it finished: what the install ends with is a restart of the service answering the request |

The three certificate calls answer with a `409` while `api_https_enabled` is
off, because there is no certificate in use then. Neither the answer to a
replacement nor the answer to a read carries the private key: it is stored
encrypted with the same key that encrypts the SSH passwords and never leaves
the process. `cert_pem` may be a chain, with the server certificate first and
the intermediates behind it.

A replacement takes effect on the next connection and not on the ones that are
already open: TLS settles on a certificate during the handshake and the
connection never looks again. So the answer to a renewal arrives over the old
certificate, and the browser goes on showing the old fingerprint until the page
is loaded again. Both fingerprints, the old and the new, are written to the log
when a replacement happens.

The answer to `/api/logs` carries the lines and what was done to get them:
`path` is the file it read, `requested` and `max_lines` say what was asked for
and what the cap is, `capped` says whether the cap was the one that applied, and
`size` and `read` are the size of the file and how much of the end of it was
read. The file is read from the end, so `read` stays small however large the
file is.

Each line comes back split into `level`, `time`, `caller`, `message` and
`extra`, with `raw` holding the line as it was written and `parsed` saying
whether the split worked. A line that could not be split is still returned, with
`parsed` false: a line that looks wrong is the one worth reading.

`message` is the English sentence the file holds, and among the fields in
`extra` is `log_id`, the name of the line, as `tunnel.connected`: it is what the
Logs screen looks up to show the line in its own language, with the values taken
from the other fields of the same line. A line written by a version that had no
names, or by something else that wrote into the file, carries no `log_id` and is
shown as it was written.

### Export and import

| Method | Path | What it does |
|--------|------|--------------|
| `POST` | `/api/export/tunnels` | Takes `password` and `account_password`, answers with every Host, its local forwards and its jump route included, and every service port encrypted into one file |
| `POST` | `/api/import/tunnels` | Takes `password`, `file`, `account_password` and `dry_run`, and replaces the tunnel configuration stored here with what the file holds |
| `POST` | `/api/export/settings` | Takes `password` and `account_password`, answers with the stored settings encrypted into one file |
| `POST` | `/api/import/settings` | Takes `password` and `file`, and `account_password` where the file leaves the Tunnel Manager server less protected, and stores the settings the file holds |

These four carry a configuration from one Tunnel Manager server to another. An
export hands out a file and an import takes one back, so you decide where the
file is kept and for how long, and neither Tunnel Manager server has to reach
the other.

`password` is the password of the file, and `account_password` is the password
of the account, asked for again. The two exports and the import of the tunnels
take it because an export carries in plain text what the database keeps
encrypted, and an import replaces the host keys the Hosts are trusted with, so
an open session or a token alone is not enough for either. A request with a
token sends it too. An empty one is refused with `400`, one that does not open
the account with `401`, and too many of those with `429`, the same counters the
login uses. The import of the settings takes it only where the file leaves the
Tunnel Manager server less protected, by the changes a save asks it for (see
[Changes that ask for the password of the account](#changes-that-ask-for-the-password-of-the-account)),
held against what is stored here: without it under
`import.settings.account_password.required`, with the settings in
`error_args.settings`, and with one that does not open the account under
`import.account_password.wrong`. A file that does not, an export taken back
into the server it came from among them, is imported without it.

**What an export hands out is one line of text.** It opens with the marker
`tmpwenc:v1:` and everything after it is base64, so the whole file is ASCII and
survives being pasted into a box, a message or a ticket without anything being
lost to a line ending. Encoded in there are the parameters the key was derived
with, the salt, the nonce and the encrypted configuration. The parameters and
the salt are authenticated rather than encrypted, which is what lets a wrong
password be told apart from a damaged file, and nothing readable is in the file
at all. That is why the import screen takes a single long line, and why dropping
the file onto it and pasting what is in it do the same thing.

**An import of the tunnels replaces the whole tunnel configuration.** Every
Host, service port, assignment, local forward and jump route stored here is
deleted, and the ones in the file are written in their place, in one
transaction. A Host that is here and not in the file is gone afterwards. The
account, the settings, the sessions and the API tokens are not touched. The
tunnels themselves are not carried, since the reconcile loop builds them from
the Hosts, the service ports and the assignments between them: a tunnel whose
Host and service port are still there under the same ids is left to it, and
the rest are deleted with the configuration they stood for.

**`overwrite` is gone.** The import used to add what was not registered here
and skip or, with `overwrite`, replace what was. A body that still carries the
field is refused with `400` under `import.overwrite.removed`, whatever its value
is, `null` included, so that a script written for that import does not replace
a configuration without knowing it.

**`dry_run` set to true opens and checks the file and writes nothing.** The
answer is the same either way: `current` is how much is stored here, which the
import deletes, and `file` is how much the file holds, which the import writes.
`jump_hosts` is the number of Hosts that have a jump route.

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

The Settings screen does that first: it sends the file with `dry_run`, shows how
much of each would be deleted from here and imported from the file, and replaces
the configuration only once **Replace** is pressed. A file that is refused is
refused on the dry run, before anything is asked.

**The file carries the id of every row**, from `format_version` 2 on, so it
alone puts a configuration back as it was. The import writes the rows under the
ids and numbers the file gives them, which is what keeps a jump route, which
names its Hosts by id, and a local forward, which is named by its Host and its
number, pointing at what they pointed at.

| In the file | What it carries |
|-------------|-----------------|
| Each Host | `id`, `created_at`, `updated_at`, the credentials, `host_key`, `pending_host_key`, `jump_host_ids`, the four `socks_` fields, `assignments` and `local_forwards` |
| `assignments` on a Host | One entry per service port it carries: `service_port_id`, `bind_scope`, `enabled` and `created_at` |
| `local_forwards` on a Host | One entry per forward, with its `number`, `created_at` and `updated_at` beside its fields |
| Each service port | `id`, `created_at` and `updated_at` beside its fields |

**A file from an earlier release still imports.** It carries no ids, so the
Hosts and the service ports are given ids counted from 1 in the order the file
lists them, the local forwards of each Host are numbered from 1 in the same
way, and no Host has a jump route. Such a file names the service ports a Host
carries in `assigned_local_ports`, by local port, with `assigned_bind_scopes`
and `assigned_enabled` beside it, keyed by the same local port. A Host without
`assigned_local_ports` carries every service port of the file, which is what a
file written before the assignments were stored meant, and `[]` carries none.
An assignment with no scope is on the wildcard and one with no `enabled` runs.
A file from v3.8.3 carries one `bind_address` for the whole Host instead of the
scopes: a loopback address there makes every assignment of that Host
`loopback`, and every other answer makes them the wildcard. A file that carries
no `local_forwards` imports the Host with none, a forward without `enabled` is
stored switched on and one without `allowed_sources` lets every address in, and
a file that carries none of the `socks_` fields imports the Host with no proxy.

**A proxy with no scope is imported on `loopback`**, from a file of any
release, switched on or not. That includes a file exported from an
installation that keeps a proxy running on the wildcard without a scope, see
[A SOCKS5 proxy on a Host](#a-socks5-proxy-on-a-host): that proxy is left
there so an upgrade does not cut off the machines using it, and no machine is
using the installation the file is imported into yet. To have it on the
wildcard there, choose `wildcard` for it after the import.

**The key each Host is trusted on travels with it**, in `host_key`, so moving a
configuration does not throw the trust away and the Tunnel Manager server that
takes the file in connects without every Host being approved again. It is a public key and
is written as the row holds it rather than encrypted. The key some server
presented on a refused connection travels too, in `pending_host_key`, so a
question that was waiting for somebody is still waiting after the import.

**The whole file is encrypted with the password given to the export, and that
password is the only thing protecting it.** Inside it, the SSH password, the
private key and the key passphrase of every Host are written in the clear. That
is what the file is for: the database keeps those encrypted with the encryption
key of the Tunnel Manager server they were stored on, that key never leaves it,
and a file carrying them in that form could be read on no other Tunnel Manager
server. They are decrypted on the way out and encrypted again with the key of
the Tunnel Manager server that takes them in. So treat an exported file as the credentials of every Host
it names.

The exports are `POST` and not `GET` because the password is in the body. In a
URL it would be written to the access log of this server and to the history of
the browser that asked. The password is held to the same 8 to 72 bytes the
account password is, and it is stored nowhere: a file whose password is
forgotten cannot be opened by anyone, this program included.

**The import is refused, and nothing is written**, when a row of the file does
not pass the rules of a create, and when the file does not hold together on its
own:

| What the file holds | Refused under |
|---------------------|---------------|
| One Host twice on the same SSH port, with the addresses compared without regard to case or to how an IP address is written | `import.host.duplicate` |
| A Host or a service port whose id is 0 or the id of another row of the file, or a local forward whose number is 0 or that of another forward of its Host | `import.host.id_invalid`, `import.service_port.id_invalid`, `import.local_forward.number_invalid` |
| Two service ports on one service address and port, or on one local port | `import.service_port.duplicate` |
| An assignment naming a service port the file does not hold | `import.assignment.unknown_service_port`, `import.assignment.unknown_local_port` |
| One port opened twice among the local forwards and the SOCKS5 proxies | `import.local_forward.duplicate`, `import.socks.duplicate` |
| A local forward or a proxy on the port this server listens on, stored or now | `409`, under `import.local_forward.local_port.api_port` and `import.socks.socks_port.api_port` |
| A jump route that names a Host the file does not hold, the Host itself, one Host twice, or more than 8 | `import.jump.unknown_host`, `import.jump.self`, `import.jump.duplicate`, `import.jump.too_many` |

The settings import **stores** the settings and puts onto the running process
the ones a save puts there as it is saved, and no other: the log level, the
language, the update and the alert settings and `forward_max_ssh_connections`,
the settings [Settings](#settings) marks **The moment it is saved**. Their changes
are marked `now`. The rest, `api_port` and `api_https_enabled` included, are
what the next startup runs on, and `GET /api/settings` reports the difference in
`pending_restart` until then, so an import cannot move the port out from under
the request that carries it. A file whose settings do not pass the rules of the
Settings screen is refused, and nothing is stored; so is a file whose `api_port`
is a new port a local forward opens here, with `409` as a save is. A file
refused for a rule is answered under `import.settings.refused` whichever rule
it broke, the language and the alert settings among them, and carries
`reason_code` and the values of its sentence in `error_args` the way a save
refused under `settings.refused` does. A path, an
interval or a log size or age the settings import stored other than the file had
it is listed in `items`, and a `reason` there that is an English sentence comes
with `reason_code` and `reason_values`, the code and the values a screen says it
from in its own language.

A file that does not open says which of the four it is: the password is wrong,
it is not a file this program wrote, it is damaged, or it holds the other kind.

```bash
# Export, and keep the file where you keep secrets.
curl -s -b cookies.txt -X POST "$BASE/api/export/tunnels" \
  -H "X-CSRF-Token: $CSRF" -H 'Content-Type: application/json' \
  -d '{"password":"<the password that encrypts the file>","account_password":"<the password of your account>"}' |
jq -r '.data.file' > tunnels.tmexport

# On the other Tunnel Manager server, see what the import would replace first.
jq -n --arg file "$(cat tunnels.tmexport)" \
  '{password:"<the same password>",file:$file,dry_run:true,account_password:"<the password of your account>"}' |
curl -s -b cookies.txt -X POST "$BASE/api/import/tunnels" \
  -H "X-CSRF-Token: $CSRF" -H 'Content-Type: application/json' \
  --data-binary @-

# Then replace it.
jq -n --arg file "$(cat tunnels.tmexport)" \
  '{password:"<the same password>",file:$file,account_password:"<the password of your account>"}' |
curl -s -b cookies.txt -X POST "$BASE/api/import/tunnels" \
  -H "X-CSRF-Token: $CSRF" -H 'Content-Type: application/json' \
  --data-binary @-
```

### UI

| Method | Path | What it does |
|--------|------|--------------|
| `GET` | `/` | Redirects to `/ui/` with a `302` |
| `GET` | `/ui` | Redirects to `/ui/` with a `302` |
| `GET` | `/ui/version.json` | The version of the binary, as `{"version":"3.0.0"}` |
| `GET` | `/ui/lang/<code>.json` | The catalog of one language, `en` to `th`; see [The language of the screens](#the-language-of-the-screens) |
| `GET` | `/ui/openapi.json` | The OpenAPI description of `/api`; see [OpenAPI and the Swagger UI](#openapi-and-the-swagger-ui) |
| `GET` | `/ui/api-docs/` | The Swagger UI, drawn from that description |
| `GET` | `/ui/*` | Serves the UI out of the binary |

`/ui/version.json` is answered without a session, like the rest of `/ui/`. The
login screen shows the version too, and the number is on the release page of a
public repository either way.

The SSH password of a Host and the password hash of the account are left out of
every answer.

## Reading the tunnel status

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

`tunnels` carries **both sorts of forward**: the service port tunnels and the
local forwards, in one list. `kind` says which sort a row is, `service_port` or
`local_forward`, and the rows are ordered by Host, then by sort, then by the
service port of a tunnel or the number of a local forward within it, so the rows
of one Host stay together. `page` and `size` say which page of which size it is, and the pages
are cut from `total_rows`, the two sorts added together. See [Paging](#paging).

**`local` and `remote` are mirrored between the two sorts, so read them with
`kind` in hand.** On a service port row, `local` is the address opened on the
**Host** and `remote` the service this end reaches on its behalf. On a local
forward row it is the other way round: `local` is the address opened on **the
Tunnel Manager server** and `remote` the target reached from the Host. Both are an address
with a port and they look alike, `0.0.0.0:18080` on the one above and
`127.0.0.1:15432` on the other, so nothing but `kind` says which machine a row
is talking about. `server` is the SSH connection underneath and means the same
on either.

**A local forward fills the fields that mean something for it and leaves the
rest empty.** No service port carries it, so `sp_id` is `null` rather than a
number, and `number` in its place says which forward of its Host the row is,
which is what names it in
[The local forwards of a Host](#the-local-forwards-of-a-host). A tunnel row
carries no `number` at all: the field is left out of it rather than sent as
zero, so `host_id` with `number` names a local forward row and `host_id` with
`sp_id` names a tunnel. `connections` is left out of a tunnel row the same way,
and on a local forward row is how many SSH connections the forward holds, see
[Local forwards](#local-forwards). Whether the target of a local forward answers is not on
this answer but on the local forwards of its Host, see
[below](#whether-a-local-forward-reaches-its-target). `server_banner`,
`error_kind` and `listen_addresses` are filled on service port rows alone and
stay empty on a local forward, which opens no port on the Host for them to
describe. `open_reach` is filled on both: on a local forward row it is which of
the two addresses of the scope opened on the Tunnel Manager server, and `local`
is then the IPv6 one where that one opened alone, see
[Which half of a local forward or proxy opened](#which-half-of-a-local-forward-or-proxy-opened).

The counts are over every row and not over the page: a Tunnel Manager server
with
twenty-five rows reports twenty-five on a page of ten, and `connected_tunnels`
counts the connected tunnels of the Tunnel Manager server and not the ones that
happen to
be on the page.

**There are four counts and each one counts both sorts of forward together.** A
local forward is a tunnel to whoever is reading the answer, so what the four say
is how much of what the Tunnel Manager server runs is up, how much is coming back on its own and
how much is waiting for somebody, whichever sort each row is.

| Count | What it counts |
|-------|----------------|
| `desired_tunnels` | How many rows of the two sorts **should** be running: the assignments whose Host is enabled, and the local forwards that are switched on and whose Host is enabled |
| `connected_tunnels` | How many rows say `connected` |
| `reconnecting_tunnels` | How many rows say `reconnecting`: on their way back without anybody doing anything |
| `error_tunnels` | How many rows say `error` or `jump_host_disabled`: waiting for somebody |
| `total_rows` | The rows of both sorts, which is what the pages are cut from |

**`reconnecting` and `error` are counted apart because what they leave you to do
differs.** A row that is reconnecting is on its way back on its own and a row in
error is waiting for a person, and one number over the two would say nothing
about which of them is being looked at.

**The four do not add up, and are not meant to.** A row that is `starting`, and
one held up at a host key, is in none of the three status counts, and the two
counts of Hosts below are where the second of those is answered. These counts
came off a Tunnel Manager server with six rows, one of them reconnecting and two in error:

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

Three comparisons between them are worth making.

| Comparison | What it means |
|------------|---------------|
| `desired_tunnels` above `connected_tunnels` | Something that should be carrying traffic is not. `reconnecting_tunnels` and `error_tunnels` say how much of it is on its way back and how much is waiting for you, and each of those rows says why in `status` and `last_error` |
| `error_tunnels` above zero | Rows that nothing is going to mend on its own. A refused login and a refused host key stay there until something they are built from changes, which is what makes this the count to act on |
| `total_rows` above `desired_tunnels` | Rows are stored that nothing wants running. A local forward switched off reads `off` and the local forwards of a disabled Host read `disabled`; both stay as rows and are in no count but `total_rows`. The tunnel rows of a disabled Host do not stay: a reconcile pass removes them, so they leave `total_rows` as well |

**Four counts that v3.13.0 answered are gone, and two that stayed count more
than they did.** `total_tunnels`, `total_local_forwards`,
`connected_local_forwards` and `desired_local_forwards` were in this answer for
one release and are not in it any more, and `desired_tunnels` and
`connected_tunnels`, which counted the service port tunnels alone, count the
local forwards with them now. A script that reads either of those two is reading
a larger number than it read before, and one that reads any of the four gone
counts reads nothing at all. `GET /api/status/:hostId` is a different call and
still answers `total_tunnels` and `connected_tunnels` over the tunnels of one
Host.

**Two more counts stand beside them, and they are over Hosts and not over
tunnels.**

| Count | What it counts |
|-------|----------------|
| `host_keys_unapproved` | Hosts whose SSH server presented a host key and that carry no approved key yet |
| `host_keys_mismatched` | Hosts that are trusted on one key and were presented another |

They are over every row and not over the page, for the reason the
counts above are, and for one more: a Host that carries four service ports is
refused on the same key four times, so a count over the page would carry the
same question four times over. What is waiting is the two added together, and
the list behind them is `GET /api/host-key`; see [Host keys](#host-keys).

`status` is one of:

| Value | Meaning |
|-------|---------|
| `starting` | The row was written and the SSH connection is being built |
| `connected` | The listener is open on the Host |
| `reconnecting` | The connection dropped or a keepalive went unanswered, and it is being built again |
| `error` | The attempt failed. `last_error` holds the reason |
| `host_key_unapproved` | The SSH server presented a host key and none has been approved for this Host, so the connection was refused. See [Host keys](#host-keys) |
| `host_key_mismatch` | The SSH server presented a key other than the one this Host is trusted on, so the connection was refused. See [Host keys](#host-keys) |
| `jump_host_disabled` | A Host on the jump route of this Host is disabled, so nothing was connected. It is counted in `error_tunnels`. See [A jump route](#a-jump-route) |

Those are the words a **service port** row carries. A local forward row carries
the words a local forward reports, `disabled`, `off` and `stopped` among them;
they are in [Local forwards](#local-forwards).

`error_kind` names what sort of failure `last_error` is, for the one sort there
is somewhere to send you: `forward_denied` is the SSH server refusing to open
the forwarded port. Every other failure, and every row that is not in error,
leave it empty. It says what happened and never why, since
the several settings that make a server refuse look identical from here.

`jump_seq`, `jump_host_id` and `jump_reason` say where on the jump route of the
Host a connection stopped and why, on either sort of row, and are `0`, `0` and
`""` on a row that did not stop on its route. What each reason means is in
[A jump route](#a-jump-route).

**`last_error_code` and `last_error_args` are `last_error` in a form a screen
can say in its own language.** `last_error_code` names the sentence
`last_error` is, such as `tunnel.error.local_bind_v4_failed`, and
`last_error_args` holds the values it is written with, under the names the
sentence asks for them by. The English of that sentence written with those
values is `last_error` word for word, so a script that reads `last_error` reads
what it always read, and the screen in English says what it always said. A
value that is a sentence of its own, such as the failure inside a failure at a
step of the jump route in `error`, or why one address of a bind scope did not
open in `v4_error` and `v6_error`, comes with the code of that sentence under
its name with `_code` on the end, and the screen says that one first. A refused
connection, a time-out, a name that does not resolve, an address with no route
to it and a refused login are failures of the network or of the SSH library:
their code says which of those it was and their English goes along whole in
`detail`. Every other failure, and every row that is not in error, carries an
empty `last_error_code` and no `last_error_args` at all. Both sorts of row carry
them, and so does the SOCKS5 proxy of a Host, as `socks_last_error_code` and
`socks_last_error_args`. They are not on the alerts, which carry `last_error` in
English alone.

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

### Where the forwarded port is opened

A tunnel that says `connected` is one the SSH connection stands for. It does not
mean the forwarded port can be reached: the listeners are opened by the **SSH
server**, and which addresses it binds is that server's decision, not this one's.
tunnel-manager asks for both addresses of the bind scope of the assignment, the
wildcards `0.0.0.0` and `::` unless the loopback scope was chosen.

**What the SSH server answers to a request is not a measurement of what it
bound.** The reply to a forward request carries a port and no address, and there
is nothing on the far side this program asks. What decides the binding is
`GatewayPorts` in `sshd_config` for OpenSSH, and the `-a` flag on the command
line for Dropbear. This is what was measured against OpenSSH:

| `GatewayPorts` | Asked for | What the server bound | The second request |
|----------------|-----------|-----------------------|--------------------|
| `clientspecified` | `0.0.0.0` | `0.0.0.0` | `::` was opened |
| `yes` | `0.0.0.0` | `0.0.0.0` and `::` | Refused |
| `yes` | `127.0.0.1` | `0.0.0.0` and `::`, so the scope that was chosen was ignored | Refused |
| `no` | `0.0.0.0` | `127.0.0.1` and `::1`, so the scope that was chosen was ignored | Refused |

`man 5 sshd_config` has `yes` "force remote port forwardings to bind to the
wildcard address" and `no` "force ... available to the local host only". **Both
of them force, so the client is not asked**, and `clientspecified` is the one
setting under which the scope that was picked is the scope that is bound. A
refusal is not a closed port either: a server that bound both families on the
first request refuses the second, and so does a server with no IPv6 at all, and
the two are the same answer seen from here.

Three fields on every tunnel row say what is known about it.

| Field | What it holds |
|-------|---------------|
| `server_banner` | What the SSH server called itself on the handshake, for example `SSH-2.0-OpenSSH_10.5p1 Ubuntu-1ubuntu2`. It is what says which server is in front of you, and what to change on it differs by server |
| `open_reach` | Which of the two requests the SSH server said yes to: `both`, `ipv4` where it took the IPv4 address and refused the IPv6 one, `ipv6` the other way round, and empty where nothing has been measured yet or where the tunnel stopped trying because its host key or its login was refused. A connection on which it refused both is a tunnel that failed rather than one that reaches half, and it is reported on `status` and `last_error` like every other failure |
| `listen_addresses` | The addresses the Host itself answered that the port is listening at, comma separated, for example `0.0.0.0,::`. It is asked over the same SSH connection once the forwards are open, and it is the only reading that survives a server ignoring the scope: a Host with `GatewayPorts yes` says no to the second request and still answers here with both families. **Empty means the question was not answered, never that nothing is listening.** An account with no shell, a Host with neither `ss` nor a `netstat` this program reads, and a connection on which nothing was asked yet all leave it empty |

All three are taken once when the tunnel comes up and again on every reconnect,
not on every status read: what decides them is the configuration of the SSH
server, which does not change under a connection that stands.

A tunnel that dropped and is being tried again carries what its last connection
was told until the next one stands. One that stopped trying because its host
key or its login was refused carries neither `open_reach` nor
`listen_addresses`, and its `local` goes back to the IPv4 address that was asked
for: nothing is open on the Host until that refusal is answered.

**tunnel-manager does not try the forwarded port itself.** A port the SSH server
would not open is a tunnel in error, with `error_kind` `forward_denied`, and
where the port was opened is what `listen_addresses` says. What was asked for is
the scope of the assignment, and a yes or a no from the server to a request is
not a port that is up or down, so the status screen never says a port is open.

### Which half of a local forward or proxy opened

A local forward and a SOCKS5 proxy open their port on the Tunnel Manager
server, on both addresses of their scope. They stand on both, or on the one
whose family is the only one this machine carries, where the other is not an
address that could be opened at all: `::1` and `::` are not on a machine
without IPv6, and the IPv4 half stands alone. Which of the two opened is
`open_reach` on the forward, on its status row and in
`GET /api/host/:id/local-forward`, and `socks_open_reach` on the Host for its
proxy: `both`, `ipv4` where only `127.0.0.1` or `0.0.0.0` opened, `ipv6` where
only `::1` or `::` did, and empty while nothing runs or before the first
connection has opened the port. Opening the one half that the machine carries
is not a forward in error, and is reported on `status` and `last_error`.

**Here it is a measurement and not an answer.** The port is opened by this
server itself, so a half that is missing is one whose family is not on this
machine at all, as `::1` is not on a machine without IPv6. A port that another
program already holds on one address is a different matter: the half over it is
not opened, and the forward does not stand on the other half either, because a
client that connected to the held address would reach that program and not the
forward. Such a forward fails as a whole, with the held address named in
`last_error`, the way a forward whose whole port is taken does.

The status row of such a forward names the half that opened in `local`, the way
a tunnel row does, and the status screen draws only that address under
Reachable at and says under the row which address could not be opened. The
reading is taken each time the forward connects, and a forward that dropped and
is being tried again carries what its last connection opened in `open_reach`,
though the status screen draws a dash under Reachable at until it is connected
again. A forward or a
proxy that stopped trying because its host key or its login was refused does
not carry it: nothing is open until that refusal is answered, and `open_reach`
and `socks_open_reach` are empty on it.

### Whether a local forward reaches its target

A local forward is the one sort whose target is tried. `connected` on a local
forward says the SSH connection stands and the local port is open, and says
nothing about the target, so once it is up the Host is asked to dial the target
over the connection the clients of that forward are carried on. What comes back
is what a client would be told a moment later: `forward_reach` on the forward in
`GET /api/host/:id/local-forward` reads `reachable` or `unreachable`, and the
Local forwards panel of the Host shows it under Target reached. A forward that
is `connected` and `unreachable` carries nothing: the port is open here and the
Host closes every connection that arrives at it.

The reading is taken when the forward connects, and again on every interval
of the monitoring while the connection stands and the reading is not
`reachable`, so a target that comes up after the forward connected is read as
reachable within one interval. A client of the forward also sets it at once:
carried to the target, it reads `reachable`, and turned away, `unreachable`.
A target that reads `reachable` is not dialled on the interval, so one that
goes away later is read as gone when the next client is turned away, and until
a client tries it the forward goes on reading `reachable`. Each of those dials
would be a connection the target accepts and sees closed before anything is
sent, and a service that counts such connections against the address they come
from, as MariaDB does under `max_connect_errors`, blocks the Host after enough
of them. The warning in the log is written when the reading turns to
`unreachable`, not on every interval it stays there. A connection that stands
puts it back to `unknown` until that
connection has been measured, so `unknown` is a forward that has just connected
and not one that was measured. A forward that dropped and is being tried again
carries what its last connection measured until the next one stands. A forward
nothing is running for carries no reading at all: one switched off and one
whose Host is disabled leave `forward_reach` out, rather than showing what they
read while they were up. So does one that stopped trying because its host key
or its login was refused, which carries nothing until that refusal is answered.

`GET /api/status/:hostId` answers with `total_tunnels` and `connected_tunnels`
over that Host, plus the Host itself. Both are over the tunnels of that Host and
not over its local forwards, which this call does not carry; the counts that
take in both sorts are the four of `GET /api/status`. It carries neither
`desired_tunnels` nor the two host key counts. It is not paged and carries every
tunnel of that Host.

## Encryption key

The SSH password of a Host is encrypted with AES-256-GCM before it is stored, and
so are its private key and passphrase, the key of the certificate, the mail
password and the settings that say where an alert goes (see [Alerts](#alerts)).
The key is read from the file the **Encryption key file** setting names,
`keys/tunnel-manager.key` by default. If that file does not exist, the first
startup creates a 32 byte key with permission `0600`; if it does, it is read as
it is.

> **Lose the key and no stored password or private key can be read again.** There
> is nothing to do about it but register every Host once more, or import an export
> taken before. Back the key file up together with the database file, or the two
> will not match.

If the key file can be read by the group or by others, the startup refuses to go
on. Narrow it with `chmod 600` and start again. On Windows the ACL of the key
file is set, when it is created and when it is loaded, so that only its owner,
SYSTEM and Administrators can read it, and the same goes for the database file,
the log files and the directories this program makes for them. A key file or a
key directory that is owned by another account is refused, since its owner can
read it whatever its ACL says (see [Installing as a service](#installing-as-a-service)).

The startup reads the password, the private key and the passphrase of every Host
with the key. If the key opens none of them and at least one of them is marked as
having been encrypted, the startup stops rather than serving an API that looks
healthy while no Host can be connected to, and that goes for Hosts registered
with a private key and no password as much as for those with a password. Put the
key file they were stored with back in place. If it is the setting that was moved
off that file, start once with `-reset-settings` (see
[If the server will not start](#if-the-server-will-not-start)): it puts every
setting back to its default, `keys/tunnel-manager.key` for the key file among
them, and leaves the Hosts as they are. The API does not come up until the key
is back, so with that file lost the way on is to move the database file aside, start
afresh, and register the Hosts once more or import an export of them (see
[Export and import](#export-and-import)): an export is sealed with a password of
its own and not with this key. If the key opens some but not all, the Hosts it
does not open are named in a warning, their tunnels are not built, and the stored
values are left untouched: a value that does not open exists nowhere else and is
gone once it is written over. Set those through the API again. While the service
runs, such a value is named in the log the first time a tunnel needs it, and not
again on every reconcile pass until it is replaced.

The path in this setting is read against the directory the database file is in,
so the default puts the key in `keys/` next to the database. It has to stay
under that directory: an absolute path is refused, and one that was stored
while it was still accepted is put back to the default at the next startup. The
startup logs the absolute path of the file it opened, so the log says which key
was read. See [Where the files go](#where-the-files-go).

**Changing the setting moves the key with it.** A save that changes
`security_key_file`, and an import of the settings that does, writes the key in
use to the new path before anything is stored, with permission `0600` and the
directories above it, so the next startup reads the key the stored passwords
open with. A file that is already there is taken when it holds that key, which
is what a path spelled another way for the same file names. One that holds
anything else is left as it is and the change is refused with `400` under
`settings.security_key_file.another_key`, or
`import.settings.security_key_file.another_key` for an import; a key that cannot
be written is answered with `500` under `settings.security_key_file.write_failed`
or `import.settings.security_key_file.write_failed`. Either way nothing is
stored. The file at the old path is left where it is.

## Running as a non-root user

The process starts without root. It logs a `not running as root` warning and
raises what it can.

- It tries to raise the file descriptor limit to 65535. Without root the soft
  limit can only go as high as the hard limit, and when the hard limit is lower
  it logs `max ulimit is low` and goes on. Raise the hard limit in advance if you
  run many tunnels.
- The API port below 1024 cannot be bound by a non-root process. Use 1024 or
  above, or give the executable `CAP_NET_BIND_SERVICE`. The same holds for the
  `local_port` of a local forward, which this process opens itself.
- The process has to be allowed to **write to the directory the database file is
  in**. The initial password file goes there on the first startup, and a
  directory it cannot write to stops the startup, since an account whose password
  nobody can read is an API nobody can log in to.

A `service_ports.local_port` below 1024 will not be opened by the sshd on the
Host. That listener is created by the sshd and not by Tunnel Manager, so the
restriction applies to the SSH account registered for the Host and not to the
account Tunnel Manager runs as. As ssh(1) puts it, privileged ports are forwarded
only for the root user. If the SSH account on the Host is not root, keep
`local_port` at 1024 or above.

### Ownership and the service account

There is no second directory to arrange. The key and the logs default to `keys/`
and `logs/` under the directory the database file is in, so an account that may
write that directory has everything it needs. A log file that cannot be created
does not stop the startup: file logging is turned off, the console keeps
everything, and the reason is in the `logging to file is disabled` warning. The
one exception is on Windows, a log directory or log file that is already there
and owned by an account the service does not trust, which stops it (see
[Installing as a service](#installing-as-a-service)).

For systemd, the unit `-install` writes has `User=root`. Change the account and
leave `StateDirectory=` alone:

```ini
[Service]
User=tunnel-manager
Group=tunnel-manager
```

`StateDirectory=tunnel-manager` makes `/var/lib/tunnel-manager` owned by
`User=`/`Group=`, and a directory that was already there owned by root changes
owner too. An existing key file has to be readable by that account as well, so
change its owner and leave the permission at `0600`.

The container runs the program as `tm`, uid `10888` and gid `10888`. The image
starts as root only to hand `/data` over: it makes `/data` if it is missing,
changes the owner of `/data` and of every file in it that is not already
`10888:10888`, and then drops to `tm` before starting the program. A new
`./_data` that docker created as root and one an older image left owned by root
both come up this way without anything done on the host, and a start after the
first changes nothing. The permissions are left alone, so `keys/` and `logs/`
stay at `0700` and the files the program writes stay at `0600`. To go back to an image
that runs as root, nothing has to change, since root can read files owned by
`10888`; to hand the files to another account on the host, `chown` them by hand.

To run it as another account, give the service in docker-compose.yaml a
`user: "<uid>:<gid>"` with a uid other than `0`. The image then does not change
any owner and starts the program as that account, so `./_data` on the host has
to be owned by that uid already. A `user:` of root (`"0:0"` or `root`) is the
same as leaving it out: the owners are changed and the program runs as `tm`.
The file descriptor limit comes from `ulimits` in docker-compose.yaml and has
nothing to do with the account inside the container.

## License

Apache License 2.0
