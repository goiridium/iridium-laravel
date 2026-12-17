package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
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

// limitedDatabase is a database whose table refuses more than the 65,535
// bytes that a text column holds on MySQL and MariaDB. SQLite's has no limit.
func limitedDatabase(t *testing.T) context.Context {
	t.Helper()
	ctx := database(t)
	_, err := db.Exec(ctx, `create trigger limit_envelopes before insert on `+Table+`
		when length(cast(new.envelopes as blob)) > 65535
		begin select raise(abort, 'Data too long for column ''envelopes'''); end`)
	must(t, err)
	return ctx
}

// holdOnlyASCII has the table refuse every character past ASCII. On MySQL, a
// table refuses those its character set lacks.
func holdOnlyASCII(t *testing.T, ctx context.Context) {
	t.Helper()
	_, err := db.Exec(ctx, `create trigger hold_only_ascii before insert on `+Table+`
		when length(new.envelopes) <> length(cast(new.envelopes as blob))
		begin select raise(abort, 'Conversion impossible for parameter'); end`)
	must(t, err)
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

// A toast carries its HTML, so fewer than a batch of them fill a row. The rest
// go in the next rows, and hold up nothing sent after them.
func TestABurstOfToastsGoesInRowsTheTableHolds(t *testing.T) {
	ctx := limitedDatabase(t)
	holdOnlyASCII(t, ctx)
	worker, server := newProcess(), newProcess()
	must(t, server.Poll(ctx))
	toast := notice(strings.Repeat("é", 300)) // over 3,600 bytes in a row
	for range batch {
		worker.Publish(toast)
	}
	must(t, worker.Flush(ctx))
	worker.Publish(refresh("posts"))
	must(t, worker.Flush(ctx))
	must(t, server.Poll(ctx))
	if n := len(server.delivered); n != batch+1 || server.delivered[0] != toast || server.delivered[batch] != refresh("posts") {
		t.Errorf("delivered %d messages, want %d toasts, then the refresh", n, batch)
	}
	if server.resyncs != 0 {
		t.Errorf("resynced %d times, with nothing dropped", server.resyncs)
	}
}

func TestARowTakesAllTheBytesTheTableHolds(t *testing.T) {
	for _, c := range []struct{ bytes, rows int }{{65_535, 1}, {65_536, 2}} {
		t.Run(fmt.Sprint(c.bytes), func(t *testing.T) {
			ctx := limitedDatabase(t)
			worker := newProcess()
			two := []sse.Envelope{{Content: "first"}, {Content: "second"}}
			encoded, err := json.Marshal(two)
			must(t, err)
			two[1].Content += strings.Repeat("a", c.bytes-len(encoded))
			worker.Publish(two[0])
			worker.Publish(two[1])
			must(t, worker.Flush(ctx))
			rows, err := db.Table(Table).Count(ctx)
			must(t, err)
			if int(rows) != c.rows {
				t.Errorf("%d rows for two messages of %d bytes together, want %d", rows, c.bytes, c.rows)
			}
		})
	}
}

// On MySQL, a table that isn't in utf8mb4 refuses an emoji, for one. A message
// arrives as it was sent all the same, and holds up nothing sent after it.
func TestAMessageGoesWhateverCharactersTheTableHolds(t *testing.T) {
	ctx := database(t)
	holdOnlyASCII(t, ctx)
	worker, server := newProcess(), newProcess()
	must(t, server.Poll(ctx))
	toast := notice("Café 東京 🎉 \u007f\u0080\uffff\U00010000\U0010ffff") // the last five are where escapes change
	worker.Publish(toast)
	worker.Publish(refresh("posts"))
	must(t, worker.Flush(ctx))
	must(t, server.Poll(ctx))
	if !slices.Equal(server.delivered, []sse.Envelope{toast, refresh("posts")}) {
		t.Errorf("delivered %+q, want the toast as it was sent, then the refresh", server.contents())
	}
}

// ASCII can take three times the bytes of UTF-8. A message the table holds only
// in UTF-8 goes that way.
func TestAMessageTooLargeInASCIIGoesInUTF8(t *testing.T) {
	ctx := limitedDatabase(t)
	worker, server := newProcess(), newProcess()
	must(t, server.Poll(ctx))
	large := notice(strings.Repeat("é", 16_000)) // 64,000 bytes in UTF-8, 192,000 in ASCII
	worker.Publish(large)
	must(t, worker.Flush(ctx))
	must(t, server.Poll(ctx))
	if len(server.delivered) != 1 || server.delivered[0] != large || server.resyncs != 0 {
		t.Errorf("delivered %d messages and resynced %d times, want the large one and no resync", len(server.delivered), server.resyncs)
	}
}

// A message the table holds neither way would fail every write.
func TestAMessageTooLargeInASCIIIsDroppedWhereUTF8IsRefused(t *testing.T) {
	ctx := limitedDatabase(t)
	holdOnlyASCII(t, ctx)
	worker, server := newProcess(), newProcess()
	must(t, server.Poll(ctx))
	worker.Publish(notice(strings.Repeat("é", 10_000)))
	worker.Publish(notice("after"))
	if err := worker.Flush(ctx); !errors.Is(err, ErrTooLarge) || errors.Is(err, ErrUnwritten) {
		t.Errorf("Flush = %.200v, want the large message reported, and nothing else", err)
	}
	must(t, worker.Flush(ctx))
	must(t, server.Poll(ctx))
	if got := server.contents(); !slices.Equal(got, []string{notice("after").Content}) || server.resyncs != 1 {
		t.Errorf("delivered %d messages and resynced %d times, want the one after it and 1 resync", len(got), server.resyncs)
	}
}

// A message the table can't hold would fail every write: it's dropped and
// reported, the servers resync, and the messages around it go on.
func TestAMessageTooLargeForTheTableIsDropped(t *testing.T) {
	ctx := limitedDatabase(t)
	worker, server := newProcess(), newProcess()
	must(t, server.Poll(ctx))
	worker.Publish(notice("before"))
	worker.Publish(sse.Envelope{Content: `{"type":"chart","payload":"` + strings.Repeat("a", 65_535) + `"}`})
	worker.Publish(notice("after"))
	if err := worker.Flush(ctx); !errors.Is(err, ErrTooLarge) || errors.Is(err, ErrUnwritten) || !strings.Contains(err.Error(), "chart") {
		t.Errorf("Flush = %v, want the chart message reported, and nothing else", err)
	}
	must(t, worker.Flush(ctx))
	must(t, server.Poll(ctx))
	if got := server.contents(); !slices.Equal(got, []string{notice("before").Content, notice("after").Content}) {
		t.Errorf("delivered %d messages, want the two around the large one", len(got))
	}
	if server.resyncs != 1 {
		t.Errorf("resynced %d times, want once for the dropped message", server.resyncs)
	}
}

// Without strict mode, MySQL cuts a message too large for the column instead
// of refusing it. The servers can't read that row: they resync, and go on.
func TestARowThatCantBeReadMakesTheServerResync(t *testing.T) {
	ctx := database(t)
	worker, server := newProcess(), newProcess()
	must(t, server.Poll(ctx))
	must(t, db.Table(Table).Insert(ctx, db.Values{
		"origin": worker.Origin(), "created_at": time.Now().UTC(),
		"envelopes": `[{"content":"{\"type\":\"chart\",\"payload\":\"aaaa`,
	}))
	worker.Publish(notice("after"))
	must(t, worker.Flush(ctx))
	if err := server.Poll(ctx); err == nil {
		t.Error("Poll reported nothing about the row")
	}
	must(t, server.Poll(ctx))
	if got := server.contents(); !slices.Equal(got, []string{notice("after").Content}) || server.resyncs != 1 {
		t.Errorf("delivered %q and resynced %d times, want the message after the row and 1 resync", got, server.resyncs)
	}
}

// Postgres and SQLite hold a message of any size: a large one waits out a
// failed write like the others, then goes.
func TestALargeMessageGoesWhereTheTableHoldsIt(t *testing.T) {
	ctx := database(t)
	worker, server := newProcess(), newProcess()
	must(t, server.Poll(ctx))
	large := notice(strings.Repeat("a", 65_535))
	worker.Publish(large)
	must(t, schema.Rename(ctx, Table, "away"))
	if err := worker.Flush(ctx); !errors.Is(err, ErrUnwritten) || errors.Is(err, ErrTooLarge) {
		t.Errorf("Flush = %v, want the message kept for the next", err)
	}
	must(t, schema.Rename(ctx, "away", Table))
	must(t, worker.Flush(ctx))
	must(t, server.Poll(ctx))
	if len(server.delivered) != 1 || server.delivered[0] != large || server.resyncs != 0 {
		t.Errorf("delivered %d messages and resynced %d times, want the large one and no resync", len(server.delivered), server.resyncs)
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
