package licwatch

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/lordaeron-priv/ts6-calbot/internal/config"
	"github.com/lordaeron-priv/ts6-calbot/internal/query"
)

func TestParseExpiry(t *testing.T) {
	want := time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)
	for _, body := range []string{
		"The default license has its expiration date still set to February 1st, 2027",
		"the license expires on **February 1st, 2027** unless renewed",
		"license valid until 2027-02-01",
		"expires: 01.02.2027 — renew before that",
		"license expires on the 1st of February 2027",
		"licence valid through February 1, 2027",
	} {
		if got := parseExpiry(body); !got.Equal(want) {
			t.Errorf("parseExpiry(%q) = %v, want %v", body, got, want)
		}
	}
	for _, body := range []string{
		"- Updated the default license",
		"- expired API keys are refused, fixed the per IP connection count",
		"",
		"- no license changes in this release at all, see section 2026",
	} {
		if got := parseExpiry(body); !got.IsZero() {
			t.Errorf("parseExpiry(%q) = %v, want zero", body, got)
		}
	}
}

type fakeQ struct{ open bool }

func (f fakeQ) Exec(c *query.Command) query.Result {
	if c.String() == "version" {
		return query.Result{OK: true, Rows: []map[string]string{{
			"version": "6.0.0-beta15.1", "build": "1797521558",
			"platform": "Windows"}}}
	}
	return query.Result{OK: true}
}
func (f fakeQ) IsOpen() bool { return f.open }

func TestCheck(t *testing.T) {
	cfg := &config.Config{}
	cfg.License.WarnDays = 45
	cfg.License.Expiry = "2027-02-01"
	w := New(config.NewRuntime(cfg), slog.New(slog.NewTextHandler(io.Discard, nil)))

	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter,
		r *http.Request) {
		if r.Header.Get("User-Agent") == "" {
			t.Error("no User-Agent — github rejects anonymous requests")
		}
		rw.Write([]byte(`{"tag_name":"v6.0.0-beta16","body":"- new stuff",
			"html_url":"https://x/rel"}`))
	}))
	defer srv.Close()
	old := ReleasesURL
	ReleasesURL = srv.URL
	defer func() { ReleasesURL = old }()

	if w.Status() != nil {
		t.Fatal("status before first check should be nil")
	}
	w.check(context.Background(), fakeQ{open: true})
	st := w.Status()
	if st == nil {
		t.Fatal("no status after check")
	}
	if st.ServerVer != "6.0.0-beta15.1" || st.ServerBuild != "1797521558" {
		t.Errorf("server fields: %+v", st)
	}
	if !st.Outdated || st.LatestTag != "v6.0.0-beta16" {
		t.Errorf("expected outdated vs v6.0.0-beta16: %+v", st)
	}
	// notes carry no date → config fallback supplies 2027-02-01
	if st.Source != "config" || st.ExpiryStr() != "2027-02-01" {
		t.Errorf("expected config fallback expiry: %+v", st)
	}
	if st.Expired || st.DaysLeft < 30 {
		t.Errorf("days left off: %+v", st)
	}
}

func TestCheckFetchErrFallback(t *testing.T) {
	cfg := &config.Config{}
	cfg.License.WarnDays = 45
	cfg.License.Expiry = "2020-01-01" // long past → expired
	w := New(config.NewRuntime(cfg), slog.New(slog.NewTextHandler(io.Discard, nil)))

	srv := httptest.NewServer(http.HandlerFunc(
		func(rw http.ResponseWriter, r *http.Request) {
			rw.WriteHeader(http.StatusInternalServerError)
		}))
	defer srv.Close()
	old := ReleasesURL
	ReleasesURL = srv.URL
	defer func() { ReleasesURL = old }()

	w.check(context.Background(), fakeQ{open: true})
	st := w.Status()
	if st.FetchErr == "" {
		t.Error("expected fetch error")
	}
	if st.Source != "config" || !st.Expired {
		t.Errorf("expected expired via config fallback: %+v", st)
	}
}
