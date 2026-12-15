package api

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/kingpac-dev/compose-seaport/internal/agent/hostops"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/queue"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

// MatchCron evaluates a standard 5-field cron expression ("min hour dom month dow")
// supporting wildcards (*), steps (*/n, a-b/n), ranges (a-b), and comma lists.
func MatchCron(expr string, t time.Time) bool {
	fields := strings.Fields(strings.TrimSpace(expr))
	if len(fields) != 5 {
		return false
	}
	if !matchCronField(fields[0], t.Minute(), 0, 59, false) {
		return false
	}
	if !matchCronField(fields[1], t.Hour(), 0, 23, false) {
		return false
	}
	if !matchCronField(fields[2], t.Day(), 1, 31, false) {
		return false
	}
	if !matchCronField(fields[3], int(t.Month()), 1, 12, false) {
		return false
	}
	if !matchCronField(fields[4], int(t.Weekday()), 0, 7, true) {
		return false
	}
	return true
}

func matchCronField(spec string, val, minVal, maxVal int, isDOW bool) bool {
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		step := 1
		rangePart := part
		if slashIdx := strings.IndexByte(part, '/'); slashIdx >= 0 {
			rangePart = part[:slashIdx]
			s, err := strconv.Atoi(part[slashIdx+1:])
			if err != nil || s <= 0 {
				return false
			}
			step = s
		}

		lo, hi := minVal, maxVal
		if rangePart != "*" {
			if dashIdx := strings.IndexByte(rangePart, '-'); dashIdx >= 0 {
				a, err1 := strconv.Atoi(rangePart[:dashIdx])
				b, err2 := strconv.Atoi(rangePart[dashIdx+1:])
				if err1 != nil || err2 != nil || a > b || a < minVal || b > maxVal {
					return false
				}
				lo, hi = a, b
			} else {
				v, err := strconv.Atoi(rangePart)
				if err != nil || v < minVal || v > maxVal {
					return false
				}
				lo, hi = v, v
				if slashIdx := strings.IndexByte(part, '/'); slashIdx >= 0 {
					hi = maxVal
				}
			}
		}

		for cur := lo; cur <= hi; cur += step {
			cmp := cur
			if isDOW && cmp == 7 {
				cmp = 0
			}
			if cmp == val {
				return true
			}
		}
	}
	return false
}

// StartBackupScheduler polls backup_configs every 30s and enqueues scheduled backup jobs once per matching UTC minute.
func (s *Server) StartBackupScheduler(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	lastFired := map[string]int64{}
	tickCount := 0
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			utcNow := now.UTC().Truncate(time.Minute)
			minuteKey := utcNow.Unix()
			s.evaluateBackupSchedules(ctx, utcNow, minuteKey, lastFired)
			tickCount++
			if tickCount%10 == 0 {
				s.collectOnlineNodeTelemetry(ctx)
			}
		}
	}
}

func (s *Server) evaluateBackupSchedules(ctx context.Context, now time.Time, minuteKey int64, lastFired map[string]int64) {
	rows, err := s.Store.Query(ctx,
		`SELECT bc.id, bc.stack_id, bc.schedule_cron, COALESCE(bc.s3_endpoint, ''), bc.s3_bucket, bc.db_type, bc.db_service, COALESCE(st.node_id, 'local-node')
		 FROM backup_configs bc
		 JOIN stacks st ON st.id = bc.stack_id`,
	)
	if err != nil {
		return
	}
	type dueJob struct {
		configID   string
		stackID    string
		s3Endpoint string
		s3Bucket   string
		dbType     string
		dbService  string
		nodeID     string
	}
	var due []dueJob
	for rows.Next() {
		var id, sid, cronExpr, endpoint, bucket, dbType, dbSvc, nodeID string
		if err := rows.Scan(&id, &sid, &cronExpr, &endpoint, &bucket, &dbType, &dbSvc, &nodeID); err != nil {
			continue
		}
		if lastFired[id] == minuteKey {
			continue
		}
		if MatchCron(cronExpr, now) {
			lastFired[id] = minuteKey
			due = append(due, dueJob{configID: id, stackID: sid, s3Endpoint: endpoint, s3Bucket: bucket, dbType: dbType, dbService: dbSvc, nodeID: nodeID})
		}
	}
	rows.Close()

	for _, d := range due {
		if d.nodeID == "" {
			d.nodeID = "local-node"
		}
		runID := db.NewID()
		var dumpCmd string
		if d.dbType != "" && d.dbType != "none" && d.dbService != "" {
			if bin, args, cerr := hostops.BuildLogicalDumpCommand(hostops.LogicalDumpSpec{
				DBType: d.dbType, ContainerName: d.dbService, OutputPath: s.Cfg.StacksDir + "/.backups/dump.bak",
			}); cerr == nil {
				dumpCmd = bin + " " + strings.Join(args, " ")
			}
		}
		resticTarget := "s3:" + d.s3Bucket
		if ep := strings.TrimSpace(d.s3Endpoint); ep != "" {
			resticTarget = "s3:" + strings.TrimSuffix(ep, "/") + "/" + d.s3Bucket
		}
		resticCmd := "restic " + strings.Join(hostops.BuildResticBackupArgs(resticTarget, s.Cfg.StacksDir), " ")
		_, _ = s.Store.Exec(ctx,
			`INSERT INTO backup_runs (id, config_id, kind, status, snapshot_id, message, created_at) VALUES (?, ?, 'scheduled', 'queued', ?, ?, ?)`,
			runID, d.configID, "cron-"+runID[:8], fmt.Sprintf("Scheduled: %s | Restic: %s", dumpCmd, resticCmd), db.NowMillis(),
		)
		if _, err := s.Queue.Enqueue(ctx, queue.EnqueueRequest{
			ServerPartition: d.nodeID,
			ServiceFIFOKey:  d.nodeID + ":backup:" + d.stackID,
			JobType:         "backup_run",
			Payload: map[string]string{
				"run_id":      runID,
				"config_id":   d.configID,
				"stack_id":    d.stackID,
				"db_type":     d.dbType,
				"db_service":  d.dbService,
				"s3_endpoint": d.s3Endpoint,
				"s3_bucket":   d.s3Bucket,
			},
		}); err != nil {
			log.Printf("backup scheduler enqueue %s failed: %v", d.configID, err)
		}
	}
}

func (s *Server) recordTelemetrySample(ctx context.Context, orgID string, sample types.TelemetrySample) {
	nodeID := strings.TrimSpace(sample.NodeID)
	if nodeID == "" {
		return
	}
	if orgID == "" {
		if n, err := s.Store.GetNode(ctx, nodeID); err == nil && n != nil {
			orgID = n.OrgID
		}
	}
	sampledAt := sample.Timestamp
	if sampledAt <= 0 {
		sampledAt = db.NowMillis()
	}
	_, _ = s.Store.Exec(ctx,
		`INSERT INTO telemetry_samples (
			id, org_id, node_id, sampled_at, memory_current, memory_actual, memory_shmem,
			shmem_ratio_pct, cfs_throttle_pct, disk_free_bytes, disk_total_bytes
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		db.NewID(), orgID, nodeID, sampledAt,
		int64(sample.MemoryCurrent), int64(sample.MemoryActual), int64(sample.MemoryShmem),
		sample.ShmemRatioPct, sample.CFSThrottlePct,
		int64(sample.DiskFreeBytes), int64(sample.DiskTotalBytes),
	)
	cutoff := db.NowMillis() - int64(30*24*3600*1000)
	_, _ = s.Store.Exec(ctx, `DELETE FROM telemetry_samples WHERE node_id = ? AND sampled_at < ?`, nodeID, cutoff)
}

func (s *Server) collectOnlineNodeTelemetry(ctx context.Context) {
	rows, err := s.Store.Query(ctx, `SELECT id, org_id FROM nodes WHERE status = 'online'`)
	if err != nil {
		return
	}
	type nodeRef struct {
		id    string
		orgID string
	}
	var nodes []nodeRef
	for rows.Next() {
		var nr nodeRef
		if err := rows.Scan(&nr.id, &nr.orgID); err == nil {
			nodes = append(nodes, nr)
		}
	}
	_ = rows.Close()

	for _, nr := range nodes {
		sampleCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		var sample types.TelemetrySample
		err := s.callAgent(sampleCtx, nr.id, "telemetry.sample", struct{}{}, &sample)
		cancel()
		if err != nil {
			continue
		}
		if sample.NodeID == "" {
			sample.NodeID = nr.id
		}
		s.recordTelemetrySample(ctx, nr.orgID, sample)
	}
}
