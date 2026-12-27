package reconciliation

import (
	"context"
	"fmt"
	"sort"
	"strings"

	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
)

type MatchingService struct {
	Repo  rec.Repository
	Audit AuditFunc
}

func (s MatchingService) audit(ctx context.Context, a Actor, action, summary string) {
	if s.Audit != nil {
		s.Audit(ctx, a.TenantID, a.ID, a.Name, action, summary)
	}
}

func (s MatchingService) Suggestions(ctx context.Context, tenantID, batchID string, toleranceCents int64, toleranceDays int) ([]rec.Suggestion, error) {
	batch, err := s.Repo.GetBatch(ctx, tenantID, batchID)
	if err != nil {
		return nil, err
	}
	docs, err := s.Repo.UnmatchedDocuments(ctx, tenantID, batchID)
	if err != nil {
		return nil, err
	}
	txns, err := s.Repo.UnmatchedTransactions(ctx, tenantID, batchID)
	if err != nil {
		return nil, err
	}
	out := []rec.Suggestion{}
	for _, d := range docs {
		if !matchable(d) || !fundingMatchable(d, batch) || !s.currencyMatchable(ctx, tenantID, d) {
			continue
		}
		for _, t := range txns {
			// Un gasto se concilia contra un cargo (negativo), nunca contra
			// un abono/depósito del mismo monto.
			if t.AmountCents >= 0 || t.Status == "ignorado" {
				continue
			}
			// a transaction partially matched can still take more documents
			remaining := t.AmountCents
			if remaining < 0 {
				remaining = -remaining
			}
			remaining -= t.MatchedCents
			if remaining <= 0 {
				continue
			}
			probe := t
			probe.AmountCents = -remaining
			score, exp, ok := rec.ScoreMatch(d, probe, toleranceCents, toleranceDays)
			if !ok {
				continue
			}
			out = append(out, rec.Suggestion{
				DocumentID: d.ID, BankTransactionID: t.ID, Score: score, Explanation: exp,
				DocumentTotalCents: d.TotalCents, BankAmountCents: t.AmountCents,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out, nil
}

func (s MatchingService) ensureOpen(ctx context.Context, tenantID, batchID string) error {
	b, err := s.Repo.GetBatch(ctx, tenantID, batchID)
	if err != nil {
		return err
	}
	if b.Status == "cerrado" {
		return shared.Conflict("ese lote está cerrado; reábrelo con un motivo para cambiar la conciliación")
	}
	return ensureAccountingPeriodOpen(ctx, s.Repo, tenantID, b.PeriodYear, b.PeriodMonth)
}

// matchable: solo se concilia un gasto validado y aprobado (o aprobado
// por política), no cancelado ni duplicado. Duplicado, requiere_revision,
// pendiente, aprobación pendiente/rechazada y CFDI cancelado quedan fuera
// hasta resolverlos; el extemporáneo pendiente tampoco, hasta que el
// administrador lo apruebe con motivo.
func matchable(d rec.Document) bool {
	if d.Status != "validado" {
		return false
	}
	if d.DuplicateOf != nil && *d.DuplicateOf != "" {
		return false
	}
	if d.CFDIStatus == "cancelado" || d.TotalCents <= 0 {
		return false
	}
	if d.ApprovalStatus == "pendiente" || d.ApprovalStatus == "rechazado" {
		return false
	}
	return true
}

func matchBlockReason(d *rec.Document) string {
	switch {
	case d.Status == "duplicado" || (d.DuplicateOf != nil && *d.DuplicateOf != ""):
		return "ese comprobante es duplicado y no se concilia; concilia el original"
	case d.CFDIStatus == "cancelado":
		return "ese CFDI está cancelado ante el SAT y no se concilia como gasto"
	case d.Extemporaneous && d.ApprovalStatus == "pendiente":
		return "ese comprobante es extemporáneo y tiene la aprobación pendiente; lo aprueba el administrador con un motivo antes de conciliarlo"
	case d.ApprovalStatus == "pendiente":
		return "ese comprobante tiene la aprobación pendiente del administrador; no se concilia hasta que lo apruebe"
	case d.ApprovalStatus == "rechazado":
		return "ese comprobante fue rechazado y no se concilia"
	case d.Status == "requiere_revision":
		return "ese comprobante requiere revisión y no se concilia hasta corregirlo o aprobarlo: " + d.ReviewReason
	case d.Status == "conciliado":
		return "ese comprobante ya está conciliado"
	case d.Status != "validado":
		return "ese comprobante aún no está validado y no se concilia"
	case d.TotalCents <= 0:
		return "ese comprobante no tiene total capturado y no se concilia"
	}
	return ""
}

// currencyMatchable: la moneda del comprobante debe ser la de su origen
// (la cuenta/tarjeta del movimiento). El movimiento bancario no trae
// moneda propia en el modelo; manda la fuente. Sin fuente o sin moneda
// capturada no se inventa un bloqueo.
func (s MatchingService) currencyMatchable(ctx context.Context, tenantID string, d rec.Document) bool {
	return s.currencyBlockReason(ctx, tenantID, &d) == ""
}

func (s MatchingService) currencyBlockReason(ctx context.Context, tenantID string, d *rec.Document) string {
	if d.FundingSourceID == "" || strings.TrimSpace(d.Currency) == "" {
		return ""
	}
	src, err := s.Repo.GetFunding(ctx, tenantID, d.FundingSourceID)
	if err != nil || src == nil || strings.TrimSpace(src.Currency) == "" {
		return ""
	}
	if !strings.EqualFold(strings.TrimSpace(d.Currency), strings.TrimSpace(src.Currency)) {
		return fmt.Sprintf("la moneda del comprobante (%s) no coincide con la de la cuenta «%s» (%s); no se concilia ni se convierte en silencio", d.Currency, src.Name, src.Currency)
	}
	return ""
}

// fundingMatchable: solo se concilia contra movimiento el gasto cuyo
// origen es esa misma fuente banco/tarjeta del lote. Caja, efectivo y
// anticipo se controlan por saldo, no contra el estado bancario.
func fundingMatchable(d rec.Document, batch *rec.Batch) bool {
	if batch == nil || d.FundingSourceID == "" {
		return true // datos viejos sin origen: manda el lote
	}
	if d.FundingSourceID != batch.FundingSourceID {
		return false
	}
	return d.FundingType == "" || d.FundingType == "banco" || d.FundingType == "tarjeta"
}

func fundingMatchBlockReason(d *rec.Document, batch *rec.Batch) string {
	if fundingMatchable(*d, batch) {
		return ""
	}
	return "ese comprobante no salió de esta cuenta/tarjeta (origen: " + d.FundingSourceName + "); no se concilia contra este movimiento. Su control es el saldo de su fuente en el Tablero."
}

func (s MatchingService) Manual(ctx context.Context, a Actor, docIDs []string, txnID string) ([]rec.Match, error) {
	// Sin repetidos: el mismo comprobante dos veces no suma dos veces.
	seen := map[string]bool{}
	unique := make([]string, 0, len(docIDs))
	for _, id := range docIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		unique = append(unique, id)
	}
	docIDs = unique
	if len(docIDs) == 0 {
		return nil, shared.Validation("elige al menos un comprobante para conciliar")
	}
	txn, err := s.Repo.GetTransaction(ctx, a.TenantID, txnID)
	if err != nil {
		return nil, err
	}
	if txn.AmountCents >= 0 {
		return nil, shared.Validation("ese movimiento es un abono, no un cargo; un gasto se concilia contra el cargo del banco o la tarjeta")
	}
	if txn.Status == "ignorado" {
		return nil, shared.Validation("ese movimiento está ignorado y no se puede conciliar")
	}
	if err := s.ensureOpen(ctx, a.TenantID, txn.BatchID); err != nil {
		return nil, err
	}
	batch, _ := s.Repo.GetBatch(ctx, a.TenantID, txn.BatchID)
	// score/explanation per document for the audit trail
	scores := map[string]int{}
	explanations := map[string]string{}
	for _, id := range docIDs {
		d, err := s.Repo.GetDocument(ctx, a.TenantID, id)
		if err != nil {
			return nil, err
		}
		if reason := matchBlockReason(d); reason != "" {
			return nil, shared.Validation(reason)
		}
		if reason := fundingMatchBlockReason(d, batch); reason != "" {
			return nil, shared.Validation(reason)
		}
		if d.BatchID != txn.BatchID {
			return nil, shared.Validation("el comprobante y el movimiento pertenecen a lotes distintos")
		}
		if reason := s.currencyBlockReason(ctx, a.TenantID, d); reason != "" {
			return nil, shared.Validation(reason)
		}
		if score, exp, ok := rec.ScoreMatch(*d, *txn, 1<<62, -1); ok {
			scores[id] = score
			explanations[id] = "Conciliación manual. " + exp
		}
	}
	matches, err := s.Repo.CreateMatches(ctx, a.TenantID, a.ID, txnID, docIDs, "manual", scores, explanations)
	if err != nil {
		return nil, err
	}
	var total int64
	for _, m := range matches {
		total += m.DocumentTotalCents
	}
	s.audit(ctx, a, "conciliacion_manual", fmt.Sprintf("%s concilió %d comprobante(s) por %s contra un movimiento del banco.", a.Name, len(matches), shared.Cents(total)))
	return matches, nil
}

type AutoResult struct {
	Matched     int              `json:"matched"`
	Suggestions []rec.Suggestion `json:"suggestions"`
}

func (s MatchingService) Auto(ctx context.Context, a Actor, batchID string, toleranceCents int64, toleranceDays int) (*AutoResult, error) {
	if err := s.ensureOpen(ctx, a.TenantID, batchID); err != nil {
		return nil, err
	}
	if toleranceCents < 0 || toleranceCents > 100000 || toleranceDays < 0 || toleranceDays > 366 {
		return nil, shared.Validation("la tolerancia debe ser de $0 a $1,000 y de 0 a 366 días")
	}
	suggestions, err := s.Suggestions(ctx, a.TenantID, batchID, toleranceCents, toleranceDays)
	if err != nil {
		return nil, err
	}
	usedDoc := map[string]bool{}
	usedTxn := map[string]bool{}
	matched := 0
	for _, sug := range suggestions {
		if usedDoc[sug.DocumentID] || usedTxn[sug.BankTransactionID] {
			continue
		}
		// Revalidar al momento de conciliar: pudo cancelarse, editarse o
		// quedar pendiente entre la sugerencia y este paso.
		if current, gerr := s.Repo.GetDocument(ctx, a.TenantID, sug.DocumentID); gerr != nil || !matchable(*current) {
			continue
		}
		_, err := s.Repo.CreateMatches(ctx, a.TenantID, a.ID, sug.BankTransactionID, []string{sug.DocumentID}, "automatico",
			map[string]int{sug.DocumentID: sug.Score}, map[string]string{sug.DocumentID: sug.Explanation})
		if err != nil {
			continue // lost a race or no longer valid; skip
		}
		usedDoc[sug.DocumentID] = true
		usedTxn[sug.BankTransactionID] = true
		matched++
	}
	remaining, _ := s.Suggestions(ctx, a.TenantID, batchID, toleranceCents, toleranceDays)
	if remaining == nil {
		remaining = []rec.Suggestion{}
	}
	if matched > 0 {
		s.audit(ctx, a, "conciliacion_automatica", fmt.Sprintf("%s corrió la conciliación automática y se conciliaron %d comprobante(s).", a.Name, matched))
	}
	return &AutoResult{Matched: matched, Suggestions: remaining}, nil
}

func (s MatchingService) Undo(ctx context.Context, a Actor, matchID string) error {
	if existing, err := s.Repo.GetMatch(ctx, a.TenantID, matchID); err == nil {
		if err := s.ensureOpen(ctx, a.TenantID, existing.BatchID); err != nil {
			return err
		}
	}
	m, err := s.Repo.DeleteMatch(ctx, a.TenantID, matchID)
	if err != nil {
		return err
	}
	s.audit(ctx, a, "conciliacion_deshacer", fmt.Sprintf("%s deshizo una conciliación; el comprobante volvió a quedar por conciliar.", a.Name))
	_ = m
	return nil
}
