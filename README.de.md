# ts6-calbot (RaidCal)

> **⚠️ Umgezogen — das Projekt lebt weiter als [TS6Server-Suite](https://github.com/lordaeron-priv/TS6Server-Suite).**
> Der Kalender ist der Kern der Suite; alles hier (Web-UI, Anmeldungen,
> Umfragen, Erinnerungen, iCal) funktioniert dort out-of-the-box, plus
> optionale Community-Module (Webhooks, Onboarding, Audit, AutoMod).
> **Neue Releases erscheinen nur noch im Suite-Repo.** Dieses Repo ist
> archiviert und bleibt für die Historie erhalten.

Raid-/Event-Kalender-Bot für **TeamSpeak 6** — eigenständiger Go-Service
auf **reiner ServerQuery-Basis** (SSH :10022). Kein Plugin, kein
Client-Patching, keine Server-Modifikation.

Eine **self-hosted Alternative zu Discord-Raid-Planern** (Raid-Helper,
sesh, …) für Gilden und Communities auf TeamSpeak — alle Daten bleiben
auf dem eigenen Host, keine Accounts, kein Premium-Tier.

🇬🇧 [English version](README.md)

![RaidKalender — Monatsansicht (fel-Theme)](docs/screenshot.png)

## Features

- **In-Client sichtbar**: 📅-Kalender-Channel (BB-formatierte Eventliste
  + Topic), Temp-Channels zum Termin
- **Bedienbar**: PM/Channel-Kommandos (`!events`, `!rsvp`, `!ja/!nein/!vll`,
  `!poll`, `!add` — Planner/Admins) plus vollständige Browser-UI
- **RSVP**: ja/nein/vielleicht + Rolle (tank/heal/dps) + **WoW-Klasse**
  + Notiz; Standby-Queue mit Auto-Nachrücken, Approval-Modus, Bans
- **Serien**: wiederkehrende Events (7/14/28 Tage × 2–12 Termine),
  per Web-UI oder `!add …|7|4`
- **Zeit-Polls**: Terminfindung sesh-artig (`!poll` oder /polls),
  Siegertermin wird per Klick zum Event
- **softres.it-Integration**: Soft-Reserve-Sheet beim Event-Anlegen
  automatisch erstellen (Instanz-Katalog live von der API) oder
  bestehenden Link verknüpfen; Detailseite zeigt Live-Reservierungen
- **Automatik**: Erinnerungen per PM (online) bzw. Offline-Message,
  Temp-Channel 10 min vor Start → Aufräumen 30 min nach Ende
- **iCal-Feed**: `/cal.ics` (öffentlich, abonnierbar) + Einzel-ICS je Event
- **Themes**: 8 eingebettete WoW-Skins + nachinstallierbare Disk-Themes
  (`data/themes/<name>/`, Zip-Upload im Admin-Center)
- **Statistik**: /stats mit Zusagen-/Anwesenheits-Quote je Event
- de/en pro User umschaltbar; Browser-Zeitzone via Mini-JS

## Voraussetzungen

> **Hinweis:** TeamSpeak 6 befindet sich aktuell in der **Beta**
> (inkl. myTS-Account-Zwang auf Client-Seite). Dieser Bot nutzt
> ausschließlich die dokumentierte SSH-ServerQuery — läuft mit den
> aktuellen TS6-Betas, künftige Releases können Verhalten ändern.

- TS6-Server mit SSH-ServerQuery (Port 10022)
- Query-Login (z.B. `serveradmin`) + Rechte für channelcreate/-edit,
  sendtextmessage, messagesend, servernotifyregister
- Bot-Host-IP in `query_ip_allowlist.txt` des Servers
- (optional) `hostkey_sha256` pinning — Fingerprint landet beim
  ersten Connect im Log

## Build & Run

Ausführliche Anleitung inkl. Diensten/Docker: **[INSTALL.md](INSTALL.md)**.

```sh
go build -o raidcal.exe ./cmd/raidcal   # Linux: GOOS=linux → raidcal
cp config.example.yaml config.yaml    # anpassen!
./raidcal.exe -config config.yaml
```

Eine Binary genügt — Templates, CSS, Themes, Instanz-Vorlagen sind
eingebettet (`go:embed`). Laufzeit-Daten:

```
raidcal.db             # SQLite (Pfad via db_path konfigurierbar)
data/icons/            # optionale eigene Icons (Drops)
data/themes/<name>/    # Disk-Themes: theme.css + optional bg.*/logo.*
```

## Kommandos (PM oder Channel)

| Kommando | Wer | Zweck |
|---|---|---|
| `!help` | alle | Übersicht |
| `!events` / `!list` | alle | kommende Events |
| `!event <id>` | alle | Details + Teilnehmer + SR-Link |
| `!rsvp <id> ja\|nein\|vll [rolle] [klasse] [notiz]` | alle | An-/Abmeldung |
| `!ja / !nein / !vll` | alle | Quick-RSVP (nächstes Event) |
| `!kalender` / `!web` | alle | Web-Login-Link (Einmal-Token) |
| `!me` | alle | eigene Anmeldungen |
| `!add <Titel>\|<JJJJ-MM-TT HH:MM>\|<min>[\|<Beschr.>[\|<every=7\|14\|28>\|<2-12>]]` | Planner | Event/Serie anlegen |
| `!poll <Titel>\|<JJJJ-MM-TT HH:MM>\|<...>` | Planner | Termin-Umfrage |
| `!cancel <id>` | Planner/Admin | absagen (Admins: alle) |

## Web-UI

`web.listen` → `http://host:8090` — lesend öffentlich. Login per
`!kalender`-Token (User) oder `admin_token` (Admin-Center /admin:
Settings, Templates, Bans, Theme-Upload, Serien-Verwaltung).

## Betrieb

- **Linux/systemd**: Binary + config.yaml ablegen, Unit mit
  `ExecStart=/opt/raidcal/raidcal -config /opt/raidcal/config.yaml`,
  `Restart=always`, WorkingDirectory = Ablageort (data/ liegt daneben)
- **Windows**: Dienst via nssm (`nssm install raidcal …\raidcal.exe`)
  oder geplante Aufgabe beim Boot
- **Docker**: `FROM scratch`-fähig (kein CGO); Binary + config als
  Mount, `data/` als Volume
- **Backup**: `raidcal.db` sichern (laufend: `VACUUM INTO`/`.backup`)

## Rechtliches

Lizenziert unter **GPL-3.0** (siehe [LICENSE](LICENSE)).

Community-Tool, nicht affiliiert mit TeamSpeak Systems GmbH.
Nutzt ausschließlich die dokumentierte ServerQuery-Schnittstelle.
Theme-Artwork teils pbWoW3-Childstyles (GPL).
World of Warcraft und Blizzard Entertainment sind Marken von
Blizzard Entertainment, Inc. — Fan-Community-Tool, nicht
affiliiert mit oder unterstützt von Blizzard.
