package store

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Correo de respaldo de los buzones. Stalwart no tiene un campo para esto, así que lo guarda world.
// Lo usa el webmail para "olvidé mi contraseña": envía ahí el enlace para cambiarla.

// MailRecovery devuelve el correo de respaldo del buzón ("" si no tiene).
func (s *Store) MailRecovery(accountID string) string {
	var v string
	s.db.QueryRow(`SELECT recovery FROM mail_recovery WHERE account_id = ?`, accountID).Scan(&v)
	return v
}

// MailRecoveryByEmail busca por la dirección del buzón (sin distinguir mayúsculas).
func (s *Store) MailRecoveryByEmail(email string) (accountID, recovery string, err error) {
	err = s.db.QueryRow(`SELECT account_id, recovery FROM mail_recovery WHERE email = ?`, strings.TrimSpace(email)).Scan(&accountID, &recovery)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	return accountID, recovery, err
}

// SetMailRecovery guarda el correo de respaldo; vacío lo quita.
func (s *Store) SetMailRecovery(accountID, email, recovery string) error {
	if recovery == "" {
		return s.DeleteMailRecovery(accountID)
	}
	if prev := s.MailRecovery(accountID); prev != recovery {
		// Un enlace ya enviado al respaldo anterior deja de servir.
		if err := s.CancelRecoveryCodes(accountID); err != nil {
			return err
		}
	}
	_, err := s.db.Exec(`INSERT INTO mail_recovery (account_id, email, recovery, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(account_id) DO UPDATE SET email = excluded.email, recovery = excluded.recovery, updated_at = excluded.updated_at`,
		accountID, email, recovery, time.Now().Unix())
	return err
}

func (s *Store) DeleteMailRecovery(accountID string) error {
	if _, err := s.db.Exec(`DELETE FROM mail_recovery_codes WHERE account_id = ?`, accountID); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM mail_recovery WHERE account_id = ?`, accountID)
	return err
}

// DeleteMailRecoveryDomain borra los de todos los buzones de un dominio eliminado.
func (s *Store) DeleteMailRecoveryDomain(domain string) error {
	like := "%@" + likeEscape(domain)
	if _, err := s.db.Exec(`DELETE FROM mail_recovery_codes WHERE email LIKE ? ESCAPE '\'`, like); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM mail_recovery WHERE email LIKE ? ESCAPE '\'`, like)
	return err
}

func likeEscape(v string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(v)
}
