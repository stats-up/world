package web

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"

	"world/internal/dbmigrate"
)

// Ver y editar una celda (grilla de una tabla y resultados de la pestaña SQL). Responde JSON; la
// confirmación con Sweet Alert se hace en la página antes de guardar.

type cellResponse struct {
	Status  string  `json:"status"` // ok, changed, error
	Value   *string `json:"value"`  // null = NULL
	Message string  `json:"message,omitempty"`
}

func (s *Server) cellRef(r *http.Request) (dbmigrate.Conn, dbmigrate.CellRef, *dbInstanceView, bool) {
	v, c, ok := s.instance(r.PathValue("inst"))
	ref := dbmigrate.CellRef{DB: r.PathValue("db"), Table: r.PathValue("table"), Column: r.FormValue("col"), Key: r.FormValue("k")}
	return c, ref, v, ok && dbmigrate.ValidDBName(ref.DB)
}

func cellError(w http.ResponseWriter, err error) {
	status, code := "error", http.StatusUnprocessableEntity
	if errors.Is(err, dbmigrate.ErrCellChanged) {
		status, code = "changed", http.StatusConflict
	}
	writeJSON(w, code, cellResponse{Status: status, Message: err.Error()})
}

// dbCellValue entrega el valor completo de una celda (los textos largos se muestran recortados).
func (s *Server) dbCellValue(w http.ResponseWriter, r *http.Request) {
	c, ref, _, ok := s.cellRef(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	v, err := dbmigrate.CellValue(ctx, c, ref)
	if err != nil {
		cellError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cellResponse{Status: "ok", Value: v})
}

// dbCellUpdate guarda una celda si todavía tiene el valor que se estaba viendo.
func (s *Server) dbCellUpdate(w http.ResponseWriter, r *http.Request) {
	c, ref, v, ok := s.cellRef(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	var old, value *string
	if r.FormValue("old_null") != "1" {
		o := r.FormValue("old")
		old = &o
	}
	if r.FormValue("null") != "1" {
		n := r.FormValue("value")
		value = &n
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	stored, err := dbmigrate.UpdateCell(ctx, c, ref, old, value)
	result := "ok"
	if err != nil {
		result = err.Error()
	}
	// Sin los valores (pueden ser datos personales), solo dónde y cuánto.
	log.Printf("bases: %s editó %s/%s.%s columna %s del registro %s (IP %s): %s → %s; %s",
		currentUser(r).Email, v.Name, ref.DB, ref.Table, ref.Column, ref.Key, clientIP(r), valueSize(old), valueSize(value), result)
	if err != nil {
		cellError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cellResponse{Status: "ok", Value: stored})
}

func valueSize(v *string) string {
	if v == nil {
		return "NULL"
	}
	return strconv.Itoa(len(*v)) + " bytes"
}
