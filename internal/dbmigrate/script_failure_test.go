package dbmigrate

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Si MainDB rechaza una sentencia, el log debe mostrarla (mysql solo informa el número de línea).
func TestScriptShowsRejectedStatement(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("sin bash")
	}
	dir := filepath.ToSlash(t.TempDir())
	bin := dir + "/bin"
	os.MkdirAll(bin, 0o755)
	dump := "-- Table structure for table `a`\nCREATE TABLE `a` (`x` int);\nINSERT INTO `a` VALUES (1);\n" +
		"/*!50003 CREATE*/ /*!50003 TRIGGER `t` BEFORE INSERT ON `a` FOR EACH ROW INSERT INTO origen.log VALUES (1) */;;\n" +
		"INSERT INTO `a` VALUES (2);\n"
	os.WriteFile(dir+"/dump.sql", []byte(dump), 0o644)
	os.WriteFile(bin+"/mysqldump", []byte("#!/bin/bash\ncat "+dir+"/dump.sql\n"), 0o755)
	// Lee la entrada como lo haría MySQL y falla en la línea 4.
	os.WriteFile(bin+"/mysql", []byte("#!/bin/bash\ncat >/dev/null\necho \"ERROR 1049 (42000) at line 4: Unknown database 'origen'\" >&2\nexit 1\n"), 0o755)
	// Primero /tmp/: en Linux la carpeta temporal del test también está bajo /tmp/.
	s := strings.ReplaceAll(script, "/tmp/", dir+"/")
	s = strings.ReplaceAll(s, "/logs/", dir+"/")
	os.WriteFile(dir+"/s.sh", []byte(s), 0o600)
	cmd := exec.Command(bash, dir+"/s.sh")
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "MIG_ID=9",
		"SED_PROGRAM="+sedProgram(false, ""), "SRC_DB=origen", "DST_DB=destino")
	if err := cmd.Run(); err == nil {
		t.Fatal("el script debió fallar")
	}
	b, _ := os.ReadFile(dir + "/db-9.log")
	log := string(b)
	for _, want := range []string{"Sentencia rechazada (línea 4", "4: /*!50003 CREATE*/", "INSERT INTO origen.log", "2: CREATE TABLE `a`"} {
		if !strings.Contains(log, want) {
			t.Errorf("falta %q en el log:\n%s", want, log)
		}
	}
	if strings.Contains(log, "VALUES (1);") || strings.Contains(log, "Copia terminada") {
		t.Errorf("no debe mostrar datos ni dar la copia por terminada:\n%s", log)
	}
	if msg := ExitMessage(1, log); !strings.Contains(msg, "1049") {
		t.Errorf("el error sigue detectándose: %q", msg)
	}
}
