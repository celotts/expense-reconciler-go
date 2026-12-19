package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
)

// enrichDocuments calcula los hallazgos en el backend para cada documento
// antes de responder: findings estructurados (EvaluateFindings) y el folio
// y periodo de su lote. El front solo los pinta; nunca decide si algo es
// extemporáneo o duplicado.
//
// Duplicado: duplicate_of se resuelve a su lote (mismo tenant; el repo ya
// filtra por tenant) para llenar duplicate_batch_folio/duplicate_period en
// el hallazgo. Si el original no se puede resolver dentro del tenant, la
// referencia se limpia: un original de otra empresa no debe verse.
func enrichDocuments(ctx context.Context, repo rec.Repository, tenantID string, docs []rec.Document) []rec.Document {
	if docs == nil {
		docs = []rec.Document{}
	}
	if repo == nil {
		for i := range docs {
			if docs[i].Findings == nil {
				docs[i].Findings = []rec.Finding{}
			}
		}
		return docs
	}
	// Solo se consultan los lotes que traen los documentos (normalmente
	// uno), con caché por lote: antes se precargaban TODOS los lotes de
	// la empresa, con sus subconsultas de totales, en cada lista.
	batches := map[string]*rec.Batch{}
	batchOf := func(batchID string) *rec.Batch {
		if batchID == "" {
			return nil
		}
		if b, ok := batches[batchID]; ok {
			return b
		}
		b, err := repo.GetBatch(ctx, tenantID, batchID)
		if err != nil || b == nil {
			batches[batchID] = nil
			return nil
		}
		batches[batchID] = b
		return b
	}
	// Última solicitud "no es duplicado" de cada comprobante, en una
	// consulta: el front muestra pendiente/rechazada/aprobada sin repetir
	// el badge Duplicado. Si el repo no la soporta, se omite.
	if repo2, ok := repo.(interface {
		LatestDuplicateReviews(ctx context.Context, tenantID string, documentIDs []string) (map[string]*rec.DuplicateReview, error)
	}); ok {
		ids := make([]string, 0, len(docs))
		for i := range docs {
			ids = append(ids, docs[i].ID)
		}
		if reviews, err := repo2.LatestDuplicateReviews(ctx, tenantID, ids); err == nil {
			for i := range docs {
				docs[i].DuplicateReview = reviews[docs[i].ID]
			}
		}
	}
	originals := map[string]*rec.Document{}
	now := time.Now()
	for i := range docs {
		d := &docs[i]
		batch := batchOf(d.BatchID)
		if batch != nil {
			d.BatchFolio = batch.Folio
			d.BatchPeriodYear = batch.PeriodYear
			d.BatchPeriodMonth = batch.PeriodMonth
		}
		d.Findings = rec.EvaluateFindings(*d, batch, now)
		if d.Findings == nil {
			d.Findings = []rec.Finding{}
		}
		if d.DuplicateOf == nil || *d.DuplicateOf == "" {
			continue
		}
		original, cached := originals[*d.DuplicateOf]
		if !cached {
			var err error
			original, err = repo.GetDocument(ctx, tenantID, *d.DuplicateOf)
			if err != nil {
				original = nil
			}
			originals[*d.DuplicateOf] = original
		}
		if original == nil {
			// No resoluble en este tenant: no se expone la referencia.
			d.DuplicateOf = nil
			for j := range d.Findings {
				d.Findings[j].DuplicateOf = ""
				d.Findings[j].DuplicateBatchFolio = ""
				d.Findings[j].DuplicatePeriod = ""
			}
			continue
		}
		origBatch := batchOf(original.BatchID)
		for j := range d.Findings {
			if d.Findings[j].Code != "DUPLICADO" && d.Findings[j].DuplicateOf == "" {
				continue
			}
			d.Findings[j].DuplicateOf = original.ID
			if origBatch != nil {
				d.Findings[j].DuplicateBatchFolio = origBatch.Folio
				d.Findings[j].DuplicatePeriod = periodString(origBatch.PeriodYear, origBatch.PeriodMonth)
			}
		}
	}
	return docs
}

func enrichDocument(ctx context.Context, repo rec.Repository, tenantID string, d *rec.Document) *rec.Document {
	if d == nil {
		return d
	}
	out := enrichDocuments(ctx, repo, tenantID, []rec.Document{*d})
	return &out[0]
}

func periodString(year, month int) string {
	if year <= 0 || month < 1 || month > 12 {
		return ""
	}
	return fmt.Sprintf("%04d-%02d", year, month)
}

// duplicateHashFinding resuelve, en el handler, el duplicado por contenido
// (SHA-256) que uploadOne reporta solo como error de texto: el handler sí
// recibe los bytes, así que calcula el hash y busca el original en el mismo
// tenant para devolver la referencia estructurada sin tocar ingestion.
// Devuelve nil si el error no es de duplicado por hash o no hay original.
func duplicateHashFinding(ctx context.Context, repo rec.Repository, tenantID, batchID string, data []byte, uploadErr error) *rec.Finding {
	if repo == nil || uploadErr == nil || len(data) == 0 {
		return nil
	}
	msg := uploadErr.Error()
	if !strings.Contains(msg, "ya se había subido") && !strings.Contains(msg, "mismo contenido") {
		return nil
	}
	sum := sha256.Sum256(data)
	original, err := repo.FindBySHA256(ctx, tenantID, hex.EncodeToString(sum[:]))
	if err != nil || original == nil {
		return nil
	}
	// Documento sintético: la copia rechazada, marcada duplicada del
	// original y apuntando al lote destino, para que EvaluateFindings
	// produzca el hallazgo con los periodos correctos.
	synthetic := *original
	synthetic.BatchID = batchID
	synthetic.Status = "duplicado"
	originalID := original.ID
	synthetic.DuplicateOf = &originalID
	var targetBatch *rec.Batch
	if b, err := repo.GetBatch(ctx, tenantID, batchID); err == nil {
		targetBatch = b
	}
	var finding *rec.Finding
	for _, f := range rec.EvaluateFindings(synthetic, targetBatch, time.Now()) {
		if f.Code == "DUPLICADO" {
			found := f
			finding = &found
			break
		}
	}
	if finding == nil {
		finding = &rec.Finding{
			Code:     "DUPLICADO",
			Severity: "error",
			Message:  "Este archivo ya se había subido antes (mismo contenido); no se guardó otra copia.",
			Action:   "Revisa el comprobante original; no lo vuelvas a subir.",
		}
	}
	finding.DuplicateOf = original.ID
	if origBatch, err := repo.GetBatch(ctx, tenantID, original.BatchID); err == nil && origBatch != nil {
		finding.DuplicateBatchFolio = origBatch.Folio
		finding.DuplicatePeriod = periodString(origBatch.PeriodYear, origBatch.PeriodMonth)
	}
	if finding.DocumentPeriod == "" {
		finding.DocumentPeriod = periodString(original.AccountingPeriodYear, original.AccountingPeriodMonth)
		if finding.DocumentPeriod == "" && original.IssuedAt != nil && len(*original.IssuedAt) >= 7 {
			finding.DocumentPeriod = (*original.IssuedAt)[:7]
		}
	}
	if finding.ProcessingPeriod == "" && targetBatch != nil {
		finding.ProcessingPeriod = periodString(targetBatch.PeriodYear, targetBatch.PeriodMonth)
	}
	return finding
}

// ensureBatchOpenForDocument: un lote cerrado es periodo cerrado; la
// aprobación tampoco cambia nada dentro de él. La subida y la edición ya
// lo rechazan en el servicio; esto cubre la aprobación en el handler.
func ensureBatchOpenForDocument(ctx context.Context, repo rec.Repository, tenantID, documentID string) error {
	if repo == nil {
		return nil
	}
	d, err := repo.GetDocument(ctx, tenantID, documentID)
	if err != nil {
		return err
	}
	b, err := repo.GetBatch(ctx, tenantID, d.BatchID)
	if err != nil {
		return err
	}
	if b != nil && b.Status == "cerrado" {
		return shared.Conflict("ese lote está cerrado; reábrelo con un motivo o usa un lote complementario")
	}
	return nil
}
