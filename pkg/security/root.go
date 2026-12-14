package security

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// SafeStackFS confines all file operations to a single stack directory using Go 1.24.3+ os.OpenRoot.
type SafeStackFS struct {
	baseDir string
}

// NewSafeStackFS returns a confined filesystem helper for stackDir.
func NewSafeStackFS(stackDir string) (*SafeStackFS, error) {
	abs, err := filepath.Abs(stackDir)
	if err != nil {
		return nil, fmt.Errorf("resolve stack dir: %w", err)
	}
	return &SafeStackFS{baseDir: abs}, nil
}

// EnsureDir creates the stack directory if it does not yet exist.
func (s *SafeStackFS) EnsureDir() error {
	if err := os.MkdirAll(s.baseDir, 0o750); err != nil {
		return fmt.Errorf("mkdir stack dir: %w", err)
	}
	return nil
}

// BaseDir returns the absolute path of the confined stack directory.
func (s *SafeStackFS) BaseDir() string {
	return s.baseDir
}

// ReadFile reads an allowlisted stack file safely through os.OpenRoot.
func (s *SafeStackFS) ReadFile(filename string) ([]byte, error) {
	if err := ValidateStackFilename(filename); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(s.baseDir)
	if err != nil {
		return nil, fmt.Errorf("open stack root: %w", err)
	}
	defer root.Close()

	f, err := root.Open(filename)
	if err != nil {
		return nil, fmt.Errorf("open stack file %q: %w", filename, err)
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, 8<<20)) // 8 MiB limit
	if err != nil {
		return nil, fmt.Errorf("read stack file %q: %w", filename, err)
	}
	return data, nil
}

// WriteFileAtomic writes an allowlisted stack file inside os.OpenRoot.
func (s *SafeStackFS) WriteFileAtomic(filename string, content []byte) error {
	if err := ValidateStackFilename(filename); err != nil {
		return err
	}
	if err := s.EnsureDir(); err != nil {
		return err
	}
	root, err := os.OpenRoot(s.baseDir)
	if err != nil {
		return fmt.Errorf("open stack root: %w", err)
	}
	defer root.Close()

	// Write via temporary file inside the same confined root, then rename atomically.
	tmpName := "." + filename + ".tmp"
	f, err := root.OpenFile(tmpName, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("create temp stack file %q: %w", tmpName, err)
	}
	if _, err := f.Write(content); err != nil {
		_ = f.Close()
		_ = root.Remove(tmpName)
		return fmt.Errorf("write temp stack file %q: %w", tmpName, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = root.Remove(tmpName)
		return fmt.Errorf("sync temp stack file %q: %w", tmpName, err)
	}
	if err := f.Close(); err != nil {
		_ = root.Remove(tmpName)
		return fmt.Errorf("close temp stack file %q: %w", tmpName, err)
	}
	if err := root.Rename(tmpName, filename); err != nil {
		_ = root.Remove(tmpName)
		return fmt.Errorf("rename stack file %q: %w", filename, err)
	}
	return nil
}

// DeleteFile removes an allowlisted stack file inside os.OpenRoot.
func (s *SafeStackFS) DeleteFile(filename string) error {
	if err := ValidateStackFilename(filename); err != nil {
		return err
	}
	root, err := os.OpenRoot(s.baseDir)
	if err != nil {
		return fmt.Errorf("open stack root: %w", err)
	}
	defer root.Close()

	if err := root.Remove(filename); err != nil {
		return fmt.Errorf("remove stack file %q: %w", filename, err)
	}
	return nil
}

// ListFiles lists allowlisted stack files present inside the stack directory.
func (s *SafeStackFS) ListFiles() ([]string, error) {
	root, err := os.OpenRoot(s.baseDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("open stack root: %w", err)
	}
	defer root.Close()

	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, fmt.Errorf("readdir stack root: %w", err)
	}
	var out []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if _, ok := AllowedStackFiles[name]; ok {
			out = append(out, name)
		}
	}
	return out, nil
}

// ResolveStackDir constructs <stacksRoot>/<project>/<stack> after strict regex validation on both parts.
func ResolveStackDir(stacksRoot, project, stack string) (string, error) {
	if err := ValidateName("project", project); err != nil {
		return "", err
	}
	if err := ValidateName("stack", stack); err != nil {
		return "", err
	}
	absRoot, err := filepath.Abs(stacksRoot)
	if err != nil {
		return "", fmt.Errorf("resolve stacks root: %w", err)
	}
	joined := filepath.Join(absRoot, project, stack)
	rel, err := filepath.Rel(absRoot, joined)
	if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return "", fmt.Errorf("resolved stack dir escapes stacks root")
	}
	return joined, nil
}
