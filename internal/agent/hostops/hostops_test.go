package hostops_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kingpac-dev/compose-seaport/internal/agent/hostops"
)

func TestCgroupsV2MetricsFormulasAndAlerts(t *testing.T) {
	dir := t.TempDir()
	// memory.current = 1000, inactive_file = 200 => MemoryActual = 800
	// shmem = 300 => 300/800 = 37.5% (> 25% => HighShmemAlert = true)
	// nr_periods = 1000, nr_throttled = 80 => 8% (> 5% => CFSThrottleAlert = true)
	if err := os.WriteFile(filepath.Join(dir, "memory.current"), []byte("1000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "memory.stat"), []byte("anon 500\ninactive_file 200\nshmem 300\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cpu.stat"), []byte("nr_periods 1000\nnr_throttled 80\nthrottled_usec 40000\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	s := hostops.ReadCgroupsV2Metrics("node-1", "ctr-1", dir)
	if s.MemoryActual != 800 {
		t.Fatalf("expected MemoryActual=800, got %d", s.MemoryActual)
	}
	if !s.HighShmemAlert {
		t.Fatalf("expected HighShmemAlert=true (37.5%% > 25%%), got %+v", s)
	}
	if !s.CFSThrottleAlert {
		t.Fatalf("expected CFSThrottleAlert=true (8%% > 5%%), got %+v", s)
	}
}

func TestLogicalDumpCommandsAndLogAudit(t *testing.T) {
	bin, args, err := hostops.BuildLogicalDumpCommand(hostops.LogicalDumpSpec{
		DBType:        "postgres",
		ContainerName: "app-db-1",
		Database:      "prod",
		Username:      "postgres",
		OutputPath:    "/tmp/prod.dump",
	})
	if err != nil {
		t.Fatal(err)
	}
	if bin != "docker" || !strings.Contains(strings.Join(args, " "), "pg_dump") {
		t.Fatalf("unexpected postgres dump args: %s %v", bin, args)
	}

	_, margs, err := hostops.BuildLogicalDumpCommand(hostops.LogicalDumpSpec{
		DBType:        "mariadb",
		ContainerName: "maria-1",
		OutputPath:    "/tmp/maria.sql",
	})
	if err != nil || !strings.Contains(strings.Join(margs, " "), "--single-transaction") {
		t.Fatalf("expected --single-transaction for mariadb-dump, got %v (err=%v)", margs, err)
	}

	diagBad := hostops.AuditLogDriver("c1", "json-file", map[string]string{})
	if diagBad.Healthy {
		t.Fatalf("expected unbounded json-file log driver to be flagged unhealthy")
	}
	diagGood := hostops.AuditLogDriver("c2", "local", nil)
	if !diagGood.Healthy {
		t.Fatalf("expected local log driver to be healthy")
	}
}
