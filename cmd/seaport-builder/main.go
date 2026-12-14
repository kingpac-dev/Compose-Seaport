package main

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/kingpac-dev/compose-seaport/internal/builder/pipeline"
	"github.com/kingpac-dev/compose-seaport/internal/builder/scanner"
	"github.com/kingpac-dev/compose-seaport/pkg/security"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if len(os.Args) > 1 && os.Args[1] == "build-once" {
		var req pipeline.BuildRequest
		if err := json.NewDecoder(os.Stdin).Decode(&req); err != nil {
			log.Fatalf("decode build request: %v", err)
		}
		res, err := pipeline.Execute(ctx, req, security.NewSecretRedactor(), func(line string) {
			log.Println(line)
		})
		if err != nil {
			log.Fatalf("build failed: %v", err)
		}
		if req.ImageTag != "" {
			scanRep, _ := scanner.ScanImage(ctx, req.ImageTag)
			_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"build": res, "scan": scanRep})
			return
		}
		_ = json.NewEncoder(os.Stdout).Encode(res)
		return
	}

	log.Printf("Compose Seaport Dedicated Build Agent ready (Zone 3: Railpack/BuildKit + Trivy/Grype)")
	<-ctx.Done()
}
