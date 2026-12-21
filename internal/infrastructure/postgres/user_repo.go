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

// UpdateUserName: Mi perfil, solo el nombre, acotado a la empresa del token.
func (r UserRepo) UpdateUserName(ctx context.Context, tenantID, id, name string) (*auth.User, error) {
	return scanUser(r.Pool.QueryRow(ctx,
		`UPDATE users SET name=$3 WHERE tenant_id=$1 AND id=$2 RETURNING `+userCols,
		tenantID, id, name))
}

func (r UserRepo) CountActiveAdmins(ctx context.Context, tenantID string) (int, error) {
	var n int
	err := r.Pool.QueryRow(ctx,
		`SELECT count(*) FROM users WHERE tenant_id=$1 AND role='admin' AND active=true`,
		tenantID).Scan(&n)
	return n, mapErr(err)
}

// UpdateUserAdmin: nombre/rol/activo en una transacción. Si se desactiva o
// cambia el rol, las sesiones abiertas se revocan en la misma transacción:
// el acceso se corta al instante, no al expirar el JWT. Desactivar nunca
// borra al usuario ni su historial; reactivar limpia el bloqueo por
// intentos fallidos para que pueda entrar de nuevo.
func (r UserRepo) UpdateUserAdmin(ctx context.Context, tenantID, id, name, role string, active, revokeSessions bool) (*auth.User, error) {
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	defer tx.Rollback(ctx)
	var curRole string
	var curActive bool
	err = tx.QueryRow(ctx,
		`SELECT role, active FROM users WHERE tenant_id=$1 AND id=$2 FOR UPDATE`,
		tenantID, id).Scan(&curRole, &curActive)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, shared.ErrNotFound
	}
	if err != nil {
		return nil, mapErr(err)
	}
	// La empresa nunca se queda sin administrador activo, ni en carrera:
	// se bloquean las filas de administradores activos antes de contar.
	if curRole == auth.RoleAdmin && curActive && (role != auth.RoleAdmin || !active) {
		rows, err := tx.Query(ctx,
			`SELECT id FROM users WHERE tenant_id=$1 AND role='admin' AND active=true FOR UPDATE`,
			tenantID)
		if err != nil {
			return nil, mapErr(err)
		}
		n := 0
		for rows.Next() {
			n++
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, mapErr(err)
		}
		if n <= 1 {
			return nil, shared.Conflict("la empresa debe conservar al menos un administrador activo")
		}
	}
	u, err := scanUser(tx.QueryRow(ctx,
		`UPDATE users SET name=$3, role=$4, active=$5,
			failed_login_attempts=CASE WHEN $5 AND NOT active THEN 0 ELSE failed_login_attempts END,
			locked_until=CASE WHEN $5 AND NOT active THEN NULL ELSE locked_until END
		 WHERE tenant_id=$1 AND id=$2 RETURNING `+userCols,
		tenantID, id, name, role, active))
	if err != nil {
		return nil, err
	}
	if revokeSessions {
		if _, err := tx.Exec(ctx,
			`UPDATE sessions SET revoked_at=now() WHERE tenant_id=$1 AND user_id=$2 AND revoked_at IS NULL`,
			tenantID, id); err != nil {
			return nil, mapErr(err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, mapErr(err)
	}
	return u, nil
}
