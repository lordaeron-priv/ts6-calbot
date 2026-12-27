# Installation

This guide takes a TS6 server + a host machine to a running raidcal
daemon. Estimated effort: ~15 minutes.

> **Beta note:** TeamSpeak 6 is currently in beta. This bot uses only
> the documented SSH ServerQuery interface — future server releases may
> change behavior. The bot warns you in its log and admin center when
> the beta license approaches expiry (currently **2027-02-01**) or a
> new server release appears.

## 1. Prerequisites (TeamSpeak side)

On the **TS6 server** you need:

- **SSH ServerQuery** reachable on port **10022** (TS6 default — this
  is not the old TS3 telnet query on 10011).
- A **query login** — e.g. `serveradmin` (created via the TS6 client's
  server-query admin UI) or a dedicated query account.
- The bot host's IP in the server's **`query_ip_allowlist.txt`** —
  otherwise repeated connects get flood-banned.
- The query account needs permissions for:
  `channelcreate`, `channeledit`, `channeldelete`,
  `sendtextmessage`, `messagesend`, `clientpoke`,
  `servernotifyregister`, `clientlist`, `clientdbinfo`, `clientinfo`.

On the **bot host**: any Linux (amd64/arm64) or Windows (amd64) machine
that can reach the TS6 server on port 10022. No database server, no
runtime dependencies — raidcal is a single static binary.

## 2. Get the binary

**Release download (recommended):**

Download the current `raidcal_<version>_linux_amd64.tar.gz` asset from the
[releases page](https://github.com/lordaeron-priv/ts6-calbot/releases), then:

```sh
tar xzf raidcal_<version>_linux_amd64.tar.gz
cd raidcal_<version>_linux_amd64
# → raidcal + config.example.yaml + README/LICENSE + packaging/systemd/
```

Use `linux_arm64` instead of `linux_amd64` on ARM64 machines. Linux
release archives are packaged with the executable bit preserved; no
manual `chmod +x` should be necessary. (The old `v0.1.0` archives were
an exception — if you deliberately use that release, run `chmod +x
raidcal` after unpacking.)

Windows: download `raidcal_<version>_windows_amd64.zip` from the
[releases page](https://github.com/lordaeron-priv/ts6-calbot/releases)
and extract it — same layout.

**Build from source** (Go ≥ 1.26, validated with Go 1.27.5, no CGO):

```sh
git clone https://github.com/lordaeron-priv/ts6-calbot.git
cd ts6-calbot
go build -trimpath -o raidcal ./cmd/raidcal   # Windows: raidcal.exe
```

## 3. Configure

```sh
cp config.example.yaml config.yaml
$EDITOR config.yaml
```

Required fields (see the comments in `config.example.yaml` for all
options — themes, admins/planners, reminders, license watch, …):

```yaml
query:
  host: "your-ts6-server.example.com"
  port: 10022
  user: "serveradmin"
  password: "…"           # query password
  sid: 1                  # virtual server
  hostkey_sha256: ""      # ← keep empty for the first connect (TOFU)

bot:
  name: "RaidKalender"
  lang: "de"              # de|en — bot replies + web UI default

web:
  listen: ":8090"         # "" disables the web UI
  admin_token: "…"        # admin-center login — set something strong!
```

`config.yaml` contains secrets — keep it out of version control (the
repo's `.gitignore` already covers it). On shared Unix hosts it should
not be world-readable.

## 4. First start — pin the host key

For a manual first start:

```sh
./raidcal -config config.yaml
```

Watch the log: on the **first connect** the SSH host-key fingerprint
is printed, e.g.

```
… host-key fingerprint sha256=AbCdEf…  (pin via query.hostkey_sha256)
```

Stop the daemon, paste that value into `hostkey_sha256`, start again.
Now the connection is pinned (TOFU) — a changed key will refuse to
connect instead of silently trusting it. The trailing Base64 padding
(`=`) is optional: values copied from RaidCal's log, `ssh-keygen` or
`ssh-keyscan` all match the same key. If the first run happens as a
systemd or Docker service, the same fingerprint appears in the service
logs.

Verify it works:

- The bot appears as a query client on the TS6 server (client list /
  query list).
- The calendar channel (default `📅 Kalender`) is created on the server.
- `http://<host>:8090` shows the public calendar.

## 5. Admin center & first event

- `/admin` ← login with `admin_token` → settings overlay (theme,
  language, admins/planners, token TTL, **license watch**), templates,
  bans, theme zip-upload.
- Users log in via `!kalender` (PM to the bot in TS → one-time token
  link). `web.public_url` controls which URL that link points to —
  set it if the UI is reached via DNS/port-forward.
- First event: `/new` in the UI, or as a planner in TS:
  `!add Raid-Abend|2027-01-10 19:30|150|ICC 25er`

## 6. Run as a service

### systemd (Linux)

The repository and Linux release archives contain a hardened reference
unit at `packaging/systemd/raidcal.service`. It uses:

- a dedicated unprivileged `raidcal` user
- the binary in `/opt/raidcal/`
- the secret configuration in `/etc/raidcal/config.yaml`
- mutable state in `/var/lib/raidcal/`
- `StateDirectory=raidcal` plus systemd filesystem hardening

Install it like this (adjust the `nologin` path if your distribution
uses `/sbin/nologin`):

```sh
# Create the service user once. --no-create-home is intentional:
# systemd's StateDirectory creates /var/lib/raidcal with the right owner.
sudo useradd --system --no-create-home \
  --home-dir /var/lib/raidcal --shell /usr/sbin/nologin raidcal

sudo install -d -m 0755 /opt/raidcal /etc/raidcal
sudo install -m 0755 raidcal /opt/raidcal/raidcal
sudo install -m 0600 -o raidcal -g raidcal \
  config.yaml /etc/raidcal/config.yaml
sudo install -m 0644 packaging/systemd/raidcal.service \
  /etc/systemd/system/raidcal.service

sudo systemctl daemon-reload
sudo systemctl enable --now raidcal
journalctl -u raidcal -f
```

The unit starts `/opt/raidcal/raidcal -config /etc/raidcal/config.yaml`
with `WorkingDirectory=/var/lib/raidcal`. Therefore the default relative
`db_path: "raidcal.db"` becomes `/var/lib/raidcal/raidcal.db`, and
runtime theme/icon data lives under `/var/lib/raidcal/data/`.

After editing the configuration:

```sh
sudoedit /etc/raidcal/config.yaml
sudo systemctl restart raidcal
```

### Windows service (nssm)

```bat
nssm install raidcal "C:\raidcal\raidcal.exe" "-config C:\raidcal\config.yaml"
nssm set raidcal AppDirectory "C:\raidcal"
nssm set raidcal AppStdout "C:\raidcal\raidcal.log"
nssm set raidcal AppStderr "C:\raidcal\raidcal.log"
nssm start raidcal
```

(Native scheduled task works too — nssm just restarts on crash.)

### Docker

The repository contains a production-oriented `Dockerfile`. It builds a
static binary in a Go 1.27.5 container and copies it into a minimal
`scratch` runtime image together with the two things a bare scratch
image does not provide but raidcal needs:

- CA certificates for HTTPS (`api.github.com`, `softres.it`)
- timezone data for correct local raid times and DST handling

The container runs as the unprivileged numeric user/group `65532` and
uses `/var/lib/raidcal` as its working/state directory.

Build from source:

```sh
git clone https://github.com/lordaeron-priv/ts6-calbot.git
cd ts6-calbot
docker build -t raidcal:local .
```

Install the configuration so UID/GID `65532` can read it without making
it world-readable:

```sh
sudo install -d -m 0755 /etc/raidcal
sudo install -m 0600 -o 65532 -g 65532 \
  config.yaml /etc/raidcal/config.yaml
```

Run it with a named volume for the SQLite database and runtime data:

```sh
docker volume create raidcal-data
docker run -d --name raidcal --restart unless-stopped \
  -p 8090:8090 \
  -e TZ=Europe/Berlin \
  -v /etc/raidcal/config.yaml:/etc/raidcal/config.yaml:ro \
  -v raidcal-data:/var/lib/raidcal \
  raidcal:local
```

Notes:

- `TZ` is optional but recommended. The image contains the IANA
  timezone database, so e.g. `Europe/Berlin` correctly follows CET/CEST.
- The default relative `db_path: "raidcal.db"` resolves to
  `/var/lib/raidcal/raidcal.db` inside the container. Do not use the
  old `/data` path unless you also change the volume mount accordingly.
- If you reuse a volume that was previously written as root, fix its
  ownership once, e.g.
  `docker run --rm -v raidcal-data:/data alpine:3.23 chown -R 65532:65532 /data`.
- Use `-p 127.0.0.1:8090:8090` instead of `-p 8090:8090` if the web UI
  should only be reachable through a local reverse proxy.
- The runtime image is intentionally minimal (`scratch`): there is no
  shell and no package manager inside. Use `docker logs raidcal` for
  debugging and rebuild the image for updates.

## 7. Data, backup, upgrades

Mutable layout inside the service working directory:

```
raidcal.db             # SQLite — ALL state (events, RSVPs, settings)
data/themes/<name>/    # admin-installed themes (zip upload)
data/icons/            # custom event icons (<name>.jpg)
```

Recommended locations:

- systemd: `/var/lib/raidcal/`
- Docker: inside the `raidcal-data` volume at `/var/lib/raidcal/`
- manual execution: the process working directory

**Backup**: copy `raidcal.db` plus `data/` if you use uploaded themes or
custom icons. While the daemon is running, use a consistent SQLite
snapshot, e.g. `sqlite3 raidcal.db ".backup raidcal-backup.db"` or
`VACUUM INTO`. A simple stop/copy/start backup is also fine for small
installations. For Docker, stop the container first or mount the volume
into a temporary backup container — the runtime image itself has no
shell or SQLite CLI.

**Upgrade**: stop → replace binary or image → start. SQLite migrations
run on boot. Check `journalctl -u raidcal` or `docker logs raidcal` for
`license check` + `query-session`.

**Uninstall**: remove binary + config + `raidcal.db` + `data/`; delete
the query account and allowlist entry on the TS6 server. For systemd,
also disable/remove `raidcal.service`; for Docker, remove the container
and its volume.

## 8. Troubleshooting

| Symptom | Likely cause |
|---|---|
| `error id=256` command not found | Old TS3-only command usage — bot is TS6-only (SSH :10022, not telnet :10011) |
| Connect closes / flood ban | Bot IP missing in `query_ip_allowlist.txt`; also lower `query.throttle_ms` load by raising the value |
| Host-key error after server reinstall | TS6 host key changed — clear `hostkey_sha256`, re-pin (TOFU) |
| `error id=2568` insufficient permissions | Query account lacks a right from the list in §1 |
| No PM reminders | `sendtextmessage`/`messagesend` permission, or recipient offline → bot falls back to offline messages |
| `upstream release check failed` | No internet access or missing CA certificates for github.com — use the provided Docker image or install/copy CA roots |
| Wrong raid times in a container | Missing timezone data or `TZ` — the provided image contains zoneinfo; set e.g. `-e TZ=Europe/Berlin` |
| Docker cannot write `raidcal.db` | The volume is owned by root or another UID — chown it to `65532:65532` |
| Web login link points nowhere | Set `web.public_url` to the externally reachable address |

Daemon logs go to stderr — add `-debug` for raw ServerQuery lines
(`./raidcal -debug 2>>raidcal.log` for a manual installation, append
`-debug` to a temporary `docker run` command, or add it to the systemd
`ExecStart` line temporarily).
