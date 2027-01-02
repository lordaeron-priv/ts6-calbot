# ts6-calbot (RaidCal)

> **⚠️ Moved — this project continues as [TS6Server-Suite](https://github.com/lordaeron-priv/TS6Server-Suite).**
> The calendar is the suite's core; everything here (web UI, signups,
> polls, reminders, iCal) works there out of the box, plus optional
> community modules (webhooks, onboarding, audit, automod).
> **New releases ship only on the suite repo.** This repository is
> archived and kept for history.

Raid/event calendar bot for **TeamSpeak 6** — a standalone Go service
built purely on the **ServerQuery interface** (SSH :10022). No plugin,
no client patching, no server modification.

A **self-hosted alternative to Discord raid schedulers** (Raid-Helper,
sesh, …) for guilds and communities that moved to TeamSpeak — all data
stays on your own host, no accounts, no premium tier.

🇩🇪 [Deutsche Version](README.de.md)

![RaidKalender — month view (fel theme)](docs/screenshot.png)

## Features

- **Visible in-client**: 📅 calendar channel (BB-formatted event list
  + topic), temp channels for each event
- **Controllable**: PM/channel commands (`!events`, `!rsvp`,
  `!ja/!nein/!vll`, `!poll`, `!add` — planners/admins) plus a full
  browser UI
- **RSVP**: yes/no/maybe + role (tank/heal/dps) + **WoW class** + note;
  standby queue with auto-promotion, approval mode, bans
- **Series**: recurring events (7/14/28 days × 2–12 occurrences),
  via web UI or `!add …|7|4`
- **Time polls**: sesh-style scheduling (`!poll` or /polls); the winning
  slot becomes an event with one click
- **softres.it integration**: auto-create a soft-reserve sheet when an
  event is added (live instance catalog from the API) or link an
  existing sheet; the detail page shows live reservation counts
- **Automation**: reminders via PM (online) or offline message,
  temp channel 10 min before start → cleanup 30 min after end
- **iCal feed**: `/cal.ics` (public, subscribable) + per-event ICS
- **Themes**: 8 embedded WoW skins + installable disk themes
  (`data/themes/<name>/`, zip upload in the admin center)
- **Statistics**: /stats with RSVP/attendance quota per event
- de/en switchable per user; browser timezone via tiny JS

## Requirements

> **Note:** TeamSpeak 6 is currently in **beta** (incl. myTS account
> requirements on the client side). This bot only talks to the
> documented SSH ServerQuery interface — it works with current TS6
> betas, but future releases may change behavior.

- TS6 server with SSH ServerQuery (port 10022)
- Query login (e.g. `serveradmin`) + permissions for channelcreate/-edit,
  sendtextmessage, messagesend, servernotifyregister
- Bot host IP in the server's `query_ip_allowlist.txt`
- (optional) `hostkey_sha256` pinning — the fingerprint is logged on
  first connect

## Build & Run

Full guide incl. services/Docker: **[INSTALL.md](INSTALL.md)**.

```sh
go build -o raidcal ./cmd/raidcal     # Windows: raidcal.exe
cp config.example.yaml config.yaml  # edit it!
./raidcal -config config.yaml
```

A single binary is enough — templates, CSS, themes and instance
templates are embedded (`go:embed`). Runtime data:

```
raidcal.db             # SQLite (path configurable via db_path)
data/icons/            # optional custom icons (drops)
data/themes/<name>/    # disk themes: theme.css + optional bg.*/logo.*
```

## Commands (PM or channel)

| Command | Who | Purpose |
|---|---|---|
| `!help` | everyone | overview |
| `!events` / `!list` | everyone | upcoming events |
| `!event <id>` | everyone | details + attendees + SR link |
| `!rsvp <id> yes\|no\|maybe [role] [class] [note]` | everyone | sign up/out |
| `!ja / !nein / !vll` | everyone | quick RSVP (next event) |
| `!kalender` / `!web` | everyone | web login link (one-time token) |
| `!me` | everyone | own signups |
| `!add <title>\|<YYYY-MM-DD HH:MM>\|<min>[\|<descr.>[\|<every=7\|14\|28>\|<2-12>]]` | planner | create event/series |
| `!poll <title>\|<YYYY-MM-DD HH:MM>\|<...>` | planner | scheduling poll |
| `!cancel <id>` | planner/admin | cancel (admins: any) |

## Web UI

`web.listen` → `http://host:8090` — publicly readable. Login via
`!kalender` token (users) or `admin_token` (admin center /admin:
settings, templates, bans, theme upload, series management).

## Operation

- **Linux/systemd**: drop binary + config.yaml, unit with
  `ExecStart=/opt/raidcal/raidcal -config /opt/raidcal/config.yaml`,
  `Restart=always`, WorkingDirectory = install dir (data/ lives beside)
- **Windows**: service via nssm (`nssm install raidcal …\raidcal.exe`)
  or a scheduled task at boot
- **Docker**: `FROM scratch`-ready (no CGO); binary + config as
  mounts, `data/` as volume
- **Backup**: save `raidcal.db` (while running: `VACUUM INTO`/`.backup`)

## Legal

Licensed under **GPL-3.0** (see [LICENSE](LICENSE)).

Community tool, not affiliated with TeamSpeak Systems GmbH.
Uses only the documented ServerQuery interface.
Theme artwork partially derived from pbWoW3 child styles (GPL).
World of Warcraft and Blizzard Entertainment are trademarks of
Blizzard Entertainment, Inc. — this is a fan-made community tool,
not affiliated with or endorsed by Blizzard.
