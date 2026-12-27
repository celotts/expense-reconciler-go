package reconciliation

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
	"expense-reconciler-go/internal/infrastructure/security"
)

// PeriodService: cierre mensual por empresa. Reglas generales, sin casos
// por mes: cualquier documento anterior al periodo donde se procesa es
// extemporáneo; cualquier periodo cerrado es inmutable; los saldos se
// arrastran inicial(N+1)=final(N); el gasto normal del mes empieza en cero
// y el acumulado del ejercicio se reinicia en enero.
type PeriodService struct {
	Repo  rec.Repository
	Audit AuditFunc
	Now   func() time.Time
}

func (s PeriodService) audit(ctx context.Context, a Actor, action, summary string) {
	if s.Audit != nil {
		s.Audit(ctx, a.TenantID, a.ID, a.Name, action, summary)
	}
}
func (s PeriodService) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// requireAdminDecision: la decisión de aprobaciones (gasto extemporáneo
// o sin fondos, «no es duplicado», reverso y la bandeja) es solo del
// administrador, responsable de la decisión. Contador/aprobador/
// digitalizador/lectura reciben 403 en español; la ruta además audita
// el intento rechazado (RequireRoleAudited).
func requireAdminDecision(a Actor, accion string) error {
	if a.Role != "admin" {
		return shared.Forbidden("solo el administrador puede " + accion + "; tu rol no decide aprobaciones")
	}
	return nil
}

func requireContador(a Actor, accion string) error {
	if a.Role != "admin" && a.Role != "contador" {
		return shared.Validation("solo contador o administrador puede " + accion + "; tu rol puede consultar el periodo y cargar comprobantes")
	}
	return nil
}

// Open crea el primer periodo o el siguiente en secuencia. No se salta mes:
// si ya hay periodos, el nuevo debe ser el inmediato siguiente al último, y
// ese último debe estar cerrado (al cerrar se abre solo el siguiente).
func (s PeriodService) Open(ctx context.Context, a Actor, year, month int) (*rec.AccountingPeriod, error) {
	if err := requireContador(a, "abrir un periodo de conciliación"); err != nil {
		return nil, err
	}
	if !rec.ValidPeriod(year, month) {
		return nil, shared.Validation("el periodo no es válido: revisa año y mes")
	}
	now := s.now()
	if year > now.Year()+1 || (year == now.Year()+1 && month > 1) {
		return nil, shared.Validation("no se abre un periodo tan adelante; abre el mes que sigue en secuencia")
	}
	if existing, err := s.Repo.GetAccountingPeriodByYearMonth(ctx, a.TenantID, year, month); err == nil && existing != nil {
		return nil, shared.Conflict(fmt.Sprintf("el periodo %s ya existe y está %s", existing.Label, existing.Status))
	} else if err != nil && !errors.Is(err, shared.ErrNotFound) {
		return nil, err
	}
	periods, err := s.Repo.ListAccountingPeriods(ctx, a.TenantID)
	if err != nil {
		return nil, err
	}
	if len(periods) > 0 {
		last := periods[len(periods)-1]
		ny, nm := rec.NextPeriod(last.PeriodYear, last.PeriodMonth)
		if year != ny || month != nm {
			return nil, shared.Validation(fmt.Sprintf("no se salta mes: el último periodo es %s y el siguiente en secuencia es %s", last.Label, rec.PeriodLabel(ny, nm)))
		}
		if last.Status != rec.PeriodClosed {
			return nil, shared.Conflict(fmt.Sprintf("primero cierra %s; al cerrarlo se abre solo %s con los saldos arrastrados", last.Label, rec.PeriodLabel(ny, nm)))
		}
	}
	p := &rec.AccountingPeriod{ID: security.NewID(), TenantID: a.TenantID, PeriodYear: year, PeriodMonth: month,
		Status: rec.PeriodOpen, OpenedBy: a.ID}
	if err := s.Repo.CreateAccountingPeriod(ctx, p); err != nil {
		return nil, err
	}
	// Apertura manual tras cierre: saldos iniciales = finales anteriores.
	if len(periods) > 0 {
		if prevBalances, err := s.Repo.ListPeriodBalances(ctx, a.TenantID, periods[len(periods)-1].ID); err == nil && len(prevBalances) > 0 {
			opening := rec.OpeningFromPrevious(prevBalances, year, month)
			// Se guardan como apertura provisional del nuevo periodo reusando
			// el cierre transaccional no aplica; se persisten vía balances
			// del propio periodo en el reporte al cerrar. La apertura queda
			// en auditoría con el total arrastrado.
			var total int64
			for _, b := range opening {
				total += b.OpeningCents
			}
			s.audit(ctx, a, "periodo_abierto", fmt.Sprintf("%s abrió el periodo %s con saldos arrastrados del cierre anterior.", a.Name, rec.PeriodLabel(year, month)))
			_ = total
		}
	} else {
		s.audit(ctx, a, "periodo_abierto", fmt.Sprintf("%s abrió el primer periodo de conciliación %s.", a.Name, rec.PeriodLabel(year, month)))
	}
	return s.Repo.GetAccountingPeriod(ctx, a.TenantID, p.ID)
}

func (s PeriodService) List(ctx context.Context, a Actor) ([]rec.AccountingPeriod, error) {
	return s.Repo.ListAccountingPeriods(ctx, a.TenantID)
}

// balancesFor arma las líneas de saldo del periodo: por fuente (banco/caja/
// tarjeta), proveedores, IVA, tránsito y gasto acumulado del ejercicio.
// Apertura: cierre anterior si existe; si no, la del primer lote/fuente.
func (s PeriodService) balancesFor(ctx context.Context, a Actor, p *rec.AccountingPeriod, stats *rec.PeriodStats) ([]rec.PeriodBalance, error) {
	sources, err := s.Repo.PeriodSourceBalances(ctx, a.TenantID, p.PeriodYear, p.PeriodMonth)
	if err != nil {
		return nil, err
	}
	py, pm := rec.PrevPeriod(p.PeriodYear, p.PeriodMonth)
	var prevBalances []rec.PeriodBalance
	if prev, err := s.Repo.GetAccountingPeriodByYearMonth(ctx, a.TenantID, py, pm); err == nil && prev != nil {
		prevBalances, _ = s.Repo.ListPeriodBalances(ctx, a.TenantID, prev.ID)
	}
	return balancesFrom(sources, prevBalances, stats, p.PeriodYear, p.PeriodMonth), nil
}

// balancesFrom arma los saldos desde datos ya leídos: la misma función
// sirve para la pantalla (Report) y para el recuento dentro de la tx de
// cierre, sin una segunda copia de la regla que se desincronice.
func balancesFrom(sources, prevBalances []rec.PeriodBalance, stats *rec.PeriodStats, year, month int) []rec.PeriodBalance {
	var prevOpening map[string]rec.PeriodBalance
	if len(prevBalances) > 0 {
		prevOpening = map[string]rec.PeriodBalance{}
		for _, b := range rec.OpeningFromPrevious(prevBalances, year, month) {
			prevOpening[b.AccountKey+"|"+b.FundingSourceID+"|"+b.Currency] = b
		}
	}
	out := []rec.PeriodBalance{}
	seen := map[string]bool{}
	for _, b := range sources {
		key := b.AccountKey + "|" + b.FundingSourceID + "|" + b.Currency
		seen[key] = true
		if prev, ok := prevOpening[key]; ok {
			b.OpeningCents = prev.OpeningCents
			b.Note = "Saldo inicial arrastrado del cierre anterior; movimientos del mes según banco/caja."
		} else {
			b.Note = "Saldo inicial del primer lote del periodo o de la fuente; movimientos del mes según banco/caja."
		}
		b.ClosingCents = b.ComputedClosing()
		out = append(out, b)
	}
	// Cuentas que se arrastran aunque no haya fuente/lote este mes.
	extra := []rec.PeriodBalance{
		{AccountKey: "proveedores_por_pagar", AccountLabel: "Proveedores por pagar (PPD sin complemento)", Currency: "MXN",
			MovementsCents: stats.PayablesCents, Note: "Obligación por facturas PPD aún sin complemento de pago; al pagarse baja y el IVA pasa a acreditable."},
		{AccountKey: "iva_acreditable", AccountLabel: "IVA acreditable del periodo", Currency: "MXN",
			MovementsCents: stats.CreditableIVACents + stats.ReversalIVACents, Note: "IVA de comprobantes validados/conciliados menos reversos aprobados; en PPD solo al pagarse y con complemento."},
		{AccountKey: "iva_por_acreditar", AccountLabel: "IVA por acreditar (PPD sin REP)", Currency: "MXN",
			MovementsCents: stats.PendingCreditableIVACents, Note: "IVA de facturas PPD deducibles aún sin complemento de pago (REP): no se acredita hasta pagarse y ligarse el REP."},
		{AccountKey: "iva_no_acreditable", AccountLabel: "IVA no acreditable del periodo", Currency: "MXN",
			MovementsCents: stats.NonCreditableIVACents, Note: "IVA que no se acredita; forma parte del costo o gasto no deducible según el contador."},
		{AccountKey: "partidas_transito_banco", AccountLabel: "Partidas en tránsito · banco sin comprobante", Currency: "MXN",
			MovementsCents: stats.UnmatchedTxnsCents, Note: "Movimientos sin conciliar: se arrastran explicados, no se borran al cerrar."},
		{AccountKey: "partidas_transito_comprobantes", AccountLabel: "Partidas en tránsito · comprobantes sin cargo", Currency: "MXN",
			MovementsCents: stats.UnmatchedDocsCents, Note: "Comprobantes sin cargo bancario todavía: se arrastran explicados al mes siguiente."},
		{AccountKey: "gastos_acumulados_ejercicio", AccountLabel: "Gasto acumulado del ejercicio (solo gastos, no utilidad)", Currency: "MXN",
			MovementsCents: stats.NormalDocsCents, AdjustmentsCents: stats.ExtemporaneousCents + stats.ReversalsCents,
			Note: "Gasto normal del mes en movimientos; ajustes extemporáneos aprobados separados. Se reinicia en enero."},
	}
	for _, b := range extra {
		key := b.AccountKey + "|" + b.FundingSourceID + "|" + b.Currency
		if prev, ok := prevOpening[key]; ok {
			// IVA del periodo y tránsito son flujo/foto del mes: su apertura
			// informativa es el cierre anterior solo en cuentas de saldo.
			switch b.AccountKey {
			case "proveedores_por_pagar", "gastos_acumulados_ejercicio":
				b.OpeningCents = prev.OpeningCents
			}
		}
		b.ClosingCents = b.ComputedClosing()
		out = append(out, b)
		seen[key] = true
	}
	// Saldos anteriores de fuentes ya inactivas también se arrastran visibles.
	for key, prev := range prevOpening {
		if !seen[key] && prev.OpeningCents != 0 {
			prev.MovementsCents, prev.AdjustmentsCents = 0, 0
			prev.ClosingCents = prev.OpeningCents
			prev.Note = "Saldo arrastrado sin movimiento este mes."
			out = append(out, prev)
		}
	}
	return out
}

func (s PeriodService) Report(ctx context.Context, a Actor, id string) (*rec.PeriodCloseReport, error) {
	p, err := s.Repo.GetAccountingPeriod(ctx, a.TenantID, id)
	if err != nil {
		return nil, err
	}
	stats, err := s.Repo.PeriodStats(ctx, a.TenantID, p.PeriodYear, p.PeriodMonth)
	if err != nil {
		return nil, err
	}
	items, blockers, warnings := rec.EvaluatePeriodClose(*stats)
	var balances []rec.PeriodBalance
	if p.Status == rec.PeriodClosed {
		balances, err = s.Repo.ListPeriodBalances(ctx, a.TenantID, p.ID)
		if err != nil {
			return nil, err
		}
		if len(balances) == 0 {
			balances, err = s.balancesFor(ctx, a, p, stats)
			if err != nil {
				return nil, err
			}
		}
	} else {
		balances, err = s.balancesFor(ctx, a, p, stats)
		if err != nil {
			return nil, err
		}
	}
	rep := &rec.PeriodCloseReport{Period: *p, Stats: *stats, Checklist: items,
		Blockers: blockers, Warnings: warnings, Balances: balances,
		CanClose:       p.Status != rec.PeriodClosed && len(blockers) == 0 && len(warnings) == 0,
		CanCloseWithOK: p.Status != rec.PeriodClosed && len(blockers) == 0}
	ny, nm := rec.NextPeriod(p.PeriodYear, p.PeriodMonth)
	if next, err := s.Repo.GetAccountingPeriodByYearMonth(ctx, a.TenantID, ny, nm); err == nil {
		rep.NextPeriod = next
	}
	rep.Explanation = fmt.Sprintf("Periodo %s (%s): saldo inicial arrastrado, movimientos normales del mes y ajustes extemporáneos aprobados van separados; saldo final = inicial + movimientos + ajustes. Al cerrar se abre %s con esos saldos finales como iniciales.",
		p.Label, p.Status, rec.PeriodLabel(ny, nm))
	if rep.Blockers == nil {
		rep.Blockers = []string{}
	}
	if rep.Warnings == nil {
		rep.Warnings = []string{}
	}
	return rep, nil
}

// Review pasa abierto -> en_revision (checklist). No bloquea captura por sí
// solo en esta versión; el bloqueo duro es al cerrar.
func (s PeriodService) Review(ctx context.Context, a Actor, id string) (*rec.PeriodCloseReport, error) {
	if err := requireContador(a, "poner un periodo en revisión de cierre"); err != nil {
		return nil, err
	}
	p, err := s.Repo.GetAccountingPeriod(ctx, a.TenantID, id)
	if err != nil {
		return nil, err
	}
	if p.Status == rec.PeriodClosed {
		return nil, shared.Conflict("ese periodo ya está cerrado")
	}
	// Condicional en el repo real: si el cierre confirmó en medio, no
	// resucita a en_revision; conflicto en español.
	type periodReviewer interface {
		ReviewAccountingPeriod(ctx context.Context, tenantID, id, actorID string) error
	}
	if repo, ok := s.Repo.(periodReviewer); ok {
		if err := repo.ReviewAccountingPeriod(ctx, a.TenantID, id, a.ID); err != nil {
			return nil, err
		}
	} else if err := s.Repo.UpdateAccountingPeriodStatus(ctx, a.TenantID, id, rec.PeriodInReview, "", a.ID); err != nil {
		return nil, err
	}
	s.audit(ctx, a, "periodo_en_revision", fmt.Sprintf("%s puso el periodo %s en revisión de cierre.", a.Name, p.Label))
	return s.Report(ctx, a, id)
}

// Close cierra en orden, con bloqueos que no se saltan y advertencias que
// exigen motivo. Abre el siguiente con saldos arrastrados en la misma
// transacción del repositorio.
func (s PeriodService) Close(ctx context.Context, a Actor, id, reason string, override bool) (*rec.PeriodCloseReport, error) {
	if err := requireContador(a, "cerrar un periodo de conciliación"); err != nil {
		return nil, err
	}
	p, err := s.Repo.GetAccountingPeriod(ctx, a.TenantID, id)
	if err != nil {
		return nil, err
	}
	if p.Status == rec.PeriodClosed {
		return nil, shared.Conflict("ese periodo ya está cerrado; no se cierra dos veces")
	}
	// Cierre en orden: el anterior, si existe como periodo, debe estar cerrado.
	py, pm := rec.PrevPeriod(p.PeriodYear, p.PeriodMonth)
	if prev, err := s.Repo.GetAccountingPeriodByYearMonth(ctx, a.TenantID, py, pm); err == nil && prev != nil && prev.Status != rec.PeriodClosed {
		return nil, shared.Validation(fmt.Sprintf("no se cierra fuera de orden: primero cierra %s, porque los saldos se arrastran en cadena", prev.Label))
	}
	rep, err := s.Report(ctx, a, id)
	if err != nil {
		return nil, err
	}
	if len(rep.Blockers) > 0 {
		return nil, shared.Validation("El periodo no se puede cerrar todavía: " + strings.Join(rep.Blockers, " "))
	}
	if len(rep.Warnings) > 0 && (!override || strings.TrimSpace(reason) == "") {
		return nil, shared.Validation("El periodo tiene advertencias (" + strings.Join(rep.Warnings, " ") + ") Para cerrar así, el contador confirma y escribe el motivo; las partidas en tránsito se arrastran explicadas.")
	}
	ny, nm := rec.NextPeriod(p.PeriodYear, p.PeriodMonth)
	next := &rec.AccountingPeriod{ID: security.NewID(), TenantID: a.TenantID, PeriodYear: ny, PeriodMonth: nm, Status: rec.PeriodOpen, OpenedBy: a.ID}
	// Cierre fail-closed con el repo real: el Report de arriba solo da
	// el error temprano para pantalla. El que manda es el recuento
	// dentro de la tx (periodo bloqueado): bloqueos/advertencias se
	// re-evalúan con la foto de la tx y se guardan esos saldos, no los
	// precalculados. Los fakes sin el método caen al cierre anterior.
	type periodCloserTx interface {
		CloseAccountingPeriodRecountTx(ctx context.Context, tenantID, periodID, actorID, reason string, next *rec.AccountingPeriod, recount rec.PeriodCloseRecount) (*rec.AccountingPeriod, *rec.PeriodStats, []rec.PeriodBalance, error)
	}
	var opened *rec.AccountingPeriod
	if repo, ok := s.Repo.(periodCloserTx); ok {
		var recountWarnings []string
		var recountStats *rec.PeriodStats
		var err error
		opened, recountStats, _, err = repo.CloseAccountingPeriodRecountTx(ctx, a.TenantID, id, a.ID, strings.TrimSpace(reason), next,
			func(stats *rec.PeriodStats, sources, prevBalances []rec.PeriodBalance) ([]rec.PeriodBalance, error) {
				_, blockers, warnings := rec.EvaluatePeriodClose(*stats)
				if len(blockers) > 0 {
					return nil, shared.Validation("El periodo no se puede cerrar todavía: " + strings.Join(blockers, " "))
				}
				if len(warnings) > 0 && (!override || strings.TrimSpace(reason) == "") {
					return nil, shared.Validation("El periodo tiene advertencias (" + strings.Join(warnings, " ") + ") Para cerrar así, el contador confirma y escribe el motivo; las partidas en tránsito se arrastran explicadas.")
				}
				recountWarnings, recountStats = warnings, stats
				return balancesFrom(sources, prevBalances, stats, p.PeriodYear, p.PeriodMonth), nil
			})
		if err != nil {
			return nil, err
		}
		rep.Stats, rep.Warnings = *recountStats, recountWarnings
	} else {
		nextOpening := rec.OpeningFromPrevious(rep.Balances, ny, nm)
		var err error
		opened, err = s.Repo.CloseAccountingPeriodTx(ctx, a.TenantID, id, a.ID, strings.TrimSpace(reason), rep.Balances, next, nextOpening)
		if err != nil {
			return nil, err
		}
	}
	summary := fmt.Sprintf("%s cerró el periodo %s y abrió %s con saldos arrastrados. Gasto normal %s, ajustes extemporáneos aprobados %s.",
		a.Name, p.Label, rec.PeriodLabel(ny, nm), shared.Cents(rep.Stats.NormalDocsCents), shared.Cents(rep.Stats.ExtemporaneousCents))
	if len(rep.Warnings) > 0 {
		summary += " Cierre con advertencias aceptadas: " + strings.Join(rep.Warnings, " ") + " Motivo: " + strings.TrimSpace(reason)
	} else if strings.TrimSpace(reason) != "" {
		summary += " Motivo: " + strings.TrimSpace(reason)
	}
	s.audit(ctx, a, "periodo_cerrado", summary)
	out, err := s.Report(ctx, a, id)
	if err != nil {
		return nil, err
	}
	out.NextPeriod = opened
	return out, nil
}

// Reopen es excepcional: solo el último cerrado de la cadena, con motivo.
// Si el siguiente ya cerró, primero se reabre ese, en orden inverso.
func (s PeriodService) Reopen(ctx context.Context, a Actor, id, reason string) (*rec.PeriodCloseReport, error) {
	if err := requireContador(a, "reabrir un periodo de conciliación"); err != nil {
		return nil, err
	}
	if strings.TrimSpace(reason) == "" {
		return nil, shared.Validation("escribe el motivo de la reapertura: reabrir un mes cerrado es excepcional, lo normal es registrar el ajuste en el periodo abierto")
	}
	p, err := s.Repo.GetAccountingPeriod(ctx, a.TenantID, id)
	if err != nil {
		return nil, err
	}
	if p.Status != rec.PeriodClosed {
		return nil, shared.Conflict("ese periodo no está cerrado")
	}
	if p.ClosedBy != "" && p.ClosedBy == a.ID {
		// Segregación suave: se permite en negocio chico, pero queda auditado
		// como reapertura por quien cerró. No se bloquea para no dejar al
		// único contador sin salida; el motivo es obligatorio.
	}
	ny, nm := rec.NextPeriod(p.PeriodYear, p.PeriodMonth)
	if next, err := s.Repo.GetAccountingPeriodByYearMonth(ctx, a.TenantID, ny, nm); err == nil && next != nil && next.Status == rec.PeriodClosed {
		return nil, shared.Conflict(fmt.Sprintf("no se reabre %s porque %s ya está cerrado; reabre primero el siguiente, en orden inverso, o registra el ajuste en el periodo abierto", p.Label, next.Label))
	}
	// Reapertura en tx con el repo real: sigue cerrado + siguiente no
	// cerrado, revisado con ambas filas bloqueadas. La revisión de
	// arriba solo da el error temprano.
	type periodReopenerTx interface {
		ReopenAccountingPeriodTx(ctx context.Context, tenantID, periodID, actorID, reason string) error
	}
	if repo, ok := s.Repo.(periodReopenerTx); ok {
		if err := repo.ReopenAccountingPeriodTx(ctx, a.TenantID, id, a.ID, strings.TrimSpace(reason)); err != nil {
			return nil, err
		}
	} else if err := s.Repo.UpdateAccountingPeriodStatus(ctx, a.TenantID, id, rec.PeriodInReview, strings.TrimSpace(reason), a.ID); err != nil {
		return nil, err
	}
	s.audit(ctx, a, "periodo_reabierto", fmt.Sprintf("%s reabrió excepcionalmente el periodo %s. Motivo: %s. Al recerrar, los saldos del siguiente se recalculan.", a.Name, p.Label, strings.TrimSpace(reason)))
	return s.Report(ctx, a, id)
}
