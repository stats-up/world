// Package store guarda el estado del panel en SQLite.
package store

import (
	"database/sql"
	"errors"
	"fmt"

	_ "modernc.org/sqlite"
)

var ErrNotFound = errors.New("no encontrado")

type Store struct {
	db *sql.DB
}

func Open(path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// Una sola conexión: evita SQLITE_BUSY y la carga del panel es baja.
	// Consecuencia: nunca hacer una consulta mientras se itera otra (rows abiertos).
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrando base de datos: %w", err)
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

// Cada elemento es una versión del esquema; nunca editar una ya publicada, solo agregar al final.
var migrations = []string{
	`CREATE TABLE users (
		id            INTEGER PRIMARY KEY,
		email         TEXT NOT NULL UNIQUE,
		password_hash TEXT NOT NULL,
		totp_secret   TEXT NOT NULL DEFAULT '',
		totp_enabled  INTEGER NOT NULL DEFAULT 0,
		created_at    INTEGER NOT NULL
	);
	CREATE TABLE sessions (
		token_hash  TEXT PRIMARY KEY,
		user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		csrf        TEXT NOT NULL,
		mfa_pending INTEGER NOT NULL DEFAULT 0,
		expires_at  INTEGER NOT NULL
	);
	CREATE TABLE settings (
		key   TEXT PRIMARY KEY,
		value TEXT NOT NULL
	);
	CREATE TABLE sites (
		id             INTEGER PRIMARY KEY,
		name           TEXT NOT NULL UNIQUE,
		repo_url       TEXT NOT NULL,
		branch         TEXT NOT NULL DEFAULT 'main',
		kind           TEXT NOT NULL DEFAULT 'php',
		php_version    TEXT NOT NULL DEFAULT '8.3',
		php_extensions TEXT NOT NULL DEFAULT '',
		build_assets   INTEGER NOT NULL DEFAULT 1,
		autorun        INTEGER NOT NULL DEFAULT 0,
		port           INTEGER NOT NULL DEFAULT 8080,
		domains        TEXT NOT NULL DEFAULT '',
		env_enc        BLOB,
		deploy_key_pub TEXT NOT NULL DEFAULT '',
		deploy_key_enc BLOB,
		memory_mb      INTEGER NOT NULL DEFAULT 0,
		cpus           REAL NOT NULL DEFAULT 0,
		current_image  TEXT NOT NULL DEFAULT '',
		created_at     INTEGER NOT NULL
	);
	CREATE TABLE deployments (
		id          INTEGER PRIMARY KEY,
		site_id     INTEGER NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
		status      TEXT NOT NULL,
		commit_sha  TEXT NOT NULL DEFAULT '',
		error       TEXT NOT NULL DEFAULT '',
		started_at  INTEGER NOT NULL,
		finished_at INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX deployments_site ON deployments(site_id, id DESC);`,

	// 2: auto-deploy (world revisa la rama cada minuto y despliega si hay commits nuevos)
	`ALTER TABLE sites ADD COLUMN auto_deploy INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE sites ADD COLUMN last_check_at INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE sites ADD COLUMN last_remote_sha TEXT NOT NULL DEFAULT '';
	ALTER TABLE sites ADD COLUMN last_check_error TEXT NOT NULL DEFAULT '';
	ALTER TABLE deployments ADD COLUMN source TEXT NOT NULL DEFAULT 'manual';`,

	// 3: carpetas persistentes, cron por sitio (ej: schedule:run) y redirección de alias al dominio principal
	`ALTER TABLE sites ADD COLUMN persist_paths TEXT NOT NULL DEFAULT '';
	ALTER TABLE sites ADD COLUMN cron_command TEXT NOT NULL DEFAULT '';
	ALTER TABLE sites ADD COLUMN redirect_aliases INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE sites ADD COLUMN last_cron_at INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE sites ADD COLUMN last_cron_exit INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE sites ADD COLUMN last_cron_ms INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE sites ADD COLUMN last_cron_output TEXT NOT NULL DEFAULT '';`,

	// 4: monitoreo. res = segundos que cubre cada fila (60 = detalle, 900 = resumen de 15 min).
	`CREATE TABLE metrics_host (
		res        INTEGER NOT NULL,
		ts         INTEGER NOT NULL,
		cpu        REAL    NOT NULL,
		mem_used   INTEGER NOT NULL,
		mem_total  INTEGER NOT NULL,
		swap_used  INTEGER NOT NULL,
		swap_total INTEGER NOT NULL,
		disk_used  INTEGER NOT NULL,
		disk_total INTEGER NOT NULL,
		load1      REAL    NOT NULL,
		PRIMARY KEY (res, ts)
	) WITHOUT ROWID;
	CREATE TABLE metrics_ctr (
		key       TEXT    NOT NULL,
		res       INTEGER NOT NULL,
		ts        INTEGER NOT NULL,
		cpu       REAL    NOT NULL,
		mem       INTEGER NOT NULL,
		mem_limit INTEGER NOT NULL,
		net_rx    REAL    NOT NULL,
		net_tx    REAL    NOT NULL,
		blk_r     REAL    NOT NULL,
		blk_w     REAL    NOT NULL,
		restarts  INTEGER NOT NULL,
		oom       INTEGER NOT NULL,
		PRIMARY KEY (key, res, ts)
	) WITHOUT ROWID;
	CREATE INDEX metrics_ctr_ts ON metrics_ctr (res, ts);`,

	// 5: importación de correos desde otro servidor (imapsync) hacia un buzón de Stalwart.
	// La contraseña de origen no se guarda: solo viaja al contenedor mientras corre.
	`CREATE TABLE mail_imports (
		id          INTEGER PRIMARY KEY,
		account_id  TEXT    NOT NULL,
		email       TEXT    NOT NULL,
		host        TEXT    NOT NULL,
		port        INTEGER NOT NULL,
		src_user    TEXT    NOT NULL,
		status      TEXT    NOT NULL,
		error       TEXT    NOT NULL DEFAULT '',
		copied      INTEGER NOT NULL DEFAULT 0,
		total       INTEGER NOT NULL DEFAULT 0,
		bytes       INTEGER NOT NULL DEFAULT 0,
		started_at  INTEGER NOT NULL,
		finished_at INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX mail_imports_account ON mail_imports (account_id, id DESC);`,

	// 6: avance separado en revisados (incluye los que ya estaban) y migrados.
	`ALTER TABLE mail_imports ADD COLUMN processed INTEGER NOT NULL DEFAULT 0;`,

	// 7: buckets S3 que world mide (solo lectura) y el tamaño de sus carpetas en el último escaneo.
	`CREATE TABLE buckets (
		id            INTEGER PRIMARY KEY,
		name          TEXT    NOT NULL,
		bucket        TEXT    NOT NULL,
		region        TEXT    NOT NULL,
		endpoint      TEXT    NOT NULL DEFAULT '',
		access_key    TEXT    NOT NULL,
		secret_enc    BLOB    NOT NULL,
		created_at    INTEGER NOT NULL,
		scan_status   TEXT    NOT NULL DEFAULT '',
		scan_error    TEXT    NOT NULL DEFAULT '',
		scanned_at    INTEGER NOT NULL DEFAULT 0,
		scan_ms       INTEGER NOT NULL DEFAULT 0,
		total_bytes   INTEGER NOT NULL DEFAULT 0,
		total_objects INTEGER NOT NULL DEFAULT 0,
		truncated     INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE bucket_folders (
		bucket_id  INTEGER NOT NULL REFERENCES buckets(id) ON DELETE CASCADE,
		prefix     TEXT    NOT NULL,
		parent     TEXT    NOT NULL,
		bytes      INTEGER NOT NULL,
		objects    INTEGER NOT NULL,
		file_bytes INTEGER NOT NULL,
		files      INTEGER NOT NULL,
		PRIMARY KEY (bucket_id, prefix)
	);
	CREATE INDEX bucket_folders_parent ON bucket_folders (bucket_id, parent, bytes DESC);`,

	// 8: migraciones de bases MySQL/MariaDB hacia MainDB (la contraseña de origen no se guarda).
	`CREATE TABLE db_migrations (
		id           INTEGER PRIMARY KEY,
		src_host     TEXT    NOT NULL,
		src_port     INTEGER NOT NULL,
		src_user     TEXT    NOT NULL,
		src_db       TEXT    NOT NULL,
		dst_db       TEXT    NOT NULL,
		status       TEXT    NOT NULL,
		error        TEXT    NOT NULL DEFAULT '',
		tables_total INTEGER NOT NULL DEFAULT 0,
		tables_done  INTEGER NOT NULL DEFAULT 0,
		bytes_est    INTEGER NOT NULL DEFAULT 0,
		started_at   INTEGER NOT NULL,
		finished_at  INTEGER NOT NULL DEFAULT 0
	);`,

	// 9: filas y bytes estimados por tabla del origen (avance por registros).
	`ALTER TABLE db_migrations ADD COLUMN table_stats TEXT NOT NULL DEFAULT '';`,

	// 10: otras instancias MySQL/MariaDB para el explorador (la contraseña va cifrada).
	`CREATE TABLE db_instances (
		id         INTEGER PRIMARY KEY,
		name       TEXT    NOT NULL,
		host       TEXT    NOT NULL,
		port       INTEGER NOT NULL,
		user       TEXT    NOT NULL,
		pass_enc   BLOB    NOT NULL,
		created_at INTEGER NOT NULL
	);`,

	// 11: cómo se reemplaza el contenedor en un deploy y cuánto se espera al detenerlo.
	`ALTER TABLE sites ADD COLUMN deploy_mode TEXT NOT NULL DEFAULT 'rolling';
	ALTER TABLE sites ADD COLUMN stop_timeout INTEGER NOT NULL DEFAULT 0;`,

	// 12: alias que redirigen al principal aunque los demás no (ej. solo el www).
	`ALTER TABLE sites ADD COLUMN redirect_domains TEXT NOT NULL DEFAULT '';`,

	// 13: backups de la base de datos de cada sitio (se activan por sitio).
	`CREATE TABLE backup_configs (
		site_id   INTEGER PRIMARY KEY,
		enabled   INTEGER NOT NULL DEFAULT 0,
		dest      TEXT NOT NULL DEFAULT 'disk',
		bucket_id INTEGER NOT NULL DEFAULT 0,
		days      TEXT NOT NULL DEFAULT '1234567',
		hours     TEXT NOT NULL DEFAULT '3',
		keep      INTEGER NOT NULL DEFAULT 7
	);
	CREATE TABLE backups (
		id            INTEGER PRIMARY KEY AUTOINCREMENT,
		site_id       INTEGER NOT NULL,
		site_name     TEXT NOT NULL,
		db_name       TEXT NOT NULL DEFAULT '',
		source        TEXT NOT NULL,
		status        TEXT NOT NULL,
		error         TEXT NOT NULL DEFAULT '',
		bytes         INTEGER NOT NULL DEFAULT 0,
		file          TEXT NOT NULL DEFAULT '',
		on_disk       INTEGER NOT NULL DEFAULT 0,
		bucket_id     INTEGER NOT NULL DEFAULT 0,
		bucket_key    TEXT NOT NULL DEFAULT '',
		started_at    INTEGER NOT NULL,
		finished_at   INTEGER NOT NULL DEFAULT 0,
		restored_at   INTEGER NOT NULL DEFAULT 0,
		restore_error TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX backups_site ON backups(site_id, started_at);`,
	// 14: seguridad del panel: datos de cada sesión e historial de accesos.
	`ALTER TABLE sessions ADD COLUMN ip TEXT NOT NULL DEFAULT '';
	ALTER TABLE sessions ADD COLUMN user_agent TEXT NOT NULL DEFAULT '';
	ALTER TABLE sessions ADD COLUMN created_at INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE sessions ADD COLUMN last_seen INTEGER NOT NULL DEFAULT 0;
	CREATE TABLE login_events (
		id           INTEGER PRIMARY KEY AUTOINCREMENT,
		at           INTEGER NOT NULL,
		user_id      INTEGER NOT NULL DEFAULT 0,
		email        TEXT NOT NULL DEFAULT '',
		ip           TEXT NOT NULL DEFAULT '',
		ip_key       TEXT NOT NULL DEFAULT '',
		user_agent   TEXT NOT NULL DEFAULT '',
		result       TEXT NOT NULL,
		new_ip       INTEGER NOT NULL DEFAULT 0,
		session_hash TEXT NOT NULL DEFAULT '',
		ack          INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX login_events_at ON login_events(at);
	CREATE INDEX login_events_user ON login_events(user_id, result, ip_key);`,
	// 15: cuándo se borró de MainDB la base a medias de una migración fallida.
	`ALTER TABLE db_migrations ADD COLUMN dropped_at INTEGER NOT NULL DEFAULT 0;`,
	// 16: correo de respaldo de cada buzón (para recuperar la contraseña desde el webmail).
	`CREATE TABLE mail_recovery (
		account_id TEXT PRIMARY KEY,           -- id de la cuenta en Stalwart
		email      TEXT NOT NULL COLLATE NOCASE, -- dirección del buzón
		recovery   TEXT NOT NULL,              -- correo de respaldo (externo al buzón)
		updated_at INTEGER NOT NULL
	);
	CREATE UNIQUE INDEX mail_recovery_email ON mail_recovery(email);`,
	// 17: enlaces de "olvidé mi contraseña" del webmail (se guarda el hash del código, no el código).
	`CREATE TABLE mail_recovery_codes (
		code_hash  TEXT PRIMARY KEY,
		account_id TEXT NOT NULL,
		email      TEXT NOT NULL COLLATE NOCASE,
		created_at INTEGER NOT NULL,
		expires_at INTEGER NOT NULL,           -- 0 = anulado (se pidió otro enlace o cambió el respaldo)
		used_at    INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX mail_recovery_codes_account ON mail_recovery_codes(account_id, created_at);`,
	// 18: cifrado de respaldos (age): llavero y llave usada en cada respaldo.
	`CREATE TABLE backup_keys (
		id           INTEGER PRIMARY KEY,
		recipient    TEXT NOT NULL UNIQUE,      -- llave pública age1… (identifica la llave)
		identity_enc BLOB NOT NULL,             -- llave privada AGE-SECRET-KEY-1…, cifrada con secret.key
		origin       TEXT NOT NULL,             -- generated | imported
		active       INTEGER NOT NULL DEFAULT 0, -- la que cifra los respaldos nuevos (a lo más una)
		created_at   INTEGER NOT NULL
	);
	ALTER TABLE backups ADD COLUMN key_recipient TEXT NOT NULL DEFAULT '';`,

	// 19: % de CPU que retuvo el proveedor (steal)
	`ALTER TABLE metrics_host ADD COLUMN steal REAL NOT NULL DEFAULT 0;`,
}

func (s *Store) migrate() error {
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	for i := version; i < len(migrations); i++ {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migración %d: %w", i+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) Setting(key string) string {
	var v string
	s.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	return v
}

func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
