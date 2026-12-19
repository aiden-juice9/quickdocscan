// Fensterfunktionen für das randlose App-Fenster.
//
// Im eigenen Fenster stellt das Programm winAction bereit und meldet
// seinen Zustand über __winState. Im Browser fehlt winAction, dann tut
// diese Datei nichts.
//
// Vertrag mit dem Markup:
//   [data-drag]           Fläche, an der man das Fenster verschiebt
//   [data-nodrag]         Ausnahme innerhalb einer solchen Fläche
//   [data-win="min|max|close"]  Fensterknöpfe
//   [data-pick-folder="<id>"]   Knopf, der den Ordnerdialog öffnet und das
//                               Eingabefeld mit dieser id füllt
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

  // Ordnerdialog von Windows: Ein Knopf mit data-pick-folder="<id>" füllt
  // das Eingabefeld mit dieser id und löst dort "change" aus.
  let pickInput = null;
  document.addEventListener("click", (e) => {
    const b = e.target.closest("[data-pick-folder]");
    if (!b) return;
    pickInput = document.getElementById(b.dataset.pickFolder);
    window.winAction("pick-folder:" + (pickInput ? pickInput.value : ""));
  });
  window.__folderPicked = (path) => {
    if (!pickInput) return;
    pickInput.value = path;
    pickInput.dispatchEvent(new Event("change", { bubbles: true }));
  };

  const mount = () => document.body.append(edge);
  if (document.body) mount(); else document.addEventListener("DOMContentLoaded", mount);
})();
