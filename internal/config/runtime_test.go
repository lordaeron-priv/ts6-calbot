package config

import (
	"sync"
	"testing"
)

func TestRuntimeSnapshotAndApply(t *testing.T) {
	cfg := &Config{}
	cfg.Bot.Lang = "de"
	cfg.Web.PublicURL = "http://old"
	cfg.Calendar.Planners = []string{"42"}
	rt := NewRuntime(cfg)
	cfg.Calendar.Planners[0] = "veraendert"

	rt.ApplySetting("bot.lang", "en")
	rt.ApplySetting("web.public_url", "http://new")
	snap := rt.Snapshot()
	if snap.Bot.Lang != "en" || snap.Web.PublicURL != "http://new" {
		t.Fatalf("snapshot = %+v", snap)
	}
	if cfg.Bot.Lang != "de" || cfg.Web.PublicURL != "http://old" {
		t.Fatal("NewRuntime muss die initiale Config kopieren, nicht teilen")
	}
	if rt.Snapshot().Calendar.Planners[0] != "42" {
		t.Fatal("NewRuntime muss Listen der initialen Config kopieren")
	}
	snap.Calendar.Planners[0] = "lokal"
	if rt.Snapshot().Calendar.Planners[0] != "42" {
		t.Fatal("Snapshot muss Listen unabhaengig kopieren")
	}
}

func TestRuntimeConcurrentAccess(t *testing.T) {
	cfg := &Config{}
	cfg.Bot.Lang = "de"
	cfg.Calendar.Planners = []string{"42"}
	rt := NewRuntime(cfg)

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			lang := "de"
			if i%2 == 1 {
				lang = "en"
			}
			for n := 0; n < 100; n++ {
				rt.ApplySetting("bot.lang", lang)
				rt.ApplySetting("calendar.planners", "42,sg:7")
			}
		}(i)
	}
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < 200; n++ {
				snap := rt.Snapshot()
				_ = snap.Bot.Lang
				_ = snap.IsPlanner("42", nil)
				_, _ = snap.ThemeLook(snap.Web.Theme)
			}
		}()
	}
	wg.Wait()
}
