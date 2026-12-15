package securefs

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/kingpac-dev/compose-seaport/pkg/security"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

// DiskStackRef represents a File-First stack discovered on the local filesystem.
type DiskStackRef struct {
	ProjectSlug     string `json:"project_slug"`
	StackName       string `json:"stack_name"`
	DiskPath        string `json:"disk_path"`
	ComposeFilename string `json:"compose_filename"`
	HasDotEnv       bool   `json:"has_dot_env"`
}

// Manager manages File-First stack directories under <stacksRoot>/<project>/<stack>/
// strictly confined via os.OpenRoot and regex allowlists.
type Manager struct {
	stacksRoot string
}

// NewManager creates a File-First stack filesystem manager.
func NewManager(stacksRoot string) (*Manager, error) {
	abs, err := filepath.Abs(stacksRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve stacks root: %w", err)
	}
	if err := os.MkdirAll(abs, 0o750); err != nil {
		return nil, fmt.Errorf("create stacks root: %w", err)
	}
	return &Manager{stacksRoot: abs}, nil
}

func (m *Manager) StacksRoot() string {
	return m.stacksRoot
}

func (m *Manager) openStackFS(project, stack string) (*security.SafeStackFS, error) {
	stackDir, err := security.ResolveStackDir(m.stacksRoot, project, stack)
	if err != nil {
		return nil, err
	}
	return security.NewSafeStackFS(stackDir)
}

// ReadStackFiles reads the primary compose file and optional .env via os.OpenRoot.
func (m *Manager) ReadStackFiles(project, stack string) (*types.StackFiles, string, error) {
	sfs, err := m.openStackFS(project, stack)
	if err != nil {
		return nil, "", err
	}
	files, err := sfs.ListFiles()
	if err != nil {
		return nil, "", err
	}
	composeName := detectComposeFilename(files)
	if composeName == "" {
		return nil, sfs.BaseDir(), fmt.Errorf("no compose file found in stack %s/%s", project, stack)
	}
	composeBytes, err := sfs.ReadFile(composeName)
	if err != nil {
		return nil, "", err
	}
	var envText string
	if envBytes, err := sfs.ReadFile(".env"); err == nil {
		envText = string(envBytes)
	}
	return &types.StackFiles{
		ComposeFilename: composeName,
		ComposeYAML:     string(composeBytes),
		DotEnv:          envText,
	}, sfs.BaseDir(), nil
}

// WriteStackFiles writes compose.yaml (or allowlisted compose filename) and optional .env atomically via os.OpenRoot.
func (m *Manager) WriteStackFiles(project, stack string, files types.StackFiles) (string, error) {
	sfs, err := m.openStackFS(project, stack)
	if err != nil {
		return "", err
	}
	composeName := files.ComposeFilename
	if composeName == "" {
		composeName = "compose.yaml"
	}
	if composeName == ".env" {
		return "", fmt.Errorf("compose_filename cannot be .env")
	}
	if err := sfs.WriteFileAtomic(composeName, []byte(files.ComposeYAML)); err != nil {
		return "", err
	}
	if files.DotEnv != "" {
		if err := sfs.WriteFileAtomic(".env", []byte(files.DotEnv)); err != nil {
			return "", err
		}
	} else {
		_ = sfs.DeleteFile(".env")
	}
	return sfs.BaseDir(), nil
}

// DeleteStackFiles deletes only the allowlisted compose/.env files inside the stack folder.
// It NEVER deletes user bind-mount data directories unless removeDir is explicitly requested.
func (m *Manager) DeleteStackFiles(project, stack string, removeDir bool) error {
	sfs, err := m.openStackFS(project, stack)
	if err != nil {
		return err
	}
	files, err := sfs.ListFiles()
	if err != nil {
		return err
	}
	for _, f := range files {
		if err := sfs.DeleteFile(f); err != nil {
			return err
		}
	}
	if removeDir {
		// os.Remove only removes the directory if empty (never wipes leftover bind-mount data).
		_ = os.Remove(sfs.BaseDir())
	}
	return nil
}

// ScanDiskStacks discovers all File-First stacks under <stacksRoot>/<project>/<stack>/.
func (m *Manager) ScanDiskStacks() ([]DiskStackRef, error) {
	projEntries, err := os.ReadDir(m.stacksRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read stacks root: %w", err)
	}
	var out []DiskStackRef
	for _, pe := range projEntries {
		if !pe.IsDir() {
			continue
		}
		proj := pe.Name()
		if err := security.ValidateName("project", proj); err != nil {
			continue
		}
		stackEntries, err := os.ReadDir(filepath.Join(m.stacksRoot, proj))
		if err != nil {
			continue
		}
		for _, se := range stackEntries {
			if !se.IsDir() {
				continue
			}
			st := se.Name()
			if err := security.ValidateName("stack", st); err != nil {
				continue
			}
			sfs, err := m.openStackFS(proj, st)
			if err != nil {
				continue
			}
			files, err := sfs.ListFiles()
			if err != nil {
				continue
			}
			cn := detectComposeFilename(files)
			if cn == "" {
				continue
			}
			hasEnv := false
			for _, f := range files {
				if f == ".env" {
					hasEnv = true
				}
			}
			out = append(out, DiskStackRef{
				ProjectSlug:     proj,
				StackName:       st,
				DiskPath:        sfs.BaseDir(),
				ComposeFilename: cn,
				HasDotEnv:       hasEnv,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ProjectSlug == out[j].ProjectSlug {
			return out[i].StackName < out[j].StackName
		}
		return out[i].ProjectSlug < out[j].ProjectSlug
	})
	return out, nil
}

func detectComposeFilename(files []string) string {
	order := []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"}
	for _, want := range order {
		for _, f := range files {
			if f == want {
				return want
			}
		}
	}
	return ""
}
