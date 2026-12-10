# SSE: carry sends between processes

## What happens

`sse.Broker` delivers only to the streams open in its own process. Many apps run more than one process: a queue
worker, a scheduled command, or a second server behind a load balancer. A send made in any of them reaches no
browser, whether it is `UpdateByFEID`, `RecordChanged`, a toast or a notification. A job that updates a record
therefore leaves every open table showing the old row.

Every send goes through the broker's unexported `send` (`network/sse/sse.go:717-757`), so one hook there would carry
all of them.

## Proposal

```go
// network/sse

// Envelope is one send, as the broker routes it.
type Envelope struct {
	Content   string  // the event, already JSON
	Key       string  // what it coalesces under
	UserID    uint    // the user it targets; 0 for none
	SessionID *string // the anonymous session it targets, if any
	Panel     string  // the panel it is scoped to; "" for any
}

// Relay calls fn with every send this process makes, after queueing it
// locally. fn must not block: it hands the envelope to a transport, such as a
// database outbox or pub/sub.
func (b *Broker) Relay(fn func(Envelope))

// Deliver queues an envelope that another process sent, for this process's
// streams. It is never relayed again.
func (b *Broker) Deliver(e Envelope)

// Resync asks every open stream to refresh what it shows. A transport calls it
// after a gap in which messages may have been lost, such as a reconnect.
func (b *Broker) Resync()
```

Notes:
- **Envelope** is `internalMessage` (`sse.go:27-33`) with exported fields. The content is already JSON, so a
  transport needs none of the payload types.
- **Panel views share the relay.** `ForPanel` copies the broker (`sse.go:181-188`), so the relay lives behind a
  pointer the copies share, as `closed`, `dropped` and `streams` already do (`sse.go:49-59`).
- **`Deliver` doesn't block,** using the same non-blocking path into `Notifier` as `send`.
- **`Resync` reuses what exists.** The loop already sends `ResyncEvent` to every stream when it has dropped a message
  (`sse.go:253-258`, `queue.go:18-20`).
- **Guarantees belong to the transport.** Ordering and delivery are its job, and `Resync` covers loss.
- **Nothing changes without a relay.**

## Options

- **A. A hook in the broker (recommended).** It is small, and every existing call, the app's own `GlobalBroker`
  calls included, crosses processes once a transport is set.
- **B. No core change.** The integration's own helpers publish intents ("refresh FEID x", "toast user y") over its
  transport. Direct `GlobalBroker` calls made in a worker are then still lost, and apps have to learn which calls
  cross processes.

## Tests

- `Relay` sees each kind of send with the right `Envelope`: to a user, to an anonymous session, a broadcast, and a
  panel-scoped send.
- `Deliver` reaches the matching streams and doesn't call the relay.
- `Resync` sends `ResyncEvent` to every open stream.
- A panel view's sends reach the relay set on the broker it came from.

## Size and files

S. The files are `network/sse/sse.go` and tests. It breaks nothing.

Context: the Laravel for Go plugin, goiridium/iridium-laravel (its plan, Phase 4). It will relay through a database
outbox polled by servers, or through Redis pub/sub, so that a Laravel job's change refreshes the tables open in the
server.

## Built

On the local branch `claude/laravel-hooks`, uncommitted, as proposed. Tests: `network/sse/relay_test.go`.
