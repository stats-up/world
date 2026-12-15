// Auditoría: el botón "Imprimir o PDF" abre el diálogo de impresión con el resumen desplegado
// (desde ahí se guarda como PDF).
(function () {
  "use strict";
  document.addEventListener("click", (e) => {
    if (!e.target.closest("[data-print]")) return;
    document.querySelectorAll(".audit-summary").forEach((d) => (d.open = true));
    window.print();
  });
})();
