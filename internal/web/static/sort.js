// Ordena las tablas .sortable al hacer clic en un encabezado con data-sort ("num", "text" o "auto":
// números si los dos valores lo son, si no texto). El valor de cada celda sale de data-v (o de su texto).
const isNum = (s) => /^-?\d+(\.\d+)?(e[+-]?\d+)?$/i.test(s);
document.addEventListener("click", (ev) => {
  const th = ev.target.closest("table.sortable th[data-sort]");
  if (!th) return;
  const table = th.closest("table");
  const col = Array.from(th.parentNode.children).indexOf(th);
  const mode = th.dataset.sort;
  // En las grillas de datos ("auto") el primer clic ordena de menor a mayor; en los listados, al revés.
  const asc = mode === "auto" ? th.getAttribute("aria-sort") !== "ascending" : th.getAttribute("aria-sort") === "descending";
  table.querySelectorAll("th[aria-sort]").forEach((h) => h.removeAttribute("aria-sort"));
  th.setAttribute("aria-sort", asc ? "ascending" : "descending");
  const raw = (tr) => {
    const td = tr.children[col];
    return td ? (td.dataset.v ?? td.textContent.trim()) : "";
  };
  const cmp = (x, y) => {
    if (mode === "num") return (parseFloat(x) || 0) - (parseFloat(y) || 0);
    if (mode === "auto") {
      if (x === "" || y === "") return (x === "" ? -1 : 0) + (y === "" ? 1 : 0); // NULL primero
      if (isNum(x) && isNum(y)) return parseFloat(x) - parseFloat(y);
    }
    return x.toLowerCase().localeCompare(y.toLowerCase(), "es", { numeric: mode === "auto" });
  };
  const body = table.tBodies[0];
  const rows = Array.from(body.rows);
  const vals = new Map(rows.map((r) => [r, raw(r)]));
  rows.sort((a, b) => {
    const c = cmp(vals.get(a), vals.get(b));
    return asc ? c : -c;
  });
  body.append(...rows);
});
