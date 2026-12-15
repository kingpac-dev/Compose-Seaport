package scanner

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"

	"github.com/kingpac-dev/compose-seaport/pkg/security"
	"gopkg.in/yaml.v3"
)

// LintFinding describes a security or reliability issue in a Compose file.
type LintFinding struct {
	Severity string `json:"severity"` // critical, high, medium, low
	Service  string `json:"service"`
	Rule     string `json:"rule"`
	Message  string `json:"message"`
}

// ImageScanReport summarizes Trivy/Grype CVE results for an image.
type ImageScanReport struct {
	Image       string        `json:"image"`
	Scanner     string        `json:"scanner"` // trivy, grype, unavailable
	Critical    int           `json:"critical"`
	High        int           `json:"high"`
	Medium      int           `json:"medium"`
	Low         int           `json:"low"`
	Summary     string        `json:"summary"`
	Findings    []LintFinding `json:"findings,omitempty"`
}

// LintComposeSecurity performs built-in pure-Go static security checks on Compose YAML.
func LintComposeSecurity(composeYAML string, isSuperAdmin bool) ([]LintFinding, error) {
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(composeYAML), &doc); err != nil {
		return nil, fmt.Errorf("parse compose yaml: %w", err)
	}
	services, _ := doc["services"].(map[string]any)
	var findings []LintFinding
	for svcName, raw := range services {
		svc, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if priv, ok := svc["privileged"].(bool); ok && priv {
			findings = append(findings, LintFinding{
				Severity: "critical",
				Service:  svcName,
				Rule:     "NO_PRIVILEGED_CONTAINER",
				Message:  "Container runs with privileged: true, enabling host breakout.",
			})
		}
		if nm, ok := svc["network_mode"].(string); ok && nm == "host" {
			findings = append(findings, LintFinding{
				Severity: "high",
				Service:  svcName,
				Rule:     "AVOID_HOST_NETWORK",
				Message:  "network_mode: host bypasses Docker network isolation.",
			})
		}
		if img, ok := svc["image"].(string); ok && (strings.HasSuffix(img, ":latest") || !strings.Contains(img, ":")) {
			findings = append(findings, LintFinding{
				Severity: "low",
				Service:  svcName,
				Rule:     "PIN_IMAGE_TAG",
				Message:  fmt.Sprintf("Image %q is not pinned to an immutable version tag.", img),
			})
		}
		if _, hasHC := svc["healthcheck"]; !hasHC {
			findings = append(findings, LintFinding{
				Severity: "medium",
				Service:  svcName,
				Rule:     "MISSING_HEALTHCHECK",
				Message:  "Missing healthcheck prevents Healthcheck Gate validation during zero-downtime rollout.",
			})
		}
		var mountSources []string
		if vols, ok := svc["volumes"].([]any); ok {
			for _, v := range vols {
				if s, ok := v.(string); ok {
					if src, _, ok := strings.Cut(s, ":"); ok {
						mountSources = append(mountSources, src)
					}
				} else if m, ok := v.(map[string]any); ok {
					if src, ok := m["source"].(string); ok {
						mountSources = append(mountSources, src)
					}
				}
			}
		}
		if err := security.ValidateBindMounts(mountSources, false); err != nil {
			sev := "critical"
			if isSuperAdmin {
				sev = "high"
			}
			findings = append(findings, LintFinding{
				Severity: sev,
				Service:  svcName,
				Rule:     "SYSTEM_BIND_MOUNT",
				Message:  err.Error(),
			})
		}
	}
	return findings, nil
}

// ScanImage executes Trivy or Grype (if installed on host) via exec.CommandContext (zero sh -c).
func ScanImage(ctx context.Context, imageRef string) (*ImageScanReport, error) {
	imageRef = strings.TrimSpace(imageRef)
	if imageRef == "" || strings.HasPrefix(imageRef, "-") || strings.ContainsAny(imageRef, " \t\r\n;|&$`\"'\\") {
		return nil, fmt.Errorf("invalid image reference %q", imageRef)
	}
	if trivyBin, err := exec.LookPath("trivy"); err == nil {
		out, err := exec.CommandContext(ctx, trivyBin, "image", "--format", "json", "--quiet", imageRef).Output()
		if err != nil {
			return &ImageScanReport{Image: imageRef, Scanner: "trivy", Summary: err.Error()}, nil
		}
		return parseTrivyJSON(imageRef, out), nil
	}
	if grypeBin, err := exec.LookPath("grype"); err == nil {
		out, err := exec.CommandContext(ctx, grypeBin, imageRef, "-o", "json").Output()
		if err != nil {
			return &ImageScanReport{Image: imageRef, Scanner: "grype", Summary: err.Error()}, nil
		}
		return parseGrypeJSON(imageRef, out), nil
	}
	return &ImageScanReport{
		Image:   imageRef,
		Scanner: "unavailable",
		Summary: "trivy/grype binary not installed on node; static compose linting available",
	}, nil
}

func parseTrivyJSON(imageRef string, raw []byte) *ImageScanReport {
	var parsed struct {
		Results []struct {
			Vulnerabilities []struct {
				VulnerabilityID string `json:"VulnerabilityID"`
				Severity        string `json:"Severity"`
				Title           string `json:"Title"`
			} `json:"Vulnerabilities"`
		} `json:"Results"`
	}
	rep := &ImageScanReport{Image: imageRef, Scanner: "trivy"}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		rep.Summary = "failed to parse trivy output"
		return rep
	}
	for _, r := range parsed.Results {
		for _, v := range r.Vulnerabilities {
			switch strings.ToUpper(v.Severity) {
			case "CRITICAL":
				rep.Critical++
			case "HIGH":
				rep.High++
			case "MEDIUM":
				rep.Medium++
			case "LOW":
				rep.Low++
			}
		}
	}
	rep.Summary = fmt.Sprintf("Trivy: %d critical, %d high, %d medium, %d low", rep.Critical, rep.High, rep.Medium, rep.Low)
	return rep
}

func parseGrypeJSON(imageRef string, raw []byte) *ImageScanReport {
	var parsed struct {
		Matches []struct {
			Vulnerability struct {
				Severity string `json:"severity"`
			} `json:"vulnerability"`
		} `json:"matches"`
	}
	rep := &ImageScanReport{Image: imageRef, Scanner: "grype"}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		rep.Summary = "failed to parse grype output"
		return rep
	}
	for _, m := range parsed.Matches {
		switch strings.ToUpper(m.Vulnerability.Severity) {
		case "CRITICAL":
			rep.Critical++
		case "HIGH":
			rep.High++
		case "MEDIUM":
			rep.Medium++
		case "LOW":
			rep.Low++
		}
	}
	rep.Summary = fmt.Sprintf("Grype: %d critical, %d high, %d medium, %d low", rep.Critical, rep.High, rep.Medium, rep.Low)
	return rep
}
