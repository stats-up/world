package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"world/internal/audit"
	"world/internal/auth"
	"world/internal/store"
)

// API interna para el "olvidé mi contraseña" del webmail. Solo responde a contenedores del servidor
// (no por Traefik ni desde internet: ver sourceGuard) y con el token de `world mail-api-token`.
//
//  1. POST /internal/mail/recovery/request {email}  → correo de respaldo + código del enlace (1 h).
//     El webmail envía el enlace al respaldo. Pedir otro enlace anula el anterior.
//  2. POST /internal/mail/recovery/check   {code}   → si el enlace sigue vigente (no lo consume:
//     los antivirus y Gmail abren los enlaces de los correos).
//  3. POST /internal/mail/recovery/confirm {code}   → genera la contraseña nueva, la cambia en
//     Stalwart, marca el enlace como usado y la devuelve para mostrarla una sola vez.

const (
	SettingMailAPIToken = "mail_api_token" // hash del token (el token solo se muestra al crearlo)

	recoveryTTL        = time.Hour
	recoveryMaxPerHour = 3 // enlaces por buzón por hora
	internalPrefix     = "/internal/"
)

func (s *Server) internalRoutes(mux *http.ServeMux) {
	api := func(pattern string, h http.HandlerFunc) { mux.Handle(pattern, s.requireAPIToken(h)) }
	api("POST /internal/mail/recovery/request", s.recoveryRequest)
	api("POST /internal/mail/recovery/check", s.recoveryCheck)
	api("POST /internal/mail/recovery/confirm", s.recoveryConfirm)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

type apiStatus struct {
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
}

// requireAPIToken exige "Authorization: Bearer <token>". Los intentos fallidos se limitan por IP.
func (s *Server) requireAPIToken(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := clientIP(r)
		if s.apiLim.blocked(ip) {
			writeJSON(w, http.StatusTooManyRequests, apiStatus{Status: "rate_limited", Message: "demasiados intentos con un token inválido"})
			return
		}
		want := s.st.Setting(SettingMailAPIToken)
		if want == "" {
			writeJSON(w, http.StatusServiceUnavailable, apiStatus{Status: "disabled", Message: "API sin token: créalo en el servidor con sudo world mail-api-token"})
			return
		}
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || !auth.SecureEqual(auth.HashToken(strings.TrimSpace(got)), want) {
			s.apiLim.fail(ip)
			log.Printf("api interna: token inválido desde %s", ip)
			s.audit.Record(audit.Event{User: "api interna", IP: ip, Action: "api: token inválido", Result: "error"})
			writeJSON(w, http.StatusUnauthorized, apiStatus{Status: "unauthorized"})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
		next(w, r)
	})
}

type recoveryBody struct {
	Email    string `json:"email"`
	Code     string `json:"code"`
	ClientIP string `json:"client_ip"` // IP del usuario del webmail (solo para el log)
}

func readRecoveryBody(w http.ResponseWriter, r *http.Request) (recoveryBody, bool) {
	var b recoveryBody
	if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
		writeJSON(w, http.StatusBadRequest, apiStatus{Status: "bad_request", Message: "JSON inválido"})
		return b, false
	}
	b.Email = strings.ToLower(strings.TrimSpace(b.Email))
	b.Code = strings.TrimSpace(b.Code)
	if len(b.ClientIP) > 64 {
		b.ClientIP = b.ClientIP[:64]
	}
	return b, true
}

func (s *Server) recoveryRequest(w http.ResponseWriter, r *http.Request) {
	b, ok := readRecoveryBody(w, r)
	if !ok {
		return
	}
	if b.Email == "" || len(b.Email) > 254 {
		writeJSON(w, http.StatusBadRequest, apiStatus{Status: "bad_request", Message: "falta email"})
		return
	}
	accountID, recovery, err := s.st.MailRecoveryByEmail(b.Email)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, apiStatus{Status: "error", Message: err.Error()})
		return
	}
	if recovery == "" {
		// Buzón inexistente o sin respaldo: el webmail responde lo mismo en ambos casos.
		writeJSON(w, http.StatusOK, apiStatus{Status: "no_recovery"})
		return
	}
	now := time.Now()
	if n, err := s.st.RecoveryCodesSince(accountID, now.Add(-time.Hour)); err != nil {
		writeJSON(w, http.StatusInternalServerError, apiStatus{Status: "error", Message: err.Error()})
		return
	} else if n >= recoveryMaxPerHour {
		log.Printf("recuperación de %s: límite de %d enlaces por hora (ip %s)", b.Email, recoveryMaxPerHour, b.ClientIP)
		s.recoveryAudit("pedir enlace", b.Email, b.ClientIP, "error", fmt.Sprintf("límite de %d enlaces por hora", recoveryMaxPerHour))
		w.Header().Set("Retry-After", strconv.Itoa(int(time.Hour.Seconds())))
		writeJSON(w, http.StatusTooManyRequests, apiStatus{Status: "rate_limited", Message: "demasiados enlaces pedidos para este buzón: intenta en una hora"})
		return
	}
	code := auth.RandomToken(32)
	if err := s.st.CreateRecoveryCode(auth.HashToken(code), accountID, b.Email, now, recoveryTTL); err != nil {
		writeJSON(w, http.StatusInternalServerError, apiStatus{Status: "error", Message: err.Error()})
		return
	}
	log.Printf("recuperación de %s: enlace enviado al respaldo (ip %s)", b.Email, b.ClientIP)
	s.recoveryAudit("pedir enlace", b.Email, b.ClientIP, "ok", "enlace entregado al webmail para el correo de respaldo")
	writeJSON(w, http.StatusOK, map[string]string{
		"status":     "ok",
		"email":      b.Email,
		"recovery":   recovery,
		"code":       code,
		"expires_at": now.Add(recoveryTTL).UTC().Format(time.RFC3339),
	})
}

func expired(w http.ResponseWriter) {
	writeJSON(w, http.StatusGone, apiStatus{Status: "expired"})
}

func (s *Server) recoveryCheck(w http.ResponseWriter, r *http.Request) {
	b, ok := readRecoveryBody(w, r)
	if !ok {
		return
	}
	c, err := s.st.RecoveryCodeValid(auth.HashToken(b.Code), time.Now())
	if errors.Is(err, store.ErrRecoveryCode) || b.Code == "" {
		expired(w)
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, apiStatus{Status: "error", Message: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"status":     "valid",
		"email":      c.Email,
		"expires_at": c.ExpiresAt.UTC().Format(time.RFC3339),
	})
}

func (s *Server) recoveryConfirm(w http.ResponseWriter, r *http.Request) {
	b, ok := readRecoveryBody(w, r)
	if !ok {
		return
	}
	if b.Code == "" {
		expired(w)
		return
	}
	hash := auth.HashToken(b.Code)
	c, err := s.st.UseRecoveryCode(hash, time.Now())
	if errors.Is(err, store.ErrRecoveryCode) {
		expired(w)
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, apiStatus{Status: "error", Message: err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	reset := s.resetMailbox
	if s.recoveryReset != nil {
		reset = s.recoveryReset // tests
	}
	password, err := reset(ctx, c)
	if err != nil {
		// No se cambió nada: el enlace vuelve a quedar disponible para reintentar.
		s.st.ReleaseRecoveryCode(hash)
		log.Printf("recuperación de %s: no se pudo cambiar la contraseña: %v", c.Email, err)
		s.recoveryAudit("cambiar contraseña", c.Email, b.ClientIP, "error", err.Error())
		writeJSON(w, http.StatusBadGateway, apiStatus{Status: "error", Message: "no se pudo cambiar la contraseña, intenta de nuevo en unos minutos"})
		return
	}
	log.Printf("recuperación de %s: contraseña cambiada (ip %s)", c.Email, b.ClientIP)
	s.recoveryAudit("cambiar contraseña", c.Email, b.ClientIP, "ok", "con el enlace del correo de respaldo")
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "email": c.Email, "password": password})
}

// resetMailbox comprueba que el buzón siga existiendo con esa dirección y le pone una contraseña nueva.
func (s *Server) resetMailbox(ctx context.Context, c *store.RecoveryCode) (string, error) {
	a, err := s.mailAPI.Account(ctx, c.AccountID)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(a.Email, c.Email) {
		return "", errors.New("el buzón cambió de dirección")
	}
	password := generatePassword()
	if err := s.mailAPI.SetPassword(ctx, a.ID, password); err != nil {
		return "", err
	}
	return password, nil
}

// recoveryAudit anota en la bitácora un paso del "olvidé mi contraseña" (IP: la del usuario en el webmail).
func (s *Server) recoveryAudit(step, mailbox, ip, result, detail string) {
	s.audit.Record(audit.Event{User: "webmail", IP: ip, Action: "correo: recuperación, " + step, Object: "buzón " + mailbox, Result: result, Detail: detail})
}
