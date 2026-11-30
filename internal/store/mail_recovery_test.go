package store

import (
	"path/filepath"
	"testing"
)

func TestMailRecovery(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "w.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if st.MailRecovery("a1") != "" {
		t.Fatal("sin respaldo debió ser vacío")
	}
	st.SetMailRecovery("a1", "juan@empresa.cl", "juan@gmail.com")
	st.SetMailRecovery("a2", "ana@empresa.cl", "ana@gmail.com")
	st.SetMailRecovery("a3", "x@empresa_cl.cl", "x@gmail.com") // "_" no debe actuar como comodín
	st.SetMailRecovery("a1", "juan@empresa.cl", "juan@outlook.cl")
	if got := st.MailRecovery("a1"); got != "juan@outlook.cl" {
		t.Errorf("actualizar: %q", got)
	}
	if id, rec, err := st.MailRecoveryByEmail("JUAN@empresa.cl"); err != nil || id != "a1" || rec != "juan@outlook.cl" {
		t.Errorf("por email: %q %q %v", id, rec, err)
	}
	if id, _, err := st.MailRecoveryByEmail("nadie@empresa.cl"); err != nil || id != "" {
		t.Errorf("inexistente: %q %v", id, err)
	}
	st.SetMailRecovery("a2", "ana@empresa.cl", "") // vacío = quitar
	if st.MailRecovery("a2") != "" {
		t.Error("vacío debió quitar el respaldo")
	}
	st.DeleteMailRecoveryDomain("empresa.cl")
	if st.MailRecovery("a1") != "" || st.MailRecovery("a3") == "" {
		t.Errorf("borrar dominio: a1=%q a3=%q", st.MailRecovery("a1"), st.MailRecovery("a3"))
	}
}
