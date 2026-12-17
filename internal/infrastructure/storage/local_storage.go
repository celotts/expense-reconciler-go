package storage

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"expense-reconciler-go/internal/domain/shared"
)

type LocalStorage struct{ Dir string }

func SafeName(name string) string {
	name = filepath.Base(strings.TrimSpace(name))
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
	}
	s := strings.Trim(b.String(), ".")
	if s == "" {
		s = "archivo"
	}
	if len(s) > 120 {
		s = s[len(s)-120:]
	}
	return s
}

func (s LocalStorage) Save(_ context.Context, tenantID, batchID, docID, fileName string, data []byte) (string, error) {
	rel := filepath.Join(tenantID, batchID, docID+"-"+SafeName(fileName))
	full := filepath.Join(s.Dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		return "", err
	}
	if err := os.WriteFile(full, data, 0o640); err != nil {
		return "", err
	}
	return rel, nil
}
func (s LocalStorage) Read(_ context.Context, path string) ([]byte, error) {
	full, err := s.resolve(path)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(full)
	if os.IsNotExist(err) {
		return nil, shared.ErrNotFound
	}
	return b, err
}
func (s LocalStorage) Delete(_ context.Context, path string) error {
	full, err := s.resolve(path)
	if err != nil {
		return err
	}
	err = os.Remove(full)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
func (s LocalStorage) resolve(path string) (string, error) {
	base, err := filepath.Abs(s.Dir)
	if err != nil {
		return "", err
	}
	full, err := filepath.Abs(filepath.Join(base, path))
	if err != nil {
		return "", err
	}
	if full != base && !strings.HasPrefix(full, base+string(os.PathSeparator)) {
		return "", shared.ErrValidation
	}
	return full, nil
}
