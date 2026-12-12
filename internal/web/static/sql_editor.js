// Editor SQL de Bases de datos (sin dependencias):
//   - resaltado de sintaxis (una capa <pre> bajo el textarea, que queda transparente);
//   - autocompletado de tablas, columnas, palabras clave y funciones (Ctrl+Espacio lo abre);
//   - Ctrl+Enter ejecuta (solo lo seleccionado, si hay);
//   - panel lateral con las tablas de la base;
//   - borrador guardado en el navegador;
//   - resultados: clic en una celda para ver o copiar el texto, copiar para Excel y CSV.
(function () {
  "use strict";
  const form = document.getElementById("sql-form");
  if (!form) return;
  const ta = form.querySelector("textarea[name=editor]");
  const runField = form.querySelector("input[name=sql]");
  const hl = form.querySelector(".sql-hl");
  const hlCode = hl.querySelector("code");
  const ac = form.querySelector(".sql-ac");
  const dbSelect = form.querySelector("[data-db]");
  const runBtn = form.querySelector("[data-run]");
  const runLabel = runBtn.querySelector("span");
  const wrap = form.querySelector(".sql-editor");

  const KEYWORDS = ("SELECT FROM WHERE AND OR NOT NULL IS IN LIKE BETWEEN EXISTS AS ON JOIN LEFT RIGHT INNER OUTER CROSS " +
    "NATURAL USING GROUP BY ORDER ASC DESC HAVING LIMIT OFFSET DISTINCT UNION ALL INSERT INTO VALUES VALUE UPDATE SET " +
    "DELETE REPLACE CREATE TABLE VIEW INDEX UNIQUE PRIMARY KEY FOREIGN REFERENCES CONSTRAINT DEFAULT AUTO_INCREMENT ALTER " +
    "ADD COLUMN MODIFY CHANGE RENAME TO DROP TRUNCATE DATABASE SCHEMA IF SHOW TABLES DATABASES COLUMNS DESCRIBE EXPLAIN " +
    "USE CASE WHEN THEN ELSE END TRUE FALSE BEGIN COMMIT ROLLBACK START TRANSACTION PROCEDURE FUNCTION TRIGGER " +
    "DELIMITER CALL RETURNS RETURN DECLARE GRANT REVOKE PRIVILEGES WITH RECURSIVE OVER PARTITION WINDOW INTERVAL " +
    "DUPLICATE IGNORE CASCADE RESTRICT ENGINE CHARSET COLLATE UNSIGNED ZEROFILL CHARACTER BINARY REGEXP RLIKE DIV MOD XOR " +
    "INT INTEGER TINYINT SMALLINT MEDIUMINT BIGINT DECIMAL NUMERIC FLOAT DOUBLE BIT BOOL BOOLEAN CHAR VARCHAR TEXT " +
    "TINYTEXT MEDIUMTEXT LONGTEXT BLOB LONGBLOB JSON DATE DATETIME TIMESTAMP TIME YEAR ENUM").split(" ");
  const FUNCTIONS = ("COUNT SUM AVG MIN MAX CONCAT CONCAT_WS GROUP_CONCAT COALESCE IFNULL NULLIF IF LENGTH CHAR_LENGTH " +
    "LOWER UPPER TRIM LTRIM RTRIM SUBSTRING SUBSTRING_INDEX LEFT RIGHT REPLACE LOCATE INSTR LPAD RPAD FORMAT ROUND " +
    "FLOOR CEIL ABS NOW CURDATE CURTIME DATE_FORMAT DATE_ADD DATE_SUB DATEDIFF TIMESTAMPDIFF STR_TO_DATE UNIX_TIMESTAMP " +
    "FROM_UNIXTIME YEAR MONTH DAY HOUR MINUTE LAST_INSERT_ID JSON_EXTRACT JSON_UNQUOTE JSON_OBJECT JSON_ARRAY CAST " +
    "CONVERT MD5 SHA2 UUID ROW_NUMBER RANK DENSE_RANK").split(" ");
  const KW = new Set(KEYWORDS);
  const FN = new Set(FUNCTIONS);
  // Después de estas palabras va un nombre de tabla.
  const TABLE_CTX = /\b(from|join|update|into|table|describe|truncate)\s+((`[^`]*`|[\w$]+)(\s+(as\s+)?[\w$]+)?\s*,\s*)*$/i;
  const NOT_ALIAS = new Set(["WHERE", "ON", "JOIN", "LEFT", "RIGHT", "INNER", "OUTER", "CROSS", "SET", "GROUP", "ORDER",
    "LIMIT", "HAVING", "USING", "NATURAL", "VALUES", "VALUE", "UNION", "STRAIGHT_JOIN", "SELECT", "PARTITION", "WINDOW"]);

  // --- Esquema de la base (para sugerencias y panel) ---
  let schema = []; // [{name, view, columns:[{name,type,key}]}]
  let byName = new Map();
  let schemaReq = 0;

  function loadSchema() {
    const db = dbSelect.value;
    const req = ++schemaReq;
    schema = [];
    byName = new Map();
    side.render(db ? "Cargando tablas…" : "Elige una base para ver sus tablas.");
    if (!db) return;
    fetch(form.dataset.schema + "?db=" + encodeURIComponent(db), { headers: { Accept: "application/json" } })
      .then((r) => r.json().then((j) => ({ ok: r.ok, j })))
      .then(({ ok, j }) => {
        if (req !== schemaReq) return;
        if (!ok) return side.render(j.message || "No se pudieron leer las tablas.");
        schema = j.tables || [];
        schema.forEach((t) => byName.set(t.name.toLowerCase(), t));
        side.render(schema.length ? "" : "La base no tiene tablas.", j.limited);
      })
      .catch(() => req === schemaReq && side.render("No se pudieron leer las tablas."));
  }

  // --- Resaltado ---
  const TOKEN = /(--[^\n]*|#[^\n]*|\/\*[\s\S]*?(?:\*\/|$))|('(?:[^'\\]|\\[\s\S]|'')*'?|"(?:[^"\\]|\\[\s\S]|"")*"?)|(`[^`]*`?)|(\b\d+(?:\.\d+)?\b)|([A-Za-z_][\w$]*)/g;
  const esc = (s) => s.replace(/[&<>]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;" })[c]);
  const HL_MAX = 200000; // más que esto (scripts subidos) se muestra sin colores

  function highlight() {
    const text = ta.value;
    if (text.length > HL_MAX) {
      wrap.classList.add("plain");
      return;
    }
    wrap.classList.remove("plain");
    let out = "", last = 0, m;
    TOKEN.lastIndex = 0;
    while ((m = TOKEN.exec(text))) {
      out += esc(text.slice(last, m.index));
      const t = m[0];
      let cls = "";
      if (m[1]) cls = "c";
      else if (m[2]) cls = "s";
      else if (m[3]) cls = "q";
      else if (m[4]) cls = "n";
      else {
        const up = t.toUpperCase();
        if (FN.has(up) && text.charAt(TOKEN.lastIndex) === "(") cls = "f";
        else if (KW.has(up)) cls = "k";
      }
      out += cls ? '<span class="t-' + cls + '">' + esc(t) + "</span>" : esc(t);
      last = TOKEN.lastIndex;
    }
    // El salto final hace que la capa tenga el mismo alto que el textarea con una línea vacía al final.
    hlCode.innerHTML = out + esc(text.slice(last)) + "\n ";
    syncScroll();
  }
  function syncScroll() {
    hl.scrollTop = ta.scrollTop;
    hl.scrollLeft = ta.scrollLeft;
  }
  // El textarea puede tener barra de scroll; la capa necesita el mismo ancho de texto.
  function syncSize() {
    const bar = ta.offsetWidth - ta.clientWidth - 2;
    hl.style.paddingRight = "calc(.85rem + " + Math.max(0, bar) + "px)";
  }

  // --- Autocompletado ---
  let items = [], active = 0, open = false, range = null;

  // Texto de la sentencia actual hasta el cursor (desde el último ; ).
  function context() {
    const pos = ta.selectionStart;
    const before = ta.value.slice(0, pos);
    const start = before.lastIndexOf(";") + 1;
    let end = ta.value.indexOf(";", pos);
    if (end < 0) end = ta.value.length;
    const stmt = ta.value.slice(start, end);
    const word = /[\w$`.]*$/.exec(before)[0];
    const dot = word.lastIndexOf(".");
    const qualifier = dot >= 0 ? word.slice(0, dot).replace(/`/g, "") : "";
    const prefix = (dot >= 0 ? word.slice(dot + 1) : word).replace(/`/g, "");
    const lead = before.slice(start, pos - word.length);
    return { pos, stmt, word, prefix, qualifier, from: pos - (word.length - (dot >= 0 ? dot + 1 : 0)), tables: TABLE_CTX.test(lead) };
  }

  // Tablas que usa la sentencia y sus alias: "FROM users u JOIN orders AS o".
  function referenced(stmt) {
    const refs = new Map();
    const re = /\b(?:from|join|update|into)\s+((?:`[^`]+`|[\w$]+)(?:\s+(?:as\s+)?[\w$]+)?(?:\s*,\s*(?:`[^`]+`|[\w$]+)(?:\s+(?:as\s+)?[\w$]+)?)*)/gi;
    let m;
    while ((m = re.exec(stmt))) {
      m[1].split(",").forEach((part) => {
        const p = part.trim().split(/\s+/).filter((x) => x.toLowerCase() !== "as");
        const name = (p[0] || "").replace(/`/g, "");
        const t = byName.get(name.toLowerCase()) || byName.get(name.split(".").pop().toLowerCase());
        if (!t) return;
        refs.set(t.name.toLowerCase(), t);
        if (p[1] && !NOT_ALIAS.has(p[1].toUpperCase())) refs.set(p[1].toLowerCase(), t);
      });
    }
    return refs;
  }

  const ident = (s) => (/^[A-Za-z_][\w$]*$/.test(s) && !KW.has(s.toUpperCase()) ? s : "`" + s.replace(/`/g, "``") + "`");

  function suggestions(cx, forced) {
    const p = cx.prefix.toLowerCase();
    const out = [];
    const add = (label, kind, detail, insert) => out.push({ label, kind, detail, insert: insert || label });
    const tableItems = () => schema.forEach((t) => add(t.name, t.view ? "vista" : "tabla", t.columns.length + " col.", ident(t.name)));
    const columnItems = (t, withTable) => t.columns.forEach((c) =>
      add(c.name, "columna", (withTable ? t.name + " · " : "") + c.type + (c.key === "PRI" ? " · PK" : ""), ident(c.name)));
    if (cx.qualifier) {
      const t = referenced(cx.stmt).get(cx.qualifier.toLowerCase()) || byName.get(cx.qualifier.toLowerCase());
      if (!t) return [];
      columnItems(t, false);
    } else if (cx.tables) {
      tableItems();
    } else {
      if (!p && !forced) return [];
      const seen = new Set();
      referenced(cx.stmt).forEach((t) => {
        if (seen.has(t)) return;
        seen.add(t);
        columnItems(t, seen.size > 1 || referenced(cx.stmt).size > 1);
      });
      KEYWORDS.forEach((k) => add(k, "palabra clave", ""));
      FUNCTIONS.forEach((f) => add(f, "función", "", f + "("));
      tableItems();
    }
    if (!p) return out.slice(0, 80);
    const starts = out.filter((i) => i.label.toLowerCase().startsWith(p));
    const has = out.filter((i) => !i.label.toLowerCase().startsWith(p) && i.label.toLowerCase().includes(p));
    const res = starts.concat(has);
    // Si lo único que queda es lo que ya está escrito, no estorbar.
    if (res.length === 1 && res[0].label.toLowerCase() === p) return [];
    return res.slice(0, 80);
  }

  function showSuggestions(forced) {
    const cx = context();
    if (ta.selectionStart !== ta.selectionEnd) return hide();
    items = suggestions(cx, forced);
    if (!items.length) return hide();
    range = { from: cx.from, to: cx.pos };
    active = 0;
    ac.innerHTML = "";
    items.forEach((it, i) => {
      const li = document.createElement("li");
      li.setAttribute("role", "option");
      li.dataset.i = i;
      const name = document.createElement("span");
      name.className = "ac-name";
      name.textContent = it.label;
      const kind = document.createElement("span");
      kind.className = "ac-kind";
      kind.textContent = it.detail ? it.kind + " · " + it.detail : it.kind;
      li.append(name, kind);
      ac.appendChild(li);
    });
    place();
    ac.hidden = false;
    open = true;
    mark();
  }
  function hide() {
    ac.hidden = true;
    open = false;
    items = [];
  }
  function mark() {
    ac.querySelectorAll("li").forEach((li, i) => li.setAttribute("aria-selected", i === active ? "true" : "false"));
    const li = ac.children[active];
    if (li) li.scrollIntoView({ block: "nearest" });
  }
  // Posición del cursor: se copia el texto hasta el cursor en un espejo con el mismo estilo.
  let mirror;
  function caretXY(pos) {
    if (!mirror) {
      mirror = document.createElement("div");
      mirror.className = "sql-mirror";
      wrap.appendChild(mirror);
    }
    mirror.style.paddingRight = hl.style.paddingRight;
    mirror.textContent = ta.value.slice(0, pos);
    const mark = document.createElement("span");
    mark.textContent = "​";
    mirror.appendChild(mark);
    return { x: mark.offsetLeft - ta.scrollLeft, y: mark.offsetTop - ta.scrollTop, h: mark.offsetHeight };
  }
  function place() {
    const c = caretXY(range.from);
    const w = Math.min(420, wrap.clientWidth);
    let x = Math.min(c.x, wrap.clientWidth - w);
    ac.style.left = Math.max(0, x) + "px";
    ac.style.top = c.y + c.h + 4 + "px";
  }
  function accept(i) {
    const it = items[i];
    if (!it || !range) return hide();
    ta.focus();
    ta.setSelectionRange(range.from, range.to);
    insertText(it.insert);
    hide();
    if (it.kind === "palabra clave") {
      // FROM, JOIN, UPDATE... → espacio y la lista de tablas.
      if (/^(FROM|JOIN|UPDATE|INTO|TABLE|DESCRIBE)$/.test(it.insert)) {
        insertText(" ");
        showSuggestions(true);
      }
    }
  }
  // insertText con execCommand conserva el deshacer (Ctrl+Z) del navegador.
  function insertText(text) {
    if (!document.execCommand || !document.execCommand("insertText", false, text)) {
      ta.setRangeText(text, ta.selectionStart, ta.selectionEnd, "end");
      ta.dispatchEvent(new Event("input"));
    }
  }

  ac.addEventListener("mousedown", (e) => {
    const li = e.target.closest("li");
    if (!li) return;
    e.preventDefault(); // que el textarea no pierda el foco
    accept(+li.dataset.i);
  });

  // --- Ejecutar ---
  function selection() {
    return ta.value.slice(ta.selectionStart, ta.selectionEnd);
  }
  function updateRunLabel() {
    runLabel.textContent = selection().trim() ? "Ejecutar selección" : "Ejecutar";
  }
  function prepare() {
    const sel = selection();
    runField.value = sel.trim() ? sel : "";
    saveDraft();
  }
  form.addEventListener("submit", prepare);

  ta.addEventListener("keydown", (e) => {
    if ((e.ctrlKey || e.metaKey) && e.key === "Enter") {
      e.preventDefault();
      hide();
      prepare();
      form.requestSubmit ? form.requestSubmit() : form.submit();
      return;
    }
    if ((e.ctrlKey || e.metaKey) && (e.key === " " || e.code === "Space")) {
      e.preventDefault();
      showSuggestions(true);
      return;
    }
    if (!open) return;
    switch (e.key) {
      case "ArrowDown":
        e.preventDefault();
        active = (active + 1) % items.length;
        mark();
        break;
      case "ArrowUp":
        e.preventDefault();
        active = (active - 1 + items.length) % items.length;
        mark();
        break;
      case "Enter":
      case "Tab":
        e.preventDefault();
        accept(active);
        break;
      case "Escape":
        e.preventDefault();
        hide();
        break;
    }
  });
  ta.addEventListener("input", (e) => {
    highlight();
    syncSize();
    scheduleDraft();
    const typed = e.inputType === "insertText" && e.data && /[\w$.` ,]/.test(e.data.slice(-1));
    if (typed || (open && e.inputType === "deleteContentBackward")) {
      const cx = context();
      if (cx.word || cx.tables) showSuggestions(false);
      else hide();
    } else if (e.inputType !== undefined) {
      hide();
    }
  });
  ta.addEventListener("scroll", () => {
    syncScroll();
    if (open) place();
  });
  ta.addEventListener("blur", () => setTimeout(hide, 120));
  ta.addEventListener("click", hide);
  document.addEventListener("selectionchange", () => {
    if (document.activeElement === ta) updateRunLabel();
  });
  new ResizeObserver(() => {
    syncSize();
    syncScroll();
  }).observe(ta);

  // --- Borrador en el navegador (por instancia) ---
  const draftKey = "world.sql." + form.dataset.inst;
  let draftTimer;
  function saveDraft() {
    try {
      localStorage.setItem(draftKey, JSON.stringify({ sql: ta.value, db: dbSelect.value }));
    } catch (_) {}
  }
  function scheduleDraft() {
    clearTimeout(draftTimer);
    draftTimer = setTimeout(saveDraft, 400);
  }
  if (form.dataset.fresh) {
    try {
      const d = JSON.parse(localStorage.getItem(draftKey) || "null");
      if (d && d.sql && !ta.value) ta.value = d.sql;
      if (d && d.db && !new URLSearchParams(location.search).get("db") &&
          Array.from(dbSelect.options).some((o) => o.value === d.db)) dbSelect.value = d.db;
    } catch (_) {}
  }

  // --- Panel lateral de tablas ---
  const side = (function () {
    const tree = form.querySelector("[data-tree]");
    const msg = form.querySelector("[data-side-msg]");
    const count = form.querySelector("[data-side-count]");
    const filter = form.querySelector(".sql-side-filter");
    function render(message, limited) {
      tree.innerHTML = "";
      msg.textContent = message || "";
      msg.hidden = !message;
      filter.hidden = !schema.length;
      count.textContent = schema.length ? schema.length + (limited ? "+" : "") : "";
      schema.forEach((t) => {
        const li = document.createElement("li");
        li.dataset.name = t.name.toLowerCase();
        li.dataset.cols = t.columns.map((c) => c.name.toLowerCase()).join(" ");
        const head = document.createElement("div");
        head.className = "sql-tree-row";
        const toggle = document.createElement("button");
        toggle.type = "button";
        toggle.className = "sql-tree-toggle";
        toggle.setAttribute("aria-expanded", "false");
        toggle.title = "Ver columnas";
        toggle.textContent = t.name;
        if (t.view) {
          const v = document.createElement("span");
          v.className = "muted small";
          v.textContent = " vista";
          toggle.appendChild(v);
        }
        const ins = document.createElement("button");
        ins.type = "button";
        ins.className = "ghost small";
        ins.textContent = "+";
        ins.title = "Insertar el nombre en el editor";
        ins.addEventListener("click", () => insertAtCursor(ident(t.name)));
        const sel = document.createElement("button");
        sel.type = "button";
        sel.className = "ghost small";
        sel.textContent = "SELECT";
        sel.title = "Agregar SELECT * FROM " + t.name + " LIMIT 100 al final (queda seleccionado: Ctrl+Enter lo ejecuta)";
        sel.addEventListener("click", () => appendQuery("SELECT * FROM " + ident(t.name) + " LIMIT 100;"));
        head.append(toggle, ins, sel);
        const cols = document.createElement("ul");
        cols.className = "sql-cols";
        cols.hidden = true;
        toggle.addEventListener("click", () => {
          if (!cols.childElementCount) {
            t.columns.forEach((c) => {
              const cl = document.createElement("li");
              const b = document.createElement("button");
              b.type = "button";
              b.title = "Insertar " + c.name;
              const n = document.createElement("span");
              n.textContent = c.name;
              if (c.key === "PRI") n.className = "pk";
              const ty = document.createElement("span");
              ty.className = "muted";
              ty.textContent = c.type;
              b.append(n, ty);
              b.addEventListener("click", () => insertAtCursor(ident(c.name)));
              cl.appendChild(b);
              cols.appendChild(cl);
            });
          }
          cols.hidden = !cols.hidden;
          toggle.setAttribute("aria-expanded", String(!cols.hidden));
        });
        li.append(head, cols);
        tree.appendChild(li);
      });
      applyFilter();
    }
    function applyFilter() {
      const q = filter.value.trim().toLowerCase();
      tree.querySelectorAll(":scope > li").forEach((li) => {
        li.hidden = !!q && !li.dataset.name.includes(q) && !li.dataset.cols.includes(q);
      });
    }
    filter.addEventListener("input", applyFilter);
    filter.addEventListener("keydown", (e) => e.key === "Enter" && e.preventDefault());
    return { render };
  })();

  function insertAtCursor(text) {
    ta.focus();
    insertText(text);
  }
  function appendQuery(q) {
    ta.focus();
    const v = ta.value;
    const sep = !v.trim() ? "" : v.endsWith("\n\n") ? "" : v.endsWith("\n") ? "\n" : "\n\n";
    ta.setSelectionRange(v.length, v.length);
    insertText(sep + q);
    ta.setSelectionRange(ta.value.length - q.length, ta.value.length);
    updateRunLabel();
  }

  dbSelect.addEventListener("change", () => {
    loadSchema();
    saveDraft();
  });

  highlight();
  syncSize();
  loadSchema();
  if (!document.getElementById("resultado") && !document.getElementById("revision")) ta.focus();

  // --- Resultados ---
  const dialog = document.getElementById("cell-dialog");
  const dText = dialog.querySelector("[data-cell-text]");
  const dTitle = dialog.querySelector("#cell-dialog-title");
  const dMeta = dialog.querySelector("[data-cell-meta]");
  const dCut = dialog.querySelector("[data-cell-cut]");
  const dJSON = dialog.querySelector("[data-cell-json]");
  const dCopy = dialog.querySelector("[data-cell-copy]");
  let cellText = "";
  const fmt = (n) => n.toLocaleString("es-CL");

  document.addEventListener("click", (e) => {
    const td = e.target.closest(".sql-grid tbody td");
    if (!td || td.hasAttribute("data-null") || td.hasAttribute("data-binary")) return;
    if (String(window.getSelection()).length) return; // estaba seleccionando texto
    const table = td.closest("table");
    const col = Array.from(td.parentNode.children).indexOf(td);
    const th = table.tHead.rows[0].cells[col];
    cellText = td.textContent;
    dTitle.textContent = th ? th.textContent : "";
    dMeta.textContent = "fila " + (td.parentNode.sectionRowIndex + 1) + " · " + fmt(cellText.length) + " caracteres";
    dText.textContent = cellText;
    dText.classList.remove("json");
    const cut = td.classList.contains("cut");
    dCut.hidden = !cut;
    if (cut) dCut.textContent = "El valor completo pesa " + fmt(+td.dataset.size) + " bytes; aquí se muestran los primeros " +
      fmt(cellText.length) + " caracteres. Para verlo entero, usa SUBSTRING en la consulta.";
    let json = null;
    if (/^\s*[\[{]/.test(cellText)) {
      try { json = JSON.stringify(JSON.parse(cellText), null, 2); } catch (_) {}
    }
    dJSON.hidden = !json;
    dJSON.textContent = "Formatear JSON";
    dJSON.onclick = () => {
      const pretty = !dText.classList.contains("json");
      dText.textContent = pretty ? json : cellText;
      dText.classList.toggle("json", pretty);
      dJSON.textContent = pretty ? "Ver original" : "Formatear JSON";
    };
    dCopy.textContent = "Copiar";
    dialog.showModal();
  });
  dCopy.addEventListener("click", () => copy(dText.textContent, dCopy));
  dialog.querySelectorAll("[data-cell-close]").forEach((b) => b.addEventListener("click", () => dialog.close()));
  dialog.addEventListener("click", (e) => {
    if (e.target === dialog) dialog.close(); // clic fuera del cuadro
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
    t.className = "sql-copy-buffer";
    (dialog.open ? dialog : document.body).appendChild(t);
    t.select();
    let ok = false;
    try { ok = document.execCommand("copy"); } catch (_) {}
    t.remove();
    return ok;
  }

  // Exportar lo que se ve (respeta búsqueda y orden).
  function tableData(table) {
    const head = Array.from(table.tHead.rows[0].cells).map((th) => th.textContent);
    const rows = Array.from(table.tBodies[0].rows).filter((tr) => !tr.hidden).map((tr) =>
      Array.from(tr.cells).map((td) => (td.hasAttribute("data-null") || td.hasAttribute("data-binary") ? null : td.textContent)));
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
    const csv = "﻿" + [head].concat(rows).map((r) => r.map(cell).join(",")).join("\r\n");
    const a = document.createElement("a");
    a.href = URL.createObjectURL(new Blob([csv], { type: "text/csv;charset=utf-8" }));
    const db = dbSelect.value ? dbSelect.value + "-" : "";
    a.download = "resultado-" + db + new Date().toISOString().slice(0, 16).replace(/[:T]/g, "") + ".csv";
    document.body.appendChild(a);
    a.click();
    setTimeout(() => {
      URL.revokeObjectURL(a.href);
      a.remove();
    }, 1000);
  });
})();
