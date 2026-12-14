package org

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/pkg/security"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

var nonSlugRegex = regexp.MustCompile(`[^a-z0-9_-]+`)

// Service manages the Organization -> Project -> Environment hierarchy and stack quotas.
type Service struct {
	store *db.DB
}

func NewService(store *db.DB) *Service {
	return &Service{store: store}
}

func Slugify(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = strings.ReplaceAll(s, " ", "-")
	s = nonSlugRegex.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-_")
	if len(s) > 60 {
		s = s[:60]
	}
	if s == "" || security.ValidateName("slug", s) != nil {
		return "ws-" + db.NewID()[:8]
	}
	return s
}

func (s *Service) CreateOrganization(ctx context.Context, name, slug string) (*types.Organization, error) {
	if strings.TrimSpace(name) == "" {
		return nil, fmt.Errorf("organization name is required")
	}
	if slug == "" {
		slug = Slugify(name)
	}
	if err := security.ValidateName("organization", slug); err != nil {
		return nil, err
	}
	o := &types.Organization{Name: strings.TrimSpace(name), Slug: slug}
	if err := s.store.CreateOrganization(ctx, o); err != nil {
		return nil, err
	}
	return o, nil
}

func (s *Service) ListOrganizations(ctx context.Context) ([]types.Organization, error) {
	return s.store.ListOrganizations(ctx)
}

func (s *Service) CreateProject(ctx context.Context, orgID, name, slug string) (*types.Project, error) {
	if orgID == "" || strings.TrimSpace(name) == "" {
		return nil, fmt.Errorf("org_id and project name are required")
	}
	if slug == "" {
		slug = Slugify(name)
	}
	if err := security.ValidateName("project", slug); err != nil {
		return nil, err
	}
	p := &types.Project{OrgID: orgID, Name: strings.TrimSpace(name), Slug: slug}
	if err := s.store.CreateProject(ctx, p); err != nil {
		return nil, err
	}
	return p, nil
}

func (s *Service) ListProjects(ctx context.Context, orgID string) ([]types.Project, error) {
	return s.store.ListProjects(ctx, orgID)
}

func (s *Service) CreateEnvironment(ctx context.Context, projectID, name, slug string) (*types.Environment, error) {
	if projectID == "" || strings.TrimSpace(name) == "" {
		return nil, fmt.Errorf("project_id and environment name are required")
	}
	if slug == "" {
		slug = Slugify(name)
	}
	if err := security.ValidateName("environment", slug); err != nil {
		return nil, err
	}
	e := &types.Environment{ProjectID: projectID, Name: strings.TrimSpace(name), Slug: slug}
	if err := s.store.CreateEnvironment(ctx, e); err != nil {
		return nil, err
	}
	return e, nil
}

func (s *Service) ListEnvironments(ctx context.Context, projectID string) ([]types.Environment, error) {
	return s.store.ListEnvironments(ctx, projectID)
}

// CheckStackQuota verifies an organization has not exceeded its stack quota before creating a new stack.
func (s *Service) CheckStackQuota(ctx context.Context, orgID string) error {
	var maxStacks, current int
	if err := s.store.QueryRow(ctx, `SELECT max_stacks FROM organizations WHERE id = ?`, orgID).Scan(&maxStacks); err != nil {
		return fmt.Errorf("lookup org quota: %w", err)
	}
	err := s.store.QueryRow(ctx,
		`SELECT COUNT(*) FROM stacks st
		 JOIN environments e ON st.env_id = e.id
		 JOIN projects p ON e.project_id = p.id
		 WHERE p.org_id = ?`, orgID,
	).Scan(&current)
	if err != nil {
		return fmt.Errorf("count org stacks: %w", err)
	}
	if maxStacks > 0 && current >= maxStacks {
		return fmt.Errorf("organization stack quota exceeded (%d/%d)", current, maxStacks)
	}
	return nil
}
