// Package disk mide lo que Docker ocupa en el disco y lo mantiene a raya: cada hora recorta la
// caché de build (crece con cada deploy) y borra las imágenes sin nombre que dejan los builds.
// Nunca borra volúmenes ni imágenes con nombre: ahí hay datos o versiones para volver atrás.
package disk

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"

	"world/internal/docker"
)

const (
	// MaxBuildCache: tamaño al que se recorta la caché de build. Basta para que los deploys
	// reutilicen las capas de composer/npm de las últimas versiones de cada sitio.
	MaxBuildCache = 10 << 30
	cleanEvery    = time.Hour
	measureEvery  = 30 * time.Minute
	measureWait   = 2 * time.Minute // Docker puede tardar en calcular los tamaños
)

// Snapshot es la última medición.
type Snapshot struct {
	At    time.Time
	Err   string
	Usage *docker.DiskUsage
}

// Clean es el resultado de una limpieza.
type Clean struct {
	At     time.Time
	Cache  int64 // bytes liberados de la caché de build
	Images int64 // bytes liberados de imágenes sin nombre
	Err    string
	Manual bool
}

func (c Clean) Total() int64 { return c.Cache + c.Images }

type Janitor struct {
	dc *docker.Client

	mu        sync.Mutex
	snap      Snapshot
	lastClean Clean
	busy      bool
}

func New(dc *docker.Client) *Janitor { return &Janitor{dc: dc} }

// Run limpia al iniciar y cada hora, y mide cada 30 minutos.
func (j *Janitor) Run(ctx context.Context) {
	j.CleanNow(ctx, false)
	clean := time.NewTicker(cleanEvery)
	measure := time.NewTicker(measureEvery)
	defer clean.Stop()
	defer measure.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-clean.C:
			j.CleanNow(ctx, false)
		case <-measure.C:
			j.Measure(ctx)
		}
	}
}

func (j *Janitor) Snapshot() Snapshot {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.snap
}

func (j *Janitor) LastClean() Clean {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.lastClean
}

// Busy: hay una medición o limpieza en curso.
func (j *Janitor) Busy() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.busy
}

func (j *Janitor) claim() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.busy {
		return false
	}
	j.busy = true
	return true
}

func (j *Janitor) release() {
	j.mu.Lock()
	j.busy = false
	j.mu.Unlock()
}

// Measure actualiza la medición (si no hay otra en curso).
func (j *Janitor) Measure(ctx context.Context) {
	if !j.claim() {
		return
	}
	defer j.release()
	j.measure(ctx)
}

func (j *Janitor) measure(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, measureWait)
	defer cancel()
	u, err := j.dc.DiskUsage(ctx)
	snap := Snapshot{At: time.Now(), Usage: u}
	if err != nil {
		snap.Err = err.Error()
		snap.Usage = j.Snapshot().Usage // se conserva la anterior
	}
	j.mu.Lock()
	j.snap = snap
	j.mu.Unlock()
}

// CleanNow recorta la caché de build, borra las imágenes sin nombre y vuelve a medir.
// Devuelve false si ya había otra limpieza o medición en curso.
func (j *Janitor) CleanNow(ctx context.Context, manual bool) bool {
	if !j.claim() {
		return false
	}
	defer j.release()
	res := Clean{At: time.Now(), Manual: manual}
	var errs []string
	cctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	if n, err := j.dc.BuildCachePrune(cctx, MaxBuildCache); err != nil {
		errs = append(errs, "caché de build: "+err.Error())
	} else {
		res.Cache = n
	}
	if n, err := j.dc.ImagesPruneDangling(cctx); err != nil {
		errs = append(errs, "imágenes: "+err.Error())
	} else {
		res.Images = n
	}
	res.Err = strings.Join(errs, "; ")
	if res.Total() > 0 || res.Err != "" {
		log.Printf("disco: limpieza liberó %d MB (caché %d MB, imágenes %d MB)%s", res.Total()>>20, res.Cache>>20, res.Images>>20,
			map[bool]string{true: " · " + res.Err, false: ""}[res.Err != ""])
	}
	j.mu.Lock()
	j.lastClean = res
	j.mu.Unlock()
	j.measure(ctx)
	return true
}
