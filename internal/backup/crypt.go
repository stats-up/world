package backup

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"filippo.io/age"
)

// Cifrado de respaldos con age (https://age-encryption.org): formato estándar, así que un respaldo
// se abre también sin world:
//
//	age -d -i llave.txt sitio-20261214-030000.sql.gz.age | gunzip > sitio.sql

// GenerateKey crea una llave nueva: la privada (AGE-SECRET-KEY-1…) y su pública (age1…).
func GenerateKey() (identity, recipient string, err error) {
	id, err := age.GenerateX25519Identity()
	if err != nil {
		return "", "", err
	}
	return id.String(), id.Recipient().String(), nil
}

// ParseKey valida una llave privada pegada o subida (acepta el archivo de age-keygen, con
// comentarios) y devuelve la llave normalizada y su pública.
func ParseKey(text string) (identity, recipient string, err error) {
	ids, err := age.ParseIdentities(strings.NewReader(text))
	if err != nil || len(ids) == 0 {
		return "", "", errors.New("no es una llave de respaldos válida: debe empezar con AGE-SECRET-KEY-1")
	}
	if len(ids) > 1 {
		return "", "", errors.New("el texto trae más de una llave: importa una a la vez")
	}
	x, ok := ids[0].(*age.X25519Identity)
	if !ok {
		return "", "", errors.New("tipo de llave no soportado: usa una llave AGE-SECRET-KEY-1")
	}
	return x.String(), x.Recipient().String(), nil
}

// KeyFile: contenido del .txt que se entrega al administrador (mismo formato que age-keygen).
func KeyFile(identity, recipient, label string) string {
	return "# Llave de respaldos de world" + label + "\n" +
		"# public key: " + recipient + "\n" +
		"# Para abrir un respaldo sin world:  age -d -i este-archivo.txt respaldo.sql.gz.age | gunzip > respaldo.sql\n" +
		identity + "\n"
}

// encryptFile cifra src en dst para la llave pública recipient.
func encryptFile(src, dst, recipient string) error {
	r, err := age.ParseX25519Recipient(recipient)
	if err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	w, err := age.Encrypt(out, r)
	if err == nil {
		_, err = io.Copy(w, in)
		if cerr := w.Close(); err == nil {
			err = cerr
		}
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(dst)
	}
	return err
}

// ErrNoKey: ninguna llave del llavero abre el respaldo.
var ErrNoKey = errors.New("ninguna llave del llavero abre este respaldo: importa en Ajustes → Respaldos la llave con que se cifró")

// decryptFile descifra src en dst probando todas las llaves del llavero.
func decryptFile(src, dst string, identities []string) error {
	var ids []age.Identity
	for _, s := range identities {
		if id, err := age.ParseX25519Identity(s); err == nil {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return ErrNoKey
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	r, err := age.Decrypt(in, ids...)
	if err != nil {
		var noMatch *age.NoIdentityMatchError
		if errors.As(err, &noMatch) {
			return ErrNoKey
		}
		return fmt.Errorf("el archivo cifrado está dañado o no es un respaldo de world: %w", err)
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, r); err != nil {
		out.Close()
		os.Remove(dst)
		return fmt.Errorf("el archivo cifrado está dañado: %w", err)
	}
	return out.Close()
}
