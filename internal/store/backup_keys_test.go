package store

import (
	"path/filepath"
	"testing"
)

func TestBackupKeys(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "w.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if k, _ := s.ActiveBackupKey(); k != nil {
		t.Fatal("no debería haber llave activa")
	}
	id1, err := s.AddBackupKey("age1aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa1", []byte("x"), KeyGenerated, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddBackupKey("age1aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa1", []byte("x"), KeyImported, false); err != ErrKeyExists {
		t.Errorf("repetida: %v", err)
	}
	id2, _ := s.AddBackupKey("age1bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb2", []byte("y"), KeyImported, true)
	if k, _ := s.ActiveBackupKey(); k == nil || k.ID != id2 {
		t.Fatalf("activa: %+v", k)
	}
	if err := s.SetActiveBackupKey(id1); err != nil {
		t.Fatal(err)
	}
	if k, _ := s.ActiveBackupKey(); k.ID != id1 || k.Short() != "…aaaaaaa1" {
		t.Fatalf("activa: %+v", k)
	}
	// Un respaldo cifrado con la llave 2 impide quitarla; la activa tampoco se quita.
	site := &Site{Name: "tienda"}
	sid, err := s.CreateSite(site)
	if err != nil {
		t.Fatal(err)
	}
	bid, _ := s.CreateBackup(&Backup{SiteID: sid, SiteName: "tienda", DBName: "db", Source: "manual"})
	s.FinishBackup(&Backup{ID: bid, Status: BackupOK, File: "tienda-20261214-030000.sql.gz.age", KeyRecipient: "age1bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb2"})
	if err := s.DeleteBackupKey(id2); err == nil {
		t.Error("quitó una llave en uso")
	}
	if err := s.DeleteBackupKey(id1); err == nil {
		t.Error("quitó la llave activa")
	}
	b, _ := s.Backup(bid)
	if !b.Encrypted() || b.KeyShort() != "…bbbbbbb2" {
		t.Errorf("respaldo: %+v", b)
	}
	keys, _ := s.BackupKeys()
	if len(keys) != 2 || keys[1].Backups != 1 {
		t.Errorf("llavero: %+v %+v", keys[0], keys[1])
	}
	s.SetActiveBackupKey(0)
	if k, _ := s.ActiveBackupKey(); k != nil {
		t.Error("sigue activa")
	}
	if err := s.DeleteBackupKey(id1); err != nil {
		t.Errorf("quitar llave libre: %v", err)
	}

	// Respaldos encontrados en el bucket: no se duplican.
	imp := &Backup{SiteID: sid, SiteName: "tienda", DBName: "db", File: "viejo-20250101-030000.sql.gz.age", BucketID: 1, BucketKey: "world-backups/viejo/viejo-20250101-030000.sql.gz.age", Bytes: 10}
	if ok, err := s.ImportBackup(imp); !ok || err != nil {
		t.Fatalf("importar: %v %v", ok, err)
	}
	if ok, _ := s.ImportBackup(imp); ok {
		t.Error("lo agregó dos veces")
	}
	list, _ := s.Backups(sid, 10)
	if len(list) != 2 || list[1].Source != BackupFromBucket || !list[1].OK() {
		t.Errorf("lista: %+v", list)
	}
}
