package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestRecoveryCodes(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "w.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now()
	st.SetMailRecovery("a1", "juan@empresa.cl", "juan@gmail.com")

	if err := st.CreateRecoveryCode("h1", "a1", "juan@empresa.cl", now, time.Hour); err != nil {
		t.Fatal(err)
	}
	if c, err := st.RecoveryCodeValid("h1", now); err != nil || c.AccountID != "a1" || c.Email != "juan@empresa.cl" {
		t.Fatalf("vigente: %+v %v", c, err)
	}
	// Revisarlo no lo consume.
	if _, err := st.RecoveryCodeValid("h1", now); err != nil {
		t.Fatal("revisar no debió consumirlo")
	}
	// Vence a la hora.
	if _, err := st.RecoveryCodeValid("h1", now.Add(time.Hour+time.Second)); !errors.Is(err, ErrRecoveryCode) {
		t.Errorf("vencido: %v", err)
	}
	// Un enlace nuevo anula el anterior.
	st.CreateRecoveryCode("h2", "a1", "juan@empresa.cl", now, time.Hour)
	if _, err := st.RecoveryCodeValid("h1", now); !errors.Is(err, ErrRecoveryCode) {
		t.Errorf("anterior debió anularse: %v", err)
	}
	if n, _ := st.RecoveryCodesSince("a1", now.Add(-time.Hour)); n != 2 {
		t.Errorf("solicitudes en la hora: %d", n)
	}
	// Un solo uso; si falla el cambio, se libera.
	if _, err := st.UseRecoveryCode("h2", now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UseRecoveryCode("h2", now); !errors.Is(err, ErrRecoveryCode) {
		t.Errorf("segundo uso: %v", err)
	}
	st.ReleaseRecoveryCode("h2")
	if _, err := st.UseRecoveryCode("h2", now); err != nil {
		t.Errorf("tras liberar: %v", err)
	}
	if _, err := st.RecoveryCodeValid("h2", now); !errors.Is(err, ErrRecoveryCode) {
		t.Errorf("usado debió verse expirado: %v", err)
	}

	// Cambiar el respaldo anula el enlace pendiente; guardar el mismo no.
	st.CreateRecoveryCode("h3", "a1", "juan@empresa.cl", now, time.Hour)
	st.SetMailRecovery("a1", "juan@empresa.cl", "juan@gmail.com")
	if _, err := st.RecoveryCodeValid("h3", now); err != nil {
		t.Errorf("mismo respaldo no debió anular: %v", err)
	}
	st.SetMailRecovery("a1", "juan@empresa.cl", "juan@outlook.cl")
	if _, err := st.RecoveryCodeValid("h3", now); !errors.Is(err, ErrRecoveryCode) {
		t.Errorf("respaldo nuevo debió anular: %v", err)
	}

	// Borrar el buzón o el dominio borra sus enlaces.
	st.CreateRecoveryCode("h4", "a1", "juan@empresa.cl", now, time.Hour)
	st.SetMailRecovery("a2", "ana@otra.cl", "ana@gmail.com")
	st.CreateRecoveryCode("h5", "a2", "ana@otra.cl", now, time.Hour)
	st.DeleteMailRecovery("a1")
	if _, err := st.RecoveryCodeValid("h4", now); !errors.Is(err, ErrRecoveryCode) {
		t.Errorf("buzón borrado: %v", err)
	}
	st.DeleteMailRecoveryDomain("otra.cl")
	if _, err := st.RecoveryCodeValid("h5", now); !errors.Is(err, ErrRecoveryCode) {
		t.Errorf("dominio borrado: %v", err)
	}
}
