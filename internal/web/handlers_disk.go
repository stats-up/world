package web

import (
	"context"
	"net/http"
	"time"

	"world/internal/deploy"
	"world/internal/disk"
)

// Espacio en disco por sitio y limpieza de lo que Docker acumula (caché de build, imágenes sin nombre).

// RunDisk mide el disco y limpia la caché de build cada hora.
func (s *Server) RunDisk(ctx context.Context) { s.disk.Run(ctx) }

// diskSummary arma el resumen por sitio con la última medición.
func (s *Server) diskSummary() disk.Summary {
	sites, _ := s.st.Sites()
	refs := make([]disk.SiteRef, 0, len(sites))
	for _, site := range sites {
		ref := disk.SiteRef{ID: site.ID, Name: site.Name, Backups: s.backups.DiskUsage(site.ID)}
		for _, p := range site.PersistPaths {
			ref.Volumes = append(ref.Volumes, deploy.VolumeName(site.Name, p))
		}
		refs = append(refs, ref)
	}
	return disk.Summarize(s.disk.Snapshot(), refs)
}

func (s *Server) diskClean(w http.ResponseWriter, r *http.Request) {
	if s.disk.Busy() {
		s.setFlash(w, "error", "Ya hay una medición o limpieza en curso: espera un momento.")
		redirect(w, r, "/monitor#disco")
		return
	}
	go s.disk.CleanNow(context.Background(), true)
	s.setFlash(w, "ok", "Limpieza iniciada. Puede tardar unos minutos; recarga la página para ver el resultado.")
	redirect(w, r, "/monitor#disco")
}

func (s *Server) diskMeasure(w http.ResponseWriter, r *http.Request) {
	if s.disk.Busy() {
		s.setFlash(w, "error", "Ya hay una medición o limpieza en curso: espera un momento.")
		redirect(w, r, "/monitor#disco")
		return
	}
	done := make(chan struct{})
	go func() {
		s.disk.Measure(context.Background())
		close(done)
	}()
	select { // casi siempre termina en unos segundos; si no, sigue en segundo plano
	case <-done:
	case <-time.After(25 * time.Second):
		s.setFlash(w, "ok", "La medición sigue en curso: recarga en un minuto.")
	}
	redirect(w, r, "/monitor#disco")
}
