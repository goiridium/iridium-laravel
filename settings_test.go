package iridiumlaravel

import (
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"go.laravel.com/config"

	iconfig "github.com/goiridium/iridium/config"
)

func laravelConfig() *config.Config {
	cfg := &config.Config{}
	cfg.App.Name = "Shop"
	cfg.App.Env = config.Testing
	cfg.App.Key = "base64:J63qRTDLub5NuZvP+kb8YIorGS6qFYHKVo6u7179stY="
	cfg.App.BasePath = "/srv/shop"
	cfg.Log.Level = slog.LevelWarn
	return cfg
}

func TestEnvironment(t *testing.T) {
	for _, tc := range []struct {
		laravel config.Environment
		want    iconfig.Env
		known   bool
	}{
		{config.Local, iconfig.EnvDevelopment, true},
		{config.Testing, iconfig.EnvTest, true},
		{config.Staging, iconfig.EnvProduction, true},
		{config.Production, iconfig.EnvProduction, true},
		{"dev", iconfig.EnvDevelopment, true},
		{"qa", iconfig.EnvProduction, false},
	} {
		got, known := environment(tc.laravel)
		if got != tc.want || known != tc.known {
			t.Errorf("environment(%q) = %v, %v; want %v, %v", tc.laravel, got, known, tc.want, tc.known)
		}
	}
}

func TestConfigureFillsIridiumsDefaults(t *testing.T) {
	ic := iconfig.New()
	if err := configure(laravelConfig(), ic, func(string, ...any) { t.Error("unexpected warning") }); err != nil {
		t.Fatal(err)
	}
	if ic.AppKey == "" || ic.AppEncryptionKey == "" {
		t.Error("keys weren't derived from APP_KEY")
	}
	if ic.AppName != "Shop" {
		t.Errorf("AppName = %q, want Laravel's", ic.AppName)
	}
	if ic.AppEnv != iconfig.EnvTest {
		t.Errorf("AppEnv = %v, want test for APP_ENV=testing", ic.AppEnv)
	}
	if ic.TimeZone != time.UTC {
		t.Errorf("TimeZone = %v, want UTC", ic.TimeZone)
	}
	if want := filepath.Join("/srv/shop", "storage", "files"); ic.RootFileStoragePath != want {
		t.Errorf("RootFileStoragePath = %q, want %q", ic.RootFileStoragePath, want)
	}
	if want := filepath.Join("/srv/shop", "storage", "tmp"); ic.RootFileTempStoragePath != want {
		t.Errorf("RootFileTempStoragePath = %q, want %q", ic.RootFileTempStoragePath, want)
	}
	if ic.InternalLogLevel != iconfig.LogLevelWarn {
		t.Errorf("InternalLogLevel = %v, want warn for LOG_LEVEL=warning", ic.InternalLogLevel)
	}
	defaults := iconfig.New()
	if ic.CookieSameSite != defaults.CookieSameSite || ic.CookiePath != defaults.CookiePath || ic.CookieDomain != defaults.CookieDomain {
		t.Error("Iridium's cookie settings changed: they should keep Iridium's defaults")
	}
}

func TestConfigureKeepsTheAppsSettings(t *testing.T) {
	zone := time.FixedZone("UTC+2", 2*60*60)
	ic := iconfig.New()
	ic.AppKey, ic.AppEncryptionKey = "own key", "own encryption key"
	ic.AppName = "Back office"
	ic.AppEnv = iconfig.EnvDevelopment
	ic.TimeZone = zone
	ic.RootFileStoragePath = "/data/files"
	ic.InternalLogLevel = iconfig.LogLevelError
	if err := configure(laravelConfig(), ic, func(string, ...any) {}); err != nil {
		t.Fatal(err)
	}
	if ic.AppKey != "own key" || ic.AppEncryptionKey != "own encryption key" || ic.AppName != "Back office" ||
		ic.AppEnv != iconfig.EnvDevelopment || ic.TimeZone != zone || ic.RootFileStoragePath != "/data/files" ||
		ic.InternalLogLevel != iconfig.LogLevelError {
		t.Errorf("configure replaced settings the app chose: %+v", ic)
	}
}

func TestConfigureWarnsOfAnUnknownEnvironment(t *testing.T) {
	cfg := laravelConfig()
	cfg.App.Env = "qa"
	var warnings []string
	ic := iconfig.New()
	if err := configure(cfg, ic, func(msg string, _ ...any) { warnings = append(warnings, msg) }); err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 1 || ic.AppEnv != iconfig.EnvProduction {
		t.Errorf("APP_ENV=qa: %d warnings and AppEnv %v; want one warning and production", len(warnings), ic.AppEnv)
	}
}

func TestIridiumLevel(t *testing.T) {
	debug := slog.LevelDebug
	warn := slog.LevelWarn
	for _, tc := range []struct {
		name string
		log  config.Log
		want iconfig.LogLevel
	}{
		{"LOG_LEVEL", config.Log{Level: slog.LevelInfo}, iconfig.LogLevelInfo},
		{"a channel below LOG_LEVEL", config.Log{Level: slog.LevelError, Channels: []config.LogChannel{{Name: "stderr"}, {Name: "daily", Level: debug}}}, iconfig.LogLevelDebug},
		{"every channel above LOG_LEVEL", config.Log{Level: slog.LevelDebug, Channels: []config.LogChannel{{Name: "stderr", Level: warn}}}, iconfig.LogLevelWarn},
		{"an override for Iridium's logger", config.Log{Level: slog.LevelError, Levels: map[string]slog.Level{"iridium/core/logger": slog.LevelDebug}}, iconfig.LogLevelDebug},
		{"an override for another package", config.Log{Level: slog.LevelError, Levels: map[string]slog.Level{"orders": slog.LevelDebug}}, iconfig.LogLevelError},
	} {
		if got := iridiumLevel(tc.log); got != tc.want {
			t.Errorf("%s: iridiumLevel = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestPackageOverride(t *testing.T) {
	overrides := map[string]slog.Level{
		"logger":                     slog.LevelWarn,
		"iridium/core/logger":        slog.LevelInfo,
		"core/log":                   slog.LevelError,
		"github.com/acme/app/orders": slog.LevelDebug,
	}
	for pkg, want := range map[string]slog.Level{
		iridiumLogPackage:            slog.LevelInfo, // the longest matching suffix
		"github.com/acme/app/logger": slog.LevelWarn,
		"github.com/acme/app/orders": slog.LevelDebug, // the full import path
	} {
		if got, ok := packageOverride(overrides, pkg); !ok || got != want {
			t.Errorf("packageOverride(%q) = %v, %v; want %v", pkg, got, ok, want)
		}
	}
	if _, ok := packageOverride(overrides, "github.com/acme/app/catalog"); ok {
		t.Error("an override matched a package it doesn't name")
	}
}
