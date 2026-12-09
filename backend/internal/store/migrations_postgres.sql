-- PostgreSQL schema. Same tables and columns as migrations.sql (SQLite).
-- Timestamps are Unix milliseconds, so they need BIGINT (INTEGER is 32-bit
-- in PostgreSQL). retention_days is BIGINT too: the TTL query multiplies it
-- by 86400000, which overflows a 32-bit integer from 25 days on.
CREATE TABLE IF NOT EXISTS rooms (
    id              TEXT PRIMARY KEY,
    code            TEXT UNIQUE NOT NULL,
    topic           TEXT,
    phase           TEXT NOT NULL DEFAULT 'voting',
    round_number    BIGINT NOT NULL DEFAULT 1,
    created_at      BIGINT NOT NULL,
    last_active_at  BIGINT NOT NULL,
    retention_days  BIGINT, -- NULL = inherit the global default from settings
    admin_note      TEXT    -- admin-only memo, never sent to room participants
);

CREATE INDEX IF NOT EXISTS idx_rooms_last_active ON rooms(last_active_at);

CREATE TABLE IF NOT EXISTS participants (
    id             TEXT PRIMARY KEY,
    room_id        TEXT NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
    name           TEXT NOT NULL,
    default_mode   TEXT NOT NULL DEFAULT 'voter',
    joined_at      BIGINT NOT NULL,
    last_seen_at   BIGINT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_participants_room ON participants(room_id);

CREATE TABLE IF NOT EXISTS votes (
    participant_id  TEXT PRIMARY KEY REFERENCES participants(id) ON DELETE CASCADE,
    room_id         TEXT NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
    round_number    BIGINT NOT NULL,
    value           TEXT,
    is_spectating   BIGINT NOT NULL DEFAULT 0, -- 0/1, same as SQLite
    updated_at      BIGINT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_votes_room ON votes(room_id);

CREATE TABLE IF NOT EXISTS settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

INSERT INTO settings(key, value) VALUES ('retention_days', '7') ON CONFLICT (key) DO NOTHING;
