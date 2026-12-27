package integration

// Carreras fondos/cierre/lote (P1): validación defensiva local/demo.
// Corre solo con TEST_DATABASE_URL contra una base de prueba con las
// migraciones aplicadas (incluida 000020); crea y borra sus propios
// tenants. Sin 000020 la primera prueba reproduce el hueco: una
// escritura confirma dentro de un periodo ya cerrado.

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	app "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/infrastructure/postgres"

	"github.com/jackc/pgx/v5/pgxpool"
)

type carreraSeed struct {
	tenantID, fundingID, batchID, periodID string
}

func carreraPool(t *testing.T) (*pgxpool.Pool, context.Context) {
	t.Helper()
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL no definido")
	}
	ctx := context.Background()
	pool, err := postgres.NewPool(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool, ctx
}

// seedCarrera: tenant + anticipo $1,000 de Luis + lote y periodo
// 2026-12 abiertos. Limpieza: reabrir primero (los guards bloquean
// borrar hijos de lote/periodo cerrado), luego borrar en orden FK.
func seedCarrera(t *testing.T, pool *pgxpool.Pool, ctx context.Context) carreraSeed {
	t.Helper()
	var s carreraSeed
	if err := pool.QueryRow(ctx, `INSERT INTO tenants(id,name,rfc) VALUES(gen_random_uuid(),'Carrera P1','P1C' || substr(md5(random()::text),1,9)) RETURNING id`).Scan(&s.tenantID); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO funding_sources(id,tenant_id,name,type,bank,last4,currency,opening_balance_cents,fixed_fund_cents,credit_limit_cents,responsible_name,active) VALUES(gen_random_uuid(),$1,'Anticipo carrera','anticipo','','','MXN',100000,0,0,'Luis',true) RETURNING id`, s.tenantID).Scan(&s.fundingID); err != nil {
		t.Fatalf("seed funding: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO batches(id,tenant_id,funding_source_id,folio,period_year,period_month) VALUES(gen_random_uuid(),$1,$2,'LOT-CARRERA-' || substr(md5(random()::text),1,6),2026,12) RETURNING id`, s.tenantID, s.fundingID).Scan(&s.batchID); err != nil {
		t.Fatalf("seed batch: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO accounting_periods(id,tenant_id,period_year,period_month) VALUES(gen_random_uuid(),$1,2026,12) RETURNING id`, s.tenantID).Scan(&s.periodID); err != nil {
		t.Fatalf("seed period: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `UPDATE accounting_periods SET status='abierto' WHERE tenant_id=$1`, s.tenantID)
		_, _ = pool.Exec(ctx, `UPDATE batches SET status='abierto' WHERE tenant_id=$1`, s.tenantID)
		for _, tbl := range []string{"duplicate_reviews", "period_adjustments", "document_findings", "matches", "bank_transactions", "bank_statements", "documents", "period_balances", "annual_closes", "accounting_periods", "batches", "funding_sources", "tenants"} {
			if tbl == "tenants" {
				_, _ = pool.Exec(ctx, `DELETE FROM tenants WHERE id=$1`, s.tenantID)
			} else {
				_, _ = pool.Exec(ctx, `DELETE FROM `+tbl+` WHERE tenant_id=$1`, s.tenantID)
			}
		}
	})
	return s
}

func TestCierreCarreraGuard(t *testing.T) {
	pool, ctx := carreraPool(t)
	s := seedCarrera(t, pool, ctx)
	insertDoc := `INSERT INTO documents(id,tenant_id,batch_id,kind,status,total_cents)
		VALUES(gen_random_uuid(),$1,$2,'manual','validado',60000)`

	// 1) Escritura primero: el cierre del periodo espera (lock_timeout)
	//    y NO confirma encima; el periodo sigue abierto.
	txA, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := txA.Exec(ctx, insertDoc, s.tenantID, s.batchID); err != nil {
		t.Fatalf("insert en periodo abierto: %v", err)
	}
	txB, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := txB.Exec(ctx, `SET LOCAL lock_timeout='800ms'`); err != nil {
		t.Fatal(err)
	}
	if _, err := txB.Exec(ctx, `UPDATE accounting_periods SET status='cerrado' WHERE id=$1`, s.periodID); err == nil {
		t.Fatal("el cierre confirmó encima de una escritura en curso: falta FOR SHARE (migración 000020)")
	}
	_ = txB.Rollback(ctx)
	if err := txA.Commit(ctx); err != nil {
		t.Fatalf("commit de la escritura previa al cierre: %v", err)
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM accounting_periods WHERE id=$1`, s.periodID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "abierto" {
		t.Fatalf("periodo=%s, se esperaba abierto (el cierre debió esperar)", status)
	}

	// 2) Cierre primero sin confirmar: la escritura espera y, al
	//    confirmar el cierre, se rechaza con PERIODO_CERRADO.
	txB, err = pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := txB.Exec(ctx, `UPDATE accounting_periods SET status='cerrado' WHERE id=$1`, s.periodID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		tx, err := pool.Begin(ctx)
		if err != nil {
			done <- err
			return
		}
		defer tx.Rollback(ctx)
		_, err = tx.Exec(ctx, insertDoc, s.tenantID, s.batchID)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("la escritura no esperó al cierre en curso: %v", err)
	case <-time.After(400 * time.Millisecond):
	}
	if err := txB.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil || !strings.Contains(err.Error(), "PERIODO_CERRADO") {
		t.Fatalf("se esperaba PERIODO_CERRADO, llegó: %v", err)
	}
	// Ajuste (reverso) contra el periodo cerrado: tampoco entra.
	var docID string
	if err := pool.QueryRow(ctx, `SELECT id FROM documents WHERE tenant_id=$1 LIMIT 1`, s.tenantID).Scan(&docID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO period_adjustments(id,tenant_id,document_id,kind,status,origin_year,origin_month,target_year,target_month,amount_cents,reason)
		VALUES(gen_random_uuid(),$1,$2,'reverso','pendiente',2026,12,2026,12,100,'prueba carrera')`, s.tenantID, docID); err == nil || !strings.Contains(err.Error(), "PERIODO_CERRADO") {
		t.Fatalf("se esperaba PERIODO_CERRADO en ajuste, llegó: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE accounting_periods SET status='abierto' WHERE id=$1`, s.periodID); err != nil {
		t.Fatal(err)
	}

	// 3) Lote cerrado: ningún hijo entra ni sale moviéndolo a otro lote.
	if _, err := pool.Exec(ctx, `UPDATE batches SET status='cerrado' WHERE id=$1`, s.batchID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, insertDoc, s.tenantID, s.batchID); err == nil || !strings.Contains(err.Error(), "LOTE_CERRADO") {
		t.Fatalf("se esperaba LOTE_CERRADO, llegó: %v", err)
	}
	var otherBatch string
	if err := pool.QueryRow(ctx, `INSERT INTO batches(id,tenant_id,funding_source_id,folio,period_year,period_month) VALUES(gen_random_uuid(),$1,$2,'LOT-CARRERA-OTRO-' || substr(md5(random()::text),1,6),2026,12) RETURNING id`, s.tenantID, s.fundingID).Scan(&otherBatch); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE documents SET batch_id=$1 WHERE id=$2`, otherBatch, docID); err == nil || !strings.Contains(err.Error(), "LOTE_CERRADO") {
		t.Fatalf("mover fuera del lote cerrado debió bloquearse con LOTE_CERRADO, llegó: %v", err)
	}
}

// Fondos: anticipo $1,000, dos capturas simultáneas de $600. Con el
// candado por fuente solo una valida; la otra queda en Requiere
// revisión por sin fondos y comprobado nunca pasa de $600.
func TestFondosCarreraCapturaSimultanea(t *testing.T) {
	pool, ctx := carreraPool(t)
	s := seedCarrera(t, pool, ctx)
	repo := postgres.ReconciliationRepo{Pool: pool}
	svc := app.IngestionService{Repo: repo}
	actor := app.Actor{ID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", Name: "Luis", TenantID: s.tenantID, Role: "digitalizador"}
	issued := "2026-12-10"
	var wg sync.WaitGroup
	results := make([]*rec.Document, 2)
	errs := make([]error, 2)
	for i, folio := range []string{"CARRERA-A", "CARRERA-B"} {
		wg.Add(1)
		go func(i int, folio string) {
			defer wg.Done()
			d := &rec.Document{
				BatchID: s.batchID, FundingSourceID: s.fundingID, Kind: "manual",
				IssuerName: "Proveedor " + folio, Folio: folio, IssuedAt: &issued,
				SubtotalCents: 60000, TotalCents: 60000, Currency: "MXN",
				ResponsibleName: "Luis", Category: "operacion",
			}
			results[i], errs[i] = svc.CreateManual(ctx, actor, d)
		}(i, folio)
	}
	wg.Wait()
	validado, revision := 0, 0
	for i := range results {
		if errs[i] != nil {
			t.Fatalf("captura %d error inesperado: %v", i, errs[i])
		}
		switch results[i].Status {
		case "validado":
			validado++
		case "requiere_revision":
			revision++
			if !strings.Contains(results[i].ReviewReason, "Sin fondos") {
				t.Fatalf("motivo de revisión sin fondos esperado, llegó: %s", results[i].ReviewReason)
			}
		default:
			t.Fatalf("estado inesperado: %s", results[i].Status)
		}
	}
	if validado != 1 || revision != 1 {
		t.Fatalf("validado=%d revision=%d, se esperaba 1 y 1 (sin candado serían 2 validados)", validado, revision)
	}
	src, err := repo.GetFunding(ctx, s.tenantID, s.fundingID)
	if err != nil {
		t.Fatal(err)
	}
	if src.ComprobadoCents != 60000 {
		t.Fatalf("comprobado=%d, se esperaba 60000", src.ComprobadoCents)
	}
}

// Lote: doble cierre simultáneo, gana uno y el otro recibe conflicto.
func TestLoteDobleCierreSimultaneo(t *testing.T) {
	pool, ctx := carreraPool(t)
	s := seedCarrera(t, pool, ctx)
	if _, err := pool.Exec(ctx, `INSERT INTO documents(id,tenant_id,batch_id,kind,status,total_cents,approval_status,funding_source_id)
		VALUES(gen_random_uuid(),$1,$2,'manual','validado',10000,'aprobado',$3)`, s.tenantID, s.batchID, s.fundingID); err != nil {
		t.Fatal(err)
	}
	svc := app.BatchService{Repo: postgres.ReconciliationRepo{Pool: pool}}
	actor := app.Actor{ID: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb", Name: "Contador", TenantID: s.tenantID, Role: "contador"}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = svc.Close(ctx, actor, s.batchID, "cierre de prueba carrera", true)
		}(i)
	}
	wg.Wait()
	ok, conflicto := 0, 0
	for _, err := range errs {
		if err == nil {
			ok++
		} else if strings.Contains(err.Error(), "ya está cerrado") {
			conflicto++
		} else {
			t.Fatalf("error inesperado en doble cierre: %v", err)
		}
	}
	if ok != 1 || conflicto != 1 {
		t.Fatalf("ok=%d conflicto=%d, se esperaba 1 y 1", ok, conflicto)
	}
	// Reabrir dos veces: la segunda también es conflicto condicional.
	if _, err := svc.Reopen(ctx, actor, s.batchID, "reapertura de prueba"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Reopen(ctx, actor, s.batchID, "otra reapertura"); err == nil || !strings.Contains(err.Error(), "no está cerrado") {
		t.Fatalf("se esperaba conflicto 'no está cerrado', llegó: %v", err)
	}
}

// Periodo: el cierre recalcula dentro de la tx. Una escritura que
// reabre el lote sin confirmar hace esperar al cierre; al confirmar,
// el recuento ve el lote abierto y el cierre aborta sin guardar nada.
// Después: cierre ok, Review no resucita, reapertura en orden inverso.
func TestPeriodoCierreRecuentoEnTx(t *testing.T) {
	pool, ctx := carreraPool(t)
	s := seedCarrera(t, pool, ctx)
	if _, err := pool.Exec(ctx, `UPDATE batches SET status='cerrado' WHERE id=$1`, s.batchID); err != nil {
		t.Fatal(err)
	}
	svc := app.PeriodService{Repo: postgres.ReconciliationRepo{Pool: pool}}
	actor := app.Actor{ID: "cccccccc-cccc-4ccc-8ccc-cccccccccccc", Name: "Contador", TenantID: s.tenantID, Role: "contador"}

	txW, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := txW.Exec(ctx, `UPDATE batches SET status='abierto' WHERE id=$1`, s.batchID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := svc.Close(ctx, actor, s.periodID, "cierre de prueba carrera", true)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("el cierre no esperó a la escritura en curso: %v", err)
	case <-time.After(500 * time.Millisecond):
	}
	if err := txW.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil || !strings.Contains(err.Error(), "sin cerrar") {
		t.Fatalf("el recuento debió abortar por lote abierto, llegó: %v", err)
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM accounting_periods WHERE id=$1`, s.periodID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status == "cerrado" {
		t.Fatal("el periodo quedó cerrado pese al bloqueo del recuento")
	}

	// Cerrar lote y periodo: ahora sí, y Review no lo resucita.
	if _, err := pool.Exec(ctx, `UPDATE batches SET status='cerrado' WHERE id=$1`, s.batchID); err != nil {
		t.Fatal(err)
	}
	rep, err := svc.Close(ctx, actor, s.periodID, "cierre de prueba carrera", true)
	if err != nil {
		t.Fatalf("cierre válido rechazado: %v", err)
	}
	if rep.NextPeriod == nil {
		t.Fatal("el cierre no abrió el periodo siguiente")
	}
	if _, err := svc.Review(ctx, actor, s.periodID); err == nil || !strings.Contains(err.Error(), "ya está cerrado") {
		t.Fatalf("Review sobre cerrado debió dar conflicto, llegó: %v", err)
	}
	if _, err := svc.Close(ctx, actor, s.periodID, "otro cierre", true); err == nil || !strings.Contains(err.Error(), "ya está cerrado") {
		t.Fatalf("doble cierre de periodo debió dar conflicto, llegó: %v", err)
	}
	// Cerrar el siguiente y tratar de reabrir el primero: orden inverso.
	nextID := rep.NextPeriod.ID
	if _, err := svc.Close(ctx, actor, nextID, "cierre siguiente de prueba", true); err != nil {
		t.Fatalf("cierre del siguiente rechazado: %v", err)
	}
	if _, err := svc.Reopen(ctx, actor, s.periodID, "reapertura de prueba"); err == nil || !strings.Contains(err.Error(), "orden inverso") {
		t.Fatalf("reabrir con siguiente cerrado debió dar conflicto de orden, llegó: %v", err)
	}
	if _, err := svc.Reopen(ctx, actor, nextID, "reapertura siguiente de prueba"); err != nil {
		t.Fatalf("reabrir el siguiente rechazado: %v", err)
	}
	if _, err := svc.Reopen(ctx, actor, s.periodID, "reapertura de prueba"); err != nil {
		t.Fatalf("reabrir el primero tras el siguiente rechazado: %v", err)
	}
}
