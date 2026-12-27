package bot

import (
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lordaeron-priv/ts6-calbot/internal/config"
	"github.com/lordaeron-priv/ts6-calbot/internal/store"
)

func tmpBot(t *testing.T) *Bot {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	cfg := &config.Config{}
	cfg.Bot.Lang = "de"
	cfg.Remind.DefaultMin = 15
	return New(config.NewRuntime(cfg), s, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestParseRole(t *testing.T) {
	for in, want := range map[string]string{
		"tank": "tank", "t": "tank", "TANK": "tank",
		"heal": "heal", "heiler": "heal", "h": "heal",
		"dps": "dps", "dd": "dps",
	} {
		if got := parseRole([]string{in}); got != want {
			t.Errorf("parseRole(%q) = %q; want %q", in, got, want)
		}
	}
	if got := parseRole(nil); got != "" {
		t.Errorf("parseRole(nil) = %q; want \"\"", got)
	}
	if got := parseRole([]string{"krieger"}); got != "" {
		t.Errorf("parseRole(krieger) = %q; Rolle != Klasse", got)
	}
}

func TestParseRoleClass(t *testing.T) {
	// freie Reihenfolge: Klasse vor Rolle, Rest bleibt erhalten
	role, class, rest := parseRoleClass([]string{"krieger", "tank", "afk", "21"})
	if role != "tank" || class != "warrior" ||
		strings.Join(rest, " ") != "afk 21" {
		t.Errorf("got %q/%q/%v", role, class, rest)
	}
	// nur Klasse
	role, class, _ = parseRoleClass([]string{"pala"})
	if role != "" || class != "paladin" {
		t.Errorf("pala: got %q/%q", role, class)
	}
	// Rolle vor Klasse
	role, class, _ = parseRoleClass([]string{"heal", "priester"})
	if role != "heal" || class != "priest" {
		t.Errorf("heal priester: got %q/%q", role, class)
	}
	// nichts Passendes → alles Rest
	role, class, rest = parseRoleClass([]string{"komme", "spaeter"})
	if role != "" || class != "" || len(rest) != 2 {
		t.Errorf("got %q/%q/%v", role, class, rest)
	}
	// Rolle wird nicht doppelt gefressen (erste gewinnt)
	role, _, rest = parseRoleClass([]string{"tank", "dps"})
	if role != "tank" || strings.Join(rest, " ") != "dps" {
		t.Errorf("tank dps: got %q/%v", role, rest)
	}
}

func TestCmdAdd(t *testing.T) {
	b := tmpBot(t)
	out := b.cmdAdd(strings.Fields("Testraid|2030-06-15 20:00|120"), "1")
	if !strings.HasPrefix(out, "Event #") {
		t.Fatalf("cmdAdd: %q", out)
	}
	evs, err := b.st.ListEvents(time.Now().Unix()-60, true)
	if err != nil || len(evs) != 1 || evs[0].Title != "Testraid" ||
		evs[0].DurationMin != 120 {
		t.Fatalf("Event: %+v err=%v", evs, err)
	}
	// Serie: |7|3 → 3 Termine, added_series-Antwort
	out = b.cmdAdd(strings.Fields("Wochenraid|2030-06-15 20:00|60|Beschr|7|3"), "1")
	if !strings.HasPrefix(out, "Serie angelegt") {
		t.Fatalf("Serie: %q", out)
	}
	evs, _ = b.st.ListEvents(time.Now().Unix()-60, true)
	if len(evs) != 1+3 {
		t.Fatalf("Serie: %d Events; want 4", len(evs))
	}
	// Fehlpfade
	for _, in := range []string{
		"|2030-01-01 20:00|60", // leerer Titel
		"X|kein-datum|60",
		"X|2030-01-01 20:00|0", // Dauer <= 0
		"X|2030-01-01 20:00",   // zu wenig Teile
	} {
		if got := b.cmdAdd(strings.Fields(in), "1"); !strings.HasPrefix(got, "Syntax") {
			t.Errorf("cmdAdd(%q) = %q; want usage", in, got)
		}
	}
	// every ungueltig (5) → Einzeltermin, nicht Serie
	out = b.cmdAdd(strings.Fields("Solo|2030-06-16 20:00|60||5|9"), "1")
	if !strings.HasPrefix(out, "Event #") {
		t.Errorf("every=5: %q; want Einzel-Event", out)
	}
}

func TestCmdPoll(t *testing.T) {
	b := tmpBot(t)
	out := b.cmdPoll(strings.Fields(
		"Raidtag|2030-06-15 20:00|2030-06-16 20:00|2030-06-17 20:00"), "1")
	if !strings.HasPrefix(out, "Umfrage #") {
		t.Fatalf("cmdPoll: %q", out)
	}
	// <2 Optionen → usage
	for _, in := range []string{
		"|2030-01-01 20:00|2030-01-02 20:00", // leerer Titel
		"Nur Eins|2030-01-01 20:00",
		"Titel|kein-datum|2030-01-02 20:00",
	} {
		if got := b.cmdPoll(strings.Fields(in), "1"); !strings.HasPrefix(got, "Syntax") {
			t.Errorf("cmdPoll(%q) = %q; want usage", in, got)
		}
	}
}
