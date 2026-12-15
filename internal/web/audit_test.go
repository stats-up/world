package web

import (
	"context"
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"world/internal/audit"
	"world/internal/store"
)

func TestAuditedRequests(t *testing.T) {
	st, err := store.Open(t.TempDir() + "/world.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := &Server{pages: map[string]*template.Template{}, audit: audit.New(t.TempDir()), st: st}
	if err := s.parseTemplates(); err != nil {
		t.Fatal(err)
	}
	run := func(pattern string, h http.HandlerFunc, target string) {
		req := httptest.NewRequest(strings.Fields(pattern)[0], target, nil)
		req = req.WithContext(context.WithValue(req.Context(), userKey, &store.User{Email: "admin@x.cl"}))
		s.audited(pattern, h).ServeHTTP(httptest.NewRecorder(), req)
	}
	// Aviso de error → resultado error con el mensaje.
	run("POST /settings", func(w http.ResponseWriter, r *http.Request) {
		s.setFlash(w, "error", "Dominio inválido.")
		http.Redirect(w, r, "/settings", http.StatusSeeOther)
	}, "/settings")
	// Formulario devuelto con error.
	run("POST /profile/password", func(w http.ResponseWriter, r *http.Request) {
		s.render(w, r, "profile", data{"Error": "La contraseña actual no es correcta.", "User": &store.User{}})
	}, "/profile/password")
	// Detalle agregado por el handler y aviso ok.
	run("POST /monitor/disk/clean", func(w http.ResponseWriter, r *http.Request) {
		s.note(r, "liberó %d MB", 120)
		s.setFlash(w, "ok", "Listo.")
		redirect(w, r, "/monitor")
	}, "/monitor/disk/clean")
	// Código HTTP de error.
	run("POST /logout", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", http.StatusForbidden) }, "/logout")
	// Rutas GET sin auditar no dejan nada.
	run("GET /sites", func(w http.ResponseWriter, r *http.Request) {}, "/sites")
	s.audit.Close()

	events, _, err := s.audit.Day(s.audit.Today())
	if err != nil || len(events) != 4 {
		t.Fatalf("eventos: %v %+v", err, events)
	}
	want := []struct{ action, result, detail string }{
		{"ajustes: panel", "error", "Dominio inválido."},
		{"perfil: cambiar contraseña", "error", "La contraseña actual no es correcta."},
		{"monitor: limpiar disco", "ok", "liberó 120 MB"},
		{"sesión: salir", "error", "HTTP 403"},
	}
	for i, w := range want {
		e := events[i]
		if e.Action != w.action || e.Result != w.result || e.Detail != w.detail || e.User != "admin@x.cl" || !e.Valid {
			t.Errorf("%d: %+v", i, e)
		}
	}
}

func TestAuditPageRenders(t *testing.T) {
	s := &Server{pages: map[string]*template.Template{}}
	if err := s.parseTemplates(); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	d := data{"Q": auditQuery{From: "2026-12-08", To: "2026-12-14"}, "Retention": "2 años", "Total": int64(2), "Errors": int64(1), "Broken": 1,
		"Days": []auditDay{{Day: "2026-12-14", Events: 2, Broken: 1}}, "ByAction": []actionCount{{"sitio: eliminar", 1}},
		"Events": []audit.Event{
			{Time: now, User: "admin@x.cl", IP: "1.2.3.4", Action: "sitio: eliminar", Object: "sitio tienda", Result: "ok", Valid: true},
			{Time: now, User: audit.System, Action: "respaldos: terminó", Object: "sitio tienda", Result: "error", Detail: "sin espacio"}},
		"Buckets": []*store.Bucket{{ID: 3, Name: "Respaldos", Bucket: "mi-bucket"}}, "AuditBucket": int64(3), "Uploaded": "2026-12-13",
		"Now": now, "CSRF": "tok", "User": &store.User{Email: "admin@x.cl"}, "Path": "/audit"}
	var out strings.Builder
	if err := s.pages["audit"].ExecuteTemplate(&out, "layout", d); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, w := range []string{"Del 2026-12-08 al 2026-12-14", "1 línea(s) alteradas", ">alterada<", "sitio: eliminar", "sin espacio",
		`/audit/export?desde=2026-12-08&amp;hasta=2026-12-14`, `<option value="3" selected>Respaldos (mi-bucket)</option>`, "Último día copiado: <strong>2026-12-13",
		"/static/audit.js", `usuario=admin%40x.cl`} {
		if !strings.Contains(html, w) {
			t.Errorf("falta %q", w)
		}
	}
}
