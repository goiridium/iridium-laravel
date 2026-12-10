package iridiumlaravel

import (
	"context"
	"fmt"
	"log/slog"
	"runtime"
	"sync"
	"time"

	laravel "go.laravel.com"

	"github.com/goiridium/iridium/core/logger"
)

// iridiumLogPackage is the Go package Iridium's log records name as their
// caller, for LOG_LEVEL overrides: Iridium logs through its logger package
// wherever the message comes from, so LOG_LEVEL=info,iridium/core/logger=debug
// shows Iridium's debug messages.
const iridiumLogPackage = "github.com/goiridium/iridium/core/logger"

// maxHeld caps the messages held back while Iridium is built.
const maxHeld = 100

// iridiumLog is Iridium's logger (logger.ILogger), writing to slog's default
// logger, which Laravel's App.Run makes the application's: its channels,
// format and LOG_LEVEL apply. Iridium logs printf-style, so each message is
// formatted into a record's text.
//
// What is logged while Iridium is built is held back. Laravel builds Iridium
// in every process before the application's logger exists, so a notice such
// as Iridium's development-settings warning would otherwise be printed by
// every command, in Go's default format. The plugin's startup tick logs what
// was held once a server, queue worker or long-running command starts; other
// commands never show it.
type iridiumLog struct {
	mu       sync.Mutex
	building bool
	held     []slog.Record
	// to returns the handler messages go to, for tests; nil is slog's
	// default logger's.
	to func() slog.Handler
}

// handler is the slog.Handler messages go to.
func (l *iridiumLog) handler() slog.Handler {
	if l.to != nil {
		return l.to()
	}
	return slog.Default().Handler()
}

// installLog makes Iridium log through a new iridiumLog, which holds what is
// logged until built is called. An Iridium logger the app installed itself
// is kept; the returned iridiumLog then holds only the plugin's own notices.
func installLog() *iridiumLog {
	l := &iridiumLog{building: true}
	if _, std := logger.Log.(*logger.StdLogger); std {
		logger.SetLogger(l)
	}
	return l
}

func (l *iridiumLog) Debug(msg string, args ...any) { l.log(slog.LevelDebug, msg, args) }
func (l *iridiumLog) Info(msg string, args ...any)  { l.log(slog.LevelInfo, msg, args) }
func (l *iridiumLog) Warn(msg string, args ...any)  { l.log(slog.LevelWarn, msg, args) }
func (l *iridiumLog) Error(msg string, args ...any) { l.log(slog.LevelError, msg, args) }

// log formats a message from Iridium, whose logger function called the
// method calling log.
func (l *iridiumLog) log(level slog.Level, format string, args []any) {
	var pcs [1]uintptr
	runtime.Callers(3, pcs[:]) // runtime.Callers, log, Debug/Info/Warn/Error
	l.handle(func() slog.Record {
		return slog.NewRecord(time.Now(), level, fmt.Sprintf(format, args...), pcs[0])
	}, level)
}

// warn logs one of the plugin's own warnings, held back as Iridium's
// messages are while Iridium is built.
func (l *iridiumLog) warn(msg string, args ...any) {
	var pcs [1]uintptr
	runtime.Callers(2, pcs[:]) // runtime.Callers, warn
	l.handle(func() slog.Record {
		r := slog.NewRecord(time.Now(), slog.LevelWarn, msg, pcs[0])
		r.Add(args...)
		return r
	}, slog.LevelWarn)
}

// handle holds the record record makes while Iridium is built, and logs it
// otherwise.
func (l *iridiumLog) handle(record func() slog.Record, level slog.Level) {
	l.mu.Lock()
	if l.building {
		if len(l.held) < maxHeld {
			l.held = append(l.held, record())
		}
		l.mu.Unlock()
		return
	}
	l.mu.Unlock()
	ctx := context.Background()
	h := l.handler()
	if h.Enabled(ctx, level) {
		_ = h.Handle(ctx, record())
	}
}

// built ends the build: what is logged from now on is logged at once.
func (l *iridiumLog) built() {
	l.mu.Lock()
	l.building = false
	l.mu.Unlock()
}

// flush logs the messages held back while Iridium was built.
func (l *iridiumLog) flush(ctx context.Context) error {
	l.mu.Lock()
	held := l.held
	l.held = nil
	l.mu.Unlock()
	h := l.handler()
	for _, r := range held {
		if h.Enabled(ctx, r.Level) {
			_ = h.Handle(ctx, r)
		}
	}
	return nil
}

// tick logs the held messages when a server, queue worker or long-running
// command starts. It runs again each day, with nothing to log.
func (l *iridiumLog) tick() laravel.Tick {
	return laravel.Tick{
		Name:        "iridium-startup-log",
		Every:       24 * time.Hour,
		Immediately: true,
		Run:         l.flush,
	}
}
