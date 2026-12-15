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
	now := db.NowMillis()

	var existingOrg string
	var existingID string
	err = v.store.QueryRow(ctx,
		`SELECT id, org_id FROM secrets WHERE scope_type = ? AND scope_id = ? AND key_name = ?`,
		scopeType, scopeID, keyName,
	).Scan(&existingID, &existingOrg)
	if err == nil {
		if existingOrg != orgID {
			return nil, fmt.Errorf("secret scope belongs to another organization")
		}
		_, err = v.store.Exec(ctx,
			`UPDATE secrets SET encrypted_dek = ?, nonce = ?, ciphertext = ?, key_version = ?, updated_at = ? WHERE id = ?`,
			packedDEK, nonce, ciphertext, keyVer, now, existingID,
		)
		if err != nil {
			return nil, fmt.Errorf("update secret: %w", err)
		}
		return &SecretItem{
			ID:         existingID,
			OrgID:      orgID,
			ScopeType:  scopeType,
			ScopeID:    scopeID,
			KeyName:    keyName,
			KeyVersion: keyVer,
			UpdatedAt:  now,
		}, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("lookup secret: %w", err)
	}

	id := db.NewID()
	_, err = v.store.Exec(ctx,
		`INSERT INTO secrets (id, org_id, scope_type, scope_id, key_name, encrypted_dek, nonce, ciphertext, key_version, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, orgID, scopeType, scopeID, keyName, packedDEK, nonce, ciphertext, keyVer, now,
	)
	if err != nil {
		return nil, fmt.Errorf("insert secret: %w", err)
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
	out := []SecretItem{}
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
			`SELECT key_name, encrypted_dek, nonce, ciphertext FROM secrets WHERE org_id = ? AND scope_type = ? AND scope_id = ?`,
			orgID, layer.scopeType, layer.scopeID,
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

// PreloadRedactor loads all encrypted secrets at startup so log redaction remains active after restarts.
func (v *Vault) PreloadRedactor(ctx context.Context) error {
	rows, err := v.store.Query(ctx, `SELECT encrypted_dek, nonce, ciphertext FROM secrets`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var packedDEK, nonce, ct []byte
		if err := rows.Scan(&packedDEK, &nonce, &ct); err != nil {
			continue
		}
		if plain, derr := v.decryptPacked(packedDEK, nonce, ct); derr == nil && plain != "" {
			v.redactor.Add(plain)
		}
	}
	return rows.Err()
}

// SealString encrypts a platform-level setting string (e.g. OIDC client_secret) under MasterKEK.
func (v *Vault) SealString(plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	nonce, ct, err := sealGCM(v.masterKEK, []byte(plaintext))
	if err != nil {
		return "", err
	}
	packed := append(append([]byte{}, nonce...), ct...)
	return fmt.Sprintf("gcm:%x", packed), nil
}

// OpenString decrypts a platform-level setting sealed by SealString.
func (v *Vault) OpenString(sealed string) (string, error) {
	if sealed == "" {
		return "", nil
	}
	const prefix = "gcm:"
	if len(sealed) <= len(prefix) || sealed[:len(prefix)] != prefix {
		return "", fmt.Errorf("invalid sealed format")
	}
	var packed []byte
	if _, err := fmt.Sscanf(sealed[len(prefix):], "%x", &packed); err != nil || len(packed) <= 12 {
		return "", fmt.Errorf("decode sealed value: %w", err)
	}
	plain, err := openGCM(v.masterKEK, packed[:12], packed[12:])
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// DeleteSecret removes a secret entry.
func (v *Vault) DeleteSecret(ctx context.Context, orgID, secretID string) error {
	_, err := v.store.Exec(ctx, `DELETE FROM secrets WHERE id = ? AND org_id = ?`, secretID, orgID)
	return err
}

// RotateOrgDEK generates a fresh 256-bit Tenant DEK for orgID wrapped under Master KEK,
// re-encrypts all organization secrets with fresh AES-256-GCM nonces, and bumps key_version.
func (v *Vault) RotateOrgDEK(ctx context.Context, orgID string) (newVersion int, rotatedCount int, err error) {
	if orgID == "" {
		return 0, 0, fmt.Errorf("org_id is required")
	}
	newDEK := make([]byte, 32)
	if _, err := rand.Read(newDEK); err != nil {
		return 0, 0, fmt.Errorf("generate new org DEK: %w", err)
	}
	dekNonce, encDEK, err := sealGCM(v.masterKEK, newDEK)
	if err != nil {
		return 0, 0, fmt.Errorf("wrap new org DEK: %w", err)
	}
	now := db.NowMillis()

	var curVer int
	qErr := v.store.QueryRow(ctx, `SELECT key_version FROM org_deks WHERE org_id = ?`, orgID).Scan(&curVer)
	if qErr != nil {
		if !errors.Is(qErr, sql.ErrNoRows) {
			return 0, 0, fmt.Errorf("query current org DEK: %w", qErr)
		}
		newVersion = 1
		if _, err := v.store.Exec(ctx,
			`INSERT INTO org_deks (org_id, encrypted_dek, nonce, key_version, updated_at) VALUES (?, ?, ?, ?, ?)`,
			orgID, encDEK, dekNonce, newVersion, now,
		); err != nil {
			return 0, 0, fmt.Errorf("insert rotated org DEK: %w", err)
		}
	} else {
		newVersion = curVer + 1
		if _, err := v.store.Exec(ctx,
			`UPDATE org_deks SET encrypted_dek = ?, nonce = ?, key_version = ?, updated_at = ? WHERE org_id = ?`,
			encDEK, dekNonce, newVersion, now, orgID,
		); err != nil {
			return 0, 0, fmt.Errorf("update rotated org DEK: %w", err)
		}
	}

	packedNewDEK := append(append([]byte{}, dekNonce...), encDEK...)

	type secretRow struct {
		id         string
		packedDEK  []byte
		nonce      []byte
		ciphertext []byte
	}
	rows, err := v.store.Query(ctx,
		`SELECT id, encrypted_dek, nonce, ciphertext FROM secrets WHERE org_id = ?`, orgID,
	)
	if err != nil {
		return 0, 0, fmt.Errorf("list secrets for rotation: %w", err)
	}
	var items []secretRow
	for rows.Next() {
		var r secretRow
		if scanErr := rows.Scan(&r.id, &r.packedDEK, &r.nonce, &r.ciphertext); scanErr == nil {
			items = append(items, r)
		}
	}
	_ = rows.Close()

	for _, it := range items {
		plain, derr := v.decryptPacked(it.packedDEK, it.nonce, it.ciphertext)
		if derr != nil {
			return 0, rotatedCount, fmt.Errorf("decrypt secret %s during rotation: %w", it.id, derr)
		}
		v.redactor.Add(plain)
		sNonce, sCipher, serr := sealGCM(newDEK, []byte(plain))
		if serr != nil {
			return 0, rotatedCount, fmt.Errorf("re-encrypt secret %s: %w", it.id, serr)
		}
		if _, uerr := v.store.Exec(ctx,
			`UPDATE secrets SET encrypted_dek = ?, nonce = ?, ciphertext = ?, key_version = ?, updated_at = ? WHERE id = ?`,
			packedNewDEK, sNonce, sCipher, newVersion, now, it.id,
		); uerr != nil {
			return 0, rotatedCount, fmt.Errorf("persist rotated secret %s: %w", it.id, uerr)
		}
		rotatedCount++
	}
	return newVersion, rotatedCount, nil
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
