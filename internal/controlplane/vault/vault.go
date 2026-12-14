package vault

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/pkg/security"
)

// SecretItem represents a secret metadata entry without exposing plaintext unless explicitly decrypted for runtime injection.
type SecretItem struct {
	ID         string `json:"id"`
	OrgID      string `json:"org_id"`
	ScopeType  string `json:"scope_type"` // org, project, env, stack
	ScopeID    string `json:"scope_id"`
	KeyName    string `json:"key_name"`
	KeyVersion int    `json:"key_version"`
	UpdatedAt  int64  `json:"updated_at"`
}

// Vault implements Envelope Encryption:
// Master KEK (32B, outside DB) -> per-Org Tenant DEK (32B) -> AES-256-GCM Secret Ciphertext (12B random nonce).
type Vault struct {
	store     *db.DB
	masterKEK []byte
	redactor  *security.SecretRedactor
}

func NewVault(store *db.DB, masterKEK []byte, redactor *security.SecretRedactor) (*Vault, error) {
	if len(masterKEK) != 32 {
		return nil, fmt.Errorf("master KEK must be exactly 32 bytes (256-bit), got %d", len(masterKEK))
	}
	if redactor == nil {
		redactor = security.NewSecretRedactor()
	}
	return &Vault{
		store:     store,
		masterKEK: masterKEK,
		redactor:  redactor,
	}, nil
}

func (v *Vault) Redactor() *security.SecretRedactor {
	return v.redactor
}

func sealGCM(key, plaintext []byte) (nonce []byte, ciphertext []byte, err error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, err
	}
	nonce = make([]byte, gcm.NonceSize()) // 12 bytes
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, err
	}
	ciphertext = gcm.Seal(nil, nonce, plaintext, nil)
	return nonce, ciphertext, nil
}

func openGCM(key, nonce, ciphertext []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return gcm.Open(nil, nonce, ciphertext, nil)
}

func (v *Vault) getOrCreateOrgDEK(ctx context.Context, orgID string) (dek []byte, encryptedDEK []byte, version int, err error) {
	var dekNonce []byte
	err = v.store.QueryRow(ctx,
		`SELECT encrypted_dek, nonce, key_version FROM org_deks WHERE org_id = ?`, orgID,
	).Scan(&encryptedDEK, &dekNonce, &version)
	if err == nil {
		plainDEK, oerr := openGCM(v.masterKEK, dekNonce, encryptedDEK)
		if oerr != nil {
			return nil, nil, 0, fmt.Errorf("decrypt org DEK: %w", oerr)
		}
		// Pack nonce + encryptedDEK together for secret row reference
		packed := append(append([]byte{}, dekNonce...), encryptedDEK...)
		return plainDEK, packed, version, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, nil, 0, fmt.Errorf("query org DEK: %w", err)
	}

	plainDEK := make([]byte, 32)
	if _, err := rand.Read(plainDEK); err != nil {
		return nil, nil, 0, fmt.Errorf("generate org DEK: %w", err)
	}
	nonce, encDEK, err := sealGCM(v.masterKEK, plainDEK)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("encrypt org DEK: %w", err)
	}
	_, err = v.store.Exec(ctx,
		`INSERT INTO org_deks (org_id, encrypted_dek, nonce, key_version, updated_at) VALUES (?, ?, ?, 1, ?)`,
		orgID, encDEK, nonce, db.NowMillis(),
	)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("persist org DEK: %w", err)
	}
	packed := append(append([]byte{}, nonce...), encDEK...)
	return plainDEK, packed, 1, nil
}

// SetSecret encrypts and stores a secret under org/project/env/stack scope.
func (v *Vault) SetSecret(ctx context.Context, orgID, scopeType, scopeID, keyName, plaintext string) (*SecretItem, error) {
	switch scopeType {
	case "org", "project", "env", "stack":
	default:
		return nil, fmt.Errorf("invalid secret scope_type %q", scopeType)
	}
	if keyName == "" || orgID == "" || scopeID == "" {
		return nil, fmt.Errorf("org_id, scope_id, and key_name are required")
	}

	dek, packedDEK, keyVer, err := v.getOrCreateOrgDEK(ctx, orgID)
	if err != nil {
		return nil, err
	}
	nonce, ciphertext, err := sealGCM(dek, []byte(plaintext))
	if err != nil {
		return nil, fmt.Errorf("encrypt secret: %w", err)
	}
	v.redactor.Add(plaintext)

	id := db.NewID()
	now := db.NowMillis()
	_, err = v.store.Exec(ctx,
		`INSERT INTO secrets (id, org_id, scope_type, scope_id, key_name, encrypted_dek, nonce, ciphertext, key_version, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(scope_type, scope_id, key_name) DO UPDATE SET
		 encrypted_dek = excluded.encrypted_dek, nonce = excluded.nonce, ciphertext = excluded.ciphertext,
		 key_version = excluded.key_version, updated_at = excluded.updated_at`,
		id, orgID, scopeType, scopeID, keyName, packedDEK, nonce, ciphertext, keyVer, now,
	)
	if err != nil {
		return nil, fmt.Errorf("upsert secret: %w", err)
	}
	return &SecretItem{
		ID:         id,
		OrgID:      orgID,
		ScopeType:  scopeType,
		ScopeID:    scopeID,
		KeyName:    keyName,
		KeyVersion: keyVer,
		UpdatedAt:  now,
	}, nil
}

// ListSecrets returns secret metadata (never plaintext) for a scope or organization.
func (v *Vault) ListSecrets(ctx context.Context, orgID, scopeType, scopeID string) ([]SecretItem, error) {
	q := `SELECT id, org_id, scope_type, scope_id, key_name, key_version, updated_at FROM secrets WHERE org_id = ?`
	args := []any{orgID}
	if scopeType != "" && scopeID != "" {
		q += ` AND scope_type = ? AND scope_id = ?`
		args = append(args, scopeType, scopeID)
	}
	q += ` ORDER BY key_name ASC`
	rows, err := v.store.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SecretItem
	for rows.Next() {
		var it SecretItem
		if err := rows.Scan(&it.ID, &it.OrgID, &it.ScopeType, &it.ScopeID, &it.KeyName, &it.KeyVersion, &it.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// GetSecretDecrypted decrypts a single secret by ID (for internal Control Plane / Agent runtime use only).
func (v *Vault) GetSecretDecrypted(ctx context.Context, secretID string) (string, error) {
	var packedDEK, nonce, ciphertext []byte
	err := v.store.QueryRow(ctx,
		`SELECT encrypted_dek, nonce, ciphertext FROM secrets WHERE id = ?`, secretID,
	).Scan(&packedDEK, &nonce, &ciphertext)
	if err != nil {
		return "", err
	}
	return v.decryptPacked(packedDEK, nonce, ciphertext)
}

// ResolveScopedEnv resolves inherited secrets in order: org -> project -> env -> stack (most specific wins).
func (v *Vault) ResolveScopedEnv(ctx context.Context, orgID, projectID, envID, stackID string) (map[string]string, error) {
	resolved := map[string]string{}
	layers := []struct {
		scopeType string
		scopeID   string
	}{
		{"org", orgID},
		{"project", projectID},
		{"env", envID},
		{"stack", stackID},
	}
	for _, layer := range layers {
		if layer.scopeID == "" {
			continue
		}
		rows, err := v.store.Query(ctx,
			`SELECT key_name, encrypted_dek, nonce, ciphertext FROM secrets WHERE scope_type = ? AND scope_id = ?`,
			layer.scopeType, layer.scopeID,
		)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var key string
			var packedDEK, nonce, ct []byte
			if err := rows.Scan(&key, &packedDEK, &nonce, &ct); err != nil {
				_ = rows.Close()
				return nil, err
			}
			plain, derr := v.decryptPacked(packedDEK, nonce, ct)
			if derr != nil {
				_ = rows.Close()
				return nil, derr
			}
			v.redactor.Add(plain)
			resolved[key] = plain
		}
		_ = rows.Close()
	}
	return resolved, nil
}

// DeleteSecret removes a secret entry.
func (v *Vault) DeleteSecret(ctx context.Context, orgID, secretID string) error {
	_, err := v.store.Exec(ctx, `DELETE FROM secrets WHERE id = ? AND org_id = ?`, secretID, orgID)
	return err
}

func (v *Vault) decryptPacked(packedDEK, nonce, ciphertext []byte) (string, error) {
	if len(packedDEK) <= 12 {
		return "", fmt.Errorf("corrupt packed DEK")
	}
	dekNonce := packedDEK[:12]
	encDEK := packedDEK[12:]
	dek, err := openGCM(v.masterKEK, dekNonce, encDEK)
	if err != nil {
		return "", fmt.Errorf("unwrap DEK with KEK: %w", err)
	}
	plain, err := openGCM(dek, nonce, ciphertext)
	if err != nil {
		return "", fmt.Errorf("decrypt secret ciphertext: %w", err)
	}
	return string(plain), nil
}
