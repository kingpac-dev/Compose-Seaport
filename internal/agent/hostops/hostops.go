package hostops

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

// ReadCgroupsV2Metrics reads Linux Cgroups v2 memory & CPU throttling directly from cgroupDir
// (e.g. /sys/fs/cgroup/system.slice/docker-<id>.scope) using the exact spec formulas:
//   MemoryActual = memory.current - memory.stat[inactive_file]
//   HighShmemAlert = memory.stat[shmem] > 25% of MemoryActual
//   CFSThrottleRate = (nr_throttled / nr_periods) * 100 (> 5% alert)
// On non-Linux or missing paths, returns an informative fallback sample without failing.
func ReadCgroupsV2Metrics(nodeID, containerID, cgroupDir string) types.TelemetrySample {
	sample := types.TelemetrySample{
		NodeID:      nodeID,
		ContainerID: containerID,
		Timestamp:   time.Now().UnixMilli(),
	}
	if cgroupDir == "" {
		cgroupDir = "/sys/fs/cgroup"
	}

	if raw, err := os.ReadFile(filepath.Join(cgroupDir, "memory.current")); err == nil {
		sample.MemoryCurrent, _ = strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 64)
	}
	if raw, err := os.ReadFile(filepath.Join(cgroupDir, "memory.stat")); err == nil {
		kv := parseKVUint64(string(raw))
		sample.MemoryInactive = kv["inactive_file"]
		sample.MemoryShmem = kv["shmem"]
	}
	if sample.MemoryCurrent >= sample.MemoryInactive {
		sample.MemoryActual = sample.MemoryCurrent - sample.MemoryInactive
	}
	if sample.MemoryActual > 0 {
		sample.ShmemRatioPct = (float64(sample.MemoryShmem) / float64(sample.MemoryActual)) * 100.0
		sample.HighShmemAlert = sample.ShmemRatioPct > 25.0
	}

	if raw, err := os.ReadFile(filepath.Join(cgroupDir, "cpu.stat")); err == nil {
		kv := parseKVUint64(string(raw))
		sample.CPUNrPeriods = kv["nr_periods"]
		sample.CPUNrThrottled = kv["nr_throttled"]
	}
	if sample.CPUNrPeriods > 0 {
		sample.CFSThrottlePct = (float64(sample.CPUNrThrottled) / float64(sample.CPUNrPeriods)) * 100.0
		sample.CFSThrottleAlert = sample.CFSThrottlePct > 5.0
	}
	return sample
}

func parseKVUint64(text string) map[string]uint64 {
	m := map[string]uint64{}
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 {
			v, err := strconv.ParseUint(fields[1], 10, 64)
			if err == nil {
				m[fields[0]] = v
			}
		}
	}
	return m
}

// AuditContainerLogDriver checks whether a container uses unbounded json-file logging vs recommended local driver.
type LogDriverDiagnostic struct {
	ContainerID string `json:"container_id"`
	Driver      string `json:"driver"`
	MaxSize     string `json:"max_size"`
	Healthy     bool   `json:"healthy"`
	Recommendation string `json:"recommendation"`
}

func AuditLogDriver(containerID, driver string, logOpts map[string]string) LogDriverDiagnostic {
	d := LogDriverDiagnostic{
		ContainerID: containerID,
		Driver:      driver,
		MaxSize:     logOpts["max-size"],
	}
	if driver == "local" || (driver == "json-file" && d.MaxSize != "") {
		d.Healthy = true
		d.Recommendation = "ok"
		return d
	}
	d.Healthy = false
	d.Recommendation = "Switch Docker daemon/service log driver to 'local' or configure json-file max-size to prevent disk exhaustion."
	return d
}

// LogicalDumpSpec configures safe live database dump commands (never raw-copying live DB volume files!).
type LogicalDumpSpec struct {
	DBType        string // postgres, mariadb, mysql, mongodb
	ContainerName string
	Database      string
	Username      string
	OutputPath    string
}

// BuildLogicalDumpCommand produces an argv slice for exec.CommandContext (zero sh -c).
func BuildLogicalDumpCommand(spec LogicalDumpSpec) (bin string, args []string, err error) {
	if spec.ContainerName == "" || spec.OutputPath == "" {
		return "", nil, fmt.Errorf("container_name and output_path are required")
	}
	if strings.HasPrefix(spec.ContainerName, "-") || strings.ContainsAny(spec.ContainerName, " \t\r\n/\\\x00") {
		return "", nil, fmt.Errorf("invalid container_name %q", spec.ContainerName)
	}
	switch strings.ToLower(spec.DBType) {
	case "postgres", "postgresql":
		user := spec.Username
		if user == "" {
			user = "postgres"
		}
		dbName := spec.Database
		if dbName == "" {
			dbName = "postgres"
		}
		return "docker", []string{"exec", spec.ContainerName, "pg_dump", "-U", user, "-Fc", dbName}, nil

	case "mariadb", "mysql":
		user := spec.Username
		if user == "" {
			user = "root"
		}
		cmdName := "mariadb-dump"
		if strings.ToLower(spec.DBType) == "mysql" {
			cmdName = "mysqldump"
		}
		args = []string{"exec", spec.ContainerName, cmdName, "--single-transaction", "--routines", "--triggers", "-u", user}
		if spec.Database != "" {
			args = append(args, spec.Database)
		} else {
			args = append(args, "--all-databases")
		}
		return "docker", args, nil

	case "mongodb", "mongo":
		args = []string{"exec", spec.ContainerName, "mongodump", "--archive"}
		if spec.Database != "" {
			args = append(args, "--db", spec.Database)
		}
		return "docker", args, nil

	default:
		return "", nil, fmt.Errorf("unsupported logical dump db_type %q", spec.DBType)
	}
}

// BuildResticBackupArgs returns safe argv slices for Restic S3/Rclone snapshot & restore.
func BuildResticBackupArgs(repo, sourceDir string) []string {
	return []string{"-r", repo, "backup", sourceDir, "--json"}
}

func BuildResticRestoreArgs(repo, snapshotID, targetDir string) []string {
	return []string{"-r", repo, "restore", snapshotID, "--target", targetDir}
}

// HostSummary reports basic host platform details.
func HostSummary() map[string]string {
	hn, _ := os.Hostname()
	return map[string]string{
		"os":       runtime.GOOS,
		"arch":     runtime.GOARCH,
		"hostname": hn,
	}
}
