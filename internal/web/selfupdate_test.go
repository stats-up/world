package web

import (
	"html/template"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSelfUpdateStatus(t *testing.T) {
	dir := t.TempDir()
	hb, av := filepath.Join(dir, "update-heartbeat"), filepath.Join(dir, "update-available")

	if st, mode, _ := selfUpdateStatus(hb, av); st.OK || mode != "" {
		t.Errorf("sin registro: %+v %q", st, mode)
	}
	os.WriteFile(hb, []byte("1700000000\n"), 0o644) // formato anterior: solo la hora
	if st, mode, pending := selfUpdateStatus(hb, av); !st.OK || mode != "on" || pending != "" {
		t.Errorf("formato anterior: %+v %q %q", st, mode, pending)
	}
	os.WriteFile(hb, []byte("1700000000 off\n"), 0o644)
	os.WriteFile(av, []byte("abc1234 Arreglo del login\n"), 0o644)
	if st, mode, pending := selfUpdateStatus(hb, av); !st.OK || mode != "off" || pending != "abc1234 Arreglo del login" {
		t.Errorf("off con versión nueva: %+v %q %q", st, mode, pending)
	}
}

func TestDashboardShowsPendingUpdate(t *testing.T) {
	s := &Server{pages: map[string]*template.Template{}}
	if err := s.parseTemplates(); err != nil {
		t.Fatal(err)
	}
	rep := healthReport{UpdateMode: "off", Pending: "abc1234 Arreglo", UpdateCmd: "sudo /opt/world/scripts/update.sh --now"}
	rep.SelfUpdate.OK, rep.SelfUpdate.SecondsAgo = true, 5
	var b strings.Builder
	if err := s.pages["dashboard"].ExecuteTemplate(&b, "content", data{"Health": rep, "Sites": []any{}, "DockerError": "x"}); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{"manuales", "abc1234 Arreglo", "update.sh --now"} {
		if !strings.Contains(out, want) {
			t.Errorf("falta %q en el inicio", want)
		}
	}
}
