package reconciliation_test

import (
	"testing"

	"expense-reconciler-go/internal/domain/reconciliation"
)

func TestFundingLiveBalancesYValidacion(t *testing.T) {
	caja := reconciliation.FundingSource{Type: "caja_chica", Name: "Caja", FixedFundCents: 500000, ComprobadoCents: 47000, ComprobadoAprobadoCents: 47000, PorComprobarCents: 20000, Active: true, Currency: "MXN"}
	caja.ComputeLiveBalances()
	if caja.DisponibleCents != 433000 || caja.PorReponerCents != 47000 {
		t.Fatalf("caja disponible/por reponer: %+v", caja)
	}
	if reconciliation.FundingIssue(caja, 433001, 0, "", "MXN") == "" {
		t.Fatal("caja sin fondos debe quedar en revisión")
	}
	anticipo := reconciliation.FundingSource{Type: "anticipo", Name: "Anticipo Ana", ResponsibleName: "Ana", OpeningBalanceCents: 100000, ComprobadoCents: 70000, Active: true, Currency: "MXN"}
	anticipo.ComputeLiveBalances()
	if anticipo.DisponibleCents != 30000 || reconciliation.FundingIssue(anticipo, 30001, 0, "Ana", "MXN") == "" {
		t.Fatalf("anticipo: %+v", anticipo)
	}
	if reconciliation.FundingIssue(anticipo, 1000, 0, "Luis", "MXN") == "" {
		t.Fatal("anticipo de otra persona debe marcarse")
	}
	tarjeta := reconciliation.FundingSource{Type: "tarjeta", Name: "Tarjeta", CreditLimitCents: 100000, CargosCents: 90000, MatchedCents: 90000, Active: true, Currency: "MXN"}
	tarjeta.ComputeLiveBalances()
	if tarjeta.DisponibleCents != 10000 || reconciliation.FundingIssue(tarjeta, 10001, 0, "", "MXN") == "" {
		t.Fatalf("tarjeta: %+v", tarjeta)
	}
	banco := reconciliation.FundingSource{Type: "banco", Name: "Banco", OpeningBalanceCents: 5000000, EntradasCents: 2000000, CargosCents: 340900, MatchedCents: 216000, ComprobadoCents: 241000, SinCargoCents: 25000, Active: true, Currency: "MXN"}
	banco.ComputeLiveBalances()
	if banco.BalanceCents != 6659100 || banco.SinComprobanteCents != 124900 || reconciliation.FundingIssue(banco, 99999999, 0, "", "MXN") != "" {
		t.Fatalf("banco no inventa bloqueo: %+v", banco)
	}
	efectivo := reconciliation.FundingSource{Type: "efectivo_empleado", Name: "Efectivo Ana", ResponsibleName: "Ana", ComprobadoCents: 25000, ComprobadoAprobadoCents: 25000, Active: true, Currency: "MXN"}
	efectivo.ComputeLiveBalances()
	if efectivo.PorReembolsarCents != 25000 || efectivo.BalanceCents != -25000 || reconciliation.FundingIssue(efectivo, 25000, 0, "Ana", "MXN") != "" {
		t.Fatalf("efectivo crea por reembolsar: %+v", efectivo)
	}
}
