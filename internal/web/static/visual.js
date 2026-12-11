// Confronto prima/dopo dei componenti. Per ogni componente e scenario senza risultato carica le due anteprime
// nascoste, aspetta che #root smetta di cambiare, confronta i due HTML e manda identico o diverso a /api/visual.
// Se è arrivato almeno un risultato ridisegna la pagina una volta: lo stato delle card viene dal server.
// Lo script riparte a ogni pagina mostrata da nav (app.js), per questo sta in una funzione.
(() => {

const LOAD_TIMEOUT_MS = 10000; // ponytail: un'anteprima che non carica viene saltata
const SETTLE_MS = 120; // intervallo tra due letture di #root
const SETTLE_TRIES = 40; // tetto alle letture: un render che non si ferma non blocca la pagina

const dataEl = document.getElementById("visual-data");
const jobs = dataEl ? JSON.parse(dataEl.textContent) : [];
const replies = new Map(); // id dello snapshot → {frame, resolve}
let seq = 0;

// La risposta vale solo se viene dall'iframe a cui è stata chiesta (la sorgente è il controllo, come in fe.js).
window.addEventListener("message", (e) => {
  if (e.data?.type !== "ts-snapshot-result") return;
  const waiting = replies.get(e.data.id);
  if (!waiting || e.source !== waiting.frame.contentWindow) return;
  waiting.resolve(e.data.html ?? null);
});

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

// loadFrame carica un'anteprima fuori schermo e restituisce la sua iframe, o null se non carica in tempo.
function loadFrame(url) {
  const frame = document.createElement("iframe");
  frame.style.cssText = "position:fixed;left:-10000px;top:0;width:1280px;height:800px;border:0";
  frame.src = url;
  document.body.appendChild(frame);
  return new Promise((resolve) => {
    const timer = setTimeout(() => resolve(null), LOAD_TIMEOUT_MS);
    frame.addEventListener("load", () => {
      clearTimeout(timer);
      resolve(frame);
    }, { once: true });
  });
}

// snapshot chiede all'anteprima l'HTML di #root; null se non risponde.
function snapshot(frame) {
  const id = ++seq;
  return new Promise((resolve) => {
    const timer = setTimeout(() => finish(null), 2000);
    const finish = (html) => {
      clearTimeout(timer);
      replies.delete(id);
      resolve(html);
    };
    replies.set(id, { frame, resolve: finish });
    frame.contentWindow.postMessage({ type: "ts-snapshot", id }, "*");
  });
}

// settled legge #root finché due letture di fila coincidono: il componente può ancora caricare i dati del replay.
async function settled(frame) {
  let prev = null;
  for (let i = 0; i < SETTLE_TRIES; i++) {
    await sleep(SETTLE_MS);
    if (!frame.isConnected) return null; // si è cambiata pagina, l'anteprima non c'è più
    const html = await snapshot(frame);
    if (html !== null && html === prev) return html;
    prev = html;
  }
  return null;
}

// compare confronta un confronto da fare e salva il risultato; true se il server l'ha registrato.
async function compare(job) {
  const [base, head] = await Promise.all([loadFrame(job.base), loadFrame(job.head)]);
  let same = null;
  if (base && head) {
    const [b, h] = [await settled(base), await settled(head)];
    // Due #root vuoti non sono un confronto: nessun risultato. Se solo uno è vuoto, è diverso.
    if (b !== null && h !== null && (b || h)) same = b === h;
  }
  base?.remove();
  head?.remove();
  if (same === null) return false;
  const res = await fetch("/api/visual", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ component: job.component, scenario: job.scenario, same }),
  });
  return res.ok;
}

// Una casella con testo (anche nell'anteprima in linea, stessa origine) vuol dire un commento in scrittura: si aspetta.
function typing() {
  const docs = [document, ...[...document.querySelectorAll("iframe")].map((f) => f.contentDocument)];
  return docs.some((doc) => doc && [...doc.querySelectorAll("textarea")].some((t) => t.value !== ""));
}

function refreshWhenIdle() {
  if (!dataEl.isConnected) return; // si è cambiata pagina
  if (typing()) {
    setTimeout(refreshWhenIdle, 3000);
    return;
  }
  refresh();
}

async function run() {
  let posted = false;
  for (const job of jobs) {
    if (!dataEl.isConnected) return;
    if (await compare(job)) posted = true;
  }
  if (posted) refreshWhenIdle();
}

if (jobs.length) run();
})();
