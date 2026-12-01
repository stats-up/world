package web

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"world/internal/auth"
	"world/internal/store"
)

func TestRecoveryAPI(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "w.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	st.SetMailRecovery("a1", "juan@empresa.cl", "juan@gmail.com")
	resetErr := errors.New("stalwart caído")
	failReset := true
	s := &Server{st: st, apiLim: newLimiter(maxFailsPerIP, loginWindow),
		recoveryReset: func(_ context.Context, c *store.RecoveryCode) (string, error) {
			if failReset {
				return "", resetErr
			}
			return "NuevaClave123", nil
		}}
	mux := http.NewServeMux()
	s.internalRoutes(mux)
	tp := &trustedProxy{ips: []net.IP{net.ParseIP("172.18.0.2")}}
	h := sourceGuard(tp, nil, mux)

	token := "tok-de-prueba"
	call := func(remote, path, auth, body string) (int, map[string]string) {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.RemoteAddr = remote
		if auth != "" {
			r.Header.Set("Authorization", "Bearer "+auth)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		out := map[string]string{}
		json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	const webmail = "172.18.0.14:5000"

	// Sin token configurado, la API está apagada.
	if code, _ := call(webmail, "/internal/mail/recovery/request", token, `{"email":"juan@empresa.cl"}`); code != 503 {
		t.Errorf("sin token configurado: %d", code)
	}
	st.SetSetting(SettingMailAPIToken, auth.HashToken(token))

	// Solo desde contenedores (o local): no por Traefik ni desde internet.
	for _, remote := range []string{"172.18.0.2:1", "200.1.2.3:1"} {
		if code, _ := call(remote, "/internal/mail/recovery/request", token, `{"email":"juan@empresa.cl"}`); code != 404 {
			t.Errorf("desde %s: %d, quería 404", remote, code)
		}
	}
	if code, _ := call(webmail, "/internal/mail/recovery/request", "otro", `{"email":"juan@empresa.cl"}`); code != 401 {
		t.Errorf("token inválido: %d", code)
	}

	// Buzón sin respaldo o inexistente: misma respuesta.
	if code, out := call(webmail, "/internal/mail/recovery/request", token, `{"email":"nadie@empresa.cl"}`); code != 200 || out["status"] != "no_recovery" {
		t.Errorf("sin respaldo: %d %v", code, out)
	}

	code, out := call(webmail, "/internal/mail/recovery/request", token, `{"email":" JUAN@empresa.cl ","client_ip":"1.2.3.4"}`)
	if code != 200 || out["status"] != "ok" || out["recovery"] != "juan@gmail.com" || out["code"] == "" || out["expires_at"] == "" {
		t.Fatalf("request: %d %v", code, out)
	}
	link := `{"code":"` + out["code"] + `"}`

	if code, out := call("127.0.0.1:9", "/internal/mail/recovery/check", token, link); code != 200 || out["status"] != "valid" || out["email"] != "juan@empresa.cl" {
		t.Errorf("check: %d %v", code, out)
	}
	if code, _ := call(webmail, "/internal/mail/recovery/check", token, `{"code":"inventado"}`); code != 410 {
		t.Errorf("código inventado: %d", code)
	}

	// Si Stalwart falla, el enlace sigue sirviendo.
	if code, _ := call(webmail, "/internal/mail/recovery/confirm", token, link); code != 502 {
		t.Errorf("confirm con Stalwart caído: %d", code)
	}
	failReset = false
	if code, out := call(webmail, "/internal/mail/recovery/confirm", token, link); code != 200 || out["password"] != "NuevaClave123" {
		t.Fatalf("confirm: %d %v", code, out)
	}
	// Un solo uso.
	if code, out := call(webmail, "/internal/mail/recovery/confirm", token, link); code != 410 || out["status"] != "expired" {
		t.Errorf("segundo confirm: %d %v", code, out)
	}
	if code, _ := call(webmail, "/internal/mail/recovery/check", token, link); code != 410 {
		t.Errorf("check tras usarlo: %d", code)
	}

	// Límite: 3 enlaces por hora por buzón (ya se pidió 1).
	for i := 0; i < 2; i++ {
		if code, _ := call(webmail, "/internal/mail/recovery/request", token, `{"email":"juan@empresa.cl"}`); code != 200 {
			t.Fatalf("pedido %d: %d", i+2, code)
		}
	}
	if code, out := call(webmail, "/internal/mail/recovery/request", token, `{"email":"juan@empresa.cl"}`); code != 429 || out["status"] != "rate_limited" {
		t.Errorf("cuarto pedido: %d %v", code, out)
	}

	// El resto del panel sigue cerrado para los contenedores.
	r := httptest.NewRequest("GET", "/login", nil)
	r.RemoteAddr = webmail
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Errorf("/login desde contenedor: %d", w.Code)
	}
}
