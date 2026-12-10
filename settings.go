package iridiumlaravel

import (
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"go.laravel.com/config"

	iconfig "github.com/goiridium/iridium/config"
)

// configure fills Iridium's settings from Laravel's where the app left
// Iridium's default, so an app configures both through .env and sets APP_KEY
// once. warn reports a setting it couldn't carry over.
//
// Iridium's cookie settings are left alone. Its defaults (SameSite=Strict,
// HttpOnly, host-only, path /) are stricter than Laravel's session cookie's
// (SameSite=Lax by default), and a SESSION_PATH other than / would hide
// Iridium's cookies from its own routes. Secure needs nothing either: Iridium
// sets it outside development, and CookieSecure overrides that.
func configure(cfg *config.Config, ic *iconfig.IridiumConfig, warn func(msg string, args ...any)) error {
	defaults := iconfig.New()
	if ic.AppKey == "" || ic.AppEncryptionKey == "" {
		master, err := decodeLaravelKey(cfg.App.Key)
		if err != nil {
			return fmt.Errorf("iridium: %w", err)
		}
		if ic.AppKey == "" {
			if ic.AppKey, err = derive(master, "iridium app key", 64); err != nil {
				return err
			}
		}
		if ic.AppEncryptionKey == "" {
			if ic.AppEncryptionKey, err = derive(master, "iridium encryption key", 32); err != nil {
				return err
			}
		}
	}
	if ic.AppName == "" || ic.AppName == defaults.AppName {
		ic.AppName = cfg.App.Name
	}
	if ic.AppEnv == iconfig.EnvProduction {
		env, known := environment(cfg.App.Env)
		if !known {
			warn("iridium: APP_ENV names an environment Iridium doesn't know, so Iridium runs with production settings: set Config().AppEnv to choose others",
				"APP_ENV", string(cfg.App.Env))
		}
		ic.AppEnv = env
	}
	// Laravel stores and compares times in UTC.
	if ic.TimeZone == nil || ic.TimeZone == time.Local {
		ic.TimeZone = time.UTC
	}
	ic.RootFileStoragePath = underBase(cfg, ic.RootFileStoragePath)
	ic.RootFileTempStoragePath = underBase(cfg, ic.RootFileTempStoragePath)
	if ic.InternalLogLevel == defaults.InternalLogLevel {
		ic.InternalLogLevel = iridiumLevel(cfg.Log)
	}
	return nil
}

// environment maps Laravel's APP_ENV to Iridium's environment: local is
// development, testing is test, and staging and production are production.
// Other names go through Iridium's ParseEnv; known is false for a name
// neither knows, which runs as production.
func environment(env config.Environment) (_ iconfig.Env, known bool) {
	switch env {
	case config.Local:
		return iconfig.EnvDevelopment, true
	case config.Testing:
		return iconfig.EnvTest, true
	case config.Staging, config.Production:
		return iconfig.EnvProduction, true
	}
	return iconfig.ParseEnv(string(env))
}

// underBase resolves a relative storage path against Laravel's base path, as
// Laravel resolves its own, rather than the working directory.
func underBase(cfg *config.Config, path string) string {
	if path == "" || filepath.IsAbs(path) || cfg.App.BasePath == "" {
		return path
	}
	return filepath.Join(cfg.App.BasePath, path)
}

// iridiumLevel is the least severe level Laravel's log keeps from Iridium:
// a LOG_LEVEL override naming Iridium's logger package if there is one, and
// otherwise the lowest of the channels' levels. Iridium drops what is below
// it before formatting it.
func iridiumLevel(log config.Log) iconfig.LogLevel {
	level, ok := packageOverride(log.Levels, iridiumLogPackage)
	if !ok {
		level = log.Level
		for i, channel := range log.Channels {
			channelLevel := log.Level
			if channel.Level != nil {
				channelLevel = channel.Level.Level()
			}
			if i == 0 || channelLevel < level {
				level = channelLevel
			}
		}
	}
	switch {
	case level <= slog.LevelDebug:
		return iconfig.LogLevelDebug
	case level <= slog.LevelInfo:
		return iconfig.LogLevelInfo
	case level <= slog.LevelWarn:
		return iconfig.LogLevelWarn
	}
	return iconfig.LogLevelError
}

// packageOverride finds the LOG_LEVEL override for a Go package as Laravel
// does: by its full import path, or else the longest override that is its
// trailing path segments (such as "iridium/core/logger").
func packageOverride(overrides map[string]slog.Level, pkg string) (slog.Level, bool) {
	if level, ok := overrides[pkg]; ok {
		return level, true
	}
	var found slog.Level
	longest := 0
	for pattern, level := range overrides {
		if len(pattern) > longest && strings.HasSuffix(pkg, "/"+pattern) {
			found, longest = level, len(pattern)
		}
	}
	return found, longest > 0
}

// decodeLaravelKey reads APP_KEY ("base64:..." or raw text).
func decodeLaravelKey(key string) ([]byte, error) {
	if key == "" {
		return nil, errors.New("APP_KEY is empty: run key:generate")
	}
	if rest, ok := strings.CutPrefix(key, "base64:"); ok {
		b, err := base64.StdEncoding.DecodeString(rest)
		if err != nil {
			return nil, fmt.Errorf("APP_KEY: %w", err)
		}
		return b, nil
	}
	return []byte(key), nil
}

// derive gives Iridium keys of its own from Laravel's, so neither framework's
// cookies can be read or forged with the other's key.
func derive(master []byte, info string, n int) (string, error) {
	b, err := hkdf.Key(sha256.New, master, nil, info, n)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

// missingSettings names the Laravel settings Iridium can't start without.
func missingSettings(cfg *config.Config) []string {
	var missing []string
	if cfg.App.Key == "" {
		missing = append(missing, "APP_KEY")
	}
	if cfg.Database.URL == "" {
		missing = append(missing, "DATABASE_URL")
	}
	return missing
}
