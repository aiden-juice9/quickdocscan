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

let toastTimer = 0;
function toast(text, level) {
  const el = $("toast");
  el.textContent = text;
  el.className = "toast" + (level === "error" ? " error" : "");
  el.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { el.hidden = true; }, level === "error" ? 9000 : 4500);
}

function el(tag, cls, text) {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text !== undefined) e.textContent = text;
  return e;
}

function kb(bytes) {
  if (bytes >= 1024 * 1024) return (bytes / 1024 / 1024).toFixed(1).replace(".", ",") + " MB";
  return Math.max(1, Math.round(bytes / 1024)) + " kB";
}

// ---------- Kopfzeile ----------

function renderDevice() {
  const d = state.device;
  const labels = {
    disconnected: "Scanner nicht verbunden",
    idle: "Bereit · " + d.model,
    scanning: "Scannt …",
  };
  $("status").className = "status " + d.state;
  $("status-text").textContent = labels[d.state] || d.state;
  $("btn-start").disabled = d.state !== "idle";
  $("btn-stop").disabled = d.state !== "scanning";

  $("sim").hidden = !d.simulated;
  if (d.simulated) {
    $("sim-sheets").textContent = d.simSheets === 0 ? "Einzug leer" : d.simSheets + " Blatt im Einzug";
  }
}

// ---------- Dokumente ----------

function metaText(doc) {
  const kept = doc.pages.filter((p) => !p.removed).length;
  const dropped = doc.pages.length - kept;
  const pages = kept === 1 ? "1 Seite" : kept + " Seiten";
  const extra = dropped > 0 ? ", " + dropped + " aussortiert" : "";
  switch (doc.state) {
    case "scanning": return "Scannt … " + doc.pages.length + " Seiten bisher";
    case "processing": return "Erkenne Text und schreibe PDF …";
    case "saved": return pages + extra + " · " + kb(doc.bytes) + " · gespeichert";
    case "empty": return "Keine Seite übrig, kein PDF";
    case "error": return doc.error || "Fehler";
  }
  return "";
}

function renderPage(doc, page, node) {
  const sig = JSON.stringify([page, doc.state]);
  if (node && node.dataset.sig === sig) return node;

  const fresh = el("div", "page" + (page.removed ? " removed" : ""));
  fresh.dataset.id = page.id;
  fresh.dataset.sig = sig;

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
    img.src = `/api/docs/${doc.id}/pages/${page.id}/thumb?v=${page.version}`;
    thumb.append(img);
  } else {
    thumb.append(el("div", "wait", "wird gelesen …"));
  }
  thumb.onclick = (ev) => {
    if (ev.target.closest(".tools")) return;
    $("lightbox-img").src = `/api/docs/${doc.id}/pages/${page.id}/image`;
    $("lightbox-img").style.transform = `rotate(${page.rotate}deg)`;
    $("lightbox").hidden = false;
  };

  if (!busy) {
    const tools = el("div", "tools");
    const left = el("button", "", "↺");
    left.title = "Nach links drehen";
    left.onclick = () => post(`/api/docs/${doc.id}/pages/${page.id}/rotate`, { counterclockwise: true });
    const right = el("button", "", "↻");
    right.title = "Nach rechts drehen";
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

function renderDoc(doc, node) {
  if (!node) {
    node = el("article", "doc");
    node.dataset.id = doc.id;
    const head = el("div", "doc-head");
    const name = el("input", "doc-name");
    name.type = "text";
    name.spellcheck = false;
    name.addEventListener("keydown", (ev) => {
      if (ev.key === "Enter") name.blur();
      if (ev.key === "Escape") { name.value = name.dataset.saved; name.blur(); }
    });
    name.addEventListener("change", async () => {
      if (name.value.trim() === name.dataset.saved) return;
      if (!(await post(`/api/docs/${doc.id}/rename`, { name: name.value }))) name.value = name.dataset.saved;
    });
    const meta = el("span", "doc-meta");
    const again = el("button", "btn small", "Erneut speichern");
    again.onclick = () => post(`/api/docs/${doc.id}/save`);
    const open = el("button", "btn small", "Öffnen");
    open.onclick = () => post(`/api/docs/${doc.id}/open`, {});
    const reveal = el("button", "btn small ghost", "Im Ordner zeigen");
    reveal.onclick = () => post(`/api/docs/${doc.id}/open`, { reveal: true });
    const del = el("button", "btn small ghost", "Löschen");
    del.onclick = () => {
      if (del.dataset.armed === "1") { post(`/api/docs/${doc.id}/delete`); return; }
      del.dataset.armed = "1";
      del.textContent = "Wirklich löschen?";
      setTimeout(() => { del.dataset.armed = ""; del.textContent = "Löschen"; }, 3000);
    };
    head.append(name, meta, el("span", "spacer"), again, open, reveal, del);
    node.append(head, el("div", "pages"));
  }
  node.className = "doc " + doc.state;
  const [name, meta, , again, open, reveal, del] = node.querySelector(".doc-head").children;
  again.hidden = doc.state !== "error";
  const shown = doc.name || "Neues Dokument";
  if (document.activeElement !== name) name.value = shown;
  name.dataset.saved = shown;
  const busy = doc.state === "scanning" || doc.state === "processing";
  name.disabled = busy || !doc.name;
  meta.textContent = metaText(doc);
  meta.className = "doc-meta" + (doc.state === "error" ? " error" : "");
  open.disabled = reveal.disabled = !doc.path;
  del.disabled = busy;

  const box = node.querySelector(".pages");
  const old = new Map([...box.children].map((c) => [c.dataset.id, c]));
  let prev = null;
  for (const page of doc.pages) {
    const pn = renderPage(doc, page, old.get(page.id));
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
  for (const doc of state.docs) {
    const dn = renderDoc(doc, old.get(doc.id));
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
$("btn-settings").onclick = () => { $("drawer").hidden = !$("drawer").hidden; };
$("drawer-close").onclick = () => { $("drawer").hidden = true; };
for (const id of ["cfg-target", "cfg-dpi", "cfg-color", "cfg-duplex", "cfg-blank", "cfg-separator", "cfg-window"]) {
  $(id).addEventListener("change", saveConfig);
}
$("sim-load").onclick = () => post("/api/sim/load");
$("sim-start").onclick = () => post("/api/sim/press", { button: "start" });
$("sim-stop").onclick = () => post("/api/sim/press", { button: "stop" });
$("lightbox").onclick = () => { $("lightbox").hidden = true; };
document.addEventListener("keydown", (ev) => {
  if (ev.key === "Escape") { $("lightbox").hidden = true; $("drawer").hidden = true; }
});

connect();
refresh();
