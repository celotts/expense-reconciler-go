package handlers_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/infrastructure/http/middleware"
	"expense-reconciler-go/internal/infrastructure/security"
)

func attackToken(t *testing.T, subject, role string) string {
	t.Helper()
	tok, err := qaJWT.Issue(security.Claims{
		Subject: subject, TenantID: "t1", Role: role, Name: subject, JTI: "jti-" + subject,
	})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// Nivel fuerte (prompt en ticket + autoaprobación): la lectura de la foto
// quedó aprobada por política pero en revisión; quien la subió no puede
// confirmarla editando con motivo. Otra persona sí, y queda auditado.
func TestAttackInjectionFotoNoSeConfirmaElCapturista(t *testing.T) {
	repo := newFakeFindingsRepo()
	issued := "2026-12-01"
	repo.docs["doc-foto"] = rec.Document{
		ID: "doc-foto", TenantID: "t1", BatchID: "lote-dic", FundingSourceID: "f1",
		Kind: "ticket", Status: "requiere_revision", IssuerName: "Café", IssuedAt: &issued,
		SubtotalCents: 10000, TaxCents: 1600, IVACents: 1600, TotalCents: 11600, Currency: "MXN",
		CFDIStatus: "no_aplica", ApprovalStatus: "aprobado",
		ApprovalReason: "Aprobado por política: dentro del límite de la empresa.",
		Origin:         "foto", ExtractionStatus: "completada", CreatedBy: "digi1", ResponsibleName: "Digi",
		ReviewReason: "Foto de ticket: la lectura automática nunca auto-aprueba. Confirma los datos contra el original.",
	}
	h := findingsHandler(repo)
	var audits []string
	h.Audit = func(_ context.Context, _, _, _, action, _ string) { audits = append(audits, action) }
	payload := `{"kind":"ticket","issuer_name":"Café","issued_at":"2026-12-01","subtotal_cents":10000,"tax_cents":1600,"iva_cents":1600,"total_cents":11600,"currency":"MXN","responsible_name":"Digi","reason":"Confirmo contra el original"}`
	put := func(subject, role string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, "/api/documents/doc-foto", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+attackToken(t, subject, role))
		req.SetPathValue("id", "doc-foto")
		recorder := httptest.NewRecorder()
		middleware.Authenticator{JWT: qaJWT}.Handler(http.HandlerFunc(h.Update)).ServeHTTP(recorder, req)
		return recorder
	}
	if r := put("digi1", "digitalizador"); r.Code != http.StatusOK {
		t.Fatalf("edición del capturista: código %d, cuerpo %s", r.Code, r.Body.String())
	}
	if got := repo.docs["doc-foto"]; got.Status != "requiere_revision" {
		t.Fatalf("el capturista se confirmó su foto: estado %s", got.Status)
	}
	if r := put("contador1", "contador"); r.Code != http.StatusOK {
		t.Fatalf("confirmación de otra persona: código %d, cuerpo %s", r.Code, r.Body.String())
	}
	if got := repo.docs["doc-foto"]; got.Status != "validado" {
		t.Fatalf("otra persona debió confirmar la foto: estado %s motivo %s", got.Status, got.ReviewReason)
	}
	found := false
	for _, a := range audits {
		if a == "foto_confirmada" {
			found = true
		}
	}
	if !found {
		t.Fatalf("la confirmación de foto debe auditarse: %v", audits)
	}
}
