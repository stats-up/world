package disk

import (
	"testing"
	"time"

	"world/internal/docker"
)

func vol(name string, size, refs int64) docker.DiskVolume {
	v := docker.DiskVolume{Name: name}
	v.UsageData = &struct {
		Size     int64 `json:"Size"`
		RefCount int64 `json:"RefCount"`
	}{size, refs}
	return v
}

func TestSummarize(t *testing.T) {
	u := &docker.DiskUsage{
		LayersSize: 5000,
		Images: []docker.DiskImage{
			{ID: "1", RepoTags: []string{"world/statsup:10"}, Size: 1000, Containers: 1, Created: 10},
			{ID: "2", RepoTags: []string{"world/statsup:9"}, Size: 990, Containers: 0, Created: 9},
			// statsup-trade empieza igual que statsup: no deben mezclarse.
			{ID: "3", RepoTags: []string{"world/statsup-trade:4"}, Size: 800, Containers: 1, Created: 8},
			{ID: "4", RepoTags: []string{"<none>:<none>"}, Size: 300, Containers: 0},
			{ID: "5", RepoTags: []string{"world/eliminado:1"}, Size: 700, Containers: 0},
			{ID: "6", RepoTags: []string{"serversideup/php:8.4-fpm-nginx"}, Size: 600, Containers: 0},
			{ID: "7", RepoTags: []string{"traefik:v3.6"}, Size: 200, Containers: 1},
		},
		Containers: []docker.DiskContainer{
			{Names: []string{"/world-statsup-12"}, Image: "world/statsup:10", SizeRw: 50},
			{Names: []string{"/world-statsup-trade-3"}, Image: "world/statsup-trade:4", SizeRw: 0},
			{Names: []string{"/world-traefik"}, Image: "traefik:v3.6", SizeRw: 1},
		},
		Volumes: []docker.DiskVolume{
			vol("world-statsup-var-www-html-storage", 100, 1),
			vol("world-statsup-trade-var-www-html-storage", 20, 1),
			vol("world-eliminado-var-www-html-storage", 400, 0),
		},
		BuildCache: []docker.DiskBuildCache{{Size: 3000}, {Size: 500, InUse: true}},
	}
	now := time.Now()
	sum := Summarize(Snapshot{At: now, Usage: u}, []SiteRef{
		{ID: 1, Name: "statsup", Volumes: []string{"world-statsup-var-www-html-storage"}, Backups: 30},
		{ID: 2, Name: "statsup-trade", Volumes: []string{"world-statsup-trade-var-www-html-storage"}},
		{ID: 3, Name: "nuevo"},
	})
	if !sum.Ready || sum.Images != 5000 || sum.BuildCache != 3500 || sum.CacheFree != 3000 {
		t.Errorf("totales: %+v", sum)
	}
	if sum.DanglingCount != 1 || sum.Dangling != 300 || sum.UnusedCount != 2 || sum.Unused != 1300 {
		t.Errorf("sin uso: %+v", sum)
	}
	if sum.OrphanCount != 1 || sum.OrphanVols != 400 || sum.Volumes != 520 {
		t.Errorf("volúmenes: %+v", sum)
	}
	s1, _ := sum.Site(1)
	if s1.Image != 1000 || s1.Versions != 2 || s1.Volumes != 100 || s1.Container != 50 || s1.Backups != 30 || s1.Own() != 180 {
		t.Errorf("statsup: %+v", s1)
	}
	s2, _ := sum.Site(2)
	if s2.Image != 800 || s2.Versions != 1 || s2.Volumes != 20 {
		t.Errorf("statsup-trade: %+v", s2)
	}
	if s3, ok := sum.Site(3); !ok || s3.Image != 0 || s3.Versions != 0 {
		t.Errorf("sin desplegar: %+v", s3)
	}
	if sum.Sites[0].ID != 1 {
		t.Error("orden: el que más ocupa primero")
	}
	if empty := Summarize(Snapshot{Err: "sin docker"}, nil); empty.Ready || empty.Err == "" {
		t.Error("sin medición")
	}
}
