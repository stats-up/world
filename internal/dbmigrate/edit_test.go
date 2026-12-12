package dbmigrate

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func usersTable() *TableDetail {
	return &TableDetail{
		TableSummary: TableSummary{Name: "users", Type: "BASE TABLE"},
		DB:           "tienda",
		Columns: []Column{
			{Name: "id", Type: "int", DataType: "int", Key: "PRI", Extra: "auto_increment"},
			{Name: "email", Type: "varchar(120)", DataType: "varchar"},
			{Name: "nota", Type: "text", DataType: "text", Nullable: true},
			{Name: "foto", Type: "blob", DataType: "blob", Nullable: true},
			{Name: "total", Type: "int", DataType: "int", Extra: "STORED GENERATED"},
		},
		Indexes: []Index{{Name: "PRIMARY", Unique: true, Columns: "id"}},
	}
}

func TestParseSimpleSelect(t *testing.T) {
	ok := []struct{ sql, db, table, alias string }{
		{"SELECT * FROM users", "", "users", ""},
		{"select id, email from users where id < 50;", "", "users", ""},
		{"SELECT u.id, u.email FROM `tienda`.`users` u WHERE u.nota = 'a JOIN b' ORDER BY id LIMIT 5", "tienda", "users", "u"},
		{"-- comentario\nSELECT * FROM users AS x LIMIT 10", "", "users", "x"},
		{"SELECT * FROM tienda . users FOR UPDATE", "tienda", "users", ""},
	}
	for _, c := range ok {
		q, reason := parseSimpleSelect(c.sql)
		if q == nil {
			t.Errorf("%q: debió ser simple (%s)", c.sql, reason)
			continue
		}
		if q.DB != c.db || q.Table != c.table || q.Alias != c.alias {
			t.Errorf("%q: %+v", c.sql, q)
		}
	}
	for _, sql := range []string{
		"SELECT * FROM users u JOIN orders o ON o.user_id = u.id",
		"SELECT * FROM users, orders",
		"SELECT DISTINCT email FROM users",
		"SELECT email, COUNT(*) FROM users GROUP BY email",
		"SELECT * FROM users WHERE id IN (SELECT user_id FROM orders)",
		"SELECT * FROM users UNION SELECT * FROM admins",
		"SELECT * INTO OUTFILE '/tmp/x' FROM users",
		"SHOW TABLES",
		"SELECT 1",
	} {
		if q, _ := parseSimpleSelect(sql); q != nil {
			t.Errorf("%q no debió ser editable: %+v", sql, q)
		}
	}
}

func TestResultEdit(t *testing.T) {
	tbl := usersTable()
	edit := func(sql string, cols ...string) *EditInfo {
		q, reason := parseSimpleSelect(sql)
		if q == nil {
			t.Fatalf("%q: %s", sql, reason)
		}
		return resultEdit(tbl, q, cols)
	}

	// SELECT *: se editan email y nota; no la clave, el binario ni la columna generada.
	e := edit("SELECT * FROM users", "id", "email", "nota", "foto", "total")
	if !e.Editable() || e.Cols[0] != nil || e.Cols[1] == nil || e.Cols[2] == nil || !e.Cols[2].Null || e.Cols[3] != nil || e.Cols[4] != nil {
		t.Fatalf("select *: %+v", e)
	}
	if k := e.RowKey([]Cell{{Text: "42"}, {Text: "a@b.cl"}}); k != `["42"]` {
		t.Errorf("clave: %s", k)
	}
	if k := e.RowKey([]Cell{{Null: true}}); k != "" {
		t.Errorf("clave NULL: %s", k)
	}
	if !strings.Contains(e.JSON(), `"table":"users"`) {
		t.Error(e.JSON())
	}

	// Alias, columnas con alias de tabla y expresiones.
	e = edit("SELECT u.email, UPPER(nota) AS nota, u.id FROM users u", "email", "nota", "id")
	if !e.Editable() || e.Cols[0] == nil || e.Cols[1] != nil || e.keyIdx[0] != 2 {
		t.Errorf("alias: %+v", e)
	}
	// Un alias que se hace pasar por otra columna no se edita.
	e = edit("SELECT id, nota email FROM users", "id", "email")
	if e.Editable() {
		t.Errorf("alias engañoso: %+v", e.Cols[1])
	}
	// Sin la clave en el resultado.
	if e := edit("SELECT email FROM users", "email"); e.Editable() || !strings.Contains(e.Reason, "clave") {
		t.Errorf("sin clave: %+v", e)
	}
	// Vistas y bases del sistema.
	view := usersTable()
	view.Type = "VIEW"
	q, _ := parseSimpleSelect("SELECT * FROM v")
	if e := resultEdit(view, q, []string{"id", "email", "nota", "foto", "total"}); e.Editable() || !strings.Contains(e.Reason, "vista") {
		t.Errorf("vista: %+v", e)
	}
	sys := usersTable()
	sys.DB = "mysql"
	if e := resultEdit(sys, q, []string{"id", "email", "nota", "foto", "total"}); e.Editable() {
		t.Errorf("sistema: %+v", e)
	}
	// Tabla sin clave.
	nokey := usersTable()
	nokey.Indexes = nil
	if e := TableEditInfo(nokey); e.Editable() {
		t.Errorf("sin clave: %+v", e)
	}
}

// Prueba contra un MySQL real: WORLD_TEST_MYSQL=host:puerto:usuario:contraseña
func TestUpdateCellMySQL(t *testing.T) {
	spec := os.Getenv("WORLD_TEST_MYSQL")
	if spec == "" {
		t.Skip("sin WORLD_TEST_MYSQL")
	}
	p := strings.SplitN(spec, ":", 4)
	port, _ := strconv.Atoi(p[1])
	c := Conn{Host: p[0], Port: port, User: p[2], Password: p[3]}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	db, err := open(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"DROP DATABASE IF EXISTS `t-edita`",
		"CREATE DATABASE `t-edita` CHARACTER SET utf8mb4",
		"CREATE TABLE `t-edita`.`gente` (id INT PRIMARY KEY, nombre VARCHAR(20) NOT NULL, nota TEXT, precio DECIMAL(8,2), UNIQUE KEY (nombre))",
		"INSERT INTO `t-edita`.`gente` VALUES (1, 'jose', NULL, 10.50), (2, 'Ana', REPEAT('x', 500), 3)",
		"CREATE VIEW `t-edita`.`v` AS SELECT id, nombre FROM `t-edita`.`gente`",
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(q, err)
		}
	}
	defer db.ExecContext(context.Background(), "DROP DATABASE IF EXISTS `t-edita`")
	s := func(v string) *string { return &v }
	ref := func(col, key string) CellRef { return CellRef{DB: "t-edita", Table: "gente", Column: col, Key: key} }

	// Cambio normal, distinguiendo mayúsculas en el valor anterior.
	if _, err := UpdateCell(ctx, c, ref("nombre", `["1"]`), s("JOSE"), s("José")); !errors.Is(err, ErrCellChanged) {
		t.Errorf("valor anterior con otras mayúsculas: %v", err)
	}
	got, err := UpdateCell(ctx, c, ref("nombre", `["1"]`), s("jose"), s("José"))
	if err != nil || got == nil || *got != "José" {
		t.Fatalf("cambio: %v %v", got, err)
	}
	// NULL → texto y texto → NULL.
	if got, err := UpdateCell(ctx, c, ref("nota", `["1"]`), nil, s("hola")); err != nil || *got != "hola" {
		t.Errorf("desde NULL: %v %v", got, err)
	}
	if got, err := UpdateCell(ctx, c, ref("nota", `["1"]`), s("hola"), nil); err != nil || got != nil {
		t.Errorf("a NULL: %v %v", got, err)
	}
	// Decimal: se compara como texto y se devuelve como quedó guardado.
	if got, err := UpdateCell(ctx, c, ref("precio", `["1"]`), s("10.50"), s("7")); err != nil || *got != "7.00" {
		t.Errorf("decimal: %v %v", got, err)
	}
	// Alguien lo cambió mientras tanto.
	if _, err := UpdateCell(ctx, c, ref("precio", `["1"]`), s("10.50"), s("8")); !errors.Is(err, ErrCellChanged) {
		t.Errorf("cambiado: %v", err)
	}
	// Registro que no existe, NOT NULL, valor repetido en columna única.
	if _, err := UpdateCell(ctx, c, ref("nota", `["99"]`), nil, s("x")); !errors.Is(err, ErrCellChanged) {
		t.Errorf("no existe: %v", err)
	}
	if _, err := UpdateCell(ctx, c, ref("nombre", `["2"]`), s("Ana"), nil); err == nil || !strings.Contains(err.Error(), "NULL") {
		t.Errorf("not null: %v", err)
	}
	if _, err := UpdateCell(ctx, c, ref("nombre", `["2"]`), s("Ana"), s("José")); err == nil || !strings.Contains(err.Error(), "única") {
		t.Errorf("único: %v", err)
	}
	// La clave, columnas inexistentes y vistas no se editan.
	if _, err := UpdateCell(ctx, c, ref("id", `["1"]`), s("1"), s("5")); err == nil {
		t.Error("editó la clave")
	}
	if _, err := UpdateCell(ctx, c, ref("nada", `["1"]`), nil, s("5")); err == nil {
		t.Error("columna inexistente")
	}
	if _, err := UpdateCell(ctx, c, CellRef{DB: "t-edita", Table: "v", Column: "nombre", Key: `["1"]`}, s("José"), s("x")); err == nil || !strings.Contains(err.Error(), "vista") {
		t.Errorf("vista: %v", err)
	}
	// Valor completo de un texto largo.
	if v, err := CellValue(ctx, c, ref("nota", `["2"]`)); err != nil || v == nil || len(*v) != 500 {
		t.Errorf("valor completo: %v", err)
	}
	// Resultado de la pestaña SQL.
	e := ResultEditInfo(ctx, c, "t-edita", "SELECT * FROM gente WHERE id > 0", []string{"id", "nombre", "nota", "precio"}, false)
	if !e.Editable() || e.Cols[1] == nil || e.RowKey([]Cell{{Text: "2"}}) != `["2"]` {
		t.Errorf("resultado: %+v", e)
	}
	if e := ResultEditInfo(ctx, c, "t-edita", "SELECT id, nombre FROM v", []string{"id", "nombre"}, false); e.Editable() {
		t.Errorf("vista editable: %+v", e)
	}
}
