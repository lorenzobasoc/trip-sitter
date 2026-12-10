// Pagine Changes e Recap: selezione delle righe, composer, approvazione del gruppo, decisione del round, commenti nel Recap.
// Delegazione su document. Se una richiesta fallisce il messaggio del server va nel banner e il testo scritto resta.

// anchor è la riga da cui parte lo shift+clic: { hunk, n }.
let anchor = null;

function showError(text) {
  const box = document.querySelector(".error");
  if (!box) return;
  box.textContent = text;
  box.hidden = false;
}

// send invia una richiesta (JSON se c'è un body); restituisce la risposta, o null se la rete non risponde.
async function send(method, url, body) {
  try {
    return await fetch(url, {
      method,
      headers: body === undefined ? {} : { "Content-Type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  } catch (err) {
    showError(`Action failed: ${err.message}`);
    return null;
  }
}

// check dice se la risposta è ok; altrimenti mostra il messaggio del server e restituisce false.
async function check(res) {
  if (res === null) return false;
  if (!res.ok) {
    showError(`Action failed (${res.status}): ${(await res.text()).trim()}`);
    return false;
  }
  return true;
}

// post invia il JSON; a successo restituisce true, altrimenti mostra il messaggio del server e restituisce false.
async function post(url, body) {
  return check(await send("POST", url, body));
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

// send invia il composer: a successo ricarica la pagina; in caso di errore il testo resta com'è.
async function sendComposer(form) {
  const btn = form.querySelector('button[type="submit"]');
  btn.disabled = true;
  const ok = await post("/api/comments", {
    round: Number(document.body.dataset.round),
    target: { kind: form.dataset.kind, ref: form.dataset.ref },
    text: form.elements.text.value,
  });
  btn.disabled = false;
  if (ok) location.reload();
}

// toast mostra un avviso sopra la barra di decisione; label vuota vuol dire senza bottone; tone è ok (predefinito), info o error.
function toast(title, detail, label, onAction, tone = "ok") {
  const el = document.createElement("div");
  el.className = `toast is-${tone}`;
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
    btn.addEventListener("click", onAction);
    el.append(btn);
  }
  document.querySelector(".toasts").replaceChildren(el);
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
    lost();
    return;
  }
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
    location.reload(); // annullata in un'altra scheda: la pagina torna com'era
  }
}

// lost dice che il server non risponde più: niente RETRY, il terminale dice cosa fare.
function lost() {
  toast("! Connection to trip-sitter lost", "Check the terminal.", "", null, "error");
}

// failed mostra che la decisione non è arrivata all'agente; RETRY la rimanda, il round è ancora aperto.
function failed(decision, detail) {
  toast("! Could not send to the agent", detail, "RETRY", () => {
    decide(decision, false, document.querySelector('[data-action="decide"]'));
  }, "error");
}

// decide manda la decisione del round, con il numero di round mostrato. approved senza aver guardato tutto chiede conferma (409 "unseen changes").
async function decide(decision, approveUnseen, btn) {
  const bar = document.querySelector(".recap");
  btn.disabled = true;
  btn.setAttribute("aria-busy", "true");
  const res = await send("POST", "/api/decision", { round: Number(bar.dataset.round), decision, approve_unseen: approveUnseen });
  const text = res ? (await res.text().catch(() => "")).trim() : "";
  if (res && res.ok) {
    if (decision === "approved") {
      showDecided(Number(bar.dataset.undoSeconds));
    } else {
      toast("Sent back to the agent", "The agent gets your comments.", "", null);
    }
    return;
  }
  btn.disabled = false;
  btn.removeAttribute("aria-busy");
  if (res && res.status === 409 && text === "unseen changes") {
    document.querySelector("dialog.confirm").showModal();
  } else {
    failed(decision, text || "The server did not answer.");
  }
}

// undoDecision annulla l'approvazione entro la finestra; a successo la pagina torna com'era, con la decisione da prendere.
async function undoDecision() {
  if (await post("/api/decision/undo", {})) location.reload();
}

// deleteComment elimina il commento; il toast con RESTORE sopravvive al ricaricamento grazie a sessionStorage.
async function deleteComment(row) {
  const id = row.dataset.id;
  const text = row.querySelector(".comment-text").textContent;
  if (await check(await send("DELETE", `/api/comments/${id}`))) {
    sessionStorage.setItem("toast", JSON.stringify({ id, text }));
    location.reload();
  }
}

// showDeleted mostra il toast di un'eliminazione appena fatta, se c'è.
function showDeleted() {
  const raw = sessionStorage.getItem("toast");
  if (!raw) return;
  sessionStorage.removeItem("toast");
  const { id, text } = JSON.parse(raw);
  toast("Comment deleted", `“${text}”`, "RESTORE", async () => {
    if (await post(`/api/comments/${id}/restore`, {})) location.reload();
  }, "info");
}

// saveEdit salva il testo modificato di un commento; in caso di errore il testo scritto resta.
async function saveEdit(form) {
  const btn = form.querySelector('button[type="submit"]');
  btn.disabled = true;
  const ok = await post(`/api/comments/${form.closest(".comment-row").dataset.id}`, { text: form.elements.text.value });
  btn.disabled = false;
  if (ok) location.reload();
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
      const form = btn.closest(".change-frame").querySelector('form[data-kind="intent"]');
      form.hidden = false;
      form.elements.text.focus();
      break;
    }
    case "cancel-composer": {
      const form = btn.closest("form");
      form.elements.text.value = "";
      form.hidden = true;
      for (const row of form.closest(".hunk")?.querySelectorAll("[data-selected]") ?? []) {
        row.removeAttribute("data-selected");
      }
      break;
    }
    case "approve-group": {
      btn.disabled = true;
      btn.setAttribute("aria-busy", "true");
      const ok = await post("/api/approve", { group: btn.dataset.group, side: btn.dataset.side, round: Number(btn.dataset.round) });
      if (ok) {
        location.assign(btn.dataset.next);
        return;
      }
      btn.disabled = false;
      btn.removeAttribute("aria-busy");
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
      row.querySelector(".comment-edit").hidden = true;
      row.querySelector(".comment-line").hidden = false;
      break;
    }
    case "delete-comment":
      await deleteComment(btn.closest(".comment-row"));
      break;
    case "accept-rule": {
      const row = btn.closest(".rule-row");
      btn.disabled = true;
      if (await post("/api/rules", { endpoint: row.dataset.endpoint, path: row.dataset.path })) location.reload();
      else btn.disabled = false;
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

// Al caricamento: una decisione in attesa riparte dal toast dell'UNDO, un errore di consegna mostra RETRY, altrimenti il toast di un'eliminazione.
const bar = document.querySelector(".recap");
if (bar && bar.dataset.pendingSeconds !== "") showDecided(Number(bar.dataset.pendingSeconds));
else if (bar && bar.dataset.error) failed("approved", bar.dataset.error);
else if (document.querySelector(".toasts")) showDeleted();
