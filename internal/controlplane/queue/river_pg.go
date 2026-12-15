package queue

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
)

// SeaportJobArgs carries serialized Seaport job data for River PostgreSQL execution.
type SeaportJobArgs struct {
	JobID           string          `json:"job_id"`
	ServerPartition string          `json:"server_partition"`
	ServiceFIFOKey  string          `json:"service_fifo_key"`
	JobType         string          `json:"job_type"`
	Payload         json.RawMessage `json:"payload"`
}

func (SeaportJobArgs) Kind() string { return "seaport_job" }

type riverWorker struct {
	river.WorkerDefaults[SeaportJobArgs]
	queue   *RiverPGQueue
	handler JobHandler
}

func (w *riverWorker) Work(ctx context.Context, rjob *river.Job[SeaportJobArgs]) error {
	_, _ = w.queue.store.Exec(ctx,
		`UPDATE job_queue_leases SET state = 'running', attempt = ?, updated_at = ? WHERE id = ?`,
		rjob.Attempt, db.NowMillis(), rjob.Args.JobID,
	)
	job := &Job{
		ID:              rjob.Args.JobID,
		ServerPartition: rjob.Args.ServerPartition,
		ServiceFIFOKey:  rjob.Args.ServiceFIFOKey,
		JobType:         rjob.Args.JobType,
		Payload:         rjob.Args.Payload,
		State:           StateRunning,
		Attempt:         rjob.Attempt,
		MaxAttempts:     rjob.MaxAttempts,
	}
	err := w.handler(ctx, job)
	_ = w.queue.mirror.FinishJob(context.Background(), job.ID, err)
	return err
}

// RiverPGQueue implements JobQueue on PostgreSQL 16+ using riverqueue/river (SKIP LOCKED + LISTEN/NOTIFY)
// while keeping metadata indexed in job_queue_leases for unified UI queries.
type RiverPGQueue struct {
	store  *db.DB
	mirror *SQLiteLeaseQueue
	cfg    Config
	mu     sync.RWMutex
	client *river.Client[pgx.Tx]
}

func NewRiverPGQueue(ctx context.Context, store *db.DB, cfg Config) (*RiverPGQueue, error) {
	if store.Pool == nil {
		return nil, fmt.Errorf("postgres pgxpool is required for RiverPGQueue")
	}
	migrator, err := rivermigrate.New(riverpgxv5.New(store.Pool), nil)
	if err != nil {
		return nil, fmt.Errorf("create river migrator: %w", err)
	}
	if _, err := migrator.Migrate(ctx, rivermigrate.DirectionUp, nil); err != nil {
		return nil, fmt.Errorf("migrate river tables: %w", err)
	}
	insertClient, cerr := river.NewClient(riverpgxv5.New(store.Pool), &river.Config{})
	if cerr != nil {
		return nil, fmt.Errorf("create river insert client: %w", cerr)
	}
	return &RiverPGQueue{
		store:  store,
		mirror: NewSQLiteLeaseQueue(store, cfg),
		cfg:    cfg,
		client: insertClient,
	}, nil
}

func (q *RiverPGQueue) Enqueue(ctx context.Context, req EnqueueRequest) (*Job, error) {
	job, err := q.mirror.Enqueue(ctx, req)
	if err != nil {
		return nil, err
	}
	q.mu.RLock()
	client := q.client
	q.mu.RUnlock()
	if client == nil {
		nerr := fmt.Errorf("river postgres client not initialized")
		_ = q.mirror.FinishJob(ctx, job.ID, nerr)
		return nil, nerr
	}
	res, err := client.Insert(ctx, SeaportJobArgs{
		JobID:           job.ID,
		ServerPartition: job.ServerPartition,
		ServiceFIFOKey:  job.ServiceFIFOKey,
		JobType:         job.JobType,
		Payload:         job.Payload,
	}, &river.InsertOpts{
		MaxAttempts: job.MaxAttempts,
	})
	if err != nil {
		_ = q.mirror.FinishJob(ctx, job.ID, err)
		return nil, fmt.Errorf("river insert: %w", err)
	}
	if res != nil && res.Job != nil {
		_, _ = q.store.Exec(ctx, `UPDATE job_queue_leases SET worker_id = ? WHERE id = ?`, fmt.Sprintf("river:%d", res.Job.ID), job.ID)
	}
	return job, nil
}

func (q *RiverPGQueue) Cancel(ctx context.Context, jobID string) error {
	j, gerr := q.mirror.GetJob(ctx, jobID)
	if err := q.mirror.Cancel(ctx, jobID); err != nil {
		return err
	}
	if gerr == nil && j != nil && len(j.WorkerID) > 6 && j.WorkerID[:6] == "river:" {
		if rid, err := strconv.ParseInt(j.WorkerID[6:], 10, 64); err == nil {
			q.mu.RLock()
			client := q.client
			q.mu.RUnlock()
			if client != nil {
				_, _ = client.JobCancel(ctx, rid)
			}
		}
	}
	return nil
}

func (q *RiverPGQueue) GetJob(ctx context.Context, jobID string) (*Job, error) {
	return q.mirror.GetJob(ctx, jobID)
}

func (q *RiverPGQueue) ListJobs(ctx context.Context, serverPartition string, limit int) ([]Job, error) {
	return q.mirror.ListJobs(ctx, serverPartition, limit)
}

func (q *RiverPGQueue) StartWorkers(ctx context.Context, handler JobHandler) error {
	workers := river.NewWorkers()
	river.AddWorker(workers, &riverWorker{queue: q, handler: handler})
	concurrency := q.cfg.PerServerConcurrency
	if concurrency <= 0 {
		concurrency = 4
	}
	client, err := river.NewClient(riverpgxv5.New(q.store.Pool), &river.Config{
		Queues: map[string]river.QueueConfig{
			river.QueueDefault: {MaxWorkers: concurrency},
		},
		Workers:    workers,
		JobTimeout: 15 * time.Minute,
	})
	if err != nil {
		return fmt.Errorf("create river client: %w", err)
	}
	q.mu.Lock()
	q.client = client
	q.mu.Unlock()
	if err := client.Start(ctx); err != nil {
		return fmt.Errorf("start river client: %w", err)
	}
	<-ctx.Done()
	stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return client.Stop(stopCtx)
}

// NewQueue selects SQLiteLeaseQueue or RiverPGQueue automatically based on db.Driver.
func NewQueue(ctx context.Context, store *db.DB, cfg Config) (JobQueue, error) {
	if store.Driver == "postgres" && store.Pool != nil {
		return NewRiverPGQueue(ctx, store, cfg)
	}
	return NewSQLiteLeaseQueue(store, cfg), nil
}
