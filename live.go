package iridiumlaravel

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/model"

	"github.com/goiridium/iridium/network/sse"

	"github.com/goiridium/iridium-laravel/internal/relay"
)

// Live updates name Iridium's components by FEID, the ID a table or form was
// given (Table(d).ID("posts").Live()):
//
//   - "posts" is the component with that FEID;
//   - "posts-*" is every component whose FEID starts with "posts-" (see
//     Iridium's IDPrefix);
//   - "/admin/posts" is the component in the panel mounted at /admin only.
//
// Without a panel, the update reaches the signed-in streams of every panel,
// which then learn that something by that name changed; name the panel when
// the others' users shouldn't.

// Live returns listeners that refresh the components with these FEIDs
// whenever a T is created, updated or deleted through Laravel's model
// functions, in whichever process does it: a request, a queue job, a command.
// Register them in Options.Listeners:
//
//	Listeners: append(listeners.All, iridiumlaravel.Live[models.Post]("posts")...),
//
// A listener runs once the write's transaction commits. Bulk query writes,
// Upsert and InsertMany fire no model events: call Refresh after them. On a
// model written many times a second, prefer Refresh once per batch. Reaching
// the browsers of another process (a job's change, another server's) needs a
// relay (see Plugin.RelayDatabase).
func Live[T any](feids ...string) []laravel.Listener {
	send := func(ctx context.Context) error { return reported(ctx, refresh(ctx, feids)) }
	return []laravel.Listener{
		laravel.Listen(func(ctx context.Context, _ model.Created[T]) error { return send(ctx) }),
		laravel.Listen(func(ctx context.Context, _ model.Updated[T]) error { return send(ctx) }),
		laravel.Listen(func(ctx context.Context, _ model.Deleted[T]) error { return send(ctx) }),
	}
}

// Track returns listeners that warn the open forms editing a T, those whose
// FEID recordFEID names and that warn on record changes
// (Form(d).ID("post").WarnOnRecordChange()), when it is updated or deleted.
// key gives the record's ID as the form knows it, usually its primary key:
//
//	iridiumlaravel.Track[models.Post]("post", func(p models.Post) string { return strconv.FormatInt(p.ID, 10) })
//
// An Iridium form warns the other editors of a record it saves itself, so
// Track leaves out updates made by Iridium's requests. It warns of the rest:
// Laravel's handlers, jobs and commands, and every delete.
func Track[T any](recordFEID string, key func(T) string) []laravel.Listener {
	return []laravel.Listener{
		laravel.Listen(func(ctx context.Context, e model.Updated[T]) error {
			if fromIridium(ctx) {
				return nil
			}
			return reported(ctx, warn(ctx, recordFEID, key(e.Model), false))
		}),
		laravel.Listen(func(ctx context.Context, e model.Deleted[T]) error {
			return reported(ctx, warn(ctx, recordFEID, key(e.Model), true))
		}),
	}
}

// Refresher is an event that refreshes components when it is dispatched,
// such as an app's own OrderShipped: IridiumRefresh names them as Live does.
// The plugin listens for every Refresher, after the transaction commits.
type Refresher interface{ IridiumRefresh() []string }

// refreshDispatched refreshes what a dispatched Refresher names.
func refreshDispatched(ctx context.Context, e Refresher) error {
	return reported(ctx, refresh(ctx, e.IridiumRefresh()))
}

// Refresh refreshes the components these FEIDs name, as Live does, once
// ctx's database transaction commits, or now outside one. Use it after
// writes that fire no model events, such as bulk queries. In a command that
// runs no ticks it also writes the relay's waiting messages (see
// Plugin.RelayDatabase): call Refresh(ctx) with no FEIDs at the end of one
// that sent to Iridium's broker directly.
func Refresh(ctx context.Context, feids ...string) error {
	return db.AfterCommit(ctx, func(ctx context.Context) error { return refresh(ctx, feids) })
}

// refresh sends the refreshes feids name, then relays them.
func refresh(ctx context.Context, feids []string) error {
	if b := processBroker(); b != nil {
		for _, f := range feids {
			panel, feid, prefix := parseFEID(f)
			if feid == "" {
				continue
			}
			if prefix {
				b.ForPanel(panel).UpdateByFEIDPrefix(feid)
			} else {
				b.ForPanel(panel).UpdateByFEID(feid)
			}
		}
	}
	return relayNow(ctx)
}

// warn tells the forms editing record id that it changed or was deleted.
func warn(ctx context.Context, recordFEID, id string, deleted bool) error {
	panel, feid, prefix := parseFEID(recordFEID)
	if b := processBroker().ForPanel(panel); b != nil && feid != "" && id != "" {
		switch {
		case deleted && prefix:
			b.RecordDeletedByFEIDPrefix(feid, id)
		case deleted:
			b.RecordDeleted(feid, id)
		case prefix:
			b.RecordChangedByFEIDPrefix(feid, id)
		default:
			b.RecordChanged(feid, id)
		}
	}
	return relayNow(ctx)
}

// parseFEID splits "/admin/posts-*" into the panel path, the FEID and whether
// it is a prefix.
func parseFEID(s string) (panel, feid string, prefix bool) {
	if i := strings.LastIndexByte(s, '/'); i >= 0 {
		panel, s = strings.TrimRight(s[:i], "/"), s[i+1:]
		if panel != "" && panel[0] != '/' {
			panel = "/" + panel
		}
	}
	feid, prefix = strings.CutSuffix(s, "*")
	return panel, feid, prefix
}

// reported has Laravel report err, and returns nil: Laravel stops at a
// listener's first error, and a failed refresh shouldn't stop the app's own
// listeners.
func reported(ctx context.Context, err error) error {
	if err != nil {
		laravel.Report(ctx, err)
	}
	return nil
}

// iridiumRequest marks the context of a request Iridium serves.
type iridiumRequest struct{}

// fromIridium reports whether ctx is (or comes from) a request Iridium
// serves.
func fromIridium(ctx context.Context) bool {
	on, _ := ctx.Value(iridiumRequest{}).(bool)
	return on
}

// RelayDatabase carries Iridium's live updates between the processes that
// serve the app, through a table in its database, which the plugin's
// migration creates. Iridium's broker reaches the browsers connected to its
// own process only, so without a relay a table refresh, a record warning, a
// toast or a notification sent in a queue worker, a command or another
// server reaches none of them. With RelayDatabase every process writes what
// it sends to the table, within a quarter of a second, and every server reads
// the others' rows about once a second and hands them to its browsers.
//
// Rows are deleted after a minute, so what a toast or a notification says
// sits in the table for that long. A server that couldn't read the table for
// longer has its browsers reload what they show. A one-off command runs no
// ticks: the plugin's own updates (Live, Track, Refresh) are written at once
// there, and Refresh(ctx) writes what the command sent Iridium's broker
// itself.
//
// On MySQL and MariaDB the table holds no message over 64 KB, where a toast
// takes about one. The relay drops and reports a larger message, and the
// other servers have their browsers reload what they show.
//
// Each server holds a connection open per browser tab showing a panel, which
// counts against Laravel's SERVER_MAX_CONNECTIONS and Iridium's Streams.Max.
func (p *Plugin) RelayDatabase() *Plugin {
	p.relay = true
	return p
}

// processRelay is the relay of the process, made by the first Register of a
// Plugin with RelayDatabase: it carries the broker of the process's app.
var processRelay = sync.OnceValue(newProcessRelay)

func newProcessRelay() *relay.Relay {
	return relay.New(func(e sse.Envelope) { deliverRelayed(e) }, func() { resyncRelayed() })
}

// deliverRelayed and resyncRelayed hand what the relay read to Iridium's
// broker.
var (
	deliverRelayed = func(e sse.Envelope) {
		if b := processBroker(); b != nil {
			b.Deliver(e)
		}
	}
	resyncRelayed = func() {
		if b := processBroker(); b != nil {
			b.Resync()
		}
	}
)

// relaying reports whether a Plugin with RelayDatabase has registered.
var relaying atomic.Bool

// relayNow writes the relay's waiting messages now in a process that runs no
// ticks, such as a one-off command, which would otherwise end with them.
func relayNow(ctx context.Context) error {
	if !relaying.Load() {
		return nil
	}
	if _, ticking := laravel.CurrentHost(ctx); ticking {
		return nil
	}
	return processRelay().Flush(ctx)
}

// Ticks of the relay.
const (
	relayFlushEvery = 250 * time.Millisecond
	relayPollEvery  = time.Second
)

// relayTicks write the process's messages to the relay table, and, on a
// server, deliver the other processes'.
func relayTicks(r *relay.Relay) []laravel.Tick {
	return []laravel.Tick{
		{Name: "iridium-relay-flush", Every: relayFlushEvery, RunOnShutdown: true, Run: r.Flush},
		{Name: "iridium-relay-poll", Every: relayPollEvery, Jitter: relayPollEvery / 10, Immediately: true,
			When: laravel.Host.IsServer, Run: r.Poll},
	}
}
