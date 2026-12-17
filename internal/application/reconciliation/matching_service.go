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
	if _, err := s.Repo.GetBatch(ctx, tenantID, batchID); err != nil {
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

func (s MatchingService) Manual(ctx context.Context, a Actor, docIDs []string, txnID string) ([]rec.Match, error) {
	// score/explanation per document for the audit trail
	scores := map[string]int{}
	explanations := map[string]string{}
	if txn, err := s.Repo.GetTransaction(ctx, a.TenantID, txnID); err == nil {
		for _, id := range docIDs {
			if d, err := s.Repo.GetDocument(ctx, a.TenantID, id); err == nil {
				if score, exp, ok := rec.ScoreMatch(*d, *txn, 1<<62, -1); ok {
					scores[id] = score
					explanations[id] = "Conciliación manual. " + exp
				}
			}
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
	m, err := s.Repo.DeleteMatch(ctx, a.TenantID, matchID)
	if err != nil {
		return err
	}
	s.audit(ctx, a, "conciliacion_deshacer", fmt.Sprintf("%s deshizo una conciliación; el comprobante volvió a quedar por conciliar.", a.Name))
	_ = m
	return nil
}
