// Pagina Changes: selezione delle righe (clic, shift+clic), composer per i commenti, approvazione del gruppo.
// Delegazione su document. Se una richiesta fallisce il messaggio del server va nel banner e il testo scritto resta.

// anchor è la riga da cui parte lo shift+clic: { hunk, n }.
let anchor = null;

function showError(text) {
  const box = document.querySelector(".error");
  if (!box) return;
  box.textContent = text;
  box.hidden = false;
}

// post invia il JSON; a successo restituisce true, altrimenti mostra il messaggio del server e restituisce false.
async function post(url, body) {
  let res;
  try {
    res = await fetch(url, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    });
  } catch (err) {
    showError(`Action failed: ${err.message}`);
    return false;
  }
  if (!res.ok) {
    showError(`Action failed (${res.status}): ${(await res.text()).trim()}`);
    return false;
  }
  return true;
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
    target: { kind: form.dataset.kind, ref: form.dataset.ref },
    text: form.elements.text.value,
  });
  btn.disabled = false;
  if (ok) location.reload();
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
      const ok = await post("/api/approve", { group: btn.dataset.group, round: Number(btn.dataset.round) });
      if (ok) {
        location.assign(btn.dataset.next);
        return;
      }
      btn.disabled = false;
      btn.removeAttribute("aria-busy");
      break;
    }
  }
});

document.addEventListener("submit", (e) => {
  const form = e.target;
  if (!form.dataset.kind) return;
  e.preventDefault();
  sendComposer(form);
});
