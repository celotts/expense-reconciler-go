package reconciliation_test

import (
	"testing"

	"expense-reconciler-go/internal/domain/reconciliation"
)

func TestPeriodRelationGeneral(t *testing.T) {
	cases := []struct {
		dy, dm, py, pm int
		want           string
	}{
		{2026, 3, 2026, 11, "extemporaneo"},
		{2026, 7, 2026, 11, "extemporaneo"},
		{2026, 11, 2026, 11, "mismo_periodo"},
		{2026, 12, 2026, 11, "periodo_posterior"},
		{2025, 12, 2026, 1, "ejercicio_anterior"},
		{2026, 1, 2025, 12, "periodo_posterior"},
		{0, 0, 2026, 11, "sin_periodo"},
	}
	for _, c := range cases {
		if got := reconciliation.PeriodRelation(c.dy, c.dm, c.py, c.pm); got != c.want {
			t.Fatalf("%d-%d vs %d-%d = %s, quiero %s", c.dy, c.dm, c.py, c.pm, got, c.want)
		}
	}
	if y, m := reconciliation.NextPeriod(2026, 12); y != 2027 || m != 1 {
		t.Fatalf("NextPeriod dic = %d-%d", y, m)
	}
	if y, m := reconciliation.PrevPeriod(2026, 1); y != 2025 || m != 12 {
		t.Fatalf("PrevPeriod ene = %d-%d", y, m)
	}
}

func TestEvaluatePeriodCloseBloqueosYAdvertencias(t *testing.T) {
	_, blockers, warnings := reconciliation.EvaluatePeriodClose(reconciliation.PeriodStats{
		BatchesTotal: 2, BatchesOpen: 1, ApprovalPending: 2, ExtemporaneousPending: 2,
		ReviewDocs: 1, UnmatchedTxns: 3, DifferenceCents: 500, PPDMissingComplement: 1,
	})
	if len(blockers) != 3 {
		t.Fatalf("bloqueos = %v", blockers)
	}
	if len(warnings) != 3 {
		t.Fatalf("advertencias = %v", warnings)
	}
	_, b2, w2 := reconciliation.EvaluatePeriodClose(reconciliation.PeriodStats{BatchesTotal: 1, BatchesClosed: 1, Duplicates: 1, ExtemporaneousApproved: 2})
	if len(b2) != 0 || len(w2) != 0 {
		t.Fatalf("periodo limpio no debe bloquear: %v %v", b2, w2)
	}
}

func TestOpeningFromPreviousArrastraYReiniciaEjercicio(t *testing.T) {
	prev := []reconciliation.PeriodBalance{
		{AccountKey: "banco", OpeningCents: 10000, MovementsCents: -3000, AdjustmentsCents: 0},
		{AccountKey: "gastos_acumulados_ejercicio", OpeningCents: 50000, MovementsCents: 20000, AdjustmentsCents: 5000},
		{AccountKey: "proveedores_por_pagar", OpeningCents: 0, MovementsCents: 8000},
	}
	nov := reconciliation.OpeningFromPrevious(prev, 2026, 11)
	if nov[0].OpeningCents != 7000 || nov[1].OpeningCents != 75000 || nov[2].OpeningCents != 8000 {
		t.Fatalf("arrastre noviembre: %+v", nov)
	}
	ene := reconciliation.OpeningFromPrevious(prev, 2027, 1)
	if ene[0].OpeningCents != 7000 || ene[1].OpeningCents != 0 || ene[2].OpeningCents != 8000 {
		t.Fatalf("arrastre enero: banco/proveedores siguen, gasto acumulado reinicia: %+v", ene)
	}
}
