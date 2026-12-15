package backup

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"world/internal/bucket"
	"world/internal/store"
)

// Buscar en un bucket los respaldos que este world no conoce (por ejemplo, los de un world anterior
// en otro servidor) y agregarlos a la lista del sitio para poder restaurarlos.

// fileRe: nombre que world da a los respaldos: <sitio>-AAAAMMDD-HHMMSS.sql.gz[.age]
var fileRe = regexp.MustCompile(`^(.+)-(\d{8}-\d{6})\.sql\.gz(\.age)?$`)

// BucketFolders: carpetas de respaldos en el bucket (una por nombre de sitio).
func (m *Manager) BucketFolders(ctx context.Context, bucketID int64) ([]string, error) {
	c, err := m.Creds(bucketID)
	if err != nil {
		return nil, err
	}
	var out []string
	token := ""
	for i := 0; i < 20; i++ {
		_, dirs, next, err := bucket.ListDir(ctx, m.http, c, bucketPrefix+"/", "/", token, 1000)
		if err != nil {
			return nil, err
		}
		for _, d := range dirs {
			name := strings.TrimSuffix(strings.TrimPrefix(d, bucketPrefix+"/"), "/")
			if name != "" {
				out = append(out, name)
			}
		}
		if next == "" {
			break
		}
		token = next
	}
	return out, nil
}

// ScanBucket agrega a la lista del sitio los respaldos de la carpeta folder del bucket que todavía
// no estaban. Devuelve cuántos encontró y cuántos agregó.
func (m *Manager) ScanBucket(ctx context.Context, site *store.Site, bucketID int64, folder string) (found, added int, err error) {
	if folder == "" || strings.ContainsAny(folder, "/\\") || folder == "." || folder == ".." {
		return 0, 0, errors.New("carpeta inválida")
	}
	c, err := m.Creds(bucketID)
	if err != nil {
		return 0, 0, err
	}
	// La base de destino es la que usa el sitio hoy (los nombres de archivo no la incluyen).
	dbName := ""
	if t, err := m.Target(site); err == nil {
		dbName = t.Database
	}
	prefix := bucketPrefix + "/" + folder + "/"
	token := ""
	for i := 0; i < 100; i++ {
		objs, _, next, err := bucket.ListDir(ctx, m.http, c, prefix, "/", token, 1000)
		if err != nil {
			return found, added, err
		}
		for _, o := range objs {
			name := strings.TrimPrefix(o.Key, prefix)
			mm := fileRe.FindStringSubmatch(name)
			if mm == nil {
				continue
			}
			found++
			at, err := time.ParseInLocation("20060102-150405", mm[2], m.Loc)
			if err != nil {
				continue
			}
			ok, err := m.st.ImportBackup(&store.Backup{SiteID: site.ID, SiteName: site.Name, DBName: dbName, File: name,
				Bytes: o.Size, BucketID: bucketID, BucketKey: o.Key, StartedAt: at})
			if err != nil {
				return found, added, err
			}
			if ok {
				added++
			}
		}
		if next == "" {
			break
		}
		token = next
	}
	return found, added, nil
}
