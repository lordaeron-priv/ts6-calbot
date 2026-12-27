package syncui

import (
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/lordaeron-priv/ts6-calbot/internal/config"
	"github.com/lordaeron-priv/ts6-calbot/internal/query"
	"github.com/lordaeron-priv/ts6-calbot/internal/store"
)

type execGate struct {
	once    sync.Once
	entered chan struct{}
	release chan struct{}
}

type fakeExecer struct {
	mu          sync.Mutex
	desc        string
	topic       string
	channeledit []*query.Command
	listCalls   int
	gate        *execGate
}

func (f *fakeExecer) Exec(c *query.Command) query.Result {
	if c.Name == "channellist" && f.gate != nil {
		f.gate.once.Do(func() { close(f.gate.entered) })
		<-f.gate.release
	}
	ok := query.Result{OK: true}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch c.Name {
	case "channellist":
		f.listCalls++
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

func (f *fakeExecer) editCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.channeledit)
}

func (f *fakeExecer) editAt(i int) *query.Command {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.channeledit[i]
}

func (f *fakeExecer) channellistCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.listCalls
}

type closedExecer struct{ inner Execer }

func (c closedExecer) Exec(cmd *query.Command) query.Result { return c.inner.Exec(cmd) }
func (closedExecer) IsOpen() bool                           { return false }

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

func renderActive(sy *Sync) bool {
	sy.trigMu.Lock()
	defer sy.trigMu.Unlock()
	return sy.renderActive
}

func TestRenderChannelSkipsUnchangedEdit(t *testing.T) {
	sy, fx := testSync(t, "", "")
	fx.desc = sy.buildDescription(sy.cfg.Snapshot())
	fx.topic = sy.nextLine()

	sy.RenderChannel()

	if fx.editCount() != 0 {
		t.Fatalf("unveraenderter Channel wurde editiert: %d channeledit", fx.editCount())
	}
}

func TestRenderChannelBatchesChangedFieldsInOneEdit(t *testing.T) {
	sy, fx := testSync(t, "alt", "alt-topic")

	sy.RenderChannel()

	if fx.editCount() != 1 {
		t.Fatalf("channeledit count = %d; want 1", fx.editCount())
	}
	cmd := fx.editAt(0)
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

	if fx.editCount() != 1 {
		t.Fatalf("channeledit count = %d; want 1", fx.editCount())
	}
	cmd := fx.editAt(0)
	if _, ok := cmdParam(cmd, "channel_topic"); !ok {
		t.Error("geaendertes channel_topic fehlt")
	}
	if _, ok := cmdParam(cmd, "channel_description"); ok {
		t.Error("unveraenderte channel_description wurde erneut geschrieben")
	}
}

func TestRenderChannelSkipsClosedQuery(t *testing.T) {
	sy, fx := testSync(t, "", "")
	sy.q = closedExecer{inner: fx}

	sy.RenderChannel()

	if got := fx.channellistCalls(); got != 0 {
		t.Fatalf("geschlossene Query wurde benutzt: %d channellist", got)
	}
	if got := fx.editCount(); got != 0 {
		t.Fatalf("geschlossene Query erzeugte %d channeledit", got)
	}
}

func TestRequestRenderCoalescesBurst(t *testing.T) {
	sy, fx := testSync(t, "", "")
	gate := &execGate{entered: make(chan struct{}), release: make(chan struct{})}
	fx.gate = gate

	sy.RequestRender()
	select {
	case <-gate.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("erster Renderlauf startete nicht")
	}
	for i := 0; i < 20; i++ {
		sy.RequestRender()
	}
	close(gate.release)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if fx.channellistCalls() >= 2 && !renderActive(sy) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if renderActive(sy) {
		t.Fatal("Render-Worker blieb aktiv")
	}
	if got := fx.channellistCalls(); got != 2 {
		t.Fatalf("channellist calls = %d; want 2 (Initial + ein koaleszierter Nachlauf)", got)
	}
}
