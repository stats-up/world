// Grillas de datos (Bases → tabla y resultados de la pestaña SQL):
//   - clic en una celda: ver el texto completo, copiarlo y, si se puede, editarlo;
//   - copiar para Excel y descargar CSV (botones data-export).
//
// Una grilla editable trae data-edit (JSON: db, table, key y una entrada por columna, null = no
// editable) y data-inst; cada fila editable, data-k con la clave del registro. Si no se puede editar,
// data-edit-reason dice por qué. Guardar pide confirmación con Sweet Alert (confirm.js).
(function () {
  "use strict";
  const dialog = document.getElementById("cell-dialog");
  if (!dialog) return;
  const $ = (sel) => dialog.querySelector(sel);
  const dTitle = $("#cell-dialog-title"), dMeta = $("[data-cell-meta]"), dText = $("[data-cell-text]");
  const dNote = $("[data-cell-note]"), dJSON = $("[data-cell-json]"), dCopy = $("[data-cell-copy]"), dEdit = $("[data-cell-edit]");
  const viewBox = $("[data-cell-view]"), form = $("[data-cell-form]"), input = $("[data-cell-input]");
  const nullBox = $("[data-cell-null]"), nullLabel = $("[data-cell-null-label]"), before = $("[data-cell-before]");
  const actView = $("[data-cell-actions-view]"), actEdit = $("[data-cell-actions-edit]");
  const csrf = (document.querySelector("input[name=csrf]") || {}).value || "";
  const fmt = (n) => n.toLocaleString("es-CL");
  const short = (s, n) => (s === null ? "NULL" : s.length > n ? s.slice(0, n) + "…" : s);

  // Estado de la celda abierta.
  let cur = null; // {td, grid, edit, col, key, value (null = NULL), full (valor completo conocido)}

  function dataCells(tr) {
    return Array.from(tr.cells).filter((td) => !td.classList.contains("sel") && !td.classList.contains("num"));
  }
  function gridEdit(grid) {
    if (!grid.dataset.edit) return null;
    try { return JSON.parse(grid.dataset.edit); } catch (_) { return null; }
  }
  function cellURL(c, params) {
    const base = "/databases/x/" + encodeURIComponent(c.grid.dataset.inst) + "/" + encodeURIComponent(c.edit.db) + "/" +
      encodeURIComponent(c.edit.table) + "/cell";
    return params ? base + "?" + new URLSearchParams(params) : base;
  }
  function keyLabel(c) {
    let vals = [];
    try { vals = JSON.parse(c.key); } catch (_) {}
    const names = c.edit.key.split(", ");
    return names.map((n, i) => n + " = " + short(String(vals[i] ?? ""), 40)).join(", ");
  }
  function note(text, kind) {
    dNote.textContent = text || "";
    dNote.hidden = !text;
    dNote.className = "small cell-note" + (kind ? " " + kind : "");
  }

  function show(value) {
    dText.textContent = value === null ? "NULL" : value;
    dText.classList.toggle("is-null", value === null);
    dText.classList.remove("json");
    let json = null;
    if (value && /^\s*[\[{]/.test(value)) {
      try { json = JSON.stringify(JSON.parse(value), null, 2); } catch (_) {}
    }
    dJSON.hidden = !json;
    dJSON.textContent = "Formatear JSON";
    dJSON.onclick = () => {
      const pretty = !dText.classList.contains("json");
      dText.textContent = pretty ? json : value;
      dText.classList.toggle("json", pretty);
      dJSON.textContent = pretty ? "Ver original" : "Formatear JSON";
    };
    dMeta.textContent = (cur.key ? cur.edit.table + " · " + keyLabel(cur) : "fila " + (cur.td.parentNode.sectionRowIndex + 1)) +
      (value === null ? "" : " · " + fmt(value.length) + " caracteres");
  }

  function setMode(edit) {
    viewBox.hidden = edit;
    form.hidden = !edit;
    actView.hidden = edit;
    actEdit.hidden = !edit;
  }

  function open(td) {
    const grid = td.closest("table");
    const tr = td.parentNode;
    const idx = dataCells(tr).indexOf(td);
    const edit = gridEdit(grid);
    const th = grid.tHead.rows[0].cells[Array.from(tr.cells).indexOf(td)];
    const name = th ? th.dataset.name || th.textContent.trim() : "";
    const isNull = td.hasAttribute("data-null");
    cur = { td, grid, edit, col: edit && edit.cols[idx], key: tr.dataset.k || "", full: !td.classList.contains("cut") };
    cur.value = isNull ? null : td.textContent;
    dTitle.textContent = name;
    setMode(false);
    note("");
    show(cur.value);
    dCopy.textContent = "Copiar";

    // ¿Se puede editar? Se explica por qué no, salvo en columnas que nunca se editan (clave, binarias).
    const canEdit = !!(cur.edit && cur.col && cur.key);
    dEdit.hidden = !canEdit;
    if (!canEdit && grid.dataset.editReason) note("No se puede editar: " + grid.dataset.editReason + ".", "muted");
    else if (!canEdit && cur.edit && !cur.col) note("Esta columna no se edita aquí (es parte de la clave, binaria o generada).", "muted");
    else if (!canEdit && cur.edit && !cur.key) note("Esta fila no se puede identificar (su clave es NULL o no vino completa).", "muted");

    if (!cur.full) {
      if (cur.edit && cur.key) loadFull();
      else if (td.dataset.size) note("El valor completo pesa " + fmt(+td.dataset.size) + " bytes; aquí se ven los primeros " +
        fmt(cur.value.length) + " caracteres. Para verlo entero, usa SUBSTRING en la consulta.", "muted");
      else note("Se muestra recortado.", "muted");
    }
    dialog.showModal();
  }

  // Trae el valor completo de una celda recortada.
  function loadFull() {
    const c = cur;
    note("Cargando el valor completo…", "muted");
    dEdit.disabled = true;
    return fetch(cellURL(c, { k: c.key, col: c.col ? c.col.name : dTitle.textContent }), { headers: { Accept: "application/json" } })
      .then((r) => r.json())
      .then((j) => {
        if (c !== cur) return;
        dEdit.disabled = false;
        if (j.status !== "ok") return note(j.message || "No se pudo cargar el valor completo.", "err");
        c.value = j.value;
        c.full = true;
        note("");
        show(c.value);
      })
      .catch(() => c === cur && note("No se pudo cargar el valor completo.", "err"));
  }

  function startEdit() {
    if (!cur.full) return;
    setMode(true);
    dTitle.textContent = "Editar " + cur.col.name;
    dMeta.textContent = cur.edit.table + " · " + keyLabel(cur) + " · " + cur.col.type;
    input.value = cur.value === null ? "" : cur.value;
    nullLabel.hidden = !cur.col.null;
    nullBox.checked = cur.value === null;
    input.disabled = nullBox.checked;
    before.textContent = "Antes: " + short(cur.value, 80);
    note("");
    updateConfirm();
    input.focus();
  }
  function newValue() {
    return nullBox.checked ? null : input.value;
  }
  // El texto de la confirmación (confirm.js lo lee del formulario al enviarlo).
  function updateConfirm() {
    form.setAttribute("data-confirm", "¿Guardar el cambio en " + cur.edit.table + "?");
    form.setAttribute("data-confirm-text", "Registro " + keyLabel(cur) + ", columna " + cur.col.name + ".\n" +
      "Antes: " + short(cur.value, 200) + "\nDespués: " + short(newValue(), 200) + "\n" +
      "Se cambia solo este registro, y solo si nadie lo modificó mientras tanto.");
  }
  nullBox.addEventListener("change", () => {
    input.disabled = nullBox.checked;
    updateConfirm();
  });
  input.addEventListener("input", updateConfirm);
  input.addEventListener("keydown", (e) => {
    if ((e.ctrlKey || e.metaKey) && e.key === "Enter") {
      e.preventDefault();
      save();
    }
  });

  function save() {
    const v = newValue();
    if (v === cur.value) {
      note("No cambiaste nada.", "muted");
      return;
    }
    updateConfirm();
    form.requestSubmit ? form.requestSubmit() : form.dispatchEvent(new Event("submit", { cancelable: true }));
  }

  // Llega aquí después de confirmar (confirm.js intercepta el primer envío).
  form.addEventListener("submit", (e) => {
    if (e.defaultPrevented) return; // confirm.js lo detuvo para pedir confirmación
    e.preventDefault();
    const c = cur, v = newValue();
    const body = new URLSearchParams({ csrf, k: c.key, col: c.col.name, old: c.value ?? "", old_null: c.value === null ? "1" : "",
      value: v ?? "", null: v === null ? "1" : "" });
    note("Guardando…", "muted");
    actEdit.querySelectorAll("button").forEach((b) => (b.disabled = true));
    fetch(cellURL(c), { method: "POST", body, headers: { Accept: "application/json", "X-CSRF-Token": csrf } })
      .then((r) => r.json())
      .then((j) => {
        if (c !== cur) return;
        if (j.status === "ok") {
          c.value = j.value;
          paint(c.td, j.value);
          setMode(false);
          dTitle.textContent = c.col.name;
          show(j.value);
          const typed = v === null ? null : v;
          note(j.value !== typed ? "Guardado. La base lo guardó como «" + short(j.value, 120) + "»." : "Guardado.", "ok");
          return;
        }
        if (j.status === "changed") {
          // Alguien lo cambió: se muestra el valor actual; lo escrito se conserva para decidir.
          return fetch(cellURL(c, { k: c.key, col: c.col.name }), { headers: { Accept: "application/json" } })
            .then((r) => r.json())
            .then((cv) => {
              if (cv.status !== "ok") return note(j.message, "err");
              c.value = cv.value;
              paint(c.td, cv.value);
              before.textContent = "Antes: " + short(c.value, 80);
              updateConfirm();
              note("Mientras editabas, el valor cambió a «" + short(cv.value, 120) + "». No se guardó tu cambio; si guardas de nuevo, lo reemplazas.", "err");
            });
        }
        note(j.message || "No se pudo guardar.", "err");
      })
      .catch(() => c === cur && note("No se pudo guardar (sin conexión con el panel).", "err"))
      .finally(() => actEdit.querySelectorAll("button").forEach((b) => (b.disabled = false)));
  });

  // Pinta el valor nuevo en la grilla.
  function paint(td, value) {
    td.classList.remove("cut");
    td.removeAttribute("data-size");
    if (value === null) {
      td.setAttribute("data-null", "");
      td.setAttribute("data-v", "");
      td.innerHTML = '<span class="cell-null">NULL</span>';
    } else {
      td.removeAttribute("data-null");
      td.removeAttribute("data-v");
      td.textContent = value;
    }
    td.classList.remove("cell-saved");
    void td.offsetWidth; // reinicia la animación
    td.classList.add("cell-saved");
  }

  document.addEventListener("click", (e) => {
    const td = e.target.closest(".cell-grid tbody td");
    if (!td || td.classList.contains("sel") || td.classList.contains("num") || td.hasAttribute("data-binary")) return;
    if (e.target.closest("a, button, input, label")) return;
    if (String(window.getSelection()).length) return; // estaba seleccionando texto
    open(td);
  });
  dEdit.addEventListener("click", startEdit);
  $("[data-cell-cancel]").addEventListener("click", () => {
    setMode(false);
    dTitle.textContent = cur.col.name;
    show(cur.value);
    note("");
  });
  $("[data-cell-save]").addEventListener("click", save);
  dCopy.addEventListener("click", () => copy(dText.textContent, dCopy));
  dialog.querySelectorAll("[data-cell-close]").forEach((b) => b.addEventListener("click", () => dialog.close()));
  dialog.addEventListener("click", (e) => {
    if (e.target === dialog && form.hidden) dialog.close(); // clic fuera del cuadro (no mientras se edita)
  });
  dialog.addEventListener("cancel", (e) => {
    if (!form.hidden && input.value !== (cur.value ?? "")) e.preventDefault(); // Esc no bota lo escrito
  });

  // Copiar al portapapeles (con alternativa si el panel se abrió por http://IP:puerto).
  function copy(text, btn) {
    const done = () => {
      if (!btn) return;
      const prev = btn.textContent;
      btn.textContent = "Copiado ✓";
      setTimeout(() => (btn.textContent = prev), 1500);
    };
    if (navigator.clipboard && window.isSecureContext) {
      navigator.clipboard.writeText(text).then(done, () => fallback(text) && done());
    } else if (fallback(text)) done();
  }
  function fallback(text) {
    const t = document.createElement("textarea");
    t.value = text;
    t.setAttribute("readonly", "");
    t.className = "copy-buffer";
    (dialog.open ? dialog : document.body).appendChild(t);
    t.select();
    let ok = false;
    try { ok = document.execCommand("copy"); } catch (_) {}
    t.remove();
    return ok;
  }

  // Exportar lo que se ve (respeta búsqueda y orden).
  function tableData(table) {
    const head = Array.from(table.tHead.rows[0].cells).map((th) => th.dataset.name || th.textContent.trim());
    const rows = Array.from(table.tBodies[0].rows).filter((tr) => !tr.hidden).map((tr) =>
      dataCells(tr).map((td) => (td.hasAttribute("data-null") || td.hasAttribute("data-binary") ? null : td.textContent)));
    return { head, rows };
  }
  document.addEventListener("click", (e) => {
    const btn = e.target.closest("[data-export]");
    if (!btn) return;
    const table = document.querySelector(btn.dataset.table);
    if (!table) return;
    const { head, rows } = tableData(table);
    if (btn.dataset.export === "tsv") {
      const cell = (v) => (v === null ? "" : /[\t\n\r"]/.test(v) ? '"' + v.replace(/"/g, '""') + '"' : v);
      copy([head].concat(rows).map((r) => r.map(cell).join("\t")).join("\r\n"), btn);
      return;
    }
    const cell = (v) => (v === null ? "" : /[",\n\r]/.test(v) || /^\s|\s$/.test(v) ? '"' + v.replace(/"/g, '""') + '"' : v);
    const csv = "\ufeff" + [head].concat(rows).map((r) => r.map(cell).join(",")).join("\r\n");
    const a = document.createElement("a");
    a.href = URL.createObjectURL(new Blob([csv], { type: "text/csv;charset=utf-8" }));
    a.download = (btn.dataset.name || "resultado") + "-" + new Date().toISOString().slice(0, 16).replace(/[:T]/g, "") + ".csv";
    document.body.appendChild(a);
    a.click();
    setTimeout(() => {
      URL.revokeObjectURL(a.href);
      a.remove();
    }, 1000);
  });
})();
