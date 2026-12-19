package deploy

import (
	"os/exec"
	"strings"
	"testing"

	"world/internal/store"
)

func TestCronScript(t *testing.T) {
	cmd := `echo "dir=$PHP_INI_SCAN_DIR"; exit 3`
	if got := cronScript(&store.Site{Kind: store.KindDockerfile, CronCommand: cmd}); got != cmd {
		t.Errorf("un sitio que no es PHP no debe cambiar: %q", got)
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sin sh")
	}
	// La carpeta se cambia por una temporal; la segunda es imposible de crear (cuelga de un archivo).
	base := strings.ReplaceAll(t.TempDir(), `\`, "/")
	script := cronScript(&store.Site{Kind: store.KindPHP, CronCommand: cmd})
	run := func(dir, scan string) string {
		c := exec.Command(sh, "-c", strings.Replace(script, "/tmp/world-opcache", dir, 1))
		if scan != "" {
			c.Env = append(c.Environ(), "PHP_INI_SCAN_DIR="+scan)
		}
		out, err := c.CombinedOutput()
		if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 3 {
			t.Errorf("debe conservar el código de salida del comando: %v", err)
		}
		return strings.TrimSpace(string(out))
	}
	dir := "'" + base + "/oc'"
	for range 2 { // la segunda vez el archivo ya existe
		if got, want := run(dir, ""), "dir=:"+base+"/oc/conf.d"; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	if got, want := run(dir, "/propio"), "dir=/propio:"+base+"/oc/conf.d"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := run("'"+base+"/oc/conf.d/world.ini/x'", ""); got != "dir=" {
		t.Errorf("sin carpeta escribible debe correr sin la caché: %q", got)
	}
	ini, err := exec.Command(sh, "-c", "cat "+dir+"/conf.d/world.ini").Output()
	if err != nil || !strings.Contains(string(ini), "opcache.file_cache="+base+"/oc/files\n") {
		t.Errorf("world.ini = %q (%v)", ini, err)
	}
}
