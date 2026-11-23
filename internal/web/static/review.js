// Azioni della guida (approva, chiedi correzione, commenta, decidi) e tastiera j/k.
// Delegazione su document: il body viene sostituito da refresh, e i listener restano.

const FIX_TEXT = "This difference is not intended: fix it.";

function showError(status, text) {
  const box = document.getElementById("error");
  box.textContent = `Action failed (${status}): ${text.trim()}`;
  box.hidden = false;
}

// send → true se il server ha risposto 2xx; altrimenti mostra il banner e restituisce false.
async function send(url, body) {
  let res;
  try {
    res = await fetch(url, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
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

// refresh ricarica la pagina corrente e ne sostituisce il body; poi mette il focus su focusId o sulla prima voce aperta.
async function refresh(focusId) {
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
  document.body.replaceWith(page.body);
  const target =
    (focusId && document.getElementById(focusId)) ||
    document.querySelector('.entry[data-state="open"]');
  target?.focus();
}

function isBlocking() {
  return new URL(location.href).searchParams.get("view") === "blocking";
}

// Dove va il focus dopo un'azione sulla voce: in Blocking la prossima aperta, altrove la stessa.
function focusAfter(entry) {
  if (!isBlocking()) return entry.id;
  const all = [...document.querySelectorAll(".entry")];
  const next = all.slice(all.indexOf(entry) + 1).find((el) => el.dataset.state === "open");
  return next ? next.id : null;
}

// sendThen disabilita il bottone mentre la richiesta è in volo, così un secondo clic non la rimanda; a successo ricarica, se fallisce il bottone torna attivo.
async function sendThen(btn, url, body, focusId) {
  btn.disabled = true;
  if (!(await send(url, body))) {
    btn.disabled = false;
    return;
  }
  refresh(focusId);
}

async function decide(btn, decision) {
  btn.disabled = true;
  if (!(await send("/api/decision", { decision }))) {
    btn.disabled = false;
    return;
  }
  const text =
    decision === "approved"
      ? "Decision recorded: approved. You can close this tab."
      : "Decision recorded: sent back. You can close this tab.";
  const p = document.createElement("p");
  p.textContent = text;
  document.querySelector("main").replaceChildren(p);
  for (const b of document.querySelectorAll('[data-action="send-back"], [data-action="open-approve"]')) {
    b.disabled = true;
  }
}

document.addEventListener("click", (e) => {
  const btn = e.target.closest?.("button[data-action]");
  if (!btn) return;
  const entry = btn.closest(".entry");
  switch (btn.dataset.action) {
    case "approve":
      sendThen(btn, "/api/approve", { key: entry.dataset.ref }, focusAfter(entry));
      break;
    case "fix":
      sendThen(btn, "/api/comments", { target: { kind: entry.dataset.kind, ref: entry.dataset.ref }, text: FIX_TEXT }, focusAfter(entry));
      break;
    case "rule":
      sendThen(btn, "/api/rules", { endpoint: btn.dataset.endpoint, path: btn.dataset.path }, null);
      break;
    case "cancel": {
      const details = btn.closest("details");
      details.querySelector("textarea").value = "";
      details.open = false;
      break;
    }
    case "open-approve":
      document.getElementById("approve-dialog").showModal();
      break;
    case "approve-round":
      // Il dialog si chiude anche in caso di errore, così il banner si vede.
      document.getElementById("approve-dialog").close();
      decide(btn, "approved");
      break;
    case "send-back":
      decide(btn, "sent_back");
      break;
  }
});

document.addEventListener("submit", (e) => {
  const form = e.target;
  if (form.dataset.action !== "comment") return;
  e.preventDefault();
  const entry = form.closest(".entry");
  const text = form.elements.text.value;
  sendThen(form.querySelector('button[type="submit"]'), "/api/comments", { target: { kind: entry.dataset.kind, ref: entry.dataset.ref }, text }, focusAfter(entry));
});

document.addEventListener("keydown", (e) => {
  if (e.key !== "j" && e.key !== "k") return;
  if (e.metaKey || e.ctrlKey || e.altKey) return;
  if (e.target instanceof Element && e.target.closest("textarea, input")) return;
  if (document.querySelector("dialog[open]")) return;
  const entries = [...document.querySelectorAll(".entry")];
  if (entries.length === 0) return;
  const cur = document.activeElement?.closest?.(".entry");
  const i = cur ? entries.indexOf(cur) : -1;
  const step = e.key === "j" ? 1 : -1;
  const next = i < 0 ? (step > 0 ? 0 : entries.length - 1) : Math.min(Math.max(i + step, 0), entries.length - 1);
  e.preventDefault();
  entries[next].focus();
});
