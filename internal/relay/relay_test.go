package relay

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/schema"

	"github.com/goiridium/iridium/network/sse"
)

// process is one process's end of the relay, with what Poll gave it.
type process struct {
	*Relay
	delivered []sse.Envelope
	resyncs   int
}

func newProcess() *process {
	p := &process{}
	p.Relay = New(func(e sse.Envelope) { p.delivered = append(p.delivered, e) }, func() { p.resyncs++ })
	return p
}

func (p *process) contents() []string {
	var out []string
	for _, e := range p.delivered {
		out = append(out, e.Content)
	}
	return out
}

// database is a migrated test database; the processes of a test share it.
func database(t *testing.T) context.Context {
	t.Helper()
	client := laraveltest.New(t, laravel.Options{Migrations: []db.Migration{Migration}, Drivers: []db.Driver{sqlite.Driver}},
		laraveltest.Env(map[string]string{"APP_ENV": "testing", "DATABASE_URL": "sqlite:storage/test.sqlite"}),
		laraveltest.RefreshDatabase)
	return client.Context()
}

func notice(text string) sse.Envelope {
	return sse.Envelope{Content: `{"type":"notify","payload":"` + text + `"}`, Key: "\x00" + text}
}

func refresh(feid string) sse.Envelope {
	return sse.Envelope{Content: `{"type":"sync-` + feid + `","payload":null}`, Key: "sync-" + feid}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestAServerDeliversWhatAnotherProcessSent(t *testing.T) {
	ctx := database(t)
	worker, server := newProcess(), newProcess()
	must(t, server.Poll(ctx))

	user := sse.Envelope{Content: `{"type":"notify","payload":"yours"}`, Key: "\x00a", UserID: "7", Panel: "/admin"}
	worker.Publish(user)
	worker.Publish(refresh("posts"))
	must(t, worker.Flush(ctx))
	must(t, server.Poll(ctx))
	if len(server.delivered) != 2 || server.delivered[0] != user || server.delivered[1].Content != refresh("posts").Content {
		t.Fatalf("the server delivered %+v", server.delivered)
	}
	must(t, server.Poll(ctx))
	if len(server.delivered) != 2 {
		t.Errorf("a second poll delivered again: %+v", server.delivered)
	}
	// The worker reads nothing of its own.
	must(t, worker.Poll(ctx))
	must(t, worker.Poll(ctx))
	if len(worker.delivered) != 0 {
		t.Errorf("a process delivered its own messages: %+v", worker.delivered)
	}
}

func TestAServerStartsAtTheEndOfTheTable(t *testing.T) {
	ctx := database(t)
	worker, server := newProcess(), newProcess()
	worker.Publish(notice("before"))
	must(t, worker.Flush(ctx))

	must(t, server.Poll(ctx))
	worker.Publish(notice("after"))
	must(t, worker.Flush(ctx))
	must(t, server.Poll(ctx))
	if got := server.contents(); !slices.Equal(got, []string{notice("after").Content}) {
		t.Errorf("delivered %q, want only what was sent after the server started", got)
	}
}

// A row can commit after one with a higher ID was read: its ID was taken
// first. The next poll still delivers it, once.
func TestARowThatCommitsLateIsDeliveredOnce(t *testing.T) {
	ctx := database(t)
	worker, server := newProcess(), newProcess()
	must(t, server.Poll(ctx))
	insert := func(id int64, text string) {
		t.Helper()
		must(t, db.Table(Table).Insert(ctx, db.Values{
			"id": id, "origin": worker.Origin(), "created_at": time.Now().UTC(),
			"envelopes": `[{"content":"` + text + `","key":"\u0000` + text + `"}]`,
		}))
	}
	insert(10, "ten")
	must(t, server.Poll(ctx))
	insert(9, "nine")
	must(t, server.Poll(ctx))
	must(t, server.Poll(ctx))
	if got := server.contents(); !slices.Equal(got, []string{"ten", "nine"}) {
		t.Errorf("delivered %q, want ten, then the late nine once", got)
	}
}

func TestRefreshSignalsCoalesceAndMessagesDont(t *testing.T) {
	ctx := database(t)
	worker, server := newProcess(), newProcess()
	must(t, server.Poll(ctx))
	worker.Publish(refresh("posts"))
	worker.Publish(notice("one"))
	worker.Publish(refresh("posts"))
	worker.Publish(notice("two"))
	worker.Publish(sse.Envelope{Content: refresh("posts").Content, Key: "sync-posts", Panel: "/portal"})
	must(t, worker.Flush(ctx))
	must(t, server.Poll(ctx))
	if n := len(server.delivered); n != 4 {
		t.Errorf("delivered %d messages, want two notices and one refresh for each panel: %+v", n, server.delivered)
	}
}

func TestMessagesGoInBatches(t *testing.T) {
	ctx := database(t)
	worker, server := newProcess(), newProcess()
	must(t, server.Poll(ctx))
	for i := range 2*batch + 1 {
		worker.Publish(notice(fmt.Sprint(i)))
	}
	must(t, worker.Flush(ctx))
	rows, err := db.Table(Table).Count(ctx)
	must(t, err)
	if rows != 3 {
		t.Errorf("%d rows for %d messages, want 3", rows, 2*batch+1)
	}
	must(t, server.Poll(ctx))
	if len(server.delivered) != 2*batch+1 {
		t.Errorf("delivered %d messages", len(server.delivered))
	}
}

// A process that couldn't keep its messages asks the servers to resync.
func TestDroppedMessagesMakeTheServersResync(t *testing.T) {
	ctx := database(t)
	worker, server := newProcess(), newProcess()
	must(t, server.Poll(ctx))
	for i := range maxPending + 5 {
		worker.Publish(notice(fmt.Sprint(i)))
	}
	must(t, worker.Flush(ctx))
	must(t, server.Poll(ctx))
	if server.resyncs != 1 || len(server.delivered) != maxPending || server.delivered[0] != notice("5") {
		t.Errorf("resyncs %d, delivered %d (first %+v), want 1 resync and the newest %d", server.resyncs, len(server.delivered), server.delivered[0], maxPending)
	}
}

func TestAFailedWriteKeepsTheMessagesForTheNext(t *testing.T) {
	ctx := database(t)
	worker, server := newProcess(), newProcess()
	must(t, server.Poll(ctx))
	worker.Publish(notice("kept"))
	must(t, schema.Rename(ctx, Table, "away"))
	if err := worker.Flush(ctx); err == nil {
		t.Fatal("Flush wrote to a table that isn't there")
	}
	must(t, schema.Rename(ctx, "away", Table))
	must(t, worker.Flush(ctx))
	must(t, server.Poll(ctx))
	if got := server.contents(); !slices.Equal(got, []string{notice("kept").Content}) {
		t.Errorf("delivered %q after the retry", got)
	}
}

func TestServersPruneOldRowsAndResyncAfterAGap(t *testing.T) {
	ctx := database(t)
	worker, server := newProcess(), newProcess()
	clock := time.Now()
	worker.now = func() time.Time { return clock }
	server.now = func() time.Time { return clock }
	must(t, server.Poll(ctx))
	worker.Publish(notice("old"))
	must(t, worker.Flush(ctx))

	clock = clock.Add(2 * Horizon)
	worker.Publish(notice("new"))
	must(t, worker.Flush(ctx))
	for range pruneEvery {
		must(t, server.Poll(ctx))
	}
	if server.resyncs != 1 {
		t.Errorf("a poll after %v without one resynced %d times, want once", 2*Horizon, server.resyncs)
	}
	left, err := db.Table(Table).Get[row](ctx)
	must(t, err)
	if len(left) != 1 || left[0].Envelopes == "" || !slices.Contains(server.contents(), notice("new").Content) {
		t.Errorf("rows left %+v, delivered %q: want only the new row kept", left, server.contents())
	}
}
