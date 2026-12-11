// Pagina componenti: Alt+clic su un elemento di uno dei due iframe apre il composer; le note sono pin su entrambi i lati.
// Gli iframe parlano via postMessage (protocollo dell'harness); il lato si riconosce dalla sorgente del messaggio.

const LOOKUP_TIMEOUT_MS = 1000;

const body = document.body;
const composer = document.getElementById("composer");
const pending = new Map(); // id di ts-lookup → risoluzione della promessa
let lookupSeq = 0;
let openSeq = 0; // invalida i lookup in volo quando il composer cambia o si chiude
let current = null; // {side, selector, htmls} del composer aperto

function frame(side) {
  return document.getElementById(side);
}

// Un componente nuovo non ha il lato base: la sua iframe non c'è, e i messaggi per lui non vanno da nessuna parte.
function sideOf(source) {
  return ["base", "head"].find((side) => frame(side)?.contentWindow === source) ?? "";
}

function post(side, msg) {
  frame(side)?.contentWindow?.postMessage(msg, "*");
}

function postBoth(msg) {
  post("base", msg);
  post("head", msg);
}

function showError(status, text) {
  const box = document.getElementById("error");
  box.textContent = `Action failed (${status}): ${text.trim()}`;
  box.hidden = false;
}

// send → true se il server ha risposto 2xx; altrimenti mostra il banner e restituisce false.
async function send(url, payload) {
  let res;
  try {
    res = await fetch(url, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    });
  } catch (err) {
    showError(0, err.message);
    return false;
  }
  if (!res.ok) {
    showError(res.status, await res.text());
    return false;
  }
  document.getElementById("error").hidden = true;
  return true;
}

// notes legge le note dallo script JSON: il server lo riscrive a ogni salvataggio.
function notes() {
  return JSON.parse(document.getElementById("notes-data").textContent) ?? [];
}

function pins() {
  return notes().map(({ n, selector }) => ({ n, selector }));
}

// refresh rilegge la pagina e sostituisce rail e lista note; gli iframe non si ricaricano.
async function refresh() {
  let res;
  try {
    res = await fetch(location.href);
  } catch (err) {
    showError(0, err.message);
    return;
  }
  if (!res.ok) {
    showError(res.status, await res.text());
    return;
  }
  const page = new DOMParser().parseFromString(await res.text(), "text/html");
  for (const id of ["rail", "notes", "notes-data"]) {
    document.getElementById(id).replaceWith(page.getElementById(id));
  }
  postBoth({ type: "ts-pins", pins: pins() });
}

// lookup chiede all'altro lato l'elemento con lo stesso selettore; senza risposta entro il timeout vale null.
function lookup(side, selector) {
  const id = ++lookupSeq;
  if (!frame(side)) return Promise.resolve(null);
  return new Promise((resolve) => {
    const done = (html) => {
      clearTimeout(timer);
      pending.delete(id);
      resolve(html);
    };
    const timer = setTimeout(() => done(null), LOOKUP_TIMEOUT_MS);
    pending.set(id, done);
    post(side, { type: "ts-lookup", id, selector });
  });
}

// before e after sono le parole della UI; base e head restano nei nomi dei lati.
const sideName = (side) => (side === "base" ? "before" : "after");

function showHTML(side, html) {
  const pre = document.getElementById(`composer-${side}`);
  pre.textContent = html ?? `(no matching element on ${sideName(side)})`;
  pre.classList.toggle("absent", html == null);
}

// comment apre il composer per l'elemento cliccato; se il lato opposto non risponde, il suo HTML è null.
async function comment(side, selector, html) {
  const seq = ++openSeq;
  postBoth({ type: "ts-select", selector });
  const other = side === "base" ? "head" : "base";
  const otherHTML = await lookup(other, selector);
  if (seq !== openSeq) return;
  const htmls = { [side]: html, [other]: otherHTML };
  current = { side, selector, htmls };
  const tag = /^<([a-zA-Z0-9-]+)/.exec(html)?.[1] ?? "element";
  document.getElementById("composer-title").textContent = `Comment on ${tag} · ${sideName(side)}`;
  showHTML("base", htmls.base);
  showHTML("head", htmls.head);
  composer.reset();
  composer.hidden = false;
  composer.elements.text.focus();
}

// saveState porta il bottone Save nello stato di app.js: loading mentre va, error con RETRY, "" normale.
function saveState(btn, state) {
  btn.dataset.label ??= btn.textContent;
  btn.dataset.state = state;
  btn.disabled = state === "loading";
  btn.textContent = state === "error" ? "↻ RETRY" : state === "loading" ? (btn.classList.contains("primary") ? "◌ SENDING…" : "◌ SAVING…") : btn.dataset.label;
}

// closeComposer chiude il composer, annulla i lookup in volo e toglie la selezione da entrambi i lati.
function closeComposer() {
  openSeq++;
  current = null;
  saveState(composer.querySelector('button[type="submit"]'), "");
  composer.reset();
  composer.hidden = true;
  postBoth({ type: "ts-select", selector: null });
}

window.addEventListener("message", (e) => {
  const side = sideOf(e.source);
  if (!side) return;
  switch (e.data?.type) {
    case "ts-ready":
      post(side, { type: "ts-pins", pins: pins() });
      break;
    case "ts-comment":
      comment(side, e.data.selector, e.data.html);
      break;
    case "ts-lookup-result":
      pending.get(e.data.id)?.(e.data.html ?? null);
      break;
  }
});

composer.addEventListener("submit", async (e) => {
  e.preventDefault();
  if (!current) return;
  const { side, selector, htmls } = current;
  const save = composer.querySelector('button[type="submit"]');
  saveState(save, "loading");
  const ok = await send("/api/comments", {
    round: Number(document.body.dataset.round),
    target: { kind: "element", ref: [body.dataset.component, body.dataset.scenario, side, selector].join("|") },
    text: composer.elements.text.value,
    base_html: htmls.base ?? "",
    head_html: htmls.head ?? "",
    intent_id: body.dataset.intent ?? "",
  });
  saveState(save, ok ? "" : "error");
  if (!ok) return;
  // Salvato: chiudo comunque dopo il refresh, altrimenti un secondo invio duplicherebbe il commento.
  await refresh();
  closeComposer();
});

composer.querySelector('[data-action="cancel"]').addEventListener("click", closeComposer);

document.addEventListener("keydown", (e) => {
  if (e.key === "Escape" && !composer.hidden) closeComposer();
});

document.addEventListener("click", (e) => {
  const btn = e.target.closest?.('[data-action="select-note"]');
  if (!btn) return;
  const note = notes().find((x) => x.n === Number(btn.dataset.n));
  if (note) postBoth({ type: "ts-select", selector: note.selector });
});

// Nel confronto in linea (embed) non ci sono la barra con lo scenario né il testo del tasto: i controlli sono opzionali.
document.querySelector(".fe-scenario select")?.addEventListener("change", (e) => e.target.form.submit());

// Su Mac il tasto si chiama Option; senza JS resta il testo del server.
const altKey = document.querySelector("[data-alt-key]");
if (altKey) altKey.textContent = /Mac|iPhone|iPad/.test(navigator.platform) ? "⌥ Option" : "Alt";
