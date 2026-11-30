package web

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"world/internal/store"
)

func TestParseAllowList(t *testing.T) {
	nets, err := ParseAllowList(" 200.1.2.3, 198.51.100.0/24;2001:db8::1 ")
	if err != nil {
		t.Fatal(err)
	}
	if got := FormatAllowList(nets); got != "200.1.2.3, 198.51.100.0/24, 2001:db8::1" {
		t.Errorf("lista: %q", got)
	}
	for _, bad := range []string{"300.1.1.1", "abc", "1.2.3.4/40"} {
		if _, err := ParseAllowList(bad); err == nil {
			t.Errorf("%q debió ser inválida", bad)
		}
	}
}

func TestDirectAccess(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "w.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	httpsOK := false
	s := &Server{st: st, https: panelHTTPS{check: func(context.Context, string) error {
		if httpsOK {
			return nil
		}
		return errors.New("sin certificado")
	}}}
	tp := &trustedProxy{ips: []net.IP{net.ParseIP("172.18.0.2")}}
	h := sourceGuard(tp, s.directAccess, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("panel")) }))
	do := func(method, remote, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		r.RemoteAddr = remote
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	// Sin lista ni dominio: abierto (instalaciones anteriores).
	if w := do("GET", "200.1.2.3:1", "/login"); w.Code != 200 {
		t.Errorf("sin lista: %d", w.Code)
	}

	// Con la IP de quien instaló: el resto ve cómo entrar.
	st.SetSetting(SettingDirectAllow, "200.1.2.3")
	if w := do("GET", "200.1.2.3:1", "/login"); w.Code != 200 {
		t.Errorf("IP autorizada: %d", w.Code)
	}
	w := do("GET", "9.9.9.9:1", "/login")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "sudo world allow-ip 9.9.9.9") || !strings.Contains(w.Body.String(), "ssh -L 9000:127.0.0.1:9000") {
		t.Errorf("IP no autorizada: %d %s", w.Code, w.Body.String())
	}
	if w := do("GET", "9.9.9.9:1", "/healthz"); w.Code != 200 {
		t.Errorf("healthz: %d", w.Code)
	}
	for _, remote := range []string{"127.0.0.1:1", "172.18.0.2:1"} { // túnel SSH y Traefik
		if w := do("POST", remote, "/login"); w.Code != 200 {
			t.Errorf("%s: %d", remote, w.Code)
		}
	}

	// Dominio guardado pero sin HTTPS todavía: sigue la lista.
	st.SetSetting("panel_domain", "panel.example.com")
	s.https.verify(context.Background(), "panel.example.com")
	if w := do("GET", "200.1.2.3:1", "/login"); w.Code != 200 {
		t.Errorf("dominio sin HTTPS: %d", w.Code)
	}

	// HTTPS funcionando: todo acceso directo va al dominio, incluso desde la IP autorizada.
	httpsOK = true
	s.https.verify(context.Background(), "panel.example.com")
	w = do("GET", "200.1.2.3:1", "/sites/3?tab=x")
	if w.Code != http.StatusFound || w.Header().Get("Location") != "https://panel.example.com/sites/3?tab=x" {
		t.Errorf("redirección: %d %q", w.Code, w.Header().Get("Location"))
	}
	if w := do("POST", "200.1.2.3:1", "/login"); w.Code != 403 {
		t.Errorf("POST directo con dominio: %d", w.Code)
	}
	if w := do("GET", "127.0.0.1:1", "/login"); w.Code != 200 {
		t.Errorf("túnel con dominio: %d", w.Code)
	}
	if w := do("GET", "172.18.0.2:1", "/login"); w.Code != 200 {
		t.Errorf("Traefik con dominio: %d", w.Code)
	}

	// Si cambian el dominio, el anterior no cuenta como comprobado.
	st.SetSetting("panel_domain", "otro.example.com")
	if w := do("GET", "200.1.2.3:1", "/login"); w.Code != 200 {
		t.Errorf("dominio nuevo sin comprobar: %d", w.Code)
	}
	if d := s.directStatus(); d.Redirect != "" || d.Allow != "200.1.2.3" {
		t.Errorf("estado: %+v", d)
	}
}
