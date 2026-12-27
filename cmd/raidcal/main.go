// raidcal — Raid-/Event-Kalender-Bot fuer TeamSpeak 6.
//
// Eigenstaendiger Service auf reiner ServerQuery-Basis (SSH).
// Kein Server-/Client-Plugin, keine Client-Modifikation.
package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/lordaeron-priv/ts6-calbot/internal/bot"
	"github.com/lordaeron-priv/ts6-calbot/internal/config"
	"github.com/lordaeron-priv/ts6-calbot/internal/licwatch"
	"github.com/lordaeron-priv/ts6-calbot/internal/remind"
	"github.com/lordaeron-priv/ts6-calbot/internal/session"
	"github.com/lordaeron-priv/ts6-calbot/internal/store"
	"github.com/lordaeron-priv/ts6-calbot/internal/syncui"
	"github.com/lordaeron-priv/ts6-calbot/internal/web"
)

func main() {
	cfgPath := flag.String("config", "config.yaml", "Pfad zur config.yaml")
	dbg := flag.Bool("debug", false, "Debug-Logging (inkl. Query-Rohzeilen)")
	flag.Parse()

	lvl := slog.LevelInfo
	if *dbg {
		lvl = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr,
		&slog.HandlerOptions{Level: lvl}))

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Error("config", "err", err)
		os.Exit(1)
	}
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		log.Error("db", "err", err)
		os.Exit(1)
	}
	defer st.Close()

	// Verdrahtung
	rc := config.NewRuntime(cfg)
	sess := session.New(rc, log)
	sy := syncui.New(rc, st, sess, log)
	b := bot.New(rc, st, sess, log)
	sess.NotifyFunc = func(name string, props map[string]string) {
		if name == "notifytextmessage" {
			b.HandleTextMessage(props)
		}
	}
	trigger := func() { sy.RenderChannel() }
	b.OnChange = trigger
	sess.ConnectedFunc = trigger

	webSrv, err := web.New(rc, st, b, log)
	if err != nil {
		log.Error("web", "err", err)
		os.Exit(1)
	}
	webSrv.OnChange = trigger

	ctx, stop := signal.NotifyContext(context.Background(),
		os.Interrupt, syscall.SIGTERM)
	defer stop()

	go sess.Run(ctx)
	if cfg.Web.Listen != "" {
		go func() {
			if err := webSrv.Run(); err != nil {
				log.Error("web", "err", err)
			}
		}()
	}
	rem := remind.New(rc, st, sess, sy, log)
	go rem.Run()

	// License/upstream watchdog: warns before the beta license expires
	// and when new TS6 server releases appear (daily; status in /admin).
	lw := licwatch.New(rc, log)
	webSrv.LicStatus = lw.Status
	go lw.Run(ctx, sess)

	log.Info("raidcal laeuft", "db", cfg.DBPath)
	<-ctx.Done()
	log.Info("shutdown")
	rem.Stop()
}
