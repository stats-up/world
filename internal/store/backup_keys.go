package store

import (
	"errors"
	"time"
)

// Llavero del cifrado de respaldos (age). La llave privada se guarda cifrada con secret.key; la
// pública (recipient, "age1…") la identifica.

const (
	KeyGenerated = "generated"
	KeyImported  = "imported"
)

var ErrKeyExists = errors.New("esa llave ya está en el llavero")

type BackupKey struct {
	ID          int64
	Recipient   string
	IdentityEnc []byte
	Origin      string
	Active      bool
	CreatedAt   time.Time
	Backups     int // respaldos que la usan
}

// Short: identificador corto para mostrar.
func (k *BackupKey) Short() string { return KeyShort(k.Recipient) }

// KeyShort acorta una llave pública age1… a sus últimos 8 caracteres.
func KeyShort(recipient string) string {
	if len(recipient) < 12 {
		return recipient
	}
	return "…" + recipient[len(recipient)-8:]
}

// BackupKeys: el llavero, la activa primero.
func (s *Store) BackupKeys() ([]*BackupKey, error) {
	rows, err := s.db.Query(`SELECT k.id, k.recipient, k.identity_enc, k.origin, k.active, k.created_at,
		(SELECT COUNT(*) FROM backups b WHERE b.key_recipient = k.recipient)
		FROM backup_keys k ORDER BY k.active DESC, k.created_at DESC, k.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*BackupKey
	for rows.Next() {
		var k BackupKey
		var active int
		var created int64
		if err := rows.Scan(&k.ID, &k.Recipient, &k.IdentityEnc, &k.Origin, &active, &created, &k.Backups); err != nil {
			return nil, err
		}
		k.Active, k.CreatedAt = active == 1, time.Unix(created, 0)
		out = append(out, &k)
	}
	return out, rows.Err()
}

// ActiveBackupKey: la llave que cifra los respaldos nuevos (nil = sin cifrado).
func (s *Store) ActiveBackupKey() (*BackupKey, error) {
	keys, err := s.BackupKeys()
	if err != nil {
		return nil, err
	}
	if len(keys) > 0 && keys[0].Active {
		return keys[0], nil
	}
	return nil, nil
}

// AddBackupKey agrega una llave al llavero; con active, pasa a ser la que cifra los respaldos nuevos.
func (s *Store) AddBackupKey(recipient string, identityEnc []byte, origin string, active bool) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var n int
	tx.QueryRow(`SELECT COUNT(*) FROM backup_keys WHERE recipient = ?`, recipient).Scan(&n)
	if n > 0 {
		return 0, ErrKeyExists
	}
	if active {
		if _, err := tx.Exec(`UPDATE backup_keys SET active = 0`); err != nil {
			return 0, err
		}
	}
	res, err := tx.Exec(`INSERT INTO backup_keys (recipient, identity_enc, origin, active, created_at) VALUES (?, ?, ?, ?, ?)`,
		recipient, identityEnc, origin, boolInt(active), time.Now().Unix())
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	return id, tx.Commit()
}

// SetActiveBackupKey elige la llave de los respaldos nuevos (0 = dejar de cifrar).
func (s *Store) SetActiveBackupKey(id int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE backup_keys SET active = 0`); err != nil {
		return err
	}
	if id > 0 {
		res, err := tx.Exec(`UPDATE backup_keys SET active = 1 WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
	}
	return tx.Commit()
}

// DeleteBackupKey quita una llave que no usa ningún respaldo y no es la activa.
func (s *Store) DeleteBackupKey(id int64) error {
	res, err := s.db.Exec(`DELETE FROM backup_keys WHERE id = ? AND active = 0
		AND NOT EXISTS (SELECT 1 FROM backups b WHERE b.key_recipient = backup_keys.recipient)`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("solo se quitan llaves que no están activas y que ningún respaldo de la lista usa")
	}
	return nil
}

// ImportBackup agrega a la lista un respaldo encontrado en el bucket (si no estaba ya).
func (s *Store) ImportBackup(b *Backup) (bool, error) {
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM backups WHERE bucket_id = ? AND bucket_key = ?`, b.BucketID, b.BucketKey).Scan(&n)
	if n > 0 {
		return false, nil
	}
	t := b.StartedAt.Unix()
	_, err := s.db.Exec(`INSERT INTO backups (site_id, site_name, db_name, source, status, bytes, file, on_disk, bucket_id, bucket_key,
		key_recipient, started_at, finished_at) VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, ?, '', ?, ?)`,
		b.SiteID, b.SiteName, b.DBName, BackupFromBucket, BackupOK, b.Bytes, b.File, b.BucketID, b.BucketKey, t, t)
	return err == nil, err
}
