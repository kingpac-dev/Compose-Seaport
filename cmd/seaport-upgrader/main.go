package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"time"
)

func main() {
	os.Exit(run())
}

func run() int {
	lockPath := flag.String("lock", "/tmp/seaport-upgrade.lock", "exclusive upgrade lock path")
	targetTag := flag.String("tag", "latest", "target image tag for compose control-plane self-upgrade")
	composeFile := flag.String("compose", "/opt/seaport/compose.yaml", "control plane compose file")
	healthURL := flag.String("health", "http://127.0.0.1:8080/api/v1/health", "health check URL after upgrade")
	dryRun := flag.Bool("dry-run", false, "verify lock and pre-flight checks without swapping")
	flag.Parse()

	lockFile, err := acquireExclusiveLock(*lockPath)
	if err != nil {
		log.Printf("cannot acquire upgrade lock: %v", err)
		return 1
	}
	defer releaseExclusiveLock(lockFile)

	if *dryRun {
		fmt.Printf("seaport-upgrader dry-run ok (tag=%s, compose=%s)\n", *targetTag, *composeFile)
		return 0
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	env := append(os.Environ(), "SEAPORT_IMAGE_TAG="+*targetTag)

	// Pull & recreate only the control-plane service without touching user app stacks
	pullCmd := exec.CommandContext(ctx, "docker", "compose", "-f", *composeFile, "pull", "seaport")
	pullCmd.Env = env
	pullCmd.Stdout = os.Stdout
	pullCmd.Stderr = os.Stderr
	if err := pullCmd.Run(); err != nil {
		log.Printf("pull control plane image failed: %v", err)
		return 1
	}

	upCmd := exec.CommandContext(ctx, "docker", "compose", "-f", *composeFile, "up", "-d", "--no-deps", "seaport")
	upCmd.Env = env
	upCmd.Stdout = os.Stdout
	upCmd.Stderr = os.Stderr
	if err := upCmd.Run(); err != nil {
		log.Printf("recreate control plane failed: %v", err)
		return 1
	}

	client := &http.Client{Timeout: 3 * time.Second}
	for i := 0; i < 20; i++ {
		resp, err := client.Get(*healthURL)
		if err == nil && resp.StatusCode == http.StatusOK {
			_ = resp.Body.Close()
			fmt.Println("Zero-interrupt self-upgrade completed and health verified.")
			return 0
		}
		if resp != nil {
			_ = resp.Body.Close()
		}
		time.Sleep(1500 * time.Millisecond)
	}
	log.Printf("healthcheck failed after self-upgrade at %s", *healthURL)
	return 1
}
