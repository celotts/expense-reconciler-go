package storage

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"expense-reconciler-go/internal/domain/shared"
)

type LocalStorage struct{ Dir string }

type StagedFile struct {
	root      string
	original  string
	temporary string
	directory string
}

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

// validSegment: tenant/lote/documento son ids del servidor, nunca rutas.
// Sin esto, un id con ../ en Save escribía fuera de la custodia.
func validSegment(s string) bool {
	if s == "" || len(s) > 128 || s == "." || s == ".." {
		return false
	}
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}

func (s LocalStorage) Save(_ context.Context, tenantID, batchID, docID, fileName string, data []byte) (string, error) {
	if !validSegment(tenantID) || !validSegment(batchID) || !validSegment(docID) {
		return "", shared.ErrValidation
	}
	rel := filepath.Join(tenantID, batchID, docID+"-"+SafeName(fileName))
	dir := filepath.Join(s.Dir, tenantID, batchID)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}
	// La carpeta destino, ya resueltos symlinks, debe seguir dentro de la
	// custodia: un symlink plantado no redirige el original fuera.
	realDir, err := s.resolveExisting(dir)
	if err != nil {
		return "", err
	}
	full := filepath.Join(realDir, docID+"-"+SafeName(fileName))
	// Escritura atómica: temporal en la misma carpeta + rename. Un corte
	// a mitad no deja un original truncado que parezca íntegro.
	tmp, err := os.CreateTemp(realDir, ".tmp-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o640); err != nil {
		tmp.Close()
		return "", err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpName, full); err != nil {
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

func (s LocalStorage) StageDelete(_ context.Context, path string) (StagedFile, bool, error) {
	full, err := s.resolve(path)
	if err != nil {
		return StagedFile{}, false, err
	}
	info, err := os.Lstat(full)
	if os.IsNotExist(err) {
		return StagedFile{}, false, nil
	}
	if err != nil {
		return StagedFile{}, false, err
	}
	if !info.Mode().IsRegular() {
		return StagedFile{}, false, shared.ErrValidation
	}

	base, err := filepath.Abs(s.Dir)
	if err != nil {
		return StagedFile{}, false, err
	}
	base, err = filepath.EvalSymlinks(base)
	if err != nil {
		return StagedFile{}, false, err
	}
	directory, err := os.MkdirTemp(base, ".pending-delete-")
	if err != nil {
		return StagedFile{}, false, err
	}
	temporary := filepath.Join(directory, "original")
	if err := os.Rename(full, temporary); err != nil {
		_ = os.Remove(directory)
		return StagedFile{}, false, err
	}
	return StagedFile{root: base, original: full, temporary: temporary, directory: directory}, true, nil
}

func (s LocalStorage) Restore(staged StagedFile) error {
	if staged.temporary == "" {
		return nil
	}
	base, err := filepath.Abs(s.Dir)
	if err != nil {
		return err
	}
	base, err = filepath.EvalSymlinks(base)
	if err != nil {
		return err
	}
	if base != staged.root {
		return shared.ErrValidation
	}
	parent, err := s.resolveExisting(filepath.Dir(staged.original))
	if err != nil {
		return err
	}
	original := filepath.Join(parent, filepath.Base(staged.original))
	if _, err := os.Lstat(original); err == nil {
		return os.ErrExist
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(staged.temporary, original); err != nil {
		return err
	}
	return os.Remove(staged.directory)
}

func (f StagedFile) Finalize() error {
	if f.temporary == "" {
		return nil
	}
	if err := os.Remove(f.temporary); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.Remove(f.directory)
}

// resolve: contención léxica (../) y real (symlinks). Un symlink dentro
// de la custodia que apunte fuera no se lee ni se borra a través de él.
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
	if _, err := os.Lstat(full); err != nil {
		if os.IsNotExist(err) {
			return full, nil // Read/Delete traducen a no-encontrado
		}
		return "", err
	}
	return s.resolveExisting(full)
}

func (s LocalStorage) resolveExisting(full string) (string, error) {
	base, err := filepath.Abs(s.Dir)
	if err != nil {
		return "", err
	}
	if realBase, err := filepath.EvalSymlinks(base); err == nil {
		base = realBase
	}
	real, err := filepath.EvalSymlinks(full)
	if err != nil {
		return "", err
	}
	if real != base && !strings.HasPrefix(real, base+string(os.PathSeparator)) {
		return "", shared.ErrValidation
	}
	return real, nil
}
