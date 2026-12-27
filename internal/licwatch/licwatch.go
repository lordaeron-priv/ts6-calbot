// Package licwatch — daily watchdog for the TS6 beta license and
// upstream server releases.
//
// The beta license expiry is NOT exposed via ServerQuery (verified on
// 6.0.0-beta15.1: instanceinfo/hostinfo/serverinfo carry no license
// fields and no license* commands exist). Sources used instead:
//   - latest release tag + notes via the public GitHub API
//   - fallback expiry from config (license.expiry) when the release
//     notes carry no explicit date — currently they only say
//     "Updated the default license" without a date
package licwatch

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/lordaeron-priv/ts6-calbot/internal/config"
	"github.com/lordaeron-priv/ts6-calbot/internal/query"
)

// ReleasesURL — GitHub API endpoint for the latest upstream release
// (var for tests).
var ReleasesURL = "https://api.github.com/repos/teamspeak/teamspeak6-server/releases/latest"

// Interval between checks.
var Interval = 24 * time.Hour

// Execer — minimal query facade (session.Session satisfies it).
type Execer interface {
	Exec(*query.Command) query.Result
	IsOpen() bool
}

// Status — immutable snapshot of the last check (read by the web UI).
type Status struct {
	CheckedAt   time.Time
	ServerVer   string    // running version, e.g. "6.0.0-beta15.1"
	ServerBuild string    // running build
	LatestTag   string    // upstream tag, e.g. "v6.0.0-beta15.1"
	ReleaseURL  string    // link to the release notes
	Outdated    bool      // running version != latest tag
	Expiry      time.Time // license expiry (zero = unknown)
	DaysLeft    int       // days until end of the expiry day
	Expired     bool
	ExpirySoon  bool
	FetchErr    string // upstream fetch failed (status may still carry config data)
	Source      string // "github" | "config"
}

// ExpiryStr — "2006-01-02" or "" when unknown.
func (s Status) ExpiryStr() string {
	if s.Expiry.IsZero() {
		return ""
	}
	return s.Expiry.Format("2006-01-02")
}

// Watcher runs the periodic check and keeps the latest Status.
type Watcher struct {
	cfg *config.Runtime
	log *slog.Logger
	hc  *http.Client
	cur atomic.Value // stores Status
}

func New(cfg *config.Runtime, log *slog.Logger) *Watcher {
	return &Watcher{cfg: cfg, log: log,
		hc: &http.Client{Timeout: 15 * time.Second}}
}

// Status = snapshot of the last check, nil until the first one ran.
func (w *Watcher) Status() *Status {
	if v := w.cur.Load(); v != nil {
		s := v.(Status)
		return &s
	}
	return nil
}

// Run — blocking loop: checks as soon as the query session is up,
// retries every 5 min until the first success, then every Interval.
func (w *Watcher) Run(ctx context.Context, q Execer) {
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	last := time.Time{}
	for {
		if q.IsOpen() && time.Since(last) >= Interval {
			w.check(ctx, q)
			last = time.Now()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (w *Watcher) check(ctx context.Context, q Execer) {
	st := Status{CheckedAt: time.Now()}
	if r := q.Exec(query.Raw("version")); r.OK && len(r.Rows) > 0 {
		st.ServerVer = r.Rows[0]["version"]
		st.ServerBuild = r.Rows[0]["build"]
	}
	if tag, body, url, err := w.fetchLatest(ctx); err != nil {
		st.FetchErr = err.Error()
	} else {
		st.LatestTag, st.ReleaseURL = tag, url
		st.Outdated = st.ServerVer != "" &&
			strings.TrimPrefix(tag, "v") != st.ServerVer
		if exp := parseExpiry(body); !exp.IsZero() {
			st.Expiry, st.Source = exp, "github"
		}
	}
	// Config fallback — authoritative while upstream notes carry no date.
	lic := w.cfg.Snapshot().License
	if st.Expiry.IsZero() {
		if exp, err := time.Parse("2006-01-02",
			lic.Expiry); err == nil {
			st.Expiry, st.Source = exp, "config"
		}
	}
	if !st.Expiry.IsZero() {
		end := st.Expiry.Add(24 * time.Hour) // expiry day counts in full
		st.DaysLeft = int(time.Until(end).Hours() / 24)
		st.Expired = time.Now().After(end)
		st.ExpirySoon = !st.Expired && st.DaysLeft <= lic.WarnDays
	}
	w.cur.Store(st)

	switch {
	case st.Expired:
		w.log.Error("TS6 beta license EXPIRED — server needs an update",
			"expiry", st.ExpiryStr(), "source", st.Source)
	case st.ExpirySoon:
		w.log.Warn("TS6 beta license expires soon",
			"days", st.DaysLeft, "expiry", st.ExpiryStr(),
			"source", st.Source)
	}
	if st.Outdated {
		w.log.Warn("new TS6 server release available",
			"running", st.ServerVer, "latest", st.LatestTag)
	}
	if st.FetchErr != "" {
		w.log.Warn("upstream release check failed", "err", st.FetchErr)
	}
	w.log.Info("license check done", "version", st.ServerVer,
		"latest", st.LatestTag, "expiry", st.ExpiryStr(),
		"days", st.DaysLeft, "source", st.Source)
}

// fetchLatest — tag + release notes of the newest upstream release.
func (w *Watcher) fetchLatest(ctx context.Context) (tag, body, url string,
	err error) {
	req, err := http.NewRequestWithContext(ctx, "GET", ReleasesURL, nil)
	if err != nil {
		return "", "", "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "ts6-calbot")
	resp, err := w.hc.Do(req)
	if err != nil {
		return "", "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", "", fmt.Errorf("github api: %s", resp.Status)
	}
	var rel struct {
		TagName string `json:"tag_name"`
		Body    string `json:"body"`
		HTMLURL string `json:"html_url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return "", "", "", err
	}
	if rel.TagName == "" {
		return "", "", "", fmt.Errorf("github api: empty tag_name")
	}
	return rel.TagName, rel.Body, rel.HTMLURL, nil
}

// licRe — keyword that marks a license/expiry mention.
var licRe = regexp.MustCompile(`(?i)expir|licen`)

const monthNames = `January|February|March|April|May|June|July|August|` +
	`September|October|November|December`

// dateRes — date notations expected in upstream release notes.
var dateRes = []*regexp.Regexp{
	regexp.MustCompile(`\b20\d\d-\d{1,2}-\d{1,2}\b`), // ISO
	regexp.MustCompile(`(?i)\b(?:` + monthNames +
		`)\s+\d{1,2}(?:st|nd|rd|th)?\s*,?\s*20\d\d\b`), // "February 1st, 2027"
	regexp.MustCompile(`(?i)\b\d{1,2}(?:st|nd|rd|th)?\s+(?:of\s+)?(?:` +
		monthNames + `)\s*,?\s*20\d\d\b`), // "1st of February 2027"
	regexp.MustCompile(`\b\d{1,2}\.\d{1,2}\.20\d\d\b`), // "01.02.2027"
}

// parseExpiry — best-effort: first date mentioned after a license/expiry
// keyword (dates usually follow it: "expires on February 1st, 2027").
// Zero when the notes carry no explicit date.
func parseExpiry(body string) time.Time {
	for _, loc := range licRe.FindAllStringIndex(body, -1) {
		end := loc[1] + 160
		if end > len(body) {
			end = len(body)
		}
		win := body[loc[1]:end]
		best, bestAt := time.Time{}, len(win)
		for _, re := range dateRes {
			for _, m := range re.FindAllStringIndex(win, -1) {
				if m[0] < bestAt {
					if t := parseDate(win[m[0]:m[1]]); !t.IsZero() {
						best, bestAt = t, m[0]
					}
				}
			}
		}
		if !best.IsZero() {
			return best
		}
	}
	return time.Time{}
}

var ordRe = regexp.MustCompile(`(\d)(?:st|nd|rd|th)`)

// parseDate — normalize one matched date string and parse it.
func parseDate(s string) time.Time {
	s = strings.ReplaceAll(ordRe.ReplaceAllString(s, "$1"), ",", " ")
	s = strings.Join(strings.Fields(
		strings.ReplaceAll(s, " of ", " ")), " ")
	for _, l := range []string{
		"2006-01-02", "January 2 2006", "2 January 2006",
		"02.01.2006", "2.1.2006",
	} {
		if t, err := time.Parse(l, s); err == nil {
			return t
		}
	}
	return time.Time{}
}
