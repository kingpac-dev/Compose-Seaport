package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
)

const patPrefix = "spt_pat_"

// APIToken represents stored metadata for a Scoped Personal Access Token (hash is never returned).
type APIToken struct {
	ID          string `json:"id"`
	UserID      string `json:"user_id"`
	Name        string `json:"name"`
	TokenPrefix string `json:"token_prefix"`
	Scope       string `json:"scope"` // full, read_only, metrics_only
	ExpiresAt   int64  `json:"expires_at"`
	LastUsedAt  int64  `json:"last_used_at"`
	CreatedAt   int64  `json:"created_at"`
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// CreateAPIToken mints a new scoped PAT and returns metadata plus the one-time plaintext secret.
func (s *Service) CreateAPIToken(ctx context.Context, userID, name, scope string, expiresInDays int) (*APIToken, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, "", fmt.Errorf("token name is required")
	}
	scope = strings.TrimSpace(scope)
	if scope == "" {
		scope = "full"
	}
	switch scope {
	case "full", "read_only", "metrics_only":
	default:
		return nil, "", fmt.Errorf("scope must be full, read_only, or metrics_only")
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return nil, "", err
	}
	rawToken := patPrefix + hex.EncodeToString(buf)
	prefix := rawToken[:16]
	now := db.NowMillis()
	var expiresAt int64
	if expiresInDays > 0 {
		if expiresInDays > 3650 {
			expiresInDays = 3650
		}
		expiresAt = now + int64(expiresInDays)*24*int64(time.Hour/time.Millisecond)
	}
	tok := &APIToken{
		ID:          db.NewID(),
		UserID:      userID,
		Name:        name,
		TokenPrefix: prefix,
		Scope:       scope,
		ExpiresAt:   expiresAt,
		CreatedAt:   now,
	}
	_, err := s.store.Exec(ctx,
		`INSERT INTO api_tokens (id, user_id, name, token_prefix, token_hash, scope, expires_at, last_used_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?)`,
		tok.ID, tok.UserID, tok.Name, tok.TokenPrefix, hashToken(rawToken), tok.Scope, tok.ExpiresAt, tok.CreatedAt,
	)
	if err != nil {
		return nil, "", err
	}
	return tok, rawToken, nil
}

// ListAPITokens returns token metadata (without hashes) for userID.
func (s *Service) ListAPITokens(ctx context.Context, userID string) ([]APIToken, error) {
	rows, err := s.store.Query(ctx,
		`SELECT id, user_id, name, token_prefix, scope, expires_at, last_used_at, created_at
		 FROM api_tokens WHERE user_id = ? ORDER BY created_at DESC`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]APIToken, 0)
	for rows.Next() {
		var t APIToken
		if err := rows.Scan(&t.ID, &t.UserID, &t.Name, &t.TokenPrefix, &t.Scope, &t.ExpiresAt, &t.LastUsedAt, &t.CreatedAt); err == nil {
			out = append(out, t)
		}
	}
	return out, rows.Err()
}

// RevokeAPIToken deletes an API token when owned by actorUserID or when caller is SuperAdmin.
func (s *Service) RevokeAPIToken(ctx context.Context, tokenID, actorUserID string, isSuperAdmin bool) error {
	var res sql.Result
	var err error
	if isSuperAdmin {
		res, err = s.store.Exec(ctx, `DELETE FROM api_tokens WHERE id = ?`, tokenID)
	} else {
		res, err = s.store.Exec(ctx, `DELETE FROM api_tokens WHERE id = ? AND user_id = ?`, tokenID, actorUserID)
	}
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// AuthenticatePAT validates a bearer Personal Access Token and returns scoped Claims.
func (s *Service) AuthenticatePAT(ctx context.Context, rawToken string) (*Claims, error) {
	if !strings.HasPrefix(rawToken, patPrefix) {
		return nil, fmt.Errorf("invalid api token format")
	}
	var tokenID, userID, scope string
	var expiresAt int64
	err := s.store.QueryRow(ctx,
		`SELECT id, user_id, scope, expires_at FROM api_tokens WHERE token_hash = ?`,
		hashToken(rawToken),
	).Scan(&tokenID, &userID, &scope, &expiresAt)
	if err != nil {
		return nil, fmt.Errorf("invalid api token")
	}
	now := db.NowMillis()
	if expiresAt > 0 && now > expiresAt {
		return nil, fmt.Errorf("api token expired")
	}
	u, err := s.store.GetUserByID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("token owner not found")
	}
	_, _ = s.store.Exec(ctx, `UPDATE api_tokens SET last_used_at = ? WHERE id = ?`, now, tokenID)
	return &Claims{
		UserID:       u.ID,
		Email:        u.Email,
		DisplayName:  u.DisplayName,
		IsSuperAdmin: u.IsSuperAdmin,
		TokenScope:   scope,
	}, nil
}

// ChangePassword updates a user's password after verifying the current password.
func (s *Service) ChangePassword(ctx context.Context, userID, currentPassword, newPassword string) error {
	u, err := s.store.GetUserByID(ctx, userID)
	if err != nil {
		return fmt.Errorf("user not found")
	}
	if !VerifyPassword(currentPassword, u.PasswordHash) {
		return fmt.Errorf("current password is incorrect")
	}
	newHash, err := HashPassword(newPassword)
	if err != nil {
		return err
	}
	_, err = s.store.Exec(ctx, `UPDATE users SET password_hash = ? WHERE id = ?`, newHash, userID)
	return err
}

// DeleteUser removes a non-self user safely while ensuring at least one superadmin remains.
func (s *Service) DeleteUser(ctx context.Context, targetUserID, actorUserID string) error {
	if strings.TrimSpace(targetUserID) == "" {
		return fmt.Errorf("user id required")
	}
	if targetUserID == actorUserID {
		return fmt.Errorf("cannot delete your own active account")
	}
	u, err := s.store.GetUserByID(ctx, targetUserID)
	if err != nil {
		return sql.ErrNoRows
	}
	if u.IsSuperAdmin {
		var count int
		if err := s.store.QueryRow(ctx, `SELECT COUNT(*) FROM users WHERE is_superadmin = 1`).Scan(&count); err == nil && count <= 1 {
			return fmt.Errorf("cannot delete the last remaining superadmin")
		}
	}
	if _, err := s.store.Exec(ctx, `DELETE FROM users WHERE id = ?`, targetUserID); err != nil {
		return err
	}
	_ = s.RBAC.Reload(ctx)
	return nil
}
