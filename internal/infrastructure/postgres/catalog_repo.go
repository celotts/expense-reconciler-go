package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
)

// Catálogos de onboarding y lista 69-B (migración 000019). Todo va por
// tenant del JWT; otra empresa se ve como no encontrada.

func (r ReconciliationRepo) ListCatalogItems(ctx context.Context, tenantID, kind string, onlyActive bool) ([]rec.CatalogItem, error) {
	q := `SELECT id,tenant_id,kind,code,name,rfc,default_account_code,default_category,default_cost_center,active,created_at,updated_at
		FROM catalog_items WHERE tenant_id=$1`
	args := []any{tenantID}
	if kind != "" {
		args = append(args, kind)
		q += ` AND kind=$2`
	}
	if onlyActive {
		q += ` AND active`
	}
	q += ` ORDER BY kind, lower(code) LIMIT 5000`
	rows, err := r.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []rec.CatalogItem{}
	for rows.Next() {
		var it rec.CatalogItem
		if err := rows.Scan(&it.ID, &it.TenantID, &it.Kind, &it.Code, &it.Name, &it.RFC, &it.DefaultAccountCode, &it.DefaultCategory, &it.DefaultCostCenter, &it.Active, &it.CreatedAt, &it.UpdatedAt); err != nil {
			return nil, mapErr(err)
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

var catalogSorts = map[string]string{
	"codigo":      "lower(code)",
	"nombre":      "lower(name)",
	"actualizado": "updated_at",
	"estado":      "active",
}

func (r ReconciliationRepo) ListCatalogItemsPage(ctx context.Context, tenantID, kind string, onlyActive bool, p shared.PageRequest) ([]rec.CatalogItem, int64, error) {
	p = p.Normalize()
	where := ` WHERE tenant_id=$1`
	args := []any{tenantID}
	if kind != "" {
		args = append(args, kind)
		where += fmt.Sprintf(` AND kind=$%d`, len(args))
	}
	if onlyActive {
		where += ` AND active`
	}
	if p.Query != "" {
		args = append(args, likeArg(p.Query))
		where += fmt.Sprintf(` AND (code ILIKE $%d OR name ILIKE $%d OR rfc ILIKE $%d)`, len(args), len(args), len(args))
	}
	var total int64
	if err := r.Pool.QueryRow(ctx, `SELECT count(*) FROM catalog_items`+where, args...).Scan(&total); err != nil {
		return nil, 0, mapErr(err)
	}
	args = append(args, p.PageSize, p.Offset())
	rows, err := r.Pool.Query(ctx, `SELECT id,tenant_id,kind,code,name,rfc,default_account_code,default_category,default_cost_center,active,created_at,updated_at
		FROM catalog_items`+where+` ORDER BY `+orderSQL(p, catalogSorts, "nombre")+`, lower(code), id
		LIMIT $`+fmt.Sprint(len(args)-1)+` OFFSET $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, 0, mapErr(err)
	}
	defer rows.Close()
	out := []rec.CatalogItem{}
	for rows.Next() {
		var it rec.CatalogItem
		if err := rows.Scan(&it.ID, &it.TenantID, &it.Kind, &it.Code, &it.Name, &it.RFC, &it.DefaultAccountCode, &it.DefaultCategory, &it.DefaultCostCenter, &it.Active, &it.CreatedAt, &it.UpdatedAt); err != nil {
			return nil, 0, mapErr(err)
		}
		out = append(out, it)
	}
	return out, total, rows.Err()
}

// UpsertCatalogItems: reimportar el mismo CSV actualiza nombre/estado y
// no duplica (clave natural empresa+tipo+código). Idempotente.
func (r ReconciliationRepo) UpsertCatalogItems(ctx context.Context, tenantID, actorID string, items []rec.CatalogItem) (int, int, error) {
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback(ctx)
	created, updated := 0, 0
	var actor any
	if actorID != "" {
		actor = actorID
	}
	for _, it := range items {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM catalog_items
			WHERE tenant_id=$1 AND kind=$2 AND lower(code)=lower($3))`,
			tenantID, it.Kind, it.Code).Scan(&exists); err != nil {
			return 0, 0, mapErr(err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO catalog_items(id,tenant_id,kind,code,name,rfc,default_account_code,default_category,default_cost_center,active,created_by)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,true,$10)
			ON CONFLICT (tenant_id, kind, lower(code))
			DO UPDATE SET name=EXCLUDED.name, rfc=EXCLUDED.rfc,
				default_account_code=CASE WHEN EXCLUDED.default_account_code<>'' THEN EXCLUDED.default_account_code ELSE catalog_items.default_account_code END,
				default_category=CASE WHEN EXCLUDED.default_category<>'' THEN EXCLUDED.default_category ELSE catalog_items.default_category END,
				default_cost_center=CASE WHEN EXCLUDED.default_cost_center<>'' THEN EXCLUDED.default_cost_center ELSE catalog_items.default_cost_center END,
				active=true, updated_at=now()`,
			it.ID, tenantID, it.Kind, it.Code, it.Name, it.RFC, it.DefaultAccountCode, it.DefaultCategory, it.DefaultCostCenter, actor); err != nil {
			return 0, 0, mapErr(err)
		}
		if exists {
			updated++
		} else {
			created++
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, 0, mapErr(err)
	}
	return created, updated, nil
}

func (r ReconciliationRepo) UpdateCatalogItem(ctx context.Context, tenantID string, item *rec.CatalogItem) error {
	ct, err := r.Pool.Exec(ctx, `UPDATE catalog_items
		SET code=$3, name=$4, rfc=$5, default_account_code=$6, default_category=$7, default_cost_center=$8, active=$9, updated_at=now()
		WHERE tenant_id=$1 AND id=$2 AND kind=$10`,
		tenantID, item.ID, item.Code, item.Name, item.RFC, item.DefaultAccountCode, item.DefaultCategory, item.DefaultCostCenter, item.Active, item.Kind)
	if err != nil {
		return mapErr(err)
	}
	if ct.RowsAffected() == 0 {
		return shared.ErrNotFound
	}
	return nil
}

// FindProviderDefaults devuelve la cuenta, categoría y centro de costo por
// defecto configurados para un proveedor activo (por RFC) de la empresa.
func (r ReconciliationRepo) FindProviderDefaults(ctx context.Context, tenantID, rfc string) (string, string, string, error) {
	rfc = rec.NormalizeRFC(rfc)
	if rfc == "" {
		return "", "", "", nil
	}
	var acc, cat, cc string
	err := r.Pool.QueryRow(ctx, `SELECT default_account_code, default_category, default_cost_center
		FROM catalog_items
		WHERE tenant_id=$1 AND kind='proveedor' AND active AND lower(code)=lower($2)
		LIMIT 1`, tenantID, rfc).Scan(&acc, &cat, &cc)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", "", nil
	}
	if err != nil {
		return "", "", "", mapErr(err)
	}
	return acc, cat, cc, nil
}

// ReplaceEFOSList reemplaza la lista completa en una transacción: nunca
// queda una lista a medias ni vacía si la importación falla.
func (r ReconciliationRepo) ReplaceEFOSList(ctx context.Context, tenantID, actorID, sourceName, sourceSHA string, entries map[string]string) error {
	if len(entries) == 0 {
		return shared.Validation("la lista 69-B viene vacía; se conserva la anterior")
	}
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `DELETE FROM efos_entries WHERE tenant_id=$1`, tenantID); err != nil {
		return mapErr(err)
	}
	for rfc, situacion := range entries {
		if _, err := tx.Exec(ctx, `INSERT INTO efos_entries(tenant_id,rfc,situacion) VALUES($1,$2,$3)`,
			tenantID, rfc, situacion); err != nil {
			return mapErr(err)
		}
	}
	var actor any
	if actorID != "" {
		actor = actorID
	}
	if _, err := tx.Exec(ctx, `INSERT INTO efos_list_meta(tenant_id,source_name,source_sha256,entries_count,imported_by,imported_at)
		VALUES($1,$2,$3,$4,$5,now())
		ON CONFLICT (tenant_id) DO UPDATE SET source_name=EXCLUDED.source_name,
			source_sha256=EXCLUDED.source_sha256, entries_count=EXCLUDED.entries_count,
			imported_by=EXCLUDED.imported_by, imported_at=now()`,
		tenantID, sourceName, sourceSHA, len(entries), actor); err != nil {
		return mapErr(err)
	}
	return tx.Commit(ctx)
}

func (r ReconciliationRepo) EFOSMeta(ctx context.Context, tenantID string) (string, string, int, *time.Time, error) {
	var name, sha string
	var count int
	var importedAt time.Time
	err := r.Pool.QueryRow(ctx, `SELECT source_name,source_sha256,entries_count,imported_at
		FROM efos_list_meta WHERE tenant_id=$1`, tenantID).Scan(&name, &sha, &count, &importedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", 0, nil, nil
	}
	if err != nil {
		return "", "", 0, nil, mapErr(err)
	}
	return name, sha, count, &importedAt, nil
}

func (r ReconciliationRepo) EFOSLookup(ctx context.Context, tenantID, rfc string) (string, *time.Time, int, error) {
	_, _, count, importedAt, err := r.EFOSMeta(ctx, tenantID)
	if err != nil || importedAt == nil {
		return "", importedAt, count, err
	}
	var situacion string
	err = r.Pool.QueryRow(ctx, `SELECT situacion FROM efos_entries WHERE tenant_id=$1 AND rfc=$2`,
		tenantID, rfc).Scan(&situacion)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", importedAt, count, nil
	}
	if err != nil {
		return "", importedAt, count, mapErr(err)
	}
	return situacion, importedAt, count, nil
}
