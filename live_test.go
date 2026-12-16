package iridiumlaravel

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/event"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/schema"

	"github.com/goiridium/iridium/network/sse"

	"github.com/goiridium/iridium-laravel/internal/relay"
	"github.com/goiridium/iridium-laravel/iridiumtest"
)

// note is a model the live tests write.
type note struct {
	ID        int64     `json:"id"`
	Title     string    `json:"title"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

var notesTable = db.Migration{Name: "2026_01_01_000000_create_notes_table", Run: func(ctx context.Context) error {
	return schema.Create(ctx, "notes", func(table *schema.Blueprint) {
		table.ID()
		table.String("title")
		table.Timestamps()
	})
}}

func noteKey(n note) string { return strconv.FormatInt(n.ID, 10) }

// liveClient returns a client for an app that serves plugin, with the notes
// table and listeners.
func liveClient(t *testing.T, plugin *Plugin, listeners ...laravel.Listener) *laraveltest.Client {
	t.Helper()
	return iridiumtest.New(t, laravel.Options{
		Packages:   []laravel.Package{plugin},
		Migrations: []db.Migration{notesTable},
		Listeners:  listeners,
	}, laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite:storage/test.sqlite"}))
}

// broadcasts collects what Iridium's broker sends.
type broadcasts struct {
	mu  sync.Mutex
	got []sse.Envelope
}

func (b *broadcasts) add(e sse.Envelope) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.got = append(b.got, e)
}

// take returns what was sent since the last take, summarized.
func (b *broadcasts) take() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	got := b.got
	b.got = nil
	return summarize(got)
}

// capture collects what Iridium's broker sends while the test runs.
func capture(t *testing.T) *broadcasts {
	t.Helper()
	got := &broadcasts{}
	b := processBroker()
	if b == nil {
		t.Fatal("capture needs the process's Iridium app: build it first")
	}
	b.Relay(got.add)
	t.Cleanup(func() { b.Relay(nil) })
	return got
}

// summarize describes each message as "panel event [prefix] [record ID]".
func summarize(envelopes []sse.Envelope) []string {
	out := []string{}
	for _, e := range envelopes {
		var m struct {
			Type    string `json:"type"`
			Payload struct {
				Prefix    string `json:"prefix"`
				EventName string `json:"eventName"`
				RecordID  string `json:"recordId"`
				Detail    struct {
					RecordID string `json:"recordId"`
				} `json:"detail"`
			} `json:"payload"`
		}
		_ = json.Unmarshal([]byte(e.Content), &m)
		parts := []string{e.Panel, m.Type, m.Payload.Prefix, m.Payload.EventName, m.Payload.RecordID, m.Payload.Detail.RecordID}
		out = append(out, strings.Join(slices.DeleteFunc(parts[1:], func(s string) bool { return s == "" }), " "))
		if e.Panel != "" {
			out[len(out)-1] = e.Panel + " " + out[len(out)-1]
		}
	}
	return out
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestParseFEID(t *testing.T) {
	for _, c := range []struct {
		in, panel, feid string
		prefix          bool
	}{
		{"posts", "", "posts", false},
		{"posts-*", "", "posts-", true},
		{"/admin/posts", "/admin", "posts", false},
		{"admin/posts-*", "/admin", "posts-", true},
		{"/office/admin/posts", "/office/admin", "posts", false},
		{"/admin/", "/admin", "", false},
	} {
		panel, feid, prefix := parseFEID(c.in)
		if panel != c.panel || feid != c.feid || prefix != c.prefix {
			t.Errorf("parseFEID(%q) = %q, %q, %v; want %q, %q, %v", c.in, panel, feid, prefix, c.panel, c.feid, c.prefix)
		}
	}
}

// A model written through Laravel's model functions refreshes what Live
// names, once the write commits.
func TestLiveRefreshesOnEveryCommittedWrite(t *testing.T) {
	client := liveClient(t, New(AdminApp), Live[note]("notes", "/admin/note-*")...)
	ctx := client.Context()
	got := capture(t)
	want := []string{"sync-notes", "/admin fe-sync-prefix note-"}
	expect := func(step string) {
		t.Helper()
		if g := got.take(); !slices.Equal(g, want) {
			t.Errorf("%s sent %q, want %q", step, g, want)
		}
	}

	n := note{Title: "first"}
	must(t, model.Create(ctx, &n))
	expect("creating a note")
	must(t, model.Update(ctx, &n, db.Values{"title": "second"}))
	expect("updating it")
	must(t, model.Delete(ctx, &n))
	expect("deleting it")

	must(t, db.Transaction(ctx, func(ctx context.Context) error {
		must(t, model.Create(ctx, &note{Title: "in a transaction"}))
		if g := got.take(); len(g) != 0 {
			t.Errorf("sent %q before the transaction committed", g)
		}
		return nil
	}))
	expect("committing a transaction")
	_ = db.Transaction(ctx, func(ctx context.Context) error {
		must(t, model.Create(ctx, &note{Title: "rolled back"}))
		return errors.New("roll back")
	})
	if g := got.take(); len(g) != 0 {
		t.Errorf("a rolled back write sent %q", g)
	}
	client.AssertNothingReported()
}

// Track warns the forms editing a record of changes made outside Iridium's
// requests, whose forms warn their own editors, and of every delete.
func TestTrackWarnsOfChangesMadeOutsideIridium(t *testing.T) {
	client := liveClient(t, New(AdminApp), append(Track[note]("note", noteKey), Track[note]("/admin/notes-*", noteKey)...)...)
	ctx := client.Context()
	got := capture(t)

	n := note{Title: "first"}
	must(t, model.Create(ctx, &n))
	if g := got.take(); len(g) != 0 {
		t.Errorf("creating a note warned %q", g)
	}
	id := noteKey(n)
	must(t, model.Update(ctx, &n, db.Values{"title": "second"}))
	if g, want := got.take(), []string{"record-changed-note " + id, "/admin fe-event-prefix notes- record-changed " + id}; !slices.Equal(g, want) {
		t.Errorf("updating it outside Iridium sent %q, want %q", g, want)
	}

	inIridium := context.WithValue(ctx, iridiumRequest{}, true)
	must(t, model.Update(inIridium, &n, db.Values{"title": "third"}))
	if g := got.take(); len(g) != 0 {
		t.Errorf("updating it in an Iridium request warned %q", g)
	}
	must(t, model.Delete(inIridium, &n))
	if g, want := got.take(), []string{"record-deleted-note " + id, "/admin fe-event-prefix notes- record-deleted " + id}; !slices.Equal(g, want) {
		t.Errorf("deleting it sent %q, want %q", g, want)
	}
}

func TestRefreshWaitsForTheCommit(t *testing.T) {
	client := liveClient(t, New(AdminApp))
	ctx := client.Context()
	got := capture(t)

	must(t, Refresh(ctx, "notes"))
	if g := got.take(); !slices.Equal(g, []string{"sync-notes"}) {
		t.Errorf("outside a transaction, Refresh sent %q", g)
	}
	must(t, db.Transaction(ctx, func(ctx context.Context) error {
		must(t, Refresh(ctx, "/admin/notes"))
		if g := got.take(); len(g) != 0 {
			t.Errorf("sent %q before the transaction committed", g)
		}
		return nil
	}))
	if g := got.take(); !slices.Equal(g, []string{"/admin sync-notes"}) {
		t.Errorf("committing sent %q", g)
	}
	_ = db.Transaction(ctx, func(ctx context.Context) error {
		must(t, Refresh(ctx, "notes"))
		return errors.New("roll back")
	})
	if g := got.take(); len(g) != 0 {
		t.Errorf("a rolled back transaction sent %q", g)
	}
}

// noteShipped is an app's event that names what it refreshes.
type noteShipped struct{}

func (noteShipped) IridiumRefresh() []string { return []string{"notes", "/admin/shipping-*"} }

func TestRefresherEventsRefreshWhatTheyName(t *testing.T) {
	client := liveClient(t, New(AdminApp))
	got := capture(t)
	must(t, event.Dispatch(client.Context(), noteShipped{}))
	if g, want := got.take(), []string{"sync-notes", "/admin fe-sync-prefix shipping-"}; !slices.Equal(g, want) {
		t.Errorf("dispatching a Refresher sent %q, want %q", g, want)
	}
}

// relayed collects what the relay delivers to Iridium's broker.
func relayed(t *testing.T) *broadcasts {
	t.Helper()
	got := &broadcasts{}
	deliver, resync := deliverRelayed, resyncRelayed
	deliverRelayed = got.add
	resyncRelayed = func() { got.add(sse.Envelope{Content: `{"type":"resync"}`}) }
	t.Cleanup(func() { deliverRelayed, resyncRelayed = deliver, resync })
	return got
}

// relayClient returns a client for an app with RelayDatabase and a relay of
// its own.
func relayClient(t *testing.T, listeners ...laravel.Listener) *laraveltest.Client {
	t.Helper()
	processRelay = sync.OnceValue(newProcessRelay)
	t.Cleanup(func() {
		relaying.Store(false)
		if b := processBroker(); b != nil {
			b.Relay(nil)
		}
	})
	return liveClient(t, New(AdminApp).RelayDatabase(), listeners...)
}

// Laravel's event:list names the listeners the plugin adds to an app, so its
// developer can tell whose they are.
func TestEventListNamesThePluginsListeners(t *testing.T) {
	list := liveClient(t, New(AdminApp)).Command("event:list").AssertSuccessful().AssertOutputMissing("Closure")
	for _, name := range []string{"refreshDispatched", "runCompleted", "runFailed", "runCancelled"} {
		list.AssertOutputContains("iridium-laravel." + name)
	}
}

// The process writes what it sends to the relay table, at once where it runs
// no ticks, and its servers deliver what the other processes wrote.
func TestRelayDatabaseCarriesUpdatesBetweenProcesses(t *testing.T) {
	client := relayClient(t, Live[note]("notes")...)
	ctx := client.Context()
	got := relayed(t)
	client.AssertDatabaseCount(relay.Table, 0)

	// A test runs no ticks, as a one-off command doesn't: the listener's
	// refresh is written at once.
	must(t, model.Create(ctx, &note{Title: "first"}))
	client.AssertDatabaseHas(relay.Table, db.Values{"origin": processRelay().Origin()})
	rows, err := db.Table(relay.Table).Get[struct {
		Envelopes string `json:"envelopes"`
	}](ctx)
	must(t, err)
	if len(rows) != 1 || !strings.Contains(rows[0].Envelopes, `sync-notes`) {
		t.Fatalf("relay rows %+v, want the note's refresh", rows)
	}

	// The flush tick writes what was sent to the broker directly.
	processBroker().UpdateByFEID("direct")
	must(t, client.Tick("iridium-relay-flush"))
	client.AssertDatabaseCount(relay.Table, 2)

	// The poll tick delivers what other processes wrote, from where the
	// table ended when it first ran.
	must(t, client.Tick("iridium-relay-poll"))
	must(t, db.Table(relay.Table).Insert(ctx, db.Values{
		"origin": "another-process", "created_at": time.Now().UTC(),
		"envelopes": `[{"content":"{\"type\":\"sync-elsewhere\",\"payload\":null}","key":"sync-elsewhere","panel":"/admin"}]`,
	}))
	must(t, client.Tick("iridium-relay-poll"))
	if g := got.take(); !slices.Equal(g, []string{"/admin sync-elsewhere"}) {
		t.Errorf("the poll delivered %q", g)
	}
	client.AssertNothingReported()
}

// A listener whose relay write fails reports it and lets the write and the
// app's other listeners go on.
func TestAFailedRelayWriteIsReported(t *testing.T) {
	var after int
	client := relayClient(t, append(Live[note]("notes"),
		laravel.Listen(func(context.Context, model.Created[note]) error { after++; return nil }))...)
	ctx := client.Context()
	must(t, schema.Drop(ctx, relay.Table))
	must(t, model.Create(ctx, &note{Title: "first"}))
	client.AssertReported(relay.ErrUnwritten)
	if after != 1 {
		t.Errorf("the app's own listener ran %d times", after)
	}
}
