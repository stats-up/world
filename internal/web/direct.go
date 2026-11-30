package web

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Acceso directo al panel por IP:puerto (sin Traefik ni HTTPS).
//
//   - Mientras el dominio del panel no funciona con HTTPS (instalación inicial), solo se permite
//     desde las IPs de la lista (el instalador pone la de quien instaló). Lista vacía = cualquiera.
//   - Cuando https://dominio ya responde con un certificado válido, todo acceso directo se manda
//     al dominio: así no viajan contraseñas sin cifrar aunque el puerto quede abierto en el firewall.
//
// Las conexiones locales (túnel SSH, auto-update) siempre pasan.

const SettingDirectAllow = "direct_allow"

// ParseAllowList lee "203.0.113.10, 198.51.100.0/24" (IPs o redes, separadas por coma o espacio).
func ParseAllowList(s string) ([]*net.IPNet, error) {
	var out []*net.IPNet
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == ';' || r == '\n' }) {
		if !strings.Contains(f, "/") {
			ip := net.ParseIP(f)
			if ip == nil {
				return nil, fmt.Errorf("IP inválida: %q", f)
			}
			if ip.To4() != nil {
				f += "/32"
			} else {
				f += "/128"
			}
		}
		_, n, err := net.ParseCIDR(f)
		if err != nil {
			return nil, fmt.Errorf("red inválida: %q", f)
		}
		out = append(out, n)
	}
	return out, nil
}

// FormatAllowList normaliza la lista para guardarla.
func FormatAllowList(nets []*net.IPNet) string {
	parts := make([]string, len(nets))
	for i, n := range nets {
		if ones, bits := n.Mask.Size(); ones == bits {
			parts[i] = n.IP.String()
		} else {
			parts[i] = n.String()
		}
	}
	return strings.Join(parts, ", ")
}

// panelHTTPS recuerda si el dominio del panel ya funciona con HTTPS.
type panelHTTPS struct {
	check func(ctx context.Context, domain string) error

	mu     sync.Mutex
	domain string // dominio comprobado
	ok     bool
	err    string
	at     time.Time
}

// verify comprueba el dominio y guarda el resultado.
func (p *panelHTTPS) verify(ctx context.Context, domain string) {
	var err error
	if domain == "" {
		err = errors.New("sin dominio")
	} else {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err = p.check(ctx, domain)
		cancel()
	}
	p.mu.Lock()
	p.domain, p.ok, p.at = domain, err == nil, time.Now()
	p.err = ""
	if err != nil {
		p.err = err.Error()
	}
	p.mu.Unlock()
}

// working indica si el dominio dado está comprobado con HTTPS.
func (p *panelHTTPS) working(domain string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return domain != "" && p.ok && p.domain == domain
}

// checkPanelHTTPS pide https://dominio/healthz a Traefik en este mismo servidor, validando el
// certificado: si responde, el dominio ya sirve el panel (no depende del DNS que vea el servidor).
func checkPanelHTTPS(ctx context.Context, domain string) error {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, "127.0.0.1:443")
		},
		TLSClientConfig: &tls.Config{ServerName: domain, MinVersion: tls.VersionTLS12},
	}
	defer tr.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+domain+"/healthz", nil)
	if err != nil {
		return err
	}
	resp, err := (&http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64))
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(string(body), "ok") {
		return fmt.Errorf("https://%s/healthz respondió %d", domain, resp.StatusCode)
	}
	return nil
}

// RunPanelCheck comprueba el dominio del panel al iniciar y cada 5 minutos.
func (s *Server) RunPanelCheck(ctx context.Context) {
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	for {
		s.https.verify(ctx, s.st.Setting("panel_domain"))
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

var directDenied = template.Must(template.New("").Parse(`<!doctype html><html lang="es"><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1"><title>Acceso restringido · world</title>
<body style="font-family:system-ui,sans-serif;max-width:40rem;margin:3rem auto;padding:0 1rem;line-height:1.5">
<h1>Acceso restringido</h1>
<p>Mientras el panel no tenga su dominio con HTTPS, solo se puede abrir por <code>IP:puerto</code> desde las IPs autorizadas.</p>
<p>Tu IP es <code>{{.IP}}</code>. Para autorizarla, en el servidor (por SSH):</p>
<pre>sudo world allow-ip {{.IP}}</pre>
<p>O entra sin exponer el puerto, con un túnel SSH desde tu computador:</p>
<pre>ssh -L {{.Port}}:127.0.0.1:{{.Port}} ubuntu@IP-DEL-SERVIDOR</pre>
<p>y abre <code>http://localhost:{{.Port}}</code>.</p>
</body></html>`))

// directAccess decide qué hacer con una conexión directa desde una IP pública. Devuelve true si ya
// respondió (redirección o rechazo).
func (s *Server) directAccess(w http.ResponseWriter, r *http.Request, ip net.IP) bool {
	if r.URL.Path == "/healthz" {
		return false // monitoreo externo
	}
	if domain := s.st.Setting("panel_domain"); s.https.working(domain) {
		target := "https://" + domain + r.URL.RequestURI()
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			http.Redirect(w, r, target, http.StatusFound)
		} else {
			http.Error(w, "El panel se usa por https://"+domain+" (el acceso directo por IP:puerto está cerrado).", http.StatusForbidden)
		}
		return true
	}
	nets, err := ParseAllowList(s.st.Setting(SettingDirectAllow))
	if err != nil {
		log.Printf("lista de IPs del acceso directo inválida: %v", err)
	}
	if len(nets) == 0 && err == nil {
		return false
	}
	for _, n := range nets {
		if n.Contains(ip) {
			return false
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	w.WriteHeader(http.StatusForbidden)
	directDenied.Execute(w, map[string]string{"IP": ip.String(), "Port": s.cfg.Port()})
	return true
}

// recheckPanelHTTPS vuelve a comprobar el dominio tras guardarlo en Ajustes: el certificado puede
// tardar un par de minutos.
func (s *Server) recheckPanelHTTPS(domain string) {
	for i := 0; i < 10; i++ {
		time.Sleep(30 * time.Second)
		if s.st.Setting("panel_domain") != domain {
			return
		}
		s.https.verify(context.Background(), domain)
		if s.https.working(domain) || domain == "" {
			return
		}
	}
}

// directStatus describe el acceso directo por IP:puerto para la página de Ajustes.
type directStatus struct {
	Redirect string // dominio al que se redirige (HTTPS comprobado)
	Allow    string // IPs autorizadas mientras no hay dominio con HTTPS
	CheckErr string // por qué el dominio aún no se da por funcionando
}

func (s *Server) directStatus() directStatus {
	domain := s.st.Setting("panel_domain")
	st := directStatus{Allow: s.st.Setting(SettingDirectAllow)}
	if s.https.working(domain) {
		st.Redirect = domain
		return st
	}
	s.https.mu.Lock()
	if domain != "" && s.https.domain == domain {
		st.CheckErr = s.https.err
	}
	s.https.mu.Unlock()
	return st
}
