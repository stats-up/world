package dbmigrate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/go-sql-driver/mysql"
)

// Edición de celdas, desde la grilla de una tabla o desde un resultado de la pestaña SQL.
//
// Una celda se identifica por la clave de su registro (la misma que usa DeleteRows). El cambio se
// aplica solo si la celda todavía tiene el valor que se estaba viendo: si otro la modificó, no se
// pisa su cambio.

// MaxCellEdit: textos más largos que esto no se editan desde el panel.
const MaxCellEdit = 1 << 20

// ErrCellChanged: el registro ya no existe o la celda cambió desde que se cargó.
var ErrCellChanged = errors.New("el registro cambió o ya no existe desde que lo cargaste: recarga para ver su valor actual. No se guardó nada")

// EditCol es una columna editable de una grilla.
type EditCol struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Null bool   `json:"null"` // acepta NULL
}

// EditInfo dice qué se puede editar en una grilla.
type EditInfo struct {
	DB     string     `json:"db"`
	Table  string     `json:"table"`
	Key    string     `json:"key"`  // columnas de la clave, para mostrar (ej: id)
	Cols   []*EditCol `json:"cols"` // una por columna de la grilla; nil = no editable
	keyIdx []int      // posición en la grilla de cada columna de la clave
	Reason string     `json:"-"` // por qué no se puede editar (vacío si se puede)
}

// Editable: hay al menos una columna que se puede editar.
func (e *EditInfo) Editable() bool {
	if e == nil || e.Reason != "" {
		return false
	}
	for _, c := range e.Cols {
		if c != nil {
			return true
		}
	}
	return false
}

// JSON para el atributo data-edit de la grilla.
func (e *EditInfo) JSON() string {
	b, _ := json.Marshal(e)
	return string(b)
}

// editCols: columnas editables de la tabla (no la clave, binarias ni generadas).
func editCols(t *TableDetail) map[string]*EditCol {
	out := map[string]*EditCol{}
	if t.View() || systemDB(t.DB) {
		return out
	}
	key := map[string]bool{}
	for _, k := range t.Key() {
		key[k.Name] = true
	}
	for i := range t.Columns {
		c := &t.Columns[i]
		if key[c.Name] || c.Binary() || strings.Contains(strings.ToUpper(c.Extra), "GENERATED") {
			continue
		}
		out[c.Name] = &EditCol{Name: c.Name, Type: c.Type, Null: c.Nullable}
	}
	return out
}

// TableEditInfo: edición en la grilla de una tabla (columnas en el orden de la tabla).
func TableEditInfo(t *TableDetail) *EditInfo {
	e := &EditInfo{DB: t.DB, Table: t.Name, Key: t.KeyNames()}
	switch {
	case t.View():
		e.Reason = "es una vista: edita los datos en su tabla"
	case systemDB(t.DB):
		e.Reason = "las bases del sistema son de solo lectura"
	case len(t.Key()) == 0:
		e.Reason = "la tabla no tiene clave primaria ni un índice único para identificar cada registro"
	}
	cols := editCols(t)
	e.Cols = make([]*EditCol, len(t.Columns))
	for i, c := range t.Columns {
		e.Cols[i] = cols[c.Name]
	}
	return e
}

// --- Resultados de la pestaña SQL ---

var (
	sqlStringOrComment = regexp.MustCompile("(?s)'(?:[^'\\\\]|\\\\.|'')*'|\"(?:[^\"\\\\]|\\\\.|\"\")*\"|`(?:[^`]|``)*`|--[^\\n]*|#[^\\n]*|/\\*.*?\\*/")
	ident              = "(?:`(?:[^`]|``)+`|[A-Za-z0-9_$]+)"
	simpleSelectRe     = regexp.MustCompile(`(?is)^\s*SELECT\s+(.+?)\s+FROM\s+(` + ident + `(?:\s*\.\s*` + ident + `)?)(?:\s+(?:AS\s+)?(` + ident + `))?\s*(?:$|WHERE\b|ORDER\s+BY\b|LIMIT\b|FOR\s+UPDATE\b|LOCK\s+IN\b)`)
	notSimpleRe        = regexp.MustCompile(`(?i)\b(JOIN|UNION|GROUP\s+BY|HAVING|DISTINCT|DISTINCTROW|INTO|WINDOW|OVER|STRAIGHT_JOIN)\b|\(\s*SELECT\b`)
	plainColRe         = regexp.MustCompile(`^(?:(` + ident + `)\s*\.\s*)?(` + ident + `|\*)$`)
)

// maskSQL deja los textos entre comillas vacíos y quita los comentarios, para revisar la forma de
// la sentencia sin que su contenido confunda (ej: WHERE nota = 'a JOIN b').
func maskSQL(s string) string {
	return sqlStringOrComment.ReplaceAllStringFunc(s, func(m string) string {
		switch m[0] {
		case '\'':
			return "''"
		case '"':
			return `""`
		case '`':
			return m
		}
		return " "
	})
}

func unquote(id string) string {
	id = strings.TrimSpace(id)
	if strings.HasPrefix(id, "`") && strings.HasSuffix(id, "`") && len(id) >= 2 {
		return strings.ReplaceAll(id[1:len(id)-1], "``", "`")
	}
	return id
}

// splitTop separa por comas fuera de paréntesis.
func splitTop(s string) []string {
	var out []string
	depth, start := 0, 0
	inQuote := false
	for i, r := range s {
		switch {
		case r == '`':
			inQuote = !inQuote
		case inQuote:
		case r == '(':
			depth++
		case r == ')':
			depth--
		case r == ',' && depth == 0:
			out = append(out, strings.TrimSpace(s[start:i]))
			start = i + 1
		}
	}
	return append(out, strings.TrimSpace(s[start:]))
}

// simpleSelect revisa que la sentencia sea un SELECT de una sola tabla y devuelve sus partes.
type simpleSelect struct {
	DB, Table, Alias string
	Items            []string // lista de columnas
}

func parseSimpleSelect(stmt string) (*simpleSelect, string) {
	masked := strings.TrimRight(strings.TrimSpace(maskSQL(stmt)), "; \t\r\n")
	if notSimpleRe.MatchString(masked) {
		return nil, "el resultado no sale de una sola tabla (JOIN, UNION, GROUP BY, DISTINCT o subconsultas)"
	}
	m := simpleSelectRe.FindStringSubmatch(masked)
	if m == nil {
		return nil, "solo se editan resultados de un SELECT simple de una tabla"
	}
	q := &simpleSelect{Alias: unquote(m[3]), Items: splitTop(m[1])}
	parts := dotRe.Split(m[2], -1)
	if len(parts) == 2 {
		q.DB, q.Table = unquote(parts[0]), unquote(parts[1])
	} else {
		q.Table = unquote(parts[0])
	}
	return q, ""
}

var dotRe = regexp.MustCompile(`\s*\.\s*`)

// mapColumns relaciona cada columna del resultado con una columna de la tabla ("" = expresión o alias).
func (q *simpleSelect) mapColumns(t *TableDetail) []string {
	var mapped []string
	for _, item := range q.Items {
		p := plainColRe.FindStringSubmatch(item)
		if p == nil {
			mapped = append(mapped, "") // expresión, alias o función
			continue
		}
		if qual := unquote(p[1]); qual != "" && !strings.EqualFold(qual, q.Table) && !strings.EqualFold(qual, q.Alias) {
			mapped = append(mapped, "")
			continue
		}
		if p[2] == "*" {
			for _, col := range t.Columns {
				mapped = append(mapped, col.Name)
			}
			continue
		}
		if col := columnFold(t, unquote(p[2])); col != nil {
			mapped = append(mapped, col.Name)
		} else {
			mapped = append(mapped, "")
		}
	}
	return mapped
}

// resultEdit arma la información de edición de un resultado ya relacionado con su tabla.
func resultEdit(t *TableDetail, q *simpleSelect, columns []string) *EditInfo {
	info := TableEditInfo(t)
	e := &EditInfo{DB: t.DB, Table: t.Name, Key: info.Key}
	if info.Reason != "" {
		e.Reason = info.Reason
		return e
	}
	mapped := q.mapColumns(t)
	if len(mapped) != len(columns) {
		e.Reason = "no se pudo relacionar el resultado con las columnas de la tabla"
		return e
	}
	cols := editCols(t)
	e.Cols = make([]*EditCol, len(columns))
	pos := map[string]int{}
	for i, name := range mapped {
		if name == "" || !strings.EqualFold(name, columns[i]) {
			continue
		}
		if _, dup := pos[name]; dup {
			continue // la misma columna dos veces: se edita en la primera
		}
		pos[name] = i
		e.Cols[i] = cols[name]
	}
	for _, k := range t.Key() {
		i, ok := pos[k.Name]
		if !ok {
			e.Reason = "el resultado no incluye la clave de la tabla (" + e.Key + ")"
			e.Cols = nil
			return e
		}
		e.keyIdx = append(e.keyIdx, i)
	}
	return e
}

// ResultEditInfo dice si las filas de un resultado de la pestaña SQL se pueden editar: tiene que ser
// un SELECT de una sola tabla (sin JOIN, GROUP BY, DISTINCT, UNION ni subconsultas), con columnas
// simples y que incluya la clave. defaultDB es la base elegida; usesUSE, si el script cambia de base.
func ResultEditInfo(ctx context.Context, c Conn, defaultDB, stmt string, columns []string, usesUSE bool) *EditInfo {
	q, reason := parseSimpleSelect(stmt)
	if q == nil {
		return &EditInfo{Reason: reason}
	}
	if q.DB == "" {
		if usesUSE {
			return &EditInfo{Table: q.Table, Reason: "el script cambia de base con USE: escribe la tabla como base.tabla para editar"}
		}
		q.DB = defaultDB
	}
	if q.DB == "" {
		return &EditInfo{Table: q.Table, Reason: "no hay base elegida: elige una base o escribe la tabla como base.tabla"}
	}
	conn, done, err := session(ctx, c)
	if err != nil {
		return &EditInfo{Reason: err.Error()}
	}
	defer done()
	t, err := tableDetail(ctx, conn, q.DB, q.Table)
	if err != nil {
		return &EditInfo{DB: q.DB, Table: q.Table, Reason: "no se pudo leer la tabla " + q.Table + ": " + err.Error()}
	}
	t.DB = q.DB
	return resultEdit(t, q, columns)
}

func columnFold(t *TableDetail, name string) *Column {
	for i := range t.Columns {
		if strings.EqualFold(t.Columns[i].Name, name) {
			return &t.Columns[i]
		}
	}
	return nil
}

// RowKey arma la clave del registro (como Row.Key) con las celdas de una fila del resultado; vacío si
// no se puede (clave NULL, binaria o recortada).
func (e *EditInfo) RowKey(row []Cell) string {
	if !e.Editable() || len(e.keyIdx) == 0 {
		return ""
	}
	vals := make([]string, len(e.keyIdx))
	for i, idx := range e.keyIdx {
		if idx >= len(row) {
			return ""
		}
		c := row[idx]
		if c.Null || c.Binary || c.Cut {
			return ""
		}
		vals[i] = c.Text
	}
	b, _ := json.Marshal(vals)
	return string(b)
}

// --- Leer y guardar una celda ---

// CellRef identifica una celda.
type CellRef struct {
	DB, Table, Column string
	Key               string // JSON con los valores de la clave (Row.Key)
}

// writeConn abre una conexión que puede escribir, con tiempos cortos.
func writeConn(ctx context.Context, c Conn) (*sql.Conn, func(), error) {
	c.Database = ""
	pool, err := open(ctx, c)
	if err != nil {
		return nil, nil, err
	}
	conn, err := pool.Conn(ctx)
	if err != nil {
		pool.Close()
		return nil, nil, err
	}
	conn.ExecContext(ctx, fmt.Sprintf(`SET SESSION max_execution_time = %d`, queryTimeMS))
	conn.ExecContext(ctx, fmt.Sprintf(`SET SESSION max_statement_time = %d`, queryTimeMS/1000))
	conn.ExecContext(ctx, `SET SESSION innodb_lock_wait_timeout = 10`)
	return conn, func() { conn.Close(); pool.Close() }, nil
}

// cellTarget valida la celda contra la estructura de la tabla y arma el WHERE de su registro. Para
// escribir, la columna tiene que ser editable; para leer basta con que exista.
func cellTarget(ctx context.Context, conn *sql.Conn, ref CellRef, write bool) (*TableDetail, *Column, string, []any, error) {
	t, err := tableDetail(ctx, conn, ref.DB, ref.Table)
	if err != nil {
		return nil, nil, "", nil, err
	}
	info := TableEditInfo(t)
	if info.Reason != "" {
		return nil, nil, "", nil, errors.New(info.Reason)
	}
	col := t.Column(ref.Column)
	if col == nil {
		return nil, nil, "", nil, fmt.Errorf("la tabla no tiene la columna %s", ref.Column)
	}
	if write && editCols(t)[col.Name] == nil {
		return nil, nil, "", nil, fmt.Errorf("la columna %s no se edita desde aquí (es parte de la clave, binaria o generada)", col.Name)
	}
	key := t.Key()
	var vals []string
	if err := json.Unmarshal([]byte(ref.Key), &vals); err != nil || len(vals) != len(key) {
		return nil, nil, "", nil, errors.New("registro inválido: recarga la página e intenta de nuevo")
	}
	where := make([]string, len(key))
	args := make([]any, len(key))
	for i, k := range key {
		if k.Binary() {
			where[i] = quoteIdent(k.Name) + " = UNHEX(?)"
		} else {
			where[i] = quoteIdent(k.Name) + " = ?"
		}
		args[i] = vals[i]
	}
	return t, col, strings.Join(where, " AND "), args, nil
}

// CellValue trae el valor completo de una celda (los textos largos se muestran recortados).
func CellValue(ctx context.Context, c Conn, ref CellRef) (*string, error) {
	conn, done, err := session(ctx, c)
	if err != nil {
		return nil, err
	}
	defer done()
	t, col, where, args, err := cellTarget(ctx, conn, ref, false)
	if err != nil {
		return nil, err
	}
	if col.Binary() {
		return nil, errors.New("es un valor binario: no se muestra como texto")
	}
	var size sql.NullInt64
	var v sql.NullString
	err = conn.QueryRowContext(ctx, "SELECT OCTET_LENGTH("+quoteIdent(col.Name)+"), LEFT("+quoteIdent(col.Name)+fmt.Sprintf(", %d) FROM ", MaxCellEdit+1)+
		quoteIdent(t.DB)+"."+quoteIdent(t.Name)+" WHERE "+where+" LIMIT 1", args...).Scan(&size, &v)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrCellChanged
	}
	if err != nil {
		return nil, err
	}
	if !v.Valid {
		return nil, nil
	}
	if size.Int64 > MaxCellEdit {
		return nil, fmt.Errorf("el valor pesa %d bytes: es demasiado grande para verlo o editarlo aquí", size.Int64)
	}
	s := v.String
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "�")
	}
	return &s, nil
}

// UpdateCell cambia una celda si todavía tiene el valor old (nil = NULL). Devuelve el valor guardado
// tal como quedó en la base (puede diferir de lo escrito: números, fechas, recortes del tipo).
func UpdateCell(ctx context.Context, c Conn, ref CellRef, old, value *string) (*string, error) {
	if value != nil && len(*value) > MaxCellEdit {
		return nil, fmt.Errorf("el valor nuevo es demasiado grande (máximo %d bytes)", MaxCellEdit)
	}
	conn, done, err := writeConn(ctx, c)
	if err != nil {
		return nil, err
	}
	defer done()
	t, col, where, args, err := cellTarget(ctx, conn, ref, true)
	if err != nil {
		return nil, err
	}
	target := quoteIdent(t.DB) + "." + quoteIdent(t.Name)
	id := quoteIdent(col.Name)
	// El valor anterior se compara como texto, igual que se mostró (así no fallan decimales ni fechas),
	// y distinguiendo mayúsculas y tildes: un cambio de "jose" a "José" también cuenta.
	check := where + " AND CONVERT(" + id + " USING utf8mb4) COLLATE utf8mb4_bin <=> ?"
	checkArgs := append(append([]any{}, args...), nullable(old))

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+target+" WHERE "+check+" FOR UPDATE", checkArgs...).Scan(&n); err != nil {
		return nil, editError(err)
	}
	switch {
	case n == 0:
		return nil, ErrCellChanged
	case n > 1:
		return nil, errors.New("la clave coincide con más de un registro: no se guardó nada")
	}
	res, err := tx.ExecContext(ctx, "UPDATE "+target+" SET "+id+" = ? WHERE "+check+" LIMIT 1",
		append([]any{nullable(value)}, checkArgs...)...)
	if err != nil {
		return nil, editError(err)
	}
	if affected, _ := res.RowsAffected(); affected > 1 {
		return nil, errors.New("el cambio afectaba a más de un registro: no se guardó nada")
	}
	var stored sql.NullString
	if err := tx.QueryRowContext(ctx, "SELECT CONVERT("+id+" USING utf8mb4) FROM "+target+" WHERE "+where+" LIMIT 1", args...).Scan(&stored); err != nil {
		return nil, editError(err)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if !stored.Valid {
		return nil, nil
	}
	return &stored.String, nil
}

func nullable(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

// editError explica los errores más comunes al guardar.
func editError(err error) error {
	var me *mysql.MySQLError
	if !errors.As(err, &me) {
		return err
	}
	switch me.Number {
	case 1205:
		return errors.New("el registro está siendo modificado por otra conexión; intenta de nuevo en un momento. No se guardó nada")
	case 1142, 1044:
		return fmt.Errorf("el usuario de la conexión no tiene permiso para modificar esta tabla (%s)", me.Message)
	case 1048:
		return errors.New("la columna no acepta NULL")
	case 1062:
		return fmt.Errorf("ese valor ya existe en otro registro y la columna es única (%s)", me.Message)
	case 1366, 1292, 1265, 1264, 1406:
		return fmt.Errorf("el valor no es válido para el tipo de la columna (%s)", me.Message)
	case 1451, 1452:
		return fmt.Errorf("el valor rompe una clave foránea (%s)", me.Message)
	}
	return err
}
