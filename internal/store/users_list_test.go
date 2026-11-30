package store

import (
	"path/filepath"
	"testing"
	"time"
)

func TestUsersAndDeleteUser(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "w.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a, _ := st.CreateUser("a@x.cl", "h")
	b, _ := st.CreateUser("b@x.cl", "h")
	st.SetTOTP(b, "s", true)
	st.CreateSession("tok", b, "c", false, time.Now().Add(time.Hour), "1.2.3.4", "ua")
	st.AddLoginEvent(&LoginEvent{At: time.Unix(1700000000, 0), UserID: b, Email: "b@x.cl", Result: LoginOK})

	users, err := st.Users()
	if err != nil || len(users) != 2 {
		t.Fatalf("usuarios: %v %v", users, err)
	}
	if users[0].ID != a || !users[0].LastLogin.IsZero() || users[0].TOTPEnabled {
		t.Errorf("a: %+v", users[0])
	}
	if !users[1].TOTPEnabled || users[1].LastLogin.Unix() != 1700000000 {
		t.Errorf("b: %+v", users[1])
	}

	if err := st.DeleteUser(b); err != nil {
		t.Fatal(err)
	}
	if s, err := st.Session("tok"); err == nil && s != nil {
		t.Error("la sesión del usuario eliminado sigue activa")
	}
	if n, _ := st.CountUsers(); n != 1 {
		t.Errorf("quedan %d usuarios", n)
	}
	if err := st.DeleteUser(b); err == nil {
		t.Error("eliminar un usuario inexistente debió fallar")
	}
}
