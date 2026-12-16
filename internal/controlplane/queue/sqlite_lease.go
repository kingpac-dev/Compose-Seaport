package queue

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
)

// SQLiteLeaseQueue implements JobQueue on SQLite WAL using BEGIN IMMEDIATE transactions,
// per-server concurrency limits, per-service FIFO ordering, and automatic lease-expiry crash recovery.
type SQLiteLeaseQueue struct {
	store  *db.DB
	cfg    Config
	wakeCh chan struct{}
}

func NewSQLiteLeaseQueue(store *db.DB, cfg Config) *SQLiteLeaseQueue {
	if cfg.WorkerID == "" {
		cfg.WorkerID = "worker-" + db.NewID()[:8]
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 250 * time.Millisecond
	}
	if cfg.LeaseDuration <= 0 {
		cfg.LeaseDuration = 30 * time.Second
	}
	if cfg.PerServerConcurrency <= 0 {
		cfg.PerServerConcurrency = 4
	}
	return &SQLiteLeaseQueue{
		store:  store,
		cfg:    cfg,
		wakeCh: make(chan struct{}, 16),
	}
}

func (q *SQLiteLeaseQueue) Notify() {
	select {
	case q.wakeCh <- struct{}{}:
	default:
	}
}

func (q *SQLiteLeaseQueue) Enqueue(ctx context.Context, req EnqueueRequest) (*Job, error) {
	if req.ServerPartition == "" {
		req.ServerPartition = "local-node"
	}
	if req.ServiceFIFOKey == "" {
		req.ServiceFIFOKey = req.ServerPartition + ":default"
	}
	if req.MaxAttempts <= 0 {
		req.MaxAttempts = 3
	}
	payloadBytes, err := json.Marshal(req.Payload)
	if err != nil {
		return nil, fmt.Errorf("marshal job payload: %w", err)
	}
	now := db.NowMillis()
	job := &Job{
		ID:              db.NewID(),
		ServerPartition: req.ServerPartition,
		ServiceFIFOKey:  req.ServiceFIFOKey,
		JobType:         req.JobType,
		Payload:         payloadBytes,
		State:           StateQueued,
		MaxAttempts:     req.MaxAttempts,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	_, err = q.store.Exec(ctx,
		`INSERT INTO job_queue_leases (id, server_partition, service_fifo_key, job_type, payload_json, state, attempt, max_attempts, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, 0, ?, ?, ?)`,
		job.ID, job.ServerPartition, job.ServiceFIFOKey, job.JobType, string(job.Payload), string(job.State), job.MaxAttempts, job.CreatedAt, job.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("enqueue job: %w", err)
	}
	q.Notify()
	return job, nil
}

func (q *SQLiteLeaseQueue) Cancel(ctx context.Context, jobID string) error {
	_, err := q.store.Exec(ctx,
		`UPDATE job_queue_leases SET state = ?, updated_at = ? WHERE id = ? AND state IN ('queued', 'running')`,
		string(StateCancelled), db.NowMillis(), jobID,
	)
	return err
}

func (q *SQLiteLeaseQueue) GetJob(ctx context.Context, jobID string) (*Job, error) {
	var j Job
	var payloadStr, stateStr string
	var workerID sql.NullString
	var leaseExp sql.NullInt64
	err := q.store.QueryRow(ctx,
		`SELECT id, server_partition, service_fifo_key, job_type, payload_json, state, worker_id, lease_expires_at, attempt, max_attempts, last_error, created_at, updated_at
		 FROM job_queue_leases WHERE id = ?`, jobID,
	).Scan(&j.ID, &j.ServerPartition, &j.ServiceFIFOKey, &j.JobType, &payloadStr, &stateStr, &workerID, &leaseExp, &j.Attempt, &j.MaxAttempts, &j.LastError, &j.CreatedAt, &j.UpdatedAt)
	if err != nil {
		return nil, err
	}
	j.Payload = json.RawMessage(payloadStr)
	j.State = JobState(stateStr)
	j.WorkerID = workerID.String
	j.LeaseExpiresAt = leaseExp.Int64
	return &j, nil
}

func (q *SQLiteLeaseQueue) ListJobs(ctx context.Context, serverPartition string, limit int) ([]Job, error) {
	if limit <= 0 {
		limit = 50
	}
	query := `SELECT id, server_partition, service_fifo_key, job_type, payload_json, state, worker_id, lease_expires_at, attempt, max_attempts, last_error, created_at, updated_at
	          FROM job_queue_leases`
	var args []any
	if serverPartition != "" {
		query += ` WHERE server_partition = ?`
		args = append(args, serverPartition)
	}
	query += ` ORDER BY created_at DESC LIMIT ?`
	args = append(args, limit)
	rows, err := q.store.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Job{}
	for rows.Next() {
		var j Job
		var payloadStr, stateStr string
		var workerID sql.NullString
		var leaseExp sql.NullInt64
		if err := rows.Scan(&j.ID, &j.ServerPartition, &j.ServiceFIFOKey, &j.JobType, &payloadStr, &stateStr, &workerID, &leaseExp, &j.Attempt, &j.MaxAttempts, &j.LastError, &j.CreatedAt, &j.UpdatedAt); err != nil {
			return nil, err
		}
		j.Payload = json.RawMessage(payloadStr)
		j.State = JobState(stateStr)
		j.WorkerID = workerID.String
		j.LeaseExpiresAt = leaseExp.Int64
		out = append(out, j)
	}
	return out, rows.Err()
}

// ReclaimExpiredLeases recovers stuck jobs from crashed/OOM-killed workers whose lease has expired.
func (q *SQLiteLeaseQueue) ReclaimExpiredLeases(ctx context.Context) (int64, error) {
	now := db.NowMillis()
	// Fail jobs that exhausted max_attempts
	_, _ = q.store.Exec(ctx,
		`UPDATE job_queue_leases
		 SET state = 'failed', last_error = 'worker lease expired after max attempts', updated_at = ?
		 WHERE state = 'running' AND lease_expires_at < ? AND attempt >= max_attempts`,
		now, now,
	)
	// Re-queue jobs that still have attempts remaining
	res, err := q.store.Exec(ctx,
		`UPDATE job_queue_leases
		 SET state = 'queued', worker_id = NULL, lease_expires_at = NULL, last_error = 'recovered after worker lease expiry', updated_at = ?
		 WHERE state = 'running' AND lease_expires_at < ? AND attempt < max_attempts`,
		now, now,
	)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		q.Notify()
	}
	return n, nil
}

// ClaimNext claims one eligible queued job inside an atomic transaction enforcing:
// 1. Per-Service FIFO (no active non-expired running job for the same service_fifo_key)
// 2. Per-Server Concurrency limit (active running jobs in server_partition < PerServerConcurrency)
func (q *SQLiteLeaseQueue) ClaimNext(ctx context.Context) (*Job, error) {
	_, _ = q.ReclaimExpiredLeases(ctx)

	conn, err := q.store.SQL.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	if q.store.Driver == "sqlite" {
		if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
			return nil, err
		}
	} else {
		if _, err := conn.ExecContext(ctx, `BEGIN`); err != nil {
			return nil, err
		}
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(ctx, `ROLLBACK`)
		}
	}()

	now := db.NowMillis()
	var j Job
	var payloadStr string
	selectQ := q.store.Rebind(`
		SELECT j.id, j.server_partition, j.service_fifo_key, j.job_type, j.payload_json, j.attempt, j.max_attempts, j.created_at
		FROM job_queue_leases j
		WHERE j.state = 'queued'
		  AND NOT EXISTS (
			SELECT 1 FROM job_queue_leases r
			WHERE r.service_fifo_key = j.service_fifo_key
			  AND r.state = 'running'
			  AND (r.lease_expires_at IS NULL OR r.lease_expires_at >= ?)
		  )
		  AND (
			SELECT COUNT(*) FROM job_queue_leases r2
			WHERE r2.server_partition = j.server_partition
			  AND r2.state = 'running'
			  AND (r2.lease_expires_at IS NULL OR r2.lease_expires_at >= ?)
		  ) < ?
		ORDER BY j.created_at ASC, j.id ASC
		LIMIT 1
	`)
	err = conn.QueryRowContext(ctx, selectQ, now, now, q.cfg.PerServerConcurrency).Scan(
		&j.ID, &j.ServerPartition, &j.ServiceFIFOKey, &j.JobType, &payloadStr, &j.Attempt, &j.MaxAttempts, &j.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}

	leaseExp := now + q.cfg.LeaseDuration.Milliseconds()
	j.Attempt++
	j.State = StateRunning
	j.WorkerID = q.cfg.WorkerID
	j.LeaseExpiresAt = leaseExp
	j.UpdatedAt = now
	j.Payload = json.RawMessage(payloadStr)

	updQ := q.store.Rebind(`
		UPDATE job_queue_leases
		SET state = 'running', worker_id = ?, lease_expires_at = ?, attempt = ?, updated_at = ?
		WHERE id = ? AND state = 'queued'
	`)
	if _, err := conn.ExecContext(ctx, updQ, j.WorkerID, j.LeaseExpiresAt, j.Attempt, j.UpdatedAt, j.ID); err != nil {
		return nil, err
	}
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		return nil, err
	}
	committed = true
	return &j, nil
}

func (q *SQLiteLeaseQueue) FinishJob(ctx context.Context, jobID string, execErr error) error {
	now := db.NowMillis()
	if execErr == nil {
		_, err := q.store.Exec(ctx,
			`UPDATE job_queue_leases SET state = 'completed', lease_expires_at = NULL, updated_at = ? WHERE id = ? AND state = 'running'`,
			now, jobID,
		)
		return err
	}
	// Check if retryable
	j, err := q.GetJob(ctx, jobID)
	if err != nil {
		return err
	}
	if j.State != StateRunning {
		return nil
	}
	nextState := StateFailed
	if j.Attempt < j.MaxAttempts && !errors.Is(execErr, context.Canceled) {
		nextState = StateQueued
	}
	_, err = q.store.Exec(ctx,
		`UPDATE job_queue_leases SET state = ?, last_error = ?, lease_expires_at = NULL, updated_at = ? WHERE id = ? AND state = 'running'`,
		string(nextState), execErr.Error(), now, jobID,
	)
	if nextState == StateQueued {
		q.Notify()
	}
	return err
}

// StartWorkers runs background polling + channel wakeup workers until ctx is cancelled.
func (q *SQLiteLeaseQueue) StartWorkers(ctx context.Context, handler JobHandler) error {
	ticker := time.NewTicker(q.cfg.PollInterval)
	defer ticker.Stop()

	var wg sync.WaitGroup
	sem := make(chan struct{}, q.cfg.PerServerConcurrency)

	processAvailable := func() {
		for {
			select {
			case <-ctx.Done():
				return
			case sem <- struct{}{}:
			}
			job, err := q.ClaimNext(ctx)
			if err != nil || job == nil {
				<-sem
				return
			}
			wg.Add(1)
			go func(jb *Job) {
				defer wg.Done()
				defer func() { <-sem }()
				// Renew lease periodically while job executes
				renewStop := make(chan struct{})
				go func() {
					t := time.NewTicker(q.cfg.LeaseDuration / 3)
					defer t.Stop()
					for {
						select {
						case <-renewStop:
							return
						case <-ctx.Done():
							return
						case <-t.C:
							exp := db.NowMillis() + q.cfg.LeaseDuration.Milliseconds()
							_, _ = q.store.Exec(ctx,
								`UPDATE job_queue_leases SET lease_expires_at = ?, updated_at = ? WHERE id = ? AND state = 'running'`,
								exp, db.NowMillis(), jb.ID,
							)
						}
					}
				}()
				runErr := handler(ctx, jb)
				close(renewStop)
				_ = q.FinishJob(context.Background(), jb.ID, runErr)
				q.Notify()
			}(job)
		}
	}

	for {
		processAvailable()
		select {
		case <-ctx.Done():
			wg.Wait()
			return nil
		case <-q.wakeCh:
		case <-ticker.C:
		}
	}
}
