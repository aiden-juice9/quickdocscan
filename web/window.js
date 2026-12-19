// Fensterfunktionen für das randlose App-Fenster.
//
// Im eigenen Fenster stellt das Programm winAction und winState bereit.
// Im Browser fehlen beide, dann tut diese Datei nichts.
//
// Vertrag mit dem Markup:
//   [data-drag]           Fläche, an der man das Fenster verschiebt
//   [data-nodrag]         Ausnahme innerhalb einer solchen Fläche
//   [data-win="min|max|close"]  Fensterknöpfe
// Klassen an <html>: in-window, maximized, win-inactive
(() => {
  if (typeof window.winAction !== "function") return;
  const root = document.documentElement;
  root.classList.add("in-window");

  // Schmaler Streifen an der Oberkante zum Größenziehen. Links, rechts
  // und unten erledigt das der unsichtbare Fensterrand von Windows.
  const edge = document.createElement("div");
  edge.setAttribute("data-nodrag", "");
  edge.style.cssText =
    "position:fixed;top:0;left:0;right:150px;height:4px;cursor:ns-resize;z-index:2147483647";
  edge.addEventListener("mousedown", (e) => {
    if (e.button === 0) { e.preventDefault(); window.winAction("resize-top"); }
  });

  window.__winState = (s) => {
    root.classList.toggle("maximized", !!s.maximized);
    root.classList.toggle("win-inactive", !s.active);
    edge.style.display = s.maximized ? "none" : "";
  };
  window.winState().then(window.__winState);

  const blocked = "button, input, select, textarea, a, [data-nodrag]";
  document.addEventListener("mousedown", (e) => {
    if (e.button !== 0 || !e.target.closest("[data-drag]") || e.target.closest(blocked)) return;
    e.preventDefault();
    window.winAction("drag");
  });
  document.addEventListener("click", (e) => {
    const b = e.target.closest("[data-win]");
    if (b) window.winAction(b.dataset.win);
  });

  const mount = () => document.body.append(edge);
  if (document.body) mount(); else document.addEventListener("DOMContentLoaded", mount);
})();
