package web

import (
	"html/template"
	"strings"
	"testing"
	"time"

	"world/internal/store"
)

func TestDeployLogQueued(t *testing.T) {
	s := &Server{pages: map[string]*template.Template{}}
	if err := s.parseTemplates(); err != nil {
		t.Fatal(err)
	}
	for status, want := range map[string][]string{
		store.DeployQueued:  {"en cola", "Faltan 2 deploys antes de este", `hx-trigger="every 2s"`},
		store.DeployRunning: {"en curso", "Iniciando…", `hx-trigger="every 2s"`},
	} {
		var out strings.Builder
		d := data{"Deployment": &store.Deployment{ID: 5, Status: status, StartedAt: time.Now()}, "Site": &store.Site{ID: 1}, "Ahead": 2, "Log": ""}
		if err := s.partials.ExecuteTemplate(&out, "deploy_log", d); err != nil {
			t.Fatal(err)
		}
		for _, w := range want {
			if !strings.Contains(out.String(), w) {
				t.Errorf("%s: falta %q en:\n%s", status, w, out.String())
			}
		}
	}
}
