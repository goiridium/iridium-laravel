package iridiumlaravel

import (
	"context"
	"log/slog"
	"runtime"
	"strings"
	"sync"
	"testing"

	iconfig "github.com/goiridium/iridium/config"
	"github.com/goiridium/iridium/core/logger"
)

// recorder is a slog.Handler that keeps the records it handles.
type recorder struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *recorder) Enabled(context.Context, slog.Level) bool { return true }
func (h *recorder) WithAttrs([]slog.Attr) slog.Handler       { return h }
func (h *recorder) WithGroup(string) slog.Handler            { return h }
func (h *recorder) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r)
	return nil
}

func (h *recorder) messages() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for _, r := range h.records {
		out = append(out, r.Message)
	}
	return out
}

// callerPackage is the package of the function at pc, as Laravel's
// LOG_LEVEL overrides read it.
func callerPackage(pc uintptr) string {
	frame, _ := runtime.CallersFrames([]uintptr{pc}).Next()
	fn := frame.Function
	slash := strings.LastIndexByte(fn, '/')
	if dot := strings.IndexByte(fn[slash+1:], '.'); dot >= 0 {
		fn = fn[:slash+1+dot]
	}
	return fn
}

// useLog makes Iridium log every level to l for the test.
func useLog(t *testing.T, l logger.ILogger) {
	previous, level, enabled := logger.Log, logger.GetLevel(), logger.Enabled()
	logger.SetLogger(l)
	logger.SetLevel(iconfig.LogLevelDebug)
	logger.SetEnabled(true)
	t.Cleanup(func() {
		logger.SetLogger(previous)
		logger.SetLevel(level)
		logger.SetEnabled(enabled)
	})
}

func TestIridiumLogHoldsWhatIsLoggedWhileBuilding(t *testing.T) {
	out := &recorder{}
	l := &iridiumLog{building: true, to: func() slog.Handler { return out }}
	useLog(t, l)

	logger.Warn("Iridium is running with development settings (AppEnv %s)", "development")
	l.warn("iridium: a notice of the plugin's own", "APP_ENV", "qa")
	if got := out.messages(); len(got) != 0 {
		t.Fatalf("logged while building: %q", got)
	}

	l.built()
	logger.Info("a request was served")
	if got := out.messages(); len(got) != 1 || got[0] != "a request was served" {
		t.Fatalf("after the build, logged %q; want the new message at once", got)
	}

	if err := l.flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := []string{"a request was served", "Iridium is running with development settings (AppEnv development)", "iridium: a notice of the plugin's own"}
	if got := out.messages(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("after the flush, logged %q; want %q", got, want)
	}

	if pkg := callerPackage(out.records[1].PC); pkg != iridiumLogPackage {
		t.Errorf("Iridium's message names %s as its caller, want %s (LOG_LEVEL overrides read it)", pkg, iridiumLogPackage)
	}
	if pkg := callerPackage(out.records[2].PC); pkg != "github.com/goiridium/iridium-laravel" {
		t.Errorf("the plugin's notice names %s as its caller", pkg)
	}
	var attrs []string
	out.records[2].Attrs(func(a slog.Attr) bool { attrs = append(attrs, a.String()); return true })
	if strings.Join(attrs, " ") != "APP_ENV=qa" {
		t.Errorf("the plugin's notice has attributes %q, want APP_ENV=qa", attrs)
	}

	if err := l.flush(context.Background()); err != nil || len(out.messages()) != 3 {
		t.Error("a second flush logged the held messages again")
	}
}

func TestInstallLogKeepsTheAppsLogger(t *testing.T) {
	own := &iridiumLog{}
	useLog(t, own)
	installLog()
	if logger.Log != own {
		t.Error("installLog replaced a logger the app installed")
	}
}
