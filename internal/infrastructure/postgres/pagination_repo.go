package postgres

import (
	"context"
	"fmt"
	"strings"

	"expense-reconciler-go/internal/domain/audit"
	"expense-reconciler-go/internal/domain/auth"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
)

func likeArg(q string) string {
	esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q)
	return "%" + esc + "%"
}
func orderSQL(p shared.PageRequest, sorts map[string]string, def string) string {
	col, ok := sorts[p.Sort]
	if !ok {
		col = sorts[def]
	}
	dir := "ASC"
	if p.Dir == "desc" {
		dir = "DESC"
	}
	return col + " " + dir
}

var docSorts = map[string]string{"escaneo": "created_at", "emisor": "lower(issuer_name)", "fecha": "issued_at NULLS LAST", "folio": "folio", "estado": "status", "total": "total_cents"}

// ListDocumentsPage pagina en SQL. duplicates: "" todos, "only" duplicados,
// "exclude" originales. open=true solo pendientes de conciliar.
func (r ReconciliationRepo) ListDocumentsPage(ctx context.Context, tenantID, batchID, status, duplicates, duplicateOf string, open bool, p shared.PageRequest) ([]rec.Document, int64, error) {
	p = p.Normalize()
	where := ` WHERE tenant_id=$1`
	args := []any{tenantID}
	add := func(cond string, v any) { args = append(args, v); where += fmt.Sprintf(cond, len(args)) }
	if batchID != "" {
		add(` AND batch_id=$%d`, batchID)
	}
	if status != "" {
		add(` AND status=$%d`, status)
	}
	if open {
		where += ` AND status IN ('pendiente','validado','requiere_revision')`
	}
	if duplicates == "only" {
		where += ` AND (status='duplicado' OR duplicate_of IS NOT NULL)`
	} else if duplicates == "exclude" {
		where += ` AND status<>'duplicado' AND duplicate_of IS NULL`
	}
	if duplicateOf != "" {
		add(` AND duplicate_of=$%d`, duplicateOf)
	}
	if p.Query != "" {
		args = append(args, likeArg(p.Query))
		n := len(args)
		where += fmt.Sprintf(` AND (issuer_name ILIKE $%d OR issuer_rfc ILIKE $%d OR folio ILIKE $%d OR cfdi_uuid ILIKE $%d OR description ILIKE $%d OR file_name ILIKE $%d)`, n, n, n, n, n, n)
	}
	var total int64
	if err := r.Pool.QueryRow(ctx, `SELECT count(*) FROM documents`+where, args...).Scan(&total); err != nil {
		return nil, 0, mapErr(err)
	}
	args = append(args, p.PageSize, p.Offset())
	rows, err := r.Pool.Query(ctx, `SELECT `+docCols+` FROM documents`+where+` ORDER BY `+orderSQL(p, docSorts, "escaneo")+`, id LIMIT $`+fmt.Sprint(len(args)-1)+` OFFSET $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, 0, mapErr(err)
	}
	defer rows.Close()
	out := []rec.Document{}
	for rows.Next() {
		d, err := scanDoc(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, *d)
	}
	return out, total, rows.Err()
}

// DocumentsSummarySQL totales del lote+búsqueda en backend, sin traer filas.
func (r ReconciliationRepo) DocumentsSummarySQL(ctx context.Context, tenantID, batchID, q string) (map[string]any, error) {
	where := ` WHERE tenant_id=$1`
	args := []any{tenantID}
	if batchID != "" {
		args = append(args, batchID)
		where += fmt.Sprintf(` AND batch_id=$%d`, len(args))
	}
	if q != "" {
		args = append(args, likeArg(q))
		n := len(args)
		where += fmt.Sprintf(` AND (issuer_name ILIKE $%d OR issuer_rfc ILIKE $%d OR folio ILIKE $%d OR cfdi_uuid ILIKE $%d OR description ILIKE $%d OR file_name ILIKE $%d)`, n, n, n, n, n, n)
	}
	var total int64
	var originales, duplicados, ext int
	// Total principal: sin duplicados y sin CFDI cancelado ni tipo E/P/N/T
	// (esos quedan visibles en su fila, fuera del dinero que cuenta).
	err := r.Pool.QueryRow(ctx, `SELECT COALESCE(sum(total_cents) FILTER (WHERE status<>'duplicado' AND duplicate_of IS NULL AND cfdi_status<>'cancelado' AND cfdi_type IN ('','I')),0),
		count(*) FILTER (WHERE status<>'duplicado' AND duplicate_of IS NULL),
		count(*) FILTER (WHERE status='duplicado' OR duplicate_of IS NOT NULL),
		count(*) FILTER (WHERE status<>'duplicado' AND duplicate_of IS NULL AND extemporaneous)
		FROM documents`+where, args...).Scan(&total, &originales, &duplicados, &ext)
	if err != nil {
		return nil, mapErr(err)
	}
	porEstado := map[string]int64{}
	rows, err := r.Pool.Query(ctx, `SELECT status, COALESCE(sum(total_cents),0) FROM documents`+where+` AND status<>'duplicado' AND duplicate_of IS NULL AND cfdi_status<>'cancelado' AND cfdi_type IN ('','I') GROUP BY status`, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		var v int64
		if err := rows.Scan(&s, &v); err != nil {
			return nil, err
		}
		porEstado[s] = v
	}
	return map[string]any{"total_sin_duplicados_cents": total, "total_por_estado_cents": porEstado,
		"originales": originales, "duplicados": duplicados, "extemporaneos": ext, "del_periodo": originales - ext}, rows.Err()
}

func (r ReconciliationRepo) ListTransactionsPage(ctx context.Context, tenantID, batchID, status string, p shared.PageRequest) ([]rec.BankTransaction, int64, error) {
	p = p.Normalize()
	where := ` WHERE t.tenant_id=$1`
	args := []any{tenantID}
	if batchID != "" {
		args = append(args, batchID)
		where += fmt.Sprintf(` AND t.batch_id=$%d`, len(args))
	}
	if status != "" {
		args = append(args, status)
		where += fmt.Sprintf(` AND t.status=$%d`, len(args))
	}
	if p.Query != "" {
		args = append(args, likeArg(p.Query))
		where += fmt.Sprintf(` AND (t.description ILIKE $%d OR t.reference ILIKE $%d)`, len(args), len(args))
	}
	var total int64
	if err := r.Pool.QueryRow(ctx, `SELECT count(*) FROM bank_transactions t`+where, args...).Scan(&total); err != nil {
		return nil, 0, mapErr(err)
	}
	sorts := map[string]string{"documento": "(COALESCE(s.created_at, t.created_at), COALESCE(t.statement_seq, 2147483647), t.seq)", "fecha": "t.txn_date", "monto": "t.amount_cents", "descripcion": "lower(t.description)", "estado": "t.status"}
	args = append(args, p.PageSize, p.Offset())
	rows, err := r.Pool.Query(ctx, txnSelect+where+` ORDER BY `+orderSQL(p, sorts, "documento")+`, COALESCE(t.statement_seq, 2147483647), t.seq LIMIT $`+fmt.Sprint(len(args)-1)+` OFFSET $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, 0, mapErr(err)
	}
	defer rows.Close()
	out := []rec.BankTransaction{}
	for rows.Next() {
		t, err := scanTxn(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, *t)
	}
	return out, total, rows.Err()
}

func (r ReconciliationRepo) ListBankStatementTransactionsPage(ctx context.Context, tenantID, statementID string, p shared.PageRequest) ([]rec.BankTransaction, int64, int64, error) {
	p = p.Normalize()
	statementIDArg := uuidArg(statementID)
	var total, zeroCount int64
	if err := r.Pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE amount_cents=0)
		FROM bank_transactions WHERE tenant_id=$1 AND statement_id=$2`, tenantID, statementIDArg).Scan(&total, &zeroCount); err != nil {
		return nil, 0, 0, mapErr(err)
	}
	rows, err := r.Pool.Query(ctx, txnSelect+` WHERE t.tenant_id=$1 AND t.statement_id=$2
		ORDER BY COALESCE(t.statement_seq, 2147483647), t.seq LIMIT $3 OFFSET $4`,
		tenantID, statementIDArg, p.PageSize, p.Offset())
	if err != nil {
		return nil, 0, 0, mapErr(err)
	}
	defer rows.Close()
	out := []rec.BankTransaction{}
	for rows.Next() {
		t, err := scanTxn(rows)
		if err != nil {
			return nil, 0, 0, err
		}
		out = append(out, *t)
	}
	return out, total, zeroCount, rows.Err()
}

func (r ReconciliationRepo) ListMatchesPage(ctx context.Context, tenantID, batchID string, p shared.PageRequest) ([]rec.Match, int64, error) {
	p = p.Normalize()
	where := ` WHERE m.tenant_id=$1`
	args := []any{tenantID}
	if batchID != "" {
		args = append(args, batchID)
		where += fmt.Sprintf(` AND m.batch_id=$%d`, len(args))
	}
	if p.Query != "" {
		args = append(args, likeArg(p.Query))
		where += fmt.Sprintf(` AND (d.issuer_name ILIKE $%d OR t.description ILIKE $%d)`, len(args), len(args))
	}
	var total int64
	if err := r.Pool.QueryRow(ctx, `SELECT count(*) FROM matches m JOIN documents d ON d.id=m.document_id AND d.tenant_id=m.tenant_id JOIN bank_transactions t ON t.id=m.bank_transaction_id AND t.tenant_id=m.tenant_id`+where, args...).Scan(&total); err != nil {
		return nil, 0, mapErr(err)
	}
	sorts := map[string]string{"fecha": "m.created_at", "monto": "m.allocated_cents"}
	args = append(args, p.PageSize, p.Offset())
	rows, err := r.Pool.Query(ctx, matchSelect+where+` ORDER BY `+orderSQL(p, sorts, "fecha")+`, m.id LIMIT $`+fmt.Sprint(len(args)-1)+` OFFSET $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, 0, mapErr(err)
	}
	defer rows.Close()
	out := []rec.Match{}
	for rows.Next() {
		m, err := scanMatch(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, *m)
	}
	return out, total, rows.Err()
}

func (r ReconciliationRepo) ListBatchesPage(ctx context.Context, tenantID string, p shared.PageRequest) ([]rec.Batch, int64, error) {
	p = p.Normalize()
	where := ` WHERE b.tenant_id=$1`
	args := []any{tenantID}
	if p.Query != "" {
		args = append(args, likeArg(p.Query))
		where += fmt.Sprintf(` AND (b.folio ILIKE $%d OR COALESCE(f.name,'') ILIKE $%d OR b.status ILIKE $%d)`, len(args), len(args), len(args))
	}
	var total int64
	if err := r.Pool.QueryRow(ctx, `SELECT count(*) FROM batches b LEFT JOIN funding_sources f ON f.id=b.funding_source_id AND f.tenant_id=b.tenant_id`+where, args...).Scan(&total); err != nil {
		return nil, 0, mapErr(err)
	}
	sorts := map[string]string{"fecha": "b.created_at", "folio": "b.folio", "periodo": "b.period_year", "estado": "b.status"}
	args = append(args, p.PageSize, p.Offset())
	rows, err := r.Pool.Query(ctx, batchSelect+where+` ORDER BY `+orderSQL(p, sorts, "fecha")+`, b.id LIMIT $`+fmt.Sprint(len(args)-1)+` OFFSET $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, 0, mapErr(err)
	}
	defer rows.Close()
	out := []rec.Batch{}
	for rows.Next() {
		b, err := scanBatch(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, *b)
	}
	return out, total, rows.Err()
}

func (r ReconciliationRepo) ListFundingPage(ctx context.Context, tenantID string, p shared.PageRequest) ([]rec.FundingSource, int64, error) {
	p = p.Normalize()
	where := ` WHERE tenant_id=$1`
	args := []any{tenantID}
	if p.Query != "" {
		args = append(args, likeArg(p.Query))
		where += fmt.Sprintf(` AND (name ILIKE $%d OR type ILIKE $%d OR bank ILIKE $%d OR responsible_name ILIKE $%d)`, len(args), len(args), len(args), len(args))
	}
	var total int64
	if err := r.Pool.QueryRow(ctx, `SELECT count(*) FROM funding_sources`+where, args...).Scan(&total); err != nil {
		return nil, 0, mapErr(err)
	}
	sorts := map[string]string{"nombre": "lower(name)", "tipo": "type", "fecha": "created_at"}
	args = append(args, p.PageSize, p.Offset())
	rows, err := r.Pool.Query(ctx, `SELECT `+fundingCols+` FROM funding_sources`+where+` ORDER BY `+orderSQL(p, sorts, "nombre")+`, id LIMIT $`+fmt.Sprint(len(args)-1)+` OFFSET $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, 0, mapErr(err)
	}
	defer rows.Close()
	out := []rec.FundingSource{}
	for rows.Next() {
		f, err := scanFunding(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, *f)
	}
	return out, total, rows.Err()
}

func (r ReconciliationRepo) ListAccountingPeriodsPage(ctx context.Context, tenantID string, p shared.PageRequest) ([]rec.AccountingPeriod, int64, error) {
	p = p.Normalize()
	where := ` WHERE tenant_id=$1`
	args := []any{tenantID}
	if p.Query != "" {
		args = append(args, likeArg(p.Query))
		where += fmt.Sprintf(` AND (status ILIKE $%d OR (period_year::text||'-'||lpad(period_month::text,2,'0')) ILIKE $%d)`, len(args), len(args))
	}
	var total int64
	if err := r.Pool.QueryRow(ctx, `SELECT count(*) FROM accounting_periods`+where, args...).Scan(&total); err != nil {
		return nil, 0, mapErr(err)
	}
	sorts := map[string]string{"periodo": "period_year", "estado": "status", "fecha": "created_at"}
	args = append(args, p.PageSize, p.Offset())
	rows, err := r.Pool.Query(ctx, `SELECT `+periodCols+` FROM accounting_periods`+where+` ORDER BY `+orderSQL(p, sorts, "periodo")+`, id LIMIT $`+fmt.Sprint(len(args)-1)+` OFFSET $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, 0, mapErr(err)
	}
	defer rows.Close()
	out := []rec.AccountingPeriod{}
	for rows.Next() {
		v, err := scanPeriod(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, *v)
	}
	return out, total, rows.Err()
}

func (r ReconciliationRepo) ListPeriodAdjustmentsPage(ctx context.Context, tenantID string, targetYear, targetMonth int, p shared.PageRequest) ([]rec.PeriodAdjustment, int64, error) {
	p = p.Normalize()
	where := ` WHERE tenant_id=$1`
	args := []any{tenantID}
	if targetYear > 0 && targetMonth > 0 {
		args = append(args, targetYear, targetMonth)
		where += fmt.Sprintf(` AND target_year=$%d AND target_month=$%d`, len(args)-1, len(args))
	}
	if p.Query != "" {
		args = append(args, likeArg(p.Query))
		where += fmt.Sprintf(` AND (reason ILIKE $%d OR status ILIKE $%d OR created_by_name ILIKE $%d)`, len(args), len(args), len(args))
	}
	var total int64
	if err := r.Pool.QueryRow(ctx, `SELECT count(*) FROM period_adjustments`+where, args...).Scan(&total); err != nil {
		return nil, 0, mapErr(err)
	}
	sorts := map[string]string{"fecha": "created_at", "monto": "amount_cents", "estado": "status"}
	args = append(args, p.PageSize, p.Offset())
	rows, err := r.Pool.Query(ctx, `SELECT `+adjustmentCols+` FROM period_adjustments`+where+` ORDER BY `+orderSQL(p, sorts, "fecha")+`, id LIMIT $`+fmt.Sprint(len(args)-1)+` OFFSET $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, 0, mapErr(err)
	}
	defer rows.Close()
	out := []rec.PeriodAdjustment{}
	for rows.Next() {
		v, err := scanAdjustment(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, *v)
	}
	return out, total, rows.Err()
}

func (r AuditRepo) ListPage(ctx context.Context, tenantID string, p shared.PageRequest) ([]audit.Log, int64, error) {
	p = p.Normalize()
	where := ` WHERE tenant_id=$1`
	args := []any{tenantID}
	if p.Query != "" {
		args = append(args, likeArg(p.Query))
		where += fmt.Sprintf(` AND (actor_name ILIKE $%d OR action ILIKE $%d OR summary ILIKE $%d)`, len(args), len(args), len(args))
	}
	var total int64
	if err := r.Pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs`+where, args...).Scan(&total); err != nil {
		return nil, 0, mapErr(err)
	}
	sorts := map[string]string{"fecha": "created_at", "accion": "action", "actor": "lower(actor_name)"}
	args = append(args, p.PageSize, p.Offset())
	rows, err := r.Pool.Query(ctx, `SELECT id,tenant_id,COALESCE(actor_id::text,''),actor_name,action,summary,COALESCE(ip_address,''),COALESCE(entry_hash,''),created_at FROM audit_logs`+where+` ORDER BY `+orderSQL(p, sorts, "fecha")+`, id LIMIT $`+fmt.Sprint(len(args)-1)+` OFFSET $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, 0, mapErr(err)
	}
	defer rows.Close()
	out := []audit.Log{}
	for rows.Next() {
		var l audit.Log
		if err := rows.Scan(&l.ID, &l.TenantID, &l.ActorID, &l.ActorName, &l.Action, &l.Summary, &l.IPAddress, &l.EntryHash, &l.CreatedAt); err != nil {
			return nil, 0, err
		}
		out = append(out, l)
	}
	return out, total, rows.Err()
}

func (r UserRepo) ListUsersPage(ctx context.Context, tenantID string, p shared.PageRequest) ([]auth.User, int64, error) {
	p = p.Normalize()
	where := ` WHERE tenant_id=$1`
	args := []any{tenantID}
	if p.Query != "" {
		args = append(args, likeArg(p.Query))
		where += fmt.Sprintf(` AND (name ILIKE $%d OR email ILIKE $%d OR role ILIKE $%d)`, len(args), len(args), len(args))
	}
	var total int64
	if err := r.Pool.QueryRow(ctx, `SELECT count(*) FROM users`+where, args...).Scan(&total); err != nil {
		return nil, 0, mapErr(err)
	}
	sorts := map[string]string{"nombre": "lower(name)", "correo": "lower(email)", "rol": "role", "fecha": "created_at"}
	args = append(args, p.PageSize, p.Offset())
	rows, err := r.Pool.Query(ctx, `SELECT `+userCols+` FROM users`+where+` ORDER BY `+orderSQL(p, sorts, "nombre")+`, id LIMIT $`+fmt.Sprint(len(args)-1)+` OFFSET $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, 0, mapErr(err)
	}
	defer rows.Close()
	out := []auth.User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, *u)
	}
	return out, total, rows.Err()
}

// ListPendingApprovalsPage: bandeja «Aprobaciones pendientes» paginada en
// SQL (COUNT + LIMIT/OFFSET sobre un UNION), nunca trayendo todo a memoria.
// Junta en una sola lista, siempre de la empresa del token:
//   - gastos con aprobación pendiente que no son duplicados
//     (extemporáneo, sin fondos según el motivo guardado, o por política),
//   - solicitudes «no es duplicado» pendientes,
//   - reversos pendientes.
//
// category filtra por una categoría; "" trae todas. Un gasto extemporáneo
// y sin fondos a la vez aparece una sola vez, con ambas categorías.
func (r ReconciliationRepo) ListPendingApprovalsPage(ctx context.Context, tenantID, category string, p shared.PageRequest) ([]rec.PendingApproval, int64, error) {
	p = p.Normalize()
	// Sin fondos se clasifica por el motivo que el backend ya guardó al
	// validar fondos (FundingIssue); no se inventa un código persistido.
	const sinFondos = `(d.review_reason ILIKE 'Sin fondos suficientes%' OR d.approval_reason ILIKE 'Sin fondos suficientes%')`
	union := `
		SELECT d.id::text AS id, d.id::text AS document_id,
			CASE WHEN d.extemporaneous THEN 'extemporaneo'
				WHEN ` + sinFondos + ` THEN 'sin_fondos'
				ELSE 'gasto_pendiente' END AS category,
			d.extemporaneous AS es_extemporaneo,
			` + sinFondos + ` AS es_sin_fondos,
			COALESCE(NULLIF(d.issuer_name,''), NULLIF(d.file_name,''), 'Comprobante') AS title,
			d.issuer_name, d.folio, d.total_cents, d.currency,
			COALESCE(NULLIF(d.approval_reason,''), d.review_reason) AS reason,
			COALESCE(d.created_by::text,'') AS requested_by,
			COALESCE(u.name, d.responsible_name, '') AS requested_by_name,
			d.created_at
		FROM documents d
		LEFT JOIN users u ON u.id = d.created_by AND u.tenant_id = d.tenant_id
		WHERE d.tenant_id = $1 AND d.approval_status = 'pendiente'
			AND d.status <> 'duplicado' AND d.duplicate_of IS NULL
		UNION ALL
		SELECT d.id::text, d.id::text, 'no_duplicado', false, false,
			COALESCE(NULLIF(d.issuer_name,''), NULLIF(d.file_name,''), 'Comprobante'),
			d.issuer_name, d.folio, d.total_cents, d.currency,
			dr.reason,
			COALESCE(dr.requested_by::text,''), dr.requested_by_name,
			dr.created_at
		FROM duplicate_reviews dr
		JOIN documents d ON d.id = dr.document_id AND d.tenant_id = dr.tenant_id
		WHERE dr.tenant_id = $1 AND dr.status = 'pendiente'
		UNION ALL
		SELECT pa.id::text, pa.document_id::text, 'reverso', false, false,
			COALESCE(NULLIF(d.issuer_name,''), NULLIF(d.file_name,''), 'Comprobante'),
			d.issuer_name, d.folio, pa.amount_cents, d.currency,
			pa.reason,
			COALESCE(pa.created_by::text,''), pa.created_by_name,
			pa.created_at
		FROM period_adjustments pa
		JOIN documents d ON d.id = pa.document_id AND d.tenant_id = pa.tenant_id
		WHERE pa.tenant_id = $1 AND pa.status = 'pendiente'`
	args := []any{tenantID}
	where := ""
	if category != "" {
		args = append(args, category)
		// extemporaneo/sin_fondos también casan por su bandera, para que
		// un gasto con ambas cosas salga en cualquiera de los dos filtros.
		where = fmt.Sprintf(` WHERE (category = $%d
			OR ($%d = 'extemporaneo' AND es_extemporaneo)
			OR ($%d = 'sin_fondos' AND es_sin_fondos))`, len(args), len(args), len(args))
	}
	if p.Query != "" {
		args = append(args, likeArg(p.Query))
		n := len(args)
		cond := fmt.Sprintf(`(title ILIKE $%d OR issuer_name ILIKE $%d OR folio ILIKE $%d OR reason ILIKE $%d OR requested_by_name ILIKE $%d)`, n, n, n, n, n)
		if where == "" {
			where = " WHERE " + cond
		} else {
			where += " AND " + cond
		}
	}
	base := `SELECT * FROM (` + union + `) AS bandeja` + where
	var total int64
	if err := r.Pool.QueryRow(ctx, `SELECT count(*) FROM (`+base+`) AS conteo`, args...).Scan(&total); err != nil {
		return nil, 0, mapErr(err)
	}
	order := "created_at ASC, id"
	if p.Sort == "prioridad" {
		// Cola priorizada: bloqueos (sin fondos/reverso/no duplicado) y
		// lo viejo primero; espejo de rec.PriorityForApproval.
		order = `CASE WHEN es_sin_fondos OR category IN ('reverso','no_duplicado') THEN 0
			WHEN created_at < now() - interval '7 days' THEN 0
			WHEN es_extemporaneo OR created_at < now() - interval '3 days' THEN 1
			ELSE 2 END ASC, created_at ASC, id`
	} else if p.Sort == "monto" {
		order = "total_cents"
		if p.Dir == "desc" {
			order += " DESC"
		} else {
			order += " ASC"
		}
		order += ", created_at ASC, id"
	} else if p.Dir == "desc" {
		order = "created_at DESC, id"
	}
	args = append(args, p.PageSize, p.Offset())
	rows, err := r.Pool.Query(ctx, base+` ORDER BY `+order+
		` LIMIT $`+fmt.Sprint(len(args)-1)+` OFFSET $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, 0, mapErr(err)
	}
	defer rows.Close()
	out := []rec.PendingApproval{}
	for rows.Next() {
		var it rec.PendingApproval
		var esExt, esSinFondos bool
		if err := rows.Scan(&it.ID, &it.DocumentID, &it.Category, &esExt, &esSinFondos,
			&it.Title, &it.IssuerName, &it.Folio, &it.TotalCents, &it.Currency,
			&it.Reason, &it.RequestedBy, &it.RequestedByName, &it.CreatedAt); err != nil {
			return nil, 0, err
		}
		it.CategoryLabel = rec.ApprovalCategoryLabel(it.Category)
		it.Categories = []string{it.Category}
		if esExt && it.Category != rec.ApprovalCategoryExtemporaneo {
			it.Categories = append(it.Categories, rec.ApprovalCategoryExtemporaneo)
		}
		if esSinFondos && it.Category != rec.ApprovalCategorySinFondos {
			it.Categories = append(it.Categories, rec.ApprovalCategorySinFondos)
		}
		out = append(out, it)
	}
	return out, total, rows.Err()
}
