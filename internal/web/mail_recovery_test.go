package web

import "testing"

func TestParseRecovery(t *testing.T) {
	aliases := []string{"info", "ventas"}
	ok := map[string]string{
		"":                        "",
		"  Persona@Gmail.com ":    "persona@gmail.com",
		"otro@miempresa.cl":       "otro@miempresa.cl", // otro buzón del mismo dominio sirve
		"juan.perez+x@outlook.cl": "juan.perez+x@outlook.cl",
	}
	for in, want := range ok {
		got, err := parseRecovery(in, "juan@miempresa.cl", "miempresa.cl", aliases)
		if err != nil || got != want {
			t.Errorf("%q: %q %v, quería %q", in, got, err, want)
		}
	}
	for _, in := range []string{"juan@miempresa.cl", "JUAN@miempresa.cl", "info@miempresa.cl", "no es correo",
		"Juan <juan@gmail.com>", "juan@localhost", "a@b@c.cl"} {
		if got, err := parseRecovery(in, "juan@miempresa.cl", "miempresa.cl", aliases); err == nil {
			t.Errorf("%q debió rechazarse (dio %q)", in, got)
		}
	}
}
