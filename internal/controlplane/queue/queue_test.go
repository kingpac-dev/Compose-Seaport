package queue_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/queue"
)

func TestSQLiteQueuePerServiceFIFOAndCrashRecovery(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(ctx, "sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	q := queue.NewSQLiteLeaseQueue(store, queue.Config{
		WorkerID:             "test-worker-1",
		PollInterval:         25 * time.Millisecond,
		LeaseDuration:        5 * time.Second,
		PerServerConcurrency: 2,
	})

	// 1. Test Per-Service FIFO: enqueue 2 jobs for same service_fifo_key
	j1, err := q.Enqueue(ctx, queue.EnqueueRequest{
		ServerPartition: "node-1",
		ServiceFIFOKey:  "node-1:stack-a",
		JobType:         "deploy",
		Payload:         map[string]int{"seq": 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	j2, err := q.Enqueue(ctx, queue.EnqueueRequest{
		ServerPartition: "node-1",
		ServiceFIFOKey:  "node-1:stack-a",
		JobType:         "deploy",
		Payload:         map[string]int{"seq": 2},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Enqueue 1 job for a different service on the same server
	j3, err := q.Enqueue(ctx, queue.EnqueueRequest{
		ServerPartition: "node-1",
		ServiceFIFOKey:  "node-1:stack-b",
		JobType:         "deploy",
		Payload:         map[string]int{"seq": 3},
	})
	if err != nil {
		t.Fatal(err)
	}

	c1, err := q.ClaimNext(ctx)
	if err != nil || c1 == nil || c1.ID != j1.ID {
		t.Fatalf("expected j1 claimed first, got %+v (err=%v)", c1, err)
	}
	// While j1 is running, j2 (same service_fifo_key) MUST NOT be claimed; j3 (stack-b) SHOULD be claimed.
	c2, err := q.ClaimNext(ctx)
	if err != nil || c2 == nil || c2.ID != j3.ID {
		t.Fatalf("expected j3 (different service) claimed while j1 running, got %+v (err=%v)", c2, err)
	}
	// Concurrency is 2 on node-1 -> next claim should return nil
	c3, err := q.ClaimNext(ctx)
	if err != nil || c3 != nil {
		t.Fatalf("expected concurrency cap to block 3rd claim, got %+v", c3)
	}

	_ = q.FinishJob(ctx, j1.ID, nil)
	_ = q.FinishJob(ctx, j3.ID, nil)

	// Now j2 can be claimed
	c4, err := q.ClaimNext(ctx)
	if err != nil || c4 == nil || c4.ID != j2.ID {
		t.Fatalf("expected j2 claimed after j1 finished, got %+v", c4)
	}

	// 2. Test Crash Recovery (simulating SIGKILL / OOM-Kill leaving expired lease)
	expired := db.NowMillis() - 1000
	if _, err := store.Exec(ctx, `UPDATE job_queue_leases SET lease_expires_at = ? WHERE id = ?`, expired, j2.ID); err != nil {
		t.Fatal(err)
	}
	reclaimed, err := q.ReclaimExpiredLeases(ctx)
	if err != nil || reclaimed != 1 {
		t.Fatalf("expected 1 reclaimed job after expired lease, got %d (err=%v)", reclaimed, err)
	}
	recovered, err := q.ClaimNext(ctx)
	if err != nil || recovered == nil || recovered.ID != j2.ID || recovered.Attempt != 2 {
		t.Fatalf("expected recovered j2 with attempt=2, got %+v (err=%v)", recovered, err)
	}
	_ = q.FinishJob(ctx, j2.ID, nil)
}

func TestSQLiteQueueWorkerLoop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	store, err := db.Open(ctx, "sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	q := queue.NewSQLiteLeaseQueue(store, queue.Config{
		PollInterval:         20 * time.Millisecond,
		LeaseDuration:        2 * time.Second,
		PerServerConcurrency: 2,
	})

	var mu sync.Mutex
	var order []string
	done := make(chan struct{})

	go func() {
		_ = q.StartWorkers(ctx, func(ctx context.Context, job *queue.Job) error {
			mu.Lock()
			order = append(order, job.ID)
			n := len(order)
			mu.Unlock()
			if n == 2 {
				close(done)
			}
			return nil
		})
	}()

	j1, _ := q.Enqueue(ctx, queue.EnqueueRequest{ServerPartition: "n1", ServiceFIFOKey: "n1:s1", JobType: "build", Payload: "a"})
	j2, _ := q.Enqueue(ctx, queue.EnqueueRequest{ServerPartition: "n1", ServiceFIFOKey: "n1:s1", JobType: "build", Payload: "b"})

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for worker loop")
	}
	cancel()

	if len(order) != 2 || order[0] != j1.ID || order[1] != j2.ID {
		t.Fatalf("expected strict FIFO order [%s, %s], got %v", j1.ID, j2.ID, order)
	}
}
