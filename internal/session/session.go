// Package session = Verbindungs-Supervisor: haelt die Query-Session
// am Leben (Reconnect mit Backoff + Re-Init: use, nickname,
// notifytextmessage) und ist die Stelle, ueber die Bot/Sync/Remind/Web
// Kommandos schicken — ein Abbruch tauscht nur den Client-Pointer.
package session

import (
	"context"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/lordaeron-priv/ts6-calbot/internal/config"
	"github.com/lordaeron-priv/ts6-calbot/internal/query"
)

// Session = stabile Query-Fassade ueber Reconnects hinweg.
type Session struct {
	cfg      *config.Runtime
	log      *slog.Logger
	cur      atomic.Pointer[query.Client]
	selfClid atomic.Value // string — eigener clid
	calCid   atomic.Value // string — Kalender-Channel-cid

	// NotifyFunc wird an jede (neu verbundene) Session gehaengt.
	NotifyFunc func(name string, props map[string]string)
	// ConnectedFunc feuert nach erfolgreichem (Re-)Connect+Init.
	ConnectedFunc func()
}

func New(cfg *config.Runtime, log *slog.Logger) *Session {
	return &Session{cfg: cfg, log: log}
}

// Run = Connect-Loop (blockierend; ctx bricht ab).
func (s *Session) Run(ctx context.Context) {
	backoff := 3 * time.Second
	for {
		if ctx.Err() != nil {
			if c := s.cur.Load(); c != nil {
				c.Close()
			}
			return
		}
		if err := s.connectOnce(); err != nil {
			s.log.Warn("connect fehlgeschlagen", "err", err,
				"retry", backoff)
			select {
			case <-time.After(backoff):
			case <-ctx.Done():
				return
			}
			if backoff < 60*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = 3 * time.Second
		// Warten bis die Session abbricht (DropFunc schliesst dropped)
		c := s.cur.Load()
		select {
		case <-c.Done():
		case <-ctx.Done():
			c.Close()
			return
		}
		s.cur.Store(nil)
		s.log.Warn("query-session abgebrochen — reconnect",
			"in", backoff)
	}
}

// connectOnce: eine komplette Session (SSH + use + nick + register).
func (s *Session) connectOnce() error {
	snap := s.cfg.Snapshot()
	qc := snap.Query
	cl := query.New(qc.Host, qc.Port, qc.User, qc.Password,
		qc.HostKeySHA256, qc.ThrottleMs, s.log)
	cl.NotifyFunc = s.NotifyFunc
	if err := cl.Connect(); err != nil {
		return err
	}
	// Bindung an den vServer
	if r := cl.Exec((&query.Command{Name: "use"}).P("sid",
		fmt.Sprint(qc.Sid))); !r.OK {
		cl.Close()
		return fmt.Errorf("use sid=%d: %s", qc.Sid, r.Message)
	}
	// Bot-Name setzen
	cl.Exec((&query.Command{Name: "clientupdate"}).
		P("client_nickname", snap.Bot.Name))
	// Eigenen clid merken (fuer clientmove + Selbst-Filter)
	if r := cl.Exec(&query.Command{Name: "whoami"}); r.OK &&
		len(r.Rows) > 0 {
		s.selfClid.Store(r.Rows[0]["client_id"])
	}
	// In den Kalender-Channel ziehen → sichtbar + Channel-Chat.
	// calCid vorher zuruecksetzen — sonst bleibt bei geloeschtem
	// Channel eine tote cid aus der vorigen Session stehen.
	s.calCid.Store("")
	if cid := s.findChannel(cl, snap.Calendar.ChannelName); cid != "" {
		s.calCid.Store(cid)
		if me, _ := s.selfClid.Load().(string); me != "" {
			if r := cl.Exec((&query.Command{Name: "clientmove"}).
				P("clid", me).P("cid", cid)); !r.OK {
				s.log.Warn("clientmove Kalender", "err", r.Message)
			}
		}
	}
	// PM- + Channel-Notifies abonnieren
	for _, ev := range []string{"textprivate", "textchannel"} {
		if r := cl.Exec((&query.Command{Name: "servernotifyregister"}).
			P("event", ev)); !r.OK {
			s.log.Warn("notifyregister", "event", ev, "err", r.Message)
		}
	}
	s.cur.Store(cl)
	s.log.Info("query-session steht", "host", qc.Host, "sid", qc.Sid)
	if s.ConnectedFunc != nil {
		go s.ConnectedFunc()
	}
	return nil
}

// Exec leitet an die aktuelle Session (oder Fehler wenn down).
func (s *Session) Exec(c *query.Command) query.Result {
	cl := s.cur.Load()
	if cl == nil {
		return query.Result{Code: -11, Message: query.ErrDropped.Error()}
	}
	return cl.Exec(c)
}

// IsOpen = Verbindung steht.
func (s *Session) IsOpen() bool {
	cl := s.cur.Load()
	return cl != nil && cl.IsOpen()
}

// SendPM = private Nachricht an clid.
func (s *Session) SendPM(clid, msg string) query.Result {
	return s.Exec((&query.Command{Name: "sendtextmessage"}).
		P("targetmode", "1").P("target", clid).P("msg", msg))
}

// SelfClid = eigener Client-ID (nach Connect).
func (s *Session) SelfClid() string {
	v, _ := s.selfClid.Load().(string)
	return v
}

// CalCid = cid des Kalender-Channels (nach Connect, "" wenn nicht da).
func (s *Session) CalCid() string {
	v, _ := s.calCid.Load().(string)
	return v
}

// SetCalCid aktualisiert die cid, wenn der Channel nachtraeglich
// angelegt wurde (syncui findet/legt ihn beim Render).
func (s *Session) SetCalCid(cid string) { s.calCid.Store(cid) }

// SendChannel sendet Text in einen Channel (targetmode=2).
func (s *Session) SendChannel(cid, msg string) query.Result {
	return s.Exec((&query.Command{Name: "sendtextmessage"}).
		P("targetmode", "2").P("target", cid).P("msg", msg))
}

// findChannel sucht cid per (unescaped) channel_name.
func (s *Session) findChannel(cl *query.Client, name string) string {
	if name == "" {
		return ""
	}
	r := cl.Exec(&query.Command{Name: "channellist"})
	if !r.OK {
		return ""
	}
	for _, row := range r.Rows {
		if row["channel_name"] == name {
			return row["cid"]
		}
	}
	return ""
}

// ClientDBID loest clid → cldbid + nickname + servergroups auf.
func (s *Session) ClientDBID(clid string) (cldbid, nick string, sgs []string) {
	r := s.Exec((&query.Command{Name: "clientinfo"}).P("clid", clid))
	if !r.OK || len(r.Rows) == 0 {
		return "", "", nil
	}
	row := r.Rows[0]
	return row["client_database_id"], row["client_nickname"],
		splitList(row["client_servergroups"])
}

func splitList(s string) []string {
	if s == "" {
		return nil
	}
	out := []string{}
	for _, p := range splitComma(s) {
		out = append(out, p)
	}
	return out
}

func splitComma(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == ',' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}
