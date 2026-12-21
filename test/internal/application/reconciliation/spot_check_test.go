package reconciliation_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	appreconciliation "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
)

// La revisión de muestra (spot-check) NO es aprobación: "correcto" solo
// firma la lectura y no cambia estado ni aprobación. Por decisión de
// Carlos, solo el administrador la firma y nunca sobre su propia captura.
func spotDoc() *rec.Document {
	d := manualDoc("2026-12-10")
	d.Status = "requiere_revision"
	d.ApprovalStatus = "pendiente"
	d.RequiresApproval = true
	d.SpotCheckRequired = true
	return d
}

func TestSpotCheckCorrectoNoAprueba(t *testing.T) {
	repo := &findingsRepo{batch: decBatch("abierto"), doc: spotDoc()}
	svc := appreconciliation.IngestionService{Repo: repo}
	admin := appreconciliation.Actor{ID: "u2", Name: "Admin", TenantID: "t1", Role: "admin"}
	got, err := svc.SpotCheck(context.Background(), admin, "d1", "correcto")
	if err != nil {
		t.Fatal(err)
	}
	if got.SpotCheckVerdict != "correcto" || got.Status != "requiere_revision" || got.ApprovalStatus != "pendiente" {
		t.Fatalf("correcto firma muestra sin aprobar el gasto: %+v", got)
	}
	// El veredicto firmado no se sobrescribe.
	if _, err := svc.SpotCheck(context.Background(), admin, "d1", "incorrecto"); err == nil || !strings.Contains(err.Error(), "no se sobrescribe") {
		t.Fatalf("sobrescribir veredicto debe fallar: %v", err)
	}
}

func TestSpotCheckIncorrectoMandaARevision(t *testing.T) {
	d := spotDoc()
	d.Status, d.ApprovalStatus, d.RequiresApproval = "validado", "", false
	repo := &findingsRepo{batch: decBatch("abierto"), doc: d}
	svc := appreconciliation.IngestionService{Repo: repo}
	admin := appreconciliation.Actor{ID: "u2", Name: "Admin", TenantID: "t1", Role: "admin"}
	got, err := svc.SpotCheck(context.Background(), admin, "d1", "incorrecto")
	if err != nil || got.Status != "requiere_revision" || got.ReviewReason == "" {
		t.Fatalf("incorrecto manda a revisión con motivo: %+v err=%v", got, err)
	}
}

func TestSpotCheckBloqueos(t *testing.T) {
	repo := &findingsRepo{batch: decBatch("abierto"), doc: spotDoc()}
	svc := appreconciliation.IngestionService{Repo: repo}
	propio := appreconciliation.Actor{ID: "u1", Name: "Capturista", TenantID: "t1", Role: "admin"}
	if _, err := svc.SpotCheck(context.Background(), propio, "d1", "correcto"); err == nil || !strings.Contains(err.Error(), "propia captura") {
		t.Fatalf("nadie revisa lo suyo, ni admin: %v", err)
	}
	for _, role := range []string{"contador", "aprobador", "digitalizador", "lectura"} {
		actor := appreconciliation.Actor{ID: "u2", Name: role, TenantID: "t1", Role: role}
		if _, err := svc.SpotCheck(context.Background(), actor, "d1", "correcto"); !errors.Is(err, shared.ErrForbidden) {
			t.Fatalf("%s no firma muestra y debe ser prohibido (403): %v", role, err)
		}
	}
	fuera := spotDoc()
	fuera.SpotCheckRequired = false
	repo.doc = fuera
	admin := appreconciliation.Actor{ID: "u2", Name: "Admin", TenantID: "t1", Role: "admin"}
	if _, err := svc.SpotCheck(context.Background(), admin, "d1", "correcto"); err == nil || !strings.Contains(err.Error(), "no está en la muestra") {
		t.Fatalf("fuera de muestra debe fallar: %v", err)
	}
}
