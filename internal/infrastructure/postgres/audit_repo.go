package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	"github.com/jackc/pgx/v5/pgxpool"

	"expense-reconciler-go/internal/domain/audit"
)

type AuditRepo struct{ Pool *pgxpool.Pool }

func (r AuditRepo) Create(ctx context.Context, l *audit.Log) error {
	var actor any
	if l.ActorID != "" {
		actor = l.ActorID
	}
	// La cadena hash se serializa por empresa: sin esto, dos registros
	// simultáneos leen el mismo prev_hash y la cadena se bifurca.
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, l.TenantID); err != nil {
		return err
	}
	var prev string
	_ = tx.QueryRow(ctx, `SELECT COALESCE(entry_hash,'') FROM audit_logs WHERE tenant_id=$1 ORDER BY created_at DESC, id DESC LIMIT 1`, l.TenantID).Scan(&prev)
	sum := sha256.Sum256([]byte(prev + "|" + l.TenantID + "|" + l.ActorID + "|" + l.Action + "|" + l.Summary + "|" + l.IPAddress))
	l.EntryHash = hex.EncodeToString(sum[:])
	if _, err := tx.Exec(ctx, `INSERT INTO audit_logs(id,tenant_id,actor_id,actor_name,action,summary,ip_address,prev_hash,entry_hash) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		l.ID, l.TenantID, actor, l.ActorName, l.Action, l.Summary, l.IPAddress, prev, l.EntryHash); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ListForExport: auditoría reciente para el paquete de salida, con tope
// explícito mayor que el de pantalla. El manifiesto dice si se alcanzó.
func (r AuditRepo) ListForExport(ctx context.Context, tenantID string, limit int) ([]audit.Log, error) {
	if limit <= 0 || limit > 5000 {
		limit = 5000
	}
	rows, err := r.Pool.Query(ctx, `SELECT id,tenant_id,COALESCE(actor_id::text,''),actor_name,action,summary,COALESCE(ip_address,''),COALESCE(entry_hash,''),created_at FROM audit_logs WHERE tenant_id=$1 ORDER BY created_at DESC, id DESC LIMIT $2`, tenantID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []audit.Log{}
	for rows.Next() {
		var l audit.Log
		if err := rows.Scan(&l.ID, &l.TenantID, &l.ActorID, &l.ActorName, &l.Action, &l.Summary, &l.IPAddress, &l.EntryHash, &l.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
func (r AuditRepo) List(ctx context.Context, tenantID string, limit int) ([]audit.Log, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := r.Pool.Query(ctx, `SELECT id,tenant_id,COALESCE(actor_id::text,''),actor_name,action,summary,COALESCE(ip_address,''),COALESCE(entry_hash,''),created_at FROM audit_logs WHERE tenant_id=$1 ORDER BY created_at DESC LIMIT $2`, tenantID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []audit.Log{}
	for rows.Next() {
		var l audit.Log
		if err := rows.Scan(&l.ID, &l.TenantID, &l.ActorID, &l.ActorName, &l.Action, &l.Summary, &l.IPAddress, &l.EntryHash, &l.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
