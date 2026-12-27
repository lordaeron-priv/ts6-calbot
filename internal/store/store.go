// Package store = SQLite-Persistenz fuer Events + RSVPs (+ Templates,
// Bans, Anwesenheit — GroupCalendar-Featureset).
package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

// Event = ein Kalender-Eintrag.
type Event struct {
	ID           int64
	Title        string
	Description  string
	Type         string // raid|dungeon|pvp|social|meeting
	Icon         string // freies Emoji ("" = Typ-Icon)
	StartTS      int64  // unix
	DurationMin  int
	ChannelName  string // Name des Temp-Channels ("" = kein Temp-Raum)
	TempChannel  bool
	ChannelCid   int64 // angelegte cid (0 = noch nicht erzeugt)
	MaxAttendees int   // 0 = unbegrenzt, sonst Auto-Standby
	Approve      bool  // true = Planner muss Anmeldung bestaetigen
	CreatedBy    string
	CreatedTS    int64
	RemindMin    int
	Reminded     bool
	Poked        bool   // Invite-Pokes verschickt
	State        string // open|cancelled
	SeriesID     int64  // 0 = Einzel-Event, sonst ID des Serien-Roots
	SeriesIdx    int    // 0-basierter Index innerhalb der Serie
	SoftresID    string // softres.it-Raid-ID ("" = kein Sheet verknuepft)
	SoftresAdmin string // admin_token, nur bei RC-erstellten Sheets
}

// RSVP = eine Zusage/Absage.
type RSVP struct {
	EventID   int64
	Cldbid    string
	Name      string // Nickname-Snapshot fuer Anzeige
	State     string // yes|no|maybe
	Role      string // tank|heal|dps|"" = keine
	Class     string // WoW-Klasse (warrior…druid)|"" = keine
	Status    string // confirmed|standby|pending|denied
	Note      string
	Attended  bool // war zum Event-Zeitpunkt im Temp-Channel
	UpdatedTS int64
}

// Template = Event-Vorlage (Raid-Preset) fuer Planner.
// = die "Instanz"-Definition (WoW Forever: neue Raids kommen als
// Vorlage dazu, ohne Code-Aenderung).
type Template struct {
	ID           int64
	Name         string // kanonischer Name (en)
	NameDe       string // deutscher Name ('' = kein Mapping)
	Type         string
	Icon         string
	DurationMin  int
	MaxAttendees int
	TempChannel  bool
	Description  string
}

// Poll = Terminfindung (sesh-Modell: Optionen mit Startzeiten,
// User haken ab wo sie koennen).
type Poll struct {
	ID          int64
	Title       string
	Description string
	CreatedBy   string
	CreatedTS   int64
	State       string // open|closed
}

// PollOption = ein Terminvorschlag.
type PollOption struct {
	ID      int64
	PollID  int64
	StartTS int64
}

// PollVote = ein "kann ich" auf eine Option.
type PollVote struct {
	OptionID int64
	Cldbid   string
	Name     string
}

// Ban = Sperrung: cldbid global (EventID=0) oder pro Event.
type Ban struct {
	Cldbid  string
	EventID int64
	Reason  string
}

// Store = DB-Handle.
type Store struct{ db *sql.DB }

// Open oeffnet/legt die SQLite-DB an + migriert das Schema.
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite: serielle Schreibzugriffe
	if _, err := db.ExecContext(context.Background(), schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("schema: %w", err)
	}
	// Migrationen: neue Spalten an aeltere DBs anflanschen
	// ("duplicate column"-Fehler sind erwartet und ok)
	for _, m := range migrations {
		db.ExecContext(context.Background(), m)
	}
	s := &Store{db: db}
	s.seedTemplates()
	return s, nil
}

// seedTemplates legt einmalig Standard-Instanz-Vorlagen an
// (nur wenn die Tabelle leer ist — Fehler unkritisch).
func (s *Store) seedTemplates() {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM templates`).Scan(&n); err != nil || n > 0 {
		return
	}
	for _, t := range []Template{
		// --- Raids (WoW Forever: Classic + Forever-eigene) ---
		{Name: "Molten Core", NameDe: "Geschmolzener Kern", Type: "raid", Icon: "achievement_boss_ragnaros", DurationMin: 240, MaxAttendees: 40, TempChannel: true},
		{Name: "Onyxia's Lair", NameDe: "Onyxias Hort", Type: "raid", Icon: "achievement_boss_onyxia", DurationMin: 90, MaxAttendees: 40, TempChannel: true},
		{Name: "Blackwing Lair", NameDe: "Pechschwingenhort", Type: "raid", Icon: "achievement_boss_nefarion", DurationMin: 180, MaxAttendees: 40, TempChannel: true},
		{Name: "Zul'Gurub", NameDe: "Zul'Gurub", Type: "raid", Icon: "achievement_boss_hakkar", DurationMin: 180, MaxAttendees: 20, TempChannel: true},
		{Name: "Ruins of Ahn'Qiraj", NameDe: "Ruinen von Ahn'Qiraj", Type: "raid", Icon: "achievement_boss_ossiriantheunscarred", DurationMin: 120, MaxAttendees: 20, TempChannel: true},
		{Name: "Temple of Ahn'Qiraj", NameDe: "Tempel von Ahn'Qiraj", Type: "raid", Icon: "achievement_boss_cthun", DurationMin: 240, MaxAttendees: 40, TempChannel: true},
		{Name: "Naxxramas", NameDe: "Naxxramas", Type: "raid", Icon: "achievement_boss_kelthuzad_01", DurationMin: 240, MaxAttendees: 40, TempChannel: true},
		{Name: "The Barrow Deeps", NameDe: "Die Hügelgrab-Tiefen", Type: "raid", Icon: "achievement_zone_winterspring", DurationMin: 120, MaxAttendees: 10, TempChannel: true},
		{Name: "Hyjal Summit", NameDe: "Hyjalgipfel", Type: "raid", Icon: "inv_misc_branch_01", DurationMin: 240, MaxAttendees: 20, TempChannel: true},
		// --- Classic-Dungeons (NameDe = offizieller deutscher Client-Name) ---
		{Name: "Ragefire Chasm", NameDe: "Ragefireabgrund", Type: "dungeon", Icon: "spell_shadow_rainoffire", DurationMin: 45, MaxAttendees: 5, TempChannel: true},
		{Name: "Deadmines", NameDe: "Die Todesminen", Type: "dungeon", Icon: "inv_pick_02", DurationMin: 90, MaxAttendees: 5, TempChannel: true},
		{Name: "Wailing Caverns", NameDe: "Höhle des Wehklagens", Type: "dungeon", Icon: "inv_misc_branch_01", DurationMin: 90, MaxAttendees: 5, TempChannel: true},
		{Name: "Shadowfang Keep", NameDe: "Burg Schattenfang", Type: "dungeon", Icon: "spell_shadow_chilltouch", DurationMin: 75, MaxAttendees: 5, TempChannel: true},
		{Name: "Stormwind Stockade", NameDe: "Das Verlies", Type: "dungeon", Icon: "inv_misc_key_13", DurationMin: 45, MaxAttendees: 5, TempChannel: true},
		{Name: "Blackfathom Deeps", NameDe: "Tiefschwarze Grotte", Type: "dungeon", Icon: "inv_misc_shell_04", DurationMin: 60, MaxAttendees: 5, TempChannel: true},
		{Name: "Razorfen Kraul", NameDe: "Kral der Klingenauer", Type: "dungeon", Icon: "inv_misc_head_quillboar_01", DurationMin: 60, MaxAttendees: 5, TempChannel: true},
		{Name: "Gnomeregan", NameDe: "Gnomeregan", Type: "dungeon", Icon: "inv_misc_enggizmos_30", DurationMin: 90, MaxAttendees: 5, TempChannel: true},
		{Name: "Scarlet Monastery", NameDe: "Das scharlachrote Kloster", Type: "dungeon", Icon: "spell_holy_crusaderstrike", DurationMin: 90, MaxAttendees: 5, TempChannel: true},
		{Name: "Razorfen Downs", NameDe: "Hügel der Klingenauer", Type: "dungeon", Icon: "inv_misc_head_quillboar_01", DurationMin: 60, MaxAttendees: 5, TempChannel: true},
		{Name: "Uldaman", NameDe: "Uldaman", Type: "dungeon", Icon: "inv_misc_shovel_01", DurationMin: 120, MaxAttendees: 5, TempChannel: true},
		{Name: "Zul'Farrak", NameDe: "Zul'Farrak", Type: "dungeon", Icon: "inv_misc_head_troll_01", DurationMin: 120, MaxAttendees: 5, TempChannel: true},
		{Name: "Maraudon", NameDe: "Maraudon", Type: "dungeon", Icon: "spell_nature_natureguardian", DurationMin: 120, MaxAttendees: 5, TempChannel: true},
		{Name: "Sunken Temple", NameDe: "Der versunkene Tempel", Type: "dungeon", Icon: "inv_misc_head_dragon_green", DurationMin: 120, MaxAttendees: 5, TempChannel: true},
		{Name: "Blackrock Depths", NameDe: "Schwarzfelstiefen", Type: "dungeon", Icon: "achievement_character_dwarf_male", DurationMin: 180, MaxAttendees: 5, TempChannel: true},
		{Name: "Blackrock Spire", NameDe: "Schwarzfelsspitze", Type: "dungeon", Icon: "inv_misc_head_dragon_black", DurationMin: 150, MaxAttendees: 10, TempChannel: true},
		{Name: "Dire Maul", NameDe: "Düsterbruch", Type: "dungeon", Icon: "inv_misc_statue_02", DurationMin: 120, MaxAttendees: 5, TempChannel: true},
		{Name: "Scholomance", NameDe: "Scholomance", Type: "dungeon", Icon: "spell_shadow_animatedead", DurationMin: 120, MaxAttendees: 5, TempChannel: true},
		{Name: "Stratholme", NameDe: "Stratholme", Type: "dungeon", Icon: "inv_misc_bone_humanskull_01", DurationMin: 120, MaxAttendees: 5, TempChannel: true},
		// --- Forever-Dungeons (keine offiziellen de-Namen bekannt — Uebersetzung) ---
		{Name: "Hall of Thanes", NameDe: "Halle der Thane", Type: "dungeon", Icon: "achievement_character_dwarf_male", DurationMin: 60, MaxAttendees: 5, TempChannel: true},
		{Name: "Ruins of Lordaeron", NameDe: "Ruinen von Lordaeron", Type: "dungeon", Icon: "achievement_zone_tirisfalglades_01", DurationMin: 60, MaxAttendees: 5, TempChannel: true},
		{Name: "Excavation Site", NameDe: "Ausgrabungsstätte", Type: "dungeon", Icon: "inv_misc_shovel_01", DurationMin: 60, MaxAttendees: 5, TempChannel: true},
		{Name: "City of Dalaran", NameDe: "Stadt Dalaran", Type: "dungeon", Icon: "spell_arcane_portaldalaran", DurationMin: 60, MaxAttendees: 5, TempChannel: true},
		{Name: "The Drowned City", NameDe: "Die ertrunkene Stadt", Type: "dungeon", Icon: "inv_misc_fish_32", DurationMin: 90, MaxAttendees: 5, TempChannel: true},
		{Name: "Krol'dok Stronghold", NameDe: "Festung Krol'dok", Type: "dungeon", Icon: "achievement_character_orc_male", DurationMin: 90, MaxAttendees: 5, TempChannel: true},
		{Name: "Alcaz Prison", NameDe: "Alcaz-Gefängnis", Type: "dungeon", Icon: "inv_misc_key_13", DurationMin: 90, MaxAttendees: 5, TempChannel: true},
		{Name: "Blackmaw Hold", NameDe: "Schwarzmaulfeste", Type: "dungeon", Icon: "achievement_zone_azshara_01", DurationMin: 120, MaxAttendees: 5, TempChannel: true},
		{Name: "Shaper's Terrace", NameDe: "Terrasse des Formers", Type: "dungeon", Icon: "inv_misc_statue_02", DurationMin: 90, MaxAttendees: 5, TempChannel: true},
		// --- Sonstiges ---
		{Name: "Battlegrounds", NameDe: "Schlachtfelder", Type: "pvp", DurationMin: 120, TempChannel: true},
		{Name: "Guild Meeting", NameDe: "Gildentreffen", Type: "social", DurationMin: 60},
		{Name: "Raid Meeting", NameDe: "Raid-Meeting", Type: "meeting", DurationMin: 30},
	} {
		s.CreateTemplate(&t)
	}
}

func (s *Store) Close() error { return s.db.Close() }

// ---------- Events ----------

// CreateEvent legt ein Event an, liefert die ID.
func (s *Store) CreateEvent(e *Event) (int64, error) {
	r, err := s.db.Exec(`INSERT INTO events
		(title,description,type,icon,start_ts,duration_min,channel_name,
		 temp_channel,max_attendees,approve,created_by,created_ts,
		 remind_min,state,series_id,series_idx,softres_id,softres_admin)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		e.Title, e.Description, orDefault(e.Type, "raid"), e.Icon,
		e.StartTS, e.DurationMin, e.ChannelName, b2i(e.TempChannel),
		e.MaxAttendees, b2i(e.Approve), e.CreatedBy, e.CreatedTS,
		e.RemindMin, "open", e.SeriesID, e.SeriesIdx,
		e.SoftresID, e.SoftresAdmin)
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

// CreateSeries legt ein Serien-Root plus (count-1) materialisierte
// Folgetermine im Abstand everyDays an. Jedes Vorkommnis ist ein
// normales Event (RSVP/Reminder/Temp-Channel laufen unveraendert).
func (s *Store) CreateSeries(e *Event, everyDays, count int) (int64, error) {
	id, err := s.CreateEvent(e)
	if err != nil || count <= 1 || everyDays <= 0 {
		return id, err
	}
	if _, err := s.db.Exec(`UPDATE events SET series_id=? WHERE id=?`,
		id, id); err != nil {
		return id, err
	}
	for i := 1; i < count; i++ {
		c := *e
		// AddDate statt +86400s: Uhrzeit bleibt ueber DST-
		// Wechsel stabil (woechentlicher Raid bleibt 20:00 lokal).
		c.StartTS = time.Unix(e.StartTS, 0).Local().
			AddDate(0, 0, i*everyDays).Unix()
		c.SeriesID = id
		c.SeriesIdx = i
		if _, err := s.CreateEvent(&c); err != nil {
			return id, err
		}
	}
	return id, nil
}

// CancelSeries sagt alle noch offenen Mitglieder einer Serie ab.
func (s *Store) CancelSeries(seriesID int64) error {
	_, err := s.db.Exec(`UPDATE events SET state='cancelled'
		WHERE series_id=? AND state='open'`, seriesID)
	return err
}

// SeriesEvents liefert alle Mitglieder einer Serie (Root inklusive,
// nach Datum sortiert) — z.B. um pro Termin ein Softres-Sheet anzulegen.
func (s *Store) SeriesEvents(seriesID int64) ([]Event, error) {
	return s.queryEvents(`SELECT `+evCols+` FROM events
		WHERE series_id=? ORDER BY start_ts`, seriesID)
}

// SetSoftres verknuepft ein Event mit einem softres.it-Raid.
func (s *Store) SetSoftres(eventID int64, srID, adminToken string) error {
	_, err := s.db.Exec(`UPDATE events SET
		softres_id=?, softres_admin=? WHERE id=?`,
		srID, adminToken, eventID)
	return err
}

// ---------- Polls (Terminfindung) ----------

// CreatePoll legt eine Umfrage mit ihren Termin-Optionen an.
func (s *Store) CreatePoll(p *Poll, starts []int64) (int64, error) {
	r, err := s.db.Exec(`INSERT INTO polls
		(title,description,created_by,created_ts,state)
		VALUES (?,?,?,?,'open')`,
		p.Title, p.Description, p.CreatedBy, p.CreatedTS)
	if err != nil {
		return 0, err
	}
	p.ID, _ = r.LastInsertId()
	for _, ts := range starts {
		if _, err := s.db.Exec(`INSERT INTO poll_options
			(poll_id,start_ts) VALUES (?,?)`, p.ID, ts); err != nil {
			return p.ID, err
		}
	}
	return p.ID, nil
}

// ListPolls liefert Umfragen (offene zuerst, dann juengste).
func (s *Store) ListPolls() ([]Poll, error) {
	rows, err := s.db.Query(`SELECT id,title,description,created_by,
		created_ts,state FROM polls
		ORDER BY state='closed', created_ts DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Poll
	for rows.Next() {
		var p Poll
		if err := rows.Scan(&p.ID, &p.Title, &p.Description,
			&p.CreatedBy, &p.CreatedTS, &p.State); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetPoll laedt eine Umfrage (nil wenn nicht vorhanden).
func (s *Store) GetPoll(id int64) (*Poll, error) {
	var p Poll
	err := s.db.QueryRow(`SELECT id,title,description,created_by,
		created_ts,state FROM polls WHERE id=?`, id).
		Scan(&p.ID, &p.Title, &p.Description, &p.CreatedBy,
			&p.CreatedTS, &p.State)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// ListPollOptions liefert die Optionen einer Umfrage (chronologisch).
func (s *Store) ListPollOptions(pollID int64) ([]PollOption, error) {
	rows, err := s.db.Query(`SELECT id,poll_id,start_ts FROM poll_options
		WHERE poll_id=? ORDER BY start_ts`, pollID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PollOption
	for rows.Next() {
		var o PollOption
		if err := rows.Scan(&o.ID, &o.PollID, &o.StartTS); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// ListPollVotes liefert alle Stimmen einer Umfrage.
func (s *Store) ListPollVotes(pollID int64) ([]PollVote, error) {
	rows, err := s.db.Query(`SELECT v.option_id,v.cldbid,v.name
		FROM poll_votes v JOIN poll_options o ON o.id=v.option_id
		WHERE o.poll_id=? ORDER BY v.option_id,v.name`, pollID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PollVote
	for rows.Next() {
		var v PollVote
		if err := rows.Scan(&v.OptionID, &v.Cldbid, &v.Name); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// SetPollVotes ersetzt die Stimmen eines Users auf einer Umfrage
// (Checkbox-Modell: gesetzte Optionen = kann, Rest geloescht).
func (s *Store) SetPollVotes(pollID int64, cldbid, name string,
	optionIDs []int64) error {
	if _, err := s.db.Exec(`DELETE FROM poll_votes WHERE cldbid=?
		AND option_id IN (SELECT id FROM poll_options WHERE poll_id=?)`,
		cldbid, pollID); err != nil {
		return err
	}
	for _, oid := range optionIDs {
		if _, err := s.db.Exec(`INSERT OR IGNORE INTO poll_votes
			(option_id,cldbid,name) VALUES (?,?,?)`,
			oid, cldbid, name); err != nil {
			return err
		}
	}
	return nil
}

// SetPollState setzt open|closed (Schliessen/Reaktivieren).
func (s *Store) SetPollState(id int64, state string) error {
	_, err := s.db.Exec(`UPDATE polls SET state=? WHERE id=?`, state, id)
	return err
}

// UpdateEvent schreibt die editierbaren Felder zurueck.
func (s *Store) UpdateEvent(e *Event) error {
	_, err := s.db.Exec(`UPDATE events SET
		title=?,description=?,type=?,icon=?,start_ts=?,duration_min=?,
		channel_name=?,temp_channel=?,max_attendees=?,approve=?,
		remind_min=?,state=? WHERE id=?`,
		e.Title, e.Description, orDefault(e.Type, "raid"), e.Icon,
		e.StartTS, e.DurationMin, e.ChannelName, b2i(e.TempChannel),
		e.MaxAttendees, b2i(e.Approve), e.RemindMin, e.State, e.ID)
	return err
}

const evCols = `id,title,description,type,icon,start_ts,duration_min,
	channel_name,temp_channel,channel_cid,max_attendees,approve,
	created_by,created_ts,remind_min,reminded,poked,state,
	series_id,series_idx,softres_id,softres_admin`

// GetEvent laedt ein Event.
func (s *Store) GetEvent(id int64) (*Event, error) {
	row := s.db.QueryRow(`SELECT `+evCols+` FROM events WHERE id=?`, id)
	return scanEvent(row)
}

// ListEvents liefert Events ab fromTS (default: kommende, state=open).
func (s *Store) ListEvents(fromTS int64, includeCancelled bool) ([]Event, error) {
	q := `SELECT ` + evCols + ` FROM events WHERE start_ts >= ?`
	args := []interface{}{fromTS}
	if !includeCancelled {
		q += ` AND state='open'`
	}
	q += ` ORDER BY start_ts`
	return s.queryEvents(q, args...)
}

// EventsInRange liefert Events im Zeitfenster [from,to) fuer die
// Monatsansicht (inkl. Tage ohne Events leer — der Caller fuellt).
func (s *Store) EventsInRange(fromTS, toTS int64) ([]Event, error) {
	return s.queryEvents(`SELECT `+evCols+` FROM events
		WHERE state='open' AND start_ts >= ? AND start_ts < ?
		ORDER BY start_ts`, fromTS, toTS)
}

// RunningEvents liefert offene Events, die gerade laufen
// (start <= now < end) — fuer Anwesenheits-Markierung.
func (s *Store) RunningEvents(nowTS int64) ([]Event, error) {
	return s.queryEvents(`SELECT `+evCols+` FROM events
		WHERE state='open' AND temp_channel=1 AND channel_cid>0
		  AND start_ts <= ? AND start_ts + duration_min*60 > ?`,
		nowTS, nowTS)
}

// PendingReminders: offene Events, deren Reminder faellig ist.
func (s *Store) PendingReminders(nowTS int64) ([]Event, error) {
	return s.queryEvents(`SELECT `+evCols+` FROM events
		WHERE state='open' AND reminded=0
		  AND start_ts - remind_min*60 <= ? AND start_ts > ?`, nowTS, nowTS)
}

// DueTempChannels: Events deren Temp-Raum angelegt werden muss.
// Nur zukuenftige Events — sonst entsteht ein Create/Delete-Loop
// fuer bereits vergangene (ExpiredTempChannels killt sie sofort).
func (s *Store) DueTempChannels(nowTS, leadSec int64) ([]Event, error) {
	return s.queryEvents(`SELECT `+evCols+` FROM events
		WHERE state='open' AND temp_channel=1 AND channel_cid=0
		  AND start_ts - ? <= ? AND start_ts > ?`, leadSec, nowTS, nowTS)
}

// ExpiredTempChannels: Temp-Raeume, deren Event vorbei ist (Ende+grace).
func (s *Store) ExpiredTempChannels(nowTS, graceSec int64) ([]Event, error) {
	return s.queryEvents(`SELECT `+evCols+` FROM events
		WHERE temp_channel=1 AND channel_cid>0
		  AND start_ts + duration_min*60 + ? <= ?`, graceSec, nowTS)
}

// StartingEvents: Events, die gerade begonnen haben und noch laufen
// (start <= now < end) — dafuer werden Invite-Pokes verschickt.
func (s *Store) StartingEvents(nowTS int64) ([]Event, error) {
	return s.queryEvents(`SELECT `+evCols+` FROM events
		WHERE state='open' AND poked=0 AND start_ts <= ?
		  AND start_ts + duration_min*60 > ?`, nowTS, nowTS)
}

func (s *Store) queryEvents(q string, args ...interface{}) ([]Event, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *e)
	}
	return out, rows.Err()
}

// Kleine Setter.
func (s *Store) MarkReminded(id int64) error {
	_, err := s.db.Exec(`UPDATE events SET reminded=1 WHERE id=?`, id)
	return err
}

func (s *Store) MarkPoked(id int64) error {
	_, err := s.db.Exec(`UPDATE events SET poked=1 WHERE id=?`, id)
	return err
}

func (s *Store) SetChannelCid(id, cid int64) error {
	_, err := s.db.Exec(`UPDATE events SET channel_cid=? WHERE id=?`, cid, id)
	return err
}

func (s *Store) ClearChannelCid(id int64) error {
	_, err := s.db.Exec(`UPDATE events SET channel_cid=0 WHERE id=?`, id)
	return err
}

// ---------- RSVPs ----------

// SetRSVP legt/aktualisiert eine Anmeldung (Upsert). Der Status
// (confirmed/standby/pending) wird vom Caller per ResolveStatus
// gesetzt — danach PromoteStandby aufrufen.
func (s *Store) SetRSVP(r *RSVP) error {
	_, err := s.db.Exec(`INSERT INTO rsvps
		(event_id,cldbid,name,state,role,class,status,note,updated_ts)
		VALUES (?,?,?,?,?,?,?,?,?)
		ON CONFLICT(event_id,cldbid) DO UPDATE SET
		name=excluded.name,state=excluded.state,role=excluded.role,
		class=excluded.class,status=excluded.status,note=excluded.note,
		updated_ts=excluded.updated_ts`,
		r.EventID, r.Cldbid, r.Name, r.State, r.Role, r.Class,
		orDefault(r.Status, "confirmed"), r.Note, r.UpdatedTS)
	return err
}

// ResolveStatus bestimmt den Status einer neuen yes-Anmeldung:
// approve → pending; Limit erreicht → standby; sonst confirmed.
func (s *Store) ResolveStatus(e *Event) string {
	if e.Approve {
		return "pending"
	}
	if e.MaxAttendees > 0 && s.countConfirmed(e.ID) >= e.MaxAttendees {
		return "standby"
	}
	return "confirmed"
}

func (s *Store) countConfirmed(eventID int64) int {
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM rsvps
		WHERE event_id=? AND state='yes' AND status='confirmed'`,
		eventID).Scan(&n)
	return n
}

// ConfirmedCount = Anzahl bestaetigter Zusagen (fuer Approval-Limit).
func (s *Store) ConfirmedCount(eventID int64) int {
	return s.countConfirmed(eventID)
}

// PromoteStandby rueckt aelteste Standby-Anmeldungen nach, wenn
// Plaetze frei werden (nach Abmeldung/Deny). Liefert beförderte
// cldbids (fuer PM-Benachrichtigung).
func (s *Store) PromoteStandby(e *Event) []string {
	if e.MaxAttendees <= 0 {
		return nil
	}
	free := e.MaxAttendees - s.countConfirmed(e.ID)
	if free <= 0 {
		return nil
	}
	rows, err := s.db.Query(`SELECT cldbid FROM rsvps
		WHERE event_id=? AND state='yes' AND status='standby'
		ORDER BY updated_ts LIMIT ?`, e.ID, free)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		s.db.Exec(`UPDATE rsvps SET status='confirmed'
			WHERE event_id=? AND cldbid=?`, e.ID, id)
	}
	return ids
}

// SetRSVPStatus setzt den Status explizit (Approval-Queue).
func (s *Store) SetRSVPStatus(eventID int64, cldbid, status string) error {
	_, err := s.db.Exec(`UPDATE rsvps SET status=? WHERE event_id=? AND cldbid=?`,
		status, eventID, cldbid)
	return err
}

// GetRSVP laedt eine Anmeldung (nil wenn nicht vorhanden).
func (s *Store) GetRSVP(eventID int64, cldbid string) (*RSVP, error) {
	row := s.db.QueryRow(`SELECT event_id,cldbid,name,state,role,class,status,
		note,attended,updated_ts FROM rsvps
		WHERE event_id=? AND cldbid=?`, eventID, cldbid)
	r, err := scanRSVP(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return r, err
}

// ListRSVPs liefert alle Anmeldungen eines Events.
func (s *Store) ListRSVPs(eventID int64) ([]RSVP, error) {
	rows, err := s.db.Query(`SELECT event_id,cldbid,name,state,role,class,status,
		note,attended,updated_ts FROM rsvps WHERE event_id=?
		ORDER BY state,updated_ts`, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RSVP
	for rows.Next() {
		r, err := scanRSVP(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

// MarkAttended setzt das attended-Flag.
func (s *Store) MarkAttended(eventID int64, cldbid string) error {
	_, err := s.db.Exec(`UPDATE rsvps SET attended=1
		WHERE event_id=? AND cldbid=?`, eventID, cldbid)
	return err
}

// AttendanceStats: vergangene Events mit Anwesenheitsquote
// (Name, Datum, Zugesagte, davon anwesend).
func (s *Store) AttendanceStats(nowTS int64) ([]struct {
	Event    Event
	SignedUp int
	Attended int
}, error) {
	rows, err := s.db.Query(`SELECT `+evCols+` FROM events
		WHERE state='open' AND start_ts + duration_min*60 <= ?
		ORDER BY start_ts DESC LIMIT 50`, nowTS)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var evs []Event
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		evs = append(evs, *e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Counts erst NACH rows.Close() — MaxOpenConns(1): QueryRow
	// innerhalb der offenen Rows haelt die einzige Verbindung.
	var out []struct {
		Event    Event
		SignedUp int
		Attended int
	}
	for _, e := range evs {
		var su, at int
		s.db.QueryRow(`SELECT COUNT(*) FROM rsvps WHERE event_id=?
			AND state='yes' AND status IN ('confirmed','standby')`,
			e.ID).Scan(&su)
		s.db.QueryRow(`SELECT COUNT(*) FROM rsvps WHERE event_id=? AND attended=1`,
			e.ID).Scan(&at)
		out = append(out, struct {
			Event    Event
			SignedUp int
			Attended int
		}{e, su, at})
	}
	return out, nil
}

// ---------- Templates ----------

func (s *Store) CreateTemplate(t *Template) (int64, error) {
	r, err := s.db.Exec(`INSERT INTO templates
		(name,name_de,type,icon,duration_min,max_attendees,temp_channel,description)
		VALUES (?,?,?,?,?,?,?,?)`,
		t.Name, t.NameDe, orDefault(t.Type, "raid"), t.Icon, t.DurationMin,
		t.MaxAttendees, b2i(t.TempChannel), t.Description)
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

func (s *Store) DeleteTemplate(id int64) error {
	_, err := s.db.Exec(`DELETE FROM templates WHERE id=?`, id)
	return err
}

func (s *Store) ListTemplates() ([]Template, error) {
	rows, err := s.db.Query(`SELECT id,name,name_de,type,icon,duration_min,
		max_attendees,temp_channel,description FROM templates ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Template
	for rows.Next() {
		var t Template
		var tc int
		if err := rows.Scan(&t.ID, &t.Name, &t.NameDe, &t.Type, &t.Icon,
			&t.DurationMin, &t.MaxAttendees, &tc, &t.Description); err != nil {
			return nil, err
		}
		t.TempChannel = tc == 1
		out = append(out, t)
	}
	return out, rows.Err()
}

// ---------- Settings (Admin-Overlay ueber config.yaml) ----------

// AllSettings = alle Overlay-Werte (key→value).
func (s *Store) AllSettings() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT key,value FROM settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// SetSetting: value="" loescht den Overlay-Eintrag
// (→ config.yaml-Default greift wieder).
func (s *Store) SetSetting(key, value string) error {
	return s.SetSettings(map[string]string{key: value})
}

// SetSettings schreibt mehrere Overlay-Werte in einer Transaktion.
func (s *Store) SetSettings(values map[string]string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for key, value := range values {
		if value == "" {
			if _, err := tx.Exec(`DELETE FROM settings WHERE key=?`, key); err != nil {
				return err
			}
			continue
		}
		if _, err := tx.Exec(`INSERT INTO settings (key,value) VALUES (?,?)
			ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ---------- Bans ----------

// IsBanned: globale oder Event-Sperre vorhanden?
func (s *Store) IsBanned(cldbid string, eventID int64) bool {
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM bans
		WHERE cldbid=? AND (event_id=0 OR event_id=?)`,
		cldbid, eventID).Scan(&n)
	return n > 0
}

func (s *Store) AddBan(b *Ban) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO bans
		(cldbid,event_id,reason) VALUES (?,?,?)`,
		b.Cldbid, b.EventID, b.Reason)
	return err
}

func (s *Store) RemoveBan(cldbid string, eventID int64) error {
	_, err := s.db.Exec(`DELETE FROM bans WHERE cldbid=? AND event_id=?`,
		cldbid, eventID)
	return err
}

func (s *Store) ListBans() ([]Ban, error) {
	rows, err := s.db.Query(`SELECT cldbid,event_id,reason FROM bans
		ORDER BY event_id,cldbid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Ban
	for rows.Next() {
		var b Ban
		if err := rows.Scan(&b.Cldbid, &b.EventID, &b.Reason); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// ---------- scan ----------

type scanner interface {
	Scan(dest ...interface{}) error
}

func scanEvent(row scanner) (*Event, error) {
	var e Event
	var tc, ap, rem, pk int
	err := row.Scan(&e.ID, &e.Title, &e.Description, &e.Type, &e.Icon,
		&e.StartTS, &e.DurationMin, &e.ChannelName, &tc,
		&e.ChannelCid, &e.MaxAttendees, &ap, &e.CreatedBy,
		&e.CreatedTS, &e.RemindMin, &rem, &pk, &e.State,
		&e.SeriesID, &e.SeriesIdx, &e.SoftresID, &e.SoftresAdmin)
	if err != nil {
		return nil, err
	}
	e.TempChannel = tc == 1
	e.Approve = ap == 1
	e.Reminded = rem == 1
	e.Poked = pk == 1
	return &e, nil
}

func scanRSVP(row scanner) (*RSVP, error) {
	var r RSVP
	var at int
	err := row.Scan(&r.EventID, &r.Cldbid, &r.Name, &r.State, &r.Role,
		&r.Class, &r.Status, &r.Note, &at, &r.UpdatedTS)
	if err != nil {
		return nil, err
	}
	r.Attended = at == 1
	return &r, nil
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

const schema = `
CREATE TABLE IF NOT EXISTS events (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  title TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  type TEXT NOT NULL DEFAULT 'raid',
  icon TEXT NOT NULL DEFAULT '',
  start_ts INTEGER NOT NULL,
  duration_min INTEGER NOT NULL DEFAULT 60,
  channel_name TEXT NOT NULL DEFAULT '',
  temp_channel INTEGER NOT NULL DEFAULT 0,
  channel_cid INTEGER NOT NULL DEFAULT 0,
  max_attendees INTEGER NOT NULL DEFAULT 0,
  approve INTEGER NOT NULL DEFAULT 0,
  created_by TEXT NOT NULL DEFAULT '',
  created_ts INTEGER NOT NULL,
  remind_min INTEGER NOT NULL DEFAULT 15,
  reminded INTEGER NOT NULL DEFAULT 0,
  poked INTEGER NOT NULL DEFAULT 0,
  state TEXT NOT NULL DEFAULT 'open',
  series_id INTEGER NOT NULL DEFAULT 0,
  series_idx INTEGER NOT NULL DEFAULT 0,
  softres_id TEXT NOT NULL DEFAULT '',
  softres_admin TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS rsvps (
  event_id INTEGER NOT NULL,
  cldbid TEXT NOT NULL,
  name TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL,
  role TEXT NOT NULL DEFAULT '',
  class TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'confirmed',
  note TEXT NOT NULL DEFAULT '',
  attended INTEGER NOT NULL DEFAULT 0,
  updated_ts INTEGER NOT NULL,
  PRIMARY KEY (event_id, cldbid)
);
CREATE TABLE IF NOT EXISTS templates (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  name_de TEXT NOT NULL DEFAULT '',
  type TEXT NOT NULL DEFAULT 'raid',
  icon TEXT NOT NULL DEFAULT '',
  duration_min INTEGER NOT NULL DEFAULT 120,
  max_attendees INTEGER NOT NULL DEFAULT 0,
  temp_channel INTEGER NOT NULL DEFAULT 1,
  description TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS settings (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS bans (
  cldbid TEXT NOT NULL,
  event_id INTEGER NOT NULL DEFAULT 0,
  reason TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (cldbid, event_id)
);
CREATE TABLE IF NOT EXISTS polls (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  title TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  created_by TEXT NOT NULL DEFAULT '',
  created_ts INTEGER NOT NULL,
  state TEXT NOT NULL DEFAULT 'open'
);
CREATE TABLE IF NOT EXISTS poll_options (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  poll_id INTEGER NOT NULL,
  start_ts INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS poll_votes (
  option_id INTEGER NOT NULL,
  cldbid TEXT NOT NULL,
  name TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (option_id, cldbid)
);
CREATE INDEX IF NOT EXISTS idx_events_start ON events(start_ts);
`

// migrations: ALTER fuer DBs aus der Geruest-Version
// (Fehler wie "duplicate column" werden ignoriert).
var migrations = []string{
	`ALTER TABLE events ADD COLUMN type TEXT NOT NULL DEFAULT 'raid'`,
	`ALTER TABLE events ADD COLUMN icon TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE templates ADD COLUMN icon TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE templates ADD COLUMN name_de TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE events ADD COLUMN max_attendees INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE events ADD COLUMN approve INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE events ADD COLUMN poked INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE rsvps ADD COLUMN role TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE rsvps ADD COLUMN status TEXT NOT NULL DEFAULT 'confirmed'`,
	`ALTER TABLE rsvps ADD COLUMN attended INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE events ADD COLUMN series_id INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE events ADD COLUMN series_idx INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE rsvps ADD COLUMN class TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE events ADD COLUMN softres_id TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE events ADD COLUMN softres_admin TEXT NOT NULL DEFAULT ''`,
}
