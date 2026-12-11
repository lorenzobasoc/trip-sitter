// Pagine Changes e Recap: selezione delle righe, composer, approvazione del gruppo, decisione del round, commenti nel Recap.
// Delegazione su document. Tutte le richieste passano da request; se una fallisce il messaggio va nel banner e il testo scritto resta.

// Navigazione senza ricaricare: scarica la pagina resa dal server e sostituisce il body. I listener stanno su document e restano.
let navSeq = 0;
let shown = location.pathname + location.search;
async function nav(url, { push = true, keepScroll = false } = {}) {
  const seq = ++navSeq;
  const target = new URL(url, location.href);
  let res, doc;
  try {
    res = await fetch(target);
    doc = new DOMParser().parseFromString(await res.text(), "text/html");
  } catch {
    location.assign(target);
    return;
  }
  if (seq !== navSeq) return; // un clic più recente ha già la precedenza
  // errori e pagine fuori dalla shell (/fe, caricamento) hanno CSS e script propri: navigazione normale
  if (!res.ok || !doc.body.classList.contains("app")) {
    location.assign(target);
    return;
  }
  const y = scrollY;
  const final = new URL(res.url);
  final.hash = target.hash;
  if (push) history.pushState(null, "", final);
  shown = final.pathname + final.search;
  document.title = doc.title;
  document.body.replaceWith(doc.body);
  const anchored = final.hash && document.getElementById(final.hash.slice(1));
  if (keepScroll) scrollTo(0, y);
  else if (anchored) anchored.scrollIntoView();
  else scrollTo(0, 0);
  boot();
  if (document.getElementById("visual-data")) {
    const script = document.createElement("script"); // gli script del body sostituito non partono da soli
    script.src = "/static/visual.js";
    document.body.append(script);
  }
}

// refresh ridisegna la pagina corrente dopo una modifica, senza perdere lo scroll.
const refresh = () => nav(location.href, { push: false, keepScroll: true });

document.addEventListener("click", (e) => {
  const a = e.target.closest?.("a[href]");
  if (!a || e.defaultPrevented || e.button !== 0 || e.ctrlKey || e.metaKey || e.altKey || e.shiftKey || a.target) return;
  const url = new URL(a.href);
  if (url.origin !== location.origin || url.pathname.startsWith("/fe/")) return;
  if (url.hash && url.pathname === location.pathname && url.search === location.search) return;
  e.preventDefault();
  nav(url);
});
addEventListener("popstate", () => {
  if (location.pathname + location.search !== shown) nav(location.href, { push: false });
});

// anchor è la riga da cui parte lo shift+clic: { hunk, n }.
let anchor = null;

// showError mostra il titolo e il messaggio del server nel banner della pagina (role="alert").
function showError(title, detail) {
  const box = document.querySelector(".error");
  if (!box) return;
  const head = document.createElement("strong");
  head.textContent = title;
  const body = document.createElement("span");
  body.textContent = ` ${detail}`;
  box.replaceChildren(head, body);
  box.hidden = false;
  box.scrollIntoView({ block: "nearest" });
}

// setState porta il bottone nello stato: "" normale, "loading" mentre la richiesta va, "error" con RETRY (un nuovo clic rimanda la richiesta).
// Le etichette sono quelle del disegno: primario "◌ SENDING…", secondario "◌ SAVING…", errore "↻ RETRY".
function setState(btn, state) {
  if (!btn) return;
  btn.dataset.label ??= btn.textContent;
  btn.dataset.state = state;
  btn.disabled = state === "loading";
  const busy = btn.classList.contains("primary") ? "◌ SENDING…" : "◌ SAVING…";
  btn.textContent = state === "error" ? "↻ RETRY" : state === "loading" ? busy : btn.dataset.label;
}

// request è l'unica funzione per le richieste della pagina (il long poll della decisione è a parte). Un POST porta sempre il round del giro.
// Restituisce { ok, status, text }. Un errore mette il bottone in error e mostra il messaggio; un 409 "unseen changes" non è un errore, lo decide chi chiama.
async function request(method, url, body, btn) {
  const payload = method === "POST" ? { round: Number(document.body.dataset.round), ...body } : body;
  const box = document.querySelector(".error");
  if (box) box.hidden = true;
  setState(btn, "loading");
  let res, text;
  try {
    res = await fetch(url, {
      method,
      headers: payload === undefined ? {} : { "Content-Type": "application/json" },
      body: payload === undefined ? undefined : JSON.stringify(payload),
    });
    text = (await res.text()).trim();
  } catch (err) {
    showError("! Action failed", err.message || "The server did not answer.");
    setState(btn, "error");
    return { ok: false, status: 0, text: "" };
  }
  if (res.ok || (res.status === 409 && text === "unseen changes")) {
    setState(btn, "");
    return { ok: res.ok, status: res.status, text };
  }
  showError(`! Action failed (${res.status})`, text || "The server did not answer.");
  setState(btn, "error");
  return { ok: false, status: res.status, text };
}

// selectLine evidenzia l'intervallo delle righe + e apre il composer dopo l'ultima riga scelta.
function selectLine(ln, extend) {
  const hunk = ln.closest(".hunk");
  const n = Number(ln.dataset.n);
  const from = extend && anchor && anchor.hunk === hunk ? anchor.n : n;
  if (from === n) anchor = { hunk, n };
  const lo = Math.min(from, n);
  const hi = Math.max(from, n);
  for (const row of hunk.querySelectorAll(".code-line[data-n]")) {
    row.dataset.selected = String(Number(row.dataset.n) >= lo && Number(row.dataset.n) <= hi);
  }
  const form = hunk.querySelector('form[data-kind="lines"]');
  form.dataset.ref = `${hunk.dataset.file}:${lo}-${hi}`;
  form.querySelector(".composer-range").textContent = `LINES ${lo}-${hi}`;
  hunk.querySelector(`.code-line[data-n="${hi}"]`).after(form);
  form.hidden = false;
  form.elements.text.focus();
}

// sendComposer invia il composer: a successo ridisegna la pagina; in caso di errore il testo resta com'è.
async function sendComposer(form) {
  const btn = form.querySelector('button[type="submit"]');
  const r = await request("POST", "/api/comments", {
    target: { kind: form.dataset.kind, ref: form.dataset.ref },
    text: form.elements.text.value,
  }, btn);
  if (r.ok) refresh();
}

// toast mostra un avviso sopra la barra di decisione; label vuota vuol dire senza bottone; tone è ok (predefinito) o error.
// Un errore è role="alert".
function toast(title, detail, label, onAction, tone = "ok") {
  const el = document.createElement("div");
  el.className = `toast is-${tone}`;
  if (tone === "error") el.setAttribute("role", "alert");
  const text = document.createElement("div");
  const head = document.createElement("p");
  head.className = "toast-title";
  head.textContent = title;
  const info = document.createElement("p");
  info.className = "toast-detail";
  info.textContent = detail;
  text.append(head, info);
  el.append(text);
  if (label) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "btn";
    btn.textContent = label;
    btn.addEventListener("click", () => onAction(btn));
    el.append(btn);
  }
  document.querySelector(".toasts")?.replaceChildren(el);
  return el;
}

// showDecided mostra l'approvazione con UNDO; poi chiede l'esito, che il server dà alla fine della finestra.
function showDecided(seconds) {
  const round = document.querySelector(".recap").dataset.round;
  const el = toast(`✓ Round ${round} approved`, `The agent gets the decision in ${seconds} seconds.`, "UNDO APPROVAL", undoDecision);
  followDecision(el);
}

// followDecision chiede l'esito subito: la richiesta resta aperta fino alla consegna, all'errore o all'annullamento.
// "The agent has the decision" solo se è stata consegnata; se la richiesta non arriva il server non c'è più.
async function followDecision(el) {
  let res;
  try {
    res = await fetch("/api/decision");
  } catch {
    if (el.isConnected) lost();
    return;
  }
  if (!el.isConnected) return; // si è cambiata pagina: il Recap lo richiede quando ci si torna
  if (!res.ok) {
    lost();
    return;
  }
  const st = await res.json();
  if (st.error) {
    failed("approved", st.error);
  } else if (st.done) {
    el.querySelector(".toast-detail").textContent = "The agent has the decision.";
    el.querySelector("button").disabled = true;
  } else {
    refresh(); // annullata in un'altra scheda: la pagina torna com'era
  }
}

// lost dice che il server non risponde più: niente RETRY, il terminale dice cosa fare.
function lost() {
  toast("! Connection to trip-sitter lost", "Check the terminal.", "", null, "error");
}

// failed mostra che la decisione non è arrivata all'agente; RETRY la rimanda, il round è ancora aperto.
function failed(decision, detail) {
  toast("! Could not send to the agent", detail, "RETRY", (btn) => {
    decide(decision, false, btn);
  }, "error");
}

// decide manda la decisione del round, con il numero di round mostrato. approved senza aver guardato tutto chiede conferma (409 "unseen changes").
// A successo il bottone resta spento: la decisione è presa.
async function decide(decision, approveUnseen, btn) {
  const bar = document.querySelector(".recap");
  const r = await request("POST", "/api/decision", { round: Number(bar.dataset.round), decision, approve_unseen: approveUnseen }, btn);
  if (r.ok) {
    // Anche il bottone fallito in precedenza (RETRY dal toast): un secondo click farebbe 409 e nasconderebbe UNDO.
    for (const b of document.querySelectorAll('[data-action="decide"]')) {
      setState(b, "");
      b.disabled = true;
    }
    if (decision === "approved") {
      showDecided(Number(bar.dataset.undoSeconds));
    } else {
      toast("Sent back to the agent", "The agent gets your comments.", "", null);
    }
    return;
  }
  if (r.status === 409 && r.text === "unseen changes") {
    document.querySelector("dialog.confirm").showModal();
  } else {
    failed(decision, r.text || "The server did not answer.");
  }
}

// undoDecision annulla l'approvazione entro la finestra; a successo la pagina torna com'era, con la decisione da prendere.
async function undoDecision(btn) {
  if ((await request("POST", "/api/decision/undo", {}, btn)).ok) refresh();
}

// deleteComment elimina il commento; il toast con RESTORE sopravvive al ricaricamento grazie a sessionStorage.
async function deleteComment(row, btn) {
  const id = row.dataset.id;
  const text = row.querySelector(".comment-text").textContent;
  if ((await request("DELETE", `/api/comments/${id}`, undefined, btn)).ok) {
    sessionStorage.setItem("toast", JSON.stringify({ id, text }));
    refresh();
  }
}

// showDeleted mostra il toast di un'eliminazione appena fatta, se c'è.
function showDeleted() {
  const raw = sessionStorage.getItem("toast");
  if (!raw) return;
  sessionStorage.removeItem("toast");
  const { id, text } = JSON.parse(raw);
  toast("Comment deleted", `“${text}”`, "RESTORE", async (btn) => {
    if ((await request("POST", `/api/comments/${id}/restore`, {}, btn)).ok) refresh();
  }, "info");
}

// saveEdit salva il testo modificato di un commento; in caso di errore il testo scritto resta.
async function saveEdit(form) {
  const r = await request("POST", `/api/comments/${form.closest(".comment-row").dataset.id}`, { text: form.elements.text.value }, form.querySelector('button[type="submit"]'));
  if (r.ok) refresh();
}

// dropRule toglie una regola dalla lista; se era l'ultima, la sezione va via.
function dropRule(row) {
  const section = row.closest("section");
  const left = section.querySelectorAll(".rule-row").length - 1;
  row.remove();
  if (left === 0) {
    section.remove();
  } else {
    section.querySelector(".frame-title").textContent = `PROPOSED RULES · ${left}`;
  }
}

document.addEventListener("click", async (e) => {
  const btn = e.target.closest?.("button[data-action]");
  if (!btn) return;
  switch (btn.dataset.action) {
    case "select-line":
      selectLine(btn, e.shiftKey);
      break;
    case "open-composer": {
      // il composer è della card in cui sta il bottone: la modifica, una differenza, una segnalazione o un hunk non dichiarato
      const card = btn.closest(".change-frame, .behavior, .problem, .hunk");
      const form = card.querySelector(`:scope > form.composer[data-kind="${btn.dataset.kind}"]`);
      form.hidden = false;
      form.elements.text.focus();
      break;
    }
    case "cancel-composer": {
      const form = btn.closest("form");
      setState(form.querySelector('button[type="submit"]'), "");
      form.elements.text.value = "";
      form.hidden = true;
      for (const row of form.closest(".hunk")?.querySelectorAll("[data-selected]") ?? []) {
        row.removeAttribute("data-selected");
      }
      break;
    }
    case "approve-group": {
      const r = await request("POST", "/api/approve", { group: btn.dataset.group, side: btn.dataset.side, round: Number(btn.dataset.round) }, btn);
      if (r.ok) nav(btn.dataset.next);
      break;
    }
    case "decide":
      await decide(btn.dataset.decision, false, btn);
      break;
    case "cancel-approve":
      document.querySelector("dialog.confirm").close();
      break;
    case "approve-anyway":
      document.querySelector("dialog.confirm").close();
      await decide("approved", true, document.querySelector('[data-action="decide"][data-decision="approved"]'));
      break;
    case "edit-comment": {
      const row = btn.closest(".comment-row");
      row.querySelector(".comment-line").hidden = true;
      const form = row.querySelector(".comment-edit");
      form.hidden = false;
      form.elements.text.focus();
      break;
    }
    case "cancel-edit": {
      const row = btn.closest(".comment-row");
      setState(row.querySelector('.comment-edit button[type="submit"]'), "");
      row.querySelector(".comment-edit").hidden = true;
      row.querySelector(".comment-line").hidden = false;
      break;
    }
    case "delete-comment":
      await deleteComment(btn.closest(".comment-row"), btn);
      break;
    case "accept-rule": {
      const row = btn.closest(".rule-row");
      if ((await request("POST", "/api/rules", { endpoint: row.dataset.endpoint, path: row.dataset.path }, btn)).ok) refresh();
      break;
    }
    case "dismiss-rule":
      dropRule(btn.closest(".rule-row"));
      break;
  }
});

document.addEventListener("submit", (e) => {
  const form = e.target;
  if (form.matches(".comment-edit")) {
    e.preventDefault();
    saveEdit(form);
    return;
  }
  if (!form.dataset.kind) return;
  e.preventDefault();
  sendComposer(form);
});

// R va al Recap. Non si usa dentro un campo di testo, con un tasto modificatore o con una finestra di conferma aperta.
document.addEventListener("keydown", (e) => {
  if (e.key?.toLowerCase() !== "r" || e.ctrlKey || e.metaKey || e.altKey || e.shiftKey) return;
  if (e.target.closest?.("input, textarea, select, [contenteditable]") || document.querySelector("dialog[open]")) return;
  if (location.pathname !== "/recap") nav("/recap");
});

// A ogni pagina mostrata: una decisione in attesa riparte dal toast dell'UNDO, un errore di consegna mostra RETRY, altrimenti il toast di un'eliminazione.
function boot() {
  const bar = document.querySelector(".recap");
  if (bar && bar.dataset.pendingSeconds !== "") showDecided(Number(bar.dataset.pendingSeconds));
  else if (bar && bar.dataset.error) failed("approved", bar.dataset.error);
  else if (document.querySelector(".toasts")) showDeleted();
}
boot();
