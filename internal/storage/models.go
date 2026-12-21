// Package storage persists Pulse monitors, check history and statistics in
// SQLite.
package storage

import (
	"errors"
	"math"
	"time"
)

// ErrNotFound is returned when a requested monitor (or its parent monitor for
// a check) does not exist.
var ErrNotFound = errors.New("storage: not found")

// RecentChecksLimit is the number of most recent checks returned with a
// monitor summary.
const RecentChecksLimit = 120

// timeLayout is a fixed-width UTC timestamp format (millisecond precision,
// literal Z suffix) so that lexicographic text ordering is chronological.
const timeLayout = "2006-01-02T15:04:05.000Z"

// formatTime renders t as fixed-width UTC text, truncating to milliseconds.
func formatTime(t time.Time) string {
	return t.UTC().Truncate(time.Millisecond).Format(timeLayout)
}

// parseTime parses a timestamp written by formatTime and returns it in UTC.
func parseTime(s string) (time.Time, error) {
	return time.Parse(timeLayout, s)
}

// RoundLatency rounds a latency in milliseconds to one decimal place.
func RoundLatency(ms float64) float64 {
	if math.IsNaN(ms) || math.IsInf(ms, 0) || ms < 0 {
		return 0
	}
	return math.Round(ms*10) / 10
}

// RoundPercent rounds a percentage to one decimal place.
func RoundPercent(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*10) / 10
}

// Monitor is a registered HTTP endpoint to watch.
type Monitor struct {
	ID              string
	Name            string
	URL             string
	IntervalSeconds int
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// Check is one recorded result of probing a monitor.
type Check struct {
	ID         int64
	MonitorID  string
	CheckedAt  time.Time
	StatusCode *int
	LatencyMS  float64
	Up         bool
	Error      string
}

// MonitorSummary is a monitor together with its latest check and aggregate
// check statistics.
type MonitorSummary struct {
	Monitor
	// LastCheck is nil while a monitor is pending (has no checks yet).
	LastCheck *Check
	// ChecksTotal and ChecksUp cover the entire check history of the monitor.
	ChecksTotal int64
	ChecksUp    int64
	// RecentChecks holds up to RecentChecksLimit checks ordered oldest to
	// newest. It is never nil.
	RecentChecks []Check
}

// Stats is the global dashboard aggregate across every monitor.
type Stats struct {
	TotalMonitors int
	Up            int
	Down          int
	Pending       int
	TotalChecks   int64
	UpChecks      int64
	DownChecks    int64
	// AvgLatencyMS is rounded to one decimal and nil when there are no checks.
	AvgLatencyMS *float64
	// LastCheckAt is nil when there are no checks.
	LastCheckAt *time.Time
}
