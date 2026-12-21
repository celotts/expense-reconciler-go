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

func TestParseBankPDFTextMultilineaRetirosDepositos(t *testing.T) {
	// Formato sintético tipo estado mexicano: fecha sin año y concepto en
	// un renglón, detalle después y montos Retiros/Depósitos/Saldo en un
	// renglón posterior. Sin datos reales.
	texto := strings.Join([]string{
		"Resumen del 16 de octubre al 15 de noviembre del 2025",
		"Período del 16 de octubre al 15 de noviembre del 2025",
		"Fecha de Corte 15 de noviembre de 2025",
		"FECHA       CONCEPTO                                          RETIROS                     DEPÓSITOS       SALDO",
		"16 OCT      SALDO ANTERIOR                                                                            1,000.00",
		"17 OCT      PAGO SERVICIO",
		"            REF. 1234567",
		"            CUOTA $16.00 INCLUIDA",
		"            DETALLE DEL PAGO                                    116.00                                  884.00",
		"18 OCT      DEPOSITO",
		"            NOMINA                                                                          5,000.00  5,884.00",
		"19 OCT      CUOTA INFORMATIVA $16.00",
		"                                                                                                        5,884.00",
		"20 OCT      PAGO QUE SIGUE",
		"  1234567                                                                                  123456.A12BCDE34.FG.5678.90",
		"\fPágina 2 de 3",
		"FECHA       CONCEPTO                                          RETIROS                     DEPÓSITOS       SALDO",
		"            EN LA SIGUIENTE PAGINA                              884.00                                  5,000.00",
	}, "\n")
	txns, errs, err := appreconciliation.ParseBankPDFText(texto)
	if err != nil {
		t.Fatal(err)
	}
	if len(txns) != 4 {
		t.Fatalf("txns=%d errs=%v %+v", len(txns), errs, txns)
	}
	if txns[0].TxnDate != "2025-10-17" || txns[0].AmountCents != -11600 {
		t.Fatalf("retiro multilínea con año del periodo: %+v", txns[0])
	}
	if txns[0].BalanceCents == nil || *txns[0].BalanceCents != 88400 {
		t.Fatalf("saldo retiro: %+v", txns[0])
	}
	// El concepto coincide con el renglón del documento; el detalle va
	// en la referencia, no concatenado en la descripción.
	if txns[0].Description != "PAGO SERVICIO" {
		t.Fatalf("concepto como en el documento: %q", txns[0].Description)
	}
	if !strings.Contains(txns[0].Reference, "REF. 1234567") {
		t.Fatalf("detalle en referencia: %q", txns[0].Reference)
	}
	if txns[1].TxnDate != "2025-10-18" || txns[1].AmountCents != 500000 {
		t.Fatalf("depósito multilínea: %+v", txns[1])
	}
	// El bloque informativo sin cargo ni depósito no desaparece: queda
	// visible en $0, ignorado para conciliar y sin inventar un cargo.
	if txns[2].TxnDate != "2025-10-19" || txns[2].AmountCents != 0 || txns[2].Status != "ignorado" {
		t.Fatalf("bloque sin cargo ni depósito visible en cero: %+v", txns[2])
	}
	if txns[2].BalanceCents == nil || *txns[2].BalanceCents != 588400 {
		t.Fatalf("saldo del bloque en cero: %+v", txns[2])
	}
	if strings.Contains(txns[2].Description, "sin cargo") {
		t.Fatalf("el concepto no se altera con el motivo: %q", txns[2].Description)
	}
	if txns[3].TxnDate != "2025-10-20" || txns[3].AmountCents != -88400 {
		t.Fatalf("continuación tras salto de página: %+v", txns[3])
	}
	if strings.Contains(txns[3].Description+txns[3].Reference, "Página") || strings.Contains(txns[3].Description+txns[3].Reference, "123456") {
		t.Fatalf("pie de página en concepto/detalle: %q / %q", txns[3].Description, txns[3].Reference)
	}
	if len(errs) != 0 {
		t.Fatalf("errs=%v", errs)
	}
}

func TestParseBankPDFTextSinAnioCruceDeAnio(t *testing.T) {
	texto := strings.Join([]string{
		"Período del 16 de diciembre al 15 de enero del 2026",
		"FECHA       CONCEPTO                                          RETIROS                     DEPÓSITOS       SALDO",
		"20 DIC      PAGO DICIEMBRE",
		"            DETALLE                                             100.00                                  900.00",
		"10 ENE      DEPOSITO ENERO",
		"            NOMINA                                                                          1,000.00  1,900.00",
	}, "\n")
	txns, _, err := appreconciliation.ParseBankPDFText(texto)
	if err != nil {
		t.Fatal(err)
	}
	if len(txns) != 2 || txns[0].TxnDate != "2025-12-20" || txns[1].TxnDate != "2026-01-10" {
		t.Fatalf("cruce de año: %+v", txns)
	}
}

func TestParseBankPDFTextComisionSinCargoYDepositoSiguiente(t *testing.T) {
	// Sintético, sin datos reales: saldo anterior, comisión fechada cuyo
	// monto va en el concepto (sin retiro y con el saldo igual) y el
	// depósito siguiente. Ninguno de los dos renglones fechados puede
	// desaparecer al comparar documento vs importado.
	texto := strings.Join([]string{
		"Período del 26 de octubre al 25 de noviembre del 2026",
		"FECHA       CONCEPTO                                          RETIROS                     DEPÓSITOS       SALDO",
		"26 OCT      SALDO ANTERIOR                                                                            200.00",
		"26 OCT      COMISION",
		"            CUOTA $70.00                                                                                 200.00",
		"30 OCT      PAGO RECIBIDO",
		"            DEPOSITO                                                                          1,200.00  1,400.00",
	}, "\n")
	txns, errs, err := appreconciliation.ParseBankPDFText(texto)
	if err != nil {
		t.Fatal(err)
	}
	if len(txns) != 2 || len(errs) != 0 {
		t.Fatalf("txns=%d errs=%v %+v", len(txns), errs, txns)
	}
	if txns[0].TxnDate != "2026-10-26" || txns[0].AmountCents != 0 || txns[0].Status != "ignorado" {
		t.Fatalf("comisión sin cargo visible en cero: %+v", txns[0])
	}
	if txns[1].TxnDate != "2026-10-30" || txns[1].AmountCents != 120000 || txns[1].Status != "sin_conciliar" {
		t.Fatalf("depósito siguiente presente: %+v", txns[1])
	}
}
