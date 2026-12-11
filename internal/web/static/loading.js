(function () {
  var labels = {
    "base started": "preparing before-code and traffic",
    "replay": "replaying traffic",
    "head started": "after-code started",
    "reviewer": "AI reviewer",
    "components and preview": "components and previews"
  };
  var glyphs = { done: "✓", run: "…", wait: "·", skip: "—", fail: "✗" };
  var names = { done: "done", wait: "queued", skip: "skipped", fail: "failed" };
  var list = document.getElementById("steps");
  var status = document.getElementById("status");
  var chip = document.getElementById("chip");
  var duck = document.getElementById("duck");
  var failures = 0;
  var last = [];

  function row(s) {
    var li = document.createElement("li");
    li.className = "step";
    li.dataset.state = s.state;
    var glyph = document.createElement("span");
    glyph.className = "glyph";
    glyph.textContent = glyphs[s.state];
    var label = document.createElement("span");
    label.textContent = labels[s.step] || s.step;
    var info = document.createElement("span");
    info.className = "info";
    if (s.state === "run") {
      if (s.total > 0) info.append(s.done + " / " + s.total + " ");
      var pill = document.createElement("span");
      pill.className = "pill";
      pill.textContent = "● running";
      info.append(pill);
    } else {
      info.textContent = names[s.state];
    }
    li.append(glyph, label, info);
    if (s.err) {
      var msg = document.createElement("p");
      msg.className = "step-err";
      msg.setAttribute("role", "alert");
      msg.textContent = s.err;
      li.append(msg);
    }
    if (s.state === "run" && s.total > 0) {
      var track = document.createElement("div");
      track.className = "meter";
      track.setAttribute("role", "progressbar");
      track.setAttribute("aria-label", "replaying traffic");
      track.setAttribute("aria-valuemin", "0");
      track.setAttribute("aria-valuemax", String(s.total));
      track.setAttribute("aria-valuenow", String(s.done));
      var fill = document.createElement("span");
      fill.style.width = Math.min(100, (100 * s.done) / s.total) + "%";
      track.append(fill);
      li.append(track);
    }
    return li;
  }

  function render(steps) {
    last = steps;
    list.replaceChildren.apply(list, steps.map(row));
  }

  // stopped: chip, riga di stato e anatra nello stato di errore; le righe in corso diventano errori.
  function stopped(chipText, message) {
    chip.textContent = chipText;
    chip.parentElement.classList.add("bad");
    duck.style.animationPlayState = "paused";
    status.textContent = message;
    status.classList.add("bad");
    render(last.map(function (s) {
      return s.state === "run" ? Object.assign({}, s, { state: "fail" }) : s;
    }));
  }

  // stop: il server non risponde più; il giro non va avanti.
  function stop() {
    stopped("STOPPED", "trip-sitter has stopped: run the review again");
  }

  function poll() {
    fetch("/api/progress", { cache: "no-store" })
      .then(function (res) {
        if (!res.ok) throw new Error(String(res.status));
        return res.json();
      })
      .then(function (p) {
        failures = 0;
        render(p.steps);
        if (p.ready) {
          location.replace("/");
          return;
        }
        // Un passo in errore (un backend che non parte) ferma il giro: la pagina resta con il messaggio, niente altro polling.
        if (p.steps.some(function (s) { return s.err; })) {
          stopped("FAILED", "the review did not start: see the step above");
          return;
        }
        setTimeout(poll, 300);
      })
      .catch(function () {
        failures++;
        if (failures >= 5) {
          stop();
          return;
        }
        setTimeout(poll, 500);
      });
  }

  poll();
})();
