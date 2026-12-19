package reconciliation

import (
	"context"
	"fmt"
	"sort"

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
		if !matchable(d) || !fundingMatchable(d, batch) {
			continue
		}
		for _, t := range txns {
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

// matchable: duplicado y requiere_revision no se concilian; un
// extemporáneo con aprobación pendiente tampoco, hasta que contador o
// admin lo apruebe con motivo.
func matchable(d rec.Document) bool {
	if d.Status == "duplicado" || d.Status == "requiere_revision" {
		return false
	}
	if d.Extemporaneous && d.ApprovalStatus == "pendiente" {
		return false
	}
	return true
}

func matchBlockReason(d *rec.Document) string {
	switch {
	case d.Status == "duplicado":
		return "ese comprobante es duplicado y no se concilia; concilia el original"
	case d.Extemporaneous && d.ApprovalStatus == "pendiente":
		return "ese comprobante es extemporáneo y tiene la aprobación pendiente; lo aprueba contador o administrador con un motivo antes de conciliarlo"
	case d.Status == "requiere_revision":
		return "ese comprobante requiere revisión y no se concilia hasta corregirlo o aprobarlo: " + d.ReviewReason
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
	txn, err := s.Repo.GetTransaction(ctx, a.TenantID, txnID)
	if err != nil {
		return nil, err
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
