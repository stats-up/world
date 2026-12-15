package audit

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestRecordAndVerify(t *testing.T) {
	l := New(t.TempDir())
	// 23:30 del 14 en Chile (UTC-3) ya es el 15 en UTC: debe quedar en el archivo del 14.
	now := time.Date(2026, 12, 15, 2, 30, 0, 0, time.UTC)
	l.now = func() time.Time { return now }
	l.Record(Event{User: "admin@x.cl", IP: "1.2.3.4", Action: "sitio: eliminar", Object: "sitio tienda", Detail: "con; punto y coma\ny salto"})
	l.Record(Event{User: System, Action: "respaldo programado", Object: "sitio tienda", Result: "error", Detail: "=CMD()"})
	l.Close()

	days, _ := l.Days()
	if len(days) != 1 || days[0] != "2026-12-14" {
		t.Fatalf("días: %v", days)
	}
	raw, _ := os.ReadFile(l.Path("2026-12-14"))
	if !strings.HasPrefix(string(raw), bom+"fecha;usuario;ip;accion") {
		t.Errorf("encabezado: %q", raw[:40])
	}
	if !strings.Contains(string(raw), "'=CMD()") {
		t.Error("no neutralizó la fórmula")
	}
	events, ok, err := l.Day("2026-12-14")
	if err != nil || !ok || len(events) != 2 {
		t.Fatalf("leer: %v %v %d", ok, err, len(events))
	}
	if !events[0].Valid || !events[1].Valid || events[0].Detail != "con; punto y coma\ny salto" || events[1].Result != "error" {
		t.Errorf("eventos: %+v", events)
	}
	if got := events[0].Time.Format("15:04"); got != "23:30" {
		t.Errorf("hora: %s", got)
	}

	// Al reabrir, la cadena continúa.
	l2 := New(l.dir)
	l2.now = func() time.Time { return now.Add(time.Minute) }
	l2.Record(Event{User: "admin@x.cl", Action: "salir"})
	l2.Close()
	events, _, _ = l2.Day("2026-12-14")
	if len(events) != 3 || !events[2].Valid {
		t.Fatalf("continuación: %+v", events)
	}

	// Editar una línea a mano rompe la cadena desde ahí.
	edited := strings.Replace(string(raw), "sitio: eliminar", "sitio: ver", 1)
	os.WriteFile(l.Path("2026-12-14"), []byte(edited), 0o600)
	events, _, _ = l.Day("2026-12-14")
	if events[0].Valid {
		t.Error("no detectó la edición")
	}
}

func TestPrune(t *testing.T) {
	l := New(t.TempDir())
	for _, d := range []time.Time{time.Date(2024, 1, 10, 15, 0, 0, 0, time.UTC), time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)} {
		l.now = func() time.Time { return d }
		l.Record(Event{User: "a", Action: "x"})
	}
	l.Close()
	l.now = func() time.Time { return time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC) }
	n, err := l.Prune()
	days, _ := l.Days()
	if err != nil || n != 1 || len(days) != 1 || days[0] != "2026-12-01" {
		t.Fatalf("prune: %d %v %v", n, err, days)
	}
	if _, err := os.Stat(l.dir + "/2024"); !os.IsNotExist(err) {
		t.Error("quedó la carpeta del año vacía")
	}
	if Key("2026-12-01") != "world-audit/2026/12/2026-12-01.csv" {
		t.Error(Key("2026-12-01"))
	}
}
