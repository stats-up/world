package web

import (
	"context"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"world/internal/audit"
	"world/internal/auth"
	"world/internal/backup"
	"world/internal/config"
	"world/internal/secret"
	"world/internal/store"
)

func TestBackupKeysFlow(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "w.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	box, err := secret.LoadOrCreate(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{pages: map[string]*template.Template{}, st: st, box: box, cfg: config.Config{DataDir: dir}, audit: audit.New(filepath.Join(dir, "audit"))}
	if err := s.parseTemplates(); err != nil {
		t.Fatal(err)
	}
	hash, _ := auth.HashPassword("clave-correcta-123")
	user := &store.User{ID: 1, Email: "admin@x.cl", PasswordHash: hash}
	post := func(pattern string, h http.HandlerFunc, path string, form url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req = req.WithContext(context.WithValue(req.Context(), userKey, user))
		mux := http.NewServeMux()
		mux.Handle(pattern, s.audited(pattern, h))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// Generar: muestra la llave una vez, todavía sin activar.
	rec := post("POST /settings/backups/generate", s.backupKeyGenerate, "/settings/backups/generate", nil)
	body := rec.Body.String()
	if !strings.Contains(body, "AGE-SECRET-KEY-1") || !strings.Contains(body, "Guardé la llave") || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("generar: %d %s", rec.Code, body[:200])
	}
	keys, _ := st.BackupKeys()
	if len(keys) != 1 || keys[0].Active {
		t.Fatalf("llavero: %+v", keys)
	}
	kid := "/settings/backups/keys/" + strconv.FormatInt(keys[0].ID, 10)
	secret1, _ := box.OpenString(keys[0].IdentityEnc)
	// Activar sin marcar que la guardó: no se activa.
	post("POST /settings/backups/keys/{kid}/activate", s.backupKeyActivate, kid+"/activate", nil)
	if k, _ := st.ActiveBackupKey(); k != nil {
		t.Fatal("se activó sin confirmar que se guardó la llave")
	}
	post("POST /settings/backups/keys/{kid}/activate", s.backupKeyActivate, kid+"/activate", url.Values{"saved": {"1"}})
	if k, _ := st.ActiveBackupKey(); k == nil {
		t.Fatal("no se activó")
	}
	// Ver la llave: con contraseña incorrecta no se muestra.
	rec = post("POST /settings/backups/reveal", s.backupKeyReveal, "/settings/backups/reveal", url.Values{"key": {strconv.FormatInt(keys[0].ID, 10)}, "password": {"otra"}})
	if strings.Contains(rec.Body.String(), secret1) || !strings.Contains(rec.Body.String(), "Contraseña incorrecta") {
		t.Error("mostró la llave con contraseña incorrecta")
	}
	rec = post("POST /settings/backups/reveal", s.backupKeyReveal, "/settings/backups/reveal", url.Values{"key": {strconv.FormatInt(keys[0].ID, 10)}, "password": {"clave-correcta-123"}})
	if !strings.Contains(rec.Body.String(), secret1) {
		t.Error("no mostró la llave con la contraseña correcta")
	}
	// Importar: una inválida se rechaza; una válida queda en el llavero sin activarse.
	rec = post("POST /settings/backups/import", s.backupKeyImport, "/settings/backups/import", url.Values{"key": {"no es llave"}})
	if !strings.Contains(rec.Body.String(), "no es una llave de respaldos válida") {
		t.Error("aceptó una llave inválida")
	}
	other, _, _ := backup.GenerateKey()
	post("POST /settings/backups/import", s.backupKeyImport, "/settings/backups/import", url.Values{"key": {"# comentario\n" + other}})
	keys, _ = st.BackupKeys()
	if len(keys) != 2 || keys[1].Origin != store.KeyImported || keys[1].Active {
		t.Fatalf("importada: %+v", keys)
	}
	// La página del llavero.
	req := httptest.NewRequest("GET", "/settings/backups", nil)
	req = req.WithContext(context.WithValue(req.Context(), userKey, user))
	rec = httptest.NewRecorder()
	s.backupKeysPage(rec, req)
	if b := rec.Body.String(); !strings.Contains(b, "cifrando con") || !strings.Contains(b, "importada") || strings.Contains(b, secret1) || strings.Contains(b, other) {
		t.Error("página del llavero")
	}
	// Todo quedó en la auditoría, sin la llave.
	s.audit.Close()
	events, _, _ := s.audit.Day(s.audit.Today())
	var actions []string
	for _, e := range events {
		actions = append(actions, e.Action+"="+e.Result)
		if strings.Contains(e.Detail+e.Object, secret1) || strings.Contains(e.Detail+e.Object, other) {
			t.Error("la llave quedó en la auditoría")
		}
	}
	got := strings.Join(actions, " | ")
	for _, w := range []string{"respaldos: generar llave de cifrado=ok", "respaldos: activar llave=error", "respaldos: activar llave=ok",
		"respaldos: ver llave=error", "respaldos: ver llave=ok", "respaldos: importar llave=error", "respaldos: importar llave=ok"} {
		if !strings.Contains(got, w) {
			t.Errorf("falta %q en %s", w, got)
		}
	}
}

func TestBackupScanPagesRender(t *testing.T) {
	s := &Server{pages: map[string]*template.Template{}}
	if err := s.parseTemplates(); err != nil {
		t.Fatal(err)
	}
	site := &store.Site{ID: 7, Name: "tienda"}
	d := data{"Site": site, "Bucket": &store.Bucket{ID: 2, Name: "Respaldos"}, "Folders": []string{"blog", "tienda", "tienda-vieja"},
		"CSRF": "tok", "User": &store.User{Email: "a@x.cl"}, "Path": "/sites/7/backups/scan"}
	var out strings.Builder
	if err := s.pages["site_backup_scan"].ExecuteTemplate(&out, "layout", d); err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{`value="tienda" required checked`, `value="tienda-vieja" required>`, "mismo nombre", `name="bucket" value="2"`} {
		if !strings.Contains(out.String(), w) {
			t.Errorf("falta %q", w)
		}
	}
	// Lista de respaldos: candado con la llave y origen "encontrado en el bucket".
	var list strings.Builder
	v := backupsView{SiteID: 7, Loc: time.UTC, Backups: []*store.Backup{
		{ID: 1, Status: store.BackupOK, File: "tienda-20261214-030000.sql.gz.age", OnDisk: true, KeyRecipient: "age1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqabcdefgh"},
		{ID: 2, Status: store.BackupOK, Source: store.BackupFromBucket, File: "viejo-20250101-030000.sql.gz.age", BucketKey: "k"}}}
	if err := s.partials.ExecuteTemplate(&list, "backup_list", v); err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"cifrado …abcdefgh", "encontrado en el bucket"} {
		if !strings.Contains(list.String(), w) {
			t.Errorf("lista: falta %q", w)
		}
	}
}
