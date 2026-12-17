package reconciliation

import "testing"

func TestRFC(t *testing.T) {
	if !ValidRFC("abc010101aa1") || !ValidRFC("ABCD010101AA1") {
		t.Fatal("valid rfc rejected")
	}
	if ValidRFC("123") || ValidRFC("ABC0101AA1") {
		t.Fatal("invalid rfc accepted")
	}
}
func TestGate(t *testing.T) {
	if ArithmeticGate(10000, 1600, 0, 11600) != "" {
		t.Fatal("gate should pass")
	}
	if ArithmeticGate(10000, 1600, 0, 11601) != "" {
		t.Fatal("1 cent tolerance")
	}
	if ArithmeticGate(10000, 1600, 0, 12000) == "" {
		t.Fatal("gate should fail")
	}
}
func TestScore(t *testing.T) {
	d := "2026-01-10"
	doc := Document{TotalCents: 11600, IssuedAt: &d, Folio: "A123"}
	txn := BankTransaction{AmountCents: -11600, TxnDate: "2026-01-11", Description: "PAGO A123"}
	s, exp, ok := ScoreMatch(doc, txn, 0, 7)
	if !ok || s != 100 || exp == "" {
		t.Fatalf("%d %q %v", s, exp, ok)
	}
	if _, _, ok := ScoreMatch(doc, txn, 0, 0); ok {
		t.Fatal("date tolerance")
	}
}
