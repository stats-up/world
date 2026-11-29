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
		cmd := exec.Command(sed, "-E", "-e", sedProgram(toUTF8))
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
