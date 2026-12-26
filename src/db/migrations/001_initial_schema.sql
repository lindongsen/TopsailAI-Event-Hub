-- Initial schema for event_hub.
--
-- This is the only migration. The project is unreleased and has no deployed
-- database, so a schema change is applied by editing this file and recreating a
-- development database. There is no migration chain to preserve, no compatibility
-- layer, and no upgrade path from an older schema: a database that does not match
-- this file is simply recreated.
--
-- Design constraints enforced here:
--   * No identity column exists. Identity is validated at the API boundary and
--     reserved for a future permission system; it is never stored.
--   * Every record carries explicit origin fields so where data came from stays
--     answerable after storage.
--   * Timestamps are BIGINT millisecond values, never a database-specific type.
--   * The third rule type is an action rule: an event is labelled, and a label
--     triggers a behaviour. Notification is the MVP's only behaviour kind.

CREATE TABLE IF NOT EXISTS events (
    id              TEXT PRIMARY KEY,
    source          TEXT NOT NULL,
    type            TEXT NOT NULL,
    intake_path     TEXT NOT NULL,
    signal_rule_id  TEXT NOT NULL DEFAULT '',
    subject         TEXT NOT NULL DEFAULT '',
    data            TEXT NOT NULL DEFAULT '',
    cloud_event_id  TEXT NOT NULL DEFAULT '',
    create_at_ms    BIGINT NOT NULL,
    update_at_ms    BIGINT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_events_source ON events (source);
CREATE INDEX IF NOT EXISTS idx_events_type ON events (type);
CREATE INDEX IF NOT EXISTS idx_events_intake_path ON events (intake_path);
CREATE INDEX IF NOT EXISTS idx_events_create_at_ms ON events (create_at_ms);
CREATE INDEX IF NOT EXISTS idx_events_cloud_event_id ON events (cloud_event_id);
CREATE INDEX IF NOT EXISTS idx_events_source_cloud_event_id ON events (source, cloud_event_id);

CREATE TABLE IF NOT EXISTS event_labels (
    event_id     TEXT NOT NULL REFERENCES events (id) ON DELETE CASCADE,
    label_key    TEXT NOT NULL,
    label_value  TEXT NOT NULL,
    create_at_ms BIGINT NOT NULL,
    PRIMARY KEY (event_id, label_key)
);

CREATE INDEX IF NOT EXISTS idx_event_labels_key_value ON event_labels (label_key, label_value);

CREATE TABLE IF NOT EXISTS signals (
    id           TEXT PRIMARY KEY,
    source       TEXT NOT NULL,
    type         TEXT NOT NULL,
    data         TEXT NOT NULL DEFAULT '',
    create_at_ms BIGINT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_signals_source ON signals (source);

CREATE TABLE IF NOT EXISTS signal_rules (
    id           TEXT PRIMARY KEY,
    name         TEXT NOT NULL,
    enabled      BOOLEAN NOT NULL DEFAULT TRUE,
    priority     INTEGER NOT NULL DEFAULT 0,
    conditions   TEXT NOT NULL DEFAULT '[]',
    create_at_ms BIGINT NOT NULL,
    update_at_ms BIGINT NOT NULL
);

CREATE TABLE IF NOT EXISTS label_rules (
    id           TEXT PRIMARY KEY,
    name         TEXT NOT NULL,
    enabled      BOOLEAN NOT NULL DEFAULT TRUE,
    priority     INTEGER NOT NULL DEFAULT 0,
    conditions   TEXT NOT NULL DEFAULT '[]',
    labels       TEXT NOT NULL DEFAULT '{}',
    create_at_ms BIGINT NOT NULL,
    update_at_ms BIGINT NOT NULL
);

CREATE TABLE IF NOT EXISTS action_rules (
    id           TEXT PRIMARY KEY,
    name         TEXT NOT NULL,
    enabled      BOOLEAN NOT NULL DEFAULT TRUE,
    priority     INTEGER NOT NULL DEFAULT 0,
    conditions   TEXT NOT NULL DEFAULT '[]',
    channel_id   TEXT NOT NULL,
    create_at_ms BIGINT NOT NULL,
    update_at_ms BIGINT NOT NULL
);

CREATE TABLE IF NOT EXISTS channels (
    id           TEXT PRIMARY KEY,
    name         TEXT NOT NULL,
    kind         TEXT NOT NULL,
    config       TEXT NOT NULL DEFAULT '{}',
    enabled      BOOLEAN NOT NULL DEFAULT TRUE,
    create_at_ms BIGINT NOT NULL,
    update_at_ms BIGINT NOT NULL
);

CREATE TABLE IF NOT EXISTS deliveries (
    id                TEXT PRIMARY KEY,
    event_id          TEXT NOT NULL REFERENCES events (id) ON DELETE CASCADE,
    action_rule_id    TEXT NOT NULL,
    channel_id        TEXT NOT NULL,
    status            TEXT NOT NULL,
    attempts          INTEGER NOT NULL DEFAULT 0,
    last_error        TEXT NOT NULL DEFAULT '',
    result_status     TEXT NOT NULL DEFAULT '',
    result            TEXT NOT NULL DEFAULT '',
    next_attempt_at_ms BIGINT NOT NULL DEFAULT 0,
    create_at_ms      BIGINT NOT NULL,
    update_at_ms      BIGINT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_deliveries_event_id ON deliveries (event_id);
CREATE INDEX IF NOT EXISTS idx_deliveries_status ON deliveries (status);
CREATE INDEX IF NOT EXISTS idx_deliveries_action_rule_id ON deliveries (action_rule_id);
CREATE INDEX IF NOT EXISTS idx_deliveries_result_status ON deliveries (result_status);

-- The claim query filters on status, the attempt budget, and the next-attempt
-- timestamp, so the index matches that predicate order.
CREATE INDEX IF NOT EXISTS idx_deliveries_claim
    ON deliveries (status, next_attempt_at_ms, attempts);
