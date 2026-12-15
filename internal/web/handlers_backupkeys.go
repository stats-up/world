package web

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"world/internal/auth"
	"world/internal/backup"
	"world/internal/store"
)

// Ajustes → Respaldos: cifrado de respaldos con una llave age. La llave se muestra al generarla y,
// después, solo con contraseña y código 2FA. Importar una llave (de otro world) no expone nada.

func (s *Server) backupKeysPage(w http.ResponseWriter, r *http.Request) {
	s.renderBackupKeys(w, r, "", "")
}

func (s *Server) renderBackupKeys(w http.ResponseWriter, r *http.Request, errMsg, revealErr string) {
	keys, err := s.st.BackupKeys()
	if err != nil && errMsg == "" {
		errMsg = err.Error()
	}
	var active *store.BackupKey
	if len(keys) > 0 && keys[0].Active {
		active = keys[0]
	}
	s.render(w, r, "backup_keys", data{"Keys": keys, "Active": active, "Error": errMsg, "RevealError": revealErr})
}

// showKey muestra una llave (al generarla o al pedirla con contraseña y 2FA).
func (s *Server) showKey(w http.ResponseWriter, r *http.Request, k *store.BackupKey, fresh bool) {
	identity, err := s.box.OpenString(k.IdentityEnc)
	if err != nil {
		s.renderBackupKeys(w, r, "No se pudo descifrar la llave (¿cambió secret.key?).", "")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	host := s.st.Setting("panel_domain")
	label := ""
	if host != "" {
		label = " (" + host + ")"
	}
	s.render(w, r, "backup_key_show", data{"Key": k, "Fresh": fresh,
		"File": backup.KeyFile(identity, k.Recipient, label), "FileName": "llave-respaldos-world-" + strings.TrimPrefix(k.Short(), "…") + ".txt"})
}

func (s *Server) keyFromPath(r *http.Request) (*store.BackupKey, bool) {
	id, _ := strconv.ParseInt(r.PathValue("kid"), 10, 64)
	return s.keyFromID(id)
}

// backupKeyGenerate crea una llave nueva (todavía sin usar) y la muestra para guardarla.
func (s *Server) backupKeyGenerate(w http.ResponseWriter, r *http.Request) {
	identity, recipient, err := backup.GenerateKey()
	if err != nil {
		s.renderBackupKeys(w, r, err.Error(), "")
		return
	}
	id, err := s.st.AddBackupKey(recipient, s.box.SealString(identity), store.KeyGenerated, false)
	if err != nil {
		s.renderBackupKeys(w, r, err.Error(), "")
		return
	}
	auditObject(r, "llave "+store.KeyShort(recipient))
	k, _ := s.keyFromID(id)
	s.showKey(w, r, k, true)
}

func (s *Server) keyFromID(id int64) (*store.BackupKey, bool) {
	keys, _ := s.st.BackupKeys()
	for _, k := range keys {
		if k.ID == id {
			return k, true
		}
	}
	return nil, false
}

// backupKeyActivate la deja como la llave de los respaldos nuevos.
func (s *Server) backupKeyActivate(w http.ResponseWriter, r *http.Request) {
	k, ok := s.keyFromPath(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	auditObject(r, "llave "+k.Short())
	if k.Origin == store.KeyGenerated && k.Backups == 0 && r.FormValue("saved") != "1" {
		s.setFlash(w, "error", "Marca que guardaste la llave antes de activarla: sin ella no podrás abrir los respaldos fuera de este servidor.")
		redirect(w, r, "/settings/backups")
		return
	}
	if err := s.st.SetActiveBackupKey(k.ID); err != nil {
		s.setFlash(w, "error", err.Error())
	} else {
		s.setFlash(w, "ok", "Listo: los respaldos nuevos se cifran con la llave "+k.Short()+". Los anteriores quedan como estaban.")
	}
	redirect(w, r, "/settings/backups")
}

// backupKeyDeactivate deja de cifrar los respaldos nuevos (las llaves se conservan para abrir los cifrados).
func (s *Server) backupKeyDeactivate(w http.ResponseWriter, r *http.Request) {
	if err := s.st.SetActiveBackupKey(0); err != nil {
		s.setFlash(w, "error", err.Error())
	} else {
		s.setFlash(w, "ok", "Los respaldos nuevos ya no se cifran. Las llaves siguen en el llavero para abrir los cifrados.")
	}
	redirect(w, r, "/settings/backups")
}

// backupKeyDelete quita una llave que ningún respaldo usa.
func (s *Server) backupKeyDelete(w http.ResponseWriter, r *http.Request) {
	k, ok := s.keyFromPath(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	auditObject(r, "llave "+k.Short())
	if err := s.st.DeleteBackupKey(k.ID); err != nil {
		s.setFlash(w, "error", err.Error())
	} else {
		s.setFlash(w, "ok", "Llave "+k.Short()+" quitada del llavero.")
	}
	redirect(w, r, "/settings/backups")
}

// backupKeyReveal muestra una llave guardada, con contraseña y código 2FA.
func (s *Server) backupKeyReveal(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.FormValue("key"), 10, 64)
	k, ok := s.keyFromID(id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	auditObject(r, "llave "+k.Short())
	user := currentUser(r)
	if !auth.CheckPassword(user.PasswordHash, r.FormValue("password")) {
		auditFail(r, "contraseña incorrecta")
		s.renderBackupKeys(w, r, "", "Contraseña incorrecta.")
		return
	}
	if user.TOTPEnabled && !s.checkCode(user, r.FormValue("code")) {
		auditFail(r, "código 2FA incorrecto")
		s.renderBackupKeys(w, r, "", "Código 2FA incorrecto.")
		return
	}
	s.showKey(w, r, k, false)
}

// backupKeyImport agrega una llave de otro world (pegada o en archivo).
func (s *Server) backupKeyImport(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	text := r.FormValue("key")
	if f, _, err := r.FormFile("file"); err == nil {
		b, _ := io.ReadAll(io.LimitReader(f, 16<<10))
		f.Close()
		if strings.TrimSpace(string(b)) != "" {
			text = string(b)
		}
	}
	identity, recipient, err := backup.ParseKey(text)
	if err != nil {
		s.renderBackupKeys(w, r, err.Error(), "")
		return
	}
	auditObject(r, "llave "+store.KeyShort(recipient))
	active := r.FormValue("active") == "1"
	if _, err := s.st.AddBackupKey(recipient, s.box.SealString(identity), store.KeyImported, active); err != nil {
		if errors.Is(err, store.ErrKeyExists) {
			s.renderBackupKeys(w, r, "Esa llave ya está en el llavero ("+store.KeyShort(recipient)+").", "")
			return
		}
		s.renderBackupKeys(w, r, err.Error(), "")
		return
	}
	msg := "Llave " + store.KeyShort(recipient) + " importada: ya puedes restaurar los respaldos cifrados con ella."
	if active {
		msg += " Además, los respaldos nuevos se cifran con ella."
	}
	s.setFlash(w, "ok", msg)
	redirect(w, r, "/settings/backups")
}
