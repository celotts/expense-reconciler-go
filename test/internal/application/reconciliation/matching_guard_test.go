package reconciliation_test

import (
	"context"
	"strings"
	"testing"

	appreconciliation "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
)

type fakeMatchRepo struct {
	rec.Repository
	batch *rec.Batch
	docs  map[string]rec.Document
	txns  map[string]rec.BankTransaction
	src   *rec.FundingSource
}

func (f *fakeMatchRepo) GetBatch(_ context.Context, _, id string) (*rec.Batch, error) {
	if f.batch == nil || f.batch.ID != id {
		return nil, shared.ErrNotFound
	}
	cp := *f.batch
	return &cp, nil
}
func (f *fakeMatchRepo) GetDocument(_ context.Context, _, id string) (*rec.Document, error) {
	d, ok := f.docs[id]
	if !ok {
		return nil, shared.ErrNotFound
	}
	return &d, nil
}
func (f *fakeMatchRepo) GetTransaction(_ context.Context, _, id string) (*rec.BankTransaction, error) {
	txn, ok := f.txns[id]
	if !ok {
		return nil, shared.ErrNotFound
	}
	return &txn, nil
}
func (f *fakeMatchRepo) GetFunding(_ context.Context, _, id string) (*rec.FundingSource, error) {
	if f.src == nil {
		return nil, shared.ErrNotFound
	}
	cp := *f.src
	return &cp, nil
}
func (f *fakeMatchRepo) GetAnnualClose(_ context.Context, _ string, _ int) (*rec.AnnualClose, error) {
	return nil, shared.ErrNotFound
}
func (f *fakeMatchRepo) GetAccountingPeriodByYearMonth(_ context.Context, _ string, _, _ int) (*rec.AccountingPeriod, error) {
	return nil, shared.ErrNotFound
}
func (f *fakeMatchRepo) UnmatchedDocuments(_ context.Context, _, _ string) ([]rec.Document, error) {
	out := []rec.Document{}
	for _, d := range f.docs {
		out = append(out, d)
	}
	return out, nil
}
func (f *fakeMatchRepo) UnmatchedTransactions(_ context.Context, _, _ string) ([]rec.BankTransaction, error) {
	out := []rec.BankTransaction{}
	for _, txn := range f.txns {
		out = append(out, txn)
	}
	return out, nil
}
func (f *fakeMatchRepo) CreateMatches(_ context.Context, _, _, txnID string, docIDs []string, kind string, _ map[string]int, _ map[string]string) ([]rec.Match, error) {
	out := []rec.Match{}
	for _, id := range docIDs {
		out = append(out, rec.Match{DocumentID: id, BankTransactionID: txnID, Kind: kind, DocumentTotalCents: f.docs[id].TotalCents})
	}
	return out, nil
}

func matchFixture() (*fakeMatchRepo, appreconciliation.MatchingService) {
	issued := "2026-12-01"
	repo := &fakeMatchRepo{
		batch: &rec.Batch{ID: "b1", TenantID: "t1", FundingSourceID: "f1", PeriodYear: 2026, PeriodMonth: 12, Status: "abierto"},
		src:   &rec.FundingSource{ID: "f1", TenantID: "t1", Name: "Banco", Type: "banco", Currency: "MXN", Active: true},
		docs: map[string]rec.Document{
			"d-ok":        {ID: "d-ok", TenantID: "t1", BatchID: "b1", FundingSourceID: "f1", FundingType: "banco", Status: "validado", ApprovalStatus: "aprobado", TotalCents: 11600, Currency: "MXN", IssuedAt: &issued},
			"d-cancelado": {ID: "d-cancelado", TenantID: "t1", BatchID: "b1", FundingSourceID: "f1", FundingType: "banco", Status: "validado", ApprovalStatus: "aprobado", CFDIStatus: "cancelado", TotalCents: 11600, Currency: "MXN", IssuedAt: &issued},
			"d-pendiente": {ID: "d-pendiente", TenantID: "t1", BatchID: "b1", FundingSourceID: "f1", FundingType: "banco", Status: "validado", ApprovalStatus: "pendiente", TotalCents: 11600, Currency: "MXN", IssuedAt: &issued},
			"d-usd":       {ID: "d-usd", TenantID: "t1", BatchID: "b1", FundingSourceID: "f1", FundingType: "banco", Status: "validado", ApprovalStatus: "aprobado", TotalCents: 11600, Currency: "USD", IssuedAt: &issued},
		},
		txns: map[string]rec.BankTransaction{
			"t-cargo": {ID: "t-cargo", TenantID: "t1", BatchID: "b1", TxnDate: "2026-12-01", AmountCents: -11600, Status: "sin_conciliar"},
			"t-abono": {ID: "t-abono", TenantID: "t1", BatchID: "b1", TxnDate: "2026-12-01", AmountCents: 11600, Status: "sin_conciliar"},
		},
	}
	return repo, appreconciliation.MatchingService{Repo: repo}
}

// Sugerencias: solo cargo, solo validado/aprobado, no cancelado, misma moneda.
func TestMatchSugerenciasSignoCanceladoAprobacionMoneda(t *testing.T) {
	_, svc := matchFixture()
	sug, err := svc.Suggestions(context.Background(), "t1", "b1", 0, 30)
	if err != nil {
		t.Fatal(err)
	}
	if len(sug) != 1 || sug[0].DocumentID != "d-ok" || sug[0].BankTransactionID != "t-cargo" {
		t.Fatalf("sugerencias = %+v, quiero solo d-ok contra el cargo", sug)
	}
}

// Manual: abono, cancelado y moneda distinta se rechazan con motivo.
func TestMatchManualRechazaAbonoCanceladoYMoneda(t *testing.T) {
	_, svc := matchFixture()
	actor := appreconciliation.Actor{ID: "u1", TenantID: "t1", Name: "Conta", Role: "contador"}
	ctx := context.Background()
	if _, err := svc.Manual(ctx, actor, []string{"d-ok"}, "t-abono"); err == nil || !strings.Contains(err.Error(), "abono") {
		t.Fatalf("abono debe rechazarse: %v", err)
	}
	if _, err := svc.Manual(ctx, actor, []string{"d-cancelado"}, "t-cargo"); err == nil || !strings.Contains(err.Error(), "cancelado") {
		t.Fatalf("cancelado debe rechazarse: %v", err)
	}
	if _, err := svc.Manual(ctx, actor, []string{"d-usd"}, "t-cargo"); err == nil || !strings.Contains(err.Error(), "moneda") {
		t.Fatalf("moneda distinta debe rechazarse: %v", err)
	}
	if _, err := svc.Manual(ctx, actor, []string{"d-pendiente"}, "t-cargo"); err == nil || !strings.Contains(err.Error(), "aprobación pendiente") {
		t.Fatalf("aprobación pendiente debe rechazarse: %v", err)
	}
	matches, err := svc.Manual(ctx, actor, []string{"d-ok", "d-ok"}, "t-cargo")
	if err != nil || len(matches) != 1 {
		t.Fatalf("manual válido sin duplicar el mismo comprobante: %+v err=%v", matches, err)
	}
}
