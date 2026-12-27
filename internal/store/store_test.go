package store

import (
	"path/filepath"
	"testing"
	"time"
)

func tmpStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestCreateSeries(t *testing.T) {
	s := tmpStore(t)
	e := &Event{Title: "Wochenraid", StartTS: time.Now().Unix(),
		DurationMin: 60, RemindMin: 15}
	id, err := s.CreateSeries(e, 7, 4)
	if err != nil {
		t.Fatalf("CreateSeries: %v", err)
	}
	root, _ := s.GetEvent(id)
	if root.SeriesID != id || root.SeriesIdx != 0 {
		t.Fatalf("Root: series_id=%d idx=%d, want %d/0",
			root.SeriesID, root.SeriesIdx, id)
	}
	evs, _ := s.ListEvents(0, false)
	if len(evs) != 4 {
		t.Fatalf("got %d events, want 4", len(evs))
	}
	for i, ev := range evs {
		want := time.Unix(e.StartTS, 0).Local().
			AddDate(0, 0, 7*i).Unix()
		if ev.StartTS != want {
			t.Fatalf("idx %d: start %d, want %d", i, ev.StartTS, want)
		}
		if ev.SeriesID != id || ev.SeriesIdx != i {
			t.Fatalf("idx %d: series %d/%d", i, ev.SeriesID, ev.SeriesIdx)
		}
	}
}

func TestCreateSeriesSingle(t *testing.T) {
	s := tmpStore(t)
	e := &Event{Title: "Einmal", StartTS: time.Now().Unix()}
	id, err := s.CreateSeries(e, 0, 0)
	if err != nil {
		t.Fatalf("CreateSeries: %v", err)
	}
	ev, _ := s.GetEvent(id)
	if ev.SeriesID != 0 {
		t.Fatalf("Einzel-Event hat series_id=%d", ev.SeriesID)
	}
}

func TestSoftres(t *testing.T) {
	s := tmpStore(t)
	e := &Event{Title: "SR-Raid", StartTS: time.Now().Unix(),
		DurationMin: 60, RemindMin: 15}
	id, err := s.CreateSeries(e, 7, 3)
	if err != nil {
		t.Fatalf("CreateSeries: %v", err)
	}
	// Link aufs Root setzen, Kinder bekommen eigene IDs.
	if err := s.SetSoftres(id, "aaaaAAAA", "tok1"); err != nil {
		t.Fatalf("SetSoftres: %v", err)
	}
	evs, err := s.SeriesEvents(id)
	if err != nil || len(evs) != 3 {
		t.Fatalf("SeriesEvents: n=%d err=%v", len(evs), err)
	}
	if evs[0].SoftresID != "aaaaAAAA" || evs[0].SoftresAdmin != "tok1" {
		t.Fatalf("root softres: %q/%q", evs[0].SoftresID, evs[0].SoftresAdmin)
	}
	if evs[1].SoftresID != "" {
		t.Fatalf("child erbte softres: %q", evs[1].SoftresID)
	}
	// Loeschen via leere Werte (Edit-Pfad).
	if err := s.SetSoftres(id, "", ""); err != nil {
		t.Fatalf("SetSoftres clear: %v", err)
	}
	ev, _ := s.GetEvent(id)
	if ev.SoftresID != "" {
		t.Fatalf("softres nicht geloescht: %q", ev.SoftresID)
	}
}

func TestRSVPClass(t *testing.T) {
	s := tmpStore(t)
	e := &Event{Title: "R", StartTS: time.Now().Unix(), DurationMin: 60}
	id, err := s.CreateSeries(e, 0, 0)
	if err != nil {
		t.Fatalf("CreateSeries: %v", err)
	}
	// mit Klasse anmelden
	if err := s.SetRSVP(&RSVP{EventID: id, Cldbid: "7", Name: "N",
		State: "yes", Role: "heal", Class: "priest", Status: "confirmed",
		UpdatedTS: time.Now().Unix()}); err != nil {
		t.Fatalf("SetRSVP: %v", err)
	}
	r, err := s.GetRSVP(id, "7")
	if err != nil || r == nil {
		t.Fatalf("GetRSVP: %v", err)
	}
	if r.Class != "priest" {
		t.Fatalf("Class = %q, want priest", r.Class)
	}
	// Klasse beim Re-RSVP aendern (Upsert)
	if err := s.SetRSVP(&RSVP{EventID: id, Cldbid: "7", Name: "N",
		State: "yes", Role: "dps", Class: "mage", Status: "confirmed",
		UpdatedTS: time.Now().Unix()}); err != nil {
		t.Fatalf("SetRSVP2: %v", err)
	}
	r, _ = s.GetRSVP(id, "7")
	if r.Class != "mage" || r.Role != "dps" {
		t.Fatalf("nach Upsert: %s/%s", r.Class, r.Role)
	}
	list, _ := s.ListRSVPs(id)
	if len(list) != 1 || list[0].Class != "mage" {
		t.Fatalf("ListRSVPs: %+v", list)
	}
}

func TestCancelSeries(t *testing.T) {
	s := tmpStore(t)
	e := &Event{Title: "S", StartTS: time.Now().Unix(), DurationMin: 60}
	id, _ := s.CreateSeries(e, 7, 3)
	if err := s.CancelSeries(id); err != nil {
		t.Fatalf("CancelSeries: %v", err)
	}
	evs, _ := s.ListEvents(0, false)
	if len(evs) != 0 {
		t.Fatalf("noch %d offene Events", len(evs))
	}
}

func TestPollLifecycle(t *testing.T) {
	s := tmpStore(t)
	p := &Poll{Title: "Wann?", CreatedBy: "5", CreatedTS: time.Now().Unix()}
	t1 := time.Now().Add(24 * time.Hour).Unix()
	t2 := time.Now().Add(48 * time.Hour).Unix()
	pid, err := s.CreatePoll(p, []int64{t2, t1}) // unsortiert
	if err != nil {
		t.Fatalf("CreatePoll: %v", err)
	}
	opts, err := s.ListPollOptions(pid)
	if err != nil || len(opts) != 2 {
		t.Fatalf("options: %v / %d", err, len(opts))
	}
	if opts[0].StartTS != t1 {
		t.Fatalf("Optionen nicht chronologisch")
	}
	// Voten: zwei Optionen, dann eine abwaehlen (SetPollVotes ersetzt)
	if err := s.SetPollVotes(pid, "42", "Nick",
		[]int64{opts[0].ID, opts[1].ID}); err != nil {
		t.Fatalf("SetPollVotes: %v", err)
	}
	if err := s.SetPollVotes(pid, "42", "Nick",
		[]int64{opts[0].ID}); err != nil {
		t.Fatalf("SetPollVotes ersetzen: %v", err)
	}
	votes, _ := s.ListPollVotes(pid)
	if len(votes) != 1 || votes[0].OptionID != opts[0].ID ||
		votes[0].Cldbid != "42" {
		t.Fatalf("votes: %+v", votes)
	}
	// Fremder User stimmt separat
	s.SetPollVotes(pid, "7", "Anderer", []int64{opts[0].ID})
	votes, _ = s.ListPollVotes(pid)
	if len(votes) != 2 {
		t.Fatalf("votes nach zweitem User: %d", len(votes))
	}
	// Schliessen + Reopen
	if err := s.SetPollState(pid, "closed"); err != nil {
		t.Fatalf("close: %v", err)
	}
	got, _ := s.GetPoll(pid)
	if got.State != "closed" {
		t.Fatalf("state=%s", got.State)
	}
}

func TestSetSettingsBatch(t *testing.T) {
	s := tmpStore(t)
	if err := s.SetSettings(map[string]string{
		"bot.lang":       "en",
		"web.public_url": "http://example.test",
	}); err != nil {
		t.Fatalf("SetSettings: %v", err)
	}
	ov, err := s.AllSettings()
	if err != nil {
		t.Fatalf("AllSettings: %v", err)
	}
	if ov["bot.lang"] != "en" || ov["web.public_url"] != "http://example.test" {
		t.Fatalf("overlay = %#v", ov)
	}
	if err := s.SetSettings(map[string]string{"bot.lang": ""}); err != nil {
		t.Fatalf("SetSettings delete: %v", err)
	}
	ov, _ = s.AllSettings()
	if _, ok := ov["bot.lang"]; ok {
		t.Fatalf("bot.lang overlay wurde nicht geloescht: %#v", ov)
	}
	if ov["web.public_url"] != "http://example.test" {
		t.Fatalf("unabhaengiger overlay-Wert veraendert: %#v", ov)
	}
}
