package reconciliation_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	appreconciliation "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
)

type fakePeriodRepo struct {
	rec.Repository
	periods   []rec.AccountingPeriod
	stats     map[string]rec.PeriodStats
	balances  map[string][]rec.PeriodBalance
	adjs      []rec.PeriodAdjustment
	doc       *rec.Document
	batch     *rec.Batch
	annual    map[int]*rec.AnnualClose
	closedTx  bool
	nextSaved *rec.AccountingPeriod
}

func (f *fakePeriodRepo) CreateAccountingPeriod(ctx context.Context, p *rec.AccountingPeriod) error {
	f.periods = append(f.periods, *p)
	return nil
}
func (f *fakePeriodRepo) ListAccountingPeriods(ctx context.Context, tenantID string) ([]rec.AccountingPeriod, error) {
	return f.periods, nil
}
func (f *fakePeriodRepo) GetAccountingPeriod(ctx context.Context, tenantID, id string) (*rec.AccountingPeriod, error) {
	for i := range f.periods {
		if f.periods[i].ID == id {
			p := f.periods[i]
			p.Period = rec.PeriodCode(p.PeriodYear, p.PeriodMonth)
			p.Label = rec.PeriodLabel(p.PeriodYear, p.PeriodMonth)
			return &p, nil
		}
	}
	return nil, shared.ErrNotFound
}
func (f *fakePeriodRepo) GetAccountingPeriodByYearMonth(ctx context.Context, tenantID string, year, month int) (*rec.AccountingPeriod, error) {
	for i := range f.periods {
		if f.periods[i].PeriodYear == year && f.periods[i].PeriodMonth == month {
			return f.GetAccountingPeriod(ctx, tenantID, f.periods[i].ID)
		}
	}
	return nil, shared.ErrNotFound
}
func (f *fakePeriodRepo) UpdateAccountingPeriodStatus(ctx context.Context, tenantID, id, status, reason, actorID string) error {
	for i := range f.periods {
		if f.periods[i].ID == id {
			f.periods[i].Status = status
		}
	}
	return nil
}
func (f *fakePeriodRepo) PeriodStats(ctx context.Context, tenantID string, year, month int) (*rec.PeriodStats, error) {
	s := f.stats[rec.PeriodCode(year, month)]
	return &s, nil
}
func (f *fakePeriodRepo) PeriodSourceBalances(ctx context.Context, tenantID string, year, month int) ([]rec.PeriodBalance, error) {
	return []rec.PeriodBalance{{AccountKey: "banco", AccountLabel: "Banco · Principal", FundingSourceID: "f1", FundingName: "Principal", Currency: "MXN", OpeningCents: 100000, MovementsCents: -25000}}, nil
}
func (f *fakePeriodRepo) ListPeriodBalances(ctx context.Context, tenantID, periodID string) ([]rec.PeriodBalance, error) {
	return f.balances[periodID], nil
}
func (f *fakePeriodRepo) CloseAccountingPeriodTx(ctx context.Context, tenantID, periodID, actorID, reason string, balances []rec.PeriodBalance, next *rec.AccountingPeriod, nextOpening []rec.PeriodBalance) (*rec.AccountingPeriod, error) {
	f.closedTx = true
	f.balances[periodID] = balances
	for i := range f.periods {
		if f.periods[i].ID == periodID {
			f.periods[i].Status = rec.PeriodClosed
		}
	}
	f.periods = append(f.periods, *next)
	f.balances[next.ID] = nextOpening
	f.nextSaved = next
	return f.GetAccountingPeriod(ctx, tenantID, next.ID)
}
func (f *fakePeriodRepo) CreatePeriodAdjustment(ctx context.Context, a *rec.PeriodAdjustment) error {
	f.adjs = append(f.adjs, *a)
	return nil
}
func (f *fakePeriodRepo) GetPeriodAdjustment(ctx context.Context, tenantID, id string) (*rec.PeriodAdjustment, error) {
	for i := range f.adjs {
		if f.adjs[i].ID == id {
			a := f.adjs[i]
			return &a, nil
		}
	}
	return nil, shared.ErrNotFound
}
func (f *fakePeriodRepo) ListPeriodAdjustments(ctx context.Context, tenantID string, y, m int) ([]rec.PeriodAdjustment, error) {
	return f.adjs, nil
}
func (f *fakePeriodRepo) UpdatePeriodAdjustmentApproval(ctx context.Context, tenantID, id, status, approverID, approverName, reason string) error {
	for i := range f.adjs {
		if f.adjs[i].ID == id {
			f.adjs[i].Status = status
			f.adjs[i].ApprovedBy = approverID
		}
	}
	return nil
}
func (f *fakePeriodRepo) ApprovedReversalCents(ctx context.Context, tenantID, documentID, originalAdjustmentID string) (int64, error) {
	var sum int64
	for _, a := range f.adjs {
		if a.Status == "rechazado" {
			continue
		}
		if originalAdjustmentID != "" && a.OriginalAdjustmentID == originalAdjustmentID {
			sum += a.AmountCents
		}
		if originalAdjustmentID == "" && a.DocumentID == documentID && a.Kind == rec.AdjustmentReversal {
			sum += a.AmountCents
		}
	}
	return sum, nil
}
func (f *fakePeriodRepo) GetDocument(ctx context.Context, tenantID, id string) (*rec.Document, error) {
	return f.doc, nil
}
func (f *fakePeriodRepo) GetBatch(ctx context.Context, tenantID, id string) (*rec.Batch, error) {
	return f.batch, nil
}
func (f *fakePeriodRepo) CreateAnnualClose(ctx context.Context, ac *rec.AnnualClose) error {
	if f.annual == nil {
		f.annual = map[int]*rec.AnnualClose{}
	}
	f.annual[ac.Year] = ac
	return nil
}
func (f *fakePeriodRepo) GetAnnualClose(ctx context.Context, tenantID string, year int) (*rec.AnnualClose, error) {
	if ac, ok := f.annual[year]; ok {
		return ac, nil
	}
	return nil, shared.ErrNotFound
}

func contadorActor() appreconciliation.Actor {
	return appreconciliation.Actor{ID: "u1", TenantID: "t1", Name: "Conta", Role: "contador"}
}

func TestPeriodCloseBloqueaExtemporaneoPendienteYArrastra(t *testing.T) {
	repo := &fakePeriodRepo{
		periods:  []rec.AccountingPeriod{{ID: "p11", TenantID: "t1", PeriodYear: 2026, PeriodMonth: 11, Status: "abierto"}},
		stats:    map[string]rec.PeriodStats{"2026-11": {BatchesTotal: 1, BatchesClosed: 1, ApprovalPending: 2, ExtemporaneousPending: 2}},
		balances: map[string][]rec.PeriodBalance{},
	}
	svc := appreconciliation.PeriodService{Repo: repo}
	if _, err := svc.Close(context.Background(), contadorActor(), "p11", "", false); err == nil || !strings.Contains(err.Error(), "aprobación pendiente") {
		t.Fatalf("extemporáneo pendiente debe bloquear cierre: %v", err)
	}
	// Ya decididos: marzo/julio aprobados como ajuste separado, duplicado fuera.
	repo.stats["2026-11"] = rec.PeriodStats{BatchesTotal: 1, BatchesClosed: 1, ExtemporaneousApproved: 2, ExtemporaneousCents: 30000, NormalDocsCents: 100000, Duplicates: 1}
	rep, err := svc.Close(context.Background(), contadorActor(), "p11", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if rep.NextPeriod == nil || rep.NextPeriod.PeriodMonth != 12 {
		t.Fatalf("debe abrir diciembre: %+v", rep.NextPeriod)
	}
	opening := repo.balances[rep.NextPeriod.ID]
	found := false
	for _, b := range opening {
		if b.AccountKey == "banco" && b.OpeningCents == 75000 {
			found = true
		}
		if b.AccountKey == "gastos_acumulados_ejercicio" && b.OpeningCents != 130000 {
			t.Fatalf("gasto acumulado inicial dic = %d, quiero 130000 (normal+ajustes)", b.OpeningCents)
		}
	}
	if !found {
		t.Fatalf("banco dic debe abrir con final nov 75000: %+v", opening)
	}
	if _, err := svc.Close(context.Background(), contadorActor(), "p11", "", false); err == nil {
		t.Fatal("cerrar dos veces debe fallar")
	}
}

func TestPeriodOpenNoSaltaMesNiReopenFueraDeSecuencia(t *testing.T) {
	repo := &fakePeriodRepo{periods: []rec.AccountingPeriod{
		{ID: "p10", PeriodYear: 2026, PeriodMonth: 10, Status: "cerrado"},
		{ID: "p11", PeriodYear: 2026, PeriodMonth: 11, Status: "cerrado"},
	}, balances: map[string][]rec.PeriodBalance{}}
	svc := appreconciliation.PeriodService{Repo: repo}
	if _, err := svc.Open(context.Background(), contadorActor(), 2027, 2); err == nil {
		t.Fatal("abrir saltando meses debe fallar")
	}
	if _, err := svc.Reopen(context.Background(), contadorActor(), "p10", "error"); err == nil {
		t.Fatal("reabrir octubre con noviembre cerrado debe fallar")
	}
	if _, err := svc.Reopen(context.Background(), contadorActor(), "p11", ""); err == nil {
		t.Fatal("reapertura sin motivo debe fallar")
	}
}

func TestReversalParcialSegregacionYExceso(t *testing.T) {
	repo := &fakePeriodRepo{
		periods:  []rec.AccountingPeriod{{ID: "p11", PeriodYear: 2026, PeriodMonth: 11, Status: "abierto"}},
		doc:      &rec.Document{ID: "d1", BatchID: "b1", TotalCents: 10000, CreditableIVACents: 1379, Status: "conciliado", AccountingPeriodYear: 2026, AccountingPeriodMonth: 3},
		batch:    &rec.Batch{ID: "b1", PeriodYear: 2026, PeriodMonth: 3, Status: "cerrado"},
		balances: map[string][]rec.PeriodBalance{},
	}
	svc := appreconciliation.PeriodService{Repo: repo}
	// Sin periodo destino (año/mes en cero, como mandaba el front) se rechaza.
	if _, err := svc.CreateReversal(context.Background(), contadorActor(), "d1", 0, 0, 4000, 0, "sin periodo", ""); err == nil {
		t.Fatal("reverso sin periodo abierto destino debe fallar")
	}
	adj, err := svc.CreateReversal(context.Background(), contadorActor(), "d1", 2026, 11, 4000, 0, "monto mal capturado", "")
	if err != nil {
		t.Fatal(err)
	}
	if adj.OriginMonth != 3 || adj.TargetMonth != 11 || adj.SignedEffectCents() != -4000 {
		t.Fatalf("reverso trazable origen/destino: %+v", adj)
	}
	if _, err := svc.DecideReversal(context.Background(), contadorActor(), adj.ID, true, "ok"); !errors.Is(err, shared.ErrForbidden) {
		t.Fatalf("contador no decide reversos: %v", err)
	}
	otroContador := appreconciliation.Actor{ID: "u9", TenantID: "t1", Name: "Conta2", Role: "contador"}
	if _, err := svc.DecideReversal(context.Background(), otroContador, adj.ID, true, "ok"); !errors.Is(err, shared.ErrForbidden) {
		t.Fatalf("otro contador tampoco decide reversos: %v", err)
	}
	other := appreconciliation.Actor{ID: "u2", TenantID: "t1", Name: "Admin", Role: "admin"}
	if _, err := svc.DecideReversal(context.Background(), other, adj.ID, true, "revisado contra original"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateReversal(context.Background(), contadorActor(), "d1", 2026, 11, 7000, 0, "otro", ""); err == nil {
		t.Fatal("reversos parciales no pueden exceder el original")
	}
}

func TestAnnualCloseExigeDiciembreCerrado(t *testing.T) {
	repo := &fakePeriodRepo{periods: []rec.AccountingPeriod{
		{ID: "p12", PeriodYear: 2026, PeriodMonth: 12, Status: "abierto"},
	}, balances: map[string][]rec.PeriodBalance{}}
	svc := appreconciliation.PeriodService{Repo: repo}
	if _, err := svc.AnnualClose(context.Background(), contadorActor(), 2026, "fin de ejercicio"); err == nil {
		t.Fatal("cierre anual con diciembre abierto debe fallar")
	}
	repo.periods[0].Status = "cerrado"
	repo.balances["p12"] = []rec.PeriodBalance{
		{AccountKey: "banco", OpeningCents: 50000, MovementsCents: 10000},
		{AccountKey: "gastos_acumulados_ejercicio", OpeningCents: 900000, MovementsCents: 100000},
	}
	ac, err := svc.AnnualClose(context.Background(), contadorActor(), 2026, "fin de ejercicio")
	if err != nil {
		t.Fatal(err)
	}
	if ac.NextPeriod == nil || ac.NextPeriod.PeriodYear != 2027 || ac.NextPeriod.PeriodMonth != 1 {
		t.Fatalf("enero siguiente: %+v", ac.NextPeriod)
	}
	for _, b := range ac.Balances {
		if b.AccountKey == "banco" && b.OpeningCents != 60000 {
			t.Fatalf("banco enero = %d", b.OpeningCents)
		}
		if b.AccountKey == "gastos_acumulados_ejercicio" && b.OpeningCents != 0 {
			t.Fatalf("gasto acumulado enero debe reiniciar: %d", b.OpeningCents)
		}
	}
}

// El IVA del reverso lo deriva el servidor del acreditable guardado,
// proporcional al importe; el valor que mande el cliente se ignora.
func TestReversalIVADerivadoNoDelCliente(t *testing.T) {
	repo := &fakePeriodRepo{
		periods:  []rec.AccountingPeriod{{ID: "p11", PeriodYear: 2026, PeriodMonth: 11, Status: "abierto"}},
		doc:      &rec.Document{ID: "d1", BatchID: "b1", TotalCents: 10000, CreditableIVACents: 1379, Status: "conciliado", AccountingPeriodYear: 2026, AccountingPeriodMonth: 3},
		batch:    &rec.Batch{ID: "b1", PeriodYear: 2026, PeriodMonth: 3, Status: "cerrado"},
		balances: map[string][]rec.PeriodBalance{},
	}
	svc := appreconciliation.PeriodService{Repo: repo}
	adj, err := svc.CreateReversal(context.Background(), contadorActor(), "d1", 2026, 11, 4000, 9999, "monto mal capturado", "")
	if err != nil {
		t.Fatal(err)
	}
	if adj.IVACents != 552 {
		t.Fatalf("IVA derivado = %d, quiero 552 (1379 x 4000/10000), no el del cliente", adj.IVACents)
	}
}
