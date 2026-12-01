package store

import (
	"database/sql"
	"errors"
	"time"
)

// Enlaces de "olvidé mi contraseña" del webmail. El código viaja en el enlace del correo; aquí solo
// se guarda su hash, así que una copia de la base no sirve para usar los enlaces vigentes.

// ErrRecoveryCode: el código no existe, venció, se anuló o ya se usó (para el usuario: "expirado").
var ErrRecoveryCode = errors.New("enlace de recuperación inválido o expirado")

// RecoveryCode es un enlace vigente.
type RecoveryCode struct {
	AccountID string
	Email     string
	ExpiresAt time.Time
}

// RecoveryCodesSince cuenta los enlaces pedidos para el buzón desde t (límite de solicitudes).
func (s *Store) RecoveryCodesSince(accountID string, t time.Time) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM mail_recovery_codes WHERE account_id = ? AND created_at >= ?`,
		accountID, t.Unix()).Scan(&n)
	return n, err
}

// CreateRecoveryCode anula los enlaces anteriores del buzón y guarda el nuevo.
func (s *Store) CreateRecoveryCode(codeHash, accountID, email string, now time.Time, ttl time.Duration) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE mail_recovery_codes SET expires_at = 0 WHERE account_id = ? AND used_at = 0`, accountID); err != nil {
		return err
	}
	// Limpieza: lo de más de un día ya no sirve ni para el límite de solicitudes.
	if _, err := tx.Exec(`DELETE FROM mail_recovery_codes WHERE created_at < ?`, now.Add(-24*time.Hour).Unix()); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO mail_recovery_codes (code_hash, account_id, email, created_at, expires_at) VALUES (?, ?, ?, ?, ?)`,
		codeHash, accountID, email, now.Unix(), now.Add(ttl).Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

// RecoveryCodeValid devuelve el enlace si sigue vigente (no lo consume: abrir el enlace no basta).
func (s *Store) RecoveryCodeValid(codeHash string, now time.Time) (*RecoveryCode, error) {
	var c RecoveryCode
	var exp int64
	err := s.db.QueryRow(`SELECT account_id, email, expires_at FROM mail_recovery_codes
		WHERE code_hash = ? AND used_at = 0 AND expires_at > ?`, codeHash, now.Unix()).Scan(&c.AccountID, &c.Email, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrRecoveryCode
	}
	if err != nil {
		return nil, err
	}
	c.ExpiresAt = time.Unix(exp, 0)
	return &c, nil
}

// UseRecoveryCode marca el enlace como usado, de forma atómica: si dos confirmaciones llegan a la
// vez, solo una lo consigue.
func (s *Store) UseRecoveryCode(codeHash string, now time.Time) (*RecoveryCode, error) {
	c, err := s.RecoveryCodeValid(codeHash, now)
	if err != nil {
		return nil, err
	}
	res, err := s.db.Exec(`UPDATE mail_recovery_codes SET used_at = ? WHERE code_hash = ? AND used_at = 0 AND expires_at > ?`,
		now.Unix(), codeHash, now.Unix())
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, ErrRecoveryCode
	}
	return c, nil
}

// ReleaseRecoveryCode deja el enlace sin usar otra vez (si no se pudo cambiar la contraseña).
func (s *Store) ReleaseRecoveryCode(codeHash string) error {
	_, err := s.db.Exec(`UPDATE mail_recovery_codes SET used_at = 0 WHERE code_hash = ?`, codeHash)
	return err
}

// CancelRecoveryCodes anula los enlaces sin usar del buzón (cambió su respaldo o su contraseña).
func (s *Store) CancelRecoveryCodes(accountID string) error {
	_, err := s.db.Exec(`UPDATE mail_recovery_codes SET expires_at = 0 WHERE account_id = ? AND used_at = 0`, accountID)
	return err
}
