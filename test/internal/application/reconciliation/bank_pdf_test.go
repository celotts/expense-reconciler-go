package reconciliation_test

import (
	"strings"
	"testing"
	"time"

	appreconciliation "expense-reconciler-go/internal/application/reconciliation"
)

func TestParseBankPDFTextFormatosMexicanos(t *testing.T) {
	anio := time.Now().Format("2006")
	texto := strings.Join([]string{
		"ESTADO DE CUENTA",
		"15 ENE 2026 SALDO ANTERIOR 10,000.00",
		"15 ENE PAGO PROVEEDOR $1,160.00 8,840.00",
		"16/ENE/2026 DEPOSITO NOMINA 5000.00 13,840.00",
		"5/1/26 COMISION (25.50) 13,814.50",
		"18 de enero de 2026 PAGO SERVICIO 1234.56 12,579.94",
		"19/01/2026 SALDO FINAL 12,579.94",
	}, "\n")
	txns, errs, err := appreconciliation.ParseBankPDFText(texto)
	if err != nil {
		t.Fatal(err)
	}
	if len(txns) != 4 {
		t.Fatalf("txns=%d errs=%v %+v", len(txns), errs, txns)
	}
	if txns[0].TxnDate != anio+"-01-15" || txns[0].AmountCents != 116000 {
		t.Fatalf("sin año explícito usa el actual: %+v", txns[0])
	}
	if txns[1].TxnDate != "2026-01-16" || txns[1].AmountCents != 500000 {
		t.Fatalf("%+v", txns[1])
	}
	if txns[2].TxnDate != "2026-01-05" || txns[2].AmountCents != -2550 {
		t.Fatalf("5/1/26 y paréntesis: %+v", txns[2])
	}
	if txns[3].TxnDate != "2026-01-18" || txns[3].AmountCents != 123456 {
		t.Fatalf("monto sin coma de miles completo: %+v", txns[3])
	}
}

func TestParseBankPDFTextCargoAbonoPorColumna(t *testing.T) {
	texto := strings.Join([]string{
		"FECHA  CONCEPTO                    CARGO       ABONO       SALDO",
		"15/01/2026 PAGO PROVEEDOR          1,160.00                8,840.00",
		"16/01/2026 DEPOSITO                           5,000.00    13,840.00",
	}, "\n")
	txns, _, err := appreconciliation.ParseBankPDFText(texto)
	if err != nil {
		t.Fatal(err)
	}
	if len(txns) != 2 || txns[0].AmountCents != -116000 || txns[1].AmountCents != 500000 {
		t.Fatalf("cargo negativo y abono positivo: %+v", txns)
	}
	if txns[0].BalanceCents == nil || *txns[0].BalanceCents != 884000 {
		t.Fatalf("saldo: %+v", txns[0])
	}
}

func TestParseBankPDFTextSinMovimientos(t *testing.T) {
	_, errs, err := appreconciliation.ParseBankPDFText("ESTADO DE CUENTA\n15/01/2026 SIN MONTO EN ESTE RENGLON\n")
	if err == nil {
		t.Fatal("debe dar error claro, no lista vacía en silencio")
	}
	if len(errs) != 1 {
		t.Fatalf("error por fila esperado: %v", errs)
	}
}
