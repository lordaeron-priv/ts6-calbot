// Package web = eingebettete Browser-UI (GroupCalendar-Design).
//
// Rechtemodell (3 Stufen):
//   - Gast (nur Lesen)
//   - verifizierter User (!kalender-Token-Login): RSVP + Rolle waehlen
//   - Planner/Admin (sgs/admin_token): Events, Templates, Approval, Bans
package web

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lordaeron-priv/ts6-calbot/internal/cal"
	"github.com/lordaeron-priv/ts6-calbot/internal/config"
	"github.com/lordaeron-priv/ts6-calbot/internal/i18n"
	"github.com/lordaeron-priv/ts6-calbot/internal/licwatch"
	"github.com/lordaeron-priv/ts6-calbot/internal/softres"
	"github.com/lordaeron-priv/ts6-calbot/internal/store"
)

//go:embed templates static
var content embed.FS

// TokenRedeemer = Fassade zum Bot (Einmal-Tokens aus !kalender +
// PM-Versand an cldbids fuer Standby-Nachrueck-Infos).
type TokenRedeemer interface {
	RedeemToken(token string) (cldbid, nick string, sgs []string, ok bool)
	PMUser(cldbid, msg string)
}

type session struct {
	cldbid, nick string
	sgs          []string
	admin        bool
	expires      time.Time
}

// EventTypes = waehlbare Icons (GC-Vorbild).
var EventTypes = []string{"raid", "dungeon", "pvp", "social", "meeting"}

// Roles = waehlbare Rollen beim RSVP.
var Roles = []string{"tank", "heal", "dps"}

// Server = HTTP-UI.
type Server struct {
	cfg  *config.Runtime
	yaml config.Config // yaml-Snapshot (vor DB-Overlay)
	st   *store.Store
	bot  TokenRedeemer
	log  *slog.Logger
	tpl  *template.Template

	mu         sync.Mutex
	settingsMu sync.Mutex // serialisiert Admin-Overlay-Aenderungen
	sessions   map[string]session
	flashes    map[string]string // session-cookie → einmalige Anzeige
	OnChange   func()            // Sync-Trigger

	sr       *softres.Client
	srMu     sync.Mutex
	srInst   []softres.Instance // Instanz-Katalog (1h-Cache)
	srInstAt time.Time
	srCount  map[string]srCnt // softres-id → Reserve-Stand (60s-Cache)

	// LicStatus — optional status source for the license/upstream
	// watchdog shown on /admin (wired by main when licwatch runs).
	LicStatus func() *licwatch.Status
}

type srCnt struct {
	n  int
	at time.Time
}

func New(cfg *config.Runtime, st *store.Store, bot TokenRedeemer,
	log *slog.Logger) (*Server, error) {
	tpl, err := template.New("").Funcs(template.FuncMap{
		"typeImg": typeImg,
		"roleImg": roleImg,
		"iconImg": iconImg,
	}).ParseFS(content, "templates/*.html")
	if err != nil {
		return nil, fmt.Errorf("templates: %w", err)
	}
	s := &Server{cfg: cfg, yaml: cfg.Snapshot(), st: st, bot: bot, log: log, tpl: tpl,
		sessions: map[string]session{},
		flashes:  map[string]string{}, sr: softres.New(),
		srCount: map[string]srCnt{}}
	// DB-Overlay ueber config.yaml anwenden
	if ov, err := st.AllSettings(); err != nil {
		log.Error("settings overlay", "err", err)
	} else {
		keys := make([]string, 0, len(ov))
		for k := range ov {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		updates := make([]config.SettingUpdate, 0, len(keys))
		for _, k := range keys {
			updates = append(updates,
				config.SettingUpdate{Key: k, Value: ov[k]})
		}
		cfg.ApplySettings(updates)
	}
	return s, nil
}

// iconOf = Icon-Dateiname je Event-Typ (WoW-Icons, GC-Vorbild).
func iconOf(t string) string {
	switch t {
	case "dungeon":
		return "spell_arcane_portalshattrath"
	case "pvp":
		return "ability_warrior_offensivestance"
	case "social":
		return "inv_drink_05"
	case "meeting":
		return "inv_misc_note_01"
	default:
		return "inv_misc_head_dragon_01"
	}
}

// roleIconFile = Icon-Dateiname je RSVP-Rolle.
func roleIconFile(r string) string {
	switch r {
	case "tank":
		return "ability_warrior_defensivestance"
	case "heal":
		return "spell_holy_flashheal"
	case "dps":
		return "ability_rogue_eviscerate"
	}
	return ""
}

// iconNameRe = erlaubte Icon-Namen (Freitext-Feld → strikt whitelisten,
// sonst waere /static/icons/../../etc/passwd moeglich).
var iconNameRe = regexp.MustCompile(`^[a-z0-9_]+$`)

// iconExists: im Embed FS ODER als Nutzer-Datei in <DataDir>/icons/.
func iconExists(name string) bool {
	if f, err := content.Open("static/icons/" + name + ".jpg"); err == nil {
		f.Close()
		return true
	}
	_, err := os.Stat(filepath.Join(config.IconsDir(), name+".jpg"))
	return err == nil
}

// iconPath = URL-Pfad eines Custom-Icons ("" wenn nicht vorhanden).
func iconPath(name string) string {
	if iconNameRe.MatchString(name) && iconExists(name) {
		return "/static/icons/" + name + ".jpg"
	}
	return ""
}

// eicon = Icon-URL: Event-Icon (Freitext) schlaegt Typ-Fallback.
func eicon(e store.Event) string {
	if p := iconPath(e.Icon); p != "" {
		return p
	}
	return "/static/icons/" + iconOf(e.Type) + ".jpg"
}

// ic = <img>-Tag fuer ein Icon (Dekoration, alt leer — Label folgt).
func ic(src string) template.HTML {
	if src == "" {
		return ""
	}
	return template.HTML(`<img class="ic" src="` + src + `" alt="">`)
}

// typeImg/roleImg/iconImg = Template-Funktionen fuer Icon-Bilder.
func typeImg(t string) template.HTML {
	return ic("/static/icons/" + iconOf(t) + ".jpg")
}

func roleImg(r string) template.HTML {
	if f := roleIconFile(r); f != "" {
		return ic("/static/icons/" + f + ".jpg")
	}
	return ""
}

func iconImg(name string) template.HTML { return ic(iconPath(name)) }

// Run startet den HTTP-Server (blockierend — via go).
func (s *Server) Run() error {
	mux := http.NewServeMux()
	mux.Handle("GET /static/", http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			// Theme-Wechsel ohne Cache-Aerger: immer revalidieren
			w.Header().Set("Cache-Control", "no-cache")
			http.FileServerFS(content).ServeHTTP(w, r)
		}))
	// Icons: eingebettet ODER vom Dateisystem (Nutzer koennen eigene
	// Icons in data/icons/ ablegen — kein Rebuild). Disk-Themes:
	// /static/themes/<name>/<file> aus data/themes/ (admin-installiert).
	mux.HandleFunc("GET /static/icons/", s.serveIcon)
	mux.HandleFunc("GET /static/themes/", s.serveThemeFile)
	mux.HandleFunc("GET /{$}", s.month)
	mux.HandleFunc("GET /day", s.day)
	mux.HandleFunc("GET /stats", s.stats)
	mux.HandleFunc("GET /e/{id}", s.detail)
	mux.HandleFunc("GET /e/{id}/ics", s.icsEvent)
	mux.HandleFunc("GET /cal.ics", s.icsFeed)
	mux.HandleFunc("POST /e/{id}/rsvp", s.rsvp)
	mux.HandleFunc("POST /e/{id}/moderate", s.gated(s.moderate))
	mux.HandleFunc("GET /auth", s.auth)
	mux.HandleFunc("GET /new", s.gated(s.newForm))
	mux.HandleFunc("POST /new", s.gated(s.create))
	mux.HandleFunc("POST /e/{id}/edit", s.gated(s.edit))
	mux.HandleFunc("POST /e/{id}/delete", s.gated(s.del))
	mux.HandleFunc("POST /e/{id}/uncancel", s.gated(s.uncancel))
	mux.HandleFunc("GET /admin", s.adminOnly(s.adminPage))
	mux.HandleFunc("POST /admin", s.adminOnly(s.adminSave))
	mux.HandleFunc("POST /admin/token", s.adminOnly(s.adminToken))
	mux.HandleFunc("POST /admin/themes", s.adminOnly(s.themeUpload))
	mux.HandleFunc("POST /admin/themes/{name}/delete",
		s.adminOnly(s.themeDelete))
	mux.HandleFunc("GET /templates", s.gated(s.templates))
	mux.HandleFunc("POST /templates", s.gated(s.templateSave))
	mux.HandleFunc("POST /templates/{id}/delete", s.gated(s.templateDel))
	mux.HandleFunc("GET /polls", s.polls)
	mux.HandleFunc("POST /polls/new", s.gated(s.pollCreate))
	mux.HandleFunc("POST /polls/{id}/vote", s.pollVote)
	mux.HandleFunc("POST /polls/{id}/close", s.gated(s.pollClose))
	mux.HandleFunc("GET /bans", s.gated(s.bans))
	mux.HandleFunc("POST /bans", s.gated(s.banSave))
	mux.HandleFunc("POST /bans/{cldbid}/{event}/delete", s.gated(s.banDel))
	mux.HandleFunc("GET /theme", s.setTheme)
	mux.HandleFunc("GET /lang", s.setLang)
	mux.HandleFunc("GET /login", s.loginForm)
	mux.HandleFunc("POST /login", s.login)
	mux.HandleFunc("POST /logout", s.logout)
	listen := s.cfg.Snapshot().Web.Listen
	s.log.Info("web-ui", "listen", listen)
	return http.ListenAndServe(listen, mux)
}

// serveIcon = Icons aus dem Embed FS; fehlt die Datei dort, kommt sie
// aus internal/web/static/icons/ auf der Platte (Nutzer-Addons ohne
// Rebuild). Nur [a-z0-9_].jpg — keine Pfad-Bestandteile moeglich.
func (s *Server) serveIcon(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/static/icons/")
	base, ok := strings.CutSuffix(name, ".jpg")
	if !ok || !iconNameRe.MatchString(base) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	if f, err := content.Open("static/icons/" + name); err == nil {
		f.Close()
		http.ServeFileFS(w, r, content, "static/icons/"+name)
		return
	}
	p := filepath.Join(config.IconsDir(), name)
	if _, err := os.Stat(p); err != nil {
		http.NotFound(w, r)
		return
	}
	http.ServeFile(w, r, p)
}

// serveThemeFile = Dateien nachinstallierter Themes aus
// data/themes/<name>/<file>. Name + Datei sind strikt gewhitelistet
// (flache Namen, keine Pfad-Bestandteile — kein Traversal moeglich).
func (s *Server) serveThemeFile(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/static/themes/")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 || !config.ValidThemeName(parts[0]) ||
		!config.ValidThemeFile(parts[1]) {
		http.NotFound(w, r)
		return
	}
	p := filepath.Join(config.ThemesDir(), parts[0], parts[1])
	if _, err := os.Stat(p); err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, p)
}

// setTheme = pro-User-Theme-Wahl (?t=fel → Cookie rc_theme, 1 Jahr).
// t=default loescht den Cookie (zurueck zum config-Theme).
func (s *Server) setTheme(w http.ResponseWriter, r *http.Request) {
	t := r.URL.Query().Get("t")
	c := &http.Cookie{Name: "rc_theme", Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode}
	switch {
	case t == "default":
		c.MaxAge = -1 // loeschen
	case config.ValidTheme(t):
		c.Value, c.MaxAge = t, 365*24*3600
	default:
		// ungueltig → nichts setzen
	}
	if t == "default" || c.Value != "" {
		http.SetCookie(w, c)
	}
	// Zurueck auf die Herkunftsseite — aber nur der Pfad (kein
	// Origin): Referer-Redirects duerfen nicht off-site gehen
	back := "/"
	if ref := r.Referer(); ref != "" {
		if u, err := url.Parse(ref); err == nil && u.RequestURI() != "" {
			back = u.RequestURI()
		}
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// setLang = pro-User-Sprachwahl (?l=de|en → Cookie rc_lang, 1 Jahr).
// l=default loescht den Cookie (zurueck zu bot.lang).
func (s *Server) setLang(w http.ResponseWriter, r *http.Request) {
	l := r.URL.Query().Get("l")
	c := &http.Cookie{Name: "rc_lang", Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode}
	switch {
	case l == "default":
		c.MaxAge = -1
	case l == "de" || l == "en":
		c.Value, c.MaxAge = l, 365*24*3600
	}
	if l == "default" || c.Value != "" {
		http.SetCookie(w, c)
	}
	back := "/"
	if ref := r.Referer(); ref != "" {
		if u, err := url.Parse(ref); err == nil && u.RequestURI() != "" {
			back = u.RequestURI()
		}
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// langOf = UI-Sprache: rc_lang-Cookie schlaegt bot.lang.
func (s *Server) langOf(r *http.Request) string {
	if c, err := r.Cookie("rc_lang"); err == nil &&
		(c.Value == "de" || c.Value == "en") {
		return c.Value
	}
	return s.cfg.Snapshot().Bot.Lang
}

// tr = UI-Text in der Sprache des Requests.
func (s *Server) tr(r *http.Request, key string, args ...interface{}) string {
	return i18n.T(s.langOf(r), key, args...)
}

// err = lokalisierter HTTP-Fehlertext.
func (s *Server) err(w http.ResponseWriter, r *http.Request,
	key string, code int) {
	http.Error(w, s.tr(r, key), code)
}

// render = Template ausfuehren + Fehler loggen (sonst entstehen
// stille Halb-Renders wie beim Tr-Funktionsfeld-Bug).
func (s *Server) render(w http.ResponseWriter, name string, m any) {
	if err := s.tpl.ExecuteTemplate(w, name, m); err != nil {
		s.log.Error("render", "tpl", name, "err", err)
	}
}

// ---------- Sessions ----------

func (s *Server) getSession(r *http.Request) (session, bool) {
	c, err := r.Cookie("rc_session")
	if err != nil {
		return session{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	se, ok := s.sessions[c.Value]
	if !ok {
		return session{}, false
	}
	if time.Now().After(se.expires) {
		delete(s.sessions, c.Value) // expired → ausraeumen
		return session{}, false
	}
	return se, true
}

func (s *Server) newSession(w http.ResponseWriter, se session) {
	b := make([]byte, 16)
	rand.Read(b)
	sid := hex.EncodeToString(b)
	se.expires = time.Now().Add(12 * time.Hour)
	s.mu.Lock()
	s.sessions[sid] = se
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{
		Name: "rc_session", Value: sid, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Expires: se.expires,
	})
}

// canPlan = Session darf Events anlegen/verwalten.
// Global gebannte User duerfen auch nicht planen.
func (s *Server) canPlan(se session) bool {
	if se.admin {
		return true
	}
	if s.st.IsBanned(se.cldbid, 0) {
		return false
	}
	return s.cfg.IsPlanner(se.cldbid, se.sgs)
}

// gated = eingeloggt + Planer-Recht nötig.
func (s *Server) gated(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		se, ok := s.getSession(r)
		if !ok {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		if !s.canPlan(se) {
			s.err(w, r, "err.noplan", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

// adminOnly = nur Admin-Token-Sessions (nicht Planner!).
func (s *Server) adminOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		se, ok := s.getSession(r)
		if !ok {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		if !se.admin {
			s.err(w, r, "err.noplan", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

// ---------- Auth ----------

// auth = Einmal-Token-Login aus !kalender (/auth?t=...).
func (s *Server) auth(w http.ResponseWriter, r *http.Request) {
	t := r.URL.Query().Get("t")
	cldbid, nick, sgs, ok := s.bot.RedeemToken(t)
	if !ok {
		s.err(w, r, "err.token", http.StatusForbidden)
		return
	}
	s.newSession(w, session{cldbid: cldbid, nick: nick, sgs: sgs})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) loginForm(w http.ResponseWriter, r *http.Request) {
	s.render(w, "login.html", s.baseVM(r))
}

// login = Admin-Token (Vollzugriff) oder nick+Einmal-Token.
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if tok := strings.TrimSpace(r.FormValue("token")); tok != "" {
		if adm := s.cfg.Snapshot().Web.AdminToken; adm != "" && tok == adm {
			s.newSession(w, session{admin: true, nick: "Admin"})
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		nick := strings.TrimSpace(r.FormValue("nick"))
		if cldbid, n, sgs, ok := s.bot.RedeemToken(tok); ok &&
			strings.EqualFold(n, nick) {
			s.newSession(w, session{cldbid: cldbid, nick: n, sgs: sgs})
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		s.err(w, r, "err.loginfail", http.StatusForbidden)
		return
	}
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie("rc_session"); err == nil {
		s.mu.Lock()
		delete(s.sessions, c.Value)
		s.mu.Unlock()
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// ---------- RSVP (eingeloggte User) ----------

func (s *Server) rsvp(w http.ResponseWriter, r *http.Request) {
	se, ok := s.getSession(r)
	if !ok || se.cldbid == "" {
		s.err(w, r, "err.login", http.StatusForbidden)
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	e, err := s.st.GetEvent(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if e.State != "open" {
		s.err(w, r, "err.cancelled", http.StatusForbidden)
		return
	}
	state := r.FormValue("state")
	if state != "yes" && state != "no" && state != "maybe" {
		s.err(w, r, "err.badstate", http.StatusBadRequest)
		return
	}
	if s.st.IsBanned(se.cldbid, id) {
		s.err(w, r, "err.banned", http.StatusForbidden)
		return
	}
	role := r.FormValue("role")
	validRole := role == ""
	for _, rl := range Roles {
		if rl == role {
			validRole = true
		}
	}
	if !validRole {
		role = ""
	}
	class := r.FormValue("class")
	if !cal.ValidClass(class) {
		class = ""
	}
	rv := &store.RSVP{
		EventID: id, Cldbid: se.cldbid, Name: se.nick, State: state,
		Role: role, Class: class,
		Note:      strings.TrimSpace(r.FormValue("note")),
		UpdatedTS: time.Now().Unix(),
	}
	if state == "yes" {
		rv.Status = s.st.ResolveStatus(e)
	} else {
		rv.Status = "confirmed"
	}
	// Deny ist sticky (nur Planner via moderate hebt auf).
	if prev, _ := s.st.GetRSVP(id, se.cldbid); prev != nil &&
		prev.Status == "denied" {
		rv.Status = "denied"
	}
	if err := s.st.SetRSVP(rv); err != nil {
		s.err(w, r, "err.db", http.StatusInternalServerError)
		return
	}
	s.notifyPromoted(s.st.PromoteStandby(e), e)
	s.changed()
	http.Redirect(w, r, "/e/"+r.PathValue("id"), http.StatusSeeOther)
}

// notifyPromoted informiert nachgerueckte Standby-User per PM
// (selber i18n-Text wie der Bot-Pfad).
func (s *Server) notifyPromoted(ids []string, e *store.Event) {
	lang := s.cfg.Snapshot().Bot.Lang
	for _, dbid := range ids {
		s.bot.PMUser(dbid, i18n.T(lang, "promoted", e.ID, e.Title))
	}
}

// moderate = Planner-Aktionen auf RSVPs: approve/deny/kick.
func (s *Server) moderate(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	e, err := s.st.GetEvent(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	cldbid := r.FormValue("cldbid")
	switch r.FormValue("op") {
	case "approve":
		// Limit-Check direkt (ResolveStatus wuerde bei approve-
		// Events immer "pending" liefern — tote Logik)
		status := "confirmed"
		if e.MaxAttendees > 0 &&
			s.st.ConfirmedCount(id) >= e.MaxAttendees {
			status = "standby"
		}
		s.st.SetRSVPStatus(id, cldbid, status)
	case "deny":
		s.st.SetRSVPStatus(id, cldbid, "denied")
	case "kick":
		s.st.SetRSVPStatus(id, cldbid, "denied")
	}
	s.notifyPromoted(s.st.PromoteStandby(e), e)
	s.changed()
	http.Redirect(w, r, "/e/"+r.PathValue("id"), http.StatusSeeOther)
}

// ---------- ViewModels ----------

type vm struct {
	LoggedIn  bool
	CanPlan   bool
	IsAdmin   bool // admin_token-Session (Admin-Center-Zugang)
	CanEdit   bool
	Nick      string
	PublicURL string
	ThemeCSS  string
	ThemeCSS2 string // Extra-Stylesheet eines Disk-Themes ("" = keins)
	Theme     string
	Banner    string
	Logo      string
	Themes    []string
	ThemeSelf bool // Theme kommt aus dem rc_theme-Cookie (nicht config)
	Lang      string
	LangSelf  bool // Sprache kommt aus dem rc_lang-Cookie (nicht bot.lang)
	Types     []string
	Roles     []string
	Classes   []string
	Templates []store.Template
	TplGroups []tplGroup // Vorlagen nach Typ gruppiert (Instanz-Select)
}

type tplGroup struct {
	Type  string
	Items []store.Template
}

// Tr = UI-Text in der Sprache der View (Methode — func-Felder lassen
// sich in Templates nicht mit Argumenten aufrufen).
func (v vm) Tr(key string, args ...interface{}) string {
	return i18n.T(v.Lang, key, args...)
}

func (s *Server) baseVM(r *http.Request) vm {
	se, ok := s.getSession(r)
	tpls, _ := s.st.ListTemplates()
	cfg := s.cfg.Snapshot()
	// Theme: rc_theme-Cookie (Spieler-Wahl) schlaegt config-Default
	theme, self := cfg.Web.Theme, false
	if c, err := r.Cookie("rc_theme"); err == nil &&
		config.ValidTheme(c.Value) {
		theme, self = c.Value, c.Value != cfg.Web.Theme
	}
	banner, logo := cfg.ThemeLook(theme)
	lang := s.langOf(r)
	return vm{LoggedIn: ok, Nick: se.nick,
		CanPlan: ok && s.canPlan(se), IsAdmin: ok && se.admin,
		PublicURL: cfg.Web.PublicURL,
		ThemeCSS:  cfg.Web.ThemeCSS,
		ThemeCSS2: config.ThemeCSSURL(theme),
		Theme:     theme, Banner: banner, Logo: logo,
		Themes: config.ThemeNames(), ThemeSelf: self,
		Lang: lang, LangSelf: lang != cfg.Bot.Lang,
		Types: EventTypes, Roles: Roles, Classes: cal.Classes,
		Templates: tpls, TplGroups: groupTemplates(tpls, lang)}
}

// groupTemplates = Vorlagen in EventTypes-Reihenfolge gruppiert
// (fuer das Instanz-Select im /new-Formular). Bei lang=de wird der
// deutsche Name als Anzeigename substituiert (data-name → Titel).
func groupTemplates(tpls []store.Template, lang string) []tplGroup {
	byType := map[string][]store.Template{}
	for _, t := range tpls {
		if lang == "de" && t.NameDe != "" {
			t.Name = t.NameDe
		}
		byType[t.Type] = append(byType[t.Type], t)
	}
	var out []tplGroup
	for _, typ := range EventTypes {
		if len(byType[typ]) > 0 {
			out = append(out, tplGroup{Type: typ, Items: byType[typ]})
		}
	}
	return out
}

type eventVM struct {
	store.Event
	Icon                             string
	StartStr                         string
	StartZone                        string
	StartLocal                       string
	RSVPs                            []store.RSVP
	Yes, Maybe, No, Pending, Standby int
	MyState                          string
	MyRole                           string
	MyClass                          string
	SeriesNum                        int // 1-basierter Laufindex (0 = kein Serien-Event)
	Confirmed                        []store.RSVP
	StandbyL                         []store.RSVP
	PendingL                         []store.RSVP
	MaybeL                           []store.RSVP
	NoL                              []store.RSVP
}

func (s *Server) toVM(e store.Event, se session) eventVM {
	rsvps, _ := s.st.ListRSVPs(e.ID)
	v := eventVM{Event: e, Icon: eicon(e), RSVPs: rsvps,
		StartStr:   time.Unix(e.StartTS, 0).Format("02.01.2006 15:04"),
		StartZone:  time.Unix(e.StartTS, 0).Format("MST"),
		StartLocal: time.Unix(e.StartTS, 0).Format("2006-01-02T15:04")}
	if e.SeriesID > 0 {
		v.SeriesNum = e.SeriesIdx + 1
	}
	for _, r := range rsvps {
		if r.Cldbid == se.cldbid {
			v.MyState, v.MyRole, v.MyClass = r.State, r.Role, r.Class
		}
		switch {
		case r.State == "yes" && r.Status == "confirmed":
			v.Yes++
			v.Confirmed = append(v.Confirmed, r)
		case r.State == "yes" && r.Status == "standby":
			v.Standby++
			v.StandbyL = append(v.StandbyL, r)
		case r.Status == "pending":
			v.Pending++
			v.PendingL = append(v.PendingL, r)
		case r.State == "maybe":
			v.Maybe++
			v.MaybeL = append(v.MaybeL, r)
		case r.State == "no":
			v.No++
			v.NoL = append(v.NoL, r)
		}
	}
	return v
}

// ---------- Monatsgitter ----------

type monthVM struct {
	vm
	Title        string
	PrevY, PrevM int
	NextY, NextM int
	Weeks        [][]dayCell
	Weekdays     []string
}

type dayCell struct {
	Day    int    // 0 = Fuellzelle ausserhalb des Monats
	Date   string // YYYY-MM-DD
	Today  bool
	Events []cellEvent
}

type cellEvent struct {
	ID     int64
	Icon   string
	Title  string
	Time   string
	TS     int64 // Unix — <time data-ts> (Browser-Zone)
	Series bool
}

func (s *Server) month(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	year, mon := now.Year(), int(now.Month())
	if y, err := strconv.Atoi(r.URL.Query().Get("y")); err == nil &&
		y >= 1970 && y <= 2100 {
		year = y
	}
	if m, err := strconv.Atoi(r.URL.Query().Get("m")); err == nil &&
		m >= 1 && m <= 12 {
		mon = m
	}
	first := time.Date(year, time.Month(mon), 1, 0, 0, 0, 0, time.Local)
	next := first.AddDate(0, 1, 0)
	prev := first.AddDate(0, -1, 0)

	evs, _ := s.st.EventsInRange(first.Unix(), next.Unix())
	byDay := map[int][]cellEvent{}
	for _, e := range evs {
		d := time.Unix(e.StartTS, 0).Day()
		byDay[d] = append(byDay[d], cellEvent{
			ID: e.ID, Icon: eicon(e), Title: e.Title,
			Time:   time.Unix(e.StartTS, 0).Format("15:04"),
			TS:     e.StartTS,
			Series: e.SeriesID > 0})
	}

	// Montag-basiertes Gitter
	offset := (int(first.Weekday()) + 6) % 7
	days := next.AddDate(0, 0, -1).Day()
	var cells []dayCell
	for i := 0; i < offset; i++ {
		cells = append(cells, dayCell{})
	}
	for d := 1; d <= days; d++ {
		dt := time.Date(year, time.Month(mon), d, 0, 0, 0, 0, time.Local)
		cells = append(cells, dayCell{
			Day: d, Date: dt.Format("2006-01-02"),
			Today:  dt.Format("2006-01-02") == now.Format("2006-01-02"),
			Events: byDay[d],
		})
	}
	var weeks [][]dayCell
	for i := 0; i < len(cells); i += 7 {
		end := i + 7
		if end > len(cells) {
			end = len(cells)
		}
		weeks = append(weeks, cells[i:end])
	}
	m := monthVM{vm: s.baseVM(r),
		Title: s.tr(r, "ui.m"+strconv.Itoa(int(first.Month()))) +
			" " + strconv.Itoa(year),
		PrevY: prev.Year(), PrevM: int(prev.Month()),
		NextY: next.Year(), NextM: int(next.Month()),
		Weeks: weeks,
		Weekdays: []string{s.tr(r, "ui.wd1"), s.tr(r, "ui.wd2"),
			s.tr(r, "ui.wd3"), s.tr(r, "ui.wd4"), s.tr(r, "ui.wd5"),
			s.tr(r, "ui.wd6"), s.tr(r, "ui.wd7")}}
	s.render(w, "month.html", m)
}

// ---------- Tagesansicht ----------

func (s *Server) day(w http.ResponseWriter, r *http.Request) {
	se, _ := s.getSession(r)
	ds := r.URL.Query().Get("d")
	d0, err := time.ParseInLocation("2006-01-02", ds, time.Local)
	if err != nil {
		d0 = time.Now().Truncate(24 * time.Hour)
	}
	d1 := d0.AddDate(0, 0, 1)
	evs, _ := s.st.EventsInRange(d0.Unix(), d1.Unix())
	m := struct {
		vm
		Date   string
		Events []eventVM
	}{s.baseVM(r), s.tr(r,
		"ui.wd"+strconv.Itoa((int(d0.Weekday())+6)%7+1)) +
		", " + d0.Format("02.01.2006"), nil}
	for _, e := range evs {
		m.Events = append(m.Events, s.toVM(e, se))
	}
	s.render(w, "day.html", m)
}

// ---------- Detail ----------

func (s *Server) detail(w http.ResponseWriter, r *http.Request) {
	se, _ := s.getSession(r)
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	e, err := s.st.GetEvent(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	m := struct {
		vm
		eventVM
		CanUncancel bool
		SRLink      string // softres.it-Raid-URL ("" = nicht verknuepft)
		SRCount     int    // live-Stand der Reservierungen
		SRCountOK   bool
	}{s.baseVM(r), s.toVM(*e, se),
		e.State == "cancelled" &&
			(se.admin || s.cfg.IsAdmin(se.cldbid, se.sgs)), "", 0, false}
	m.LoggedIn = se.cldbid != "" || se.admin
	m.CanEdit = se.admin || s.cfg.IsAdmin(se.cldbid, se.sgs) ||
		(e.CreatedBy != "" && e.CreatedBy == se.cldbid)
	m.CanPlan = se.admin || s.cfg.IsPlanner(se.cldbid, se.sgs)
	if e.SoftresID != "" {
		m.SRLink = softres.URL(e.SoftresID)
		m.SRCount, m.SRCountOK = s.srReserves(r.Context(), e.SoftresID)
	}
	s.render(w, "detail.html", m)
}

// ---------- Polls (Terminfindung) ----------

type pollOptVM struct {
	ID    int64
	Start string
	Local string // datetime-local-Wert fuer /new-Prefill
	TS    int64  // Unix — <time data-ts> (Browser-Zone)
	Count int
	Names string
	Mine  bool
	Best  bool // meiste Stimmen
}

type pollVM struct {
	store.Poll
	Opts     []pollOptVM
	CanClose bool
}

func (s *Server) polls(w http.ResponseWriter, r *http.Request) {
	se, _ := s.getSession(r)
	ps, _ := s.st.ListPolls()
	m := struct {
		vm
		Polls   []pollVM
		CanVote bool
	}{vm: s.baseVM(r)}
	m.CanVote = se.cldbid != ""
	admin := se.admin || s.cfg.IsAdmin(se.cldbid, se.sgs)
	for _, p := range ps {
		pv := pollVM{Poll: p,
			CanClose: admin || (p.CreatedBy != "" && p.CreatedBy == se.cldbid)}
		opts, _ := s.st.ListPollOptions(p.ID)
		votes, _ := s.st.ListPollVotes(p.ID)
		best := 0
		for _, o := range opts {
			n := 0
			for _, v := range votes {
				if v.OptionID == o.ID {
					n++
				}
			}
			if n > best {
				best = n
			}
		}
		for _, o := range opts {
			ov := pollOptVM{ID: o.ID, TS: o.StartTS,
				Start: time.Unix(o.StartTS, 0).Format("02.01. 15:04"),
				Local: time.Unix(o.StartTS, 0).Format("2006-01-02T15:04")}
			var names []string
			for _, v := range votes {
				if v.OptionID == o.ID {
					names = append(names, v.Name)
					if v.Cldbid == se.cldbid {
						ov.Mine = true
					}
				}
			}
			ov.Count = len(names)
			ov.Names = strings.Join(names, ", ")
			ov.Best = best > 0 && ov.Count == best
			pv.Opts = append(pv.Opts, ov)
		}
		m.Polls = append(m.Polls, pv)
	}
	s.render(w, "polls.html", m)
}

// pollCreate legt eine Umfrage an (Planner/Admin; mind. 2 Optionen).
func (s *Server) pollCreate(w http.ResponseWriter, r *http.Request) {
	se, _ := s.getSession(r)
	title := strings.TrimSpace(r.FormValue("title"))
	var starts []int64
	for _, raw := range r.Form["opt"] {
		if t, err := time.ParseInLocation("2006-01-02T15:04",
			raw, time.Local); err == nil {
			starts = append(starts, t.Unix())
		}
	}
	if title == "" || len(starts) < 2 {
		s.err(w, r, "err.invalid", http.StatusBadRequest)
		return
	}
	p := &store.Poll{Title: title,
		Description: strings.TrimSpace(r.FormValue("description")),
		CreatedBy:   se.cldbid, CreatedTS: time.Now().Unix()}
	if _, err := s.st.CreatePoll(p, starts); err != nil {
		s.err(w, r, "err.db", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/polls", http.StatusSeeOther)
}

// pollVote = Checkbox-Abstimmung (eingeloggte User, offene Umfrage).
func (s *Server) pollVote(w http.ResponseWriter, r *http.Request) {
	se, ok := s.getSession(r)
	if !ok || se.cldbid == "" {
		s.err(w, r, "err.login", http.StatusForbidden)
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	p, err := s.st.GetPoll(id)
	if err != nil || p == nil {
		http.NotFound(w, r)
		return
	}
	if p.State != "open" {
		s.err(w, r, "err.cancelled", http.StatusForbidden)
		return
	}
	opts, _ := s.st.ListPollOptions(id)
	valid := map[int64]bool{}
	for _, o := range opts {
		valid[o.ID] = true
	}
	var sel []int64
	for _, raw := range r.Form["opt"] {
		if oid, err := strconv.ParseInt(raw, 10, 64); err == nil &&
			valid[oid] {
			sel = append(sel, oid)
		}
	}
	if s.st.IsBanned(se.cldbid, 0) {
		s.err(w, r, "err.banned", http.StatusForbidden)
		return
	}
	if err := s.st.SetPollVotes(id, se.cldbid, se.nick, sel); err != nil {
		s.err(w, r, "err.db", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/polls", http.StatusSeeOther)
}

// pollClose toggelt open↔closed (Ersteller oder Admin).
func (s *Server) pollClose(w http.ResponseWriter, r *http.Request) {
	se, _ := s.getSession(r)
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	p, err := s.st.GetPoll(id)
	if err != nil || p == nil {
		http.NotFound(w, r)
		return
	}
	if !se.admin && !s.cfg.IsAdmin(se.cldbid, se.sgs) &&
		p.CreatedBy != se.cldbid {
		s.err(w, r, "err.own", http.StatusForbidden)
		return
	}
	next := "closed"
	if p.State == "closed" {
		next = "open"
	}
	s.st.SetPollState(id, next)
	http.Redirect(w, r, "/polls", http.StatusSeeOther)
}

// ---------- Statistik ----------

func (s *Server) stats(w http.ResponseWriter, r *http.Request) {
	rows, _ := s.st.AttendanceStats(time.Now().Unix())
	type row struct {
		Title    string
		Date     string
		TS       int64 // Unix — <time data-ts> (Browser-Zone)
		SignedUp int
		Attended int
		Pct      int
	}
	m := struct {
		vm
		Rows []row
	}{vm: s.baseVM(r)}
	for _, rr := range rows {
		pct := 0
		if rr.SignedUp > 0 {
			pct = rr.Attended * 100 / rr.SignedUp
		}
		m.Rows = append(m.Rows, row{
			Title:    rr.Event.Title,
			Date:     time.Unix(rr.Event.StartTS, 0).Format("02.01.2006 15:04"),
			TS:       rr.Event.StartTS,
			SignedUp: rr.SignedUp, Attended: rr.Attended, Pct: pct})
	}
	s.render(w, "stats.html", m)
}

// ---------- Templates ----------

func (s *Server) templates(w http.ResponseWriter, r *http.Request) {
	s.render(w, "templates.html", s.baseVM(r))
}

func (s *Server) templateSave(w http.ResponseWriter, r *http.Request) {
	dur, _ := strconv.Atoi(r.FormValue("duration"))
	max, _ := strconv.Atoi(r.FormValue("max_attendees"))
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" || dur <= 0 {
		s.err(w, r, "err.invalid", http.StatusBadRequest)
		return
	}
	typ := r.FormValue("type")
	if !slices.Contains(EventTypes, typ) {
		typ = ""
	}
	if max < 0 {
		max = 0
	}
	icon := strings.TrimSpace(r.FormValue("icon"))
	if !iconNameRe.MatchString(icon) {
		icon = ""
	}
	s.st.CreateTemplate(&store.Template{
		Name: name, NameDe: strings.TrimSpace(r.FormValue("name_de")), Type: typ,
		Icon: icon, DurationMin: dur,
		MaxAttendees: max, TempChannel: r.FormValue("temp_channel") == "on",
		Description: strings.TrimSpace(r.FormValue("description"))})
	http.Redirect(w, r, "/templates", http.StatusSeeOther)
}

// ---------- Admin-Center ----------

// adminPage = /admin-Formular (nur admin_token-Sessions).
func (s *Server) adminPage(w http.ResponseWriter, r *http.Request) {
	m := struct {
		vm
		Set        map[string]string // DB-Overlay-Werte
		Yaml       config.Config     // config.yaml-Snapshot (Defaults)
		Keys       []string
		Flash      string
		Saved      bool
		TErr       string        // i18n-Key eines Theme-Upload-Fehlers
		DiskThemes []string      // nachinstallierte Themes
		Cfg        config.Config // effektive Werte + Query-Read-only
		Lic        *licwatch.Status
	}{vm: s.baseVM(r), Saved: r.URL.Query().Get("saved") == "1",
		Keys: config.SettingKeys, Cfg: s.cfg.Snapshot(),
		TErr: r.URL.Query().Get("terr"), DiskThemes: config.DiskThemeNames()}
	ov, err := s.st.AllSettings()
	if err != nil {
		s.err(w, r, "err.db", http.StatusInternalServerError)
		return
	}
	m.Set, m.Yaml = ov, s.yaml
	if s.LicStatus != nil {
		m.Lic = s.LicStatus()
	}
	// Flash einmalig anzeigen (Token-Regenerierung)
	if c, err := r.Cookie("rc_session"); err == nil {
		s.mu.Lock()
		m.Flash = s.flashes[c.Value]
		delete(s.flashes, c.Value)
		s.mu.Unlock()
	}
	s.render(w, "admin.html", m)
}

// adminSave: Overlay-Werte in DB + live in cfg anwenden.
// Leeres Feld = Overlay loeschen → yaml-Default greift wieder.
// Nur im POST enthaltene Felder werden verarbeitet — Teil-Formulare
// (z.B. Token-TTL) lassen andere Overlay-Werte unberuehrt.
func (s *Server) adminSave(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	dbUpdates := map[string]string{}
	rtUpdates := make([]config.SettingUpdate, 0, len(config.SettingKeys))
	for _, k := range config.SettingKeys {
		if _, ok := r.PostForm["k_"+k]; !ok {
			continue // Feld nicht im Formular → unveraendert lassen
		}
		formVal := strings.TrimSpace(r.FormValue("k_" + k))
		dbUpdates[k] = formVal
		v := formVal
		if v == "" {
			v = s.yaml.Value(k) // Reset auf config.yaml
			// banner/logo: "" muss den Theme-Default-Modus
			// wiederherstellen — der aufgeloeste yaml-Pfad waere
			// ein expliziter Override und wuerde User-Themes
			// (rc_theme-Cookie) nicht mehr folgen.
			if k == "web.banner" || k == "web.logo" {
				v = ""
			}
		}
		rtUpdates = append(rtUpdates, config.SettingUpdate{Key: k, Value: v})
	}
	if len(dbUpdates) > 0 {
		s.settingsMu.Lock()
		err := s.st.SetSettings(dbUpdates)
		if err == nil {
			s.cfg.ApplySettings(rtUpdates)
		}
		s.settingsMu.Unlock()
		if err != nil {
			s.err(w, r, "err.db", http.StatusInternalServerError)
			return
		}
	}
	s.changed() // Channel-Name/Desc koennen sich geaendert haben
	http.Redirect(w, r, "/admin?saved=1", http.StatusSeeOther)
}

// adminToken: neues admin_token generieren → Overlay + live.
// Wird einmalig als Flash auf /admin angezeigt.
func (s *Server) adminToken(w http.ResponseWriter, r *http.Request) {
	b := make([]byte, 16)
	rand.Read(b)
	tok := hex.EncodeToString(b)
	s.settingsMu.Lock()
	err := s.st.SetSetting("web.admin_token", tok)
	if err == nil {
		s.cfg.ApplySetting("web.admin_token", tok)
	}
	s.settingsMu.Unlock()
	if err != nil {
		s.err(w, r, "err.db", http.StatusInternalServerError)
		return
	}
	if c, err := r.Cookie("rc_session"); err == nil {
		s.mu.Lock()
		s.flashes[c.Value] = tok
		s.mu.Unlock()
	}
	http.Redirect(w, r, "/admin?saved=1", http.StatusSeeOther)
}

// rescanThemes: Disk-Themes neu einlesen; wurde das aktive Theme
// geloescht, faellt die Config auf "wow" zurueck.
func (s *Server) rescanThemes() {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	config.ScanThemes()
	if !config.ValidTheme(s.cfg.Snapshot().Web.Theme) {
		s.cfg.ApplySetting("web.theme", "wow")
	}
}

// themeUpload installiert ein Theme aus einem Zip (nur Admins):
// Pflicht theme.css, optional bg.*/logo.* — landet in data/themes/.
func (s *Server) themeUpload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		http.Redirect(w, r, "/admin?terr=err.themezip",
			http.StatusSeeOther)
		return
	}
	f, hdr, err := r.FormFile("zip")
	if err != nil {
		http.Redirect(w, r, "/admin?terr=err.themezip",
			http.StatusSeeOther)
		return
	}
	defer f.Close()
	zr, err := zip.NewReader(f, hdr.Size)
	if err != nil {
		http.Redirect(w, r, "/admin?terr=err.themezip",
			http.StatusSeeOther)
		return
	}
	if _, err := config.InstallThemeZip(zr, hdr.Filename); err != nil {
		http.Redirect(w, r, "/admin?terr=err.themecss",
			http.StatusSeeOther)
		return
	}
	s.rescanThemes()
	http.Redirect(w, r, "/admin?saved=1", http.StatusSeeOther)
}

// themeDelete entfernt ein nachinstalliertes Theme (nur Admins;
// eingebettete Themes sind nicht loeschbar).
func (s *Server) themeDelete(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if config.ValidThemeName(name) && config.IsDiskTheme(name) {
		os.RemoveAll(filepath.Join(config.ThemesDir(), name))
		s.rescanThemes()
	}
	http.Redirect(w, r, "/admin?saved=1", http.StatusSeeOther)
}

func (s *Server) templateDel(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	s.st.DeleteTemplate(id)
	http.Redirect(w, r, "/templates", http.StatusSeeOther)
}

// ---------- Bans ----------

func (s *Server) bans(w http.ResponseWriter, r *http.Request) {
	bl, _ := s.st.ListBans()
	m := struct {
		vm
		Bans []store.Ban
	}{vm: s.baseVM(r), Bans: bl}
	s.render(w, "bans.html", m)
}

func (s *Server) banSave(w http.ResponseWriter, r *http.Request) {
	cldbid := strings.TrimSpace(r.FormValue("cldbid"))
	if cldbid == "" {
		s.err(w, r, "err.cldbid", http.StatusBadRequest)
		return
	}
	evID, _ := strconv.ParseInt(r.FormValue("event_id"), 10, 64)
	s.st.AddBan(&store.Ban{Cldbid: cldbid, EventID: evID,
		Reason: strings.TrimSpace(r.FormValue("reason"))})
	http.Redirect(w, r, "/bans", http.StatusSeeOther)
}

func (s *Server) banDel(w http.ResponseWriter, r *http.Request) {
	evID, _ := strconv.ParseInt(r.PathValue("event"), 10, 64)
	s.st.RemoveBan(r.PathValue("cldbid"), evID)
	http.Redirect(w, r, "/bans", http.StatusSeeOther)
}

// ---------- Create/Edit/Delete ----------

func (s *Server) newForm(w http.ResponseWriter, r *http.Request) {
	m := struct {
		vm
		FTitle   string // Prefill (Poll→Event-Uebergang)
		FStart   string
		SRGroups []srGroup // softres.it-Instanzkatalog (leer bei API-Ausfall)
	}{vm: s.baseVM(r)}
	m.FTitle = strings.TrimSpace(r.URL.Query().Get("title"))
	if t, err := time.ParseInLocation("2006-01-02T15:04",
		r.URL.Query().Get("start"), time.Local); err == nil {
		m.FStart = t.Format("2006-01-02T15:04")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	m.SRGroups = srGroups(s.srInstances(ctx))
	cancel()
	s.render(w, "form.html", m)
}

func (s *Server) create(w http.ResponseWriter, r *http.Request) {
	se, _ := s.getSession(r)
	e, ok := s.formEvent(r, nil)
	if !ok {
		s.err(w, r, "err.invalid", http.StatusBadRequest)
		return
	}
	e.CreatedBy = se.cldbid
	// Serien: every in {7,14,28} Tagen, count 2..12 materialisierte
	// Folgetermine; sonst Einzel-Event.
	every, _ := strconv.Atoi(r.FormValue("repeat_every"))
	count, _ := strconv.Atoi(r.FormValue("repeat_count"))
	if every != 7 && every != 14 && every != 28 {
		every, count = 0, 0
	} else {
		count = min(max(count, 2), 12)
	}
	// Softres-Validierung vor dem Anlegen: gewaehlte Instanz muss im
	// Katalog sein (dann ist auch Fraktion Pflicht); ein gepasteter
	// Link muss eine ID enthalten. Instanz-Create hat Vorrang vor Paste.
	srInstID, _ := strconv.Atoi(r.FormValue("softres_instance"))
	srLink := softres.ParseID(r.FormValue("softres_url"))
	srFaction := r.FormValue("softres_faction")
	if srInstID > 0 {
		if s.srEdition(r.Context(), srInstID) == "" ||
			(srFaction != "alliance" && srFaction != "horde") {
			s.err(w, r, "err.invalid", http.StatusBadRequest)
			return
		}
	} else if strings.TrimSpace(r.FormValue("softres_url")) != "" && srLink == "" {
		s.err(w, r, "err.softres", http.StatusBadRequest)
		return
	}
	id, err := s.st.CreateSeries(e, every, count)
	if err != nil {
		s.err(w, r, "err.db", http.StatusInternalServerError)
		return
	}
	// Softres anbinden: neues Sheet pro Termin bzw. den gepasteten Link.
	// API-Fehler brechen die Erstellung nicht ab — Link laesst sich
	// nachtraeglich ueber Edit setzen.
	if srInstID > 0 || srLink != "" {
		targets := []store.Event{{ID: id, Title: e.Title, StartTS: e.StartTS}}
		if every > 0 {
			if evs, err := s.st.SeriesEvents(id); err == nil && len(evs) > 0 {
				targets = evs
			}
		}
		s.attachSoftres(r.Context(), targets, srInstID, srLink,
			srFaction, r.FormValue("softres_limit"))
	}
	s.changed()
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) edit(w http.ResponseWriter, r *http.Request) {
	se, _ := s.getSession(r)
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	old, err := s.st.GetEvent(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if !se.admin && !s.cfg.IsAdmin(se.cldbid, se.sgs) &&
		old.CreatedBy != se.cldbid {
		s.err(w, r, "err.own", http.StatusForbidden)
		return
	}
	if _, ok := s.formEvent(r, old); !ok {
		s.err(w, r, "err.invalid", http.StatusBadRequest)
		return
	}
	// Softres-Link nachtraeglich setzen (Paste) oder leer = loesen.
	// Neue Sheets werden nur ueber /new angelegt.
	if _, has := r.PostForm["softres_url"]; has {
		v := strings.TrimSpace(r.FormValue("softres_url"))
		switch {
		case v == "":
			s.st.SetSoftres(old.ID, "", "")
		case softres.ParseID(v) != "":
			s.st.SetSoftres(old.ID, softres.ParseID(v), "")
		default:
			s.err(w, r, "err.softres", http.StatusBadRequest)
			return
		}
	}
	if err := s.st.UpdateEvent(old); err != nil {
		s.err(w, r, "err.db", http.StatusInternalServerError)
		return
	}
	s.changed()
	http.Redirect(w, r, "/e/"+r.PathValue("id"), http.StatusSeeOther)
}

func (s *Server) del(w http.ResponseWriter, r *http.Request) {
	se, _ := s.getSession(r)
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if e, err := s.st.GetEvent(id); err == nil {
		if !se.admin && !s.cfg.IsAdmin(se.cldbid, se.sgs) &&
			e.CreatedBy != se.cldbid {
			s.err(w, r, "err.own", http.StatusForbidden)
			return
		}
		if e.SeriesID > 0 && r.FormValue("series") == "on" {
			s.st.CancelSeries(e.SeriesID)
		} else {
			e.State = "cancelled"
			s.st.UpdateEvent(e)
		}
		s.changed()
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// uncancel = Versehen retten: cancelled → open (nur Admins).
func (s *Server) uncancel(w http.ResponseWriter, r *http.Request) {
	se, _ := s.getSession(r)
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if !se.admin && !s.cfg.IsAdmin(se.cldbid, se.sgs) {
		s.err(w, r, "err.own", http.StatusForbidden)
		return
	}
	if e, err := s.st.GetEvent(id); err == nil && e.State == "cancelled" {
		e.State = "open"
		s.st.UpdateEvent(e)
		s.changed()
	}
	http.Redirect(w, r, "/e/"+r.PathValue("id"), http.StatusSeeOther)
}

// formEvent mappt Formularfelder aufs Event (in old schreiben oder neu).
func (s *Server) formEvent(r *http.Request, old *store.Event) (*store.Event, bool) {
	title := strings.TrimSpace(r.FormValue("title"))
	dt := strings.TrimSpace(r.FormValue("start"))
	dur, _ := strconv.Atoi(r.FormValue("duration"))
	if title == "" || dt == "" || dur <= 0 {
		return nil, false
	}
	start, err := time.ParseInLocation("2006-01-02T15:04", dt, time.Local)
	if err != nil {
		return nil, false
	}
	e := old
	if e == nil {
		e = &store.Event{CreatedTS: time.Now().Unix()}
	}
	e.Title = title
	if t := r.FormValue("type"); slices.Contains(EventTypes, t) {
		e.Type = t
	}
	e.Icon = strings.TrimSpace(r.FormValue("icon"))
	if !iconNameRe.MatchString(e.Icon) {
		e.Icon = ""
	}
	e.StartTS = start.Unix()
	e.DurationMin = dur
	e.Description = strings.TrimSpace(r.FormValue("description"))
	e.ChannelName = strings.TrimSpace(r.FormValue("channel_name"))
	e.TempChannel = r.FormValue("temp_channel") == "on"
	e.Approve = r.FormValue("approve") == "on"
	e.MaxAttendees, _ = strconv.Atoi(r.FormValue("max_attendees"))
	if e.MaxAttendees < 0 {
		e.MaxAttendees = 0
	}
	if rm, err := strconv.Atoi(r.FormValue("remind_min")); err == nil && rm >= 0 {
		e.RemindMin = rm
	} else if e.RemindMin == 0 {
		e.RemindMin = s.cfg.Snapshot().Remind.DefaultMin
	}
	return e, true
}

func (s *Server) changed() {
	if s.OnChange != nil {
		go s.OnChange()
	}
}

// ---------- softres.it-Integration ----------

// srInstances liefert den softres.it-Instanzkatalog (1h gecached).
// Bei API-Fehler kommt der alte Cache bzw. nil zurueck.
func (s *Server) srInstances(ctx context.Context) []softres.Instance {
	s.srMu.Lock()
	fresh := s.srInst != nil && time.Since(s.srInstAt) < time.Hour
	inst := s.srInst
	s.srMu.Unlock()
	if fresh {
		return inst
	}
	got, err := s.sr.Instances(ctx)
	if err != nil {
		s.log.Warn("softres instances", "err", err)
		return inst
	}
	s.srMu.Lock()
	s.srInst, s.srInstAt = got, time.Now()
	s.srMu.Unlock()
	return got
}

// srEdition loest eine Instanz-ID aus dem Katalog auf ihre Edition auf
// ("" = unbekannte ID).
func (s *Server) srEdition(ctx context.Context, id int) string {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	for _, in := range s.srInstances(ctx) {
		if in.ID == id {
			return in.Edition
		}
	}
	return ""
}

// srReserves liest den Reserve-Stand eines Raids (60s-Cache pro ID).
func (s *Server) srReserves(ctx context.Context, srID string) (int, bool) {
	s.srMu.Lock()
	if c, ok := s.srCount[srID]; ok && time.Since(c.at) < time.Minute {
		n := c.n
		s.srMu.Unlock()
		return n, true
	}
	s.srMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	ri, err := s.sr.RaidInfo(ctx, srID)
	if err != nil {
		return 0, false
	}
	n := len(ri.Reserves)
	s.srMu.Lock()
	s.srCount[srID] = srCnt{n: n, at: time.Now()}
	s.srMu.Unlock()
	return n, true
}

// attachSoftres legt pro Event ein Softres-Sheet an (instID>0) oder
// verknuepft alle mit dem gepasteten Link (linkID). Einzelne
// Fehlschlaege werden geloggt und uebersprungen.
func (s *Server) attachSoftres(ctx context.Context, evs []store.Event,
	instID int, linkID, faction, limitStr string) {
	limit, _ := strconv.Atoi(limitStr)
	limit = min(max(limit, 1), 10)
	ed := ""
	if instID > 0 {
		if ed = s.srEdition(ctx, instID); ed == "" {
			return
		}
	}
	for _, ev := range evs {
		id, tok := linkID, ""
		if id == "" {
			cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
			var err error
			id, tok, err = s.sr.CreateRaid(cctx, softres.CreateOpts{
				Name: ev.Title + " · " +
					time.Unix(ev.StartTS, 0).Format("02.01."),
				Edition: ed, InstanceIDs: []int{instID},
				Faction: faction, ReserveLimit: limit, Notes: true})
			cancel()
			if err != nil {
				s.log.Warn("softres create", "event", ev.ID, "err", err)
				continue
			}
		}
		if err := s.st.SetSoftres(ev.ID, id, tok); err != nil {
			s.log.Warn("softres link", "event", ev.ID, "err", err)
		}
	}
}

// srGroup = eine Edition im Instanz-Select (optgroup).
type srGroup struct {
	Label string
	Items []softres.Instance
}

var srEditionOrder = map[string]int{
	"wotlk": 0, "classic": 1, "classic_sod": 2, "tbc": 3,
	"cata": 4, "mop": 5, "forever": 6,
}

func srEditionLabel(ed string) string {
	switch ed {
	case "wotlk":
		return "WotLK"
	case "tbc":
		return "TBC"
	case "classic":
		return "Classic Era"
	case "classic_sod":
		return "Classic SoD"
	case "cata":
		return "Cataclysm"
	case "mop":
		return "MoP"
	case "forever":
		return "WoW Forever"
	}
	return ed
}

// srGroups gruppiert den Katalog nach Edition (bekannte Editions
// zuerst in srEditionOrder, Instanzen intern nach Name).
func srGroups(inst []softres.Instance) []srGroup {
	by := map[string][]softres.Instance{}
	for _, in := range inst {
		by[in.Edition] = append(by[in.Edition], in)
	}
	eds := make([]string, 0, len(by))
	for ed := range by {
		eds = append(eds, ed)
	}
	sort.Slice(eds, func(i, j int) bool {
		oi, okI := srEditionOrder[eds[i]]
		oj, okJ := srEditionOrder[eds[j]]
		if !okI {
			oi = 99
		}
		if !okJ {
			oj = 99
		}
		return oi < oj
	})
	out := make([]srGroup, 0, len(eds))
	for _, ed := range eds {
		items := by[ed]
		sort.Slice(items, func(i, j int) bool {
			return items[i].Name < items[j].Name
		})
		out = append(out, srGroup{Label: srEditionLabel(ed), Items: items})
	}
	return out
}

// ---------- iCal-Export (RFC 5545) ----------

// icsFeed = abonnierbarer Kalender-Feed (oeffentlich, wie die UI).
// Enthaelt offene + abgesagte Events der letzten 30 Tage — abgesagte
// als STATUS:CANCELLED, damit Clients sie aus der Ansicht entfernen.
func (s *Server) icsFeed(w http.ResponseWriter, r *http.Request) {
	from := time.Now().Add(-30 * 24 * time.Hour).Unix()
	evs, err := s.st.ListEvents(from, true)
	if err != nil {
		s.err(w, r, "err.db", http.StatusInternalServerError)
		return
	}
	s.writeICS(w, r, evs)
}

// icsEvent = .ics-Download eines einzelnen Events.
func (s *Server) icsEvent(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	e, err := s.st.GetEvent(id)
	if err != nil || e == nil {
		http.NotFound(w, r)
		return
	}
	s.writeICS(w, r, []store.Event{*e})
}

// writeICS serialisiert Events als VCALENDAR (UTC-Zeiten).
func (s *Server) writeICS(w http.ResponseWriter, r *http.Request,
	evs []store.Event) {
	host := "raidcal"
	cfg := s.cfg.Snapshot()
	base := strings.TrimRight(cfg.Web.PublicURL, "/")
	if u, err := url.Parse(base); err == nil && u.Host != "" {
		host = u.Hostname()
	} else {
		base = "http://" + r.Host
	}
	var b strings.Builder
	b.WriteString("BEGIN:VCALENDAR\r\nVERSION:2.0\r\n" +
		"PRODID:-//raidcal//RaidKalender//DE\r\nCALSCALE:GREGORIAN\r\n")
	icsProp(&b, "X-WR-CALNAME", icsEsc(cfg.Bot.Name))
	dtstamp := time.Now().UTC().Format("20060102T150405Z")
	for _, e := range evs {
		b.WriteString("BEGIN:VEVENT\r\n")
		icsProp(&b, "UID", fmt.Sprintf("event-%d@%s", e.ID, host))
		b.WriteString("DTSTAMP:" + dtstamp + "\r\n")
		b.WriteString("DTSTART:" + time.Unix(e.StartTS, 0).UTC().
			Format("20060102T150405Z") + "\r\n")
		b.WriteString("DTEND:" + time.Unix(e.StartTS, 0).UTC().
			Add(time.Duration(e.DurationMin)*time.Minute).
			Format("20060102T150405Z") + "\r\n")
		icsProp(&b, "SUMMARY", icsEsc(e.Title))
		link := fmt.Sprintf("%s/e/%d", base, e.ID)
		desc := e.Description
		if e.SoftresID != "" {
			desc += "\n\nSoftres: " + softres.URL(e.SoftresID)
		}
		if desc != "" {
			desc += "\n\n"
		}
		icsProp(&b, "DESCRIPTION", icsEsc(desc+link))
		b.WriteString("URL:" + link + "\r\n")
		if e.State == "cancelled" {
			b.WriteString("STATUS:CANCELLED\r\n")
		} else {
			b.WriteString("STATUS:CONFIRMED\r\n")
		}
		b.WriteString("END:VEVENT\r\n")
	}
	b.WriteString("END:VCALENDAR\r\n")
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Write([]byte(b.String()))
}

// icsEsc escaped Text-Werte (RFC 5545 §3.3.11: \ ; , LF).
func icsEsc(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, ";", "\\;")
	s = strings.ReplaceAll(s, ",", "\\,")
	s = strings.ReplaceAll(s, "\r\n", "\\n")
	s = strings.ReplaceAll(s, "\n", "\\n")
	return s
}

// icsProp schreibt eine Content-Zeile gefoldet auf ≤75 Oktette
// (RFC 5545 §3.1: Fortsetzungszeilen beginnen mit Space).
// Schneidet nicht mitten in einer UTF-8-Sequenz.
func icsProp(b *strings.Builder, name, val string) {
	line := name + ":" + val
	for len(line) > 0 {
		cut := len(line)
		if cut > 75 {
			cut = 75
			for (line[cut] & 0xC0) == 0x80 {
				cut--
			}
		}
		b.WriteString(line[:cut] + "\r\n")
		rest := line[cut:]
		if rest == "" {
			break
		}
		line = " " + rest
	}
}
