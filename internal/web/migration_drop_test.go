package web

import (
	"html/template"
	"strings"
	"testing"
	"time"

	"world/internal/store"
)

func TestMigrationStatusAfterDrop(t *testing.T) {
	s := &Server{pages: map[string]*template.Template{}}
	if err := s.parseTemplates(); err != nil {
		t.Fatal(err)
	}
	m := &store.DBMigration{ID: 7, SrcDB: "origen", DstDB: "destino", Status: store.DBMigFailed, Error: "Error 1049",
		StartedAt: time.Now().Add(-time.Hour), FinishedAt: time.Now().Add(-time.Hour)}
	render := func() string {
		var out strings.Builder
		if err := s.partials.ExecuteTemplate(&out, "db_migration_status", data{"Mig": m, "CSRF": "t"}); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if html := render(); !strings.Contains(html, "/databases/migrations/7/drop") || strings.Contains(html, "retry=7") {
		t.Error("antes de borrar debe ofrecer borrar")
	}
	m.DroppedAt = time.Now()
	if html := render(); strings.Contains(html, "/drop") || !strings.Contains(html, "retry=7") {
		t.Errorf("después de borrar debe ofrecer migrar de nuevo:\n%s", html)
	}
}
