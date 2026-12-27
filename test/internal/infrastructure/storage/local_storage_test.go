package storage_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"expense-reconciler-go/internal/infrastructure/storage"
)

func TestP0StorageTraversalYSymlink(t *testing.T) {
	base := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secreto.txt")
	if err := os.WriteFile(secret, []byte("fuera"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := storage.LocalStorage{Dir: base}
	ctx := context.Background()
	// Save con id-ruta no escribe fuera de la custodia.
	if _, err := s.Save(ctx, "../fuera", "lote1", "doc1", "ticket.pdf", []byte("x")); err == nil {
		t.Fatal("Save con tenant ../ debe rechazarse")
	}
	// Read con ../ no sale.
	if _, err := s.Read(ctx, "../secreto.txt"); err == nil {
		t.Fatal("Read con ../ debe rechazarse")
	}
	// Symlink dentro de la custodia apuntando fuera no se lee.
	if err := os.Symlink(secret, filepath.Join(base, "enlace.txt")); err != nil {
		t.Skipf("sin symlinks en este sistema: %v", err)
	}
	if _, err := s.Read(ctx, "enlace.txt"); err == nil {
		t.Fatal("Read a través de symlink externo debe rechazarse")
	}
	// Flujo legítimo sigue igual: guardar y leer el original intacto.
	rel, err := s.Save(ctx, "tenant1", "lote1", "doc1", "ticket.pdf", []byte("original"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Read(ctx, rel)
	if err != nil || string(got) != "original" {
		t.Fatalf("original legítimo no vuelve intacto: %q %v", got, err)
	}
}

func TestStagedDeleteRestoresOrFinalizesOriginal(t *testing.T) {
	s := storage.LocalStorage{Dir: t.TempDir()}
	ctx := context.Background()
	path, err := s.Save(ctx, "tenant1", "lote1", "doc1", "ticket.pdf", []byte("original"))
	if err != nil {
		t.Fatal(err)
	}

	staged, exists, err := s.StageDelete(ctx, path)
	if err != nil || !exists {
		t.Fatalf("StageDelete() = exists %v, error %v", exists, err)
	}
	if _, err := s.Read(ctx, path); err == nil {
		t.Fatal("el archivo debe quedar apartado durante la transacción")
	}
	if err := s.Restore(staged); err != nil {
		t.Fatal(err)
	}
	got, err := s.Read(ctx, path)
	if err != nil || string(got) != "original" {
		t.Fatalf("el archivo restaurado no conserva el original: %q, %v", got, err)
	}

	staged, exists, err = s.StageDelete(ctx, path)
	if err != nil || !exists {
		t.Fatalf("segundo StageDelete() = exists %v, error %v", exists, err)
	}
	if err := staged.Finalize(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Read(ctx, path); err == nil {
		t.Fatal("Finalize() debe eliminar el original")
	}
}
