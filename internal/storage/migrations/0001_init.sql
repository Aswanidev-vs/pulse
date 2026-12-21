-- Initial Pulse schema: monitors, check history and key/value metadata.

CREATE TABLE monitors (
    id               TEXT PRIMARY KEY,
    name             TEXT NOT NULL,
    url              TEXT NOT NULL,
    interval_seconds INTEGER NOT NULL CHECK (interval_seconds >= 1),
    created_at       TEXT NOT NULL,
    updated_at       TEXT NOT NULL
);

CREATE TABLE checks (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    monitor_id  TEXT NOT NULL REFERENCES monitors(id) ON DELETE CASCADE,
    checked_at  TEXT NOT NULL,
    status_code INTEGER NULL,
    latency_ms  REAL NOT NULL,
    up          INTEGER NOT NULL CHECK (up IN (0, 1)),
    "error"     TEXT NOT NULL DEFAULT ''
);

-- Serves latest-check lookups, per-monitor history and recent-check windows.
CREATE INDEX idx_checks_monitor_checked_at ON checks (monitor_id, checked_at DESC, id DESC);

-- Serves global check aggregates and latest-check timestamp.
CREATE INDEX idx_checks_checked_at ON checks (checked_at DESC);

CREATE TABLE meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
