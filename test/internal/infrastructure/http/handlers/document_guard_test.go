package handlers_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	rec "expense-reconciler-go/internal/domain/reconciliation"
)

// El cliente no impone lo que decide el servidor: mandar deducible,
// estado CFDI, IVA acreditable o complemento es campo no permitido.
func TestClienteNoImponeDeducibleCFDIComplemento(t *testing.T) {
	repo := newFakeFindingsRepo()
	h := findingsHandler(repo)
	for _, payload := range []string{
		`{"batch_id":"lote-dic","kind":"manual","total_cents":11600,"deductible":true}`,
		`{"batch_id":"lote-dic","kind":"manual","total_cents":11600,"cfdi_status":"vigente"}`,
		`{"batch_id":"lote-dic","kind":"manual","total_cents":11600,"creditable_iva_cents":1600}`,
		`{"batch_id":"lote-dic","kind":"manual","total_cents":11600,"has_payment_complement":true}`,
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/documents/manual", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		h.Manual(recorder, req)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("payload %s: código %d, cuerpo %s", payload, recorder.Code, recorder.Body.String())
		}
	}
}

// Edición material: sin motivo se rechaza; con motivo reabre la
// aprobación y conserva SAT, spot-check y custodia del original.
func TestEdicionMaterialReabreAprobacionYConservaCustodia(t *testing.T) {
	repo := newFakeFindingsRepo()
	issued := "2026-12-01"
	satAt := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	spotAt := time.Date(2026, 12, 2, 11, 0, 0, 0, time.UTC)
	deducible := true
	repo.docs["doc-1"] = rec.Document{
		ID: "doc-1", TenantID: "t1", BatchID: "lote-dic", FundingSourceID: "f1",
		Kind: "ticket", Status: "validado", IssuerName: "Café", IssuedAt: &issued,
		SubtotalCents: 10000, TaxCents: 1600, TotalCents: 11600, Currency: "MXN",
		CFDIStatus: "no_aplica", Deductible: &deducible, CreditableIVACents: 1600,
		ApprovalStatus: "aprobado", ApproverID: "admin1", ApproverName: "Admin",
		SATCheckedAt: &satAt, SATMessage: "vigente",
		Origin: "foto", SHA256: "abc123", FileName: "ticket.jpg", HasOriginal: true,
		ExtractionStatus: "completada", SpotCheckRequired: true,
		SpotCheckedBy: "admin1", SpotCheckedByName: "Admin", SpotCheckedAt: &spotAt,
		SpotCheckVerdict: "correcto", CreatedBy: "digi1", ResponsibleName: "Digi",
	}
	h := findingsHandler(repo)
	edit := func(payload string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, "/api/documents/doc-1", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.SetPathValue("id", "doc-1")
		recorder := httptest.NewRecorder()
		h.Update(recorder, req)
		return recorder
	}
	sinMotivo := edit(`{"kind":"ticket","issuer_name":"Café","issued_at":"2026-12-01","subtotal_cents":20000,"tax_cents":3200,"total_cents":23200,"currency":"MXN","responsible_name":"Digi"}`)
	if sinMotivo.Code != http.StatusUnprocessableEntity {
		t.Fatalf("edición material sin motivo: código %d, cuerpo %s", sinMotivo.Code, sinMotivo.Body.String())
	}
	conMotivo := edit(`{"kind":"ticket","issuer_name":"Café","issued_at":"2026-12-01","subtotal_cents":20000,"tax_cents":3200,"total_cents":23200,"currency":"MXN","responsible_name":"Digi","reason":"El total impreso es 232.00; se capturó la mitad"}`)
	if conMotivo.Code != http.StatusOK {
		t.Fatalf("edición material con motivo: código %d, cuerpo %s", conMotivo.Code, conMotivo.Body.String())
	}
	got := repo.docs["doc-1"]
	if got.ApprovalStatus != "pendiente" || !got.RequiresApproval || got.ApproverID != "" {
		t.Fatalf("la aprobación debió reabrirse: %+v", got)
	}
	if got.SHA256 != "abc123" || got.Origin != "foto" || got.SpotCheckVerdict != "correcto" || got.SATCheckedAt == nil {
		t.Fatalf("custodia/SAT/spot-check no se conservan: %+v", got)
	}
	// Deducible/IVA se derivan de nuevo en el servidor: ticket sin CFDI
	// no deducible, todo el impuesto no acreditable.
	if got.Deductible == nil || *got.Deductible || got.NonCreditableIVACents != 3200 || got.CreditableIVACents != 0 {
		t.Fatalf("deducible/IVA no recalculados: %+v", got)
	}
}

// Aprobar revalida: cancelado no se aprueba, ya decidido no se decide
// dos veces y la foto expected_* detecta cambios mientras se decide.
func TestAprobarRevalidaCanceladoYaDecididoYExpected(t *testing.T) {
	repo := newFakeFindingsRepo()
	issued := "2026-12-01"
	base := rec.Document{
		TenantID: "t1", BatchID: "lote-dic", FundingSourceID: "f1", Kind: "cfdi",
		Status: "validado", IssuedAt: &issued, SubtotalCents: 10000, TaxCents: 1600,
		TotalCents: 11600, Currency: "MXN", ApprovalStatus: "pendiente",
		RequiresApproval: true, CreatedBy: "digi1",
	}
	cancelado := base
	cancelado.ID, cancelado.CFDIStatus = "doc-cancelado", "cancelado"
	repo.docs[cancelado.ID] = cancelado
	decidido := base
	decidido.ID, decidido.ApprovalStatus, decidido.ApproverID, decidido.ApproverName = "doc-decidido", "aprobado", "admin1", "Admin"
	repo.docs[decidido.ID] = decidido
	pendiente := base
	pendiente.ID = "doc-pendiente"
	repo.docs[pendiente.ID] = pendiente
	h := findingsHandler(repo)
	approve := func(id, payload string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/documents/"+id+"/approval", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.SetPathValue("id", id)
		recorder := httptest.NewRecorder()
		h.Approval(recorder, req)
		return recorder
	}
	if r := approve("doc-cancelado", `{"decision":"aprobado","reason":"revisado"}`); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("cancelado no se aprueba: código %d, cuerpo %s", r.Code, r.Body.String())
	}
	if r := approve("doc-decidido", `{"decision":"rechazado","reason":"mejor no"}`); r.Code != http.StatusConflict {
		t.Fatalf("ya decidido no se decide dos veces: código %d, cuerpo %s", r.Code, r.Body.String())
	}
	if r := approve("doc-pendiente", `{"decision":"aprobado","reason":"revisado","expected_total_cents":9999,"expected_approval_status":"pendiente"}`); r.Code != http.StatusConflict {
		t.Fatalf("expected_total distinto debe ser 409: código %d, cuerpo %s", r.Code, r.Body.String())
	}
}
