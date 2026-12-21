package reconciliation_test

import (
	"encoding/json"
	"strings"
	"testing"

	appreconciliation "expense-reconciler-go/internal/application/reconciliation"
)

// Números de la demo (03-demo): banco cuadra con el estado; caja con
// efectivo esperado 433000 y por reponer 47000.
func TestComputeBoardBancoYCaja(t *testing.T) {
	stmt := int64(6659100)
	rows := []appreconciliation.BoardRow{
		{FundingID: "f1", FundingName: "Banco principal", FundingType: "banco",
			BatchID: "b1", Folio: "LOT-1", BatchStatus: "abierto",
			OpeningBalanceCents: 5000000, StatementBalanceCents: &stmt,
			CargosCents: 340900, AbonosCents: 2000000, MatchedCents: 216000,
			DocumentsTotalCents: 241000, DocumentsExcludedCents: 58000 + 15000 + 30000 + 40000,
			DocumentsExcludedCount: 4, SinCargoCents: 25000,
			CargosSinComprobanteCount: 2, TransitDocCount: 2},
		{FundingID: "f2", FundingName: "Caja chica oficina", FundingType: "caja_chica",
			FixedFundCents: 500000, BatchID: "b2", Folio: "LOT-2", BatchStatus: "abierto",
			DocumentsTotalCents: 47000, ComprobadoAprobadoCents: 47000,
			ValesPorComprobarCents: 20000, DocumentsExcludedCents: 35000, DocumentsExcludedCount: 1},
		{FundingID: "f3", FundingName: "Tarjeta", FundingType: "tarjeta"}, // sin lote
	}
	arqueo := int64(433000)
	board, err := appreconciliation.ComputeBoard(2026, 12, rows, &arqueo, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(board.Sources) != 3 {
		t.Fatalf("fuentes=%d", len(board.Sources))
	}
	b := board.Sources[0].Batches[0]
	if b.CalculatedBalanceCents != 6659100 || b.CuadraConEstado == nil || !*b.CuadraConEstado {
		t.Fatalf("saldo calculado/cuadre: %+v", b)
	}
	if b.SinComprobanteCents != 124900 || b.DocumentsDifferenceCents != -99900 {
		t.Fatalf("sin comprobante=%d diferencia=%d", b.SinComprobanteCents, b.DocumentsDifferenceCents)
	}
	c := board.Sources[1].Cash
	if c == nil || c.EffectiveExpectedCents != 433000 || c.PorReponerCents != 47000 {
		t.Fatalf("caja: %+v", c)
	}
	if c.ArqueoDifferenceCents == nil || *c.ArqueoDifferenceCents != 0 {
		t.Fatalf("arqueo: %+v", c)
	}
	if len(board.Sources[2].Batches) != 0 {
		t.Fatal("fuente sin lote debe salir sin lotes, no desaparecer")
	}
}

// Contrato que consume viewTablero: sources[].batches[] y sources[].cash{}.
// Si estos nombres cambian, el front vuelve a pintar $0 en silencio.
func TestBoardJSONContractParaFront(t *testing.T) {
	stmt := int64(6659100)
	board, err := appreconciliation.ComputeBoard(2026, 12, []appreconciliation.BoardRow{
		{FundingID: "f1", FundingType: "banco", BatchID: "b1", OpeningBalanceCents: 5000000,
			StatementBalanceCents: &stmt, CargosCents: 340900, AbonosCents: 2000000,
			DocumentsTotalCents: 241000},
		{FundingID: "f2", FundingType: "caja_chica", FixedFundCents: 500000, BatchID: "b2",
			DocumentsTotalCents: 47000, ComprobadoAprobadoCents: 47000, ValesPorComprobarCents: 20000},
	}, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(board)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"sources"`, `"batches"`, `"calculated_balance_cents":6659100`,
		`"documents_total_cents":241000`, `"cash"`, `"fixed_fund_cents":500000`,
		`"efectivo_esperado_cents":433000`, `"por_reponer_cents":47000`,
		`"vales_por_comprobar_cents":20000`,
	} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("falta %s en %s", want, raw)
		}
	}
}

func TestComputeBoardArqueoAmbiguo(t *testing.T) {
	rows := []appreconciliation.BoardRow{
		{FundingID: "f1", FundingType: "caja_chica", FixedFundCents: 100000},
		{FundingID: "f2", FundingType: "caja_chica", FixedFundCents: 100000},
	}
	arqueo := int64(100000)
	if _, err := appreconciliation.ComputeBoard(2026, 12, rows, &arqueo, ""); err == nil {
		t.Fatal("arqueo con dos cajas y sin funding_id debe fallar")
	}
	if _, err := appreconciliation.ComputeBoard(2026, 12, rows, &arqueo, "f2"); err != nil {
		t.Fatalf("arqueo con funding_id: %v", err)
	}
}
