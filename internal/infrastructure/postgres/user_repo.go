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
		if strings.Contains(pgErr.Message, "LOTE_CERRADO") {
			return shared.Conflict("ese lote está cerrado; reábrelo con un motivo o usa un lote complementario")
		}
		return shared.Validation("un dato no cumple las reglas del sistema; revisa la captura")
	}
	// Candados de carrera (fondos/cierre/lote): timeout, deadlock o
	// serialización abortan sin guardar nada; se reintenta, nunca se
	// aprueba ni cierra a la mitad. Sin filtrar SQL al usuario.
	if errors.As(err, &pgErr) && (pgErr.Code == "55P03" || pgErr.Code == "40P01" || pgErr.Code == "40001") {
		return shared.Conflict("hay otra operación en curso sobre esos fondos, lote o periodo; espera un momento e intenta de nuevo, no se guardó ningún cambio a la mitad")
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

// SetMFALastCounter consume el código TOTP de forma atómica: la UPDATE
// solo avanza el contador si el presentado es mayor que el último
// aceptado, y devuelve true únicamente si tocó 1 fila. El mismo código
// presentado dos veces a la vez se acepta una sola vez; quien llama no
// debe dar por bueno el MFA si devuelve false.
func (r UserRepo) SetMFALastCounter(ctx context.Context, userID string, counter int64) (bool, error) {
	ct, err := r.Pool.Exec(ctx, `UPDATE users SET mfa_last_counter=$2 WHERE id=$1 AND COALESCE(mfa_last_counter,0)<$2`, userID, counter)
	if err != nil {
		return false, mapErr(err)
	}
	return ct.RowsAffected() == 1, nil
}

// ConsumeMFARecoveryCode gasta un código de recuperación en una sola
// UPDATE atómica: exige MFA activo y que el hash siga en la lista, y lo
// quita de la lista guardada sin leerla ni reescribirla desde memoria.
// Devuelve true únicamente si tocó 1 fila: el mismo código en carrera se
// acepta una vez, y gastar otro código no resucita el ya consumido.
func (r UserRepo) ConsumeMFARecoveryCode(ctx context.Context, userID, recoveryHash string) (bool, error) {
	if recoveryHash == "" {
		return false, nil
	}
	ct, err := r.Pool.Exec(ctx, `UPDATE users SET mfa_recovery_hashes=array_to_string(array_remove(string_to_array(COALESCE(mfa_recovery_hashes,''),','),$2),',') WHERE id=$1 AND COALESCE(mfa_enabled,false)=true AND $2=ANY(string_to_array(COALESCE(mfa_recovery_hashes,''),','))`, userID, recoveryHash)
	if err != nil {
		return false, mapErr(err)
	}
	return ct.RowsAffected() == 1, nil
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
