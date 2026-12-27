package syncui

import (
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/lordaeron-priv/ts6-calbot/internal/config"
	"github.com/lordaeron-priv/ts6-calbot/internal/query"
	"github.com/lordaeron-priv/ts6-calbot/internal/store"
)

type fakeExecer struct {
	desc        string
	topic       string
	channeledit []*query.Command
}

func (f *fakeExecer) Exec(c *query.Command) query.Result {
	ok := query.Result{OK: true}
	switch c.Name {
	case "channellist":
		ok.Rows = []map[string]string{{"cid": "2", "channel_name": "Kalender"}}
	case "channelinfo":
		ok.Rows = []map[string]string{{
			"channel_description": f.desc,
			"channel_topic":       f.topic,
		}}
	case "channeledit":
		f.channeledit = append(f.channeledit, c)
	}
	return ok
}

func cmdParam(c *query.Command, key string) (string, bool) {
	for _, p := range c.Params {
		if p[0] == key {
			return p[1], true
		}
	}
	return "", false
}

func testSync(t *testing.T, desc, topic string) (*Sync, *fakeExecer) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := &config.Config{}
	cfg.Calendar.ChannelName = "Kalender"
	cfg.Calendar.ChannelDesc = "Beschreibung"
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	fx := &fakeExecer{desc: desc, topic: topic}
	return New(config.NewRuntime(cfg), st, fx, log), fx
}

func TestRenderChannelSkipsUnchangedEdit(t *testing.T) {
	sy, fx := testSync(t, "", "")
	fx.desc = sy.buildDescription(sy.cfg.Snapshot())
	fx.topic = sy.nextLine()

	sy.RenderChannel()

	if len(fx.channeledit) != 0 {
		t.Fatalf("unveraenderter Channel wurde editiert: %d channeledit", len(fx.channeledit))
	}
}

func TestRenderChannelBatchesChangedFieldsInOneEdit(t *testing.T) {
	sy, fx := testSync(t, "alt", "alt-topic")

	sy.RenderChannel()

	if len(fx.channeledit) != 1 {
		t.Fatalf("channeledit count = %d; want 1", len(fx.channeledit))
	}
	cmd := fx.channeledit[0]
	if _, ok := cmdParam(cmd, "channel_description"); !ok {
		t.Error("channel_description fehlt im gebuendelten channeledit")
	}
	if _, ok := cmdParam(cmd, "channel_topic"); !ok {
		t.Error("channel_topic fehlt im gebuendelten channeledit")
	}
}

func TestRenderChannelEditsOnlyChangedFields(t *testing.T) {
	sy, fx := testSync(t, "", "alt-topic")
	fx.desc = sy.buildDescription(sy.cfg.Snapshot())

	sy.RenderChannel()

	if len(fx.channeledit) != 1 {
		t.Fatalf("channeledit count = %d; want 1", len(fx.channeledit))
	}
	cmd := fx.channeledit[0]
	if _, ok := cmdParam(cmd, "channel_topic"); !ok {
		t.Error("geaendertes channel_topic fehlt")
	}
	if _, ok := cmdParam(cmd, "channel_description"); ok {
		t.Error("unveraenderte channel_description wurde erneut geschrieben")
	}
}
