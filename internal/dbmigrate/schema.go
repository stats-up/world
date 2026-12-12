package dbmigrate

import (
	"context"
	"strings"
)

// Esquema liviano de una base para el editor SQL: tablas y columnas, para autocompletar y para el
// panel lateral.

// SchemaColumn es una columna para el editor.
type SchemaColumn struct {
	Name string `json:"name"`
	Type string `json:"type"`          // ej: varchar(255)
	Key  string `json:"key,omitempty"` // PRI, UNI, MUL
}

// SchemaTable es una tabla o vista con sus columnas.
type SchemaTable struct {
	Name    string         `json:"name"`
	View    bool           `json:"view,omitempty"`
	Columns []SchemaColumn `json:"columns"`
}

// SchemaMaxTables: más que esto no sirve para autocompletar y la página se pondría lenta.
const SchemaMaxTables = 2000

// Schema devuelve las tablas de la base con sus columnas, en orden (ErrNotFound si no existe).
func Schema(ctx context.Context, c Conn, db string) ([]SchemaTable, error) {
	conn, done, err := session(ctx, c)
	if err != nil {
		return nil, err
	}
	defer done()
	var n int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM information_schema.schemata WHERE schema_name = ?`, db).Scan(&n); err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, ErrNotFound
	}
	rows, err := conn.QueryContext(ctx, `SELECT table_name, table_type FROM information_schema.tables
		WHERE table_schema = ? ORDER BY table_name LIMIT ?`, db, SchemaMaxTables)
	if err != nil {
		return nil, err
	}
	var out []SchemaTable
	idx := map[string]int{}
	for rows.Next() {
		var t SchemaTable
		var typ string
		if err := rows.Scan(&t.Name, &typ); err != nil {
			rows.Close()
			return nil, err
		}
		t.View = strings.Contains(typ, "VIEW")
		t.Columns = []SchemaColumn{}
		idx[t.Name] = len(out)
		out = append(out, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = conn.QueryContext(ctx, `SELECT table_name, column_name, column_type, column_key FROM information_schema.columns
		WHERE table_schema = ? ORDER BY table_name, ordinal_position`, db)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var table string
		var col SchemaColumn
		if err := rows.Scan(&table, &col.Name, &col.Type, &col.Key); err != nil {
			return nil, err
		}
		if i, ok := idx[table]; ok {
			out[i].Columns = append(out[i].Columns, col)
		}
	}
	return out, rows.Err()
}
