package web

import (
	"io"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/lordaeron-priv/ts6-calbot/internal/config"
	"github.com/lordaeron-priv/ts6-calbot/internal/store"
)

type testBot struct{}

func (testBot) RedeemToken(string) (string, string, []string, bool) {
	return "", "", nil, false
}
func (testBot) PMUser(string, string) {}

func newTestServer(t *testing.T) (*Server, *config.Runtime, *store.Store) {
	t.Helper()
	cfg := &config.Config{}
	cfg.Bot.Name = "TestBot"
	cfg.Bot.Lang = "de"
	cfg.Bot.TokenMin = 30
	cfg.Web.Listen = "127.0.0.1:0"
	cfg.Web.AdminToken = "secret"
	cfg.Web.Theme = "wow"
	cfg.Web.ThemeCSS = "/static/style.css"
	cfg.Web.PublicURL = "http://example.test"
	cfg.Calendar.ChannelName = "Kalender"
	cfg.Calendar.ChannelDesc = "Raidkalender"
	cfg.Calendar.Admins = []string{"1"}
	cfg.Calendar.Planners = []string{"2"}
	cfg.Remind.DefaultMin = 15
	cfg.Remind.TickSec = 60
	rt := config.NewRuntime(cfg)

	st, err := store.Open(filepath.Join(t.TempDir(), "raidcal.db"))
	if err != nil {
		t.Fatalf("store open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv, err := New(rt, st, testBot{}, log)
	if err != nil {
		t.Fatalf("web New: %v", err)
	}
	return srv, rt, st
}

func TestRuntimeLanguageIsReadFromCurrentSnapshot(t *testing.T) {
	srv, rt, _ := newTestServer(t)
	r := httptest.NewRequest("GET", "/", nil)
	if got := srv.langOf(r); got != "de" {
		t.Fatalf("initial lang = %q", got)
	}
	rt.ApplySetting("bot.lang", "en")
	if got := srv.langOf(r); got != "en" {
		t.Fatalf("updated lang = %q", got)
	}
}

// TestAdminSaveConcurrentWithReaders ist vor allem fuer den
// Race-Detector gedacht: adminSave mutiert die effektive Config,
// waehrend die gleichen Render-/Rechtepfade wie im Produktivbetrieb
// parallel Snapshots lesen.
func TestAdminSaveConcurrentWithReaders(t *testing.T) {
	srv, _, _ := newTestServer(t)
	readerReq := httptest.NewRequest("GET", "/", nil)
	se := session{cldbid: "2", nick: "Planner", sgs: []string{"7"}}

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			theme := "horde"
			lang := "en"
			if i%2 == 1 {
				theme = "alliance"
				lang = "de"
			}
			for n := 0; n < 12; n++ {
				form := url.Values{
					"k_web.theme":          {theme},
					"k_web.public_url":     {"http://example.test"},
					"k_bot.lang":           {lang},
					"k_bot.token_min":      {"30"},
					"k_calendar.admins":    {"1,3"},
					"k_calendar.planners":  {"2,sg:7"},
					"k_remind.default_min": {"15"},
				}
				req := httptest.NewRequest("POST", "/admin",
					strings.NewReader(form.Encode()))
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				rec := httptest.NewRecorder()
				srv.adminSave(rec, req)
				if rec.Code != 303 {
					t.Errorf("adminSave status = %d", rec.Code)
					return
				}
			}
		}(i)
	}
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < 100; n++ {
				_ = srv.baseVM(readerReq)
				_ = srv.langOf(readerReq)
				_ = srv.canPlan(se)
				rec := httptest.NewRecorder()
				srv.writeICS(rec, readerReq, nil)
			}
		}()
	}
	wg.Wait()
}
