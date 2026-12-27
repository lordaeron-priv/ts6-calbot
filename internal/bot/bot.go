// Package bot = PM-Command-Handler (!events, !rsvp, ...).
//
// Nutzer schreiben dem Query-Client eine private Nachricht —
// notifytextmessage loest den Router aus. Nur offizielles
// ServerQuery, kein Voice-Protokoll.
package bot

import (
	"crypto/rand"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lordaeron-priv/ts6-calbot/internal/cal"
	"github.com/lordaeron-priv/ts6-calbot/internal/config"
	"github.com/lordaeron-priv/ts6-calbot/internal/i18n"
	"github.com/lordaeron-priv/ts6-calbot/internal/query"
	"github.com/lordaeron-priv/ts6-calbot/internal/store"
)

// QueryAPI = die vom Bot genutzte Query-Funktion (dienlich fuer Tests).
type QueryAPI interface {
	Exec(c *query.Command) query.Result
	SendPM(clid, msg string) query.Result
	SendChannel(cid, msg string) query.Result
	SelfClid() string
	CalCid() string
	ClientDBID(clid string) (cldbid, nick string, sgs []string)
}

// loginToken = Einmal-Token fuer den Web-Login (!kalender-Link).
type loginToken struct {
	cldbid, nick string
	sgs          []string
	expires      time.Time
}

// Bot verarbeitet PM-/Channel-Kommandos.
type Bot struct {
	cfg      *config.Runtime
	st       *store.Store
	q        QueryAPI
	log      *slog.Logger
	OnChange func() // Sync-Trigger (Kalender-Channel neu rendern)

	tokMu  sync.Mutex
	tokens map[string]loginToken
}

func New(cfg *config.Runtime, st *store.Store, q QueryAPI,
	log *slog.Logger) *Bot {
	return &Bot{cfg: cfg, st: st, q: q, log: log,
		tokens: map[string]loginToken{}}
}

// lang = aktuelle Bot-Sprache aus dem jeweils gueltigen Config-Snapshot.
func (b *Bot) lang() string { return b.cfg.Snapshot().Bot.Lang }

// RedeemToken loest einen Login-Token ein (Web /auth?t=).
// Einmalig + 10 min TTL. Liefert cldbid+nick+sgs des Users.
func (b *Bot) RedeemToken(token string) (cldbid, nick string,
	sgs []string, ok bool) {
	b.tokMu.Lock()
	defer b.tokMu.Unlock()
	now := time.Now()
	for t, w := range b.tokens {
		if now.After(w.expires) {
			delete(b.tokens, t)
		}
	}
	lt, found := b.tokens[token]
	if !found {
		return "", "", nil, false
	}
	delete(b.tokens, token)
	return lt.cldbid, lt.nick, lt.sgs, true
}

// HandleTextMessage — aus notifytextmessage.
// targetmode=1: PM an den Bot → Antwort per PM.
// targetmode=2: Channel-Chat → Antwort in denselben Channel.
func (b *Bot) HandleTextMessage(props map[string]string) {
	mode := props["targetmode"]
	if mode != "1" && mode != "2" {
		return
	}
	msg := strings.TrimSpace(props["msg"])
	if !strings.HasPrefix(msg, "!") {
		return
	}
	clid := props["invokerid"]
	if clid == "" || clid == b.q.SelfClid() {
		return
	}
	// Antwort-Ziel: PM → invoker, Channel → Kalender-Channel
	// (notify liefert bei targetmode=2 kein target-Feld)
	var replyFn func(string)
	if mode == "1" {
		replyFn = func(l string) { b.q.SendPM(clid, l) }
	} else {
		cid := props["target"]
		if cid == "" {
			cid = b.q.CalCid()
		}
		if cid == "" {
			return
		}
		replyFn = func(l string) { b.q.SendChannel(cid, l) }
	}
	cldbid, nick, sgs := b.q.ClientDBID(clid)
	parts := strings.Fields(msg)
	cmd := strings.ToLower(strings.TrimPrefix(parts[0], "!"))
	args := parts[1:]

	var reply string
	pmReply := false // RSVP-Quittungen immer privat
	switch cmd {
	case "help":
		reply = i18n.T(b.lang(), "help")
	case "events", "list":
		reply = b.cmdEvents()
	case "event":
		reply = b.cmdEvent(args)
	case "rsvp":
		reply = b.cmdRSVP(cldbid, nick, args)
		pmReply = true
	case "ja", "yes":
		reply = b.cmdQuick(cldbid, nick, "yes", args)
		pmReply = true
	case "nein", "no":
		reply = b.cmdQuick(cldbid, nick, "no", args)
		pmReply = true
	case "vll", "vielleicht", "maybe":
		reply = b.cmdQuick(cldbid, nick, "maybe", args)
		pmReply = true
	case "kalender", "web", "k":
		reply = b.cmdKalender(clid, cldbid, nick, sgs)
	case "me":
		reply = b.cmdMe(cldbid, nick)
	case "add":
		if !b.cfg.Snapshot().IsPlanner(cldbid, sgs) || b.st.IsBanned(cldbid, 0) {
			reply = i18n.T(b.lang(), "admin_only")
		} else {
			reply = b.cmdAdd(args, cldbid)
		}
	case "poll":
		if !b.cfg.Snapshot().IsPlanner(cldbid, sgs) || b.st.IsBanned(cldbid, 0) {
			reply = i18n.T(b.lang(), "admin_only")
		} else {
			reply = b.cmdPoll(args, cldbid)
		}
	case "cancel":
		reply = b.cmdCancel(args, cldbid, sgs)
	default:
		reply = i18n.T(b.lang(), "help")
	}
	if pmReply {
		replyFn = func(l string) { b.q.SendPM(clid, l) }
	}
	for _, line := range strings.Split(reply, "\n") {
		replyFn(line)
	}
}

func (b *Bot) cmdEvents() string {
	evs, err := b.st.ListEvents(time.Now().Unix(), false)
	if err != nil || len(evs) == 0 {
		return i18n.T(b.lang(), "no_events")
	}
	var sb strings.Builder
	sb.WriteString(i18n.T(b.lang(), "events_header"))
	for _, e := range evs {
		yes := countYes(b.st, e.ID)
		sb.WriteString("\n" + i18n.T(b.lang(), "event_line",
			e.ID, e.Title, time.Unix(e.StartTS, 0).Format("02.01. 15:04"),
			e.DurationMin, yes))
	}
	return sb.String()
}

func (b *Bot) cmdEvent(args []string) string {
	id, ok := atoiArg(args, 0)
	if !ok {
		return i18n.T(b.lang(), "help")
	}
	e, err := b.st.GetEvent(id)
	if err != nil {
		return i18n.T(b.lang(), "event_not_found", id)
	}
	rsvps, _ := b.st.ListRSVPs(id)
	return cal.FormatEvent(b.lang(), e, rsvps)
}

// nextEvent = das naechste offene Event (fuer id-lose Kommandos).
func (b *Bot) nextEvent() (*store.Event, error) {
	evs, err := b.st.ListEvents(time.Now().Unix(), false)
	if err != nil || len(evs) == 0 {
		return nil, err
	}
	return &evs[0], nil
}

func (b *Bot) cmdRSVP(cldbid, nick string, args []string) string {
	if len(args) == 0 {
		return i18n.T(b.lang(), "help")
	}
	// id optional: "!rsvp ja" → naechstes Event
	var id int64
	stateIdx := 0
	if v, ok := atoiArg(args, 0); ok {
		id = v
		stateIdx = 1
	} else {
		e, err := b.nextEvent()
		if err != nil {
			return i18n.T(b.lang(), "no_events")
		}
		id = e.ID
	}
	if len(args) <= stateIdx {
		return i18n.T(b.lang(), "help")
	}
	state, ok := cal.ParseState(args[stateIdx])
	if !ok {
		return i18n.T(b.lang(), "rsvp_bad_state")
	}
	role, class, rest := parseRoleClass(args[stateIdx+1:])
	return b.setRSVP(id, cldbid, nick, state, role, class,
		strings.Join(rest, " "))
}

// cmdQuick = Kurzform !ja/!nein/!vll [id] [rolle].
func (b *Bot) cmdQuick(cldbid, nick, state string, args []string) string {
	var id int64
	argIdx := 0
	if v, ok := atoiArg(args, 0); ok {
		id = v
		argIdx = 1
	} else {
		e, err := b.nextEvent()
		if err != nil {
			return i18n.T(b.lang(), "no_events")
		}
		id = e.ID
	}
	role, class, rest := parseRoleClass(args[argIdx:])
	return b.setRSVP(id, cldbid, nick, state, role, class,
		strings.Join(rest, " "))
}

// parseRoleClass zieht Rolle + Klasse aus den Args — beide optional,
// Position frei (!rsvp 7 ja heal priest = !rsvp 7 ja priest heal);
// der Rest wird zur Notiz.
func parseRoleClass(args []string) (role, class string, rest []string) {
	for _, a := range args {
		if role == "" {
			if r := parseRole([]string{a}); r != "" {
				role = r
				continue
			}
		}
		if class == "" {
			if c := cal.ParseClass(a); c != "" {
				class = c
				continue
			}
		}
		rest = append(rest, a)
	}
	return role, class, rest
}

// parseRole erkennt tank|heal|dps (+t|h|dd) als erstes Argument.
func parseRole(args []string) string {
	if len(args) == 0 {
		return ""
	}
	switch strings.ToLower(args[0]) {
	case "tank", "t":
		return "tank"
	case "heal", "healer", "h", "heiler":
		return "heal"
	case "dps", "dd":
		return "dps"
	}
	return ""
}

func (b *Bot) setRSVP(id int64, cldbid, nick, state, role, class,
	note string) string {
	e, err := b.st.GetEvent(id)
	if err != nil {
		return i18n.T(b.lang(), "event_not_found", id)
	}
	if b.st.IsBanned(cldbid, id) {
		return i18n.T(b.lang(), "rsvp_banned")
	}
	status := "confirmed"
	if state == "yes" {
		status = b.st.ResolveStatus(e)
	}
	// Deny ist sticky: abgelehnte User koennen sich nicht selbst
	// wieder freischalten — nur Planner (moderate) hebt das auf.
	if prev, _ := b.st.GetRSVP(id, cldbid); prev != nil &&
		prev.Status == "denied" {
		status = "denied"
	}
	if err := b.st.SetRSVP(&store.RSVP{
		EventID: id, Cldbid: cldbid, Name: nick, State: state,
		Role: role, Class: class, Status: status, Note: note,
		UpdatedTS: time.Now().Unix(),
	}); err != nil {
		return "db error"
	}
	// Nachruecken: freie Plaetze → aelteste Standby-User informieren
	for _, dbid := range b.st.PromoteStandby(e) {
		b.pmCldbid(dbid, i18n.T(b.lang(), "promoted", id, e.Title))
	}
	if b.OnChange != nil {
		go b.OnChange()
	}
	switch status {
	case "standby":
		return i18n.T(b.lang(), "rsvp_standby", id)
	case "pending":
		return i18n.T(b.lang(), "rsvp_pending", id)
	}
	return i18n.T(b.lang(), "rsvp_saved", id, state)
}

// PMUser = oeffentliche Variante fuer web.TokenRedeemer.
func (b *Bot) PMUser(cldbid, msg string) { b.pmCldbid(cldbid, msg) }

// pmCldbid schickt eine PM an eine cldbid, falls online.
func (b *Bot) pmCldbid(cldbid, msg string) {
	res := b.q.Exec((&query.Command{Name: "clientlist"}).F("-uid"))
	if !res.OK {
		return
	}
	for _, row := range res.Rows {
		if row["client_type"] == "1" {
			continue
		}
		if row["client_database_id"] == cldbid {
			b.q.SendPM(row["clid"], msg)
			return
		}
	}
}

// cmdKalender: Einmal-Token → Login-Link per PM.
func (b *Bot) cmdKalender(clid, cldbid, nick string,
	sgs []string) string {
	buf := make([]byte, 16)
	rand.Read(buf)
	token := fmt.Sprintf("%x", buf)
	cfg := b.cfg.Snapshot()
	b.tokMu.Lock()
	b.tokens[token] = loginToken{cldbid: cldbid, nick: nick, sgs: sgs,
		expires: time.Now().Add(
			time.Duration(cfg.Bot.TokenMin) * time.Minute)}
	b.tokMu.Unlock()
	link := token // Fallback: nacktes Token zum Eintippen
	if pub := cfg.Web.PublicURL; pub != "" {
		link = strings.TrimSuffix(pub, "/") +
			"/auth?t=" + token
	}
	b.q.SendPM(clid, i18n.T(b.lang(), "kalender_pm", link))
	return i18n.T(b.lang(), "kalender_sent")
}

func (b *Bot) cmdMe(cldbid, nick string) string {
	evs, _ := b.st.ListEvents(time.Now().Unix(), false)
	var sb strings.Builder
	for _, e := range evs {
		rsvps, _ := b.st.ListRSVPs(e.ID)
		for _, r := range rsvps {
			if r.Cldbid == cldbid {
				sb.WriteString("\n#" + strconv.FormatInt(e.ID, 10) + " " +
					e.Title + " → " + r.State)
			}
		}
	}
	if sb.Len() == 0 {
		return i18n.T(b.lang(), "no_events")
	}
	return sb.String()[1:]
}

func (b *Bot) cmdAdd(args []string, cldbid string) string {
	joined := strings.Join(args, " ")
	parts := strings.Split(joined, "|")
	if len(parts) < 3 {
		return i18n.T(b.lang(), "usage_add")
	}
	start, err := time.ParseInLocation("2006-01-02 15:04",
		strings.TrimSpace(parts[1]), time.Local)
	if err != nil {
		return i18n.T(b.lang(), "usage_add")
	}
	dur, err := strconv.Atoi(strings.TrimSpace(parts[2]))
	if err != nil || dur <= 0 {
		return i18n.T(b.lang(), "usage_add")
	}
	title := strings.TrimSpace(parts[0])
	if title == "" {
		return i18n.T(b.lang(), "usage_add")
	}
	e := &store.Event{
		Title:       title,
		StartTS:     start.Unix(),
		DurationMin: dur,
		CreatedBy:   cldbid, // Ersteller-Check (Web) laeuft ueber cldbid
		CreatedTS:   time.Now().Unix(),
		RemindMin:   b.cfg.Snapshot().Remind.DefaultMin,
	}
	if len(parts) > 3 {
		e.Description = strings.TrimSpace(parts[3])
	}
	// Optional: |<every>|<count> — Serie (7/14/28 Tage × 2..12 Termine)
	every, count := 0, 0
	if len(parts) > 4 {
		every, _ = strconv.Atoi(strings.TrimSpace(parts[4]))
	}
	if len(parts) > 5 {
		count, _ = strconv.Atoi(strings.TrimSpace(parts[5]))
	}
	if every != 7 && every != 14 && every != 28 {
		every, count = 0, 0
	} else {
		count = min(max(count, 2), 12)
	}
	id, err := b.st.CreateSeries(e, every, count)
	if err != nil {
		return "db error"
	}
	if b.OnChange != nil {
		go b.OnChange()
	}
	if every > 0 {
		return i18n.T(b.lang(), "added_series", id, e.Title, count)
	}
	return i18n.T(b.lang(), "added", id, e.Title)
}

// cmdPoll: !poll <Titel>|<JJJJ-MM-TT HH:MM>|<...> — mind. 2 Optionen,
// legt eine Termin-Umfrage an (Details/Voten im Web unter /polls).
func (b *Bot) cmdPoll(args []string, cldbid string) string {
	parts := strings.Split(strings.Join(args, " "), "|")
	if len(parts) < 3 {
		return i18n.T(b.lang(), "usage_poll")
	}
	title := strings.TrimSpace(parts[0])
	if title == "" {
		return i18n.T(b.lang(), "usage_poll")
	}
	var starts []int64
	for _, p := range parts[1:] {
		t, err := time.ParseInLocation("2006-01-02 15:04",
			strings.TrimSpace(p), time.Local)
		if err != nil {
			return i18n.T(b.lang(), "usage_poll")
		}
		starts = append(starts, t.Unix())
	}
	p := &store.Poll{Title: title, CreatedBy: cldbid,
		CreatedTS: time.Now().Unix()}
	if _, err := b.st.CreatePoll(p, starts); err != nil {
		return "db error"
	}
	return i18n.T(b.lang(), "poll_added", p.ID)
}

func (b *Bot) cmdCancel(args []string, cldbid string,
	sgs []string) string {
	id, ok := atoiArg(args, 0)
	if !ok {
		return i18n.T(b.lang(), "usage_cancel")
	}
	e, err := b.st.GetEvent(id)
	if err != nil {
		return i18n.T(b.lang(), "event_not_found", id)
	}
	// nur Admin oder Ersteller
	if !b.cfg.Snapshot().IsAdmin(cldbid, sgs) && e.CreatedBy != cldbid {
		return i18n.T(b.lang(), "admin_only")
	}
	e.State = "cancelled"
	if err := b.st.UpdateEvent(e); err != nil {
		return "db error"
	}
	if b.OnChange != nil {
		go b.OnChange()
	}
	return i18n.T(b.lang(), "cancelled", id)
}

func atoiArg(args []string, i int) (int64, bool) {
	if i >= len(args) {
		return 0, false
	}
	n, err := strconv.ParseInt(args[i], 10, 64)
	return n, err == nil
}

func countYes(st *store.Store, eventID int64) int {
	rsvps, _ := st.ListRSVPs(eventID)
	n := 0
	for _, r := range rsvps {
		// Konsistent zur Channel-Anzeige: pending/denied zaehlen nicht
		if r.State == "yes" && (r.Status == "confirmed" ||
			r.Status == "standby") {
			n++
		}
	}
	return n
}
