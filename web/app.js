"use strict";

const $ = (id) => document.getElementById(id);
let state = null;
let lastNotice = 0;
let firstLoad = true;

async function post(url, body) {
  const res = await fetch(url, {
    method: "POST",
    headers: { "Content-Type": "application/json", "X-Quickdocscan": "1" },
    body: JSON.stringify(body || {}),
  });
  if (!res.ok) {
    let text = "Das hat nicht geklappt.";
    try { text = (await res.json()).error || text; } catch (e) { /* kein JSON */ }
    toast(text, "error");
    return false;
  }
  return true;
}

// Einblenden und Ausblenden von Schublade, Vollansicht und Meldung.
// Beim Ausblenden läuft erst die Animation der Klasse "closing" (style.css),
// danach verschwindet das Element. Die Dauer passt zu den Keyframes dort.
const calm = window.matchMedia("(prefers-reduced-motion: reduce)");
const hideTimers = new WeakMap();
function show(node) {
  clearTimeout(hideTimers.get(node));
  node.classList.remove("closing");
  node.hidden = false;
}
function hide(node) {
  if (node.hidden || node.classList.contains("closing")) return;
  if (calm.matches) { node.hidden = true; return; }
  node.classList.add("closing");
  hideTimers.set(node, setTimeout(() => {
    node.hidden = true;
    node.classList.remove("closing");
  }, 160));
}

let toastTimer = 0;
function toast(text, level) {
  const el = $("toast");
  el.hidden = true; // Animation neu starten, falls schon eine Meldung steht
  el.textContent = text;
  el.className = "toast" + (level === "error" ? " error" : "");
  void el.offsetWidth;
  show(el);
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => hide(el), level === "error" ? 9000 : 4500);
}

function el(tag, cls, text) {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text !== undefined) e.textContent = text;
  return e;
}

// Symbol aus dem Sprite in index.html.
const SVG = "http://www.w3.org/2000/svg";
function icon(name) {
  const svg = document.createElementNS(SVG, "svg");
  svg.setAttribute("class", "ic");
  svg.setAttribute("aria-hidden", "true");
  const use = document.createElementNS(SVG, "use");
  use.setAttribute("href", "#i-" + name);
  svg.append(use);
  return svg;
}

// Knopf mit Symbol und Beschriftung. Die Beschriftung steht in .lbl.
function button(cls, symbol, text) {
  const b = el("button", cls);
  b.type = "button";
  b.append(icon(symbol), el("span", "lbl", text));
  return b;
}

function kb(bytes) {
  if (bytes >= 1024 * 1024) return (bytes / 1024 / 1024).toFixed(1).replace(".", ",") + " MB";
  return Math.max(1, Math.round(bytes / 1024)) + " kB";
}

// ---------- Kopfzeile ----------

function renderDevice() {
  const d = state.device;
  const labels = {
    disconnected: "Nicht verbunden",
    idle: "Bereit",
    scanning: "Scannt …",
  };
  $("status").className = "status " + d.state;
  $("status-name").textContent = d.model || "Scanner";
  $("status-text").textContent = labels[d.state] || d.state;
  $("btn-start").disabled = d.state !== "idle";
  $("btn-stop").disabled = d.state !== "scanning";

  $("sim").hidden = !d.simulated;
  if (d.simulated) {
    $("sim-sheets").textContent = d.simSheets === 0 ? "Einzug leer" : d.simSheets + " Blatt im Einzug";
  }
}

// ---------- Dokumente ----------

// Angaben unter dem Namen als schlichte Textzeile: [Text, Art].
// Die Art färbt den Text und setzt bei Zuständen einen Punkt davor (style.css, .fact).
function metaParts(doc) {
  const kept = doc.pages.filter((p) => !p.removed).length;
  const dropped = doc.pages.length - kept;
  const pages = kept === 1 ? "1 Seite" : kept + " Seiten";
  switch (doc.state) {
    case "scanning": return [["Scannt … " + doc.pages.length + " Seiten bisher", "live"]];
    case "processing": return [["Erkenne Text und schreibe PDF …", "live"]];
    case "saved": {
      const parts = [[pages, ""]];
      if (dropped > 0) parts.push([dropped + " aussortiert", "warn"]);
      parts.push([kb(doc.bytes), ""], ["gespeichert", "ok"]);
      return parts;
    }
    case "empty": return [["Keine Seite übrig, kein PDF", "warn"]];
    case "error": return [[doc.error || "Fehler", "error"]];
  }
  return [];
}

function openLightbox(doc, page) {
  const img = $("lightbox-img");
  img.src = `/api/docs/${doc.id}/pages/${page.id}/image`;
  img.style.transform = `rotate(${page.rotate}deg)`;
  img.classList.toggle("side", page.rotate % 180 !== 0);
  show($("lightbox"));
}

// order zählt die Seiten, die in diesem Durchlauf neu dazukommen (gestaffelter Einflug).
function renderPage(doc, page, node, order) {
  const sig = JSON.stringify([page, doc.state]);
  if (node && node.dataset.sig === sig) return node;

  const fresh = el("div", "page" + (page.removed ? " removed" : ""));
  fresh.dataset.id = page.id;
  fresh.dataset.sig = sig;
  if (!node && order >= 0) {
    fresh.classList.add("enter");
    fresh.style.setProperty("--i", Math.min(order, 8));
    fresh.addEventListener("animationend", () => fresh.classList.remove("enter"), { once: true });
  }

  const busy = doc.state === "scanning" || doc.state === "processing";
  const cut = el("button", "cut");
  cut.title = "Hier trennen: Ab dieser Seite beginnt ein neues Dokument";
  cut.disabled = busy;
  cut.onclick = () => post(`/api/docs/${doc.id}/pages/${page.id}/split`);
  fresh.append(cut);

  const sheet = el("div", "sheet");
  const thumb = el("div", "thumb");
  thumb.dataset.why = page.blank ? "leer, aussortiert" : "aussortiert";
  if (page.ready) {
    const img = el("img");
    img.alt = "Seite " + page.id.slice(1).replace(/^0+/, "");
    img.loading = "lazy";
    img.onload = img.onerror = () => img.classList.add("in");
    img.src = `/api/docs/${doc.id}/pages/${page.id}/thumb?v=${page.version}`;
    thumb.append(img);
  } else {
    thumb.append(el("div", "wait", "wird gelesen …"));
  }
  thumb.onclick = (ev) => {
    if (ev.target.closest(".tools")) return;
    openLightbox(doc, page);
  };

  if (!busy) {
    const tools = el("div", "tools");
    const left = el("button");
    left.append(icon("rotl"));
    left.title = "Nach links drehen";
    left.setAttribute("aria-label", left.title);
    left.onclick = () => post(`/api/docs/${doc.id}/pages/${page.id}/rotate`, { counterclockwise: true });
    const right = el("button");
    right.append(icon("rotr"));
    right.title = "Nach rechts drehen";
    right.setAttribute("aria-label", right.title);
    right.onclick = () => post(`/api/docs/${doc.id}/pages/${page.id}/rotate`, {});
    const toggle = el("button", "", page.removed ? "zurückholen" : "aussortieren");
    toggle.onclick = () => post(`/api/docs/${doc.id}/pages/${page.id}/remove`, { removed: !page.removed });
    tools.append(left, right, toggle);
    thumb.append(tools);
  }
  sheet.append(thumb);

  const cap = el("div", "caption");
  cap.append(el("span", "", "Blatt " + page.sheet + (page.back ? " · Rückseite" : "")));
  if (page.blank) cap.append(el("span", "tag", "leer"));
  sheet.append(cap);
  fresh.append(sheet);

  if (node) node.replaceWith(fresh);
  return fresh;
}

// Aufbau eines Dokuments:
//   article.doc.<zustand>
//     .doc-head > .doc-title (input.doc-name, .doc-meta), .doc-actions (Knöpfe)
//     .doc-progress
//     .pages
function renderDoc(doc, node, order) {
  if (!node) {
    node = el("article", "doc");
    node.dataset.id = doc.id;
    node.dataset.new = "1";
    node.style.setProperty("--i", Math.min(order, 6));
    node.addEventListener("animationend", (ev) => {
      if (ev.target === node) delete node.dataset.new;
    });

    const head = el("div", "doc-head");
    const name = el("input", "doc-name");
    name.type = "text";
    name.spellcheck = false;
    name.setAttribute("aria-label", "Name des Dokuments");
    name.addEventListener("keydown", (ev) => {
      if (ev.key === "Enter") name.blur();
      if (ev.key === "Escape") { name.value = name.dataset.saved; name.blur(); }
    });
    name.addEventListener("change", async () => {
      if (name.value.trim() === name.dataset.saved) return;
      if (!(await post(`/api/docs/${doc.id}/rename`, { name: name.value }))) name.value = name.dataset.saved;
    });
    const title = el("div", "doc-title");
    title.append(name, el("div", "doc-meta"));

    const again = button("btn small primary again", "rotr", "Erneut speichern");
    again.onclick = () => post(`/api/docs/${doc.id}/save`);
    const open = button("btn small primary open", "open", "Öffnen");
    open.onclick = () => post(`/api/docs/${doc.id}/open`, {});
    const reveal = button("btn small reveal", "folder", "Im Ordner zeigen");
    reveal.title = "Im Ordner zeigen";
    reveal.onclick = () => post(`/api/docs/${doc.id}/open`, { reveal: true });
    const del = button("btn small ghost del", "trash", "Löschen");
    del.title = "Löschen";
    const delText = del.querySelector(".lbl");
    del.onclick = () => {
      if (del.dataset.armed === "1") { post(`/api/docs/${doc.id}/delete`); return; }
      del.dataset.armed = "1";
      delText.textContent = "Wirklich löschen?";
      setTimeout(() => { del.dataset.armed = ""; delText.textContent = "Löschen"; }, 3000);
    };
    const actions = el("div", "doc-actions");
    actions.append(again, open, reveal, del);

    head.append(title, actions);
    const progress = el("div", "doc-progress");
    progress.append(el("i"));
    node.append(head, progress, el("div", "pages"));
  }
  node.className = "doc " + doc.state;
  const pick = (sel) => node.querySelector(sel);
  const name = pick(".doc-name");
  const meta = pick(".doc-meta");
  const again = pick(".again");
  const open = pick(".open");
  const reveal = pick(".reveal");
  const del = pick(".del");

  again.hidden = doc.state !== "error";
  const shown = doc.name || "Neues Dokument";
  if (document.activeElement !== name) name.value = shown;
  name.dataset.saved = shown;
  const busy = doc.state === "scanning" || doc.state === "processing";
  name.disabled = busy || !doc.name;

  const parts = metaParts(doc);
  const metaSig = JSON.stringify(parts);
  if (meta.dataset.sig !== metaSig) {
    meta.dataset.sig = metaSig;
    meta.replaceChildren(...parts.map(([text, kind]) => el("span", "fact" + (kind ? " " + kind : ""), text)));
  }
  open.disabled = reveal.disabled = !doc.path;
  del.disabled = busy;

  const box = pick(".pages");
  const old = new Map([...box.children].map((c) => [c.dataset.id, c]));
  let prev = null;
  let added = firstLoad ? -1 : 0; // beim ersten Laden fliegen nur die Dokumente ein
  for (const page of doc.pages) {
    const known = old.get(page.id);
    const pn = renderPage(doc, page, known, added);
    if (!known && added >= 0) added++;
    old.delete(page.id);
    if (prev ? prev.nextSibling !== pn : box.firstChild !== pn) {
      box.insertBefore(pn, prev ? prev.nextSibling : box.firstChild);
    }
    prev = pn;
  }
  for (const gone of old.values()) gone.remove();
  return node;
}

function renderDocs() {
  const box = $("docs");
  const old = new Map([...box.children].map((c) => [c.dataset.id, c]));
  let prev = null;
  let added = 0;
  for (const doc of state.docs) {
    const known = old.get(doc.id);
    const dn = renderDoc(doc, known, added);
    if (!known) added++;
    old.delete(doc.id);
    if (prev ? prev.nextSibling !== dn : box.firstChild !== dn) {
      box.insertBefore(dn, prev ? prev.nextSibling : box.firstChild);
    }
    prev = dn;
  }
  for (const gone of old.values()) gone.remove();
  $("empty").hidden = state.docs.length > 0;
}

// ---------- Einstellungen ----------

function renderConfig() {
  if (!$("drawer").hidden && $("drawer").contains(document.activeElement)) return;
  const c = state.config;
  $("cfg-target").value = c.targetDir;
  $("cfg-dpi").value = String(c.scan.dpi);
  $("cfg-color").value = c.scan.color;
  $("cfg-duplex").checked = c.scan.duplex;
  $("cfg-blank").checked = c.pages.dropBlank;
  $("cfg-separator").checked = c.pages.separatorSheet;
  $("cfg-window").checked = c.showWindowOnScan;
  const d = state.device;
  $("cfg-info").textContent =
    (d.model ? `Gerät: ${d.model}, Seriennummer ${d.serial}\n` : "") +
    (d.lastPacket ? `Letztes Tastenpaket: ${d.lastPacket}\n` : "") +
    (state.ocr ? "Texterkennung: aktiv" : "Texterkennung: nicht verfügbar");
}

function saveConfig() {
  post("/api/config", {
    targetDir: $("cfg-target").value,
    showWindowOnScan: $("cfg-window").checked,
    scan: {
      dpi: Number($("cfg-dpi").value),
      color: $("cfg-color").value,
      duplex: $("cfg-duplex").checked,
    },
    pages: { dropBlank: $("cfg-blank").checked, separatorSheet: $("cfg-separator").checked },
  });
}

// ---------- Ablauf ----------

let loading = false;
let again = false;
async function refresh() {
  if (loading) { again = true; return; }
  loading = true;
  let next = null;
  try {
    const res = await fetch("/api/state");
    if (!res.ok) throw new Error("Status " + res.status);
    next = await res.json();
  } catch (e) {
    $("status").className = "status disconnected";
    $("status-text").textContent = "Dienst nicht erreichbar";
  }
  if (next) try {
    next.docs = next.docs || [];
    for (const doc of next.docs) doc.pages = doc.pages || [];
    state = next;
    renderDevice();
    renderDocs();
    renderConfig();
    if (firstLoad) {
      lastNotice = state.notice.seq;
      firstLoad = false;
    } else if (state.notice.seq > lastNotice) {
      lastNotice = state.notice.seq;
      toast(state.notice.text, state.notice.level);
    }
  } catch (e) {
    // Ein Fehler in der Darstellung ist kein Verbindungsproblem.
    console.error(e);
    $("status").className = "status disconnected";
    $("status-text").textContent = "Fehler in der Oberfläche: " + e.message;
  }
  loading = false;
  if (again) { again = false; refresh(); }
}

function connect() {
  const es = new EventSource("/api/events");
  es.addEventListener("changed", refresh);
  es.onerror = () => {
    $("status").className = "status disconnected";
    $("status-text").textContent = "Dienst nicht erreichbar";
  };
}

$("btn-start").onclick = () => post("/api/scan/start");
$("btn-stop").onclick = () => post("/api/scan/stop");
$("btn-folder").onclick = () => post("/api/open-target");
function setDrawer(open) {
  if (open) show($("drawer")); else hide($("drawer"));
  $("btn-settings").setAttribute("aria-expanded", String(open));
}
function closeLightbox() { hide($("lightbox")); }
$("btn-settings").onclick = () => {
  const d = $("drawer");
  setDrawer(d.hidden || d.classList.contains("closing"));
};
$("drawer-close").onclick = () => setDrawer(false);
for (const id of ["cfg-target", "cfg-dpi", "cfg-color", "cfg-duplex", "cfg-blank", "cfg-separator", "cfg-window"]) {
  $(id).addEventListener("change", saveConfig);
}
$("sim-load").onclick = () => post("/api/sim/load");
$("sim-start").onclick = () => post("/api/sim/press", { button: "start" });
$("sim-stop").onclick = () => post("/api/sim/press", { button: "stop" });
$("lightbox").onclick = closeLightbox;
document.addEventListener("keydown", (ev) => {
  if (ev.key === "Escape") { closeLightbox(); setDrawer(false); }
});

connect();
refresh();
