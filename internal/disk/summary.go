package disk

import (
	"sort"
	"strings"
	"time"

	"world/internal/docker"
)

// SiteRef identifica lo que pertenece a un sitio en Docker.
type SiteRef struct {
	ID      int64
	Name    string
	Volumes []string // volúmenes de sus carpetas persistentes
	Backups int64    // bytes de sus backups en el disco (los mide quien llama)
}

// SiteDisk es lo que ocupa un sitio.
type SiteDisk struct {
	ID        int64
	Name      string
	Image     int64 // versión en uso (incluye la base PHP/nginx, compartida con otros sitios)
	Versions  int   // imágenes guardadas (la actual y la anterior, para volver atrás)
	Volumes   int64 // carpetas persistentes
	Container int64 // lo que el contenedor escribió fuera de sus carpetas persistentes
	Backups   int64
}

// Own: lo que ocupa solo este sitio (sin la imagen, que comparte capas con otros sitios).
func (s SiteDisk) Own() int64 { return s.Volumes + s.Container + s.Backups }

// Summary resume la medición.
type Summary struct {
	At    time.Time
	Err   string
	Ready bool

	Sites []SiteDisk // de mayor a menor (datos propios + imagen)

	Images        int64 // capas de todas las imágenes (cada capa una vez)
	BuildCache    int64
	CacheFree     int64 // caché que no está en uso y se puede recortar
	Dangling      int64 // imágenes sin nombre (se borran solas)
	DanglingCount int
	Unused        int64 // imágenes con nombre sin contenedor ni sitio (bases de build, sitios eliminados, pruebas)
	UnusedCount   int
	UnusedNames   []string
	Volumes       int64
	OrphanVols    int64 // volúmenes que ningún contenedor monta
	OrphanCount   int
}

func repoOf(tag string) string {
	if i := strings.LastIndex(tag, ":"); i > 0 && !strings.Contains(tag[i:], "/") {
		return tag[:i]
	}
	return tag
}

// Summarize arma el resumen por sitio a partir de la medición de Docker.
func Summarize(snap Snapshot, sites []SiteRef) Summary {
	sum := Summary{At: snap.At, Err: snap.Err, Ready: snap.Usage != nil}
	u := snap.Usage
	if u == nil {
		return sum
	}
	sum.Images = u.LayersSize
	for _, b := range u.BuildCache {
		sum.BuildCache += b.Size
		if !b.InUse {
			sum.CacheFree += b.Size
		}
	}
	vols := map[string]docker.DiskVolume{}
	for _, v := range u.Volumes {
		vols[v.Name] = v
		sum.Volumes += v.Size()
		if !v.InUse() {
			sum.OrphanVols += v.Size()
			sum.OrphanCount++
		}
	}
	siteRepo := map[string]bool{}
	for _, s := range sites {
		siteRepo["world/"+s.Name] = true
	}
	// Imagen que usa cada contenedor de sitio, y lo que escribió.
	inUse := map[string]bool{}
	ctrByRepo := map[string]docker.DiskContainer{}
	for _, c := range u.Containers {
		inUse[c.Image] = true
		if r := repoOf(c.Image); siteRepo[r] {
			ctrByRepo[r] = c
		}
	}
	for _, img := range u.Images {
		if img.Dangling() {
			if img.Containers <= 0 {
				sum.Dangling += img.Size
				sum.DanglingCount++
			}
			continue
		}
		ours := false
		used := img.Containers > 0
		for _, t := range img.RepoTags {
			ours = ours || siteRepo[repoOf(t)]
			used = used || inUse[t]
		}
		if !ours && !used {
			sum.Unused += img.Size
			sum.UnusedCount++
			if len(img.RepoTags) > 0 && len(sum.UnusedNames) < 30 {
				sum.UnusedNames = append(sum.UnusedNames, img.RepoTags[0])
			}
		}
	}
	for _, s := range sites {
		repo := "world/" + s.Name
		d := SiteDisk{ID: s.ID, Name: s.Name, Backups: s.Backups}
		ctr, running := ctrByRepo[repo]
		var newest docker.DiskImage
		for _, img := range u.Images {
			mine, current := false, false
			for _, t := range img.RepoTags {
				if repoOf(t) == repo {
					mine = true
					current = current || (running && t == ctr.Image)
				}
			}
			if !mine {
				continue
			}
			d.Versions++
			if current {
				d.Image = img.Size
			}
			if img.Created > newest.Created {
				newest = img
			}
		}
		if d.Image == 0 {
			d.Image = newest.Size
		}
		if running && ctr.SizeRw > 0 {
			d.Container = ctr.SizeRw
		}
		for _, name := range s.Volumes {
			d.Volumes += vols[name].Size()
		}
		sum.Sites = append(sum.Sites, d)
	}
	sort.SliceStable(sum.Sites, func(i, j int) bool {
		return sum.Sites[i].Own()+sum.Sites[i].Image > sum.Sites[j].Own()+sum.Sites[j].Image
	})
	return sum
}

// Site devuelve lo del sitio indicado.
func (s Summary) Site(id int64) (SiteDisk, bool) {
	for _, d := range s.Sites {
		if d.ID == id {
			return d, true
		}
	}
	return SiteDisk{}, false
}
