package postgres

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"expense-reconciler-go/internal/domain/auth"
	"expense-reconciler-go/internal/domain/shared"
)

func mapErr(err error) error {
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return shared.Conflict("ya existe un registro con esos datos")
	}
	if errors.As(err, &pgErr) && (pgErr.Code == "23503" || pgErr.Code == "22P02") {
		return shared.ErrNotFound
	}
	if errors.As(err, &pgErr) && pgErr.Code == "23514" {
		if strings.Contains(pgErr.Message, "PERIODO_CERRADO") {
			return shared.Conflict("ese periodo de conciliación está cerrado; registra el ajuste extemporáneo en el periodo abierto o reabre el periodo con motivo y autorización del contador")
		}
		return shared.Validation("un dato no cumple las reglas del sistema; revisa la captura")
	}
	return err
}

type UserRepo struct{ Pool *pgxpool.Pool }

const userCols = `id,tenant_id,name,email,password_hash,role,active,COALESCE(failed_login_attempts,0),locked_until,COALESCE(mfa_enabled,false),COALESCE(mfa_secret_enc,''),COALESCE(mfa_recovery_hashes,''),COALESCE(mfa_last_counter,0),created_at`

func scanUser(row pgx.Row) (*auth.User, error) {
	var u auth.User
	err := row.Scan(&u.ID, &u.TenantID, &u.Name, &u.Email, &u.PasswordHash, &u.Role, &u.Active, &u.FailedLogins, &u.LockedUntil, &u.MFAEnabled, &u.MFASecretEnc, &u.MFARecoveryHashes, &u.MFALastCounter, &u.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, shared.ErrNotFound
	}
	return &u, mapErr(err)
}
func (r UserRepo) CreateUser(ctx context.Context, u *auth.User) error {
	_, err := r.Pool.Exec(ctx, `INSERT INTO users(id,tenant_id,name,email,password_hash,role,active) VALUES($1,$2,$3,$4,$5,$6,$7)`,
		u.ID, u.TenantID, u.Name, strings.ToLower(u.Email), u.PasswordHash, u.Role, u.Active)
	return mapErr(err)
}
func (r UserRepo) GetUserByEmail(ctx context.Context, email string) (*auth.User, error) {
	return scanUser(r.Pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE lower(email)=lower($1)`, email))
}
func (r UserRepo) GetUserByID(ctx context.Context, tenantID, id string) (*auth.User, error) {
	return scanUser(r.Pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE tenant_id=$1 AND id=$2`, tenantID, id))
}
func (r UserRepo) ListUsers(ctx context.Context, tenantID string) ([]auth.User, error) {
	rows, err := r.Pool.Query(ctx, `SELECT `+userCols+` FROM users WHERE tenant_id=$1 ORDER BY created_at`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []auth.User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

func (r UserRepo) RecordFailedLogin(ctx context.Context, userID string, maxFailed int, lockoutMinutes int) error {
	if maxFailed <= 0 {
		maxFailed = 5
	}
	if lockoutMinutes <= 0 {
		lockoutMinutes = 15
	}
	_, err := r.Pool.Exec(ctx, `UPDATE users SET failed_login_attempts=COALESCE(failed_login_attempts,0)+1,
		locked_until=CASE WHEN COALESCE(failed_login_attempts,0)+1 >= $2 THEN now() + ($3 || ' minutes')::interval ELSE locked_until END
		WHERE id=$1`, userID, maxFailed, lockoutMinutes)
	return err
}
func (r UserRepo) ResetFailedLogins(ctx context.Context, userID string) error {
	_, err := r.Pool.Exec(ctx, `UPDATE users SET failed_login_attempts=0, locked_until=NULL WHERE id=$1`, userID)
	return err
}

func (r UserRepo) UpdateMFA(ctx context.Context, userID, secretEnc string, enabled bool, recoveryHashes string) error {
	_, err := r.Pool.Exec(ctx, `UPDATE users SET mfa_secret_enc=$2,mfa_enabled=$3,mfa_recovery_hashes=$4 WHERE id=$1`, userID, secretEnc, enabled, recoveryHashes)
	return err
}

func (r UserRepo) SetMFALastCounter(ctx context.Context, userID string, counter int64) error {
	_, err := r.Pool.Exec(ctx, `UPDATE users SET mfa_last_counter=$2 WHERE id=$1 AND mfa_last_counter<$2`, userID, counter)
	return err
}
