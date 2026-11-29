package web

import (
	"html/template"
	"strings"
	"testing"
	"time"

	"world/internal/disk"
	"world/internal/store"
)

func TestDiskTemplates(t *testing.T) {
	s := &Server{pages: map[string]*template.Template{}}
	if err := s.parseTemplates(); err != nil {
		t.Fatal(err)
	}
	sd := disk.SiteDisk{ID: 3, Name: "tienda", Image: 1 << 30, Versions: 2, Volumes: 120 << 20, Backups: 30 << 20, Container: 1 << 20}
	sum := disk.Summary{At: time.Now(), Ready: true, Sites: []disk.SiteDisk{sd}, Images: 17 << 30, BuildCache: 9 << 30,
		Volumes: 6 << 30, OrphanVols: 4 << 30, OrphanCount: 30, Unused: 8 << 30, UnusedCount: 5, UnusedNames: []string{"world/eliminado:1"},
		Dangling: 1 << 30, DanglingCount: 2}
	render := func(page string, d data) string {
		d["CSRF"] = "t"
		var b strings.Builder
		if err := s.pages[page].ExecuteTemplate(&b, "layout", d); err != nil {
			t.Fatalf("%s: %v", page, err)
		}
		return b.String()
	}
	out := render("monitor", data{"Range": siteRanges[0], "Ranges": siteRanges, "Disk": sum,
		"DiskClean": disk.Clean{At: time.Now(), Cache: 45 << 30, Images: 13 << 30}})
	for _, want := range []string{`id="disco"`, `action="/monitor/disk/clean"`, "¿Limpiar la caché de Docker ahora?", "10.0 GB",
		`href="/sites/3"`, `data-v="158334976"`, "×2", "<code>world/eliminado:1</code>", "liberó 58.0 GB", "30 sin usar"} {
		if !strings.Contains(out, want) {
			t.Errorf("monitor: falta %q", want)
		}
	}
	// Sin medición todavía.
	if out := render("monitor", data{"Range": siteRanges[0], "Ranges": siteRanges, "Disk": disk.Summary{}}); !strings.Contains(out, "Midiendo") {
		t.Error("monitor sin medición")
	}
	site := &store.Site{ID: 3, Name: "tienda", Kind: store.KindPHP}
	met := siteMetrics{Range: siteRanges[0], Ranges: siteRanges, Empty: true}
	out = render("site", data{"Site": site, "Metrics": met, "Disk": sd, "DiskAt": time.Now()})
	for _, want := range []string{"<dt>Disco</dt>", "151 MB", "2 versiones guardadas", `href="/monitor#disco"`} {
		if !strings.Contains(out, want) {
			t.Errorf("sitio: falta %q", want)
		}
	}
	if out := render("site", data{"Site": site, "Metrics": met}); !strings.Contains(out, "aún sin medir") {
		t.Error("sitio sin medición")
	}
}
