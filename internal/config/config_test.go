package config

import (
	"log/slog"
	"strings"
	"testing"
	"time"
)

func clearEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"PULSE_ADDR", "PULSE_DB_PATH", "PULSE_LOG_LEVEL", "PULSE_CHECK_TIMEOUT",
		"PULSE_DEFAULT_INTERVAL", "PULSE_MIN_INTERVAL", "PULSE_MAX_INTERVAL",
		"PULSE_SEED_DEMO", "PULSE_SHUTDOWN_TIMEOUT",
	} {
		t.Setenv(key, "")
	}
}

func TestLoadDefaults(t *testing.T) {
	clearEnv(t)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Addr != ":8080" {
		t.Errorf("Addr = %q, want :8080", cfg.Addr)
	}
	if cfg.DBPath != "./data/pulse.db" {
		t.Errorf("DBPath = %q, want ./data/pulse.db", cfg.DBPath)
	}
	if cfg.LogLevel != slog.LevelInfo {
		t.Errorf("LogLevel = %v, want info", cfg.LogLevel)
	}
	if cfg.CheckTimeout != 5*time.Second {
		t.Errorf("CheckTimeout = %v, want 5s", cfg.CheckTimeout)
	}
	if cfg.DefaultIntervalSeconds != 30 || cfg.MinIntervalSeconds != 5 || cfg.MaxIntervalSeconds != 86400 {
		t.Errorf("intervals = default %d min %d max %d, want 30/5/86400", cfg.DefaultIntervalSeconds, cfg.MinIntervalSeconds, cfg.MaxIntervalSeconds)
	}
	if !cfg.SeedDemo {
		t.Errorf("SeedDemo = false, want true")
	}
	if cfg.ShutdownTimeout != 15*time.Second {
		t.Errorf("ShutdownTimeout = %v, want 15s", cfg.ShutdownTimeout)
	}
}

func TestLoadOverrides(t *testing.T) {
	clearEnv(t)
	t.Setenv("PULSE_ADDR", "127.0.0.1:9090")
	t.Setenv("PULSE_DB_PATH", "/var/lib/pulse/pulse.db")
	t.Setenv("PULSE_LOG_LEVEL", "DEBUG")
	t.Setenv("PULSE_CHECK_TIMEOUT", "2500ms")
	t.Setenv("PULSE_MIN_INTERVAL", "2s")
	t.Setenv("PULSE_MAX_INTERVAL", "1h")
	t.Setenv("PULSE_DEFAULT_INTERVAL", "2500ms")
	t.Setenv("PULSE_SEED_DEMO", "false")
	t.Setenv("PULSE_SHUTDOWN_TIMEOUT", "20s")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Addr != "127.0.0.1:9090" || cfg.DBPath != "/var/lib/pulse/pulse.db" {
		t.Errorf("unexpected addr/db path: %q %q", cfg.Addr, cfg.DBPath)
	}
	if cfg.LogLevel != slog.LevelDebug {
		t.Errorf("LogLevel = %v, want debug", cfg.LogLevel)
	}
	if cfg.CheckTimeout != 2500*time.Millisecond {
		t.Errorf("CheckTimeout = %v, want 2.5s", cfg.CheckTimeout)
	}
	// Durations are truncated to whole seconds (1500ms -> 1s for min, 2500ms -> 2s for default).
	if cfg.MinIntervalSeconds != 2 || cfg.MaxIntervalSeconds != 3600 || cfg.DefaultIntervalSeconds != 2 {
		t.Errorf("intervals = min %d max %d default %d, want 2/3600/2", cfg.MinIntervalSeconds, cfg.MaxIntervalSeconds, cfg.DefaultIntervalSeconds)
	}
	if cfg.SeedDemo {
		t.Errorf("SeedDemo = true, want false")
	}
	if cfg.ShutdownTimeout != 20*time.Second {
		t.Errorf("ShutdownTimeout = %v, want 20s", cfg.ShutdownTimeout)
	}
}

func TestLoadErrors(t *testing.T) {
	cases := []struct {
		name    string
		env     map[string]string
		wantSub string
	}{
		{"bad log level", map[string]string{"PULSE_LOG_LEVEL": "verbose"}, "PULSE_LOG_LEVEL"},
		{"bad check timeout", map[string]string{"PULSE_CHECK_TIMEOUT": "soon"}, "PULSE_CHECK_TIMEOUT"},
		{"zero check timeout", map[string]string{"PULSE_CHECK_TIMEOUT": "0s"}, "PULSE_CHECK_TIMEOUT"},
		{"negative check timeout", map[string]string{"PULSE_CHECK_TIMEOUT": "-1s"}, "PULSE_CHECK_TIMEOUT"},
		{"huge check timeout", map[string]string{"PULSE_CHECK_TIMEOUT": "1h"}, "PULSE_CHECK_TIMEOUT"},
		{"zero shutdown timeout", map[string]string{"PULSE_SHUTDOWN_TIMEOUT": "0s"}, "PULSE_SHUTDOWN_TIMEOUT"},
		{"sub-second min", map[string]string{"PULSE_MIN_INTERVAL": "500ms"}, "PULSE_MIN_INTERVAL"},
		{"bad default interval", map[string]string{"PULSE_DEFAULT_INTERVAL": "abc"}, "PULSE_DEFAULT_INTERVAL"},
		{"min above max", map[string]string{"PULSE_MIN_INTERVAL": "2h", "PULSE_MAX_INTERVAL": "1h", "PULSE_DEFAULT_INTERVAL": "90m"}, "PULSE_MIN_INTERVAL"},
		{"default below min", map[string]string{"PULSE_DEFAULT_INTERVAL": "1s"}, "PULSE_DEFAULT_INTERVAL"},
		{"default above max", map[string]string{"PULSE_DEFAULT_INTERVAL": "48h"}, "PULSE_DEFAULT_INTERVAL"},
		{"max too large", map[string]string{"PULSE_MAX_INTERVAL": "8761h", "PULSE_DEFAULT_INTERVAL": "1h"}, "PULSE_MAX_INTERVAL"},
		{"bad seed bool", map[string]string{"PULSE_SEED_DEMO": "maybe"}, "PULSE_SEED_DEMO"},
		{"whitespace addr", map[string]string{"PULSE_ADDR": "127.0.0.1 :8080"}, "PULSE_ADDR"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearEnv(t)
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			_, err := Load()
			if err == nil {
				t.Fatalf("Load() error = nil, want error containing %q", tc.wantSub)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("Load() error = %q, want it to mention %q", err.Error(), tc.wantSub)
			}
		})
	}
}
