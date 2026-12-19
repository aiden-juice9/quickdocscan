// Window functions for the borderless app window.
//
// In its own window the program provides winAction and reports its state
// through __winState. In a browser winAction is missing, and this file
// does nothing.
//
// Contract with the markup:
//   [data-drag]           area that moves the window when dragged
//   [data-nodrag]         exception inside such an area
//   [data-win="min|max|close"]  window buttons
//   [data-pick-folder="<id>"]   button that opens the folder dialog and
//                               fills the input field with this id
// Classes on <html>: in-window, maximized, win-inactive
(() => {
  if (typeof window.winAction !== "function") return;
  const root = document.documentElement;
  root.classList.add("in-window");

  // Narrow strip along the top edge for resizing. On the left, right and
  // bottom the invisible window border of Windows does that.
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

  // Windows folder dialog: a button with data-pick-folder="<id>" fills
  // the input field with this id and fires "change" on it.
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
