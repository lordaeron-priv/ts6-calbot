// Package syncui spiegelt den Kalenderstand in die sichtbaren
// TS6-Flaechen: Anzeige-Channel (Beschreibung mit BB-Markup),
// Host-Banner-URL, Temp-Channels zum Termin.
package syncui

import (
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/lordaeron-priv/ts6-calbot/internal/config"
	"github.com/lordaeron-priv/ts6-calbot/internal/query"
	"github.com/lordaeron-priv/ts6-calbot/internal/store"
)

// Execer = minimale Query-Fassade (session.Session erfuellt sie).
type Execer interface {
	Exec(*query.Command) query.Result
}

// Sync haelt den Kalender-Channel + Temp-Raeume aktuell.
type Sync struct {
	mu  sync.Mutex // serialisiert die Query-Kommandos eines Renderlaufs
	cfg *config.Runtime
	st  *store.Store
	q   Execer
	log *slog.Logger

	trigMu       sync.Mutex
	renderActive bool
	renderAgain  bool
}

func New(cfg *config.Runtime, st *store.Store, q Execer,
	log *slog.Logger) *Sync {
	return &Sync{cfg: cfg, st: st, q: q, log: log}
}

// RequestRender merkt einen Render-Aenderungsimpuls an und startet
// hoechstens einen Hintergrundlauf. Weitere Impulse waehrend eines
// Laufs werden auf genau einen Nachlauf zusammengefasst.
func (s *Sync) RequestRender() {
	s.trigMu.Lock()
	if s.renderActive {
		s.renderAgain = true
		s.trigMu.Unlock()
		return
	}
	s.renderActive = true
	s.trigMu.Unlock()
	go s.renderLoop()
}

func (s *Sync) renderLoop() {
	for {
		s.RenderChannel()
		s.trigMu.Lock()
		if !s.renderAgain {
			s.renderActive = false
			s.trigMu.Unlock()
			return
		}
		s.renderAgain = false
		s.trigMu.Unlock()
	}
}

// queryOpen nutzt die Readiness der Session, wenn sie eine anbietet.
// Schlanke Test-Fakes ohne IsOpen gelten als immer bereit.
func (s *Sync) queryOpen() bool {
	if q, ok := s.q.(interface{ IsOpen() bool }); ok {
		return q.IsOpen()
	}
	return true
}

// RenderChannel schreibt die Eventliste in die Beschreibung des
// Kalender-Channels (BB-Markup wird vom Client gerendert).
func (s *Sync) RenderChannel() {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Ohne stehende Query-Session ist ein Render unmoeglich. Der Impuls
	// muss hier nicht aufgestaut werden: der naechste Connect feuert
	// ueber ConnectedFunc erneut, danach folgen normale OnChange-Impulse.
	if !s.queryOpen() {
		return
	}
	cfg := s.cfg.Snapshot()
	name := cfg.Calendar.ChannelName
	if name == "" {
		return
	}
	cid := s.findChannelCid(name)
	if cid == 0 {
		// Channel einmalig anlegen (permanent, top-level)
		r := s.q.Exec((&query.Command{Name: "channelcreate"}).
			P("channel_name", name).
			P("channel_flag_permanent", "1"))
		if !r.OK {
			s.log.Warn("channelcreate fehlgeschlagen", "err", r.Message)
			return
		}
		cid = s.findChannelCid(name)
		if cid == 0 {
			return
		}
		s.log.Info("Kalender-Channel angelegt", "cid", cid)
	}
	// Session ueber die cid informieren (wenn sie kanalantworten
	// kann — wurde der Channel erst jetzt angelegt, war sie "").
	if setter, ok := s.q.(interface{ SetCalCid(string) }); ok {
		setter.SetCalCid(fmt.Sprint(cid))
	}
	desc := s.buildDescription(cfg)
	topic := s.nextLine()
	info := s.q.Exec((&query.Command{Name: "channelinfo"}).
		P("cid", fmt.Sprint(cid)))
	hasInfo := info.OK && len(info.Rows) > 0
	curDesc, curTopic := "", ""
	if hasInfo {
		curDesc = info.Rows[0]["channel_description"]
		curTopic = info.Rows[0]["channel_topic"]
	}
	// Beschreibung/Topic nur setzen wenn geaendert — jeder channeledit
	// erzeugt sonst eine sichtbare Client-Meldung. Beide Felder gehen in
	// ein Kommando, damit ein Render hoechstens eine Edit-Meldung ausloest.
	if hasInfo && curDesc == desc && curTopic == topic {
		return
	}
	cmd := (&query.Command{Name: "channeledit"}).
		P("cid", fmt.Sprint(cid))
	if !hasInfo || curDesc != desc {
		cmd.P("channel_description", desc)
	}
	if !hasInfo || curTopic != topic {
		cmd.P("channel_topic", topic)
	}
	if r := s.q.Exec(cmd); !r.OK {
		s.log.Warn("channeledit fehlgeschlagen", "err", r.Message)
	}
}

// findChannelCid sucht die cid per Namen (exakter Match).
func (s *Sync) findChannelCid(name string) int64 {
	r := s.q.Exec(&query.Command{Name: "channellist"})
	if !r.OK {
		return 0
	}
	for _, row := range r.Rows {
		if row["channel_name"] == name {
			var id int64
			fmt.Sscan(row["cid"], &id)
			return id
		}
	}
	return 0
}

// buildDescription rendert die BB-formatierte Eventliste.
func (s *Sync) buildDescription(cfg config.Config) string {
	evs, err := s.st.ListEvents(time.Now().Unix(), false)
	var sb strings.Builder
	sb.WriteString("[b]" + cfg.Calendar.ChannelDesc + "[/b]\n")
	if cfg.Web.PublicURL != "" {
		sb.WriteString("[url=" + cfg.Web.PublicURL + "]" +
			cfg.Web.PublicURL + "[/url]\n\n")
	}
	if err != nil || len(evs) == 0 {
		sb.WriteString("[i]Keine kommenden Events.[/i]")
		return sb.String()
	}
	for _, e := range evs {
		rsvps, _ := s.st.ListRSVPs(e.ID)
		var yes, maybe, no, sb2 int
		for _, r := range rsvps {
			switch {
			case r.State == "yes" && r.Status == "confirmed":
				yes++
			case r.State == "yes" && r.Status == "standby":
				sb2++
			case r.State == "maybe":
				maybe++
			case r.State == "no":
				no++
			}
		}
		line := fmt.Sprintf("[b]#%d %s[/b]  —  %s (%d min)   ✅ %d",
			e.ID, bbEscape(e.Title),
			time.Unix(e.StartTS, 0).Format("02.01. 15:04"),
			e.DurationMin, yes)
		if e.MaxAttendees > 0 {
			line += fmt.Sprintf("/%d", e.MaxAttendees)
		}
		if sb2 > 0 {
			line += fmt.Sprintf("  ⏳ %d", sb2)
		}
		sb.WriteString(line + fmt.Sprintf("  ❔ %d  ❌ %d\n", maybe, no))
	}
	return sb.String()
}

// nextLine = kompakte Topic-Zeile (naechstes Event oder leer).
func (s *Sync) nextLine() string {
	evs, err := s.st.ListEvents(time.Now().Unix(), false)
	if err != nil || len(evs) == 0 {
		return "—"
	}
	e := evs[0]
	return fmt.Sprintf("Naechstes Event: %s — %s",
		time.Unix(e.StartTS, 0).Format("02.01. 15:04"), e.Title)
}

// CreateTempChannel legt den Event-Raum an (vom Scheduler gerufen).
// Topic + Beschreibung tragen die Event-Infos (Start, Dauer, RSVP-Stand).
func (s *Sync) CreateTempChannel(e *store.Event) (int64, error) {
	cfg := s.cfg.Snapshot()
	name := e.ChannelName
	if name == "" {
		name = "🗓 " + e.Title
	}
	var desc strings.Builder
	desc.WriteString(fmt.Sprintf("[b]%s[/b]\n%s — %d min",
		bbEscape(e.Title),
		time.Unix(e.StartTS, 0).Format("02.01. 15:04"), e.DurationMin))
	if e.Description != "" {
		desc.WriteString("\n\n" + bbEscape(e.Description))
	}
	if cfg.Web.PublicURL != "" {
		desc.WriteString("\n\n[url=" + cfg.Web.PublicURL + "]" +
			cfg.Web.PublicURL + "[/url]")
	}
	r := s.q.Exec((&query.Command{Name: "channelcreate"}).
		P("channel_name", name).
		P("channel_flag_semi_permanent", "1").
		P("channel_topic", fmt.Sprintf("Event #%d — %s",
			e.ID, time.Unix(e.StartTS, 0).Format("15:04"))).
		P("channel_description", desc.String()))
	if !r.OK {
		return 0, fmt.Errorf("channelcreate: %s", r.Message)
	}
	cid := s.findChannelCid(name)
	return cid, nil
}

// DeleteTempChannel entfernt den Raum (force=1 inkl. Clients→raus).
func (s *Sync) DeleteTempChannel(cid int64) {
	s.q.Exec((&query.Command{Name: "channeldelete"}).
		P("cid", fmt.Sprint(cid)).
		P("force", "1"))
}

// eicon = Event-Icon vor Typ-Fallback (gleiche Regel wie web).
func eicon(e store.Event) string {
	if e.Icon != "" {
		return e.Icon
	}
	switch e.Type {
	case "dungeon":
		return "🕳"
	case "pvp":
		return "⚔"
	case "social":
		return "🍺"
	case "meeting":
		return "📋"
	}
	return "🛡"
}

// bbEscape — BB-Markup sicher (eckige Klammern neutralisieren).
func bbEscape(s string) string {
	return strings.NewReplacer("[", "(", "]", ")").Replace(s)
}
