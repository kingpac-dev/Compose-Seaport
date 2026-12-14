package queue

import (
	"context"
	"encoding/json"
	"time"
)

// JobState represents lifecycle state of a deployment/build/backup job.
type JobState string

const (
	StateQueued    JobState = "queued"
	StateRunning   JobState = "running"
	StateCompleted JobState = "completed"
	StateFailed    JobState = "failed"
	StateCancelled JobState = "cancelled"
)

// Job represents an asynchronous job scheduled by the Control Plane.
type Job struct {
	ID              string          `json:"id"`
	ServerPartition string          `json:"server_partition"`  // node_id for per-server concurrency
	ServiceFIFOKey  string          `json:"service_fifo_key"`  // e.g. node_id:stack_id for per-service FIFO
	JobType         string          `json:"job_type"`          // deploy_stack, build_image, backup_stack, rollout
	Payload         json.RawMessage `json:"payload"`
	State           JobState        `json:"state"`
	WorkerID        string          `json:"worker_id,omitempty"`
	LeaseExpiresAt  int64           `json:"lease_expires_at,omitempty"`
	Attempt         int             `json:"attempt"`
	MaxAttempts     int             `json:"max_attempts"`
	LastError       string          `json:"last_error,omitempty"`
	CreatedAt       int64           `json:"created_at"`
	UpdatedAt       int64           `json:"updated_at"`
}

// JobHandler executes a dequeued job.
type JobHandler func(ctx context.Context, job *Job) error

// EnqueueRequest specifies parameters to enqueue a transactional job.
type EnqueueRequest struct {
	ServerPartition string
	ServiceFIFOKey  string
	JobType         string
	Payload         any
	MaxAttempts     int
}

// JobQueue abstracts Dual-Mode Transactional Job Queues (PostgreSQL river + SQLite WAL Lease Table).
type JobQueue interface {
	Enqueue(ctx context.Context, req EnqueueRequest) (*Job, error)
	Cancel(ctx context.Context, jobID string) error
	GetJob(ctx context.Context, jobID string) (*Job, error)
	ListJobs(ctx context.Context, serverPartition string, limit int) ([]Job, error)
	StartWorkers(ctx context.Context, handler JobHandler) error
}

// Config configures worker polling, concurrency, and lease recovery.
type Config struct {
	WorkerID               string
	PollInterval           time.Duration
	LeaseDuration          time.Duration
	PerServerConcurrency   int
}
