package config

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Config holds all SEAPORT_* configuration for the Control Plane.
type Config struct {
	Env               string
	HTTPAddr          string
	TunnelAddr        string
	PublicURL         string
	DBDriver          string // sqlite | postgres
	DBDSN             string
	DataDir           string
	StacksDir         string
	MasterKEK         []byte
	KEKConfigured     bool
	JWTSecret         []byte
	AdminEmail        string
	AdminPassword     string
	AllowPrivateURLs  bool
	DefaultProxy      string // caddy | traefik
	ComposeRunnerPath string
}

// Load reads SEAPORT_* environment variables with sensible OS-aware defaults.
func Load() (*Config, error) {
	env := getenv("SEAPORT_ENV", "development")
	dataDir := getenv("SEAPORT_DATA_DIR", "./data")
	defaultStacks := "/opt/stacks"
	if runtime.GOOS == "windows" {
		defaultStacks = filepath.Join(dataDir, "stacks")
	}

	dbDriver := strings.ToLower(getenv("SEAPORT_DB_DRIVER", "sqlite"))
	if dbDriver == "postgresql" {
		dbDriver = "postgres"
	}
	defaultDSN := filepath.Join(dataDir, "seaport.db")
	if dbDriver == "postgres" {
		defaultDSN = ""
	}

	cfg := &Config{
		Env:               env,
		HTTPAddr:          getenv("SEAPORT_HTTP_ADDR", ":8080"),
		TunnelAddr:        getenv("SEAPORT_TUNNEL_ADDR", ":8443"),
		PublicURL:         getenv("SEAPORT_PUBLIC_URL", "http://localhost:8080"),
		DBDriver:          dbDriver,
		DBDSN:             getenv("SEAPORT_DB_DSN", defaultDSN),
		DataDir:           dataDir,
		StacksDir:         getenv("SEAPORT_STACKS_DIR", defaultStacks),
		AdminEmail:        os.Getenv("SEAPORT_ADMIN_EMAIL"),
		AdminPassword:     os.Getenv("SEAPORT_ADMIN_PASSWORD"),
		AllowPrivateURLs:  strings.EqualFold(getenv("SEAPORT_ALLOW_PRIVATE_URLS", "false"), "true"),
		DefaultProxy:      strings.ToLower(getenv("SEAPORT_DEFAULT_PROXY", "caddy")),
		ComposeRunnerPath: os.Getenv("SEAPORT_COMPOSE_RUNNER"),
	}

	if cfg.DBDriver == "postgres" && cfg.DBDSN == "" {
		return nil, fmt.Errorf("SEAPORT_DB_DSN is required when SEAPORT_DB_DRIVER=postgres")
	}

	rawKEK := strings.TrimSpace(os.Getenv("SEAPORT_MASTER_KEK"))
	if rawKEK != "" {
		kek, err := ParseKey32(rawKEK)
		if err != nil {
			return nil, fmt.Errorf("invalid SEAPORT_MASTER_KEK: %w", err)
		}
		cfg.MasterKEK = kek
		cfg.KEKConfigured = true
	} else {
		if strings.EqualFold(cfg.Env, "production") {
			return nil, fmt.Errorf("SEAPORT_MASTER_KEK is required in production mode (must be 32-byte hex or base64)")
		}
		kek := make([]byte, 32)
		if _, err := rand.Read(kek); err != nil {
			return nil, fmt.Errorf("generate ephemeral dev KEK: %w", err)
		}
		cfg.MasterKEK = kek
		cfg.KEKConfigured = false
	}

	rawJWT := strings.TrimSpace(os.Getenv("SEAPORT_JWT_SECRET"))
	if rawJWT != "" {
		if strings.EqualFold(cfg.Env, "production") && len(rawJWT) < 32 {
			log.Printf("WARNING: SEAPORT_JWT_SECRET is shorter than 32 bytes in production mode")
		}
		cfg.JWTSecret = []byte(rawJWT)
	} else {
		if strings.EqualFold(cfg.Env, "production") {
			log.Printf("WARNING: SEAPORT_JWT_SECRET not set in production mode; using ephemeral secret (sessions will reset on restart)")
		}
		secret := make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return nil, fmt.Errorf("generate JWT secret: %w", err)
		}
		cfg.JWTSecret = secret
	}

	return cfg, nil
}

// ParseKey32 parses a 32-byte key from 64-char hex or base64 encoding.
func ParseKey32(raw string) ([]byte, error) {
	if len(raw) == 64 {
		b, err := hex.DecodeString(raw)
		if err == nil && len(b) == 32 {
			return b, nil
		}
	}
	if b, err := base64.StdEncoding.DecodeString(raw); err == nil && len(b) == 32 {
		return b, nil
	}
	if b, err := base64.RawStdEncoding.DecodeString(raw); err == nil && len(b) == 32 {
		return b, nil
	}
	if len(raw) == 32 {
		return []byte(raw), nil
	}
	return nil, fmt.Errorf("expected 32-byte key in hex (64 chars) or base64")
}

func getenv(k, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return fallback
}
