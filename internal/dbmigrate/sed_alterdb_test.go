package dbmigrate

import (
	"os/exec"
	"strings"
	"testing"
)

// mysqldump cambia la intercalación de la base antes de un trigger creado con otra y la restaura
// después. Esas líneas nombran la base de origen y fallan si en MainDB se llama distinto.
const alterDBDump = "-- Table structure for table `staff`\n" +
	"CREATE TABLE `staff` (`id` int) ENGINE=InnoDB;\n" +
	"INSERT INTO `staff` VALUES (1);\n" +
	"ALTER DATABASE `origen` CHARACTER SET latin1 COLLATE latin1_swedish_ci ;\n" +
	"DELIMITER ;;\n" +
	"/*!50003 CREATE*/ /*!50017 DEFINER=`u`@`%`*/ /*!50003 TRIGGER `t` BEFORE INSERT ON `staff` FOR EACH ROW SET NEW.id = NEW.id */;;\n" +
	"DELIMITER ;\n" +
	"ALTER DATABASE `origen` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci ;\n"

func TestSedDropsAlterDatabase(t *testing.T) {
	sed, err := exec.LookPath("sed")
	if err != nil {
		t.Skip("sin sed")
	}
	for _, toUTF8 := range []bool{false, true} {
		cmd := exec.Command(sed, "-E", "-e", sedProgram(toUTF8, ""))
		cmd.Stdin = strings.NewReader(alterDBDump)
		cmd.Stderr = new(strings.Builder)
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		got := string(out)
		if strings.Contains(got, "ALTER DATABASE") || strings.Contains(got, "origen") {
			t.Errorf("quedó la base de origen:\n%s", got)
		}
		if !strings.Contains(got, "TRIGGER `t` BEFORE INSERT ON `staff`") || !strings.Contains(got, "INSERT INTO `staff` VALUES (1);") {
			t.Errorf("se perdió el trigger o los datos:\n%s", got)
		}
	}
}

// MariaDB guarda los triggers tal como se escribieron, a veces con el nombre de la base.
func TestSedDropsSourceDBQualifier(t *testing.T) {
	sed, err := exec.LookPath("sed")
	if err != nil {
		t.Skip("sin sed")
	}
	dump := "/*!50003 CREATE*/ /*!50017 */ /*!50003 TRIGGER `wsscc_ins`.`staff_data_registers` AFTER UPDATE ON `wsscc_ins`.`staff_data` FOR EACH ROW\n" +
		"insert into wsscc_ins.staff_data_registers (id) values (NEW.id); update otra_wsscc_ins.t set x = 1; select t.wsscc_ins from otra.t */;;\n" +
		"INSERT INTO `log` VALUES ('texto con `wsscc_ins`.`x` y wsscc_ins.y');\n"
	cmd := exec.Command(sed, "-E", "-e", sedProgram(false, "wsscc_ins"))
	cmd.Stdin = strings.NewReader(dump)
	cmd.Stderr = new(strings.Builder)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	schema, data, _ := strings.Cut(got, "INSERT INTO `log`")
	for _, want := range []string{"TRIGGER `staff_data_registers` AFTER UPDATE ON `staff_data` FOR EACH ROW",
		"insert into staff_data_registers (id)", "update otra_wsscc_ins.t", "select t.wsscc_ins from otra.t"} {
		if !strings.Contains(schema, want) {
			t.Errorf("falta %q:\n%s", want, schema)
		}
	}
	if !strings.Contains(data, "`wsscc_ins`.`x` y wsscc_ins.y") {
		t.Errorf("los datos no se tocan: %q", data)
	}
	// Sin nombre (o con uno raro) no se agrega la regla.
	if strings.Contains(sedProgram(false, "a/b"), "a/b") {
		t.Error("nombre inválido usado en sed")
	}
}
