package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"expense-reconciler-go/internal/domain/auth"
	"expense-reconciler-go/internal/domain/shared"
)

type SessionRepo struct{ Pool *pgxpool.Pool }

const sessionCols = `id,tenant_id,user_id,device,refresh_hash,access_jti,expires_at,revoked_at,created_at,last_used_at`

func scanSession(row pgx.Row) (*auth.Session, error) {
	var s auth.Session
	err := row.Scan(&s.ID, &s.TenantID, &s.UserID, &s.Device, &s.RefreshHash, &s.AccessJTI, &s.ExpiresAt, &s.RevokedAt, &s.CreatedAt, &s.LastUsedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, shared.ErrNotFound
	}
	return &s, mapErr(err)
}
func (r SessionRepo) CreateSession(ctx context.Context, s *auth.Session) error {
	_, err := r.Pool.Exec(ctx, `INSERT INTO sessions(id,tenant_id,user_id,device,refresh_hash,access_jti,expires_at) VALUES($1,$2,$3,$4,$5,$6,$7)`,
		s.ID, s.TenantID, s.UserID, s.Device, s.RefreshHash, s.AccessJTI, s.ExpiresAt)
	return mapErr(err)
}
func (r SessionRepo) GetSessionByJTI(ctx context.Context, jti string) (*auth.Session, error) {
	return scanSession(r.Pool.QueryRow(ctx, `SELECT `+sessionCols+` FROM sessions WHERE access_jti=$1`, jti))
}
func (r SessionRepo) GetSessionByRefreshHash(ctx context.Context, hash string) (*auth.Session, error) {
	return scanSession(r.Pool.QueryRow(ctx, `SELECT `+sessionCols+` FROM sessions WHERE refresh_hash=$1`, hash))
}

// UpdateSessionTokens consume el refresh presentado de forma atómica:
// la UPDATE exige que refresh_hash siga siendo el viejo, que la sesión no
// esté revocada ni expirada, y solo devuelve true si tocó exactamente
// 1 fila. Si otro refresh ya rotó (carrera o reuso), toca 0 y el servicio
// no debe emitir tokens nuevos.
func (r SessionRepo) UpdateSessionTokens(ctx context.Context, id, oldRefreshHash, refreshHash, jti string) (bool, error) {
	if oldRefreshHash == "" {
		return false, nil
	}
	ct, err := r.Pool.Exec(ctx, `UPDATE sessions SET prev_refresh_hash=refresh_hash, refresh_hash=$3, access_jti=$4, last_used_at=now() WHERE id=$1 AND refresh_hash=$2 AND revoked_at IS NULL AND expires_at>now()`, id, oldRefreshHash, refreshHash, jti)
	if err != nil {
		return false, mapErr(err)
	}
	return ct.RowsAffected() == 1, nil
}
func (r SessionRepo) RevokeSession(ctx context.Context, tenantID, userID, id string) error {
	ct, err := r.Pool.Exec(ctx, `UPDATE sessions SET revoked_at=now() WHERE tenant_id=$1 AND user_id=$2 AND id=$3 AND revoked_at IS NULL`, tenantID, userID, id)
	if err == nil && ct.RowsAffected() == 0 {
		// already revoked or not owned: distinguish existence for 404 isolation
		var n int
		_ = r.Pool.QueryRow(ctx, `SELECT count(*) FROM sessions WHERE tenant_id=$1 AND user_id=$2 AND id=$3`, tenantID, userID, id).Scan(&n)
		if n == 0 {
			return shared.ErrNotFound
		}
	}
	return err
}
func (r SessionRepo) RevokeByJTI(ctx context.Context, jti string) error {
	_, err := r.Pool.Exec(ctx, `UPDATE sessions SET revoked_at=now() WHERE access_jti=$1`, jti)
	return err
}
func (r SessionRepo) ListSessions(ctx context.Context, tenantID, userID string) ([]auth.Session, error) {
	rows, err := r.Pool.Query(ctx, `SELECT `+sessionCols+` FROM sessions WHERE tenant_id=$1 AND user_id=$2 AND revoked_at IS NULL ORDER BY created_at DESC`, tenantID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []auth.Session{}
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *s)
	}
	return out, rows.Err()
}

func (r SessionRepo) TouchSession(ctx context.Context, id string) error {
	_, err := r.Pool.Exec(ctx, `UPDATE sessions SET last_used_at=now() WHERE id=$1 AND revoked_at IS NULL`, id)
	return err
}

// GetSessionByPrevRefreshHash detecta reuso de un refresh ya rotado:
// señal clásica de robo de token; el servicio revoca la sesión entera.
func (r SessionRepo) GetSessionByPrevRefreshHash(ctx context.Context, hash string) (*auth.Session, error) {
	if hash == "" {
		return nil, shared.ErrNotFound
	}
	return scanSession(r.Pool.QueryRow(ctx, `SELECT `+sessionCols+` FROM sessions WHERE prev_refresh_hash=$1 AND revoked_at IS NULL`, hash))
}
