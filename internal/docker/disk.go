package docker

import (
	"context"
	"net/url"
	"strconv"
)

// --- Espacio en disco ---

type DiskImage struct {
	ID         string   `json:"Id"`
	RepoTags   []string `json:"RepoTags"`
	Size       int64    `json:"Size"`
	SharedSize int64    `json:"SharedSize"` // -1 si Docker no lo calculó
	Containers int64    `json:"Containers"` // contenedores que la usan (-1 si no se calculó)
	Created    int64    `json:"Created"`
}

// Dangling: imagen sin nombre (quedó reemplazada por un build más nuevo).
func (i DiskImage) Dangling() bool {
	for _, t := range i.RepoTags {
		if t != "<none>:<none>" {
			return false
		}
	}
	return true
}

type DiskContainer struct {
	ID     string   `json:"Id"`
	Names  []string `json:"Names"`
	Image  string   `json:"Image"`
	SizeRw int64    `json:"SizeRw"` // lo que el contenedor escribió fuera de sus volúmenes
}

type DiskVolume struct {
	Name      string `json:"Name"`
	UsageData *struct {
		Size     int64 `json:"Size"`
		RefCount int64 `json:"RefCount"`
	} `json:"UsageData"`
}

func (v DiskVolume) Size() int64 {
	if v.UsageData == nil || v.UsageData.Size < 0 {
		return 0
	}
	return v.UsageData.Size
}

// InUse: algún contenedor (corriendo o detenido) lo monta.
func (v DiskVolume) InUse() bool { return v.UsageData != nil && v.UsageData.RefCount > 0 }

type DiskBuildCache struct {
	ID     string `json:"ID"`
	Size   int64  `json:"Size"`
	InUse  bool   `json:"InUse"`
	Shared bool   `json:"Shared"`
}

// DiskUsage es lo que Docker ocupa en disco (como `docker system df -v`). Puede tardar varios segundos.
type DiskUsage struct {
	LayersSize int64            `json:"LayersSize"`
	Images     []DiskImage      `json:"Images"`
	Containers []DiskContainer  `json:"Containers"`
	Volumes    []DiskVolume     `json:"Volumes"`
	BuildCache []DiskBuildCache `json:"BuildCache"`
}

func (c *Client) DiskUsage(ctx context.Context) (*DiskUsage, error) {
	var out DiskUsage
	return &out, c.call(ctx, "GET", "/system/df", nil, nil, &out)
}

type pruneReport struct {
	SpaceReclaimed int64 `json:"SpaceReclaimed"`
}

// BuildCachePrune borra la caché de build más antigua hasta que ocupe a lo más maxUsed bytes.
// Devuelve los bytes liberados.
func (c *Client) BuildCachePrune(ctx context.Context, maxUsed int64) (int64, error) {
	n := strconv.FormatInt(maxUsed, 10)
	// max-used-space desde la API 1.48; keep-storage para Docker más antiguo.
	q := url.Values{"max-used-space": {n}, "keep-storage": {n}}
	var out pruneReport
	err := c.call(ctx, "POST", "/build/prune", q, nil, &out)
	return out.SpaceReclaimed, err
}

// ImagesPruneDangling borra las imágenes sin nombre que ningún contenedor usa.
func (c *Client) ImagesPruneDangling(ctx context.Context) (int64, error) {
	var out pruneReport
	err := c.call(ctx, "POST", "/images/prune", filters(map[string][]string{"dangling": {"true"}}), nil, &out)
	return out.SpaceReclaimed, err
}
