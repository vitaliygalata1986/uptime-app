-- +goose Up
ALTER TABLE monitors
    ADD COLUMN revision BIGINT NOT NULL DEFAULT 1,
    ADD COLUMN check_status TEXT NOT NULL DEFAULT 'inactive'
        CHECK (check_status IN ('inactive', 'pending', 'up', 'down', 'blocked')),
    ADD COLUMN next_check_at TIMESTAMPTZ,
    ADD COLUMN lease_id UUID,
    ADD COLUMN lease_until TIMESTAMPTZ,
    ADD COLUMN last_checked_at TIMESTAMPTZ,
    ADD COLUMN last_http_status INTEGER,
    ADD COLUMN last_check_error TEXT NOT NULL DEFAULT '';

CREATE INDEX monitors_next_check_idx ON monitors (next_check_at, id) WHERE next_check_at IS NOT NULL;

CREATE TABLE monitor_availability (
    monitor_id BIGINT NOT NULL REFERENCES monitors(id) ON DELETE CASCADE,
    bucket_seconds INTEGER NOT NULL CHECK (bucket_seconds IN (60, 3600)),
    bucket_start TIMESTAMPTZ NOT NULL,
    successful BIGINT NOT NULL CHECK (successful >= 0),
    failed BIGINT NOT NULL CHECK (failed >= 0),
    PRIMARY KEY (monitor_id, bucket_seconds, bucket_start)
);
CREATE INDEX monitor_availability_retention_idx ON monitor_availability (bucket_seconds, bucket_start);

-- +goose Down
DROP TABLE monitor_availability;
DROP INDEX monitors_next_check_idx;
ALTER TABLE monitors
    DROP COLUMN revision,
    DROP COLUMN check_status,
    DROP COLUMN next_check_at,
    DROP COLUMN lease_id,
    DROP COLUMN lease_until,
    DROP COLUMN last_checked_at,
    DROP COLUMN last_http_status,
    DROP COLUMN last_check_error;
