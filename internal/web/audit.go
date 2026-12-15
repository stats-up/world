package web

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"

	"world/internal/audit"
)

// Auditoría: cada acción del panel (todo lo que no es una consulta GET, más las descargas y la
// consola) queda en la bitácora diaria (internal/audit). La acción y el objeto salen de la ruta; el
// resultado, del código HTTP, de los avisos de error (setFlash) o de los formularios con error.
// Los handlers pueden agregar detalle con s.note.

// auditActions: nombre legible de cada ruta auditada.
var auditActions = map[string]string{
	"POST /setup":  "panel: crear administrador",
	"POST /logout": "sesión: salir",

	"POST /sites":                            "sitio: crear",
	"POST /sites/{id}":                       "sitio: editar",
	"POST /sites/{id}/deploy":                "sitio: deploy",
	"POST /sites/{id}/control/{action}":      "sitio: control del contenedor",
	"POST /sites/{id}/delete":                "sitio: eliminar",
	"POST /sites/{id}/rename":                "sitio: renombrar",
	"POST /sites/php-update":                 "sitios: actualizar PHP",
	"GET /sites/{id}/files/download":         "sitio: descargar archivo",
	"POST /sites/{id}/backups/config":        "respaldos: configurar",
	"POST /sites/{id}/backups/run":           "respaldos: respaldar ahora",
	"GET /sites/{id}/backups/{bid}/download": "respaldos: descargar",
	"POST /sites/{id}/backups/{bid}/restore": "respaldos: restaurar",
	"POST /sites/{id}/backups/{bid}/delete":  "respaldos: eliminar",

	"POST /settings":      "ajustes: panel",
	"POST /settings/mail": "ajustes: correo",

	"POST /databases/maindb":                       "bases: configurar MainDB",
	"POST /databases/instances":                    "bases: agregar instancia",
	"POST /databases/instances/{id}/delete":        "bases: quitar instancia",
	"POST /databases/x/{inst}/databases":           "bases: crear base",
	"POST /databases/sql/{inst}":                   "bases: ejecutar SQL",
	"POST /databases/users/{inst}":                 "bases: crear usuario",
	"POST /databases/users/{inst}/grant":           "bases: dar acceso",
	"POST /databases/users/{inst}/revoke":          "bases: quitar acceso",
	"POST /databases/users/{inst}/password":        "bases: cambiar contraseña de usuario",
	"POST /databases/users/{inst}/delete":          "bases: eliminar usuario",
	"POST /databases/x/{inst}/{db}/{table}/delete": "bases: eliminar registros",
	"POST /databases/x/{inst}/{db}/{table}/cell":   "bases: editar celda",
	"POST /databases/probe":                        "bases: probar conexión",
	"POST /databases/migrations":                   "bases: iniciar migración",
	"POST /databases/migrations/{id}/cancel":       "bases: cancelar migración",
	"POST /databases/migrations/{id}/drop":         "bases: eliminar base migrada",

	"POST /buckets":             "buckets: agregar",
	"POST /buckets/{id}/scan":   "buckets: analizar",
	"POST /buckets/{id}/delete": "buckets: quitar",

	"POST /mail/security/unblock":                                "correo: desbloquear IP",
	"POST /mail/security/allowed":                                "correo: permitir IP",
	"POST /mail/security/allowed/{id}/delete":                    "correo: quitar IP permitida",
	"POST /mail/domains":                                         "correo: crear dominio",
	"POST /mail/domains/{id}/mode":                               "correo: cambiar modo del dominio",
	"POST /mail/domains/{id}/delete":                             "correo: eliminar dominio",
	"POST /mail/domains/{id}/accounts":                           "correo: crear buzón",
	"POST /mail/domains/{id}/accounts/{aid}":                     "correo: editar buzón",
	"POST /mail/domains/{id}/accounts/{aid}/password":            "correo: cambiar contraseña del buzón",
	"POST /mail/domains/{id}/accounts/{aid}/delete":              "correo: eliminar buzón",
	"POST /mail/domains/{id}/accounts/{aid}/import":              "correo: importar buzón",
	"POST /mail/domains/{id}/accounts/{aid}/import/test":         "correo: probar importación",
	"POST /mail/domains/{id}/accounts/{aid}/import/{iid}/cancel": "correo: cancelar importación",

	"POST /profile/password":    "perfil: cambiar contraseña",
	"POST /profile/2fa/start":   "perfil: iniciar 2FA",
	"POST /profile/2fa/enable":  "perfil: activar 2FA",
	"POST /profile/2fa/disable": "perfil: desactivar 2FA",

	"POST /monitor/disk/clean":                   "monitor: limpiar disco",
	"POST /monitor/disk/measure":                 "monitor: medir disco",
	"POST /security/2fa":                         "seguridad: exigir 2FA",
	"POST /security/sessions/close":              "seguridad: cerrar sesión",
	"POST /security/sessions/close-others":       "seguridad: cerrar otras sesiones",
	"POST /security/alerts/ack":                  "seguridad: ocultar alertas",
	"POST /audit/bucket":                         "auditoría: configurar copia al bucket",
	"POST /settings/backups/generate":            "respaldos: generar llave de cifrado",
	"POST /settings/backups/deactivate":          "respaldos: dejar de cifrar",
	"POST /settings/backups/import":              "respaldos: importar llave",
	"POST /settings/backups/keys/{kid}/activate": "respaldos: activar llave",
	"POST /settings/backups/reveal":              "respaldos: ver llave",
	"POST /settings/backups/keys/{kid}/delete":   "respaldos: quitar llave",
	"POST /sites/{id}/backups/scan":              "respaldos: buscar en el bucket",
	"GET /audit/export":                          "auditoría: descargar bitácora",
}

type auditCtxKey struct{}

// pending es el evento de la request en curso.
type pending struct {
	ev       audit.Event
	resultOK bool // el handler marcó el resultado a mano
}

func auditOf(r *http.Request) *pending {
	p, _ := r.Context().Value(auditCtxKey{}).(*pending)
	return p
}

// note agrega detalle al evento de la request (sin contraseñas ni datos de los registros).
func (s *Server) note(r *http.Request, format string, args ...any) {
	p := auditOf(r)
	if p == nil {
		return
	}
	p.ev.Detail = joinDetail(p.ev.Detail, fmt.Sprintf(format, args...))
}

// auditObject fija el objeto del evento (cuando la ruta no basta, ej: el buzón por su dirección).
func auditObject(r *http.Request, object string) {
	if p := auditOf(r); p != nil {
		p.ev.Object = object
	}
}

// auditFail marca el evento como error.
func auditFail(r *http.Request, msg string) {
	if p := auditOf(r); p != nil && p.ev.Result != "error" {
		p.ev.Result = "error"
		p.ev.Detail = joinDetail(p.ev.Detail, msg)
	}
}

func joinDetail(a, b string) string {
	switch {
	case b == "":
		return a
	case a == "":
		return b
	}
	return a + " · " + b
}

// auditWriter recuerda el código HTTP y el evento (setFlash lo usa para marcar errores).
type auditWriter struct {
	http.ResponseWriter
	p      *pending
	status int
}

func (w *auditWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *auditWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *auditWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *auditWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *auditWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := w.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, http.ErrNotSupported
}

// audited envuelve un handler para que deje su evento en la bitácora (si la ruta está en la lista).
func (s *Server) audited(pattern string, h http.Handler) http.Handler {
	action, ok := auditActions[pattern]
	if !ok {
		return h
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := &pending{ev: audit.Event{Action: action, IP: clientIP(r)}}
		if u := currentUser(r); u != nil {
			p.ev.User = u.Email
		}
		p.ev.Object = s.routeObject(r)
		aw := &auditWriter{ResponseWriter: w, p: p}
		r = r.WithContext(context.WithValue(r.Context(), auditCtxKey{}, p))
		defer func() {
			if p.ev.Result == "" {
				p.ev.Result = "ok"
				if aw.status >= 400 {
					p.ev.Result = "error"
					if p.ev.Detail == "" {
						p.ev.Detail = "HTTP " + strconv.Itoa(aw.status)
					}
				}
			}
			if p.ev.User == "" { // setup o requests que terminaron antes de identificar al usuario
				if u := currentUser(r); u != nil {
					p.ev.User = u.Email
				}
			}
			s.audit.Record(p.ev)
		}()
		h.ServeHTTP(aw, r)
	})
}

// routeObject describe sobre qué se actuó, a partir de la ruta (antes de que el handler lo borre).
func (s *Server) routeObject(r *http.Request) string {
	path := r.URL.Path
	id := r.PathValue("id")
	var parts []string
	switch {
	case strings.HasPrefix(path, "/sites/") && id != "":
		if n, err := strconv.ParseInt(id, 10, 64); err == nil {
			if site, err := s.st.Site(n); err == nil {
				parts = append(parts, "sitio "+site.Name)
			} else {
				parts = append(parts, "sitio #"+id)
			}
		}
		if bid := r.PathValue("bid"); bid != "" {
			parts = append(parts, "respaldo #"+bid)
		}
		if a := r.PathValue("action"); a != "" {
			parts = append(parts, a)
		}
		if f := r.URL.Query().Get("path"); f != "" {
			parts = append(parts, f)
		}
	case strings.HasPrefix(path, "/buckets/") && id != "":
		if n, err := strconv.ParseInt(id, 10, 64); err == nil {
			if b, err := s.st.Bucket(n); err == nil {
				parts = append(parts, "bucket "+b.Name)
			} else {
				parts = append(parts, "bucket #"+id)
			}
		}
	case strings.HasPrefix(path, "/databases/instances/") && id != "":
		if n, err := strconv.ParseInt(id, 10, 64); err == nil {
			if d, err := s.st.DBInstance(n); err == nil {
				parts = append(parts, "instancia "+d.Name)
			}
		}
	case strings.HasPrefix(path, "/databases/migrations/") && id != "":
		parts = append(parts, "migración #"+id)
	case strings.HasPrefix(path, "/mail/") && id != "":
		parts = append(parts, "dominio #"+id) // los handlers lo cambian por el nombre (auditObject)
	}
	if inst := r.PathValue("inst"); inst != "" {
		if v, _, ok := s.instance(inst); ok {
			parts = append(parts, "instancia "+v.Name)
		} else {
			parts = append(parts, "instancia "+inst)
		}
		if db := r.PathValue("db"); db != "" {
			obj := "base " + db
			if t := r.PathValue("table"); t != "" {
				obj += ", tabla " + t
			}
			parts = append(parts, obj)
		}
	}
	return strings.Join(parts, " · ")
}

// auditSystem anota un evento automático (sin usuario del panel).
func (s *Server) auditSystem(action, object, result, detail string) {
	s.audit.Record(audit.Event{User: audit.System, Action: action, Object: object, Result: result, Detail: detail})
}
