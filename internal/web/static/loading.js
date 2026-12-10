(function () {
  var labels = {
    "base started": "base backend started",
    "replay": "replaying traffic",
    "head started": "head backend started",
    "reviewer": "AI reviewer",
    "components and preview": "components and previews"
  };
  var glyphs = { done: "✓", run: "…", wait: "·", skip: "—", fail: "✗" };
  var names = { done: "done", run: "running", wait: "queued", skip: "skipped", fail: "failed" };
  var list = document.getElementById("steps");
  var status = document.getElementById("status");
  var failures = 0;

  function row(s) {
    var li = document.createElement("li");
    li.className = "step";
    li.dataset.state = s.state;
    var glyph = document.createElement("span");
    glyph.className = "glyph";
    glyph.textContent = glyphs[s.state];
    var label = document.createElement("span");
    label.textContent = labels[s.step] || s.step;
    var meta = document.createElement("span");
    meta.textContent = s.state === "run" && s.total > 0 ? s.done + " / " + s.total : names[s.state];
    li.append(glyph, label, meta);
    if (s.state === "run" && s.total > 0) {
      var track = document.createElement("div");
      track.className = "meter";
      track.setAttribute("role", "progressbar");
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
    list.replaceChildren.apply(list, steps.map(row));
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
        setTimeout(poll, 300);
      })
      .catch(function () {
        failures++;
        if (failures >= 5) {
          status.textContent = "trip-sitter has stopped: run the review again";
          return;
        }
        setTimeout(poll, 500);
      });
  }

  poll();
})();
