package api

import (
	"time"

	"pulse/internal/storage"
)

// CheckView is the JSON representation of one recorded check.
type CheckView struct {
	ID         int64   `json:"id"`
	MonitorID  string  `json:"monitor_id"`
	CheckedAt  string  `json:"checked_at"`
	Status     string  `json:"status"`
	StatusCode *int    `json:"status_code"`
	LatencyMS  float64 `json:"latency_ms"`
	Error      string  `json:"error"`
}

// MonitorView is the JSON representation of a monitor plus its latest state,
// aggregate figures and 15-minute check strip.
type MonitorView struct {
	ID              string      `json:"id"`
	Name            string      `json:"name"`
	URL             string      `json:"url"`
	IntervalSeconds int         `json:"interval_seconds"`
	CreatedAt       string      `json:"created_at"`
	UpdatedAt       string      `json:"updated_at"`
	Status          string      `json:"status"`
	LastCheckedAt   *string     `json:"last_checked_at"`
	LastStatusCode  *int        `json:"last_status_code"`
	LastLatencyMS   *float64    `json:"last_latency_ms"`
	LastError       string      `json:"last_error"`
	UptimePercent   *float64    `json:"uptime_percent"`
	ChecksTotal     int64       `json:"checks_total"`
	ChecksUp        int64       `json:"checks_up"`
	RecentChecks    []CheckView `json:"recent_checks"`
}

type monitorListResponse struct {
	Monitors    []MonitorView `json:"monitors"`
	GeneratedAt string        `json:"generated_at"`
}

type checkListResponse struct {
	Checks []CheckView `json:"checks"`
}

type statsResponse struct {
	TotalMonitors        int      `json:"total_monitors"`
	Up                   int      `json:"up"`
	Down                 int      `json:"down"`
	Pending              int      `json:"pending"`
	OverallUptimePercent *float64 `json:"overall_uptime_percent"`
	TotalChecks          int64    `json:"total_checks"`
	UpChecks             int64    `json:"up_checks"`
	DownChecks           int64    `json:"down_checks"`
	AvgLatencyMS         *float64 `json:"avg_latency_ms"`
	LastCheckAt          *string  `json:"last_check_at"`
}

type healthResponse struct {
	Status  string `json:"status"`
	Version string `json:"version"`
	Time    string `json:"time"`
}

type degradedResponse struct {
	Status string `json:"status"`
}

// checkStatus maps a check result to its API status string.
func checkStatus(up bool) string {
	if up {
		return "up"
	}
	return "down"
}

// toCheckView converts a stored check to its JSON view. Nil status codes stay
// nil so they serialize as null; latency is rounded to one decimal.
func toCheckView(c storage.Check) CheckView {
	return CheckView{
		ID:         c.ID,
		MonitorID:  c.MonitorID,
		CheckedAt:  formatTimestamp(c.CheckedAt),
		Status:     checkStatus(c.Up),
		StatusCode: c.StatusCode,
		LatencyMS:  storage.RoundLatency(c.LatencyMS),
		Error:      c.Error,
	}
}

// toCheckViews converts a slice of checks preserving order. The result is
// always non-nil so it marshals as [] rather than null.
func toCheckViews(checks []storage.Check) []CheckView {
	out := make([]CheckView, 0, len(checks))
	for _, c := range checks {
		out = append(out, toCheckView(c))
	}
	return out
}

// toMonitorView builds the full monitor view from a storage summary. A
// summary without a last check is rendered as pending with null figures and
// an empty recent_checks array.
func toMonitorView(sum storage.MonitorSummary) MonitorView {
	v := MonitorView{
		ID:              sum.ID,
		Name:            sum.Name,
		URL:             sum.URL,
		IntervalSeconds: sum.IntervalSeconds,
		CreatedAt:       formatTimestamp(sum.CreatedAt),
		UpdatedAt:       formatTimestamp(sum.UpdatedAt),
		Status:          "pending",
		LastError:       "",
		ChecksTotal:     sum.ChecksTotal,
		ChecksUp:        sum.ChecksUp,
		RecentChecks:    toCheckViews(sum.RecentChecks),
	}
	if sum.LastCheck != nil {
		lc := sum.LastCheck
		v.Status = checkStatus(lc.Up)
		checkedAt := formatTimestamp(lc.CheckedAt)
		v.LastCheckedAt = &checkedAt
		if lc.StatusCode != nil {
			code := *lc.StatusCode
			v.LastStatusCode = &code
		}
		latency := storage.RoundLatency(lc.LatencyMS)
		v.LastLatencyMS = &latency
		v.LastError = lc.Error
		if sum.ChecksTotal > 0 {
			pct := storage.RoundPercent(float64(sum.ChecksUp) / float64(sum.ChecksTotal) * 100)
			v.UptimePercent = &pct
		}
	}
	return v
}

// toStatsResponse maps storage stats to the /api/stats response, deriving the
// overall uptime percentage from the global check counts.
func toStatsResponse(st storage.Stats) statsResponse {
	resp := statsResponse{
		TotalMonitors: st.TotalMonitors,
		Up:            st.Up,
		Down:          st.Down,
		Pending:       st.Pending,
		TotalChecks:   st.TotalChecks,
		UpChecks:      st.UpChecks,
		DownChecks:    st.DownChecks,
	}
	if st.TotalChecks > 0 {
		pct := storage.RoundPercent(float64(st.UpChecks) / float64(st.TotalChecks) * 100)
		resp.OverallUptimePercent = &pct
	}
	if st.AvgLatencyMS != nil {
		avg := storage.RoundLatency(*st.AvgLatencyMS)
		resp.AvgLatencyMS = &avg
	}
	if st.LastCheckAt != nil {
		s := formatTimestamp(*st.LastCheckAt)
		resp.LastCheckAt = &s
	}
	return resp
}

// nowTimestamp returns the current UTC time truncated to milliseconds, used
// for generated_at and health timestamps.
func nowTimestamp() string {
	return formatTimestamp(time.Now().UTC().Truncate(time.Millisecond))
}
