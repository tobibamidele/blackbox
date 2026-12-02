package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// Job is a queued unit of work.
type Job struct {
	ID       int64
	Kind     string
	Payload  json.RawMessage
	Attempts int
}

// Enqueue adds a job and returns its id.
func (d *DB) Enqueue(ctx context.Context, kind string, payload any) (int64, error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	var id int64
	err = d.QueryRowContext(ctx, `INSERT INTO jobs(kind, payload) VALUES($1,$2) RETURNING id`, kind, string(b)).Scan(&id)
	return id, err
}

// ClaimJob atomically takes the oldest runnable job (queued, or running but abandoned for over 10 minutes).
// It returns (nil, nil) when nothing is runnable. Concurrent workers never receive the same job.
func (d *DB) ClaimJob(ctx context.Context) (*Job, error) {
	var j Job
	err := d.QueryRowContext(ctx, `
		UPDATE jobs SET status='running', attempts=attempts+1, locked_at=now()
		WHERE id = (
			SELECT id FROM jobs
			WHERE run_at <= now() AND (status='queued' OR (status='running' AND locked_at < now() - interval '10 minutes'))
			ORDER BY id FOR UPDATE SKIP LOCKED LIMIT 1)
		RETURNING id, kind, payload, attempts`).Scan(&j.ID, &j.Kind, &j.Payload, &j.Attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &j, err
}

// CompleteJob marks a job done.
func (d *DB) CompleteJob(ctx context.Context, id int64) error {
	_, err := d.ExecContext(ctx, `UPDATE jobs SET status='done', finished_at=now(), last_error=NULL WHERE id=$1`, id)
	return err
}

// FailJob requeues a job with exponential delay, or marks it dead once max_attempts is reached.
func (d *DB) FailJob(ctx context.Context, id int64, jobErr string) error {
	_, err := d.ExecContext(ctx, `
		UPDATE jobs SET last_error=$2,
			status = CASE WHEN attempts >= max_attempts THEN 'dead' ELSE 'queued' END,
			run_at = now() + (interval '10 seconds' * power(3, attempts)),
			finished_at = CASE WHEN attempts >= max_attempts THEN now() ELSE NULL END
		WHERE id=$1`, id, jobErr)
	return err
}

// JobStatus returns a job's status and last error (used by tests and operators).
func (d *DB) JobStatus(ctx context.Context, id int64) (status, lastErr string, attempts int, err error) {
	var le sql.NullString
	err = d.QueryRowContext(ctx, `SELECT status, last_error, attempts FROM jobs WHERE id=$1`, id).Scan(&status, &le, &attempts)
	return status, le.String, attempts, err
}

