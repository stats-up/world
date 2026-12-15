package backup

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestEncryptRoundTrip(t *testing.T) {
	dir := t.TempDir()
	identity, recipient, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	// El .txt que se entrega se vuelve a importar tal cual (con comentarios).
	id2, rec2, err := ParseKey(KeyFile(identity, recipient, " (panel.ejemplo.cl)"))
	if err != nil || id2 != identity || rec2 != recipient {
		t.Fatalf("parse: %v %v", err, rec2)
	}
	if _, _, err := ParseKey("hola"); err == nil {
		t.Error("aceptó una llave inválida")
	}
	plain := filepath.Join(dir, "a.sql.gz")
	os.WriteFile(plain, []byte("datos del respaldo"), 0o600)
	if err := encryptFile(plain, plain+".age", recipient); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(plain + ".age")
	if string(raw[:21]) != "age-encryption.org/v1" {
		t.Errorf("no es formato age: %q", raw[:21])
	}
	other, _, _ := GenerateKey()
	out := filepath.Join(dir, "b.sql.gz")
	if err := decryptFile(plain+".age", out, []string{other}); !errors.Is(err, ErrNoKey) {
		t.Errorf("con otra llave: %v", err)
	}
	if err := decryptFile(plain+".age", out, []string{other, identity}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(out); string(got) != "datos del respaldo" {
		t.Errorf("descifrado: %q", got)
	}
	if m := fileRe.FindStringSubmatch("mi-sitio-20261214-030000.sql.gz.age"); m == nil || m[1] != "mi-sitio" || m[2] != "20261214-030000" {
		t.Errorf("nombre: %v", m)
	}
	if fileRe.MatchString(".prueba-world") {
		t.Error("tomó un archivo que no es respaldo")
	}
}
