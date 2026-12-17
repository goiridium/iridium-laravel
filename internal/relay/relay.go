// Package relay carries Iridium's broker messages between the processes that
// serve an app, through a table in the app's database: each process writes
// what its broker sends (Publish, Flush), and each server reads what the
// others wrote and delivers it to its own streams (Poll).
package relay

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"go.laravel.com/db"
	"go.laravel.com/schema"

	"github.com/goiridium/iridium/network/sse"
)

// Table is the relay's table.
const Table = "iridium_relay"

// Migration creates Table: one row per batch of messages a process sent.
var Migration = db.Migration{Name: "2026_12_10_000000_create_iridium_relay_table", Run: func(ctx context.Context) error {
	return schema.Create(ctx, Table, func(table *schema.Blueprint) {
		table.ID()
		table.String("origin").Length(32)
		table.Text("envelopes")
		table.Timestamp("created_at").Index()
	})
}}

const (
	// maxPending is how many messages a process keeps waiting for Flush.
	// Past it the oldest are dropped, and the servers resync.
	maxPending = 1000
	// batch is how many messages go in one row, and rowLimit how many bytes
	// of them: what a text column holds on MySQL and MariaDB.
	batch    = 100
	rowLimit = 65_535
	// Horizon is how long a row is kept for the servers to read.
	Horizon = time.Minute
	// lookback is how many rows below the last one read a poll reads again,
	// for a row whose ID was taken before the last one's but that committed
	// after it.
	lookback = 32
	// pruneEvery is how many polls apart a server deletes rows past Horizon.
	pruneEvery = 30
)

// resyncKey marks the envelope that asks the servers to resync: its process
// dropped messages before writing them.
const resyncKey = "iridium-relay-resync"

// resyncRow is a row of that envelope alone.
var resyncRow, _ = pack([]sse.Envelope{{Key: resyncKey}})

// ErrUnwritten is the error Flush returns when it can't write the messages:
// they wait for the next Flush.
var ErrUnwritten = errors.New("iridium: the relay couldn't write its messages")

// ErrTooLarge is the error Flush returns when it dropped a message its table
// can't hold.
var ErrTooLarge = errors.New("iridium: the relay dropped a message too large for its table")

// Relay is one process's end of the relay.
type Relay struct {
	origin  string
	deliver func(sse.Envelope)
	resync  func()
	now     func() time.Time

	mu      sync.Mutex
	pending []sse.Envelope
	dropped bool

	pollMu   sync.Mutex
	started  bool
	floor    int64 // where the table ended at the first poll
	lastID   int64
	seen     map[int64]bool
	lastPoll time.Time
	polls    int
}

// New returns a process's end of the relay: Poll hands other processes'
// messages to deliver, and calls resync when some may have been missed.
func New(deliver func(sse.Envelope), resync func()) *Relay {
	var id [8]byte
	_, _ = rand.Read(id[:])
	return &Relay{origin: hex.EncodeToString(id[:]), deliver: deliver, resync: resync, now: time.Now, seen: map[int64]bool{}}
}

// Origin identifies the process in the rows it writes.
func (r *Relay) Origin() string { return r.origin }

// Publish keeps e to write with the next Flush. It never blocks for long: it
// is the broker's Relay function. A refresh signal replaces a waiting one for
// the same component, as in a stream's queue.
func (r *Relay) Publish(e sse.Envelope) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if coalesces(e) {
		r.pending = slices.DeleteFunc(r.pending, func(p sse.Envelope) bool { return sameTarget(p, e) })
	}
	if len(r.pending) >= maxPending {
		r.pending = slices.Delete(r.pending, 0, 1)
		r.dropped = true
	}
	r.pending = append(r.pending, e)
}

// coalesces reports whether e is a refresh signal, which carries nothing a
// later one doesn't: its key names the component, not a message.
func coalesces(e sse.Envelope) bool { return e.Key != "" && e.Key[0] != 0 }

func sameTarget(a, b sse.Envelope) bool {
	return a.Key == b.Key && a.UserID == b.UserID && a.Panel == b.Panel &&
		(a.SessionID == nil) == (b.SessionID == nil) && (a.SessionID == nil || *a.SessionID == *b.SessionID)
}

// Flush writes the messages waiting since the last Flush, as many to a row as
// fit. If the write fails, they wait for the next one. A message too large for
// the table would fail every write and hold up the others, so Flush drops it,
// and the servers resync.
func (r *Relay) Flush(ctx context.Context) error {
	r.mu.Lock()
	pending, dropped := r.pending, r.dropped
	r.pending, r.dropped = nil, false
	r.mu.Unlock()
	if dropped {
		pending = append([]sse.Envelope{{Key: resyncKey}}, pending...)
	}
	var tooLarge error
	for len(pending) > 0 {
		envelopes, n := pack(pending)
		large := len(envelopes) > rowLimit
		if large {
			// It may still fit in UTF-8, which can be a third of the size.
			plain, _ := json.Marshal(pending[:n])
			envelopes = string(plain)
		}
		err := r.write(ctx, envelopes)
		if err != nil && large && r.write(ctx, resyncRow) == nil {
			// The table takes a row in its place, so it's the message that
			// can't be written, not the database that is away.
			tooLarge = errors.Join(tooLarge, fmt.Errorf("%w: %q, %d bytes: %w", ErrTooLarge, eventName(pending[0]), len(envelopes), err))
		} else if err != nil {
			r.mu.Lock()
			r.pending = append(pending, r.pending...)
			if over := len(r.pending) - maxPending; over > 0 {
				r.pending = slices.Delete(r.pending, 0, over)
				r.dropped = true
			}
			r.mu.Unlock()
			return errors.Join(tooLarge, fmt.Errorf("%w (%d): %w", ErrUnwritten, len(pending), err))
		}
		pending = pending[n:]
	}
	return tooLarge
}

// pack returns the JSON of the first of these messages, as many as go in one
// row, and how many they are. One over rowLimit goes alone: Postgres and
// SQLite hold it. The JSON is in ASCII, since on MySQL a table that isn't in
// utf8mb4 refuses an emoji, for one.
func pack(envelopes []sse.Envelope) (string, int) {
	row, n := []byte("["), 0
	for ; n < min(batch, len(envelopes)); n++ {
		encoded, _ := json.Marshal(envelopes[n]) // its strings always encode
		encoded = ascii(encoded)
		if n > 0 {
			if len(row)+len(",")+len(encoded)+len("]") > rowLimit {
				break
			}
			row = append(row, ',')
		}
		row = append(row, encoded...)
	}
	return string(append(row, ']')), n
}

// ascii escapes every character past ASCII in encoded. It's JSON, so they're
// all in its strings.
func ascii(encoded []byte) []byte {
	out := make([]byte, 0, len(encoded))
	for _, c := range string(encoded) {
		if c < utf8.RuneSelf {
			out = append(out, byte(c))
			continue
		}
		for _, unit := range utf16.AppendRune(nil, c) { // two past U+FFFF
			out = fmt.Appendf(out, `\u%04x`, unit)
		}
	}
	return out
}

// eventName is the name of the event e carries, for a report.
func eventName(e sse.Envelope) string {
	var message struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal([]byte(e.Content), &message)
	return message.Type
}

func (r *Relay) write(ctx context.Context, envelopes string) error {
	return db.Table(Table).Insert(ctx, db.Values{
		"origin":     r.origin,
		"envelopes":  envelopes,
		"created_at": r.now().UTC(),
	})
}

// row is a row of Table.
type row struct {
	ID        int64  `json:"id"`
	Origin    string `json:"origin"`
	Envelopes string `json:"envelopes"`
}

// Poll delivers the messages other processes wrote since the last Poll. The
// first Poll only notes where the table ends. Every pruneEvery polls it
// deletes the rows past Horizon. A server that went longer than Horizon
// without a poll may have missed rows, so its streams resync.
func (r *Relay) Poll(ctx context.Context) error {
	r.pollMu.Lock()
	defer r.pollMu.Unlock()
	now := r.now()
	if !r.started {
		last, err := db.Table(Table).Max[*int64](ctx, "id")
		if err != nil {
			return fmt.Errorf("iridium: reading the relay: %w", err)
		}
		if last != nil {
			r.floor, r.lastID = *last, *last
		}
		r.started, r.lastPoll = true, now
		return nil
	}
	if now.Sub(r.lastPoll) > Horizon {
		r.resync()
	}
	rows, err := db.Table(Table).
		Where("id", ">", max(r.floor, r.lastID-lookback)).
		Where("origin", "<>", r.origin).
		OrderBy("id").
		Get[row](ctx)
	if err != nil {
		return fmt.Errorf("iridium: reading the relay: %w", err)
	}
	for _, rw := range rows {
		if r.seen[rw.ID] {
			continue
		}
		r.seen[rw.ID] = true
		r.lastID = max(r.lastID, rw.ID)
		var envelopes []sse.Envelope
		if err := json.Unmarshal([]byte(rw.Envelopes), &envelopes); err != nil {
			// Without strict mode, MySQL cuts a message too large for the
			// column instead of refusing it.
			r.resync()
			return fmt.Errorf("iridium: relay row %d: %w", rw.ID, err)
		}
		for _, e := range envelopes {
			if e.Key == resyncKey && e.Content == "" {
				r.resync()
				continue
			}
			r.deliver(e)
		}
	}
	for id := range r.seen {
		if id <= r.lastID-lookback {
			delete(r.seen, id)
		}
	}
	r.lastPoll = now
	if r.polls++; r.polls%pruneEvery == 0 {
		if _, err := db.Table(Table).Where("created_at", "<", now.UTC().Add(-Horizon)).Delete(ctx); err != nil {
			return fmt.Errorf("iridium: pruning the relay: %w", err)
		}
	}
	return nil
}
