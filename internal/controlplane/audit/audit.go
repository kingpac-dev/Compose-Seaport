package audit

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/pkg/security"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

// NotificationChannel represents an external alert target (Slack, Discord, Telegram, Webhook).
type NotificationChannel struct {
	ID        string `json:"id"`
	OrgID     string `json:"org_id"`
	Kind      string `json:"kind"` // slack, discord, telegram, webhook
	Name      string `json:"name"`
	TargetURL string `json:"target_url"`
	Enabled   bool   `json:"enabled"`
	CreatedAt int64  `json:"created_at"`
}

// Service manages append-only immutable audit logs and SSRF-guarded webhook notifications.
type Service struct {
	store            *db.DB
	allowPrivateURLs bool
	httpClient       *http.Client
}

func NewService(store *db.DB, allowPrivateURLs bool) *Service {
	return &Service{
		store:            store,
		allowPrivateURLs: allowPrivateURLs,
		httpClient: &http.Client{
			Timeout: 5 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 5 {
					return fmt.Errorf("stopped after 5 redirects")
				}
				return security.ValidateExternalURL(req.URL.String(), allowPrivateURLs)
			},
		},
	}
}

// ComputeLineDiff produces a concise before/after line diff for audit records.
func ComputeLineDiff(before, after string) string {
	if before == after {
		return ""
	}
	bLines := strings.Split(before, "\n")
	aLines := strings.Split(after, "\n")
	var out strings.Builder
	max := len(bLines)
	if len(aLines) > max {
		max = len(aLines)
	}
	for i := 0; i < max; i++ {
		var bLine, aLine string
		if i < len(bLines) {
			bLine = bLines[i]
		}
		if i < len(aLines) {
			aLine = aLines[i]
		}
		if bLine == aLine {
			continue
		}
		if bLine != "" {
			fmt.Fprintf(&out, "- %s\n", bLine)
		}
		if aLine != "" {
			fmt.Fprintf(&out, "+ %s\n", aLine)
		}
	}
	return out.String()
}

// Record appends an immutable audit log entry.
func (s *Service) Record(ctx context.Context, entry types.AuditLog) error {
	if entry.ID == "" {
		entry.ID = db.NewID()
	}
	if entry.CreatedAt == 0 {
		entry.CreatedAt = db.NowMillis()
	}
	_, err := s.store.Exec(ctx,
		`INSERT INTO audit_logs (id, org_id, actor_user_id, actor_email, actor_ip, action, resource_type, resource_id, diff_text, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		entry.ID, entry.OrgID, entry.ActorUserID, entry.ActorEmail, entry.ActorIP, entry.Action, entry.ResourceType, entry.ResourceID, entry.DiffText, entry.CreatedAt,
	)
	return err
}

func (s *Service) ListLogs(ctx context.Context, orgID string, limit int) ([]types.AuditLog, error) {
	return s.ListLogsFiltered(ctx, orgID, "", "", limit)
}

// ListLogsFiltered returns immutable audit logs optionally filtered by action prefix and resource_type.
func (s *Service) ListLogsFiltered(ctx context.Context, orgID, actionFilter, resourceFilter string, limit int) ([]types.AuditLog, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	q := `SELECT id, org_id, actor_user_id, actor_email, actor_ip, action, resource_type, resource_id, diff_text, created_at FROM audit_logs`
	var clauses []string
	var args []any
	if orgID != "" {
		clauses = append(clauses, `org_id = ?`)
		args = append(args, orgID)
	}
	if af := strings.TrimSpace(actionFilter); af != "" {
		clauses = append(clauses, `LOWER(action) LIKE ?`)
		args = append(args, "%"+strings.ToLower(af)+"%")
	}
	if rf := strings.TrimSpace(resourceFilter); rf != "" {
		clauses = append(clauses, `resource_type = ?`)
		args = append(args, rf)
	}
	if len(clauses) > 0 {
		q += ` WHERE ` + strings.Join(clauses, ` AND `)
	}
	q += ` ORDER BY created_at DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.store.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []types.AuditLog{}
	for rows.Next() {
		var a types.AuditLog
		if err := rows.Scan(&a.ID, &a.OrgID, &a.ActorUserID, &a.ActorEmail, &a.ActorIP, &a.Action, &a.ResourceType, &a.ResourceID, &a.DiffText, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Service) AddChannel(ctx context.Context, ch *NotificationChannel) error {
	if err := security.ValidateExternalURL(ch.TargetURL, s.allowPrivateURLs); err != nil {
		return err
	}
	if ch.ID == "" {
		ch.ID = db.NewID()
	}
	if ch.CreatedAt == 0 {
		ch.CreatedAt = db.NowMillis()
	}
	en := 0
	if ch.Enabled {
		en = 1
	}
	_, err := s.store.Exec(ctx,
		`INSERT INTO notification_channels (id, org_id, kind, name, target_url, enabled, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		ch.ID, ch.OrgID, ch.Kind, ch.Name, ch.TargetURL, en, ch.CreatedAt,
	)
	return err
}

func (s *Service) ListChannels(ctx context.Context, orgID string) ([]NotificationChannel, error) {
	rows, err := s.store.Query(ctx,
		`SELECT id, org_id, kind, name, target_url, enabled, created_at FROM notification_channels WHERE org_id = ? ORDER BY created_at DESC`, orgID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NotificationChannel{}
	for rows.Next() {
		var ch NotificationChannel
		var en int
		if err := rows.Scan(&ch.ID, &ch.OrgID, &ch.Kind, &ch.Name, &ch.TargetURL, &en, &ch.CreatedAt); err != nil {
			return nil, err
		}
		ch.Enabled = en == 1
		out = append(out, ch)
	}
	return out, rows.Err()
}

func (s *Service) DeleteChannel(ctx context.Context, orgID, id string) error {
	_, err := s.store.Exec(ctx, `DELETE FROM notification_channels WHERE id = ? AND org_id = ?`, id, orgID)
	return err
}

func buildNotificationPayload(kind, title, message string) any {
	switch kind {
	case "slack":
		return map[string]string{"text": fmt.Sprintf("*%s*\n%s", title, message)}
	case "discord":
		return map[string]string{"content": fmt.Sprintf("**%s**\n%s", title, message)}
	case "telegram":
		return map[string]string{"text": fmt.Sprintf("%s\n%s", title, message)}
	default:
		return map[string]string{"event": title, "message": message}
	}
}

func (s *Service) sendToChannel(ctx context.Context, ch NotificationChannel, title, message string) error {
	if err := security.ValidateExternalURL(ch.TargetURL, s.allowPrivateURLs); err != nil {
		return err
	}
	b, _ := json.Marshal(buildNotificationPayload(ch.Kind, title, message))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ch.TargetURL, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
	}
	return nil
}

// TestChannel delivers a synthetic test ping to a saved notification channel after SSRF check.
func (s *Service) TestChannel(ctx context.Context, orgID, channelID string) error {
	var ch NotificationChannel
	var en int
	err := s.store.QueryRow(ctx,
		`SELECT id, org_id, kind, name, target_url, enabled, created_at FROM notification_channels WHERE id = ? AND org_id = ?`,
		channelID, orgID,
	).Scan(&ch.ID, &ch.OrgID, &ch.Kind, &ch.Name, &ch.TargetURL, &en, &ch.CreatedAt)
	if err != nil {
		if err == sql.ErrNoRows {
			return fmt.Errorf("notification channel not found")
		}
		return err
	}
	return s.sendToChannel(ctx, ch, "Compose Seaport Alert Test", fmt.Sprintf("Test ping from channel %q.", ch.Name))
}

// DispatchNotification sends alerts to all enabled channels for orgID after SSRF validation.
func (s *Service) DispatchNotification(ctx context.Context, orgID, title, message string) {
	channels, err := s.ListChannels(ctx, orgID)
	if err != nil {
		return
	}
	for _, ch := range channels {
		if !ch.Enabled {
			continue
		}
		_ = s.sendToChannel(ctx, ch, title, message)
	}
}
