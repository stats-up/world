// Package web es la interfaz del panel: HTML renderizado en el servidor + htmx.
package web

import (
	"context"
	"embed"
	"errors"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"world/internal/audit"
	"world/internal/auth"
	"world/internal/backup"
	"world/internal/bucket"
	"world/internal/config"
	"world/internal/dbmigrate"
	"world/internal/deploy"
	"world/internal/disk"
	"world/internal/docker"
	"world/internal/mail"
	"world/internal/monitor"
	"world/internal/phpcheck"
	"world/internal/proxy"
	"world/internal/secret"
	"world/internal/store"
)

//go:embed templates static
var assets embed.FS

const (
	sessionCookie = "world_session"
	flashCookie   = "world_flash"
	sessionTTL    = 7 * 24 * time.Hour
	mfaTTL        = 10 * time.Minute
)

type Server struct {
	cfg     config.Config
	st      *store.Store
	dc      *docker.Client
	box     *secret.Box
	engine  *deploy.Engine
	poller  *deploy.Poller
	cron    *deploy.Cron
	proxy   *proxy.Manager
	mail    *mail.Manager
	mailAPI *mail.Client
	imports *mail.Importer
	buckets *bucket.Scanner
	backups *backup.Manager
	audit   *audit.Log
	disk    *disk.Janitor
	dbmig   *dbmigrate.Migrator
	mon     *monitor.Monitor
	php     *phpcheck.Checker
	version string

	pages     map[string]*template.Template
	partials  *template.Template
	limiter   *limiter // intentos fallidos por IP
	acctLim   *limiter // por cuenta
	mfaLim    *limiter // por sesión que espera el código 2FA
	lockedLog *limiter
	apiLim    *limiter // tokens inválidos en la API interna, por IP
	pwSem     chan struct{}
	totp      totpGuard
	assetVer  string
	https     panelHTTPS // ¿el dominio del panel ya funciona con HTTPS?

	// recoveryReset reemplaza el cambio de contraseña en Stalwart (solo en tests).
	recoveryReset func(context.Context, *store.RecoveryCode) (string, error)
}

func New(cfg config.Config, st *store.Store, dc *docker.Client, box *secret.Box, engine *deploy.Engine, poller *deploy.Poller, cron *deploy.Cron, px *proxy.Manager, mx *mail.Manager, mon *monitor.Monitor, php *phpcheck.Checker, version string) (*Server, error) {
	s := &Server{cfg: cfg, st: st, dc: dc, box: box, engine: engine, poller: poller, cron: cron, proxy: px, mail: mx, mon: mon, php: php, version: version,
		pages: map[string]*template.Template{}, limiter: newLimiter(maxFailsPerIP, loginWindow),
		acctLim: newLimiter(maxFailsPerAcct, loginWindow), mfaLim: newLimiter(maxFailsPer2FA, mfaTTL),
		lockedLog: newLimiter(1, loginWindow), apiLim: newLimiter(maxFailsPerIP, loginWindow), pwSem: make(chan struct{}, maxConcurrentPW),
		// Para que el navegador no use archivos viejos tras actualizar, sin publicar la versión exacta.
		assetVer: auth.RandomToken(6), https: panelHTTPS{check: checkPanelHTTPS}}
	adminSecret := func() string { return mail.LoadSettings(st, box).AdminSecret }
	s.mailAPI = mail.NewClient(dc, adminSecret)
	s.imports = mail.NewImporter(dc, cfg, st, adminSecret)
	s.buckets = bucket.NewScanner(st, box)
	s.backups = backup.New(dc, cfg, st, box)
	s.audit = audit.New(cfg.Path("audit"))
	s.backups.Audit = s.auditSystem
	if poller != nil {
		poller.Audit = s.auditSystem
	}
	if cron != nil {
		cron.Audit = s.auditSystem
	}
	s.disk = disk.New(dc)
	s.dbmig = dbmigrate.NewMigrator(dc, cfg, st, s.mainDB)
	if err := s.parseTemplates(); err != nil {
		return nil, err
	}
	return s, nil
}

var funcs = template.FuncMap{
	"colorLog": colorLog,
	"ago": func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		d := time.Since(t)
		switch {
		case d < time.Minute:
			return "hace segundos"
		case d < time.Hour:
			return "hace " + strconv.Itoa(int(d.Minutes())) + " min"
		case d < 48*time.Hour:
			return "hace " + strconv.Itoa(int(d.Hours())) + " h"
		}
		return t.Format("2006-01-02 15:04")
	},
	"join":         strings.Join,
	"ua":           uaSummary,
	"diskCacheMax": func() int64 { return disk.MaxBuildCache },
	"when": func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.In(chileLoc).Format("2006-01-02 15:04")
	},
	"icon": icon,
	// bar dibuja una barra de porcentaje en SVG (la CSP no permite style="width:…").
	"bar": func(pct int) template.HTML { return monBar{Pct: float64(pct), Level: level(float64(pct))}.Bar() },
	// progress: barra de avance (siempre en color "ok": acercarse al 100% es bueno).
	"progress": func(pct int) template.HTML { return monBar{Pct: float64(pct), Level: "ok"}.Bar() },
	// navOn marca la sección activa del menú ("/" solo coincide con el dashboard y los sitios).
	"navOn": func(path, prefix string) bool {
		if prefix == "/" {
			return path == "/" || strings.HasPrefix(path, "/sites") || strings.HasPrefix(path, "/deployments")
		}
		return strings.HasPrefix(path, prefix)
	},
	"initial": func(s string) string {
		for _, r := range s {
			return strings.ToUpper(string(r))
		}
		return "?"
	},
	// num: miles con punto (12.345).
	"num": func(n int64) string {
		s := strconv.FormatInt(n, 10)
		neg := strings.HasPrefix(s, "-")
		s = strings.TrimPrefix(s, "-")
		for i := len(s) - 3; i > 0; i -= 3 {
			s = s[:i] + "." + s[i:]
		}
		if neg {
			return "-" + s
		}
		return s
	},
	"size": func(b int64) string {
		switch {
		case b >= 1<<30:
			return strconv.FormatFloat(float64(b)/(1<<30), 'f', 1, 64) + " GB"
		case b >= 1<<20:
			return strconv.FormatFloat(float64(b)/(1<<20), 'f', 0, 64) + " MB"
		}
		return strconv.FormatFloat(float64(b)/(1<<10), 'f', 0, 64) + " KB"
	},
	// qs codifica un valor para la query de atributos que html/template no trata como URL (hx-get).
	"qs": func(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") },
	"gb": func(b int64) string { return strconv.FormatFloat(float64(b)/(1<<30), 'f', 1, 64) + " GB" },
	// editOf: información de edición del resultado i de la pestaña SQL (nil si no hay).
	"editOf": func(list []*dbmigrate.EditInfo, i int) *dbmigrate.EditInfo {
		if i < len(list) {
			return list[i]
		}
		return nil
	},
	"short": func(s string) string {
		if len(s) > 12 {
			return s[:12]
		}
		return s
	},
}

func (s *Server) parseTemplates() error {
	pages, err := fs.Glob(assets, "templates/*.html")
	if err != nil {
		return err
	}
	for _, p := range pages {
		name := strings.TrimSuffix(strings.TrimPrefix(p, "templates/"), ".html")
		if name == "layout" {
			continue
		}
		t, err := template.New("").Funcs(funcs).ParseFS(assets, "templates/layout.html", p, "templates/partials/*.html")
		if err != nil {
			return err
		}
		s.pages[name] = t
	}
	s.partials, err = template.New("").Funcs(funcs).ParseFS(assets, "templates/partials/*.html")
	return err
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(assets, "static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", cacheStatic(http.FileServerFS(static))))
	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=86400")
		http.ServeFileFS(w, r, assets, "static/favicon.ico")
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if fromLoopback(r) {
			w.Write([]byte("ok " + s.version))
			return
		}
		w.Write([]byte("ok"))
	})
	mux.HandleFunc("GET /health", s.health)

	mux.HandleFunc("GET /setup", s.setupForm)
	mux.Handle("POST /setup", s.audited("POST /setup", http.HandlerFunc(s.setupSubmit)))
	mux.HandleFunc("GET /login", s.loginForm)
	mux.HandleFunc("POST /login", s.loginSubmit)
	mux.HandleFunc("GET /login/2fa", s.mfaForm)
	mux.HandleFunc("POST /login/2fa", s.mfaSubmit)

	s.internalRoutes(mux)

	priv := func(pattern string, h http.HandlerFunc) { mux.Handle(pattern, s.requireAuth(s.audited(pattern, h))) }
	priv("POST /logout", s.logout)
	priv("GET /{$}", s.dashboard)
	priv("GET /sites/new", s.siteNew)
	priv("POST /sites", s.siteCreate)
	priv("GET /sites/{id}", s.siteShow)
	priv("GET /sites/{id}/edit", s.siteEdit)
	priv("POST /sites/{id}", s.siteUpdate)
	priv("POST /sites/{id}/deploy", s.siteDeploy)
	priv("POST /sites/{id}/control/{action}", s.siteControl)
	priv("POST /sites/{id}/delete", s.siteDelete)
	priv("POST /sites/{id}/rename", s.siteRename)
	priv("POST /sites/php-update", s.phpUpdate)
	priv("GET /sites/{id}/logs", s.siteLogs)
	priv("GET /sites/{id}/console", s.siteConsole)
	priv("GET /sites/{id}/console/ws", s.siteConsoleWS)
	priv("GET /sites/{id}/files", s.siteFiles)
	priv("GET /sites/{id}/files/download", s.siteFileDownload)
	priv("GET /sites/{id}/backups", s.siteBackups)
	priv("GET /sites/{id}/backups/list", s.siteBackupsList)
	priv("POST /sites/{id}/backups/config", s.siteBackupsConfig)
	priv("POST /sites/{id}/backups/run", s.siteBackupRun)
	priv("GET /sites/{id}/backups/{bid}/download", s.siteBackupDownload)
	priv("POST /sites/{id}/backups/{bid}/restore", s.siteBackupRestore)
	priv("POST /sites/{id}/backups/{bid}/delete", s.siteBackupDelete)
	priv("GET /deployments/{id}", s.deploymentShow)
	priv("GET /deployments/{id}/log", s.deploymentLog)
	priv("GET /settings", s.settingsForm)
	priv("POST /settings", s.settingsSubmit)
	priv("POST /settings/mail", s.mailSettingsSubmit)
	priv("GET /databases", s.databasesIndex)
	priv("POST /databases/maindb", s.mainDBSubmit)
	priv("POST /databases/instances", s.dbInstanceCreate)
	priv("POST /databases/instances/{id}/delete", s.dbInstanceDelete)
	priv("GET /databases/x/{inst}", s.dbExploreInstance)
	priv("POST /databases/x/{inst}/databases", s.dbCreateDatabase)
	priv("GET /databases/sql/{inst}", s.dbSQL)
	priv("POST /databases/sql/{inst}", s.dbSQLRun)
	priv("GET /databases/sql/{inst}/schema", s.dbSQLSchema)
	priv("GET /databases/users/{inst}", s.dbUsers)
	priv("POST /databases/users/{inst}", s.dbUserCreate)
	priv("POST /databases/users/{inst}/grant", s.dbUserGrant)
	priv("POST /databases/users/{inst}/revoke", s.dbUserRevoke)
	priv("POST /databases/users/{inst}/password", s.dbUserPassword)
	priv("POST /databases/users/{inst}/delete", s.dbUserDelete)
	priv("GET /databases/x/{inst}/{db}", s.dbExploreDatabase)
	priv("GET /databases/x/{inst}/{db}/{table}", s.dbExploreTable)
	priv("POST /databases/x/{inst}/{db}/{table}/delete", s.dbExploreDelete)
	priv("GET /databases/x/{inst}/{db}/{table}/cell", s.dbCellValue)
	priv("POST /databases/x/{inst}/{db}/{table}/cell", s.dbCellUpdate)
	priv("POST /databases/probe", s.databaseProbe)
	priv("POST /databases/migrations", s.migrationCreate)
	priv("GET /databases/migrations/{id}", s.migrationShow)
	priv("GET /databases/migrations/{id}/status", s.migrationStatus)
	priv("POST /databases/migrations/{id}/cancel", s.migrationCancel)
	priv("POST /databases/migrations/{id}/drop", s.migrationDrop)
	priv("GET /buckets", s.bucketIndex)
	priv("GET /buckets/new", s.bucketNew)
	priv("POST /buckets", s.bucketCreate)
	priv("GET /buckets/{id}", s.bucketShow)
	priv("GET /buckets/{id}/status", s.bucketStatus)
	priv("POST /buckets/{id}/scan", s.bucketScan)
	priv("POST /buckets/{id}/delete", s.bucketDelete)
	priv("GET /mail", s.mailIndex)
	priv("GET /mail/security", s.mailSecurity)
	priv("POST /mail/security/unblock", s.mailSecurityUnblock)
	priv("POST /mail/security/allowed", s.mailSecurityAllow)
	priv("POST /mail/security/allowed/{id}/delete", s.mailSecurityRemoveAllowed)
	priv("GET /mail/domains/new", s.mailDomainNew)
	priv("POST /mail/domains", s.mailDomainCreate)
	priv("GET /mail/domains/{id}", s.mailDomainShow)
	priv("POST /mail/domains/{id}/mode", s.mailDomainMode)
	priv("POST /mail/domains/{id}/delete", s.mailDomainDelete)
	priv("GET /mail/domains/{id}/accounts/new", s.mailAccountNew)
	priv("POST /mail/domains/{id}/accounts", s.mailAccountCreate)
	priv("GET /mail/domains/{id}/accounts/{aid}", s.mailAccountShow)
	priv("POST /mail/domains/{id}/accounts/{aid}", s.mailAccountUpdate)
	priv("POST /mail/domains/{id}/accounts/{aid}/password", s.mailAccountPassword)
	priv("POST /mail/domains/{id}/accounts/{aid}/delete", s.mailAccountDelete)
	priv("POST /mail/domains/{id}/accounts/{aid}/import", s.mailImportStart)
	priv("POST /mail/domains/{id}/accounts/{aid}/import/test", s.mailImportProbe)
	priv("GET /mail/domains/{id}/accounts/{aid}/import/{iid}", s.mailImportStatus)
	priv("POST /mail/domains/{id}/accounts/{aid}/import/{iid}/cancel", s.mailImportCancel)
	priv("GET /monitor", s.monitorPage)
	priv("GET /monitor/host", s.monitorHost)
	priv("GET /profile", s.profile)
	priv("POST /profile/password", s.profilePassword)
	priv("POST /profile/2fa/start", s.mfaStart)
	priv("POST /profile/2fa/enable", s.mfaEnable)
	priv("POST /profile/2fa/disable", s.mfaDisable)
	priv("GET /security", s.security)
	priv("POST /monitor/disk/clean", s.diskClean)
	priv("POST /monitor/disk/measure", s.diskMeasure)
	priv("POST /security/2fa", s.securityRequire2FA)
	priv("POST /security/sessions/close", s.securitySessionClose)
	priv("POST /security/sessions/close-others", s.securitySessionsCloseOthers)
	priv("POST /security/alerts/ack", s.securityAlertsAck)
	priv("GET /settings/backups", s.backupKeysPage)
	priv("POST /settings/backups/generate", s.backupKeyGenerate)
	priv("POST /settings/backups/deactivate", s.backupKeyDeactivate)
	priv("POST /settings/backups/import", s.backupKeyImport)
	priv("POST /settings/backups/keys/{kid}/activate", s.backupKeyActivate)
	priv("POST /settings/backups/reveal", s.backupKeyReveal)
	priv("POST /settings/backups/keys/{kid}/delete", s.backupKeyDelete)
	priv("GET /sites/{id}/backups/scan", s.siteBackupScanForm)
	priv("POST /sites/{id}/backups/scan", s.siteBackupScan)
	priv("GET /audit", s.auditPage)
	priv("GET /audit/export", s.auditExport)
	priv("POST /audit/bucket", s.auditBucketSubmit)

	return sourceGuard(&trustedProxy{lookup: s.traefikIPs}, s.directAccess, securityHeaders(mux))
}

// --- Contexto de la request ---

type ctxKey int

const (
	userKey ctxKey = iota
	sessKey
	tokenKey
)

func currentUser(r *http.Request) *store.User {
	u, _ := r.Context().Value(userKey).(*store.User)
	return u
}

func currentSession(r *http.Request) *store.Session {
	sess, _ := r.Context().Value(sessKey).(*store.Session)
	return sess
}

func (s *Server) sessionFromRequest(r *http.Request) (string, *store.Session) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return "", nil
	}
	hash := auth.HashToken(c.Value)
	sess, err := s.st.Session(hash)
	if err != nil {
		return "", nil
	}
	return hash, sess
}

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hash, sess := s.sessionFromRequest(r)
		if sess == nil || sess.MFAPending {
			if n, _ := s.st.CountUsers(); n == 0 {
				http.Redirect(w, r, "/setup", http.StatusSeeOther)
				return
			}
			redirect(w, r, "/login")
			return
		}
		user, err := s.st.UserByID(sess.UserID)
		if err != nil {
			redirect(w, r, "/login")
			return
		}
		if r.Method != http.MethodGet {
			token := r.Header.Get("X-CSRF-Token")
			if token == "" {
				token = r.PostFormValue("csrf")
			}
			if !auth.SecureEqual(token, sess.CSRF) {
				http.Error(w, "Token CSRF inválido: recarga la página e intenta de nuevo.", http.StatusForbidden)
				return
			}
		}
		if time.Since(sess.LastSeen) > touchEvery {
			s.st.TouchSession(hash, time.Now())
		}
		if s.needs2FASetup(user, r) {
			s.setFlash(w, "error", "El 2FA es obligatorio en este panel: configúralo para seguir.")
			redirect(w, r, "/profile")
			return
		}
		ctx := context.WithValue(r.Context(), userKey, user)
		ctx = context.WithValue(ctx, sessKey, sess)
		ctx = context.WithValue(ctx, tokenKey, hash)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// redirect funciona tanto para navegación normal como para requests de htmx.
func redirect(w http.ResponseWriter, r *http.Request, to string) {
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", to)
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// --- Renderizado ---

type data map[string]any

func (s *Server) render(w http.ResponseWriter, r *http.Request, page string, d data) {
	t, ok := s.pages[page]
	if !ok {
		http.Error(w, "plantilla no encontrada: "+page, http.StatusInternalServerError)
		return
	}
	if d == nil {
		d = data{}
	}
	d["AssetVer"] = s.assetVer
	d["Path"] = r.URL.Path
	if msg, _ := d["Error"].(string); msg != "" && r.Method != http.MethodGet {
		auditFail(r, msg) // formulario devuelto con error
	}
	if u := currentUser(r); u != nil {
		// La versión exacta solo se muestra dentro del panel (el código es público).
		d["Version"] = s.version
		d["User"] = u
		hash, _ := r.Context().Value(tokenKey).(string)
		d["LoginAlerts"], _ = s.st.LoginAlerts(u.ID, hash)
		if s.require2FA() && !u.TOTPEnabled {
			d["Must2FA"] = true
		}
	}
	if sess := currentSession(r); sess != nil {
		d["CSRF"] = sess.CSRF
	}
	if _, ok := d["Flash"]; !ok {
		d["Flash"] = s.popFlash(w, r)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := t.ExecuteTemplate(w, "layout", d); err != nil {
		log.Printf("render %s: %v", page, err)
	}
}

func (s *Server) renderPartial(w http.ResponseWriter, name string, d any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.partials.ExecuteTemplate(w, name, d); err != nil {
		log.Printf("render partial %s: %v", name, err)
	}
}

type flash struct {
	Kind string // ok | error
	Msg  string
}

func (s *Server) setFlash(w http.ResponseWriter, kind, msg string) {
	if aw, ok := w.(*auditWriter); ok {
		if kind == "error" && aw.p.ev.Result != "error" {
			aw.p.ev.Result = "error"
			aw.p.ev.Detail = joinDetail(aw.p.ev.Detail, msg)
		} else if kind != "error" && aw.p.ev.Detail == "" {
			aw.p.ev.Detail = msg
		}
	}
	http.SetCookie(w, &http.Cookie{Name: flashCookie, Value: url.QueryEscape(kind + "|" + msg), Path: "/",
		HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 60})
}

func (s *Server) popFlash(w http.ResponseWriter, r *http.Request) *flash {
	c, err := r.Cookie(flashCookie)
	if err != nil {
		return nil
	}
	http.SetCookie(w, &http.Cookie{Name: flashCookie, Path: "/", MaxAge: -1})
	v, _ := url.QueryUnescape(c.Value)
	kind, msg, ok := strings.Cut(v, "|")
	if !ok {
		return nil
	}
	return &flash{Kind: kind, Msg: msg}
}

// --- Utilidades HTTP ---

func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; form-action 'self'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

func cacheStatic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=3600")
		next.ServeHTTP(w, r)
	})
}

func pathID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New("id inválido")
	}
	return id, nil
}
