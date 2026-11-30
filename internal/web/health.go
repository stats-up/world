package web

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"time"

	"world/internal/mail"
)

// selfUpdateMaxAge: el timer de auto-update corre cada minuto; sobre esto se considera detenido.
const selfUpdateMaxAge = 3 * time.Minute

type cronStatus struct {
	LastRun    time.Time `json:"last_run"`
	SecondsAgo int       `json:"seconds_ago"`
	OK         bool      `json:"ok"`
	Error      string    `json:"error,omitempty"`
}

type healthReport struct {
	Version    string     `json:"version,omitempty"`
	OK         bool       `json:"ok"`
	AutoDeploy cronStatus `json:"auto_deploy"`      // revisión de ramas de los sitios (dentro del panel)
	SelfUpdate cronStatus `json:"self_update"`      // auto-update del propio panel (timer de systemd)
	UpdateMode string     `json:"self_update_mode"` // "on": aplica las versiones nuevas solo; "off": solo avisa
	Pending    string     `json:"-"`                // versión nueva sin aplicar ("abc1234 mensaje"), solo para el panel
	UpdateCmd  string     `json:"-"`                // comando para aplicarla
	SiteCron   cronStatus `json:"site_cron"`        // cron de los sitios (ej: schedule:run), dentro del panel
	Mail       *mailState `json:"mail,omitempty"`   // solo si el correo está activado
}

type mailState struct {
	mail.Status
	OK bool `json:"ok"`
}

func newCronStatus(last time.Time, ok bool, errMsg string) cronStatus {
	c := cronStatus{LastRun: last, OK: ok, Error: errMsg, SecondsAgo: -1}
	if !last.IsZero() {
		c.SecondsAgo = int(time.Since(last).Seconds())
	}
	return c
}

func (s *Server) healthStatus(ctx context.Context) healthReport {
	ph := s.poller.Health()
	rep := healthReport{
		Version:    s.version,
		AutoDeploy: newCronStatus(ph.LastRun, ph.OK, ph.Error),
	}
	ch := s.cron.Health()
	rep.SiteCron = newCronStatus(ch.LastRun, ch.OK, ch.Error)
	rep.SelfUpdate, rep.UpdateMode, rep.Pending = selfUpdateStatus(s.cfg.Path("update-heartbeat"), s.cfg.Path("update-available"))
	rep.UpdateCmd = "sudo " + s.cfg.RepoDir + "/scripts/update.sh --now"
	rep.OK = rep.AutoDeploy.OK && rep.SelfUpdate.OK && rep.SiteCron.OK
	if mail.Enabled(s.st) {
		st := s.mail.Status(ctx)
		rep.Mail = &mailState{Status: st, OK: st.OK()}
		rep.OK = rep.OK && st.OK()
	}
	return rep
}

// selfUpdateStatus lee lo que deja scripts/update.sh: la hora y el modo de su último chequeo
// ("<unix> on|off") y la versión nueva sin aplicar, si hay.
func selfUpdateStatus(heartbeat, available string) (st cronStatus, mode, pending string) {
	fi, err := os.Stat(heartbeat)
	if err != nil {
		return newCronStatus(time.Time{}, false, "sin registro: el timer world-update no ha corrido"), "", ""
	}
	st = newCronStatus(fi.ModTime(), time.Since(fi.ModTime()) < selfUpdateMaxAge, "")
	mode = "on" // versiones anteriores de update.sh solo escribían la hora
	if b, err := os.ReadFile(heartbeat); err == nil {
		if f := strings.Fields(string(b)); len(f) > 1 && f[1] == "off" {
			mode = "off"
		}
	}
	if b, err := os.ReadFile(available); err == nil {
		pending = strings.TrimSpace(string(b))
	}
	return st, mode, pending
}

// health es público (sin login) para monitores externos tipo UptimeRobot: responde 503 si algún cron está detenido.
func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	rep := s.healthStatus(r.Context())
	if !fromLoopback(r) {
		rep.Version = "" // desde internet no se publica la versión exacta (el código es público)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if !rep.OK {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	json.NewEncoder(w).Encode(rep)
}
