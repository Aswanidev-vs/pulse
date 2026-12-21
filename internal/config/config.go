// Package config loads and validates Pulse runtime configuration from the
// process environment.
package config

import (
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"
)

// Defaults for every supported environment variable.
const (
	DefaultAddr            = ":8080"
	DefaultDBPath          = "./data/pulse.db"
	DefaultLogLevel        = "info"
	DefaultCheckTimeout    = 5 * time.Second
	DefaultInterval        = 30 * time.Second
	DefaultMinInterval     = 5 * time.Second
	DefaultMaxInterval     = 24 * time.Hour
	DefaultSeedDemo        = true
	DefaultShutdownTimeout = 15 * time.Second
)

// Upper bounds used for range validation.
const (
	// MaxIntervalSeconds bounds PULSE_MAX_INTERVAL (and therefore every stored
	// interval) to one year in whole seconds.
	MaxIntervalSeconds = 365 * 24 * 60 * 60
	// MaxTimeout is the largest accepted value for PULSE_CHECK_TIMEOUT and
	// PULSE_SHUTDOWN_TIMEOUT.
	MaxTimeout = 10 * time.Minute
)

// Config is the fully validated runtime configuration for a Pulse process.
type Config struct {
	Addr                   string
	DBPath                 string
	LogLevel               slog.Level
	CheckTimeout           time.Duration
	DefaultIntervalSeconds int
	MinIntervalSeconds     int
	MaxIntervalSeconds     int
	SeedDemo               bool
	ShutdownTimeout        time.Duration
}

// Default returns the configuration that applies when no environment
// variables are set.
func Default() Config {
	return Config{
		Addr:                   DefaultAddr,
		DBPath:                 DefaultDBPath,
		LogLevel:               slog.LevelInfo,
		CheckTimeout:           DefaultCheckTimeout,
		DefaultIntervalSeconds: int(DefaultInterval / time.Second),
		MinIntervalSeconds:     int(DefaultMinInterval / time.Second),
		MaxIntervalSeconds:     int(DefaultMaxInterval / time.Second),
		SeedDemo:               DefaultSeedDemo,
		ShutdownTimeout:        DefaultShutdownTimeout,
	}
}

// Load reads PULSE_* environment variables, applies defaults for unset or
// empty values and validates the result.
func Load() (Config, error) {
	cfg := Default()

	cfg.Addr = envString("PULSE_ADDR", DefaultAddr)
	if strings.ContainsAny(cfg.Addr, " \t\r\n") {
		return Config{}, fmt.Errorf("PULSE_ADDR: must not contain whitespace")
	}

	cfg.DBPath = envString("PULSE_DB_PATH", DefaultDBPath)

	level, err := parseLogLevel(envString("PULSE_LOG_LEVEL", DefaultLogLevel))
	if err != nil {
		return Config{}, err
	}
	cfg.LogLevel = level

	checkTimeout, err := parseDuration("PULSE_CHECK_TIMEOUT", DefaultCheckTimeout)
	if err != nil {
		return Config{}, err
	}
	if checkTimeout > MaxTimeout {
		return Config{}, fmt.Errorf("PULSE_CHECK_TIMEOUT: must not exceed %s", MaxTimeout)
	}
	cfg.CheckTimeout = checkTimeout

	shutdownTimeout, err := parseDuration("PULSE_SHUTDOWN_TIMEOUT", DefaultShutdownTimeout)
	if err != nil {
		return Config{}, err
	}
	if shutdownTimeout > MaxTimeout {
		return Config{}, fmt.Errorf("PULSE_SHUTDOWN_TIMEOUT: must not exceed %s", MaxTimeout)
	}
	cfg.ShutdownTimeout = shutdownTimeout

	minInterval, err := parseInterval("PULSE_MIN_INTERVAL", DefaultMinInterval)
	if err != nil {
		return Config{}, err
	}
	maxInterval, err := parseInterval("PULSE_MAX_INTERVAL", DefaultMaxInterval)
	if err != nil {
		return Config{}, err
	}
	defaultInterval, err := parseInterval("PULSE_DEFAULT_INTERVAL", DefaultInterval)
	if err != nil {
		return Config{}, err
	}
	if maxInterval > MaxIntervalSeconds {
		return Config{}, fmt.Errorf("PULSE_MAX_INTERVAL: must not exceed %d seconds", MaxIntervalSeconds)
	}
	if minInterval > maxInterval {
		return Config{}, fmt.Errorf("PULSE_MIN_INTERVAL: must not be greater than PULSE_MAX_INTERVAL (%d > %d seconds)", minInterval, maxInterval)
	}
	if defaultInterval < minInterval || defaultInterval > maxInterval {
		return Config{}, fmt.Errorf("PULSE_DEFAULT_INTERVAL: must be between PULSE_MIN_INTERVAL and PULSE_MAX_INTERVAL (%d..%d seconds), got %d", minInterval, maxInterval, defaultInterval)
	}
	cfg.MinIntervalSeconds = minInterval
	cfg.MaxIntervalSeconds = maxInterval
	cfg.DefaultIntervalSeconds = defaultInterval

	seedDemo, err := parseBool("PULSE_SEED_DEMO", DefaultSeedDemo)
	if err != nil {
		return Config{}, err
	}
	cfg.SeedDemo = seedDemo

	return cfg, nil
}

func envString(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func parseLogLevel(raw string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("PULSE_LOG_LEVEL: must be one of debug, info, warn, error; got %q", raw)
	}
}

func parseDuration(key string, fallback time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s: invalid duration %q (examples: 5s, 500ms, 2m)", key, raw)
	}
	if d <= 0 {
		return 0, fmt.Errorf("%s: must be greater than zero, got %s", key, raw)
	}
	return d, nil
}

// parseInterval parses an interval duration and converts it to whole seconds,
// truncating any fractional second.
func parseInterval(key string, fallback time.Duration) (int, error) {
	d, err := parseDuration(key, fallback)
	if err != nil {
		return 0, err
	}
	if d < time.Second {
		return 0, fmt.Errorf("%s: must be at least 1s, got %s", key, d)
	}
	seconds := d / time.Second
	if seconds > MaxIntervalSeconds {
		return 0, fmt.Errorf("%s: must not exceed %d seconds", key, MaxIntervalSeconds)
	}
	return int(seconds), nil
}

func parseBool(key string, fallback bool) (bool, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s: invalid boolean %q (use true or false)", key, raw)
	}
	return v, nil
}
