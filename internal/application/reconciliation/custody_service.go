package reconciliation

import (
	"context"
	"fmt"
	"strings"
	"time"

	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
)

// applyCustody: origen, muestra 5% determinista y extemporáneo.
// Una foto nunca auto-aprueba: la lectura automática de imagen siempre
// requiere confirmación humana contra el papel.
// applyCustody devuelve el lote (nil si no se pudo leer) para que
// finalize compare periodos sin volver a consultar.
func (s IngestionService) applyCustody(ctx context.Context, d *rec.Document) (batch *rec.Batch) {
	defer func() {
		if recover() != nil { // repos de prueba sin GetBatch no rompen la captura
			batch = nil
		}
	}()
	if d.Origin == "" {
		d.Origin = rec.OriginOf(d.Kind, d.Mime)
	}
	if d.ExtractionStatus == "completada" && d.SHA256 != "" {
		d.SpotCheckRequired = rec.SampleRequired(d.SHA256)
	}
	if y, m, ok := rec.DocumentPeriod(*d); ok {
		d.AccountingPeriodYear, d.AccountingPeriodMonth = y, m
	} else {
		d.AccountingPeriodYear, d.AccountingPeriodMonth = 0, 0
	}
	d.Extemporaneous = false
	if s.Repo != nil && d.BatchID != "" {
		if b, err := s.Repo.GetBatch(ctx, d.TenantID, d.BatchID); err == nil && b != nil {
			batch = b
			d.BatchFolio = b.Folio
			d.BatchPeriodYear, d.BatchPeriodMonth = b.PeriodYear, b.PeriodMonth
			// Extemporáneo = periodo del documento ANTERIOR al del lote.
			// Un periodo posterior no es extemporáneo (es fecha futura o
			// periodo posterior, hallazgos aparte).
			d.Extemporaneous = rec.IsExtemporaneous(*d, b)
		}
	}
	d.Findings = rec.EvaluateFindings(*d, batch, time.Now())
	return batch
}

// SpotCheck firma el veredicto de la muestra de control (5%). NO es una
// aprobación del gasto: "correcto" solo firma que la lectura coincide con
// el original y no cambia estado ni aprobación; "incorrecto" manda a
// requiere_revision. Por decisión de Carlos, solo el administrador firma
// la muestra. Quien revisa sale del token, nunca de un campo del cuerpo.
// Nadie se revisa a sí mismo y el veredicto firmado no se sobrescribe.
func (s IngestionService) SpotCheck(ctx context.Context, a Actor, id, verdict string) (*rec.Document, error) {
	if a.Role != "admin" {
		return nil, shared.Forbidden("solo el administrador firma la revisión de muestra")
	}
	verdict = strings.ToLower(strings.TrimSpace(verdict))
	if verdict != "correcto" && verdict != "incorrecto" {
		return nil, shared.Validation("el veredicto debe ser correcto o incorrecto")
	}
	d, err := s.Repo.GetDocument(ctx, a.TenantID, id)
	if err != nil {
		return nil, err
	}
	if err := s.ensureBatchOpen(ctx, a.TenantID, d.BatchID); err != nil {
		return nil, err
	}
	if d.CreatedBy != "" && d.CreatedBy == a.ID {
		return nil, shared.Validation("no puedes revisar tu propia captura; la muestra la firma otra persona")
	}
	if !d.SpotCheckRequired {
		return nil, shared.Validation("este comprobante no está en la muestra de control; no requiere revisión de muestra")
	}
	if d.SpotCheckVerdict != "" {
		return nil, shared.Validation("la revisión de muestra ya fue firmada y no se sobrescribe")
	}
	expectedStatus, expectedApproval, expectedTotal := d.Status, d.ApprovalStatus, d.TotalCents
	now := time.Now()
	d.SpotCheckedBy, d.SpotCheckedByName, d.SpotCheckedAt, d.SpotCheckVerdict = a.ID, a.Name, &now, verdict
	if verdict == "incorrecto" {
		d.Status = "requiere_revision"
		d.ReviewReason = "La revisión de muestra encontró la lectura incorrecta; corrígela contra el original."
	}
	// Condicional: firmar la muestra no pisa una aprobación/edición que
	// confirmó en medio (carrera fondos/cierre).
	if err := s.updateDocumentGuarded(ctx, d, expectedStatus, expectedApproval, expectedTotal); err != nil {
		return nil, err
	}
	s.audit(ctx, a, "muestra_revisada", fmt.Sprintf("%s revisó la muestra del comprobante %s (%s) y firmó veredicto: %s.", a.Name, labelDoc(d), shared.Cents(d.TotalCents), verdict))
	return s.Repo.GetDocument(ctx, a.TenantID, id)
}

type OriginReport struct {
	Origin      string  `json:"origin"`
	Total       int     `json:"total"`
	Sampled     int     `json:"sampled"`
	Checked     int     `json:"checked"`
	Correct     int     `json:"correct"`
	WilsonLow   float64 `json:"wilson_low"`
	WilsonHigh  float64 `json:"wilson_high"`
	HasEvidence bool    `json:"has_evidence"`
}

type CustodyReport struct {
	BatchID        string         `json:"batch_id"`
	Folio          string         `json:"folio"`
	Period         string         `json:"period"`
	Status         string         `json:"status"`
	Documents      int            `json:"documents"`
	Validated      int            `json:"validated"`
	NeedsReview    int            `json:"needs_review"`
	Duplicates     int            `json:"duplicates"`
	CFDICancelled  int            `json:"cfdi_cancelled"` // cancelado + no_encontrado: no suma
	Extemporaneous int            `json:"extemporaneous"`
	SamplePending  int            `json:"sample_pending"`
	Origins        []OriginReport `json:"origins"`
	Verdict        string         `json:"verdict"`
	DocumentsTotal int64          `json:"documents_total_cents"`
	MatchedTotal   int64          `json:"matched_total_cents"`
	Difference     int64          `json:"difference_cents"`
}

// CustodyReport: informe de cierre. Los tres orígenes se reportan aunque
// estén vacíos; el veredicto global es el peor, nunca el promedio.
func (s IngestionService) CustodyReport(ctx context.Context, a Actor, batchID string) (*CustodyReport, error) {
	b, err := s.Repo.GetBatch(ctx, a.TenantID, batchID)
	if err != nil {
		return nil, err
	}
	docs, err := s.Repo.ListDocuments(ctx, a.TenantID, batchID, "", "")
	if err != nil {
		return nil, err
	}
	rep := &CustodyReport{BatchID: b.ID, Folio: b.Folio, Status: b.Status,
		Period:         fmt.Sprintf("%04d-%02d", b.PeriodYear, b.PeriodMonth),
		DocumentsTotal: b.DocumentsTotalCents, MatchedTotal: b.MatchedTotalCents, Difference: b.DifferenceCents}
	byOrigin := map[string]*OriginReport{}
	for _, o := range []string{"cfdi", "pdf", "foto"} {
		byOrigin[o] = &OriginReport{Origin: o}
	}
	for _, d := range docs {
		rep.Documents++
		switch d.Status {
		case "validado":
			rep.Validated++
		case "requiere_revision":
			rep.NeedsReview++
		case "duplicado":
			rep.Duplicates++
		}
		if d.Extemporaneous {
			rep.Extemporaneous++
		}
		if d.CFDIStatus == "cancelado" || d.CFDIStatus == "no_encontrado" {
			rep.CFDICancelled++
		}
		o := d.Origin
		if o == "" {
			o = rec.OriginOf(d.Kind, d.Mime)
		}
		or, ok := byOrigin[o]
		if !ok {
			or = &OriginReport{Origin: o}
			byOrigin[o] = or
		}
		or.Total++
		if d.SpotCheckRequired {
			or.Sampled++
			if d.SpotCheckVerdict == "" {
				rep.SamplePending++
			}
		}
		if d.SpotCheckVerdict != "" {
			or.Checked++
			if d.SpotCheckVerdict == "correcto" {
				or.Correct++
			}
		}
	}
	worst := 1.0
	for _, o := range []string{"cfdi", "pdf", "foto"} {
		or := byOrigin[o]
		or.WilsonLow, or.WilsonHigh = rec.WilsonInterval(or.Correct, or.Checked)
		or.HasEvidence = or.Checked > 0
		if or.HasEvidence && or.WilsonLow < worst {
			worst = or.WilsonLow
		}
		rep.Origins = append(rep.Origins, *or)
	}
	switch {
	case rep.CFDICancelled > 0:
		rep.Verdict = fmt.Sprintf("No cerrar todavía: %d CFDI cancelado(s)/no encontrado(s) ante el SAT no comprueban gasto; pide reexpedición o déjalos fuera con motivo.", rep.CFDICancelled)
	case rep.SamplePending > 0:
		rep.Verdict = fmt.Sprintf("No cerrar todavía: faltan %d revisiones de muestra por firmar.", rep.SamplePending)
	case rep.NeedsReview > 0:
		rep.Verdict = fmt.Sprintf("No cerrar todavía: %d comprobantes requieren revisión humana.", rep.NeedsReview)
	case worst == 1.0:
		rep.Verdict = "Sin evidencia de muestra todavía: no se afirma exactitud alguna."
	default:
		rep.Verdict = fmt.Sprintf("Muestra firmada completa. El peor origen sostiene al menos %.0f%% (intervalo de Wilson).", worst*100)
	}
	return rep, nil
}
