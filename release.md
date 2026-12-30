# v5.3.8

## Add/fix features:

- **A Host that refuses the login is logged in to once and not once for every forward.** Every forward has a connection of its own, and all of them sent the same wrong key or password, or met the same host key that was not approved yet. OpenSSH counts that against the address it comes from and shuts it out for a while, so with as few as three forwards the Host stayed out of reach after the login was put right: 16 seconds with three, over a minute with ten. One forward now logs in first and answers for the others, on a jump host as well.
- **The forwards of a Host come back together after an outage.** They all tried again in the same second, and OpenSSH drops connections at random from the tenth that has not logged in, so a few of them waited out another minute. Once the first is in, the others follow eight at a time.
- **A service port moved to another entry on the same port is no longer refused it.** After an import that gives the same port under another number, a pass started the new tunnel before it stopped the old one. The Host refused the port, or opened one of its two addresses, and the tunnel stayed half open and read as connected. What goes is now stopped first.
- **A webhook that answers 301, 302 or 303 is a failure.** The redirect was followed with a `GET` that carries nothing, and the alert was logged as posted. A 307 and a 308 are followed with the alert, as before.
- **One refused recipient no longer keeps an alert mail from the others.** It goes to the ones the mail server takes, and the log and the test button name the one it refused.
- **A name beside a mail address that is not ASCII is encoded** in the `From` and `To` of an alert mail.
- **The screen that waits for a restart or an update is no longer drawn over by the settings** when it was pressed right after a save.
- **What is typed into the Host form while the list is being read stays in it.**
- **The jump route panel offers its `ssh` command for copying only where every user name in it is plain.** A user name can come from an API token, and one with shell characters in it would have run in the terminal it was pasted into. The command is still shown.
- **A listening address a Host reports is shown only where its zone reads as the name of an interface.**
- **A token without the read scope is no longer told a path or a proxy by a refused key file or a failed update.** It is given a phrase and its `reason_code`, and the reason is in the log, a refused key file under the new `settings.key_file_refused`.
- **The redirect to https stays at its host when the request line names no path.** One written to look like a path could be answered with an address outside this server.
- **A stop during an uninstall no longer ends the `systemctl` the uninstall is running** on Linux, which could leave the service registered. The macOS service now asks for 90 seconds to stop, as the systemd one does, in place of the 20 launchd gives by itself; macOS 26 allows 60 of them.
- **An install over a service that is stopped goes through** on Linux and macOS. It was refused, since the database was asked of the running service alone. It is now read from the registration.
- **A port another program holds is passed over on macOS too.** macOS opens the wildcard over a program that holds the port on `127.0.0.1`, and `127.0.0.1` over one that holds the wildcard, so the clients of one went to the other. The web port moves on to a free one, and a local forward or a SOCKS5 proxy reports the port in use.
- **A stream the SSH connection dropped under is reset on macOS 26 as well.** That macOS loses the reset of a connection closed with data still to send, so the program on the other end waited on without an error.
- **An update from the Update tab starts where the log is kept outside the `logs` directory** on Windows and macOS. It failed on the install report, whose directory nothing had made.
- **A local forward opens on IPv4 alone on a Windows with IPv6 turned off**, as it does elsewhere. It opened on neither.
- **Every dependency is at its newest release**, except for the libc of the SQLite driver, which `make update` now holds at the version the driver was tested with (1.80.1).
- **Tunnel Manager is now under the Apache License 2.0.**

## Notes:

- **The new service definition is not in place after an update from the Update tab.** The version being replaced is the one that writes it. Run `tunnel-manager -install` once after the update, or leave it to the next one.
- **A webhook address that only worked through a 301, a 302 or a 303 now fails.** No alert arrived through it. Store the address it leads to.
- **A forward of a Host that is slow to answer can take one login longer to connect**, since it waits for the first one.

# v5.3.7

## Add/fix features:

- **A plaintext connection to the HTTPS port no longer stays open after its redirect.** A request in the clear on the port is answered with a redirect to https, and the connection was then kept for as long as the client liked. Anybody who reaches the port could hold enough of them, without logging in, to use up the open files the API, the web UI and new SSH connections need. Such a connection is now closed after 10 seconds.
- **Saving the Update tab no longer takes back other settings.** The card sent every setting as it was when the screen was opened, so a setting changed since from another tab or by somebody else went back to its old value. It now sends its own three.
- **A command line with anything left over after the flags is refused with exit status 2.** `-uninstall -purge false` was read as `-purge` turned on with a `false` nobody looked at, which removes the data it was meant to keep, and `tunnel-manager install`, without the dash, started the server. The refusal says what was not read and that a value is written `-purge=false`.
- **A stop that arrives while a restart is shutting down ends the program.** A SIGTERM in those seconds was lost and the program was run again.
- **A stop waits for an uninstall that is under way.** With a tunnel slow to close, a stop or a restart that came during an uninstall ended the process after 10 seconds with the database left behind. The shutdown now waits for the uninstall for up to 75 seconds, and says so in the log as `shutdown.uninstall_waiting`, or as `shutdown.uninstall_timed_out` where that was not enough.
- **An older answer no longer replaces a newer one on the screens.** On the Host and Service Port lists a search answered late put its rows under a search typed after it, and they stayed there. The status, the logs, the settings and the lists in the panels are held to the last read as well.
- **`api_port` and a forward or a SOCKS5 proxy can no longer be stored on one port by two requests at the same moment.** The later one is answered 409, as it is when they come one after the other.
- **Approving several host keys counts what that press approved.** After an earlier press with refusals it could say -1.
- **An alert mail the server took is counted as sent** when the server hangs up in place of answering the goodbye.
- **A token without the read scope that empties the log is not told where the log file is.**
- **A database path with a `?` in it is refused.** SQLite reads what follows as options, so another file was opened, under the name in front of the `?` and readable by other accounts. `-install` refuses such a path as well.
- **Every dependency is at its newest release**, libc 1.83.5 of the SQLite driver among them, and the image now runs on alpine:3.25.1, pinned by digest.

## Notes:

- **A service definition or a compose file written by hand that passes a word that is not a flag no longer starts.** The ones `-install` writes and the one of the image pass none.
- **An installation started with a `?` in `-db` does not start on this version.** Its data is in the file named by what stands in front of the `?`, which the error names; start it with a path to that file under a name without one.
- **A token without the read scope is answered a `POST /api/logs/clear` with no `data`**, and a failure of it with phrases under `path_code` and `reason_code` in place of the path and the reason.
- **A stop during an uninstall can take up to 75 seconds.** `docker stop` kills the process after 10 unless it is given a longer `-t`.

# v5.3.6

## Add/fix features:

- **A token without the read scope cannot change the sender address of the alerts.** The envelope sender of the alert mails, `smtp_from`, was outside the rule that keeps such a token from sending the alerts somewhere new, and a mail that bounced could go back to it with the alert in it. Setting or changing it now also needs the read scope, by a save, a settings import and a mail test alike, and without it the request is answered 403 `auth.token.scope_missing`.
- **A failed alert test tells a token without the read scope what sort of failure it was and not where.** A test of the stored webhook or mail server answered with the error as it came, the address and port of the mail server, of the place a webhook redirected to, the name on a certificate or the words a server answered with among it. Such a token is now told the kind of failure under `reason_code`, and the HTTP status or the SMTP reply code where there is one; a session and a token with the read scope are told the whole error as before.
- **A key file can no longer be set where a symbolic link leads it out of the data directory.** A link inside the data directory to a directory outside let `security_key_file` put the encryption key there. A key file a link on the way leads out of the directory is now refused with 400 by a save and by a settings import; a data directory that is itself a link, and a `logs` directory linked to another place, are taken as before. An installation whose key is already there starts as before and is asked to move the key on its next save.
- **An install is refused while an uninstall runs, and an uninstall while an install runs, from a terminal as well.** The uninstall on the Settings screen looked for a running install and then began, and an `-install` typed at a terminal in between went ahead beside it; `-uninstall` at a terminal took no lock at all. Both uninstalls now hold the install lock until they end, and an install that finds it held is refused. Where the lock cannot be taken for another reason the uninstall goes on and says so, in the log as `uninstall.install_lock_failed` or on the terminal.
- **An install sent with a token in the moment an uninstall closes the database is answered 409 `update.uninstall_running`**, as one sent from a session is, instead of 500.
- **A refusal to delete a Host other Hosts reach through names them once to a token without the read scope.** It named them by id twice; `error_args.hosts` now holds a phrase under `hosts_code` and `host_ids` holds the ids. The Korean and Hindi sentences of the port refusals read right with the phrase a token without the read scope is told in place of a target.
- **The failed dials of the connections taken just before a forward or a tunnel stopped are counted on the one line a minute** instead of a line each.
- **The number of tunnels and forwards that should run is counted from the tables at one moment before the first pass**, as a pass reads them.

## Notes:

- **A token without the read scope that sets or changes `smtp_from` is answered 403.** Give it the read scope as well if it is meant to do that.
- **A token without the read scope reads `host_ids`, not `error_args.hosts`, for the ids of the Hosts a refused delete names.** In v5.3.5 `error_args.hosts` held the ids for such a token.
- **A key file a symbolic link leads out of the data directory is refused.** An installation that has one there has every save refused until the key is moved inside.
- **While an uninstall runs, `-install` at a terminal is refused**, and `-uninstall` at a terminal is refused while an install runs.

# v5.3.5

## Add/fix features:

- **A token without the read scope is no longer answered with what it cannot read.** A change sent with such a token was answered with the whole row or the whole settings, so a token with the hosts scope alone could read every Host by sending an empty change to each id. Such a token is now answered with `id`, with `host_id` and `number` for a local forward, or with no data for the settings, a settings import, a service port assignment, a reconnect, an update check or install and a restart. A refusal over a port another Host holds, and a refusal to delete a Host other Hosts reach through, name those Hosts by id, and a wrong fingerprint for a waiting host key no longer tells it the fingerprint waiting.
- **A token without the read scope cannot test the alerts against a new place.** The webhook and mail tests sent to an address or server named in the request and answered with the reason they failed, so a token with the settings scope alone could learn which ports answer behind the server. A test sent somewhere other than the stored webhook or mail server is now answered 403 `auth.token.scope_missing`; a test of the stored ones is answered as before.
- **The key file can no longer be set where the log rotation or an update install removes it.** Set to the name of a rotated log beside the log file, the key was removed by the rotation and the start after it refused to run; set to `logs/update-install.log`, it was emptied by the next update install. Both are now refused with 400, by a save and by a settings import alike. An installation whose key is already there starts as before and is asked to move the key on its next save.
- **A key file that could not be written is not left behind.** A first start that failed to write the key, for a full disk, left an empty key file that every later start refused. The file is now removed, and the key and its directory are flushed to disk before the key is used.
- **A local forward and a SOCKS5 proxy open their port before they log in to the Host.** With the port held by another program, every try logged in to the Host and its jump Hosts and went away again, about once a minute for as long as the port stayed held. The port is now opened first, and a port that is held stops the try before the Host is reached. A client that connects while the Host is being reached waits and is carried once the connection stands.
- **A tunnel whose row could not be deleted when it stopped no longer stays on the status as connected.** The next pass of the monitoring loop deletes it again.
- **A pass of the monitoring loop reads the Hosts, the service ports, the local forwards and the jump routes at one moment.** A change committed between two of its reads, such as an import that adds a Host and routes another through it, could make the pass refuse a route and restart the Host's tunnels in error until the next pass.
- **Every dependency is at its newest release**, x/crypto 0.62.0 among them.

## Notes:

- **A token without the read scope gets less in the answers to its changes and in some refusals.** A script that reads the row back from the answer of such a token needs the read scope and a GET.
- **The alert tests of a token without the read scope work only against the stored webhook and mail server.**
- **A key file on a rotated log name or on `logs/update-install.log` is refused.** An installation that has one there has every save refused until the key is moved.
- **While a local forward or a SOCKS5 proxy reaches its Host, its port is open** and a client waits there; a client that connected is cut off if the Host cannot be reached.

# v5.3.4

## Add/fix features:

- **A token without the read scope cannot send the alerts somewhere new.** A token with the settings scope alone could set the webhook address or the SMTP server and recipients to a place of its choosing, and every alert that followed, the names and addresses of the Hosts in it, went there. Setting or changing those now also needs the read scope, and without it `PUT /api/settings` is answered 403 `auth.token.scope_missing`. The settings scope label in the token form says so.
- **Moving `security_key_file` no longer stops the next start.** The setting was stored with no key at the new path, and the next start found none and refused to run. The key in use is now written to the new path, readable by its owner alone, before the setting is stored; a file already there that holds another key is refused with 400, and so is a settings import that names one. The message a start gives on a key that opens none of the stored passwords now names `-reset-settings`.
- **An update install and an uninstall no longer run over each other.** An uninstall sent while an update installs is answered 409 `uninstall.install_running`, and an install sent once an uninstall has begun is answered 409 `update.uninstall_running`.
- **Two installs can no longer both take over an install lock left behind.** The lock file of an install that ended without removing it was taken over by reading the process number in it, and two installs that read it at once both went ahead. The lock is now held with a lock of the system (`flock`, `LockFileEx` on Windows), which ends with the process that holds it.
- **A stop that waited out its time limit leaves no tunnel running behind it.** A pass of the monitoring loop that was still connecting when the stop gave up waiting started its tunnels after the stop; it now checks that the loop is stopped before it registers anything.
- **A settings import puts the number of SSH connections per forward in place the way a save does.** It was put in place outside the lock a save takes, so a save and an import sent together could leave the running value different from the stored one.
- **An imported log level is put in place at once**, the way a save puts it, and the import answers `applied: now` for the log level, alert, update and language settings. The import screen says which of the imported settings are in place and which wait for a restart; it said every one of them waited.
- **An alert that does not fit in the queue is sent later instead of dropped.** When 64 alerts were waiting, the next ones were lost, the down and up alerts of a forward among them. They are now queued again by a later scan, and `alert.dropped` is logged once with `held_back` and `queue_size` until a scan finds room for them all.
- **A failure to read what the forwards report is logged once**, not on every scan every few seconds.
- **The last count of refused and over-limit connections is written.** The local forwards, the SOCKS5 proxies and the service ports write such connections one line a minute with their number; the connections of the last minute before the forward or tunnel stopped were never written. They now are, when the minute ends or when it stops.
- **A target that cannot be dialled is logged once a minute per forward** with `failed`, the number of connections that failed since the last such line, instead of one error line per connection.
- **A connection with nothing to send gives back its copy buffer.** Each direction of a forwarded connection held a 256 KiB buffer for as long as the connection was open; a quiet one now gives it back and takes it again when data comes. A bulk transfer runs as fast as before.
- **Every dependency is at its newest release**, Echo 5.5.0, x/crypto 0.61.0, x/sys 0.51.0 and libc 1.83.2 of the SQLite driver among them, and the program is built with Go 1.27.5, which fixes the vulnerabilities of the standard library that govulncheck reported against Go 1.27.4. The image is now built on golang:1.27.5-trixie and now runs on alpine:3.25.0, both pinned by digest.

## Notes:

- **A token with the settings scope and without the read scope is answered 403** when it sets or changes the webhook address, the SMTP server or port, or the recipients. Give such a token the read scope as well if it is meant to do that.
- **A settings import answers `applied: now` instead of `restart`** for the log level, alert, update and language settings, since those are in place when it answers.
- **Dropped alerts and failed dials are logged on fewer lines**, each with the number it stands for: `held_back` and `queue_size` on `alert.dropped`, `failed` on `tunnel.remote_dial_failed`.

# v5.3.3

## Add/fix features:

- **Enter sends the panels that ask for the password of the account.** The panels that approve a host key, move a host, clear the log, install an update, change the protection of the settings and make an API token did nothing on Enter in their password box; only their button sent them. Enter in a box of those panels now presses that button. An Enter that finishes composing a character, such as a Hangul syllable, does not send the panel, and a second Enter while the first is being answered sends nothing more. A panel that only asks yes or no still does nothing on Enter.

# v5.3.2

## Add/fix features:

- **The release notes on the Update tab are drawn the way GitHub draws them.** A fenced block of code is kept as it is written and scrolls sideways, and a table is drawn as a table; they were shown as their backticks and as lines of `|`. A list indented under an item is shown inside that item, as GitHub reads it: an item goes inside the one over it when it is indented as far as that item's text starts, a blank line between items does not end the list, and a block of code or a line indented under an item stays in that item.
- **An http or https address in the release notes is a link**, written bare, between `<` and `>` or as `[text](address)`, with a title after the address or not and with parentheses of its own in it. A bare address ends before code written right after it and before the punctuation of the sentence around it. A link opens in a new tab and is not told the address of the page. An address of any other kind, `javascript:` among them, or one with a user name in it, stays text, and nothing in the notes is read as HTML.

# v5.3.1

## Add/fix features:

- **The Update tab shows what a release changes.** A look for a newer release also reads the release notes. Where a newer release is out, the notes of every release from the one after this version up to the newest are shown under the versions, the newest opened and the others folded; where this version is the newest, its own notes are there folded. The install panel links to them. The notes are shown in English, as text.
- **The last look for a newer release is kept across a restart.** It lived in memory, and the next timed look waits out the interval from the last one, so after a restart, the one an update install makes among them, the Update tab said nothing had been checked for up to a day unless Check now was pressed. The result is now kept beside the time of the look and shown again at the start, compared once more with the version running.
- **The private key box says what a key file begins with in any of its forms.** It named only one form of the first line, so a key whose first line carries RSA, EC, OPENSSH or, locked with a passphrase, ENCRYPTED read as the wrong file although the form takes it.

## Notes:

- **A look for a newer release makes two requests to the GitHub API instead of one**, the second for the list of releases the notes come from. It is still one look per interval.
- **The file that keeps the time of the last look holds its result on a second line.** A release before v5.3.1 that reads it writes a warning once and counts the interval from its start.

# v5.3.0

## Add/fix features:

- **A busy local forward or SOCKS5 proxy opens more SSH connections.** An OpenSSH server works each connection on one core, so the transfers sharing one forward topped out together near what one core encrypts. A local forward and a SOCKS5 proxy now start on one connection and open another, up to `forward_max_ssh_connections` (default 4, 1 to 8, on the General tab of Settings), when one connection carries two transfers that each moved more than 1 MB in the last second. New connections go to the least busy one, and an added connection is closed after a minute without any. Eight transfers through one forward to OpenSSH 10.6 went from about 1.1 GB/s to between 1.4 and 1.8 GB/s on a loopback test. One transfer is no faster than before, and a service port is unchanged.
- **A certificate whose private key is locked with a passphrase can be registered.** The certificate form has a box for the passphrase of the private key, and `PUT /api/certificate` takes `key_passphrase`. PKCS#8 keys locked with PBKDF2 and AES (what OpenSSL 3 writes by default) and old-style AES-locked RSA and EC keys are opened; the key is stored opened and sealed as before, and the passphrase is not stored. Other locks are refused with the `openssl pkey` line that takes the lock off.
- **A slow link carrying a bulk transfer no longer has its connection dropped as dead.** The keepalive and its reply queue behind the forwarded data, so a live server could miss the wait and the connection was closed under the transfer. The wait now goes on while the server keeps sending, and a link that goes silent is still given up on in time.
- **A transfer whose SSH connection drops under it ends with a reset.** It used to end as if the far side had closed in order, so a client could keep part of a file as if it were all of it. An orderly end is passed on at once, as before.
- **A restart over a slow or busy link finds its ports free.** A stopped tunnel now cancels its forwarded ports and waits for the answers before it closes the connection, and the tunnels one pass stops are waited for together.
- **Jump routes:** reconnecting a jump host reconnects the Hosts reached through it as well; a jump host that stops answering in the middle of a handshake no longer holds the attempt past its time limit; and moving a Host (address, port or jump route) takes away a host key that was waiting for approval from where it was before.
- **A target that is reachable is left to the clients of the local forward.** v5.2.1 dialled it on every monitoring interval; a service that counts connections closed before anything is sent, such as MariaDB with its host cache, could block the Host for it. The monitor now dials the target only while it does not read reachable.
- **Changes that leave the server less protected ask for the account password**: turning HTTPS off, writing the log at a level that writes less, keeping fewer or smaller rotated logs, turning the automatic install on, registering or renewing the certificate, writing the log to another file, and clearing, moving or delaying the alerts, on a save and on an import of the settings.
- **One uninstall runs at a time.** A second one, sent together with it or in the seconds before the process ends, is answered 409 `uninstall.running`.
- **A key file that opens none of the stored private keys stops the start**, the way a key that opens none of the stored passwords did.
- The wait for the SSH server to open a forwarded port is bounded by the connection timeout. An export reads all its tables at one moment. Two settings saves, a host key that was refused and a stored password that is sealed no longer step on one another. A failed read of the alert settings is logged once rather than every five seconds.
- The Docker Compose file keeps the console output to the sizes of the log file. The settings say what 0 means for the size, count and age of rotated logs.

## Notes:

- **`POST /api/certificate/renew` takes `{"account_password": ...}`.** A script that renewed with no body gets 400 `certificate.renew.account_password.required`. The settings changes listed above get 400 `settings.account_password.required` without it.
- **Stopping a connected tunnel can take up to 10 seconds** on a Host that answers neither the cancel of its forwarded ports nor anything else, the time a connection attempt is given.
- **Each added SSH connection is another login on the Host**, and on every jump host on its route. Set `forward_max_ssh_connections` to 1 to keep one connection per forward.
- **The garbage collector runs at 200 percent with a 1 GiB memory limit** unless `GOGC` is set in the environment of the process. It takes less CPU while a transfer runs and holds a few more megabytes.
- The keepalive failure in the log reads `no reply to the keepalive and nothing received within ...`. The answer of a reconnect counts the forwards of the Hosts reached through the Host.
- golang.org/x/crypto 0.60.0.

# v5.2.1

## Add/fix features:

- **A local forward measures its target again while it stands.** The target was tried once, when the forward connected, so a target that came up a moment later, such as a container that starts after the service at boot, stayed "not reached" on the Local forwards panel while clients went through it, and one that went away later stayed "reached". The Host now dials the target again on every monitoring interval, and a client of the forward sets the reading at once: carried to the target it reads reachable, turned away unreachable.

## Notes:

- **A local forward asks its Host to dial the target once per monitoring interval** while it is connected, one probe at a time. A target that logs every connection sees one more connection per interval.
- **The warning that the target did not answer is logged when the reading turns to unreachable**, once, and again only after the target has answered in between.

# v5.2.0

## Add/fix features:

- **Errors are said in the language of the screen.** The reason under a refused save or import of the settings, and the last error of a service port tunnel, a local forward or a SOCKS5 proxy on the Status screen, the Local forwards panel and the Hosts screen, are now translated on every language. Pointing at a translated last error shows its English. The error codes and the English of the answers are unchanged.
- **A connection that stopped on its host key no longer shows a reading from before.** A local forward, a SOCKS5 proxy or a service port tunnel that stopped trying because the Host presented a key nobody approved, or refused the login, used to keep what its last connection measured, so a changed host key sat next to a green "reachable". It now shows no reading, and Reachable at shows a dash on every row whose port is not open.
- **A connection that stands on the host key approved before says so.** While the Host offers another key, the row on the Status screen, the Local forwards panel and the SOCKS5 proxy on the Hosts screen say the connection is up on the old key, or that a reconnecting one will not come up until the new key is approved, with a button that opens the key to approve.
- **A local forward fails when another program holds one half of its port.** It used to stand on the address that opened, so clients of the held address reached that program. It now stands on one half alone only where the other address family is not on the machine at all.
- **An install refuses an executable directory that someone other than root can write to** (Linux and macOS), walking from `/` down to it before anything is stopped or copied. On Linux a POSIX ACL that lets another user or group write is refused as well. A sticky directory, and one writable by group 0, are let through.
- **An update installs at the executable the service registration starts**, so a service installed with `-bin` gets the Update button and its update is not refused.
- **An install refuses service paths the service manager would read differently**: control characters, `%` and `$` for systemd, `%` for the Windows service manager, control characters for launchd, and a path that is not valid UTF-8 (on Windows, one that does not survive UTF-16). The check runs before the release is fetched, so nothing is left behind.
- **On Windows the data directory, key, database and log must be owned by SYSTEM, Administrators, TrustedInstaller or the account of the service.** One owned by anyone else is refused at the start and at `-install`, with the `icacls` command that hands it back.
- **A path setting that opens a file of the installation under another name is refused**: on Windows a name with a colon or a part ending in a dot or a space, and on every system a path that reaches the database, the key or another file of the installation through a link, a link to one that is not there yet included. A stored one is put back to its default at the start.
- **The import of the settings asks a token for the settings scope as well as the transfer scope.**
- **Keys with a passphrase are opened one at a time** when a Host is saved, so many sent at once no longer occupy every core.
- The Settings screen gets the installation directory as an absolute path also when `-db` was relative, and its notes on the key and log file paths say a path is relative to the data directory.

## Notes:

- **A token that imports the settings needs the `settings` scope too.** A session is answered as before.
- **A script reading a local forward or a SOCKS5 proxy** finds `forward_reach` left out, and `open_reach` and `listen_addresses` empty, on one that stopped trying on a refused login or host key. One that is being tried again keeps its last reading, as before.
- **New fields**: `last_error_code` and `last_error_args` on tunnels and local forwards, `socks_last_error_code` and `socks_last_error_args` on Hosts, and `reason_code` with its values on a refused save or import of the settings. `last_error`, `error_code` and the English reason are unchanged.
- **A local forward that used to stand on one half of its port may now fail** when another program holds the other half. Free the port, or pick another one.
- **An install or update into a directory others can write to now stops before anything is stopped or replaced.** Move the executable with `-bin` to a directory root owns, or take the write access away.
- **On Windows a data directory made in advance by another user is refused at the start.** The error names the path, its owner and the `icacls` command to run.
- **A stored log or key file path that is refused is put back to its default at the start**, and the log says which.
- For those building from the repository: `tools/demo` moves to chromedp v0.24.1, and the demo at the top of the README is recorded again.

# v5.1.0

## Add/fix features:

- **A release names its version inside what it signs.** `SHA256SUMS` now begins with `# tunnel-manager vX.Y.Z`, and the signature in `SHA256SUMS.sig` covers that line with the rest of the file. An install refuses a release whose signed version is not its tag, so the files of an older release put up again under a newer tag are no longer installed. A release whose `SHA256SUMS` carries no such line, which is every release up to v5.0.0, is not installed either: an update stops with nothing stopped or replaced, and `-install` puts the running executable in place.
- **An install never puts an older release over what runs.** A release older than the running build, or one whose version cannot be read, is treated the same way: an update stops, and `-install` puts the running executable in place. A release of the same version is installed as before.
- **A local forward made through the API without `bind_scope` opens on loopback**, the way the add form on the Hosts screen has opened it since v4.1.0. An update that leaves `bind_scope` out keeps the scope that is stored, where it used to put the forward on every address.
- **Alerts say which Host they are about.** The webhook body and the mail carry `host_id` and `host_ssh_port`, so two Hosts on one address with different SSH ports are told apart. The mail subject is unchanged.
- **A tunnel is watched with its SSH keepalive alone.** The watch no longer opens a TCP connection to the Host every interval, which left a `Connection closed by ... [preauth]` line in the log of its SSH server each time, one per tunnel per interval.
- **A tunnel that is started again waits for its old connection to end**, for up to 30 seconds. A restart that came while the old connection was still asking for the port no longer comes up refused, or connected on one half of its address pair only. One pass of the reconcile loop, and the stop of the service, wait no longer than those 30 seconds in all, and a pass told to stop starts nothing more.
- **Local forwards and SOCKS5 proxies that trade ports in one change come up at once.** Every one of them that a pass stops is stopped before any is started, so one no longer fails for a moment on the port another was about to let go of.
- **Emptying the log while lines are being written no longer pushes out the oldest rotated log.**
- The Windows service tells the service manager it may take 50 seconds to stop, which covers the wait for the old connections above.

## Notes:

- **A script that creates a local forward without `bind_scope` now gets loopback.** Send `"bind_scope": "wildcard"` to open it on every address as before. A local forward stored before this release keeps the scope it had, and a file exported without scopes is still imported on every address.
- **A webhook receiver gets two more fields**, `host_id` and `host_ssh_port`. Both are `0` in the test alert.
- **A Host whose SSH server stops taking new connections while the open one still answers keeps its tunnels up**, where the watch used to reconnect them. A Host that stops answering is noticed when its keepalive goes unanswered, within the monitoring interval plus the keepalive timeout, as before. The log no longer writes `tunnel.server_unreachable`; the keepalive failure line names the tunnel instead.
- **An installation of v5.0.0 updates to this release as it would to any other.** Its check of the signature is unchanged, and the version line is a comment it skips. To check a release by hand, verify `SHA256SUMS.sig` against `SHA256SUMS` with `openssl` as the reference shows, then compare the first line with the tag.
- **Emptying the log while the Settings screen is uninstalling the service answers with a failure**, since the file is being removed.
- For those building from the repository: `make release` signs only a tag of `v` and three numbers, writes the version line into `SHA256SUMS`, and stops before building when the commit carries a `v` tag other than the version in `main.go`. The demo recorder in tools/demo runs its demo service on ports 18000 to 18002, and the demo at the top of the README is recorded again.

# v5.0.0

## Add/fix features:

- **An update installs only a release signed with the release key.** `make release` signs `SHA256SUMS` with an ed25519 key and the release carries `SHA256SUMS.sig`. The Update screen and the update loop check the signature against the public key built into the binary before they trust a checksum, and a signature that does not match stops the update before the binary is downloaded. An update whose release carries no signature, no `SHA256SUMS` or no line for this platform stops as well, and nothing is stopped or replaced. `-install` typed at a terminal still puts the running executable in place in that case, as before.
- **The Update screen says why an install did not go through**, as soon as the install ends, rather than after waiting out three minutes with no reason. An install that failed after the service was stopped leaves the reason for the process that comes back, and the Update tab shows it after signing in again.
- **The first look for a newer release is one interval after the last one, across restarts.** The time of every look is kept in the data directory, so a server restarted more often than the interval still looks once an interval, and a server that restarts in a loop no longer asks GitHub every time round.
- **`make build` is a development build.** It installs a release without checking its signature, still checks the checksum, and says so in the log at startup and on the Update screen. `make release` and the images are built as before.
- **The session cookie alone opens nothing.** The key of a session is handed out only in the body of the login, kept by the page in the local storage of its origin, and asked for in `X-CSRF-Token` on every request, reads included. A cookie is sent to every port of a host name, so a web page reached through a local forward on the same host name got the session cookie, and with the key in a cookie as well it could use the session. The device value that lets a browser past a hold on the account goes the same way, in the body and in `X-TM-Device`.
- **A browser that signed in before gets past a hold on the account.** Thirty wrong passwords from other addresses no longer lock the operator out: a login that gets the password right is remembered by that browser, and its attempts are counted against its address and that device value instead of the account.
- **A login or an API token made with the password a change replaced does not survive the change.** A login or a token request that checked the old password while the account was being changed is refused instead of leaving a session or a token behind.
- **Moving a Host that holds a stored login and has no approved key asks for the account password**, for a change of its address, its SSH port or its jump route.
- **The uninstall on the Settings screen removes the installation.** It deletes the database, the key, the logs and the files the updates leave, turns off the start at boot, removes the service registration, the executable and the data directory, and ends without the service manager starting it again, on systemd, launchd and the Windows service manager alike. On Windows the executable goes at the next restart, and an `-install` before that restart takes the deletion back. An uninstall pressed in the seconds after a restart ends as an uninstall.
- **The Restart button on the Settings screen brings a Windows service back.** The service is registered so that the service manager starts it again after the restart, and the screen says so beforehand.
- **The monitoring and reconcile intervals are held to an hour, and the log size and the log age to 1048576 MB and 3650 days.** A larger value overflowed and stopped every start, deleted every rotated log at the first line written, or stopped the log file from being written to. A stored or imported value past the ceiling is lowered to it and the startup says so in the log file.
- **A SOCKS5 proxy stored or imported without a scope opens on loopback** rather than on every address.
- **A Host that waits on its host key shows it in its own row**, with the approve button under the badge, on the Hosts screen as on the status screen.
- **A local forward and a SOCKS5 proxy say which half of the address pair opened**, and the status search finds a row by the address it shows.
- **`/metrics` labels the series of a Host with its id**, so two Hosts on one address are told apart.
- **A tunnel that stops while a Host on its route stalls closes that route first** instead of waiting on it. A key that cannot be used is reported once, a dropped forward is counted once, and a session a Host opened after the request gave up is closed.
- **Two installs of one installation, or two update installs, no longer run at once**, and an update install where nothing newer was found is refused.
- **Two certificate replacements no longer leave the server and the database on different certificates.**
- **A sealed file is opened only under the scrypt parameters this build writes**, so a file naming heavier ones cannot hold a core.
- The image is built on golang:1.27.4-trixie and runs on alpine:3.24.4, Echo is 5.4.7, and the module now names go 1.27.

## Notes:

- **A script that used the session cookie alone has to send the key.** Take `csrf_token` and `device` from the body of `POST /api/login`, then send `X-CSRF-Token` on every request and `X-TM-Device` on every login. An API token (`Authorization: Bearer`) works as before and needs neither. The `tm_csrf` and `tm_device` cookies are no longer handed out, and a browser that still holds them is told to drop them.
- **After the upgrade every browser signs in once more**, and is no longer remembered past a hold on the account until that login.
- **Releases from this one on carry `SHA256SUMS.sig`.** An update from this release to a later one checks it. A release without it is not installed by an update.
- **The uninstall on the Settings screen now does what `-uninstall -purge` does.** A Docker Compose container is still started again by `restart: always`, so run `docker compose down` after it.
- **A Windows service registered by an earlier release** is not started again by the Restart button until it is registered again by `-install` or by an update. `sc qfailureflag tunnel-manager` shows `TRUE` once it is.
- **`GET /api/update` carries `install_problem`**, `GET /api/restart` carries `in_place`, and `POST /api/uninstall` carries `service` with what became of the registration, the executable and the data directory.
- **A password is held to 8 to 72 bytes**, as the code has always done; the reference said 12.

# v4.1.10

## Add/fix features:

- **Every dependency is at its newest release**, Echo 5.4.5, validator 10.30.6, x/crypto 0.59.0, x/sys 0.50.0 and the SQLite driver 1.62.0 among them. The image is now built on golang:1.27.4-trixie and still runs on alpine:3.24.3, both pinned by digest. The image workflow logs in with docker/login-action 4.8.0.
- **Echo moves from v4 to v5**, since v4 receives bug fixes only until the end of 2026. The API, the screens and the line the access log writes for a request are what they were, with two differences. A JSON body larger than the body limit is now refused with 413 even when everything past the limit is whitespace, because the body is read whole before it is decoded. And the reason given with `request.body.invalid` for a body that is not valid JSON is worded by the new decoder, for example `unexpected end of JSON input`.

## Notes:

- For those building from the repository: the demo recorder in tools/demo moves to chromedp 0.23.0 and cdproto 0.160.1 and follows the new API of chromedp, which it had not built against since 0.21.0.

# v4.1.9

## Add/fix features:

- **Every dependency is at its newest release**, Echo 4.16.3, x/net 0.62.0 and the SQLite driver 1.61.1 among them. The image is now built on golang:1.27.2-trixie and runs on alpine:3.24.3, both pinned by digest.

## Notes:

- For those building from the repository: the demo recorder in tools/demo moves to cdproto 0.159.0 and its image to alpine:3.24.3.

# v4.1.8

## Add/fix features:

- **Every dependency is at its newest release**, Echo 4.16.2, mimetype 1.4.16 and the SQLite driver 1.61.0 with libc 1.79.1 among them. The image is still built on golang:1.27.1-trixie and runs on alpine:3.24.2, both pinned by digest.

## Notes:

- **The READMEs and the reference say how to start the binary on macOS**: which of the two darwin binaries to take, and that a file downloaded with a browser has its `com.apple.quarantine` attribute removed with `xattr` before it starts. The READMEs also say how to start it on Windows.
- **The READMEs say where the initial password is** for each way the server is started, directly or as an installed service on Linux, macOS and Windows, or with Docker Compose, and how to read it; an installed service keeps it where only root reads it.
- For those building from the repository: the demo recorder in tools/demo moves to cdproto 0.158.6.

# v4.1.7

## Add/fix features:

- **Every dependency is at its newest release**, x/crypto 0.58.0, x/sys 0.49.0, x/net 0.61.0 and the SQLite driver 1.60.1 among them. The image is still built on golang:1.27.1-trixie and runs on alpine:3.24.2, both pinned by digest.

## Notes:

- For those building from the repository: the demo recorder in tools/demo moves to chromedp 0.21.0.

# v4.1.6

## Add/fix features:

- **A description is sized to its text** in the Host list, the service port list and both assignment panels. A short one is as wide as it is, and a longer one is given the width at which it takes two lines, so a table squeezed to the screen no longer breaks it into a word a line. One too long for two lines of the widest cell, about 24rem, is cut with an ellipsis and opens whole when it is pressed, and shows whole under the pointer. The fixed width the two panels gave it in v4.1.5 is gone.

# v4.1.5

## Add/fix features:

- **The Enabled box of an assignment is gone from both panels**, the service ports panel of a Host and the Hosts panel of a service port. A service port is given to a Host by ticking it and taken away by clearing it, so the panels have one box to a row. An assignment given from either panel runs.
- **The Description column of both assignment panels keeps a width a sentence reads in**, in the Hosts panel of a service port and in the service ports panel of a Host. It is the one column of either table that wraps, and it was left what the addresses and the reach did not take, a few letters a line; the table scrolls sideways where the panel is narrower, as it does for the rest.

## Notes:

- **The API keeps `enabled` and `switch`** on `PUT /api/host/:id/service-port`, and `enabled` on both lists, so a script that pauses an assignment goes on working. An assignment switched off through the API can no longer be switched on from the screen: clear it and tick it again, or send `switch` with `enabled` true.

# v4.1.4

## Add/fix features:

- **The Hosts panel of a service port is drawn as the service ports panel of a Host.** It is a table with a tick in its head that takes and releases the rows of the page, a tick on every row, and a reach and an Enabled box beside each row. The Reach to apply list above the table sets one reach on everything ticked, and a row can still be set on its own. Save sends one request for each Host that changed: a Host ticked for the first time is given the service port on the reach and the Enabled of its row, a Host cleared has it taken away, and a Host that carries it already has its reach moved or its tunnel switched on or off where those were changed.
- The demo shows the panel as a table.

# v4.1.3

## Add/fix features:

- **A Host can be reconnected from its row, and the checked Hosts together.** Reconnect drops every connection of the Host, its service port tunnels, its local forwards and its SOCKS5 proxy, and has them made again at once, without changing anything about the Host. Reconnect the checked Hosts above the list does the same for every Host ticked. It is what a change to the SSH server of a Host needs, GatewayPorts among them: the server reads its configuration once for each connection, so a forward that stands keeps the addresses it was opened on until the connection is made again. The box under a forward that names GatewayPorts now says to press Reconnect rather than to switch the Host off and on.
- **`POST /api/host/:id/reconnect`** does the same through the API, and answers how many tunnels, local forwards and SOCKS5 proxies were running over the Host. A token needs the tunnels scope.
- The demo shows the reach list beside each Host in the Hosts panel of a service port.

# v4.1.2

## Add/fix features:

- **The box under a forward says which GatewayPorts put the port elsewhere than asked.** Where the Host is listening at the loopback although every interface was asked for, the box says that an SSH server does this with `GatewayPorts no`, the default of OpenSSH, and that setting `GatewayPorts clientspecified` on the Host, reloading sshd and switching the Host off and on makes the port open where it was asked. Where the Host is listening at every interface although the loopback was asked for, it says the same of `GatewayPorts yes`. The sentence that an answer to a request is not a measurement is no longer drawn where the Host has said what is listening, since that is the measurement.

# v4.1.1

## Add/fix features:

- **Opened and Reachable at say where the port of a service port is open.** Where the Host has said what is listening on the port, the two columns of the status are drawn from that answer and no longer from what was asked for. A port asked for on every interface that an SSH server with `GatewayPorts no` put on the loopback now reads `127.0.0.1` and `[::1]` in both columns, where it read `0.0.0.0` and the address of the Host, which does not reach it. A port asked for on the loopback that `GatewayPorts yes` opened on every interface reads as that, with the address of the Host to connect to. What was asked for is still in the box under the row.
- **The Hosts panel of a service port sets the reach of each Host.** Every Host carries a reach list beside its box, which can be changed while the Host is ticked. A Host ticked for the first time starts on every interface, and changing the reach of a Host that carries the service port already moves that assignment alone. The one list above the Hosts is gone.

# v4.1.0

## Add/fix features:

- **The Hosts of a service port are picked from its row.** Every row of the Service Ports screen has a Hosts button that opens a panel of every Host, with the ones that carry that service port ticked. Tick a Host to give it the service port and clear one to take it away. The Reach of the new assignments list above says what the assignments the panel writes are opened to, and a Host that carries the service port already keeps the reach it holds. Only what was changed is sent when it is saved, one Host at a time, and a Host that refuses the change is named in the panel with what it met.
- **`GET /api/service-port/:id/host` answers one page of the Hosts with the assignments of that service port laid over them**: `assigned`, `bind_scope` and `enabled` of the assignment, and `host_enabled` of the Host. A token needs the read scope. The assignments are changed through `PUT /api/host/:id/service-port`, as before.
- **The add forms of a Host and of a service port leave Assign all service ports and Assign to all Hosts clear**, so a Host or a service port added from the screen carries nothing until it is picked, with the Service ports button of the Host or the Hosts button of the service port.
- **The add form of a local forward opens on The Tunnel Manager server itself** rather than on every interface. The wildcard lets anybody who reaches the Tunnel Manager server into the network of the Host without logging in to it, so it is now chosen on purpose. The edit form opens on what is stored.
- The reference, the READMEs and the demo show the Hosts button.

## Notes:

- **The API keeps its defaults.** A `POST /api/host` without `assign_all_service_ports`, a `POST /api/service-port` without `assign_to_all_hosts` and a local forward created without `bind_scope` are still given every service port, every Host and the wildcard, so a script written for an earlier release does what it did. Only the forms on the screen changed.

# v4.0.2

## Add/fix features:

- **An Edit in a list puts the keyboard where the edit is made.** The Edit of a Host scrolls to its form and puts the caret in the Address box, the Edit of a service port does the same with the Service address box, and the Edit of a local forward puts it in the Target address box of its panel. The caret goes after what is in the box, from the button in the row and from the Actions menu alike, and the Edit of a jump host in the jump route panel now does the same.
- **A tunnel stopped while it is connecting is stopped.** Where a Host or a service port was turned off, deleted or changed just as its tunnel was being connected, the SSH connection that went on to be made was left open: the forwarded ports stayed open on the Host and went on carrying traffic for the tunnel that was stopped, and the tunnel built again for the new settings was refused those ports until that connection ended or the process was restarted. That connection is now closed as soon as it is made.

# v4.0.1

## Add/fix features:

- **The Jump route field of the Host form is as wide as the boxes above and below it.** It was wider than every other field on a wide screen. Its buttons now go on a line of their own under the summary, at the left, and on a narrow screen the summary starts under the pill rather than in the narrow space to its right. In a right-to-left language the login of each step stands beside its name, not at the far side of the field.
- **The jump route pill in the Hosts list is narrower.** Its column takes only the width of the longest pill and its heading, and the three kinds of pill keep one width and centre their words.

# v4.0.0

## Add/fix features:

- **A Host can be reached through jump hosts, along a jump route.** The add and edit forms of a Host have a Jump route field, the Hosts list has a Jump route column, and either opens a panel to pick the jump hosts, put them in order and take them off. The remote tunnels, the local forwards and the SOCKS5 proxy of that Host all take the route, one SSH connection inside the one before, as `ssh -J` does, and no port is opened on a jump host. A route has at most 8 jump hosts, every one of them a registered Host, and only the ones written on it are used, in the order written: the route of a jump host is not followed. Through the API it is `jump_host_ids` on a Host.
- **A connection that stops on its route says where and why.** The status, the local forwards of a Host and the SOCKS5 proxy of a Host name the hop and the Host it stopped at, and a line under the row says what to do about it on that Host: enable it, check its login, approve its host key, or check that it is reached and allows forwarding. A host key waiting on a jump host is waiting on that jump host, not on the Host at the end.
- **A tunnel behind a disabled jump host is an error.** It reads `jump_host_disabled`, is counted in `error_tunnels` and is painted in the colour of an error. The route is kept, and enabling the jump host brings it back.
- **A Host that is the jump host of another cannot be deleted.** The delete is refused with 409 and names the Hosts that use it.
- **Two Hosts may share an address on different SSH ports**, since the same private address is a different machine behind each Host it is reached through. A Host on the address and the SSH port of another is refused with 409 under `host.address.taken`, which names that Host, with the addresses compared without regard to case or to how an IP address is written.
- **`GET /api/host?ids=` reads the Hosts a list of ids names in one request**, up to 1000 of them, which is how the screens read the Hosts on the routes they draw. `ids` named more than once is read as one list of every value it is named with.
- **Two service ports on one service address and port, or on one local port, are refused with 409** under `service_port.address.taken` or `service_port.local_port.taken`, which names the service port that holds them, in place of the 500 the failed write answered. The service addresses are compared without regard to case or to how an IP address is written, as the Host addresses are.
- **A retry is paced by what the connection failed on.** A channel a jump host refuses to open, as where `AllowTcpForwarding` is `no`, does not come right until that server is set up otherwise, so it is retried at the longest wait from the start. A remote port the SSH server denies just after a reconnect is most often the old session still holding it, so the first three denials are retried at the shortest wait before the wait grows as it always did.
- **An alert no longer answers the outage of one Host with the recovery of another.** A forward is watched by the address and SSH port of the Host it goes through and the port it opens as well as its id, so a Host whose address or port was changed, or a new Host given the id of one removed, starts an outage of its own, and the one that was down is forgotten rather than sent an up that names the Host there now.
- **An export carries the ids, and an import replaces the whole tunnel configuration with it.** The file holds the id and the times of every row, the jump routes, the assignments by id, the host keys waiting for approval and the number of every local forward, so it alone puts a configuration back as it was. An import deletes every Host, service port, assignment, local forward and jump route stored here and writes the file in their place, in one transaction. The Settings screen checks the file first and shows how much of each would be deleted and imported before anything is replaced. The account and the settings are not touched.
- **The page controls are under the list they turn**, on every screen and panel that has them.
- **A primary button and a submit button that are disabled are grey**, so they no longer look like ones that can be pressed.
- **The line under a row stays inside the width that shows** and wraps there, so on a narrow screen it can be read whole while the table scrolls sideways.
- **The screens and the documents call the machine tunnel-manager runs on the Tunnel Manager server, and a Host a route passes through a jump host**, in every language. "This machine" read to somebody at a browser on another machine as their own PC, and the several words a Host on a route went by are now one.
- **Every status badge in a column is as wide as the column**, so the badges of one column line up whatever word they carry.
- **The three columns of the jump route panel are the same width**, and a long badge inside a Host card of the panel wraps inside the card instead of pushing out of it.
- **What is typed into the Host form stays when the screen is drawn again**, after a press beside the form, a search, or saving the jump route from its panel.
- The reference and the READMEs say how a jump route works and what an import now does, and the demo shows six Hosts, some of them reached through one or two jump hosts.

## Notes:

- **An import no longer adds and skips: it replaces everything.** The tunnel configuration stored before the import is gone after it, including the Hosts the file does not hold. `overwrite` is gone, and a body that carries it at all, `null` included, is refused with 400 under `import.overwrite.removed`, so a script written for the old import does not replace a configuration without knowing it. Send `dry_run` true first to see what would be replaced. A file from an earlier release still imports, with ids counted from 1 in the order of the file and no jump route.
- **The unique index on the address of a Host now covers the address and the port**, under the name it had. An earlier release still starts on this database, but it does not know the jump routes and connects straight to every Host, and a Host that shares its address with another on a different port stays there.
- **The database gains the `host_jumps` table and three columns on `tunnels`**, `jump_seq`, `jump_host_id` and `jump_reason`. An earlier release passes over both.
- **`error_tunnels` counts the rows in `jump_host_disabled` as well**, so a script that reads it may read a larger number than before.
- **Answers carry new fields**: `jump_host_ids` and `socks_jump_seq`, `socks_jump_host_id` and `socks_jump_reason` on a Host, and `jump_seq`, `jump_host_id` and `jump_reason` on a status row and on a local forward. They are 0 and empty where a connection did not stop on its route.
- **A script that created a service port on the address and port or the local port of another met a 500, and now meets a 409** under `service_port.address.taken` or `service_port.local_port.taken`, on a create and on an update alike. Nothing is written in either case, as before.
- **The error codes, the log ids and the command-line output keep their words.** The English sentences of some refusals and of `last_error` now say the Tunnel Manager server and jump host where they said this machine or a Host passed through, so a script that matched on the sentence rather than on `error_code` has to follow.
- **Registering a Host and registering a service port are documented as the 201 they have always answered**, in the OpenAPI description, and the description of the metrics says that `error_tunnels` is the `error` series and the `jump_host_disabled` series added together.


# v3.16.0

## Add/fix features:

- **The Port reached column and its probe are gone.** tunnel-manager no longer connects to the port a tunnel opens on the Host. That probe was made from this machine, which is not where the clients of a tunnel connect from, and it said nothing about the service behind the port. A port the SSH server would not open is still a tunnel in error, and the box under a row still says what was asked for, what the server answered and what the Host has listening. The advice under a row about `GatewayPorts` and a firewall, which rested on the probe, goes with it.
- **Whether the target of a local forward answers is shown in the local forwards of its Host**, under Target reached. The Host dials the target over the connection the clients of the forward use, once the forward connects and on every reconnect, as before; a forward that is not running shows a dash.
- **Every cell of the status and of the local forwards of a Host stays on one line**, the headings included; a table wider than the screen scrolls sideways, as it did. The Russian headings that were longest are shorter.
- The reference, the manual and the READMEs say what the status shows and where the reach of a local forward is.

## Notes:

- **The status answer no longer carries `forward_reach`, `forward_reach_v4` or `forward_reach_v6`**, on either sort of row. The reach of a local forward is `forward_reach` on the forwards in `GET /api/host/:id/local-forward`, and it is left out of a forward that is not running.
- The columns earlier releases wrote the readings to stay in the tunnels table, so an earlier release opens the database as it did.

# v3.15.2

## Add/fix features:

- **The Port reached column measures IPv4 and IPv6 apart.** A tunnel whose two requests both went up is tried over the family the SSH connection was made on, as before, and over the other family where there is an address for it: the loopback address where the Host is this machine, and the first address of that family a Host registered by name resolves to. Where one family answered and the other did not, the Status screen shows a line for each, IPv4 and IPv6; where they agree it shows the one reading it always did. The status answer carries the two as `forward_reach_v4` and `forward_reach_v6`, and `forward_reach` keeps its meaning.

## Notes:

- A Host registered by an address, and the loopback scope of a Host that is another machine, have no address in the other family to try, so that family reads `unknown` and the column shows one reading.
- Two columns are added to the tunnels table when this release starts. An earlier release opens the database all the same and leaves them alone.

# v3.15.1

## Add/fix features:

- **The Settings screen is cut into tabs**: General, Logging, Alerts, HTTPS, Account, Manage settings, Update and Service. Only the open tab is underlined, so the row still reads as tabs where a narrow screen puts it on two lines. The tab that is open is kept after the `#` of the address, so a reload or a link comes back to it, and a press on a tab no longer sends you back to the first one. What is stored but not being run on yet, with its Restart button, stays above the tabs on every one of them.
- **The log settings have a form and a Save of their own** on the Logging tab. Each of the two forms sends only its own fields, and the server keeps what a save leaves out, so neither writes over the other.
- **The Update screen is the Update tab of Settings.** It is gone from the navigation, and `/ui/update` still opens it.
- **The status and the local forwards of a Host say where a port is reached at.** A new Reachable at column stands beside where the port was opened, with a copy button at the right of each address. A port opened on every interface is the registered address of the Host with the port, or for a local forward the address this page was loaded from; a port opened on loopback is `127.0.0.1:port` and `[::1]:port`, one line each, and copying one says in a toast that it works only on the Host or on this machine. The Opened cell is the address alone, without Host or This machine in front of it, and it and the target of a local forward no longer carry a copy button.
- **The buttons at the end of a row are no longer cut off at the edge.** The panel of the local forwards of a Host was narrower than its table even before the new column, most of all in the longer languages; it is widened, the headings and the scope may take two lines, and where the table is still wider than the screen the buttons of every row in the local forwards and in the Host list fold into one Actions menu. A narrow screen still scrolls the table sideways past that.
- **The API tokens are readable on a narrower screen.** Below 1200 pixels their list is drawn one token to a block, each value after the heading of its column, with the revoke button on a line of its own at the right, and above that the name column keeps a width of its own; six columns squeezed the name and the scopes down to a letter a line and pushed the revoke button past the edge; and a new token, shown once, breaks onto a second line rather than running off a narrow panel.
- **A loopback forward whose Host is this machine is measured.** Where the address the SSH connection was made to is a loopback address or an address of this machine, the Port reached column tries `127.0.0.1` at the port, or `[::1]` where only the IPv6 request went up, and reads reachable or unreachable. It read unknown before, as it still does for the loopback scope of a Host that is another machine. An unreachable row of this kind says under it that the port did not answer on this machine, rather than pointing at GatewayPorts and a firewall.
- **Making an API token says plainly why it asks for the password**: a token can use every scope it was given, with no password, until it expires or is revoked.
- **The scopes of a new API token are listed one to a line, in the colours of the theme**, rather than two to a line in the grey frame of the browser, where a long name broke under its own box; and **the PEM of the certificate has room under it** before the buttons.

# v3.15.0

## Add/fix features:

- **An export and an import of the tunnels ask for the password of the account.** Exporting the tunnels or the settings, and importing the tunnels, take `account_password` beside the password of the file, on the Settings screen and in the API, from a session and from a token alike. The file carries every Host password, private key and passphrase, the mail password and the webhook address, so a stolen session or a `transfer` token no longer hands them out on its own, and an import can no longer put a different trusted host key in place without the password that replacing one asks for. A wrong password is answered with 401 and does not sign the screen out. The import of the settings is left as it was.
- **Making an API token asks for the password of the account**, and **changing the username or the password revokes every token**, the ones that never run out included, in the same transaction as the change. The answer says how many went in `tokens_revoked`, and the screen says so beside the sessions it signed out. A change that is refused leaves the tokens where they were.
- **Every call that asks for the password again is held to the limit of the login when the attempts come at once.** Clearing the logs, installing an update, approving a host key, the uninstall and the account change let every one of many requests sent together reach the password check; now at most the number the limit allows are checked and the rest are answered with 429.
- **The client address comes from the connection unless `-trust-proxy-headers` is given.** Without the flag, `X-Forwarded-For` is believed nowhere: not by the login limit, not by the access log. With it, the rightmost entry of `X-Forwarded-For`, the one the proxy in front appended, is the address the login limit counts and the access log and the API write, so a client that writes its own header in front no longer steps past the limit. The reference shows the nginx line that appends it.
- **A tunnel no longer drops because the process ran out of file descriptors.** A SOCKS5 proxy, a local forward or a service port that meets an accept error such as too many open files waits, from 5 ms up to a second, and goes on accepting, and the connections it already carries stay up. The connections forwarded at once are held below the file descriptor limit of the process, 256 short of it, so the API, the database and the log still have descriptors to open; a connection over that is closed as it arrives and counted in a log line once a minute.
- **A log or key file path that names another file of the installation is refused.** The log file on the key file, either of them on the database or its `-wal`, `-shm` or `-journal`, or on the initial password file, is refused on save and on a settings import, compared after cleaning the path and without regard to case, and one already stored is put back to its default at the start with a warning. Before, a log path on the key file wrote the log into the key and the next start stopped.
- **The container runs as `tm`, uid and gid 10888, and not as root.** The image still starts as root to hand `/data` over: whatever in it is not owned by 10888 is changed to it, and the program is then started as `tm` with su-exec. A `user:` other than root in docker-compose.yaml is honoured as it is.
- **The reference says to give a `settings` token only to automation you trust**, since the test of an alert connects from this server to the address it is sent and answers with why it failed, and that where `fs.file-max` is close to the file descriptor limit of the service, the limit should be lowered.

## Notes:

- **A script that exports or imports the tunnels, or makes a token, has to send `account_password`.** Without it the call is refused with 400 under `export.account_password.required`, `import.account_password.required` or `token.account_password.required`.
- **Changing the username or the password now revokes every API token.** A script that uses one needs a new token after the change.
- **The container changes the owner of `./_data` to 10888 on the first start** of this image and runs the program as that uid. On the host the files stay owned by 10888; to go back to an image that runs as root nothing has to be changed, since root reads them.

# v3.14.1

## Add/fix features:

- **Mail alerts start on SSL/TLS, port 465, logged in with LOGIN.** Picking a security mode on the Settings screen fills the port box with the usual port for it, 25, 587 or 465, and nothing is stored until Save is pressed. A mail server that is already stored keeps its mode, port and login, and an installation with no mail server set shows the new starting values.
- **The alerts card says what is sent where.** With no webhook address nothing goes by webhook, and with no mail server nothing goes by mail. The recipient box says that a space after a comma is optional.
- **A copy button stands beside the PEM of the certificate** on the Settings screen.
- **Narrow screens hold together.** The search boxes span the width. Save has a line of its own in the alerts card and the two test buttons share the next. In the local forwards of a Host, where a forward is opened and the address it reaches stay on one line, with the copy button beside the address, and so does the Opened cell of the status.
- **The README says how Tunnel Manager differs** from a forward left to itself: reverse tunnels built from service ports, local forwards on the same Hosts, records kept up by the reconcile pass, reach chosen per forward and measured, alerts, and settings kept in one place.
- **The animation at the top of the README was recorded again** on this release. It opens each of the three services through the port the Host opened for it, and plays a little slower.

## Notes:

- The notes of v3.14.0 hold for an installation that comes from before it: the API fields that held an address are renamed, and a database it has started on cannot be opened by an earlier release.

# v3.14.0

## Add/fix features:

- **An alert goes to a webhook or by mail when a forward stays down.** A tunnel, a local forward or a SOCKS5 proxy that has been without a connection for the delay on the Settings screen, 300 seconds to begin with, is reported once as down and once more when it is connected again. The webhook is posted a JSON object naming the event, the kind, the Host, the port, when the outage began, the last error and the host name of this system; the mail carries the same in plain text, over STARTTLS on 587 to begin with, logged in with PLAIN, the certificate of the server checked unless that is switched off. A button beside each sends a test with what is on the screen before anything is saved.
  - The mail password, the webhook address and the mail server with its port, user and addresses are stored encrypted with the key file. A read of the settings says whether a webhook address and a password are stored and never what they are, and a save that changes where mail goes has to carry the password again.
  - Nothing is sent until a webhook address or a mail server is set, so an upgrade sends nothing.
- **A script can call the API with a token.** A token is made on the Settings screen with the scopes it may reach and a lifetime of 30, 90 or 365 days or none, and is sent as `Authorization: Bearer`, with no session cookie and no CSRF header. It is shown once and kept as its SHA-256. No token reaches the account or the tokens, and none can be turned into a session.
- **`GET /api/metrics` answers in the Prometheus text format**: how many forwards are in each status, what should be running, whether each running forward is connected and how often it has retried, and how many Hosts wait for a host key. A token with the read scope scrapes it.
- **A Host, a service and the target of a local forward can be a host name.** Each takes a name as well as an IPv4 or IPv6 address, and the name is looked up at every connection rather than when it is stored, so a name that moves is followed. The target of a local forward is looked up by the Host.
- **The Hosts, the service ports and the status can be searched.** A box over each table narrows the rows to those that hold the text, and the API takes the same as `q` on `GET /api/host`, `GET /api/service-port` and `GET /api/status`. The pages and the number of rows are taken over what matched, and the four counts of the status stay over the whole installation. The Logs screen searches the lines it has read.
- **A connection that keeps failing waits longer before each try.** The first wait is the monitoring interval and each failure in a row doubles it, up to the new setting Longest wait before reconnecting, 60 seconds to begin with and 1 to 3600, which takes hold at the next start. A connection that stands starts over at the interval. A Host that is down for an hour is no longer asked every five seconds by every tunnel, forward and proxy it carries, with a log line for each.
- **The monitor waits as long as the monitoring interval for the SSH server**, never less than 3 seconds, both to reach it and for the keepalive reply. It waited half of that for the reply, with a deadline on the connection that could cut the traffic the forwards were carrying, while a live server on a busy link answers behind that traffic.
- **A local forward can be limited to the client addresses you allow.** Allowed client addresses on a forward opened on every interface takes addresses and CIDR blocks the way the SOCKS5 proxy does, and a client from anywhere else is closed before anything is dialled for it. Empty lets anyone in, which is what every stored forward keeps.
- **An assignment can be switched off without being taken away.** The Enabled box against a service port in the panel of a Host pauses that one tunnel and keeps the assignment and its reach, and `PUT /api/host/:id/service-port` takes `switch` and `enabled` for it. An export carries the ones that are off in `assigned_enabled`.
- **A copy button stands beside the fingerprints, the ssh command of the SOCKS5 warning and the addresses** on the Status, Hosts and Settings screens.
- **A delete, a new certificate and a restart are asked about in a dialog of the page** rather than in the confirm box of the browser.
- **Tunnels are cleaned up where they were not.**
  - An SSH connection whose forwarded port was refused is closed. It was left open, one more for every try.
  - A tunnel whose row could not be deleted as it stopped is forgotten all the same, so the next pass starts it again rather than taking it for one that runs.
  - A status written by a tunnel as it stopped no longer puts back the row the stop had just deleted.
  - A dropped connection adds one to the retries of its row, where the monitor and the connection could add one each.
  - The desired count of the status is the one the last reconcile pass worked towards, rather than a fresh read of the tables on every refresh, so it matches what the loop is starting. A change shows in it once the pass it wakes has run.
- **The API holds up under what it did not.**
  - A handler that panicked between opening a transaction and committing it left the one database connection taken, and every request after it waited for good. The transaction is rolled back.
  - Logins sent at the same moment all passed the limit on failed logins before any of them was counted. A login waiting for its password check counts against the limit now.
  - A chunked body past the body limit, 1,000,000 bytes and 32,000,000 for the imports, was read in full. It is cut off and answered 413, the answer a body whose length says it is too long already got.
- **The screens stop doing what nobody asked.**
  - A screen whose draw failed while the server was down drew itself again without end, and the line saying why never showed. The line goes up and the next refresh tries again.
  - A refresh is not taken while the one before it is still waiting, or while the tab is hidden, and a read that has not answered in 15 seconds is given up. A tab that comes back into view refreshes at once.
  - A panel left open when the screen changes, the back button included, is closed.
- **The screens in every language count three settings where they counted two intervals**, in the Manual and in what a settings export carries.
- **The update settings take hold as soon as they are saved.** Whether to check for a release, how often and whether to install it on its own were answered as waiting for the next start, which asked for a restart nothing needed: the update loop reads them again every minute. The Manual lists them with the settings that apply at once.
- **What a settings export carries is listed in full**, the display language, the update settings and the alerts included, and it says that the mail password, the mail server and the webhook address are in the file in the clear under the password of the file.
- **The reference says a SOCKS5 proxy opens on this machine alone by default**, which it has done since v3.13.6. It said every interface.
- **The animation at the top of the README was recorded again** on this release.

## Notes:

- **The API fields that held an address are renamed**: `ip` on a Host is `address`, `service_ip` on a service port is `service_address`, and `target_ip` on a local forward is `target_address`, in what is sent and in what is answered, the host key list included. A request that still sends an old name is refused with 400 under `request.field_renamed`, naming both, rather than having the field dropped without a word. A file exported by an earlier release still imports.
- **A database this release has started on cannot be opened by an earlier release.** The first start renames the columns and their indexes to the new names in one transaction, and an earlier release looks for the old ones. Keep a copy of the database file from before the upgrade if you may go back.
- An assignment stored before this release runs, as it did. The first start switches on every assignment that has no answer.
- The notes of v3.13.3 hold for an installation that comes from before it: a data directory from a release before v3.7.0 keeps the mode it has, and the rest of the upgrade note of v3.7.0 still holds.

# v3.13.6

## Add/fix features:

- **A generated certificate is good for 825 days again, so an iPhone or a Mac can trust it.** v3.2.3 raised it to five years on reading Apple's 398 day rule, which is for roots shipped with the system. The earlier 825 day rule covers every TLS server certificate, a root the user added included (support.apple.com/en-us/103769), so an iPhone that had imported and trusted a five year certificate kept refusing it: the warning stayed, and Chrome on iOS never fetched the icons of the page, showing a globe in the tab.
- **A new SOCKS5 proxy is opened on this machine alone unless the wildcard is picked.** The proxy asks for no password, so the reach that opens it to other machines is one to choose rather than one the form starts on. With this machine alone picked, the form says how to use the proxy from another machine: the ssh command that carries it there, with the port typed in the SOCKS5 port box. An API request that leaves socks_bind_scope out gets loopback where it got the wildcard. A Host that is stored keeps the scope it has.
- **The status screen no longer explains a no from the SSH server that the Host has already answered.** A server set to bind every interface takes both families on the first request and says no to the second. Where the Host then names both addresses of the pair as listening, both are open, and the box under the row that told what the no does not mean is left out.
- **The animation at the top of the README was recorded again** on this release.

## Notes:

- A script that adds a Host with socks_enabled and without socks_bind_scope now opens the proxy on loopback. Send socks_bind_scope wildcard to keep it open to other machines.
- **A certificate generated before this release keeps its five years until it is replaced.** Press Make a new certificate on the Settings screen, then import the new one wherever the old one was trusted. A certificate installed by hand is not touched.
- The notes of v3.13.3 hold for an installation that comes from before it: a data directory from a release before v3.7.0 keeps the mode it has, and the rest of the upgrade note of v3.7.0 still holds.

# v3.13.5

## Add/fix features:

- **A redrawn icon shows in the tab after an update.** A browser keeps the icon of a site apart from its cache and does not ask again whether it moved, so the icons of v3.13.3 stayed old in a tab that had seen the earlier ones, reload or not. Each icon the page links to carries a hash of the file in its address now, so an icon that changes is one the browser has not seen and fetches.
- **The ssh command in the SOCKS5 warning names the port that is typed.** It named 1080 whatever the port was, with a note to put the port in its place. It follows the SOCKS5 port box as it is typed, and sits on a line of its own so that it can be copied whole: written into the sentence it carried invisible marks of direction, and a command copied with them is one ssh refuses.
- **The allowed client addresses of a SOCKS5 proxy say that a space after a comma is optional.** 203.0.113.0/24,198.51.100.7 and 203.0.113.0/24, 198.51.100.7 are read the same, as are addresses separated by spaces alone.
- **The animation at the top of the README was recorded again** on this release.

## Notes:

- The notes of v3.13.3 hold for an installation that comes from before it: a data directory from a release before v3.7.0 keeps the mode it has, and the rest of the upgrade note of v3.7.0 still holds.

# v3.13.4

## Add/fix features:

- **The Kind column of the status screen keeps its name on one line.** Service port and Local forward broke at their space when the table ran short of room, which made the column one word wide and read as two values stacked in one cell. The column is as wide as its longest name now, and a table that does not fit scrolls sideways as it did before.
- **The animation at the top of the README was recorded again** on this release.

## Notes:

- The notes of v3.13.3 hold for an installation that comes from before it: a data directory from a release before v3.7.0 keeps the mode it has, and the rest of the upgrade note of v3.7.0 still holds.

# v3.13.3

## Add/fix features:

- **A SOCKS5 proxy asked for on every interface is warned about in red.** The proxy asks for no password, so on every interface it lets anyone who reaches this system on its port into the network behind the Host, unless Allowed client addresses says who may. The Host form says so under the choice, in red, and says how to reach a proxy kept to this system alone from another machine instead: `ssh -N -L 1080:127.0.0.1:1080 user@this-machine`, then 127.0.0.1:1080 in the browser there. The default is unchanged and nothing is refused.
- **The login screen no longer tells a first visit that its session ended.** Any refusal for want of a session sent the page to the login with that line, including the first one a browser that had never signed in meets on its way there. It is said only to a browser that has signed in since.
- **The database and the log no longer narrow a directory that was already there.** Each set the directory it was put in to 0700 at every start, so a database or a log pointed at a shared directory such as /tmp took the sticky bit and every other user's access off it. Only a directory the program makes itself is made 0700. The files inside are still 0600.
- **The icons are drawn again, from an SVG.** The page offers the SVG as well as the PNG and ICO sizes, which are rendered from it, the 16 pixel one being a simplified drawing that stays legible at that size. The SVG is also what sits beside the title of every README.
- **Every dependency is at its newest release**, gorm 1.31.2, validator 10.30.5, echo 4.15.4, zap 1.28.0 and the SQLite driver among them. The image is built on golang:1.27.1-trixie and runs on alpine:3.24.2, both pinned by digest.
- **The animation at the top of the README was recorded again**, with three service ports added and the local forward moving on without waiting for it to connect.

## Notes:

- An installation that upgrades from a release before v3.7.0 keeps the mode its data directory already has, where v3.7.0 made it 0700. The database, its key and its log are 0600 either way.
- The rest of the upgrade note of v3.7.0 still holds: every Host stops until its key is approved, and a stored path outside the data directory is put back to its default.
- For those building from the repository: `make update` moves both modules to their newest dependencies, the workflows run on Ubuntu 26.04 with every action pinned to a commit, and the test-server directory is gone.

# v3.13.2

## Add/fix features:

- **The Manual no longer says the Status screen leaves local forwards out.** It said local forwards were not counted there, which stopped being so in v3.13.0 when they were put in the same table as the tunnels, and again in v3.13.1 when the counts were made to cover both. It now says where they stand and what the Port reached column of a forward is a reading of.
- **The Manual names the columns the Status screen actually has.** It walked through the three addresses of a tunnel as Server, Local and Remote, and the last two were renamed Opened and Reaches in v3.13.0 because the table holds forwards that run the other way. It gives the names in use and says why they are not Local and Remote.
- **The Manual says a local forward is measured too.** The passage on Port reached described the connection made to the Host and nothing else, so a reading on a forward row had nothing behind it. It says that a forward is measured at the same moments and the other way about, the target being dialled from the Host.

All three are wording on the Manual screen, in every language. Nothing else changed.

## Notes:

- The upgrade note of v3.7.0 still holds: every Host stops until its key is approved, a stored path outside the data directory is put back to its default, and the data directory becomes 0700.

# v3.13.1

## Add/fix features:

- **The counts over the status table are four, and each counts the tunnels and the local forwards together.** They were six, three about the tunnels alone and three about the local forwards, over a table that had just been made to hold both sorts in one. A local forward is a tunnel to whoever is reading the screen, so the counts read Desired, Connected, Reconnecting and Errors over everything in the table.
  - The count of rows is gone. The table says how many rows there are, and the page controls under it say so in words, so a box over the table holding the same number was the screen counting its own rows back at the reader.
  - Errors and Reconnecting are apart because they leave the reader with different work. A row that is reconnecting is on its way back by itself and one in error is waiting for somebody.
- **A local forward says whether its target answered.** The Port reached column was empty on a local forward, because nothing had ever measured one: the target was only ever dialled when a client turned up on the local port. It is dialled once from the Host over the same SSH connection a client would use, as soon as the forward comes up, and the column reads reachable or unreachable the way it does on a tunnel.
  - The advice about GatewayPorts and PermitListen that sits under a tunnel whose port did not answer is not drawn under a local forward. Every line of it is about a port the SSH server was asked to open on the Host, and a local forward asks for no such port.

## Notes:

- `GET /api/status` no longer answers `total_tunnels`, `total_local_forwards`, `connected_local_forwards` or `desired_local_forwards`. A script that read any of them reads nothing now.
- `desired_tunnels` and `connected_tunnels` keep their names and count more than they did: the local forwards are in them as well as the tunnels. `reconnecting_tunnels` and `error_tunnels` are new and count both sorts too. `total_rows` is unchanged and is what the pages are cut from.
- `forward_reach` is on a local forward row as well now. On a tunnel it says whether the port opened on the Host answered a connection from here; on a local forward, whether the target answered one dialled from the Host.
- The upgrade note of v3.7.0 still holds: every Host stops until its key is approved, a stored path outside the data directory is put back to its default, and the data directory becomes 0700.

# v3.13.0

## Add/fix features:

- **The status screen holds the local forwards beside the tunnels.** It read the tunnel table alone, so a local forward was somewhere else entirely although it is the same thing seen from the other end: an SSH connection to a Host carrying a port. Both are in one table now, one page at a time, with a Kind column saying which sort a row is.
  - The columns that named a side are gone. A service port is opened on the Host and read from here, a local forward is opened here and read from the Host, so Local and Remote meant opposite things on the two sorts. They are Opened and Reaches, and each cell says which machine it is talking about, since the addresses themselves look alike.
  - The counts above the table are six rather than three. Folding them together would make one number out of two things that are fixed in different places.
  - `GET /api/status` answers both sorts in `tunnels`, each row carrying `kind`. A row of a local forward carries no `sp_id` and no `forward_reach`. The three counts that were there keep counting the tunnels alone, and `total_local_forwards`, `connected_local_forwards`, `desired_local_forwards` and `total_rows` are beside them.
- **A local forward is numbered within its Host.** It was known by a number that ran across the whole table, so the first forward of the second Host was 4 and nothing said why. The Host and the place on it are what a forward is named by, and the first forward of one Host and the first of another are both number 1.
  - The three paths that read, change and delete one are `/api/host/:id/local-forward/:number`, where they were `/api/local-forward/:id`. Adding and listing are unchanged.
  - A forward added is given the lowest number its Host is not using, so the gap a delete leaves is filled and the numbers of a Host run 1, 2, 3 with nothing missing.
- **The icons are drawn from the full size artwork**, and the icon sits beside the title of every README.
- **The animation at the top of the README was recorded again**, with a scene for the status screen holding a row of each sort.

## Notes:

- **The first start after this upgrade numbers the local forwards that are stored.** Each Host's forwards are numbered from 1 in the order they were added, which is the order the panel has been listing them in, and the move is one transaction: an installation that fails half way through comes back up on the table it had. A file exported from an earlier release carries no numbers and is unaffected.
- A script that reads `GET /api/status` and counts the rows of `tunnels` as tunnels now counts the local forwards with them. `kind` is what tells them apart.
- The upgrade note of v3.7.0 still holds: every Host stops until its key is approved, a stored path outside the data directory is put back to its default, and the data directory becomes 0700.

# v3.12.1

## Add/fix features:

- **A local forward can be switched off.** One that is switched off opens nothing and makes no SSH connection, while it keeps its local port, so no other forward, proxy or setting can take the port while it is off. Its state reads off, apart from disabled, which is still what a forward on a disabled Host reads.
- **The local forwards of a Host are listed the way the other lists are.** The panel has checkboxes, pages, buttons for the checked rows (Enable, Disable and Delete, folded into one menu where they do not fit), and Edit, Enable or Disable and Delete on each row. Add sits at the top right of the list, and Add and Edit open the form in a second window over the panel: a save closes it and says so on the window, and a refusal is shown as before while the form stays open with what was typed.
- **The list of a Host's local forwards takes page and size.** `GET /api/host/:id/local-forward` answers the shape the other lists do, the rows under items with total, page and size, where it answered a bare array before. A script that read the array reads items now.
- **The Korean screens call the machine tunnel-manager runs on the system.** The local forward and SOCKS5 wording added in v3.12.0 used a different word for it than every other Korean screen does.

## Notes:

- The database gains enabled on the local forwards. The first start switches on every local forward stored before, so nothing that was running stops.
- The upgrade note of v3.7.0 still holds: every Host stops until its key is approved, a stored path outside the data directory is put back to its default, and the data directory becomes 0700.

# v3.12.0

## Add/fix features:

- **A Host can carry local forwards.** A local forward runs the other way from a tunnel: this machine opens a local port, and every connection to it goes over the SSH connection of the Host to a target the Host reaches, which is what `ssh -L` does, kept up the way a tunnel is. They are added, changed and deleted from the Local forwards button in the row of a Host, and through `/api/host/:id/local-forward` and `/api/local-forward/:id`.
  - A local port opens on every interface unless the forward is set to this machine alone, and it cannot be the port of another forward, of a SOCKS5 proxy or of this server.
  - A forward runs while its Host is enabled, is built again when the connection drops, and stops on a refused login or host key until that is put right. Its state is shown in the panel.
  - The tunnel file carries the local forwards of each Host. A file from an earlier release leaves the local forwards of a Host as they are.
- **A Host can open a SOCKS5 proxy.** A box on the Host form turns it on, with the port (1080 to begin with), where it is opened and which client addresses it answers. A browser set to the proxy reaches whatever the Host reaches, names included, since they are looked up on the Host. It answers CONNECT and asks for no password, so an empty list of client addresses on every interface lets anyone who can reach this machine into the network behind the Host. The Host list shows the port and the state of the proxy.
- **The server starts on another port when the stored one is taken.** It used to stop, which left no screen to change the port on. The port it moves to is logged with the reason and is not stored; the next start tries the stored port again, a restart from the Settings screen tries the one it was running on first (on Linux and macOS; on Windows the service manager starts it afresh), and the Settings screen lists the port as waiting for a restart.
  - A port the stored API port meets on a local forward or a SOCKS5 proxy is refused on the Settings screen and on a settings import, with a window that offers to move either one. `-reset-settings` warns when it puts the port back onto one of them.
- **Windows is looked after.**
  - A Windows installation starts again on the data it made. The check on the mode of the key file refused every start after the first.
  - The key file, the initial password, the database with its journal files, the logs and the directories made for them are kept to their owner, SYSTEM and Administrators, and files an earlier release left readable to other accounts are narrowed at startup with a line in the log.
  - A port held by another program on any address, or kept by Windows for itself, is seen as taken by the server, the local forwards and the proxies.
- **The SSH handshake is bounded by the connection timeout.** A server that accepted the connection and said nothing held a tunnel from ever trying again.
- **The screens:**
  - The card is wider on a wide window, so the Host list shows its buttons on one line; running text keeps its old measure. A list too wide for its window scrolls sideways, and the buttons over it that act on the checked rows fold into one menu where they do not fit.
  - The status badges, and the kind, the action and the reason of every row an import reports, are said in the language of the screen, and a settings import shows what it put back to the default.
  - After a row button, a button over the checked rows or a closing panel draws the list again, the keyboard focus goes back to where it was rather than to the top of the page.
  - The pages carry an icon, also answered at `/favicon.ico`.
  - The Manual screen explains local forwards and the SOCKS5 proxy.

## Notes:

- The database gains a table for the local forwards and four columns on the Hosts for the proxy. They are added on the first start; a proxy is off on every Host that was stored before.
- On Windows the first start narrows who can read the files named above, and says so in the log.
- The upgrade note of v3.7.0 still holds: every Host stops until its key is approved, a stored path outside the data directory is put back to its default, and the data directory becomes 0700.

# v3.11.2

## Add/fix features:

- **A save of the settings says what it did rather than that it was made.** The Settings screen read the answer and told the three cases apart; the HTTPS switch and the Update screen said the setting was stored whatever came back. So turning the switch to the value it already had said it was stored and would be taken up at the next start, and changing how often a release is checked for said only Saved although it waits for a restart. The three read the same answer now.
- **Signing out, and setting the account up, are said on the window.** Both were carried to the screen they land on as a line above it, which on the login is a line in the way of the box to type in and on the status screen is a line over what the reader had just got to. The line that asks for a username and a password stays where it is: it is what to do rather than what was done.
- **A setup that somebody else had already made is said as the refusal it is.** It was written as an information line, which is what a screen says when nothing went wrong. It goes up on the window and stays above the login, as every other refusal does.
- **The Update screen says check where it used to say look.** Its own keys, its own server fields and every other language already said check: the button read Look now, and update_check_interval_hours was labelled Look every (hours).

## Notes:

- The upgrade note of v3.7.0 still holds: every Host stops until its key is approved, a stored path outside the data directory is put back to its default, and the data directory becomes 0700.
- Nothing about the database changes in this release.

# v3.11.1

## Add/fix features:

- **A box that is checked is called checked.** The English screens said a row was ticked while every other language already says it in its own word, and the box itself is checked in the markup and in what a screen reader announces. The one tick left is the period the reconcile loop runs on, which is not a box.
- **A save that changed nothing says so rather than saying it was stored.** Being stored is the part nobody is asking about at that moment.

## Notes:

- Only the wording changes in this release. Nothing behaves differently.
- The upgrade note of v3.7.0 still holds: every Host stops until its key is approved, a stored path outside the data directory is put back to its default, and the data directory becomes 0700.
- Nothing about the database changes in this release.

# v3.11.0

## Add/fix features:

- **A message that says something went through is shown on the window rather than above the screen.** A form is often submitted from well down a long list, and a line written above the screen is then somewhere the operator is not looking. It appears at the top of the window wherever the page is scrolled to and takes itself away after a few seconds.
  - **A refusal is shown in both places.** It goes up on the window so that it is seen, and stays above the screen so that it can be read: a refusal is read rather than glanced at, and is often longer than a few seconds of reading.
- **Changing the language says the message again in the new words.** A message on the screen was the finished sentence, so it stayed in the language it was written in. It is now held as the making of the sentence and made again whenever the page is drawn. A refusal from a server this screen has no wording for stays as the server sent it, there being nothing to make it from.
- **A failed install is written above the screen as well as on the window.** The line waited for whatever drew the screen next, which on a screen that refreshes nothing is the next thing that is pressed.
- **The service ports of a Host are drawn as a table.** The panel listed them as rows of its own making while the two screens behind it draw the same things as tables, so the same service port was read one way on one and another way on the other. It is the same table now, with the same headings and the same box on the heading that takes the page.
  - The box says nothing when it is pressed. On the lists a tick is a selection and what it selected is worth a count; here a tick is the assignment itself, and the panel already says that nothing is stored until it is saved.
  - What is ticked still outlives the page it was ticked on, which is what this panel differs in: a tick dropped on the way to the next page would be an assignment taken away from a Host without anybody saying so.

## Notes:

- The upgrade note of v3.7.0 still holds: every Host stops until its key is approved, a stored path outside the data directory is put back to its default, and the data directory becomes 0700.
- Nothing about the database changes in this release.

# v3.10.1

## Add/fix features:

- **The Update screen says how the install turned out.** The page reloaded itself when the install was over and said nothing about it, so whether the release went on was something to work out from the number at the foot of the screen. What was running and what was asked for are written down as the install starts, and are read once the page comes back with both a version and the words to say it in.
  - A version other than the one asked for is named rather than called a failure. The install fetches the newest release, and a newer one may have landed between the check and the press.
  - The message is said once and then forgotten, and one left behind by a page that was closed mid-install is dropped rather than shown late.

## Notes:

- The upgrade note of v3.7.0 still holds: every Host stops until its key is approved, a stored path outside the data directory is put back to its default, and the data directory becomes 0700.
- Nothing about the database changes in this release.

# v3.10.0

## Add/fix features:

- **The rows of a list are ticked and acted on together.** The Host list and the service port list carry a box on every row and one on the heading that takes the page. A tick reaches the rows of the page it was made on and no further, so a press never touches a row nobody looked at.
  - **Ticked rows are deleted in one press.** What is about to go is put in front of you as a list first, because the rows do not come back and a count is not something to agree to. Each row is still its own request, so one that is refused leaves the rest deleted and comes back named, with what it was refused for.
  - **Ticked Hosts are turned on and off in one press.** A Host already in the state being asked for is passed over rather than written, and what was passed over is counted in what comes back.
  - **Ticked service ports are assigned to Hosts from the service port list.** An assignment could only be made from the Host that was to carry it, so putting one service port on twenty Hosts meant opening twenty panels. The reach is written on the assignments the press creates, and a Host already carrying one keeps the reach it has.
- **A page of service ports is assigned to a Host in one press.** The panel that assigns them takes the page it is showing and leaves the other pages as they were, and it says how many rows it took, since clearing the box takes an assignment away from each of them.
- **The row of controls over a list carries page numbers.** The way through a list was the page on either side and a line saying where in it you were, so a list of twenty pages was reached by pressing Next nineteen times. The numbers around the page being read are there now, with a pair of buttons that move that run of numbers without moving the page, so a page far from this one is one press away. The run comes back to the page being read as soon as the page turns.

## Notes:

- The row of controls still appears only once a list is longer than the smallest page size, which is ten.
- The upgrade note of v3.7.0 still holds: every Host stops until its key is approved, a stored path outside the data directory is put back to its default, and the data directory becomes 0700.
- Nothing about the database changes in this release.

# v3.9.2

## Add/fix features:

- **A container image is published for each release.** Tagging a release now builds `linux/amd64` and `linux/arm64` and pushes them to `ghcr.io/jollaman999/tunnel-manager`, under the version and under `latest`. `docker-compose.yaml` runs that image instead of building the working tree, so a compose up brings up the release rather than whatever happened to be checked out. Write a version in place of `latest` to stay on one.
- **The language picker and the theme switch sit on the line of the title on the login screen.** They were eight pixels below it. Those screens carry the two on the row of the heading itself, and a heading carries the space that goes under it; centring in that row centres each item with its space, so the title sat above the middle of a row its own margin had made taller and the switches sat on that middle. Measured at four widths, the two are on one line now, and neither the title nor anything under it has moved.
- **The screens call a Host a Host wherever the menu does.** The same thing was named two ways from one sentence to the next. An SSH host key is not the entity, so it stays as it was and only the entity follows the menu. The same was done for Service Port, in English, Spanish and Portuguese.
- **The notice that follows an assignment reads correctly for a count of one.** It carries two or three counts but only one of them could pick which wording was used, so it read "1 service ports assigned" whenever the reach was what had changed. The counts sit behind labels now, which no language has to agree with.
- **The panel that assigns service ports says that ticking is not saving.** It told the reader a tick survives the other pages and left them to work out that surviving is not being stored.
- **The reference documents the three endpoints that approve a host key**, in all four languages it is written in, along with the two host key counts, `error_kind` and `listen_addresses` that `GET /api/status` returns.

## Notes:

- Saving settings binds the request to a body of its own that names only the sixteen fields the screen sends. Nothing was writable that should not have been; the boundary is now written down so that adding a field the server owns cannot open one.
- The upgrade note of v3.7.0 still holds: every Host stops until its key is approved, a stored path outside the data directory is put back to its default, and the data directory becomes 0700.
- Nothing about the database changes in this release.

# v3.9.1

## Add/fix features:

- **The Installing screen waits for the service and loads the page itself.** It said the install had started and left the operator to load the page again by hand, because nothing on this end is told when an install finishes: the process that would say so is the one being replaced.
  - What it watches for is a different version answering rather than the server answering at all. The service is stopped only after the release has been fetched and checked, so for the whole of the download it is the old process that answers, and a page that took an answer for the install being over would reload onto the version it started from and call it done.
  - Three minutes is the longest it waits. The end that fetches allows the download two minutes on its own and the restart follows that, so a page giving up at two would reload in the one window where nothing is there to answer. It costs nothing when things go well, because the wait ends as soon as a new version answers.
  - The bar is how much of that wait has gone by and not how far the install has got, which is not something this end knows. Its width is written on each ask rather than moved by a transition, so it never glides on through a gap where nothing was learned.
- **The addresses of a forward are drawn only where they differ from what was asked for.** On a forward that went up the way it was asked to, all four sentences said so, under every row of a screen of tunnels. It is drawn now where one of the two requests was turned down, where the port did not answer a connection this end could open, or where the Host, asked what it has open on that port, named something other than what was asked for. The last of those is the one worth the room: a server set to bind every interface ignores a request for the loopback and opens the port to its whole network.
- **A count is said the way each language says it.** A catalog holds a sentence for one and a sentence for many, and two are not enough everywhere.
  - Russian puts 21, 31 and 101 in the same class as 1, so the screen said one other client had been signed out when it had been twenty-one, and called twenty-one hosts that one host.
  - Arabic tells apart none, two, a few and many, and had the form for a few standing in for all of them.
  - Chinese, Vietnamese and Thai have no plural at all, so their sentence for one is never chosen and their sentence for many was pointing at one thing with a word for several.
- **A path in an example is no longer drawn in pieces on a screen that reads right to left.** The hint under a stored path built its example from the directory the database is in and a tail written into the catalog. The directory is a value and is laid out as one run; the tail is not, so the end of the path came before its beginning. The whole example is one value now.
- **An address is no longer turned round on a screen that reads right to left.** Each value written into a sentence was held apart on its own, which is right for a value standing alone and wrong for two the sentence joins: the colon between them took the direction of the sentence and the address came out as the port, the colon, and then the host. Measured in a browser before and after, on the same string.
- **Every catalog was read as the language it is for.** They passed every check there is and still read as translations.
  - Three had a sentence the wrong way round. "Host is trusted on this key" is this end deciding to trust that Host, and Russian, Portuguese and Vietnamese had the Host doing the trusting, which over SSH is a sentence about the far side's authorized_keys and a different thing entirely.
  - Vietnamese called emptying the log file deleting it, in a sentence that then said what the file holds from now on. Arabic had the two words of one label in the other order from the forty-nine places the same catalog names it, which in a right to left script is a different order of code points. Arabic and Hindi both labelled the box that takes a number of hours as asking how many times to look.
  - The rest is a word doing two jobs: a German column header that reads as "deleted" over a column of addresses, a French catalog naming the registered thing two ways, a Japanese one calling the same file exported and written out in the same table, a Korean one calling the same start two words in the same sentence, a Hindi one where updates were written in a different register from the other eight hundred keys.
- **The Update screen says in every language what the English says.** The English and the translations of that one screen went in together saying different things, so it was never a sync that lapsed. What the eleven were missing was mostly the part that warns: the advice beside the automatic install had neither that nobody is asked nor that it can happen at any hour, and the sentence about a version that cannot be compared left out that nothing installs itself while that is so.

## Notes:

- The upgrade note of v3.7.0 still holds: every Host stops until its key is approved, a stored path outside the data directory is put back to its default, and the data directory becomes 0700.
- Nothing about the database changes in this release. An installation on v3.9.0 upgrades with nothing to migrate.
- The reading of what a BSD or a Mac answers when asked what is listening is still written from the manual pages of those systems and has not been run against one.
- None of the twelve translations has been read by a native speaker. What each change rests on is a count of that catalog's own usage and a sibling string that already said it the other way.
- Only the Linux path of `-install` and `-uninstall` has been run. The macOS and the Windows backends are still held up by the compiler, by the vet tool for their platform, and by tests over the plist and the service configuration they produce.

# v3.9.0

## Add/fix features:

- **How far a forwarded port reaches is chosen on the assignment, and both addresses of the choice are opened.** v3.8.3 put a bind address on the Host, and that was the wrong place for it: one Host carries several service ports, and one of those may be meant for that machine alone while the next is to be reached from elsewhere. Holding one answer for the whole Host forces those two together. The pair of a Host and a service port is the smallest row that can hold both, and it is the row a forward already is.
  - The choice is a reach rather than an address: the Host itself, or every interface. Each names a pair, `127.0.0.1` with `::1` or `0.0.0.0` with `::`, and both are asked for. The two families do not stand in for each other, and a port opened on one is not reached by a client that connects to the other.
  - The address that was typed by hand is gone. This screen never asks a Host what interfaces it has, so an address written here was a guess, and a wrong guess fails as a forward that never opens and says nothing about why.
  - Three places ask: the Host form when it is to carry every service port, the service port form when it is to go to every Host, and the panel on a Host row, which applies a reach to what is ticked or edits one row on its own.
  - **A bulk apply moves only the rows that are ticked.** Adding one service port used to be a request that carried every port already there, and reading it as a reach for all of them would widen a Host somebody had pinned. The rows to move are a list of their own for that reason.
  - An assignment that names no reach is opened on every interface, which is what every forward was opened on before there was a column to say otherwise. Nothing that is running changes reach on the upgrade.
- **The status screen says what was asked for, what was confirmed, and that the rest is unknown.** It used to say the address was refused and that nothing dialling it arrives, and neither is something this end knows.
  - **What an SSH server answers to a forward request is not a measurement of what it bound.** Measured against OpenSSH: a server carrying `GatewayPorts yes` takes both families on the first request and refuses the second, so a request it refused can be a port that is up. It never says why it refused, and a server with no IPv6 at all gives the same answer.
  - `GatewayPorts` also decides the binding regardless of what was asked. Its manual page has `yes` forcing the wildcard and `no` forcing the loopback, so `clientspecified` is the one setting under which the reach that was picked is the reach that is bound. The form says so.
  - **An assignment on the Host itself can never be confirmed from here, and that is not a fault.** Its ports are on the Host, which nothing outside that machine reaches. That silence is written down as unknown rather than as a port that cannot be reached, so a tunnel doing exactly what was asked of it is no longer drawn as one that failed.
- **The Host is asked what is actually listening on the forwarded port.** It is the only reading that survives a server ignoring the reach that was picked, and there was no way to get it: the reply to a forward request carries a port and no address, and dialling the port reaches one address family of the one address this program holds.
  - It is asked over the connection that is already there, once the forwards are open, and it is asked best effort. An account with no shell refuses the session, which leaves the forwards standing and the answer empty. There is no setting to turn this off, because an account without a shell already is one.
  - **Empty means the question went unanswered, never that nothing is listening.**
  - `ss` is asked first, about the one port, and `netstat` after it. What comes back is read for the shapes of Linux, of the BSDs and of macOS, and a Host whose output is none of them leaves the answer empty rather than a guess.
- **The API is described in OpenAPI and the description is served with a Swagger UI.** Every call is on a page at `/ui/api-docs/`, with the fields it takes and the answers it gives, and the button on each of them sends a real request to the server being read. The description is at `/ui/openapi.json` for a client generator or for Postman.
  - Both come out of the binary, so they open on a machine that reaches this server and nowhere else. Nothing is fetched from the network to draw the page.
  - A test fails where a route is registered that the description does not carry, and where it carries one no route answers, so the two do not drift apart quietly.

## Notes:

- The upgrade note of v3.7.0 still holds: every Host stops until its key is approved, a stored path outside the data directory is put back to its default, and the data directory becomes 0700.
- **An installation that set a bind address on a Host in v3.8.3 has that answer carried to every assignment of that Host, once.** Nothing that was held to the loopback is widened by the upgrade.
- `hosts.bind_address` joins `service_ports.bind_address` as a column that is not read any more. Nothing removes either, which is harmless.
- An exported configuration carries the reach of each assignment. A file written by v3.8.3 carries the bind address of a Host instead, and that is read and turned into the reach of every assignment of that Host by the same rule the upgrade uses. It is never written back out.
- The reading of what a BSD or a Mac answers is written from the manual pages of those systems and has not been run against one. A shape that is read wrongly yields nothing rather than an address that is wrong, which is what not being able to ask already means everywhere here.
- What was looked at and deliberately not changed is written down in `docs/design/2026-09-23-security-and-bind-address.md`, the measurements against OpenSSH among it, so the same ground is not covered again from nothing.
- Only the Linux path of `-install` and `-uninstall` has been run. The macOS and the Windows backends are still held up by the compiler, by the vet tool for their platform, and by tests over the plist and the service configuration they produce.
- None of the twelve translations has been read by a native speaker.

# v3.8.3

## Add/fix features:

- **A Host says which of its addresses the forwarded ports are opened on.** Every forward was asked for on the wildcard and there was no way to ask for anything else, so on a Host whose SSH server carries `GatewayPorts yes` the port was open on every interface that machine has, reachable by whatever is on its network rather than only by this manager. The screens measured that reach and offered no way to narrow it.
  - The address is the Host's and not the service port's. What opens the port is the SSH server over there, so which of its interfaces it opens on is a fact about that machine; a service port carried to three Hosts could want three answers.
  - The choices are the wildcard, the two loopbacks and whatever is typed. They are not read off the Host: this program opens no session on a Host and runs nothing there.
  - A Host that names no address is asked for on the wildcard, which is what every Host was asked for before. Nothing that is running changes reach.
  - The form says what the wildcard means for as long as it is the one chosen, and the Host list carries the column, so which Host is open on every interface is read off the list rather than found by opening each row.
- **A wrong account password is counted wherever it is asked for.** Six calls ask for it again before they do something that cannot be taken back, and the limit was on the login alone. The scenario those calls name as their reason, a session left open on an unattended screen, was the one it did not cover: emptying the log in a loop guessed at the password as fast as the network carried requests, and spent a bcrypt compare of a root process per try. They count on the counters of the login, because two sets of counters are two allowances to spend.
- **A redirect is sent only to a name the certificate carries.** The plaintext port built its Location from the Host header, so anything could ask it to point somewhere else. The names are read from the certificate being served and read per request, since renewing or installing one swaps it while the process runs.
- **The download of a release is held to the same hosts a redirect is held to.** The allow-list ran on the second hop and later. The addresses the files are fetched from are fields of the document the API answered with, and a document is no more this process's to trust than a redirect is.
- **One password-sealed file is opened at a time, and a file may ask for less memory.** A sealed file states the parameters it was written with, so the file being opened decided how much was asked for, and nothing decided how many arrived at once.
- **The two cookies are guarded where the connection lets them be guarded.** They went out under names any sibling on the same host name could write, and a cookie ignores the port. Nothing was taken that way, because the CSRF header is compared against the token the session holds, but the two could be overwritten and the client left unable to use the page.
- **Sessions that ran out unseen are dropped.** A client that closes its window instead of logging out left a token that was never sent again, and the only eviction was in the lookup of the token being looked up, so its two deadlines passed with nothing reading them.
- **A save says so where the reader is looking.** The line that said it was drawn at the top of the screen, and the forms that raise it are at the foot of long ones. It is now a box of its own that does not scroll away and takes itself off after three seconds. A refusal stays the line it was: it has to be read and acted on.
- **A value written into a sentence keeps its own direction.** On a page that reads right to left the slash of a path was carried to the far end of the sentence, so `/var/log/tunnel-manager.log` was read on the screen as `var/log/tunnel-manager.log/`. What a machine wrote is now laid out the way a machine wrote it, which a line of JSON in the log needed as well.
- **The theme switch carries a sun by day and a moon by night**, and the note under a row of presses is no longer against them.

## Notes:

- The upgrade note of v3.7.0 still holds: every Host stops until its key is approved, a stored path outside the data directory is put back to its default, and the data directory becomes 0700.
- **Everyone signed in is signed out by this upgrade.** The cookies are named differently now, so the ones a browser is holding are not read. Nothing is lost by it; sign in again.
- An exported configuration carries the bind address of a Host. A file exported from an installation where a Host is held to the loopback puts it there wherever the file is taken in.
- A database that ran a build made between v3.8.2 and this release carries a `bind_address` column on the service ports as well. It is not read any more and nothing removes it, which is harmless.
- What was looked at and deliberately not changed is written down in `docs/design/2026-09-23-security-and-bind-address.md`, findings and scanner results together, so the same ground is not covered again from nothing.
- Only the Linux path of `-install` and `-uninstall` has been run. The macOS and the Windows backends are still held up by the compiler, by the vet tool for their platform, and by tests over the plist and the service configuration they produce.
- None of the twelve translations has been read by a native speaker.

# v3.8.2

## Bug fixes:

- **Installing an update from the Update screen did nothing but take the service down.** The press was answered, the release was downloaded and its checksum checked, and then the service stopped and stayed stopped with the old executable still in place.
  - An install stops the service before it replaces the executable, because a file that is open for execution cannot be written to. systemd stops a unit by signalling everything in its cgroup, and the install was started as a plain child of the service, so it was killed by the stop it had just asked for, three lines before the copy it was there to do.
  - Nothing brought the service back either. An explicit stop is not a failure to a service manager, so `Restart=always` does not act on one.
  - The same command run by hand from a shell worked, and still does. A shell is not in the cgroup of the service, which is why this was only ever broken from the screen.
  - On a machine with systemd the install is now handed to systemd as a unit of its own. The stop does not reach it, and what it says goes to the journal with everything else this service writes. Where there is no `systemd-run` it stays a plain child and writes its report to a file beside the log rather than to nothing.
- **An install that fails after stopping the service now starts it again.** Every way out between the stop and the start left the service down with nothing about to start it. The failure that is reported is still the one that happened.

## Notes:

- The upgrade note of v3.7.0 still holds: every Host stops until its key is approved, a stored path outside the data directory is put back to its default, and the data directory becomes 0700.
- An installation running v3.8.0 or v3.8.1 cannot install this release from the Update screen, because the code that would do it is the code this release fixes. Run the install once by hand and the screen works from then on.
- A release left a directory under the temporary directory on every attempt that was killed this way, holding the downloaded executable. Nothing removes those on the next attempt; they can be deleted.
- Only the Linux path of `-install` and `-uninstall` has been run. The macOS and the Windows backends are still held up by the compiler, by the vet tool for their platform, and by tests over the plist and the service configuration they produce.
- None of the twelve translations has been read by a native speaker.

# v3.8.1

## Add/fix features:

- **The screens are drawn as panes of glass.** Every surface was a flat fill, and the one colour the UI carried was a navy that had been chosen before any of the screens above the Status one existed.
  - A card and the page it is on are tinted, blurred over whatever is behind them, and lit along the top rim. A browser that does not know how to take that blur is left with the tint, which is opaque enough to stand on its own: the page is flat there rather than broken.
  - The accent is a violet, and the press a card is there for is filled with a gradient of it and throws a little of that colour onto what is under it. A press that is not the main one is a tint of the same violet rather than the colour of the pane it sits on, which is how it came to be invisible.
  - Green and amber are mixed again as tints of the same kind, so what is said in them reads as belonging to the page rather than as having been pasted onto it. Every pair of text and fill was measured on the drawn screen and not on the values: the least of them is 4.5 to 1.
  - A ticked box is the colour of the press beside it, in a deeper mix than the accent: the accent is made to be read as text on a pane, and a box a few millimetres across filled with it is a smudge of colour rather than a tick.
- **A first visit starts in the dark.** What the browser prefers is a guess made about every page at once, and this one is a console left open beside other work. What is picked here is still kept and is still what the next visit starts from.
- **The theme switch is a knob on a track.** It carried a sun that set into a crescent moon, clouds that drifted and stars that came out behind it. At the size it is drawn none of it read as what it was meant to be.
- **The language list and the theme switch sit on the row the name is on.** They were fixed to the corner of the window, so they stayed over the page while it scrolled and sat on top of whatever was under them.
- **A refresh of the Status screen no longer takes back what was dragged into view.** A wide table is in a scroller of its own and the message under a failing tunnel is read by dragging it sideways; every refresh built a new scroller, which starts at its beginning, so five seconds later the end of the message had slid back off the screen.
- **A refresh waits while the page is being handled.** A scroll inside a box does not reach a listener waiting at the window, a mouse held down was not watched at all, and text that has been selected was dropped by the next draw with the sentence still on the screen and the highlight gone.
- **The note under the update presses is no longer against them.** It read as part of the press rather than as a note about it.

## Notes:

- The upgrade note of v3.7.0 still holds: every Host stops until its key is approved, a stored path outside the data directory is put back to its default, and the data directory becomes 0700.
- Nothing about what this program does to a Host has changed in this release. It is the screens, and what they do while they are being read.
- The reference is written up to the Update screen of v3.8.0 in all four languages, the three settings behind it and the four calls it is served by among them.
- Only the Linux path of `-install` and `-uninstall` has been run. The macOS and the Windows backends are still held up by the compiler, by the vet tool for their platform, and by tests over the plist and the service configuration they produce.
- None of the twelve translations has been read by a native speaker.

# v3.8.0

## Add/fix features:

- **An Update screen says what the newest release is.** The program knew how to install it and only from the command line, so an installation found out that a release existed from somewhere else or not at all.
  - The screen shows what is running beside what was released. The reading is taken on a timer rather than when the screen is drawn, so opening it costs the release API nothing and two people opening it do not make two requests; a press takes the reading now.
  - Where the release is newer, and this process is what a service registration starts, the screen offers to install it. That takes the password of the account: it replaces the executable and ends with a restart that drops every tunnel. It cannot report that it finished, because the process that would report it is the one being restarted, so it says that it started and what to look at to see that it went through.
  - Looking is on by default. Installing without anybody asking is off by default, and turning it on says what it does: a release that appears is installed and the service restarts itself, at an hour nobody chose.
  - A tag that cannot be read as three numbers is never treated as newer. An answer of newer is what starts an install on its own, and a version this does not understand is not grounds for replacing the executable of a running service.
  - The version that is running is written the way a release tag is written, with the v. The two sit side by side and are read against each other, and one written 3.8.0 beside one written v3.8.0 reads as two different things.

## Notes:

- The upgrade note of v3.7.0 still holds: every Host stops until its key is approved, a stored path outside the data directory is put back to its default, and the data directory becomes 0700.
- Installing from the screen is running this program again with `-install`, as its own process, which is the command an operator types by hand. A process that replaced its own file cannot run itself again, so the work is handed to one that has not.
- An exported configuration carries the three update settings, the automatic install among them. A file exported from an installation that has it on turns it on wherever the file is taken in.
- Only the Linux path of `-install` and `-uninstall` has been run. The macOS and the Windows backends are still held up by the compiler, by the vet tool for their platform, and by tests over the plist and the service configuration they produce.
- None of the twelve translations has been read by a native speaker.

# v3.7.4

## Add/fix features:

- **A tunnel whose forwarded port the Host would not open says what that can be.** The row carried one line, in the English the SSH library wrote, naming neither who refused nor what to look at.
  - The Status screen now says the refusal came from the Host, and lists what makes a server refuse with the likeliest first. The order is decided on what this end knows: the server that answered the handshake, and the port it was asked for.
  - None of it is given as the cause. The refusal carries no reason with it, and the several settings behind it look identical from here, so the list is offered as a list.
  - A Host running the Windows build of OpenSSH is told nothing about privileged ports, which that platform does not have.
- **The box that takes a local port warns where it is below 1024, and stores it anyway.** Whether such a port can be opened is a fact about the far machine rather than about the value: the account the Host is registered with may be root, the Host may be Windows, and a Linux Host may be set to let ordinary accounts bind lower ports. Refusing the value would decide all of that from a screen that can see none of it.

## Notes:

- The upgrade note of v3.7.0 still holds: every Host stops until its key is approved, a stored path outside the data directory is put back to its default, and the data directory becomes 0700.
- Nothing about which forwards are attempted has changed. A port that was refused before is refused now, and what is new is only what the screen says about it.
- Only the Linux path of `-install` and `-uninstall` has been run. The macOS and the Windows backends are still held up by the compiler, by the vet tool for their platform, and by tests over the plist and the service configuration they produce.
- None of the twelve translations has been read by a native speaker.

# v3.7.3

## Bug fixes:

- A Host registered after another was deleted took the number the deleted one had climbed past, rather than the one it gave up. An installation where the single Host had been removed and registered again showed Host 2 with no Host 1, and the numbers went on climbing away from how many Hosts there are.
  - The number of a new Host is now one past the largest in use. A number given up from the end comes back, so removing a Host and registering another hands out the number that was just freed.
  - A gap in the middle is left as it is. The number of a Host is what the Status screen, the host key panel and the log file call it by, and one handed back in the middle would put a newly registered Host among the older ones on every screen that lists them by number, under a number an older log line already used for something else. Taken from the end, a new Host is still the last of the list.
  - An import numbers the Hosts it adds the same way, so which of the two registered a Host does not decide whether the numbers have a gap in them.

## Notes:

- The upgrade note of v3.7.0 still holds: every Host stops until its key is approved, a stored path outside the data directory is put back to its default, and the data directory becomes 0700.
- Nothing is renumbered. The Hosts an installation already has keep the numbers they were registered under, and the change is only in what the next registration is given.
- Only the Linux path of `-install` and `-uninstall` has been run. The macOS and the Windows backends are still held up by the compiler, by the vet tool for their platform, and by tests over the plist and the service configuration they produce.
- None of the twelve translations has been read by a native speaker.

# v3.7.2

## Add/fix features:

- **The log file can be emptied from the Logs screen.** The screen could only be read, so a log that had filled with something an operator was finished with stayed there until the file rotated past it.
  - The press takes the password of the account, the way the uninstall does. What it does cannot be taken back, which is the line the uninstall is on rather than the line the restart is on: after a restart the service is running again, and after this the lines that were in the file are gone.
  - Only the file this server is writing to is emptied. The rotated files beside it are what the retention settings were set to keep, and the panel says that before it asks.
  - A wrong password is answered inside the panel, with what was typed still in front of the operator. A refusal of a password is not a session that has ended, and the login screen is not the answer to it.
  - The emptying goes through the writer that holds the file open rather than at the file. That writer carries the size it last wrote at and does not read it again while the handle is open, so a file cut under it would have its next line of any length taken for one that fills the file, and would be rotated on the spot.
- **The shortest password an account may be set to is eight bytes rather than twelve.** This is a lowering, and it reaches further than the login screen: the same bound is what a password sealing an exported configuration is held to, and that file carries the SSH credentials of every Host, is kept wherever it was put, and has no rate limit in front of it. What stands behind the login is unchanged - five failures from one address in five minutes, thirty on the account.

## Bug fixes:

- The Status screen said every tunnel that should be running was connected on an installation that has no tunnels at all. Nothing was missing and nothing was down because there was nothing, so the line read as a report on work that was never asked for. It is left off where there is no tunnel to run, and the empty list under it is what says so.
- The panel of host keys waiting for an approval kept the approve button and the count of what is ticked after the last key was answered. Approving the last one from its own row empties the list while the panel is up, and what was left was a press that sends nothing under a line counting to nothing, over a list already saying there is nothing here to approve.

## Notes:

- The upgrade note of v3.7.0 still holds: every Host stops until its key is approved, a stored path outside the data directory is put back to its default, and the data directory becomes 0700.
- Only the Linux path of `-install` and `-uninstall` has been run. The macOS and the Windows backends are still held up by the compiler, by the vet tool for their platform, and by tests over the plist and the service configuration they produce.
- None of the twelve translations has been read by a native speaker.

# v3.7.1

## Add/fix features:

- **The Status screen asks about a waiting host key once, not once for every tunnel.** The notice sat under every tunnel row, so a Host carrying four service ports asked the same question four times. It is a fact about the Host rather than about the tunnel.
  - What the screen carries now is one line with two counts, how many Hosts have never been approved and how many presented a key other than the one they are trusted on. The counts are of the installation and not of the page the table happens to be on, so a Host with no tunnel row yet is in them too.
  - Behind that line is a panel of the Hosts that are waiting. It pages the way the other lists do, and the fingerprint is on the row beside the tick: a tick means the fingerprint was looked at, and it cannot mean that if looking costs another click.
  - Ticks survive turning the page, and what they add up to is listed once more, with the fingerprints, before any of it is sent.
  - Ticking a whole page takes only the Hosts being approved for the first time. A key that replaced a trusted one is a server that changed, which is read one at a time, and a batch holding one of those takes the password of the account. A password that does not open the account approves none of the batch; a fingerprint that is no longer the one waiting refuses that Host and leaves the rest.

## Bug fixes:

- A wrong password on a host key approval threw the operator out to the login screen with the panel gone, saying the session had ended. It had not: the server refuses that one approval and changes nothing. Every refusal that carries a 401 but the three that ask for the account password again was read as a session that had ended, and approving a host key is a fourth.

## Notes:

- The upgrade note of v3.7.0 still holds: every Host stops until its key is approved, a stored path outside the data directory is put back to its default, and the data directory becomes 0700.
- A batch takes at most a thousand Hosts, which is ten times the largest page the panel sends. A request over that is refused rather than held, since the database this program uses serves one connection at a time and a batch of ten thousand would hold it for all of them.
- Only the Linux path of `-install` and `-uninstall` has been run. The macOS and the Windows backends are still held up by the compiler, by the vet tool for their platform, and by tests over the plist and the service configuration they produce.
- None of the twelve translations has been read by a native speaker.

# v3.7.0

## Add/fix features:

- **Tunnel Manager checks the host key of the SSH server it connects to.** Every connection was made with the host key ignored, so anything on the path to a Host could answer as that Host and be handed the password this program keeps encrypted in its database. A Host now reaches only the server that presents the key it is trusted on.
  - A key that has not been approved, and a key that is not the one approved before, both stop the connection rather than being retried. The Status screen says which of the two happened and opens a panel that puts the fingerprints side by side.
  - Approving a key that replaces one already trusted takes the password of the account, the way an uninstall does. Approving the first key of a Host takes only the session, since there is nothing yet to overturn.
  - The trusted key is carried in an exported configuration, so moving an installation does not drop what its Hosts are pinned to. The key waiting for an approval is not carried, being a fact about a refused connection rather than a setting.
- **A login that keeps failing is blocked.** Nothing counted a failed sign in before, so the one account could be guessed at without limit, and every guess spent a password hash on the way. The address and the account are counted apart, the refusal says how long the block has left to run, and it does not say which of the two was reached.
- The database and the log file are created 0600 under a 0700 directory. They were 0644 under 0755, so any other user of the same machine read the password hash of the account, the Hosts and the users they are registered with. Files an earlier release left wider are narrowed at startup.
- `logging_file_path` and `security_key_file` are taken only as paths inside the data directory. An operator could point the log at any path on the machine and have the service create it, append to it and read it back through the Logs screen. A path stored before this rule, or one that arrives in an imported file, is put back to its default with a warning rather than refused.
- A request is bounded in size and in time. A body is limited to one megabyte, and to thirty-two on the two import routes, whose file carries a private key for every Host; the server carries a header deadline, a read deadline and an idle deadline, which it had none of before.
- The answers carry `X-Frame-Options`, `X-Content-Type-Options` and a content security policy. HSTS is sent only where the certificate is one somebody else signed, since a self-signed one can be replaced from the Settings screen and a pin the browser is holding could not.
- The certificate this program makes for itself may sign only for the names and the addresses this machine answers to. An operator who wants the browser warning gone is told to trust it, and it was made an authority with nothing said about what it may sign, so whoever held the database file and the key file together could issue a certificate for any name at all.
- A session runs out at an absolute age rather than only at an idle deadline that every request pushed forward, so a stolen token no longer lives as long as it is used.
- `-trust-proxy-headers` marks the session cookies Secure behind a reverse proxy that terminates TLS, and lets the counters above read the forwarded address. It is off unless given, since the header is one any client can send.
- An install refuses a release that carries no `SHA256SUMS` instead of taking the download unchecked, and no download follows a redirect off https or off GitHub.
- The query log no longer carries statements on the account table. The database driver writes the bound values into the statement it hands the logger, so a failed write put the password hash in the log file, which the Logs screen reads back. It was not only tracing that wrote it; the branch for a failed query writes at the level an installation runs at.
- The initial password is only ever written into a file this program created. It went into whatever was at the path and the mode was narrowed afterwards, so a file pre-created by another local user, or a symlink, took the password before 0600 landed.
- `-uninstall -purge` says that an encryption key moved outside the data directory may still be on disk. A removal does not read the stored setting, which would mean opening the database of a service that is still running, so it cannot tell a key that was moved from one that was never made.

## Bug fixes:

- The German, Spanish, French and Portuguese screens dropped the number out of four sentences. The singular forms said "the only line read" and "every second" where the English says how many, so the count never reached the screen. The plural forms beside them had carried it all along.

## Documentation:

- The reference says what the path rule is, what `-trust-proxy-headers` does and what running behind a reverse proxy means, in all four languages.
- The design this release was built from is in `docs/design`, including the four places the build went another way than the design and why.

## Notes:

- **Every Host stops until its key is approved.** Nothing was pinned before this release, so on the first start after it every tunnel goes to "host key not approved" and the Status screen has a button for each. This is the upgrade doing what it is for, not a fault, but no tunnel carries traffic until somebody has looked at the fingerprints.
- **A stored path outside the data directory is put back to its default.** An installation that moved its log or its encryption key with an absolute path comes up on the default path instead, and says so in the log. Move the file if the old path held something worth keeping.
- **The data directory becomes 0700.** A deployment that bind mounts it from the host, as the bundled Docker Compose file does, leaves that directory readable by root alone, where it was world readable before. Anything on the host that read the log out of it needs the ownership changed.
- The container still runs as root. The bind mount takes the ownership of the host directory and Docker creates it as root when it is missing, so another user in the image cannot create the database. Moving off root is a change to the deployment as much as to the image.
- Only the Linux path of `-install` and `-uninstall` has been run. The macOS and the Windows backends are still held up by the compiler, by the vet tool for their platform, and by tests over the plist and the service configuration they produce.
- None of the twelve translations has been read by a native speaker.
- Whether a trust store other than Go's accepts a certificate that is not an authority was not established here, which is why the certificate above stays one and is limited by name instead.

# v3.6.1

## Add/fix features:

- The program draws its name and its version on the terminal as the first thing a run puts there, and the banner of the web framework it is built on is hidden. A console somebody is watching now says what started in it before any log line does.
- The line that reports the server is up names the address the listener bound, `[::]:8888` rather than the `:8888` that was asked for. The framework used to print that address and no longer prints anything, and the plain-HTTP path opens its own listener now so that it has one to ask.
- A download that fails in a way that may pass is asked for again, four times over about thirty-five seconds, before the install gives up on the release. A release published a moment ago is named by the API before the servers that carry its files have it, and those answer 502 or 504 until they do, which used to send the install straight to the executable it was started from: a report that says it worked, on the version the operator already had. A refusal is still not asked twice, since a rate limit and a release that is not there say the same thing however often they are asked.
- The log line written every time a tunnel asked for a wildcard local address is gone. It repeated the same paragraph on every such tunnel and ended by leaving the answer to the probe that follows it, which is the line worth reading.

## Notes:

- Only the Linux path of `-install` and `-uninstall` has been run. The macOS and the Windows backends are still held up by the compiler, by the vet tool for their platform, and by tests over the plist and the service configuration they produce.

# v3.6.0

## Add/fix features:

- The program installs itself as a service of the machine it is run on, and takes itself back out. `-install` puts the executable in place, makes the data directory, registers the service with systemd, launchd or the Windows service control manager, and starts it; `-uninstall` stops it, takes the registration out and removes the executable. It needs root, or an administrator on Windows, and refuses without saying anything else when it does not have it.
  - What is installed is the newest release rather than the file that was run, downloaded from GitHub and checked against the `SHA256SUMS` of that release when the release carries one. A checksum that does not match stops the install. A release that cannot be reached is not a failure: the running executable is installed instead and the report names which of the two landed.
  - `-bin` and `-db` put the executable and the database somewhere other than the defaults, which are `/usr/local/bin/tunnel-manager` with `/var/lib/tunnel-manager` on Linux, the same executable path with `/Library/Application Support/tunnel-manager` on macOS, and `C:\Program Files\tunnel-manager` with `C:\ProgramData\tunnel-manager` on Windows. The data directory follows `-db`, so the key, the log and the initial password land beside the database.
  - An install over one that is already registered at the same paths writes over it and restarts the service, with the digest of the file before and after in the report. One registered at other paths is refused before anything is touched, because the executable and the database of the old one would be left with nothing naming them.
  - **An uninstall asks the running service which files it has open** rather than reading paths out of the registration. A service started without `-db`, or with the log moved on the Settings screen, tells the registration nothing, and the files that would go are then not the files that are there. Linux reads `/proc/<pid>/fd` and macOS runs `lsof`; Windows has no cheap way to list another process's handles, so there the service command line is read, which is safe because the install always writes `-db` into it.
  - The uninstall lists what it is about to remove and asks before removing any of it. `-y` answers for a script, and with no terminal to ask at it refuses rather than assuming yes. The data is kept unless `-purge` is given, and `-purge` refuses a directory that is not the one the database sits in, that is too near the root, or that the system keeps other things in.
- The program runs as a Windows service. It could not answer the service control manager before, so `sc create` would have left a service that never started. It answers now, and the install registers it to start at boot and to come back after a failure.
- Releases carry a `SHA256SUMS` file beside the binaries. A download that was cut short still looks like a binary, and the install that reads a release needs something to check it against.
- The systemd unit the install writes carries `LimitNOFILE=65535`. The process can raise its soft limit only as far as the hard one and cannot raise the hard one itself, so the limit it runs with is the one the unit sets. The unit goes to `/lib/systemd/system` and `/etc` is left to the operator, where enabling the service puts the link systemd makes.

## Bug fixes:

- A `-purge` of a directory it would refuse was refused only after the service had been stopped, its registration taken out and the executable deleted, so the refusal arrived with the installation already half gone.
- A path with a space in it was refused while the service was being registered, which is after the new executable had been written into place.

## Documentation:

- The README and the reference say how to install as a service and how to take it back out, in all four languages, including what an install does over one that is already there and which directories `-purge` refuses.
- The bundled `_scripts` are gone. The systemd unit is written by `-install`, and the script that raised the descriptor limit in `/etc/security/limits.conf` is answered by `LimitNOFILE` in that unit, which binds to this service alone rather than to every login on the machine.

## Notes:

- Only the Linux path has been run. The macOS and the Windows backends are held up by the compiler, by the vet tool for their platform, and by tests over the plist and the service configuration they produce. Neither has been installed, started or removed on the system it is for.
- The `-install` of this release is the first one that can be taken out by `-uninstall`. An installation made by an earlier release has no such flag in the binary it put in place.

# v3.5.1

## Bug fixes:

- The drawing on the manual put the service inside the frame of the machine tunnel-manager runs on, at `127.0.0.1:8080`, which taught that only a service on that same machine can be published. A service is any address tunnel-manager can open a connection to, which is usually another machine on the network it is on, so the service is drawn outside that frame now and the leg to it leaves the frame.
- The README said tunnel-manager opens the forwarded port itself. The SSH server opens it; what tunnel-manager opens is a TCP connection to it, to see whether it answers.

## Documentation:

- The notice above an export opened by saying the file holds the SSH password, the private key and the key passphrase of every Host in the clear, and named the password the file is encrypted with three sentences later. Read in that order it says the file is written in the clear, which is not what happens. It says the file is encrypted first now, and the reference says it in that order too.
- The screens, the refusals and the reference say encrypted where some of them said sealed. All thirteen translations already had one word for it, so only the English was of two minds.
- Sentences that pointed at something with that connection, that port, this end or over there, which sends the reader back a sentence to find out what is meant, name the thing instead. That is a little over a hundred sentences across the thirteen languages. The Korean also called the three columns of the Status screen 칸, which is a cell.
- The overwrite hint explained itself by the id of a row, which no screen shows; the import kinds said an import says so rather than reading the other; the atomic import said there was nothing to take apart by hand. Each says what it means in one reading now, in every language.

## Notes:

- No behaviour changed in this release. What changed is what the screens, the README and the reference say, and the drawing on the manual.
- None of the twelve translations has been read by a native speaker.

# v3.5.0

## Add/fix features:

- Which Host carries which service port is a choice now. Every Host used to carry every service port, with nothing to say otherwise, so a service port that belonged on one machine was opened on all of them. An assignment is one row, one Host and one service port, and a tunnel is built for an assignment whose Host is enabled and for nothing else.
  - The Hosts screen has a Service ports button on every row that opens a panel with the service ports listed a page at a time, ticked where the Host carries them. Saving sends what changed and not the whole set: the list is paged, so the screen never holds all of it, and sending everything it could see would have unassigned every page it could not.
  - Registering a service port assigns it to every Host, and registering a Host gives it every service port, unless the box on the form is unticked. Both boxes start ticked, so a request that says nothing about assignments is answered the way it always was.
  - `GET /api/host/:id/service-port` lists the service ports with whether the Host carries each, paged like the other lists. `PUT` takes `{"add": [ids], "remove": [ids]}` and refuses an id that is not stored or that is named on both sides, and refuses the whole change rather than half of it.
  - An export carries the assignments as `assigned_local_ports` on each Host, named by local port rather than by row id, because the id belongs to the installation the file came from. A file written before this release names none, and is read as every Host carrying every service port, which is what it meant when it was written.
- The Status screen says whether the forwarded port can be reached. A tunnel that reads `connected` is one whose SSH connection stands; which address the SSH server bound the forwarded port to is that server's decision, and with `GatewayPorts` at its default the port answers on the Host alone. Once a tunnel is up, tunnel-manager opens a TCP connection to the Host at that port itself, once, and the row carries `forward_reach` as `reachable`, `unreachable` or `unknown`, and `server_banner` as what the SSH server called itself.
  - A port that was not reached is drawn as a failure, since the tunnel is up and not usable, with what to look at under the row. The advice is by server: `GatewayPorts clientspecified` in `sshd_config` for OpenSSH, with the note that an `Include` earlier in the file wins over a line added at the bottom, and the `-a` flag for Dropbear, which has no equivalent of `clientspecified`. It names no cause. A server that bound loopback alone and a firewall on the way look the same from here, so the screen says to check both.
- The screens come in thirteen languages: English, Korean, Japanese, Chinese, Spanish, French, German, Brazilian Portuguese, Russian, Arabic, Hindi, Vietnamese and Thai. Arabic is written right to left and the whole page turns round with it.
  - A switch in the corner picks the language for that browser, and the Settings screen has `ui_default_language` for the installation. A browser that has picked one keeps it; one that has not is shown the installation's language, then the one the browser asks for, then English. The login screen is drawn before there is a session to read the settings with, so it follows the browser alone, on purpose.
  - What the server says is translated too. A refusal carries `error_code` and `error_args` beside the English `error` it always had, a line of the log carries `log_id` beside its English `msg`, and the strings an answer carries by name, such as the note after a certificate is replaced, come with a code. The log file is written in English as before; only the screen translates it, so it can still be searched and a line written by an older version shows as it was.
  - The catalogs are in the binary and nothing is fetched from the network. A language is one file of 750 keys, and a key a language lacks falls back to English.
  - The twelve translations were read once more for English carried over word for word: a tunnel that stood, a Host that carried a port, a manager that reached a server, a file that was sealed. Each language now says those things the way its own IT writing does, with the meaning held against the English sentence, and the Korean, Japanese and Chinese documents were read the same way.
- The screens have a light and a dark theme, with a switch in the corner. A browser that has never pressed it follows what the operating system prefers, and the theme is put on the page before it is first painted so a dark page is never shown light first.
- A Manual tab explains what the program is made of: how one tunnel is built, what a Host, a service port and an assignment are, how far the forwarded port is open, what the two intervals do and where a path in a setting points. The login screen opens the same text in a panel for somebody who cannot sign in yet.
  - It opens with a drawing of the two machines: the Host with its SSH server and the port opened on it, the machine tunnel-manager runs on with the service beside it, a client on the far side, and the four legs the traffic takes, numbered. Under it the same tunnel is worked through on one Host and one service port, down to the `ssh -N -R` command that would open it by hand. The drawing scrolls sideways on a phone rather than shrinking, and it is labelled in every language.

## Bug fixes:

- A timestamp in a table came out back to front on a right to left page, the clock before the date. The date and the clock are left to right text on their own, and the space between them took the direction of the page. The cell is marked left to right now, and nothing changes on a left to right page.
- Signing out left the login screen in the language of the installation rather than the one the browser asks for, which is what a new visitor sees. What was known about the installation is forgotten on the way out, and on a session that ended on its own.
- The login screen said to leave the username empty on the first sign in, and went on saying it after the setup was done. It asks the server now, through `GET /api/setup`, which answers without a session and says only whether the setup is still to come, and drops the hint once it is done. The version in the corner is written as the release names it, `v3.5.0`, in every language rather than being translated.
- The date and the clock of a line on the Logs screen touched where the column was wide enough for both, and a copy of the cell read as one run of digits. There is a space between them now, and the line still breaks there where the column is narrow.
- Three English sentences read as English only on a second try: the refusal of an account change that names nothing, the log line for a connection that sent nothing, and the Logs screen when the one line read is under the level. They say what they meant in one.
- The log line written when a wildcard local address is requested said the SSH server binds it to loopback unless `GatewayPorts` is enabled. It cannot know that, and it was wrong for `clientspecified`, which opens the port on every address as asked. It says now that the address in the line is the one that was requested, and leaves the answer to the probe that follows.

## Documentation:

- The README is an introduction: what the program does, one diagram, how to start it and where to read more. Everything it held is in `docs/reference.md`, with nothing left out, and both come in Korean, Japanese and Chinese beside English. The four are kept to the same headings, tables and API rows.

## Notes:

- An installation upgraded to this release keeps every tunnel it had. The assignment table is filled with every Host against every service port on the first start that creates it, and on no later start, so an assignment the operator removes afterwards stays removed.
- The plural form of a sentence is chosen by the rules of the language being shown, so French puts zero in the singular as it does. The catalogs carry the two forms English has, one and many, and a language whose rules name more, Russian with three and Arabic with five, falls back to many for the ones it has no sentence for; the translations of those two are written so as not to count where the form would have to change, and a sentence added under the missing form is used from then on.
- In Arabic, a path that begins with `/` is drawn with that slash on the wrong side of it. That is how a browser lays out left to right text on a right to left line, and the catalog cannot change it.
- None of the twelve translations has been read by a native speaker.

# v3.4.4

## Bug fixes:

- A refresh still replaced the status list under a finger that was resting on it. The wait watched the scroll, which is the effect, and the cause is the finger: one that is down but has not moved yet fires no scroll event, so the page read as still and the screen was replaced under the hand that was about to drag it. A touch counts as hold of the page now, and lifting it starts the quiet time rather than ending the wait, because what a phone does when a finger leaves is carry on moving.

# v3.4.3

## Bug fixes:

- A refresh still replaced the status list under a moving finger. Waiting before the request was not enough: the tick went out while the page was still, the answer took a round trip to come back, and the screen was replaced when it arrived, so a finger that came down in between met the swap anyway. Measured against that case, an answer 150ms out with the finger down at 50ms, the screen was replaced under it before and is not now. What was drawn is kept and goes up the moment the page settles, so nothing is fetched twice and no tick is lost. A draw the operator asked for is never held.

# v3.4.2

## Bug fixes:

- The built-in UI files went out with a content type and nothing else, so a browser was left to decide for itself how long they keep. A phone went on running the scripts of an earlier release after a deployment, which makes a fix measured on the server look like a fix that did nothing on the screen. They carry an entity tag now, taken from the bytes themselves, and `Cache-Control: no-cache`, which is not do not store it but ask before using what is stored: the answer is `304` with no body whenever the file has not moved.

# v3.4.1

## Bug fixes:

- A Host can be registered disabled. The create request had no `enabled` field, so one could only be registered enabled and began connecting before anyone could say otherwise; update had the field all along. A create that does not mention it is enabled, which is what every Host was before the field existed.
- Underneath that was a database default of `true` on the column. gorm leaves a field out of an insert when it holds the zero value and the column has a default, so storing `false` stored `true` even once the field was there, and naming the column in a Select does not change it. The default is gone and whatever inserts a Host now says what `enabled` is.
- The same default was reaching the import. A Host somebody had turned off on one machine arrived on another enabled and started connecting, which is the last thing an import should do by itself.

# v3.4.0

## Breaking changes:

- `GET /api/host` and `GET /api/service-port` answer with a page rather than with everything. `data` was an array and is now `{items, total, page, size}`. `GET /api/status` keeps the shape it had, with `tunnels` holding a page and `page` and `size` beside it.

## Add/fix features:

- The lists are handed out a page at a time. All three answered with every row they had, and the tunnels are one row per Host per service port, so twenty of each was four hundred rows in every answer and the screen was holding all of them to show ten.
  - `page` and `size` say which page. The size is one of 10, 20, 30, 50 and 100 rather than any number, so that one request cannot ask for the lot, and a page past the end is the last page rather than an error, because a list that shrank under a screen already looking at page nine should show page eight.
  - The counts above the status table stay counts of everything. A total that quietly became the size of a page would read as a tunnel count that dropped to ten.
  - The screens choose the size and the page above the table, and each remembers its own choice. A list short enough to fit the smallest page carries no controls at all.

## Bug fixes:

- The status screen took the reader back to the first row every five seconds. Emptying the page takes its height down to the heading, and a page shorter than where it is scrolled to is scrolled back by the browser, so the position is taken before the screen is rebuilt and put back after. A page rebuilt under a finger loses the scroll whatever the position is put back to, so a refresh that comes due while the reader is scrolling now waits until they stop rather than going ahead. It waits rather than skips: it comes as soon as the scrolling ends.

# v3.3.0

## Add/fix features:

- The configuration can be carried to another installation in a file. The Settings screen exports the tunnels (every Host and service port) and the settings of the manager, each as one line of text sealed with a password typed at the time, and imports the same. What seals it is that password and not the encryption key of the installation, because that key belongs to one machine and sending it along would only move the question of what guards it.
  - The SSH password, the private key and the passphrase of every Host are opened with the installation key on the way out and sealed again with the installation key of wherever they land. The file therefore carries them, and the export card says so rather than softening it. Measured on two installations with different keys: the file shows nothing of the key, the user or the address in the clear, and the tunnel the second one builds from it authenticates and carries traffic.
  - An import adds what is not there and reports what it skipped and why, or replaces when it is told to. It is one transaction, so a file refused halfway leaves nothing behind.
  - Imported settings are stored rather than applied. `api_port` and `api_https_enabled` decide whether the screen can be reached at all and a file from another machine carries that machine's answers, so they appear as waiting for a restart where they can be read before they take hold.
- The card at the top of the Settings screen that lists what is stored but not being run on has the Restart button in it. It used to say the restart was further down the screen and leave the reader to go and find it. It is the same press as the one down there, not a second one.

# v3.2.7

## Bug fixes:

- Last connected and Updated came apart in the middle of a timestamp. The previous release let the log break its stamp between the date and the clock by changing the class every table uses, and the other tables were relying on that class to hold them to one line, so the two halves read as two values stacked in a cell. The log has a class of its own for it now.
- The last error of a tunnel has the width of the table rather than the ninth column of it. The other eight columns are addresses, counts and a timestamp and already ask for more width than a screen has: measured against a real SSH failure, the column had 144px on a laptop with the row standing 183px tall, and 106px and 288px on a phone. It goes under the row now, and only when there is one, where the same message has 941px on a laptop and 797px on a phone, on one line either way.

# v3.2.6

## Add/fix features:

- Rotated log files are compressed by default. What it compresses is a log that has already been rotated, which nothing reads again except when something has gone wrong, and the text of a log is most of its size: the other defaults ask for five backups of 100MB, which uncompressed is half a gigabyte of a disk that has other uses. It is what a fresh installation starts on, and an installation that already has the setting stored keeps whichever way it was left.
- The Settings screen says what a stored path is read against, under both of the settings that are one, and names the directory rather than describing it. Which directory that is depends on how the service was started and cannot be seen from a browser, so the server sends it. On Windows the sentence is the Windows one: a path is absolute only when it names a drive or a share, and one beginning with a single backslash is not, so it is read against that directory like any other.

## Bug fixes:

- The Caller column of the log was narrower than what it held, and broke inside names. It was allowed to break wherever it liked, which is also what cost it the room: a run of text that may break anywhere has a smallest width of one character, and a table hands out what is left over by what each column says it needs. It breaks after a path separator now and asks for the width of the longest piece between them. Measured at 844px, a phone on its side: the column had 113px and now has 155px, with no change to how tall a row stands.

# v3.2.5

## Bug fixes:

- The log was hard to read on a screen turned sideways, and two things were taking its width. Safari grows the text of a block when the viewport is wider than the block is, which it does to make a page built for a desktop readable on a phone; this page is built for the width it is shown at, so held upright nothing happened and turned on its side the same page had bigger letters than it asked for. It is told not to. The other was the stamp: twenty-eight characters that could not break, taking 220px of a table with three other columns to fit. The date and the time of day are on two lines now, which is half the column for the same information. Measured at 844px, a phone on its side: the message had 361px and the row stood 99px tall, and it now has 409px and the row is 78px, which is what a row is at any width.
- The layout the log takes on a phone held upright is no longer used on wider screens. A previous release extended it to anything narrower than a laptop, which gave a phone turned sideways the layout of one held upright rather than the table a wider screen has room for.

# v3.2.4

## Add/fix features:

- The Settings screen goes to the address the service comes back at, rather than naming it and leaving you to type it. A restart that puts `api.port` or `api_https_enabled` into place moves where the service answers, and the page now counts out the delay the server named for its own exit plus three seconds and opens the new address. It cannot ask first: the new address is another origin behind a certificate the browser has not been given a reason to trust, so a request to it fails whether the service is up or not. The address is a link under the countdown as well, for going sooner or for staying put, and leaving the screen stops the move.

# v3.2.3

## Add/fix features:

- A generated certificate is good for five years rather than 825 days. The old number was chosen on the belief that Apple applies its limit to a certificate the operator trusted by hand; it says the opposite, that the limit is for certificates chaining to a root shipped with the system and that "if you are using a certificate from a user-added or administrator-added Root CA, this change will not affect you". Nothing generated before this release changes on its own: Make a new certificate on the Settings screen is what replaces one.

## Bug fixes:

- The log went back to being a four-column table as soon as a phone was turned on its side, and the caller went back to being a column too narrow for a package path. Measured across such a row: at 568px the message had 124px and the row stood 267px tall, and at 844px, which is a phone on its side, the caller had 105px and wrapped onto three lines. The log keeps its stacked layout until a window is laptop wide, where at 844px the message now has 754px and the caller does not wrap. A laptop window is unchanged.

# v3.2.2

## Bug fixes:

- Turning HTTPS on and pressing Restart left the screen waiting ninety seconds and then saying the service never came back. It had come back within seconds and on the same port: the page was loaded over http, the service answers that with a redirect to https once it is on, and the certificate behind that redirect is one nobody signed for, so the browser refuses it and the page sees nothing. The port a restart moves to was already followed and the scheme was not, which is the likelier of the two to move, because turning HTTPS on is something you do from the screen being served without it. The screen now names the address the service will answer at and stops waiting on the one it knows is being left.
- The log was unreadable on a phone. Four columns across that width left the message a column a few words wide, running down the screen as a tall thin ribbon: measured in a 390px viewport, 58px wide and 462px tall. Below the width the rest of the screens already reshape at, a log entry is laid out as a block instead, with the time, the level and the caller on a dimmed line and the message across the whole width under it. The same measurement gives 362px wide and 63px tall. At full width the table is what it was.

# v3.2.1

## Bug fixes:

- The dial to the forwarded service had no bound on it, and waited for as long as the kernel retries a SYN. A backend that a firewall drops silently, rather than refuses, held a goroutine and a socket for every connection made through the tunnel for over two minutes, long after the client that opened it had given up. It is the ten seconds the SSH dial already uses. Measured against an address that swallows the handshake: the connection was given back after 135.68s before, and after 10.01s now.

## Notes:

- A test that checks a reset service connection is reported was racing the dial it depends on, and failed on a loaded machine: 17 runs in 20 under load, none on an idle one. It puts a byte through before breaking anything now, which fails 0 in 20 under the same load. Nothing in the program changed for it.

# v3.2.0

## Add/fix features:

- Restart from the Settings screen:
  - The process runs itself again in place of itself, so it keeps the process it already is and the supervisor never sees it go. An installation that was started by hand comes back too.
  - Windows has no such call. There the process ends and whatever supervises it takes over, and the screen says so before the button is pressed rather than after.
  - The tunnels come down in order and the log is flushed by hand first, because a tunnel left up holds a listener open on the far side of the SSH connection and the call that replaces the image does not run deferred functions.
  - When `api.port` is one of the settings waiting for the restart, the screen names the port the service will come back on instead of promising the one it is on. It also stops waiting, rather than asking an address it knows is being left and reporting a service that never came back.
- The username and the password are changed from the Settings screen:
  - Both take the current password, the same reason the setup that opens the account refuses to run twice: a session left open would otherwise be enough to take the account over.
  - Every other session ends when either changes, the username included. A session is bound to the account rather than to the name, so renaming alone would leave whoever already holds one exactly where they were.
  - The new password is typed twice, here and on the setup screen. The second box never leaves the browser.
- A Host logs in with an SSH key:
  - A Host carries a private key, with a passphrase when the key has one. Both are sealed in the row the way the password is, so what lands in the database is never the key itself, and neither is ever in an answer the API gives.
  - The key is offered before the password, which is the order SSH tries them in. A Host that carries both stays reachable with its password while a key that was just registered is not yet the one the far end knows.
  - What is pasted is read when it is stored rather than when something connects. A key that is not PEM, one that wants a passphrase it was not given, and a passphrase that does not open its key are each turned away by name.
  - The key box takes a file dropped on it. It is read in the browser, so only the text is sent.
  - A Host may now carry a key alone. `password` is no longer required.
- What is stored but not being run on:
  - The Settings screen shows which settings are stored with a value this service is not running on, and what each is running on meanwhile. It comes from the server rather than from the last save, so it is there whenever the screen is opened and to whoever opens it, and a restart clears it because the two become the same.
  - A setting that takes hold at once is left out of that list by the same table the save reads.
- `-reset-settings` says what it leaves alone. The registered hosts, the service ports, the account and the certificate are in the same file and are untouched. It is the command for a server that will not start, and half of what it did was the half nobody needed to know.
- The Save under Serve over HTTPS is coloured like the other buttons that are the main thing on their card, and no longer sits against the certificate table below it as though it stored that too. The product name has a line of its own above the tabs.

## Bug fixes:

- A Host whose private key was replaced kept its tunnel on the key it was built with. The fingerprint a reconcile pass compares against was taken over the addresses, the user and the password alone, so the save answered as though it had taken and the new key went untried until something else dropped the connection. Measured against a server that accepts only the key: a key the server refuses left the tunnel connected for a minute, and now the tunnel reports the refusal within five seconds.
- A Host registered with a key alone had its empty password sealed into the row on every reconcile pass, so it came to carry a password that is the empty string and offered it on every connection.

## Notes:

- The tunnel was measured under load: 33 million requests and 416GB through six tunnels at once, with no response reaching the wrong client, no data race, and no goroutine or descriptor left behind. A tunnel carries 30 to 60 percent of what the same backend serves directly. What costs that is the single write lock an SSH connection multiplexes through, which is in the SSH library rather than here, and three quarters of what this program itself spends is the read and write calls a userspace proxy is made of. Enlarging the copy buffer was measured and changed nothing.

# v3.1.0

## Breaking changes:

**The address to open is `https://`, not `http://`.** The API and the web UI are served over TLS from this release on, and a certificate is made on the first start if the database holds none.

- A request that arrives in the clear is answered with a `307` redirect to the same address under `https`. A browser follows it. `curl` does not follow a redirect unless it is told to, so a script that calls `http://` gets the redirect itself and nothing else.
- Nobody signs for the certificate that is generated, so a browser warns about it and `curl` refuses it with exit code `60` until the certificate is trusted or `--cacert` points at it. The Settings screen shows the certificate as PEM for that.
- `api_https_enabled` turns this off and puts everything back in the clear. It is on by default, including for an installation that is upgraded, where the column is filled in rather than left empty.

## Add/fix features:

- HTTPS:
  - The certificate and its private key live in the database beside the settings, so one file is still the whole of an installation. The private key is sealed with the same encryption key the SSH passwords use, and a database file that is taken does not carry the key in it.
  - The generated certificate is an ECDSA P-256 certificate valid for 825 days, which is the longest a browser accepts. It covers `localhost`, the loopback addresses, the host name of the machine and the addresses of its interfaces.
  - It is still one port. A connection is sorted by its first byte, which is `22` for a TLS handshake and a letter for an HTTP method, so nothing new has to be opened in a firewall.
  - The sorting is done per connection and never in the accept loop. A client that connects and sends nothing holds up no one else, and is closed after ten seconds.
  - A stored certificate that cannot be used, because it expired or because the encryption key no longer opens the private key, is replaced rather than reported as a failure that stops the start. Why it was replaced is logged, since a fingerprint that changes on its own is what a client warns about.
- The certificate on the Settings screen:
  - The fingerprint, the subject, the issuer, the names it covers and how long it has left, with the certificate itself as PEM to take into a trust store.
  - **Make a new certificate** generates and installs one. **Register certificate** takes a certificate of your own as PEM, the intermediates behind it included.
  - Neither restarts the process. The certificate is handed out per handshake, so what is installed is served from the next connection on, and the connection the button was pressed on is not dropped.
  - What is pasted is read before it is stored. A key belonging to another certificate, a box filled with the other box's content, a key still protected by a passphrase, a certificate that ran out, and one whose extended key usage does not include `serverAuth` are each turned away by name rather than accepted and served.
  - A certificate that is not valid yet is stored with a warning rather than refused. Two machines disagreeing about the time by a minute is ordinary, and refusing it would leave nothing to register.
  - A replacement is logged with the fingerprint before it and the one after.

## Notes:

- The private key is never sent to the screen and is not in any answer the API gives.
- The redirect is a `307` rather than a `301` or a `302`, which turn a `POST` into a `GET`, and rather than a `308`, which a browser caches: HTTPS can be turned off, and a cached permanent redirect would outlive that.
- HTTP/2 is not offered. Nothing these screens do needs the multiplexing, and leaving it out keeps one protocol on the wire.
- Both READMEs now carry a section on HTTPS: how to reach the server, what the browser warning is and what to check it against, how to register a certificate of your own, how to renew, and how to turn HTTPS off.

# v3.0.0

## Breaking changes:

**An installation from an earlier release cannot be carried over.** There is no upgrade path and no migration tool: the storage, the configuration and the flags all changed. Register the hosts and the service ports again on a fresh installation.

- There is no database server. The data lives in a SQLite file the binary opens itself, so MySQL and MariaDB are no longer needed or used.
- **There is no configuration file.** `-config` is gone. The one thing the binary has to be told is where the database file is, and that is `-db`. Left out, it falls where the platform keeps user data.
- Every other setting moved into the database and is changed on the Settings screen of the web UI. A configuration file that still carries the old sections is refused by name rather than ignored.
- The initial password file is written next to the database file rather than next to the configuration file.
- A relative `security.key_file` or `logging.file.path` is read against the directory the database is in, not against the working directory. The same setting therefore lands in the same place however the process was started.
- The compose file no longer runs a database container, and it mounts one directory rather than three.

## Add/fix features:

- One binary, one directory:
  - Running the binary with no arguments puts the database, the encryption key, the log and the initial password under the directory the platform keeps user data in. Running it from an unrelated directory leaves nothing behind there.
  - The bundled systemd unit and the compose file name the path outright, so a service does not inherit one from whatever HOME it happens to run with.
- Settings screen:
  - Every stored setting is edited from the web UI. A save answers with what changed and whether each change is running now or waiting for the next start, and the screen prints that rather than deciding it.
  - The log level takes hold at once, gorm's statement logging included. It used to be fixed when the database was opened, so asking for debug turned on everything except the statements, which are the reason to ask.
  - A setting that would stop the next start is refused at the point of saving, since there is no longer a file to correct it in. `-reset-settings` puts everything back for whatever gets past that.
- Logs screen:
  - The end of the log file is readable from the UI, with a level filter and the same five second refresh the status screen uses. The file is read from the end, so a large log costs neither time nor memory.
  - A line that cannot be parsed is shown as it was written rather than dropped.
  - The log stays a file. The logger has to stand before the database is open, the connection pool is held to one connection, and gorm logs the queries, so a log in the database would be missing exactly when it is needed.
- Uninstall:
  - The Settings screen can remove the installation: it stops the tunnels, stops the reconcile loop, closes the database and takes the database with its -wal and -shm, the encryption key, the log with its rotated copies and the initial password. The program file is left where it is.
  - It asks for the login password again, so a screen left open cannot do this with one press, and it says plainly that a backup of the database cannot be read once the key is gone.
- The name of the program stays in view after the sign in rather than only on the way in.

## Notes:

- SQLite takes one writer at a time, so the writers are put in a queue by holding the pool to a single connection. A mutex around the handlers would not have reached the reconcile loop, which writes from the tunnel package.
- The driver is pure Go, so the release binaries still cross compile for five platforms with CGO off.

# v2.1.0

## Add/fix features:

- IPv6:
  - A Host or a service port may be given an IPv6 address. The API took one all along, since the validator behind the `ip` tag accepts it, and then built `2001:db8::1:22` out of the address and the port. Nothing could take that apart, because the port cannot be told from the last group of the address. The addresses are joined with `net.JoinHostPort` now, which writes `[2001:db8::1]:22`.
  - An address carrying a zone, as in `fe80::1%eth0`, is refused. The validator has always refused it and the UI now says so before the request is sent.
- Built-in UI:
  - The version of the binary is shown in the bottom right corner of every screen, the login one included. It is read from the new `GET /ui/version.json`, which is answered without a session so that the login screen can show it too.
  - The forms check what is typed before anything is sent. A port takes digits only and has to be between 1 and 65535. An IP field takes only what an address is made of and has to read as an IPv4 or an IPv6 address. What is wrong is said next to the field it is wrong in, and the request is not sent until it is right.
  - The dates and the row buttons no longer wrap onto a second line. The timestamps carry seconds, which the status screen needs: it asks again every five seconds, and without them two rows written seconds apart read as the same moment.
  - The tunnel state is a badge rather than a word, numeric columns line up on the right, and Delete no longer looks like the button beside it.

## Bug fixes:

- An IPv6 address accepted by the API produced a tunnel address no dialer could parse. See above.

# v2.0.2

## Bug fixes:

- Built-in UI:
  - On a phone held upright the page scrolled sideways and took the heading and the navigation off screen with it. The tables carry more columns than that width fits, and nothing held them inside the page. Each table now sits in a box that scrolls on its own, so only the table moves.
  - Below 34rem the forms put the label above the input instead of beside it. Two fixed columns added up to more than the screen is wide, which pushed every input past the right edge.
  - The three counts on the status screen share the rows two at a time rather than running off the end. "Connected" was cut off before.
  - Wider screens are unchanged. The new rules are inside a media query and nothing above it was touched.

## Documentation:

- `release.md` holds the notes of every release back to v0.0.1. It said it did and held the last two.

# v2.0.1

## Bug fixes:

- Encryption key:
  - A fresh install started by the bundled systemd unit wrote its encryption key to `/keys/tunnel-manager.key`, in the root of the filesystem. `security.key_file` is relative by default and a relative path is read against the working directory, which systemd leaves at `/`. The unit now declares a state directory and works from it, so the default resolves under `/var/lib/tunnel-manager`.
  - The default itself is unchanged. The container relies on it together with `WORKDIR /` to land on the volume the compose file maps to `./_data/keys`.
  - An installation already running with an explicit absolute `security.key_file` is unaffected. One that took the default under a unit of its own should check where its key actually is before upgrading, and is best given an absolute path.
- Startup log:
  - The path the encryption key was read from is logged as an absolute path rather than as the value that was configured. `keys/tunnel-manager.key` said nothing about which file was opened, which is how the key at `/` went unnoticed.

## Documentation:

- The README says where the default key file lands for each way of starting the process, and that an absolute `security.key_file` makes that table irrelevant.

# v2.0.0

## Breaking changes:

This release changes how the API is called. A client written against v1.0.0 stops working until it is updated. See "Upgrading from v1.0.0" in the README.

- Every path under `/api` now requires a login. Call `POST /api/login` first and keep the cookies it sets.
- Every `POST`, `PUT` and `DELETE` now requires the `X-CSRF-Token` header. The token comes back from the login as `data.csrf_token`.
- `POST /api/service-port` no longer answers 500 when a tunnel fails to start. The row is written and the answer is immediate; the reconcile loop starts the tunnels afterwards. Read the outcome from `GET /api/status`.
- A read that fails because the database cannot be reached now answers 500. It used to answer 404, which was indistinguishable from a row that was never there.
- 500 answers no longer carry the message the database produced. The cause is written to the log instead.
- The `user` table is added. AutoMigrate creates it on the first startup.
- No CORS headers are sent any more. Only a browser page on another origin calling this API is affected; curl and server to server calls are not.

## Add/fix features:

- Built-in UI:
  - The operator UI is compiled into the binary and served at `/ui/`. `/` redirects to it. Nothing has to be deployed next to the binary.
  - Four screens: tunnel status, Hosts, service ports, and login with the first-run setup.
  - The status screen shows how many tunnels should be running next to how many rows exist and how many are connected, and says what the difference between them means.
- Authentication:
  - One account, stored in the database. The first startup creates it and writes an initial password to a file next to the configuration file with permission 0600. The log holds the path, never the password.
  - The first login leads to a setup that takes the username and the password. It deletes the initial password file and drops every other session.
  - The login password is stored as a bcrypt hash. Sessions live in memory for 12 hours past their last use.
- Tunnel Management:
  - Tunnels are now kept up by a reconcile loop that compares what should be running with what is running. Registering or removing a Host or a service port takes effect at once, and the loop re-checks every `reconcile.interval_sec` seconds, 5 by default.
  - A tunnel whose Host address, port, user or password changed is restarted on the new settings. It used to keep running on the old ones.
  - `GET /api/status` reports `desired_tunnels` alongside `total_tunnels` and `connected_tunnels`, so a tunnel that never started is visible.
  - Fixed forwarded connections being cut off when one side closed its writing end. A client that sent its request and half closed received nothing back.
  - Fixed a tunnel monitor leaking on every reconnect, a double unlock in `StopAllTunnels`, and disabled Hosts having their tunnels started.
  - The SSH keepalive carries a deadline, so a peer that stops answering is detected instead of blocking the monitor.
- Security:
  - Host SSH passwords are encrypted at rest with AES-256-GCM. The key lives in the file named by `security.key_file`, created with permission 0600 on the first startup.
  - The startup refuses to run against a key that opens none of the stored passwords, rather than overwriting them.
  - Answers never carry the SSH password of a Host or the password hash of the account.
- Database:
  - A single connect attempt now has a 3 second deadline. Without it one attempt ran until the kernel gave up on the handshake, which took over two minutes and made `database.timeout_sec` meaningless.
  - gorm output goes through the configured logger and level. Statements are traced at `debug` only; a missing row is no longer logged as a failed query.
  - `service_ports.local_port` has a unique index. A database with duplicates has to be cleaned up before upgrading; see the README.
- Platforms:
  - Release binaries are built for Linux amd64 and arm64, macOS Intel and Apple silicon, and Windows amd64. v1.0.0 shipped one binary whose name did not say what it ran on.
  - The startup no longer needs syscall.Rlimit to exist, so the package builds on Windows and on the BSDs. Raising the file descriptor limit is a Unix step and does nothing on Windows, which has no per process handle limit to raise.
  - Only the Linux binaries have been run. The others are checked by the compiler and the vet tool for their platform and no further.
- Operations:
  - The process runs without root. What is limited in that case is documented in the README.
  - The API server shuts down gracefully on SIGTERM instead of dropping requests in flight.
  - A log file that cannot be opened no longer ends the startup; logging falls back to the console.
  - Row locking on the update and delete handlers, so two requests on the same row no longer undo each other.

# v1.0.0

## Add/fix features:
- Tunnel Management:
  - Fixed issue of only listening on loopback address (127.0.0.1)

# v0.1.0

## Add/fix features:
- Tunnel Management:
  - Fixed issue where all tunnels were shown when requesting host status.
  - Fixed issue problem where failed tunnels remained.
- API Updates:
  - Removed unnecessary 's' from multiple API endpoints for consistency.
  - Renamed all instances of "VM" to "Host" for clarity.
- Set default log path under /var/log/ for easier access and management.

# v0.0.3

## Add/fix features:
- Fixed remote connection not initiating from tunnel-manager host
- Added VM enable/disable functionality
- Enhanced tunnel management system:
  - Fixed duplicate tunnel additions and deletions in database
  - Improved race condition handling of tunnels
  - Reset tunnel connection retry count to 0, when connected
  - Optimized tunnel restoration process
- Improved race condition handling in VM and service port operations
- Fixed database data duplication and indexing

**Full Changelog**: https://github.com/jollaman999/tunnel-manager/compare/v0.0.2...v0.0.3

# v0.0.2

## Add/fix features:
- Resolved transaction issues in VM and service port operations to ensure consistency.
- Resolved transaction issues in tunnels, ensuring consistency.
- Added support for saving log files with various options, including path, max_size, max_age, and compression.
- Do not retry when authentication failed
- Fix wrong tunnel stop issue when updating the service port
- Various bug fixes for improved stability.

**Full Changelog**: https://github.com/jollaman999/tunnel-manager/compare/v0.0.1...v0.0.2

# v0.0.1

## Add/fix features:
- Add REST API for managing VMs and service ports
- Add tunnel manager for SSH tunnel management
- Fix transaction issues in VM and service port operations
- Optimize VM and service port CRUD operations
- Add unique constraint on VM IP for active records only

**Full Changelog**: https://github.com/jollaman999/tunnel-manager/compare/v0.0.1...v0.0.1
