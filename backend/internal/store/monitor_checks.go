package store

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// MonitorCheckJob identifies a scheduled attempt and the settings it was claimed for.
type MonitorCheckJob struct {
	ID              uint64
	URL             string
	Revision        int64
	IntervalSeconds int
	NextCheckAt     time.Time
	LeaseID         string
}

// MonitorCheckResult holds an observation. An empty status defers the job without recording a result.
type MonitorCheckResult struct {
	StartedAt  time.Time
	Status     string
	HTTPStatus *int
	Reason     string
}

// AvailabilityBucket counts the completed observations in one UTC time bucket.
type AvailabilityBucket struct {
	BucketStart time.Time `json:"bucket_start"`
	Successful  int64     `json:"successful"`
	Failed      int64     `json:"failed"`
}

// AvailabilityWindow selects a resolution and the oldest bucket included in a read.
type AvailabilityWindow struct {
	BucketSeconds int
	From          time.Time
	To            time.Time
}

// ClaimMonitorChecks leases due work for 20 seconds and returns only work this caller can start.
func (s *Store) ClaimMonitorChecks(ctx context.Context, limit int) ([]MonitorCheckJob, error) {
	jobs := make([]MonitorCheckJob, 0, limit)
	err := s.db.WithContext(ctx).Raw(`
		WITH due AS (
			SELECT id FROM monitors
			WHERE next_check_at <= statement_timestamp()
			  AND (lease_until IS NULL OR lease_until <= statement_timestamp())
			ORDER BY next_check_at, id
			LIMIT ?
			FOR UPDATE SKIP LOCKED
		)
		UPDATE monitors AS m
		SET lease_id = gen_random_uuid(), lease_until = statement_timestamp() + INTERVAL '20 seconds'
		FROM due WHERE due.id = m.id
		RETURNING m.id, m.url, m.revision, m.interval_seconds, m.next_check_at, m.lease_id
	`, limit).Scan(&jobs).Error
	return jobs, err
}

// CompleteMonitorCheck releases an owned lease and records an observation for current settings.
func (s *Store) CompleteMonitorCheck(ctx context.Context, job MonitorCheckJob, result MonitorCheckResult) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row Monitor
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND lease_id = ? AND lease_until > clock_timestamp()", job.ID, job.LeaseID).
			Take(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}

		values := map[string]any{"lease_id": nil, "lease_until": nil}
		if row.Revision != job.Revision {
			return tx.Model(&row).Updates(values).Error
		}
		if result.Status == "" {
			values["next_check_at"] = gorm.Expr("clock_timestamp() + INTERVAL '1 second'")
			return tx.Model(&row).Updates(values).Error
		}

		values["check_status"] = result.Status
		values["last_checked_at"] = result.StartedAt
		values["last_http_status"] = result.HTTPStatus
		values["last_check_error"] = result.Reason
		values["next_check_at"] = gorm.Expr("GREATEST(clock_timestamp(), ?::timestamptz)",
			result.StartedAt.Add(time.Duration(job.IntervalSeconds)*time.Second))
		if result.Reason == "unsupported_port" {
			values["next_check_at"] = nil
		}
		if err := tx.Model(&row).Updates(values).Error; err != nil {
			return err
		}
		if result.Status == "up" || result.Status == "down" {
			return writeAvailability(tx, job.ID, result)
		}
		return nil
	})
}

func writeAvailability(tx *gorm.DB, id uint64, result MonitorCheckResult) error {
	var successful, failed int
	if result.Status == "up" {
		successful = 1
	} else {
		failed = 1
	}
	minute := result.StartedAt.UTC().Truncate(time.Minute)
	hour := minute.Truncate(time.Hour)
	return tx.Exec(`
		INSERT INTO monitor_availability (monitor_id, bucket_seconds, bucket_start, successful, failed)
		VALUES (?, 60, ?, ?, ?), (?, 3600, ?, ?, ?)
		ON CONFLICT (monitor_id, bucket_seconds, bucket_start) DO UPDATE
		SET successful = monitor_availability.successful + EXCLUDED.successful,
		    failed = monitor_availability.failed + EXCLUDED.failed
	`, id, minute, successful, failed, id, hour, successful, failed).Error
}

// MonitorStatuses returns the current summaries for the authenticated owner's monitor quota.
func (s *Store) MonitorStatuses(ctx context.Context, userID uint64, limit int) ([]Monitor, error) {
	rows := make([]Monitor, 0)
	err := s.db.WithContext(ctx).Where("user_id = ?", userID).Order("id").Limit(limit).Find(&rows).Error
	return rows, err
}

// MonitorAvailability reads the current settings revision and its history under the same row lock.
func (s *Store) MonitorAvailability(ctx context.Context, userID, id uint64, window AvailabilityWindow) (int64, []AvailabilityBucket, error) {
	var row Monitor
	buckets := make([]AvailabilityBucket, 0)
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		err := tx.Select("revision").Clauses(clause.Locking{Strength: "SHARE"}).
			Where("user_id = ? AND id = ?", userID, id).Take(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrMonitorNotFound
		}
		if err != nil {
			return err
		}
		return tx.Table("monitor_availability").
			Select("bucket_start", "successful", "failed").
			Where("monitor_id = ? AND bucket_seconds = ?", id, window.BucketSeconds).
			Where("bucket_start >= ? AND bucket_start < ?", window.From, window.To).
			Order("bucket_start").Find(&buckets).Error
	})
	return row.Revision, buckets, err
}

// DeleteExpiredAvailability deletes up to one batch of expired buckets.
func (s *Store) DeleteExpiredAvailability(ctx context.Context, window AvailabilityWindow) (int64, error) {
	result := s.db.WithContext(ctx).Exec(`
		WITH expired AS (
			SELECT monitor_id, bucket_seconds, bucket_start
			FROM monitor_availability
			WHERE bucket_seconds = ? AND bucket_start < ?
			ORDER BY bucket_start
			LIMIT 1000
			FOR UPDATE SKIP LOCKED
		)
		DELETE FROM monitor_availability AS a USING expired AS e
		WHERE a.monitor_id = e.monitor_id AND a.bucket_seconds = e.bucket_seconds AND a.bucket_start = e.bucket_start
	`, window.BucketSeconds, window.From)
	return result.RowsAffected, result.Error
}
