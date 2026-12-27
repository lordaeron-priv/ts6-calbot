// Package config laedt und validiert die Service-Konfiguration.
package config

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

// Config = komplette Service-Konfiguration (config.yaml).
type Config struct {
	Query struct {
		Host     string `yaml:"host"`
		Port     int    `yaml:"port"`     // SSH-Query (10022)
		User     string `yaml:"user"`     // z.B. serveradmin
		Password string `yaml:"password"` // Query-Passwort
		Sid      int    `yaml:"sid"`      // virtueller Server
		// SHA256-Fingerprint des Host-Keys ("SHA256:...") — leer = einmalig
		// annehmen und im Log ausgeben (TOFU: danach pinnen!)
		HostKeySHA256 string `yaml:"hostkey_sha256"`
		// Mindestabstand zwischen Query-Kommandos (Anti-Flood), ms
		ThrottleMs int `yaml:"throttle_ms"`
	} `yaml:"query"`

	Bot struct {
		Name     string `yaml:"name"`      // sichtbarer Name des Query-Clients
		Lang     string `yaml:"lang"`      // Default-Sprache de/en
		TokenMin int    `yaml:"token_min"` // Login-Token-TTL (Minuten)
	} `yaml:"bot"`

	Calendar struct {
		ChannelName string `yaml:"channel_name"` // Anzeige-Channel, "" = keiner
		ChannelDesc string `yaml:"channel_desc"` // Topic-Zeile
		// Admin-Rechte (Vollzugriff): cldbids ODER Servergruppen ("sg:N")
		Admins []string `yaml:"admins"`
		// Planer-Rechte (Events anlegen/eigene verwalten): selbes Format
		Planners []string `yaml:"planners"`
	} `yaml:"calendar"`

	Web struct {
		Listen     string `yaml:"listen"`      // z.B. ":8090"
		AdminToken string `yaml:"admin_token"` // Login-Token fuer Admin-Funktionen
		PublicURL  string `yaml:"public_url"`  // externe URL fuer Banner-Links
		// Pfad zum Stylesheet unter /static (alternatives Theme
		// moeglich, z.B. "/static/style-smf.css")
		ThemeCSS string `yaml:"theme_css"`
		// Farb-Variante: wow|horde|alliance|fel|wotlk|pandaria|
		// diablo|xmas (WoW-DK/pbWoW-Vorbild: Fraktions-/Addon-Paletten)
		Theme string `yaml:"theme"`
		// Optionales Header-Artwork (Pfad unter /static, z.B.
		// "/static/banner.jpg") — leer = Default je Theme
		Banner string `yaml:"banner"`
		// Optionales Logo neben dem Titel ("/static/logo.png")
		Logo string `yaml:"logo"`

		// intern: aus themeAssets-Defaults uebernommen (Cookie-Themes
		// duerfen sie tauschen; explizit gesetzte bleiben)
		bannerDefault bool `yaml:"-"`
		logoDefault   bool `yaml:"-"`
	} `yaml:"web"`

	Remind struct {
		DefaultMin int `yaml:"default_min"` // Erinnerung vor Start (Minuten)
		TickSec    int `yaml:"tick_sec"`    // Check-Intervall
	} `yaml:"remind"`

	License struct {
		// WarnDays — warn this many days before the beta license expires.
		WarnDays int `yaml:"warn_days"`
		// Expiry — fallback license expiry (YYYY-MM-DD). The beta license
		// date is not exposed via ServerQuery or the release notes;
		// update it when a new beta extends the license.
		Expiry string `yaml:"expiry"`
	} `yaml:"license"`

	DBPath string `yaml:"db_path"` // SQLite-Datei
}

// DataDir = Wurzel fuer Laufzeit-Daten relativ zum Arbeitsverzeichnis:
// data/themes/<name>/ = nachinstallierte Themes, data/icons/ =
// Icon-Drops ohne Rebuild. In Tests ueberschreibbar.
var DataDir = "data"

// ThemesDir = <DataDir>/themes — ein Unterordner pro Disk-Theme.
func ThemesDir() string { return filepath.Join(DataDir, "themes") }

// IconsDir = <DataDir>/icons — Nutzer-Icon-Drops.
func IconsDir() string { return filepath.Join(DataDir, "icons") }

// themeNameRe = erlaubte Theme-Namen (Ordnername = Theme-Name — das
// Muster macht den Namen URL- und pfadsicher).
var themeNameRe = regexp.MustCompile(`^[a-z0-9_-]+$`)

// themeFileRe = Dateien, die ein Theme-Ordner/-Zip enthalten darf:
// Pflicht theme.css + optionale Artwork-Dateien.
var themeFileRe = regexp.MustCompile(
	`^(theme\.css|bg\.(jpe?g|png|webp|gif|svg)|logo\.(jpe?g|png|webp|gif|svg))$`)

// ValidThemeName = Name als Theme-Ordner/URL-Teil zulaessig.
func ValidThemeName(name string) bool { return themeNameRe.MatchString(name) }

// ValidThemeFile = Dateiname innerhalb eines Theme-Ordners zulaessig.
func ValidThemeFile(base string) bool { return themeFileRe.MatchString(base) }

// DiskTheme = nachinstalliertes Theme aus <ThemesDir>/<name>/
// (Ordnername = Theme-Name; Banner/Logo = URL-Pfade, "" wenn die
// Datei nicht existiert — dann regelt theme.css den Look allein).
type DiskTheme struct {
	Name   string
	Banner string
	Logo   string
}

var diskMu sync.RWMutex
var diskThemes = map[string]DiskTheme{}

var themeArtExts = []string{"jpg", "jpeg", "png", "webp", "gif", "svg"}

// ScanThemes liest <ThemesDir>/ neu ein: jeder Unterordner mit
// theme.css wird registriert. Laueft beim Config-Load + nach
// Theme-Upload/-Delete im Admin-Center.
func ScanThemes() {
	found := map[string]DiskTheme{}
	entries, _ := os.ReadDir(ThemesDir())
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || !themeNameRe.MatchString(name) {
			continue
		}
		dir := filepath.Join(ThemesDir(), name)
		if _, err := os.Stat(filepath.Join(dir, "theme.css")); err != nil {
			continue // ohne theme.css kein Theme
		}
		t := DiskTheme{Name: name}
		for _, ext := range themeArtExts {
			if _, err := os.Stat(filepath.Join(dir, "bg."+ext)); err == nil {
				t.Banner = "/static/themes/" + name + "/bg." + ext
				break
			}
		}
		for _, ext := range themeArtExts {
			if _, err := os.Stat(filepath.Join(dir, "logo."+ext)); err == nil {
				t.Logo = "/static/themes/" + name + "/logo." + ext
				break
			}
		}
		found[name] = t
	}
	diskMu.Lock()
	diskThemes = found
	diskMu.Unlock()
}

// lookupTheme = {Banner, Logo, isDisk} — Disk-Themes schatten
// eingebettete gleichen Namens (Admin-Override gewinnt).
func lookupTheme(name string) (banner, logo string, disk, ok bool) {
	diskMu.RLock()
	defer diskMu.RUnlock()
	if t, yes := diskThemes[name]; yes {
		return t.Banner, t.Logo, true, true
	}
	if a, yes := themeAssets[name]; yes {
		return a[0], a[1], false, true
	}
	return "", "", false, false
}

// DiskThemeNames = Namen der nachinstallierten Themes (Admin-Liste).
func DiskThemeNames() []string {
	diskMu.RLock()
	defer diskMu.RUnlock()
	out := make([]string, 0, len(diskThemes))
	for k := range diskThemes {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// IsDiskTheme = name ist ein nachinstalliertes Theme.
func IsDiskTheme(name string) bool {
	diskMu.RLock()
	defer diskMu.RUnlock()
	_, ok := diskThemes[name]
	return ok
}

// ThemeCSSURL = zusaetzliches Stylesheet eines Disk-Themes
// ("" = Built-in ohne Extra-CSS).
func ThemeCSSURL(name string) string {
	if IsDiskTheme(name) {
		return "/static/themes/" + name + "/theme.css"
	}
	return ""
}

// themeNameFrom macht aus Zip-/Ordnernamen einen gueltigen
// Theme-Namen ("" wenn nichts Verwertbares uebrig bleibt).
func themeNameFrom(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	last := byte(0)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z' || c >= '0' && c <= '9' ||
			c == '-' || c == '_':
			b.WriteByte(c)
			last = c
		case c == ' ' || c == '.' || c == '/':
			if last != '-' && b.Len() > 0 {
				b.WriteByte('-')
				last = '-'
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if themeNameRe.MatchString(out) {
		return out
	}
	return ""
}

// InstallThemeZip entpackt ein Theme-Archiv nach <ThemesDir>/<name>/
// und liefert den Theme-Namen. Erlaubt sind nur theme.css (Pflicht)
// sowie bg.*/logo.* — alles andere wird ignoriert; Eintraege werden
// auf ihren Basisnamen reduziert (kein Zip-Slip moeglich) und pro
// Datei auf 2 MiB begrenzt (Zip-Bomben).
func InstallThemeZip(zr *zip.Reader, zipName string) (string, error) {
	// Theme folder = directory containing theme.css ("" = flat zip);
	// the shallowest theme.css wins if several exist. The name must
	// not depend on zip entry order (map-built test zips are random).
	top, topDepth := "", -1
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		p := filepath.ToSlash(f.Name)
		base := strings.ToLower(p[strings.LastIndexByte(p, '/')+1:])
		if base != "theme.css" {
			continue
		}
		dir := p[:len(p)-len("theme.css")]
		if depth := strings.Count(dir, "/"); topDepth < 0 || depth < topDepth {
			top, topDepth = dir, depth
		}
	}
	if topDepth < 0 {
		return "", errors.New("theme.css fehlt im Archiv")
	}
	files := map[string][]byte{}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		parts := strings.Split(filepath.ToSlash(f.Name), "/")
		base := strings.ToLower(parts[len(parts)-1])
		if !themeFileRe.MatchString(base) {
			continue // fremde Dateien ignorieren
		}
		rc, err := f.Open()
		if err != nil {
			return "", err
		}
		data, err := io.ReadAll(io.LimitReader(rc, 2<<20))
		rc.Close()
		if err != nil {
			return "", err
		}
		files[base] = data
	}
	// name = last folder component ("Night Elf/" → "night-elf");
	// flat zip (top == "") falls back to the archive name.
	name := ""
	if top != "" {
		dir := strings.TrimSuffix(top, "/")
		name = themeNameFrom(dir[strings.LastIndexByte(dir, '/')+1:])
	}
	if name == "" {
		name = themeNameFrom(strings.TrimSuffix(zipName, ".zip"))
	}
	if name == "" {
		return "", errors.New("kein gueltiger Theme-Name")
	}
	dir := filepath.Join(ThemesDir(), name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	for base, data := range files {
		if err := os.WriteFile(filepath.Join(dir, base), data, 0o644); err != nil {
			return "", err
		}
	}
	return name, nil
}

// themeAssets bildet web.theme auf {Banner, Logo} ab
// (pbWoW3-Childstyle-Artwork unter internal/web/static, GPL).
var themeAssets = map[string][2]string{
	"wow":      {"/static/bg-wow.jpg", "/static/logo-wow.gif"},
	"horde":    {"/static/bg-horde.jpg", "/static/logo-horde.png"},
	"alliance": {"/static/bg-alliance.jpg", "/static/logo-alliance.png"},
	"fel":      {"/static/bg-fel.jpg", "/static/logo-fel.png"},
	"wotlk":    {"/static/bg-wotlk.jpg", "/static/logo-wotlk.png"},
	"pandaria": {"/static/bg-pandaria.jpg", "/static/logo-pandaria.png"},
	"diablo":   {"/static/bg-diablo.jpg", "/static/logo-diablo.png"},
	"xmas":     {"/static/bg-xmas.jpg", "/static/logo-xmas.png"},
}

// ThemeNames = alle bekannten Themes: eingebettete + Disk-Themes
// (fuer den UI-Umschalter).
func ThemeNames() []string {
	diskMu.RLock()
	defer diskMu.RUnlock()
	set := make(map[string]bool, len(themeAssets)+len(diskThemes))
	for k := range themeAssets {
		set[k] = true
	}
	for k := range diskThemes {
		set[k] = true
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ValidTheme = Theme bekannt (eingebettet ODER nachinstalliert).
func ValidTheme(name string) bool {
	_, _, _, ok := lookupTheme(name)
	return ok
}

// ThemeLook = {Banner, Logo} fuer ein Theme — explizit in config.yaml
// gesetzte Werte schlagen die Theme-Defaults; sonst Theme-Default
// (Disk-Theme schattet eingebettetes gleichen Namens).
func (c Config) ThemeLook(theme string) (banner, logo string) {
	if theme == c.Web.Theme {
		return c.Web.Banner, c.Web.Logo
	}
	banner, logo, _, _ = lookupTheme(theme)
	if !c.Web.bannerDefault {
		banner = c.Web.Banner
	}
	if !c.Web.logoDefault {
		logo = c.Web.Logo
	}
	return banner, logo
}

// Load liest + validiert eine config.yaml.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Config
	if err := yaml.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("config.yaml: %w", err)
	}
	// Disk-Themes vor der Theme-Validierung einlesen (web.theme darf
	// auch ein nachinstalliertes sein).
	ScanThemes()
	// Defaults
	if c.Query.Port == 0 {
		c.Query.Port = 10022
	}
	if c.Query.ThrottleMs <= 0 {
		c.Query.ThrottleMs = 120 // konservativ vs. Anti-Flood
	}
	if c.Bot.Name == "" {
		c.Bot.Name = "RaidKalender"
	}
	if c.Bot.Lang == "" {
		c.Bot.Lang = "de"
	}
	if c.Bot.TokenMin <= 0 {
		c.Bot.TokenMin = 60
	}
	if c.Remind.DefaultMin <= 0 {
		c.Remind.DefaultMin = 15
	}
	if c.Remind.TickSec <= 0 {
		c.Remind.TickSec = 30
	}
	if c.License.WarnDays <= 0 {
		c.License.WarnDays = 45
	}
	if c.License.Expiry == "" {
		c.License.Expiry = "2027-02-01" // per beta15 release notes
	}
	if c.DBPath == "" {
		c.DBPath = "raidcal.db"
	}
	if c.Web.ThemeCSS == "" {
		c.Web.ThemeCSS = "/static/style.css"
	}
	if !ValidTheme(c.Web.Theme) {
		c.Web.Theme = "wow"
	}
	// Theme-Defaults: pbWoW3-Childstyle-Artwork (GPL) bzw. Disk-Theme-
	// Dateien; unbekannte Themes bekommen das prozedurale SVG-Banner.
	if c.Web.Banner == "" {
		if banner, logo, _, ok := lookupTheme(c.Web.Theme); ok {
			c.Web.Banner = banner
			c.Web.bannerDefault = true
			if c.Web.Logo == "" {
				c.Web.Logo = logo
				c.Web.logoDefault = true
			}
		} else {
			c.Web.Banner = "/static/banner-" + c.Web.Theme + ".svg"
			c.Web.bannerDefault = true
		}
	}
	if c.Web.Banner == "none" {
		c.Web.Banner = ""
	}
	// Pflichtfelder
	var miss []string
	if c.Query.Host == "" {
		miss = append(miss, "query.host")
	}
	if c.Query.User == "" {
		miss = append(miss, "query.user")
	}
	if c.Query.Password == "" {
		miss = append(miss, "query.password")
	}
	if c.Query.Sid == 0 {
		miss = append(miss, "query.sid")
	}
	if len(miss) > 0 {
		return nil, fmt.Errorf("config.yaml: Pflichtfelder fehlen: %s",
			strings.Join(miss, ", "))
	}
	return &c, nil
}

// SettingKeys = per Admin-Center (DB-Overlay) ueberschreibbare Keys.
// Nicht dabei: query.* (Reconnect-Risiko), web.listen (Bind),
// web.admin_token (nur per Regenerate-Route).
var SettingKeys = []string{
	"web.theme", "web.theme_css", "web.banner", "web.logo",
	"web.public_url", "bot.lang", "bot.token_min", "calendar.channel_name",
	"calendar.channel_desc", "calendar.admins", "calendar.planners",
	"remind.default_min", "license.warn_days", "license.expiry",
}

// applySetting setzt einen effektiven Wert live in der Config
// (Caller loest DB-Overlay vs. yaml-Default auf). Intern, damit
// Laufzeit-Mutationen nur ueber die synchronisierte Runtime laufen.
func (c *Config) applySetting(key, val string) {
	switch key {
	case "web.theme":
		if ValidTheme(val) {
			c.Web.Theme = val
			// Asset-Defaults ans neue Theme anpassen
			if banner, logo, _, ok := lookupTheme(val); ok {
				if c.Web.bannerDefault {
					c.Web.Banner = banner
				}
				if c.Web.logoDefault {
					c.Web.Logo = logo
				}
			} else if c.Web.bannerDefault {
				c.Web.Banner = "/static/banner-" + val + ".svg"
			}
		}
	case "web.theme_css":
		if val != "" {
			c.Web.ThemeCSS = val
		}
	case "web.banner":
		if val == "" {
			// "" = Theme-Default-Modus wiederherstellen
			c.Web.bannerDefault = true
			if banner, _, _, ok := lookupTheme(c.Web.Theme); ok {
				c.Web.Banner = banner
			} else {
				c.Web.Banner = "/static/banner-" + c.Web.Theme + ".svg"
			}
		} else {
			c.Web.Banner = val
			c.Web.bannerDefault = false
			if val == "none" {
				c.Web.Banner = ""
			}
		}
	case "web.logo":
		if val == "" {
			c.Web.logoDefault = true
			if _, logo, _, ok := lookupTheme(c.Web.Theme); ok {
				c.Web.Logo = logo
			} else {
				c.Web.Logo = ""
			}
		} else {
			c.Web.Logo = val
			c.Web.logoDefault = false
		}
	case "web.public_url":
		c.Web.PublicURL = val
	case "bot.lang":
		if val == "de" || val == "en" {
			c.Bot.Lang = val
		}
	case "bot.token_min":
		if n, err := strconv.Atoi(val); err == nil && n > 0 && n <= 10080 {
			c.Bot.TokenMin = n
		}
	case "calendar.channel_name":
		c.Calendar.ChannelName = val
	case "calendar.channel_desc":
		c.Calendar.ChannelDesc = val
	case "calendar.admins":
		c.Calendar.Admins = splitList(val)
	case "calendar.planners":
		c.Calendar.Planners = splitList(val)
	case "remind.default_min":
		if n, err := strconv.Atoi(val); err == nil && n > 0 && n <= 10080 {
			c.Remind.DefaultMin = n
		}
	case "web.admin_token":
		c.Web.AdminToken = val
	case "license.warn_days":
		if n, err := strconv.Atoi(val); err == nil && n >= 0 && n <= 365 {
			c.License.WarnDays = n
		}
	case "license.expiry":
		if _, err := time.Parse("2006-01-02", val); err == nil {
			c.License.Expiry = val
		}
	}
}

// Value = aktueller Wert eines Setting-Keys (fuer Admin-Formular
// + yaml-Snapshot-Anzeige). Listen kommasepariert.
func (c Config) Value(key string) string {
	switch key {
	case "web.theme":
		return c.Web.Theme
	case "web.theme_css":
		return c.Web.ThemeCSS
	case "web.banner":
		return c.Web.Banner
	case "web.logo":
		return c.Web.Logo
	case "web.public_url":
		return c.Web.PublicURL
	case "bot.lang":
		return c.Bot.Lang
	case "bot.token_min":
		return strconv.Itoa(c.Bot.TokenMin)
	case "calendar.channel_name":
		return c.Calendar.ChannelName
	case "calendar.channel_desc":
		return c.Calendar.ChannelDesc
	case "calendar.admins":
		return strings.Join(c.Calendar.Admins, ",")
	case "calendar.planners":
		return strings.Join(c.Calendar.Planners, ",")
	case "remind.default_min":
		return strconv.Itoa(c.Remind.DefaultMin)
	case "web.admin_token":
		return c.Web.AdminToken
	case "license.warn_days":
		return strconv.Itoa(c.License.WarnDays)
	case "license.expiry":
		return c.License.Expiry
	}
	return ""
}

// splitList: "a, b ,c" → [a b c] (Admins/Planners-Listen).
func splitList(s string) []string {
	var out []string
	for p := range strings.SplitSeq(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// inList: cldbid direkt genannt, Mitglied in einer "sg:N"-Gruppe,
// oder (nur wenn allowStar) "*" = jeder eingeloggte User.
// allowStar=false fuer Admins: "*" dort waere Vollzugriff fuer alle.
func inList(list []string, cldbid string, sgs []string,
	allowStar bool) bool {
	for _, a := range list {
		if a == "*" {
			if allowStar {
				return true
			}
			continue
		}
		if a == cldbid {
			return true
		}
		if strings.HasPrefix(a, "sg:") {
			for _, s := range sgs {
				if s == strings.TrimPrefix(a, "sg:") {
					return true
				}
			}
		}
	}
	return false
}

// IsAdmin = Vollzugriff (Hoster). Kein "*" hier —
// das waere Volladmin fuer jeden Eingeloggten.
func (c Config) IsAdmin(cldbid string, clientSgs []string) bool {
	return inList(c.Calendar.Admins, cldbid, clientSgs, false)
}

// IsPlanner = darf Events anlegen + eigene verwalten
// (Admins implizit eingeschlossen; "*" offen fuer alle).
func (c Config) IsPlanner(cldbid string, clientSgs []string) bool {
	return c.IsAdmin(cldbid, clientSgs) ||
		inList(c.Calendar.Planners, cldbid, clientSgs, true)
}
