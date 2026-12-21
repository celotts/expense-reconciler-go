package reconciliation_test

import (
	"testing"

	"expense-reconciler-go/internal/domain/reconciliation"
)

func TestRFC(t *testing.T) {
	if !reconciliation.ValidRFC("abc010101aa1") || !reconciliation.ValidRFC("ABCD010101AA1") {
		t.Fatal("valid rfc rejected")
	}
	if reconciliation.ValidRFC("123") || reconciliation.ValidRFC("ABC0101AA1") {
		t.Fatal("invalid rfc accepted")
	}
}
func TestGate(t *testing.T) {
	if reconciliation.ArithmeticGate(10000, 1600, 0, 11600) != "" {
		t.Fatal("gate should pass")
	}
	if reconciliation.ArithmeticGate(10000, 1600, 0, 11601) != "" {
		t.Fatal("1 cent tolerance")
	}
	if reconciliation.ArithmeticGate(10000, 1600, 0, 12000) == "" {
		t.Fatal("gate should fail")
	}
}
func TestScore(t *testing.T) {
	d := "2026-01-10"
	doc := reconciliation.Document{TotalCents: 11600, IssuedAt: &d, Folio: "A123"}
	txn := reconciliation.BankTransaction{AmountCents: -11600, TxnDate: "2026-01-11", Description: "PAGO A123"}
	s, exp, ok := reconciliation.ScoreMatch(doc, txn, 0, 7)
	if !ok || s != 100 || exp == "" {
		t.Fatalf("%d %q %v", s, exp, ok)
	}
	if _, _, ok := reconciliation.ScoreMatch(doc, txn, 0, 0); ok {
		t.Fatal("date tolerance")
	}
}
