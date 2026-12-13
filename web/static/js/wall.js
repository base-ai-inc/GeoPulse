// GeoView wall: sound focus, enlarge, reload, full screen and keyboard shortcuts.
// Players start muted (browsers only autoplay muted video). Giving one panel the
// sound mutes the others, so only one plays audio at a time.
(function () {
  "use strict";
  const body = document.body;
  const panels = Array.from(document.querySelectorAll(".panel"));
  const frameOf = (p) => p && p.querySelector("iframe");

  // YouTube (enablejsapi=1) and Vimeo players accept postMessage commands.
  function command(panel, on) {
    const f = frameOf(panel);
    if (!f || !f.contentWindow) return;
    const kind = panel.dataset.kind || "";
    if (kind.startsWith("youtube")) {
      const send = (func, args) => f.contentWindow.postMessage(JSON.stringify({ event: "command", func, args: args || [] }), "https://www.youtube.com");
      if (on) { send("unMute"); send("setVolume", [100]); send("playVideo"); } else { send("mute"); }
    } else if (kind === "vimeo") {
      const origin = f.src.startsWith("https://vimeo.com") ? "https://vimeo.com" : "https://player.vimeo.com";
      f.contentWindow.postMessage(JSON.stringify({ method: "setVolume", value: on ? 1 : 0 }), origin);
      if (on) f.contentWindow.postMessage(JSON.stringify({ method: "play" }), origin);
    }
  }

  function soundTo(panel) {
    const already = panel && panel.classList.contains("has-sound");
    panels.forEach((p) => {
      const on = !already && p === panel;
      if (p.classList.contains("has-sound") !== on || on) command(p, on);
      p.classList.toggle("has-sound", on);
    });
  }

  function muteAll() {
    panels.forEach((p) => { if (frameOf(p)) command(p, false); p.classList.remove("has-sound"); });
  }

  function expand(panel) {
    const on = !panel.classList.contains("expanded");
    panels.forEach((p) => p.classList.remove("expanded"));
    panel.classList.toggle("expanded", on);
  }

  function reload(panel) {
    const f = frameOf(panel);
    if (f) { const src = f.src; f.src = "about:blank"; setTimeout(() => { f.src = src; }, 50); panel.classList.remove("has-sound"); }
  }

  function fullscreen() {
    if (document.fullscreenElement) document.exitFullscreen();
    else document.documentElement.requestFullscreen().catch(() => {});
  }

  function toggleLabels() {
    const off = body.classList.toggle("no-labels");
    try { localStorage.setItem("geoview.noLabels", off ? "1" : ""); } catch (e) { /* private mode */ }
  }
  try { if (localStorage.getItem("geoview.noLabels")) body.classList.add("no-labels"); } catch (e) { /* ignore */ }

  // While labels are hidden, brighten the "Show labels" button for a few seconds after
  // the mouse moves. Movement over a player is invisible to this page (it happens inside
  // the iframe), so it lights up when the pointer crosses a gap, the edge or the button.
  let idle;
  function pointerActive() {
    body.classList.add("pointer-active");
    clearTimeout(idle);
    idle = setTimeout(() => body.classList.remove("pointer-active"), 3000);
  }
  document.addEventListener("mousemove", pointerActive, { passive: true });
  document.addEventListener("mouseleave", pointerActive);

  document.addEventListener("click", (ev) => {
    const btn = ev.target.closest("[data-act]");
    if (!btn) return;
    const panel = btn.closest(".panel");
    switch (btn.dataset.act) {
      case "sound": soundTo(panel); break;
      case "expand": expand(panel); break;
      case "reload": reload(panel); break;
      case "mute-all": muteAll(); break;
      case "labels": toggleLabels(); break;
      case "fullscreen": fullscreen(); break;
    }
  });

  document.addEventListener("keydown", (ev) => {
    if (ev.ctrlKey || ev.metaKey || ev.altKey) return;
    const k = ev.key.toLowerCase();
    if (/^[1-9]$/.test(k)) {
      const p = panels[Number(k) - 1];
      if (p && p.querySelector("[data-act=sound]")) soundTo(p);
    } else if (k === "0") { muteAll(); }
    else if (k === "m") { muteAll(); }
    else if (k === "f") { fullscreen(); }
    else if (k === "l") { toggleLabels(); }
    else if (k === "escape") { panels.forEach((p) => p.classList.remove("expanded")); }
    else return;
    ev.preventDefault();
  });
})();
