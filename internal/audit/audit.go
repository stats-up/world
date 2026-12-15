// Package audit guarda la bitácora de world: cada acción del panel y cada evento automático, en un
// archivo CSV por día (hora de Chile), separado por punto y coma para que Excel en español lo abra
// con doble clic:
//
//	<dir>/2026/12/2026-12-14.csv
//
// Las líneas solo se agregan, nunca se modifican. Cada una lleva el hash de la anterior (sha256), así
// que si alguien edita o borra una línea a mano, la verificación lo detecta. La cadena empieza de
// nuevo cada día. Los archivos se borran pasada la retención (2 años) y se pueden copiar a un bucket.
package audit

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // America/Santiago aunque el servidor no tenga zonas horarias
)

// Retention: cuánto se guardan los archivos en el servidor.
const Retention = 2 * 365 * 24 * time.Hour

// System es el usuario de los eventos automáticos (respaldos programados, auto-deploy, …).
const System = "sistema"

// Header: columnas del archivo. Las nuevas se agregan siempre al final.
var Header = []string{"fecha", "usuario", "ip", "accion", "objeto", "resultado", "detalle", "hash"}

const bom = "\xef\xbb\xbf" // para que Excel lea UTF-8 (tildes y ñ)

// Event es una línea de la bitácora.
type Event struct {
	Time   time.Time
	User   string
	IP     string
	Action string // ej: "sitio: eliminar"
	Object string // ej: "sitio tienda"
	Result string // "ok" o "error"
	Detail string
	Hash   string

	Valid bool // al leer: la línea cuadra con la cadena
}

func (e Event) fields() []string {
	return []string{e.Time.Format("2006-01-02 15:04:05"), e.User, e.IP, e.Action, e.Object, e.Result, e.Detail}
}

// Log escribe y lee la bitácora.
type Log struct {
	dir string
	loc *time.Location
	now func() time.Time

	mu       sync.Mutex
	day      string // día del archivo abierto
	f        *os.File
	lastHash string
}

func New(dir string) *Log {
	loc, err := time.LoadLocation("America/Santiago")
	if err != nil {
		loc = time.Local
	}
	return &Log{dir: dir, loc: loc, now: time.Now}
}

// Loc: zona horaria de los días de la bitácora.
func (l *Log) Loc() *time.Location { return l.loc }

// Path del archivo de un día (YYYY-MM-DD).
func (l *Log) Path(day string) string {
	return filepath.Join(l.dir, day[:4], day[5:7], day+".csv")
}

// seed: hash inicial de cada día.
func seed(day string) string {
	h := sha256.Sum256([]byte("world-audit:" + day))
	return hex.EncodeToString(h[:])
}

func chain(prev string, fields []string) string {
	h := sha256.New()
	h.Write([]byte(prev))
	for _, f := range fields {
		h.Write([]byte{0})
		h.Write([]byte(f))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func clean(s string) string {
	s = strings.ToValidUTF8(s, "�")
	// Evita que Excel interprete el texto como fórmula (inyección CSV).
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		s = "'" + s
	}
	if len(s) > 2000 {
		s = s[:2000] + "…"
	}
	return s
}

// Record agrega un evento. Nunca falla hacia quien lo llama: si no se puede escribir, queda en el log
// del servicio.
func (l *Log) Record(e Event) {
	if l == nil { // sin bitácora (tests)
		return
	}
	if e.Time.IsZero() {
		e.Time = l.now()
	}
	e.Time = e.Time.In(l.loc)
	if e.Result == "" {
		e.Result = "ok"
	}
	e.User, e.IP, e.Action, e.Object, e.Result, e.Detail =
		clean(e.User), clean(e.IP), clean(e.Action), clean(e.Object), clean(e.Result), clean(e.Detail)
	log.Printf("auditoría: %s · %s · %s · %s · %s %s", e.User, e.IP, e.Action, e.Object, e.Result, e.Detail)

	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.write(e); err != nil {
		log.Printf("auditoría: no se pudo escribir: %v", err)
	}
}

func (l *Log) write(e Event) error {
	day := e.Time.Format("2006-01-02")
	if day != l.day || l.f == nil {
		if l.f != nil {
			l.f.Close()
			l.f = nil
		}
		if err := l.open(day); err != nil {
			return err
		}
	}
	fields := e.fields()
	e.Hash = chain(l.lastHash, fields)
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	w.Comma = ';'
	w.UseCRLF = true
	w.Write(append(fields, e.Hash))
	w.Flush()
	if _, err := l.f.Write(buf.Bytes()); err != nil {
		return err
	}
	l.lastHash = e.Hash
	return nil
}

// open abre (o crea) el archivo del día y recupera el último hash.
func (l *Log) open(day string) error {
	path := l.Path(day)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.lastHash = seed(day)
	if st.Size() == 0 {
		var buf bytes.Buffer
		buf.WriteString(bom)
		w := csv.NewWriter(&buf)
		w.Comma = ';'
		w.UseCRLF = true
		w.Write(Header)
		w.Flush()
		if _, err := f.Write(buf.Bytes()); err != nil {
			f.Close()
			return err
		}
	} else if events, err := readFile(path); err == nil && len(events) > 0 {
		l.lastHash = events[len(events)-1].Hash
	}
	l.f, l.day = f, day
	return nil
}

// Close cierra el archivo abierto.
func (l *Log) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f != nil {
		l.f.Close()
		l.f = nil
	}
}

// readFile lee un día y verifica la cadena.
func readFile(path string) ([]Event, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return parse(f, strings.TrimSuffix(filepath.Base(path), ".csv"))
}

func parse(r io.Reader, day string) ([]Event, error) {
	br := bufio.NewReader(r)
	if b, _ := br.Peek(len(bom)); string(b) == bom {
		br.Discard(len(bom))
	}
	cr := csv.NewReader(br)
	cr.Comma = ';'
	cr.FieldsPerRecord = -1
	cr.LazyQuotes = true
	var out []Event
	prev := seed(day)
	first := true
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return out, err
		}
		if first {
			first = false
			if len(rec) > 0 && rec[0] == Header[0] {
				continue
			}
		}
		if len(rec) < len(Header) {
			rec = append(rec, make([]string, len(Header)-len(rec))...)
		}
		e := Event{User: rec[1], IP: rec[2], Action: rec[3], Object: rec[4], Result: rec[5], Detail: rec[6], Hash: rec[7]}
		e.Time, _ = time.ParseInLocation("2006-01-02 15:04:05", rec[0], time.Local)
		e.Valid = chain(prev, rec[:7]) == e.Hash
		prev = e.Hash
		out = append(out, e)
	}
	return out, nil
}

// Day lee los eventos de un día; ok=false si no hay archivo.
func (l *Log) Day(day string) ([]Event, bool, error) {
	if !validDay(day) {
		return nil, false, errors.New("día inválido")
	}
	events, err := readFile(l.Path(day))
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	for i := range events {
		events[i].Time = time.Date(events[i].Time.Year(), events[i].Time.Month(), events[i].Time.Day(),
			events[i].Time.Hour(), events[i].Time.Minute(), events[i].Time.Second(), 0, l.loc)
	}
	return events, true, err
}

func validDay(day string) bool {
	_, err := time.Parse("2006-01-02", day)
	return err == nil && len(day) == 10
}

// Days lista los días con archivo, del más antiguo al más reciente.
func (l *Log) Days() ([]string, error) {
	matches, err := filepath.Glob(filepath.Join(l.dir, "[0-9][0-9][0-9][0-9]", "[0-9][0-9]", "*.csv"))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range matches {
		day := strings.TrimSuffix(filepath.Base(m), ".csv")
		if validDay(day) {
			out = append(out, day)
		}
	}
	sort.Strings(out)
	return out, nil
}

// Today: el día actual en hora de Chile.
func (l *Log) Today() string { return l.now().In(l.loc).Format("2006-01-02") }

// Prune borra los archivos más antiguos que la retención y las carpetas que quedan vacías.
func (l *Log) Prune() (int, error) {
	days, err := l.Days()
	if err != nil {
		return 0, err
	}
	limit := l.now().In(l.loc).Add(-Retention).Format("2006-01-02")
	n := 0
	for _, day := range days {
		if day >= limit {
			break
		}
		if err := os.Remove(l.Path(day)); err != nil {
			return n, err
		}
		n++
		os.Remove(filepath.Dir(l.Path(day)))                // mes vacío
		os.Remove(filepath.Dir(filepath.Dir(l.Path(day)))) // año vacío
	}
	return n, nil
}

// Size del archivo de un día (para subirlo).
func (l *Log) Size(day string) (int64, error) {
	st, err := os.Stat(l.Path(day))
	if err != nil {
		return 0, err
	}
	return st.Size(), nil
}

// Key: nombre del archivo de un día en el bucket.
func Key(day string) string { return fmt.Sprintf("world-audit/%s/%s/%s.csv", day[:4], day[5:7], day) }
