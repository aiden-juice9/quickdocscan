"use strict";

const $ = (id) => document.getElementById(id);
let state = null;
let lastNotice = 0;
let firstLoad = true;

// ---------- Language ----------
//
// The service names the effective language in /api/state (lang).
// /api/lang/<code> returns its texts from lang/<code>.json. Keys the
// language lacks carry the English text.
//
// A key is always a string literal passed directly to t() or tn(). The
// test in internal/i18n finds used keys by these calls.
let lang = "";
let messages = {};
let pluralRules, numberFormat, kbFormat, mbFormat;

function setLocale(code) {
  pluralRules = new Intl.PluralRules(code);
  numberFormat = new Intl.NumberFormat(code);
  kbFormat = new Intl.NumberFormat(code, { style: "unit", unit: "kilobyte", maximumFractionDigits: 0 });
  mbFormat = new Intl.NumberFormat(code, { style: "unit", unit: "megabyte", minimumFractionDigits: 1, maximumFractionDigits: 1 });
}
setLocale("en");

// t returns the text for a key. vars fills placeholders such as {name}.
// An unknown key yields the key itself.
function t(key, vars) { return message(key, vars); }

// message does the work of t for keys that are not literals.
function message(key, vars) {
  const text = Object.hasOwn(messages, key) ? messages[key] : key;
  if (!vars) return text;
  return text.replace(/\{(\w+)\}/g, (all, name) => (Object.hasOwn(vars, name) ? String(vars[name]) : all));
}

// tn returns the plural form for n: key.one or key.other, plus key.zero,
// key.two, key.few and key.many in languages that use them. {n} carries
// the formatted number.
function tn(key, n, vars) {
  const form = key + "." + pluralRules.select(n);
  return message(Object.hasOwn(messages, form) ? form : key + ".other", { n: num(n), ...vars });
}

function num(n) { return numberFormat.format(n); }

// applyStatic labels the fixed parts of index.html. data-i18n sets the
// text of the element; data-i18n-title, -aria-label, -placeholder and -alt
// set that attribute. A placeholder such as {button} in the text is
// replaced by the child element with data-i18n-slot="button".
const slotCache = new WeakMap();
function applyStatic() {
  document.documentElement.lang = lang;
  for (const node of document.querySelectorAll("[data-i18n]")) {
    const text = message(node.dataset.i18n);
    if (!slotCache.has(node)) {
      slotCache.set(node, new Map([...node.querySelectorAll(":scope > [data-i18n-slot]")].map((c) => [c.dataset.i18nSlot, c])));
    }
    const slots = slotCache.get(node);
    if (slots.size === 0) { node.textContent = text; continue; }
    // split with a capture group: odd positions hold the placeholder names.
    node.replaceChildren(...text.split(/\{(\w+)\}/).map((part, i) => (i % 2 ? slots.get(part) || "{" + part + "}" : part)));
  }
  for (const attr of ["title", "aria-label", "placeholder", "alt"]) {
    for (const node of document.querySelectorAll(`[data-i18n-${attr}]`)) {
      node.setAttribute(attr, message(node.getAttribute(`data-i18n-${attr}`)));
    }
  }
}

// loadLang fetches the texts of a language and labels the fixed parts of
// the page. refresh() draws everything else right after.
async function loadLang(code) {
  try {
    const res = await fetch("/api/lang/" + encodeURIComponent(code));
    if (!res.ok) throw new Error("Status " + res.status);
    messages = await res.json();
  } catch (e) {
    console.error(e);
    return;
  }
  lang = code;
  try { setLocale(code); } catch (e) { setLocale("en"); }
  applyStatic();
}

async function post(url, body) {
  const res = await fetch(url, {
    method: "POST",
    headers: { "Content-Type": "application/json", "X-Quickdocscan": "1" },
    body: JSON.stringify(body || {}),
  });
  if (!res.ok) {
    let text = t("error.generic");
    try { text = (await res.json()).error || text; } catch (e) { /* not JSON */ }
    toast(text, "error");
    return false;
  }
  return true;
}

// Showing and hiding of the drawer, the lightbox and the toast.
// On hide the animation of the class "closing" (style.css) runs first,
// then the element disappears. The duration matches the keyframes there.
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
  el.hidden = true; // restarts the animation if a message is already shown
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

// Icon from the sprite in index.html.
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

// Button with icon and label. The label is in .lbl.
function button(cls, symbol, text) {
  const b = el("button", cls);
  b.type = "button";
  b.append(icon(symbol), el("span", "lbl", text));
  return b;
}

// size formats a file size in the notation of the language: 1,5 MB or 1.5 MB.
function size(bytes) {
  if (bytes >= 1024 * 1024) return mbFormat.format(bytes / 1024 / 1024);
  return kbFormat.format(Math.max(1, Math.round(bytes / 1024)));
}

// ---------- Header bar ----------

function renderDevice() {
  const d = state.device;
  const labels = {
    disconnected: t("device.disconnected"),
    idle: t("device.idle"),
    scanning: t("device.scanning"),
  };
  $("status").className = "status " + d.state;
  $("status-name").textContent = d.model || t("device.name");
  $("status-text").textContent = labels[d.state] || d.state;
  $("btn-start").disabled = d.state !== "idle";
  $("btn-stop").disabled = d.state !== "scanning";

  $("shared").hidden = !d.shared;
  $("sim").hidden = !d.simulated;
  if (d.simulated) {
    $("sim-sheets").textContent = d.simSheets === 0 ? t("sim.empty") : tn("sim.sheets", d.simSheets);
  }
}

// ---------- Documents ----------

// Facts below the name as a plain line of text: [text, kind].
// The kind colours the text and puts a dot before states (style.css, .fact).
function metaParts(doc) {
  const parts = stateParts(doc);
  // Append mode: the document is open, the next scan adds its pages to it.
  if (doc.id === state.device.appendDoc) {
    parts.push([t("doc.append.open"), "append"]);
    const left = appendLeft();
    if (left !== null) parts.push([t("doc.append.left", { n: num(left) }), ""]);
  }
  return parts;
}

function stateParts(doc) {
  const kept = doc.pages.filter((p) => !p.removed).length;
  const dropped = doc.pages.length - kept;
  switch (doc.state) {
    case "scanning": return [[tn("doc.scanning", doc.pages.length), "live"]];
    case "processing": return [[t("doc.processing"), "live"]];
    case "saved": {
      const parts = [[tn("doc.pages", kept), ""]];
      if (dropped > 0) parts.push([tn("doc.dropped", dropped), "warn"]);
      parts.push([size(doc.bytes), ""], [t("doc.saved"), "ok"]);
      return parts;
    }
    case "empty": return [[t("doc.empty"), "warn"]];
    case "error": return [[doc.error || t("doc.error"), "error"]];
  }
  return [];
}

// appendLeft returns the seconds left until the open document closes.
// null: there is no deadline (the service then reports the zero time).
function appendLeft() {
  const until = Date.parse(state.device.appendUntil);
  if (!(until > 0)) return null;
  return Math.max(0, Math.ceil((until - Date.now()) / 1000));
}

function renderMeta(doc, meta) {
  const parts = metaParts(doc);
  const sig = JSON.stringify(parts);
  if (meta.dataset.sig === sig) return;
  meta.dataset.sig = sig;
  meta.replaceChildren(...parts.map(([text, kind]) => el("span", "fact" + (kind ? " " + kind : ""), text)));
}

// Updates the remaining time of the open document four times a second.
setInterval(() => {
  if (!state || !state.device.appendDoc || appendLeft() === null) return;
  const doc = state.docs.find((d) => d.id === state.device.appendDoc);
  const node = [...$("docs").children].find((c) => c.dataset.id === state.device.appendDoc);
  if (doc && node) renderMeta(doc, node.querySelector(".doc-meta"));
}, 250);

function openLightbox(doc, page) {
  const img = $("lightbox-img");
  img.src = `/api/docs/${doc.id}/pages/${page.id}/image`;
  img.style.transform = `rotate(${page.rotate}deg)`;
  img.classList.toggle("side", page.rotate % 180 !== 0);
  show($("lightbox"));
}

// order counts the pages added in this pass (staggered entry animation).
function renderPage(doc, page, node, order) {
  const sig = JSON.stringify([page, doc.state, lang]);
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
  cut.title = t("page.cut.title");
  cut.dataset.label = t("page.cut"); // shown on hover by .cut::after in style.css
  cut.disabled = busy;
  cut.onclick = () => post(`/api/docs/${doc.id}/pages/${page.id}/split`);
  fresh.append(cut);

  const sheet = el("div", "sheet");
  const thumb = el("div", "thumb");
  thumb.dataset.why = page.blank ? t("page.droppedBlank") : t("page.dropped");
  if (page.ready) {
    const img = el("img");
    img.alt = t("page.alt", { n: num(Number(page.id.slice(1))) });
    img.loading = "lazy";
    img.onload = img.onerror = () => img.classList.add("in");
    img.src = `/api/docs/${doc.id}/pages/${page.id}/thumb?v=${page.version}`;
    thumb.append(img);
  } else {
    thumb.append(el("div", "wait", t("page.reading")));
  }
  thumb.onclick = (ev) => {
    if (ev.target.closest(".tools")) return;
    openLightbox(doc, page);
  };

  if (!busy) {
    const tools = el("div", "tools");
    const left = el("button");
    left.append(icon("rotl"));
    left.title = t("page.rotateLeft");
    left.setAttribute("aria-label", left.title);
    left.onclick = () => post(`/api/docs/${doc.id}/pages/${page.id}/rotate`, { counterclockwise: true });
    const right = el("button");
    right.append(icon("rotr"));
    right.title = t("page.rotateRight");
    right.setAttribute("aria-label", right.title);
    right.onclick = () => post(`/api/docs/${doc.id}/pages/${page.id}/rotate`, {});
    const toggle = el("button", "", page.removed ? t("page.restore") : t("page.drop"));
    toggle.onclick = () => post(`/api/docs/${doc.id}/pages/${page.id}/remove`, { removed: !page.removed });
    tools.append(left, right, toggle);
    thumb.append(tools);
  }
  sheet.append(thumb);

  const cap = el("div", "caption");
  const sheetNo = { n: num(page.sheet) };
  cap.append(el("span", "", page.back ? t("page.sheetBack", sheetNo) : t("page.sheet", sheetNo)));
  if (page.blank) cap.append(el("span", "tag", t("page.blank")));
  sheet.append(cap);
  fresh.append(sheet);

  if (node) node.replaceWith(fresh);
  return fresh;
}

// Structure of a document:
//   article.doc.<state>
//     .doc-head > .doc-title (input.doc-name, .doc-meta), .doc-actions (buttons)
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

    // The labels are set below, on every change of the language.
    const finish = button("btn small finish", "check", "");
    finish.onclick = () => post("/api/append/finish");
    const again = button("btn small primary again", "rotr", "");
    again.onclick = () => post(`/api/docs/${doc.id}/save`);
    const open = button("btn small primary open", "open", "");
    open.onclick = () => post(`/api/docs/${doc.id}/open`, {});
    const reveal = button("btn small reveal", "folder", "");
    reveal.onclick = () => post(`/api/docs/${doc.id}/open`, { reveal: true });
    const del = button("btn small ghost del", "trash", "");
    const delText = del.querySelector(".lbl");
    del.onclick = () => {
      if (del.dataset.armed === "1") { post(`/api/docs/${doc.id}/delete`); return; }
      del.dataset.armed = "1";
      delText.textContent = t("doc.delete.confirm");
      setTimeout(() => { del.dataset.armed = ""; delText.textContent = t("doc.delete"); }, 3000);
    };
    const actions = el("div", "doc-actions");
    actions.append(finish, again, open, reveal, del);

    head.append(title, actions);
    const progress = el("div", "doc-progress");
    progress.append(el("i"));
    node.append(head, progress, el("div", "pages"));
  }
  node.className = "doc " + doc.state;
  const pick = (sel) => node.querySelector(sel);
  const name = pick(".doc-name");
  const meta = pick(".doc-meta");
  const finish = pick(".btn.finish");
  const again = pick(".btn.again");
  const open = pick(".btn.open");
  const reveal = pick(".btn.reveal");
  const del = pick(".btn.del");

  if (node.dataset.lang !== lang) {
    node.dataset.lang = lang;
    const label = (btn, text) => { btn.querySelector(".lbl").textContent = text; };
    name.setAttribute("aria-label", t("doc.name.label"));
    label(finish, t("doc.finish"));
    label(again, t("doc.saveAgain"));
    label(open, t("doc.open"));
    label(reveal, t("doc.reveal"));
    reveal.title = t("doc.reveal");
    label(del, del.dataset.armed === "1" ? t("doc.delete.confirm") : t("doc.delete"));
    del.title = t("doc.delete");
  }
  finish.hidden = doc.id !== state.device.appendDoc;
  again.hidden = doc.state !== "error";
  const shown = doc.name || t("doc.new");
  if (document.activeElement !== name) name.value = shown;
  name.dataset.saved = shown;
  const busy = doc.state === "scanning" || doc.state === "processing";
  name.disabled = busy || !doc.name;

  renderMeta(doc, meta);
  open.disabled = reveal.disabled = !doc.path;
  del.disabled = busy;

  const box = pick(".pages");
  const old = new Map([...box.children].map((c) => [c.dataset.id, c]));
  let prev = null;
  let added = firstLoad ? -1 : 0; // on the first load only the documents animate in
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

// ---------- Settings ----------

// fillSelect replaces the options of a select when sig has changed.
// options is a list of [value, text]. The selected value is kept.
function fillSelect(sel, sig, options) {
  if (sel.dataset.sig === sig) return;
  sel.dataset.sig = sig;
  const keep = sel.value;
  sel.replaceChildren(...options.map(([value, text]) => {
    const o = el("option", "", text);
    o.value = value;
    return o;
  }));
  if (keep !== "") sel.value = keep;
}

// appendLabel returns the option text for the append setting: 0 is off,
// -1 is without deadline, any other value is a number of seconds.
function appendLabel(secs) {
  if (secs === 0) return t("settings.append.off");
  if (secs < 0) return t("settings.append.manual");
  return tn("settings.append.seconds", secs);
}

function renderConfig() {
  const c = state.config;
  const d = state.device;
  // Texts and options are updated on every call, the values below only
  // while the drawer does not have the focus.
  $("cfg-info").textContent =
    (d.model ? t("settings.info.device", { model: d.model, serial: d.serial }) + "\n" : "") +
    (d.lastPacket ? t("settings.info.packet", { packet: d.lastPacket }) + "\n" : "") +
    (state.ocr ? t("settings.info.ocrOn") : t("settings.info.ocrOff"));
  // Languages: "auto" and every available language under its own name.
  const codes = state.languages.map((l) => l.code);
  fillSelect($("cfg-language"), lang + "|" + codes.join(),
    [["auto", t("settings.language.auto")], ...state.languages.map((l) => [l.code, l.name])]);
  // Append mode: off, 10 and 30 seconds, no deadline, plus the configured
  // value if it is none of these.
  const secs = c.pages.appendSeconds;
  const steps = [...new Set([10, 30, ...(secs > 0 ? [secs] : [])])].sort((a, b) => a - b);
  const values = [0, ...steps, -1];
  fillSelect($("cfg-append"), lang + "|" + values.join(), values.map((v) => [String(v), appendLabel(v)]));

  if (!$("drawer").hidden && $("drawer").contains(document.activeElement)) return;
  $("cfg-target").value = c.targetDir;
  $("cfg-language").value = codes.includes(c.language) ? c.language : "auto";
  $("cfg-append").value = String(secs);
  $("cfg-dpi").value = String(c.scan.dpi);
  $("cfg-color").value = c.scan.color;
  $("cfg-duplex").checked = c.scan.duplex;
  $("cfg-rotate").checked = c.pages.autoRotate;
  $("cfg-blank").checked = c.pages.dropBlank;
  $("cfg-separator").checked = c.pages.separatorSheet;
  $("cfg-window").checked = c.showWindowOnScan;
}

function saveConfig() {
  post("/api/config", {
    targetDir: $("cfg-target").value,
    language: $("cfg-language").value,
    showWindowOnScan: $("cfg-window").checked,
    scan: {
      dpi: Number($("cfg-dpi").value),
      color: $("cfg-color").value,
      duplex: $("cfg-duplex").checked,
    },
    pages: {
      autoRotate: $("cfg-rotate").checked,
      dropBlank: $("cfg-blank").checked,
      separatorSheet: $("cfg-separator").checked,
      appendSeconds: Number($("cfg-append").value),
    },
  });
}

// ---------- Control flow ----------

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
    $("status-text").textContent = t("status.unreachable");
  }
  if (next) try {
    next.docs = next.docs || [];
    next.languages = next.languages || [];
    for (const doc of next.docs) doc.pages = doc.pages || [];
    // New language: fetch its texts first, then draw everything.
    if (next.lang && next.lang !== lang) await loadLang(next.lang);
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
    // An error while rendering is not a connection problem.
    console.error(e);
    $("status").className = "status disconnected";
    $("status-text").textContent = t("status.uiError", { message: e.message });
  }
  // Shows the page, which index.html hides until the first pass is done.
  document.documentElement.classList.remove("i18n-wait");
  loading = false;
  if (again) { again = false; refresh(); }
}

function connect() {
  const es = new EventSource("/api/events");
  es.addEventListener("changed", refresh);
  es.onerror = () => {
    $("status").className = "status disconnected";
    $("status-text").textContent = t("status.unreachable");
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
for (const id of ["cfg-target", "cfg-dpi", "cfg-color", "cfg-append", "cfg-duplex", "cfg-rotate", "cfg-blank", "cfg-separator", "cfg-window", "cfg-language"]) {
  $(id).addEventListener("change", saveConfig);
}
// Taking over the scan button. In the own window the window process asks
// for administrator rights and reports the result through __buttonTaken.
// In a browser the service does it.
$("shared-take").onclick = async () => {
  const btn = $("shared-take");
  btn.disabled = true;
  if (typeof window.winAction === "function") {
    window.winAction("take-button");
    return;
  }
  await post("/api/button/take");
  btn.disabled = false;
};
window.__buttonTaken = (ok) => {
  $("shared-take").disabled = false;
  if (!ok) toast(t("shared.failed"), "error");
  post("/api/button/check");
};
$("sim-load").onclick = () => post("/api/sim/load");
$("sim-start").onclick = () => post("/api/sim/press", { button: "start" });
$("sim-stop").onclick = () => post("/api/sim/press", { button: "stop" });
$("lightbox").onclick = closeLightbox;
document.addEventListener("keydown", (ev) => {
  if (ev.key === "Escape") { closeLightbox(); setDrawer(false); }
});

connect();
refresh();
