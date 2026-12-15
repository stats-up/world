package web

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"world/internal/audit"
	"world/internal/bucket"
)

// Página de auditoría: la bitácora diaria con filtros, descarga en CSV, vista para imprimir y la
// copia diaria al bucket.

const (
	settingAuditBucket   = "audit_bucket"   // id del bucket donde se copian los archivos (vacío = no)
	settingAuditUploaded = "audit_uploaded" // último día copiado (YYYY-MM-DD)
	auditMaxDays         = 366              // rango máximo de una consulta
	auditMaxRows         = 5000             // filas que se muestran en la página
)

type auditDay struct {
	Day    string
	Events int
	Broken int // líneas que no cuadran con la cadena
}

type auditQuery struct {
	From, To, Q, Result, User string
}

func (q auditQuery) match(e audit.Event) bool {
	if q.Result != "" && e.Result != q.Result {
		return false
	}
	if q.User != "" && !strings.EqualFold(e.User, q.User) {
		return false
	}
	if q.Q == "" {
		return true
	}
	needle := strings.ToLower(q.Q)
	for _, f := range []string{e.User, e.IP, e.Action, e.Object, e.Detail} {
		if strings.Contains(strings.ToLower(f), needle) {
			return true
		}
	}
	return false
}

// parseAuditQuery lee los filtros; por defecto, los últimos 7 días.
func (s *Server) parseAuditQuery(r *http.Request) (auditQuery, string) {
	qs := r.URL.Query()
	today := s.audit.Today()
	q := auditQuery{From: qs.Get("desde"), To: qs.Get("hasta"), Q: strings.TrimSpace(qs.Get("q")), Result: qs.Get("resultado"), User: qs.Get("usuario")}
	if q.Result != "ok" && q.Result != "error" {
		q.Result = ""
	}
	if q.To == "" {
		q.To = today
	}
	if q.From == "" {
		t, _ := time.Parse("2006-01-02", q.To)
		q.From = t.AddDate(0, 0, -6).Format("2006-01-02")
	}
	from, err1 := time.Parse("2006-01-02", q.From)
	to, err2 := time.Parse("2006-01-02", q.To)
	switch {
	case err1 != nil || err2 != nil:
		return q, "Fechas inválidas."
	case from.After(to):
		return q, "La fecha de inicio es posterior a la de término."
	case to.Sub(from) > auditMaxDays*24*time.Hour:
		return q, fmt.Sprintf("El rango máximo es de %d días.", auditMaxDays)
	}
	return q, ""
}

// readAudit lee los días del rango (del más reciente al más antiguo) y aplica los filtros.
func (s *Server) readAudit(q auditQuery) ([]audit.Event, []auditDay, error) {
	days, err := s.audit.Days()
	if err != nil {
		return nil, nil, err
	}
	var events []audit.Event
	var summary []auditDay
	for i := len(days) - 1; i >= 0; i-- {
		day := days[i]
		if day < q.From || day > q.To {
			continue
		}
		list, _, err := s.audit.Day(day)
		if err != nil && len(list) == 0 {
			return nil, nil, fmt.Errorf("%s: %w", day, err)
		}
		sum := auditDay{Day: day, Events: len(list)}
		for j := len(list) - 1; j >= 0; j-- {
			if !list[j].Valid {
				sum.Broken++
			}
			if q.match(list[j]) {
				events = append(events, list[j])
			}
		}
		summary = append(summary, sum)
	}
	return events, summary, nil
}

func (s *Server) auditPage(w http.ResponseWriter, r *http.Request) {
	q, errMsg := s.parseAuditQuery(r)
	d := data{"Q": q, "Error": errMsg, "Retention": "2 años"}
	if errMsg == "" {
		events, days, err := s.readAudit(q)
		if err != nil {
			d["Error"] = err.Error()
		}
		d["Total"] = int64(len(events))
		if len(events) > auditMaxRows {
			events = events[:auditMaxRows]
			d["Limited"] = true
		}
		d["Events"], d["Days"] = events, days
		counts := map[string]int{}
		var errors int64
		broken := 0
		for _, e := range events {
			counts[e.Action]++
			if e.Result == "error" {
				errors++
			}
		}
		for _, day := range days {
			broken += day.Broken
		}
		d["Errors"], d["Broken"] = errors, broken
		d["ByAction"] = sortedCounts(counts)
	}
	d["Buckets"], _ = s.st.Buckets()
	d["AuditBucket"], _ = strconv.ParseInt(s.st.Setting(settingAuditBucket), 10, 64)
	d["Uploaded"] = s.st.Setting(settingAuditUploaded)
	d["Now"] = time.Now().In(s.audit.Loc())
	s.render(w, r, "audit", d)
}

type actionCount struct {
	Action string
	N      int
}

func sortedCounts(m map[string]int) []actionCount {
	out := make([]actionCount, 0, len(m))
	for k, v := range m {
		out = append(out, actionCount{k, v})
	}
	for i := 1; i < len(out); i++ { // pocos elementos: inserción
		for j := i; j > 0 && (out[j].N > out[j-1].N || (out[j].N == out[j-1].N && out[j].Action < out[j-1].Action)); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// auditExport descarga el rango filtrado en un solo CSV (punto y coma, con la columna "cadena").
func (s *Server) auditExport(w http.ResponseWriter, r *http.Request) {
	q, errMsg := s.parseAuditQuery(r)
	if errMsg != "" {
		http.Error(w, errMsg, http.StatusBadRequest)
		return
	}
	events, _, err := s.readAudit(q)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.note(r, "%s a %s, %d eventos", q.From, q.To, len(events))
	var buf bytes.Buffer
	buf.WriteString("\xef\xbb\xbf")
	cw := csv.NewWriter(&buf)
	cw.Comma = ';'
	cw.UseCRLF = true
	cw.Write(append(append([]string{}, audit.Header...), "cadena"))
	for i := len(events) - 1; i >= 0; i-- { // en orden cronológico
		e := events[i]
		chain := "ok"
		if !e.Valid {
			chain = "ALTERADA"
		}
		cw.Write([]string{e.Time.Format("2006-01-02 15:04:05"), e.User, e.IP, e.Action, e.Object, e.Result, e.Detail, e.Hash, chain})
	}
	cw.Flush()
	name := "auditoria-world-" + q.From + "_" + q.To + ".csv"
	if q.From == q.To {
		name = "auditoria-world-" + q.From + ".csv"
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Write(buf.Bytes())
}

// auditBucketSubmit elige el bucket de la copia diaria (0 = sin copia).
func (s *Server) auditBucketSubmit(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.FormValue("bucket"), 10, 64)
	if id == 0 {
		s.st.SetSetting(settingAuditBucket, "")
		s.note(r, "sin copia")
		s.setFlash(w, "ok", "La bitácora ya no se copia a un bucket.")
		redirect(w, r, "/audit")
		return
	}
	b, err := s.st.Bucket(id)
	if err != nil {
		s.setFlash(w, "error", "Ese bucket ya no está en world.")
		redirect(w, r, "/audit")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := s.backups.CheckBucket(ctx, id); err != nil {
		s.setFlash(w, "error", "No se pudo escribir en el bucket "+b.Name+": "+err.Error())
		redirect(w, r, "/audit")
		return
	}
	prev := s.st.Setting(settingAuditBucket)
	s.st.SetSetting(settingAuditBucket, strconv.FormatInt(id, 10))
	if prev != strconv.FormatInt(id, 10) {
		s.st.SetSetting(settingAuditUploaded, "") // bucket nuevo: se copian todos los días guardados
	}
	s.note(r, "bucket %s", b.Name)
	s.setFlash(w, "ok", "Listo: cada día, pasada la medianoche, se copia el archivo del día anterior a "+b.Name+" (carpeta world-audit/). Los días anteriores se copian en la próxima hora.")
	redirect(w, r, "/audit")
}

// RunAudit aplica la retención y copia al bucket los días cerrados, una vez por hora.
func (s *Server) RunAudit(ctx context.Context) {
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	timer := time.NewTimer(2 * time.Minute) // primera vuelta poco después de arrancar
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			s.audit.Close()
			return
		case <-timer.C:
		case <-tick.C:
		}
		if n, err := s.audit.Prune(); err != nil {
			log.Printf("auditoría: retención: %v", err)
		} else if n > 0 {
			s.auditSystem("auditoría: retención", "", "ok", fmt.Sprintf("%d archivo(s) de más de 2 años borrados", n))
		}
		s.uploadAudit(ctx)
	}
}

// uploadAudit copia al bucket los días cerrados que aún no se copiaron.
func (s *Server) uploadAudit(ctx context.Context) {
	id, _ := strconv.ParseInt(s.st.Setting(settingAuditBucket), 10, 64)
	if id == 0 {
		return
	}
	days, err := s.audit.Days()
	if err != nil {
		return
	}
	done := s.st.Setting(settingAuditUploaded)
	today := s.audit.Today()
	var creds bucket.Creds
	for _, day := range days {
		if day <= done || day >= today {
			continue
		}
		if creds.Bucket == "" {
			if creds, err = s.backups.Creds(id); err != nil {
				s.auditSystem("auditoría: copia al bucket", day, "error", err.Error())
				return
			}
		}
		if err := s.putAuditDay(ctx, creds, day); err != nil {
			s.auditSystem("auditoría: copia al bucket", day, "error", err.Error())
			return // se reintenta en la próxima hora
		}
		s.st.SetSetting(settingAuditUploaded, day)
		s.auditSystem("auditoría: copia al bucket", day, "ok", audit.Key(day))
	}
}

func (s *Server) putAuditDay(ctx context.Context, c bucket.Creds, day string) error {
	f, err := os.Open(s.audit.Path(day))
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	return bucket.Put(ctx, &http.Client{Timeout: 2 * time.Minute}, c, audit.Key(day), f, st.Size())
}
