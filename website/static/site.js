// Huncrow website: zero-dependency interactive scripts.
// Auto/light/dark appearance, multilingual banner, amber dot-lattice
// hero canvas, 3D demo tilt, interactive Huncrow workbench demo, flowing Vae
// 《乌鸦》 lyrics stage with ember particles, replayable speed/memory race,
// theme gallery live painting, feature filters, and Command Palette (⌘K).
(function () {
  "use strict";

  var doc = document.documentElement;
  var data = {};
  try { data = JSON.parse(document.getElementById("site-data").textContent); } catch (e) {}
  var reduced = window.matchMedia("(prefers-reduced-motion: reduce)");

  function store(key, value) {
    try {
      if (value === undefined) return localStorage.getItem(key);
      if (value === null) localStorage.removeItem(key); else localStorage.setItem(key, value);
    } catch (e) { return null; }
  }
  function $(sel, root) { return (root || document).querySelector(sel); }
  function $$(sel, root) { return Array.prototype.slice.call((root || document).querySelectorAll(sel)); }
  function clamp(x, a, b) { return Math.max(a, Math.min(b, x)); }
  function fill(str, map) {
    return String(str || "").replace(/\{(\w+)\}/g, function (_, k) { return map && map[k] != null ? map[k] : ""; });
  }
  function escHtml(s) {
    return String(s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");
  }

  // ---------------------------------------------------------------- toasts

  var toastStack = $("[data-toasts]");
  function toast(text) {
    if (!toastStack || !text) return;
    var el = document.createElement("div");
    el.className = "toast-item";
    el.innerHTML = '<i class="toast-dot"></i><span></span>';
    el.lastChild.textContent = text;
    toastStack.appendChild(el);
    setTimeout(function () {
      el.classList.add("out");
      setTimeout(function () { el.remove(); }, 240);
    }, 2200);
  }

  // ---------------------------------------------------------------- segmented sliding pill

  function updateSegPill(seg) {
    if (!seg) return;
    var active = seg.querySelector('[aria-checked="true"], [aria-selected="true"], [aria-current]');
    if (!active || !active.offsetWidth) return;
    seg.style.setProperty("--px", active.offsetLeft + "px");
    seg.style.setProperty("--pw", active.offsetWidth + "px");
    seg.classList.add("has-pill");
  }
  function refreshAllSegs() { $$(".seg").forEach(updateSegPill); }
  window.addEventListener("resize", refreshAllSegs, { passive: true });
  requestAnimationFrame(refreshAllSegs);

  // ---------------------------------------------------------------- appearance (auto / light / dark)

  var themeColors = { light: "#f4f2ed", dark: "#0f1012" };
  var systemDark = window.matchMedia("(prefers-color-scheme: dark)");
  var themeListeners = [];

  function isDarkNow() {
    var attr = doc.getAttribute("data-theme");
    return attr === "dark" || (attr !== "light" && systemDark.matches);
  }
  function applyTheme(mode) {
    if (mode === "light" || mode === "dark") doc.setAttribute("data-theme", mode);
    else doc.removeAttribute("data-theme");
    $$("[data-theme-set]").forEach(function (b) {
      b.setAttribute("aria-checked", String(b.getAttribute("data-theme-set") === (mode || "auto")));
    });
    var dark = isDarkNow();
    $$('meta[name="theme-color"]').forEach(function (m) {
      if (mode === "light" || mode === "dark") m.setAttribute("content", themeColors[dark ? "dark" : "light"]);
      else m.setAttribute("content", m.media.indexOf("dark") >= 0 ? themeColors.dark : themeColors.light);
    });
    $$(".theme-switch").forEach(updateSegPill);
    themeListeners.forEach(function (fn) { fn(dark); });
  }
  applyTheme(store("huncrow-theme"));
  if (systemDark.addEventListener) {
    systemDark.addEventListener("change", function () {
      if (!doc.getAttribute("data-theme")) themeListeners.forEach(function (fn) { fn(isDarkNow()); });
    });
  }
  $$("[data-theme-set]").forEach(function (b) {
    b.addEventListener("click", function () {
      var mode = b.getAttribute("data-theme-set");
      store("huncrow-theme", mode === "auto" ? null : mode);
      applyTheme(mode);
    });
  });

  // ---------------------------------------------------------------- language pick & banner

  $$("[data-lang-pick]").forEach(function (a) {
    a.addEventListener("click", function () {
      store("huncrow-lang", a.getAttribute("data-lang-pick"));
    });
  });

  (function langBanner() {
    var pref = doc.getAttribute("data-pref-lang");
    if (!pref || pref === data.lang || !data.banner || !data.banner[pref]) return;
    if (store("huncrow-lang") === data.lang || store("huncrow-lang-dismissed") === pref) return;
    var alt = document.querySelector('link[rel="alternate"][hreflang="' + pref + '"]');
    var bar = $(".langbanner");
    if (!alt || !bar) return;
    var info = data.banner[pref];
    $(".langbanner-text", bar).textContent = info.text;
    var go = $(".langbanner-go", bar);
    go.textContent = info.go;
    go.href = new URL(alt.href).pathname;
    go.addEventListener("click", function () { store("huncrow-lang", pref); });
    $(".langbanner-close", bar).addEventListener("click", function () {
      store("huncrow-lang-dismissed", pref);
      bar.hidden = true;
    });
    bar.hidden = false;
  })();

  // ---------------------------------------------------------------- menus, scroll, spy, spotlight, reveal

  function closeDetails(except) {
    $$("details.lang[open], details.menu[open]").forEach(function (d) { if (d !== except) d.open = false; });
  }
  document.addEventListener("click", function (e) {
    var inside = e.target.closest && e.target.closest("details.lang, details.menu");
    closeDetails(inside);
    if (e.target.closest && e.target.closest(".menu-panel a")) closeDetails();
  });
  document.addEventListener("keydown", function (e) {
    if (e.key !== "Escape") return;
    var open = $("details.lang[open], details.menu[open]");
    if (open) { open.open = false; open.querySelector("summary").focus(); }
  });

  var nav = $(".nav");
  var progressBar = $("[data-scroll-progress]");
  var backTop = $("[data-back-top]");
  var spyLinks = $$("[data-spy]");
  var spySections = spyLinks.map(function (a) { return document.getElementById(a.getAttribute("data-spy")); }).filter(Boolean);
  var demoEl = $("[data-demo]");

  function onScroll() {
    var y = window.scrollY || 0;
    if (nav) {
      nav.classList.toggle("scrolled", y > 2);
      nav.style.setProperty("--nav-glass", clamp(y / 56, 0, 1).toFixed(4));
    }
    if (progressBar) {
      var max = Math.max(1, doc.scrollHeight - window.innerHeight);
      progressBar.style.setProperty("--scroll-p", clamp(y / max, 0, 1).toFixed(4));
    }
    if (backTop) backTop.hidden = y < 520;
    if (spySections.length) {
      var activeId = "";
      var line = y + 160;
      spySections.forEach(function (sec) { if (sec.offsetTop <= line) activeId = sec.id; });
      spyLinks.forEach(function (a) { a.classList.toggle("spy", a.getAttribute("data-spy") === activeId); });
    }
    if (demoEl && !reduced.matches) {
      var r = demoEl.getBoundingClientRect();
      var vh = window.innerHeight || 800;
      var t = clamp((r.top - vh * 0.22) / (vh * 0.55), 0, 1);
      demoEl.style.setProperty("--tilt", (t * t).toFixed(3));
    }
  }
  window.addEventListener("scroll", onScroll, { passive: true });
  onScroll();
  if (backTop) {
    backTop.addEventListener("click", function () {
      window.scrollTo({ top: 0, behavior: reduced.matches ? "auto" : "smooth" });
    });
  }

  // Reveal on scroll
  var reveals = $$(".reveal");
  if ("IntersectionObserver" in window && !reduced.matches) {
    var io = new IntersectionObserver(function (entries) {
      entries.forEach(function (en) {
        if (en.isIntersecting) { en.target.classList.add("in"); io.unobserve(en.target); }
      });
    }, { rootMargin: "0px 0px -8% 0px", threshold: 0.05 });
    reveals.forEach(function (el) { io.observe(el); });
  } else {
    reveals.forEach(function (el) { el.classList.add("in"); });
  }

  // Spotlight glow following pointer
  $$(".spot").forEach(function (card) {
    card.addEventListener("pointermove", function (e) {
      var r = card.getBoundingClientRect();
      card.style.setProperty("--mx", (e.clientX - r.left) + "px");
      card.style.setProperty("--my", (e.clientY - r.top) + "px");
    });
  });

  // ---------------------------------------------------------------- OS detection & copy buttons

  var ua = navigator.userAgent || "";
  var os = /Mac|iPhone|iPad/i.test(ua) ? "macos" : /Win/i.test(ua) ? "windows" : /Linux/i.test(ua) ? "linux" : "";
  if (os) doc.setAttribute("data-os", os);
  var isMac = os === "macos";
  $$("[data-pal-kbd]").forEach(function (el) { el.textContent = isMac ? "⌘K" : "Ctrl K"; });
  $$("[data-omni-kbd]").forEach(function (el) { el.textContent = isMac ? "⌘P" : "Ctrl P"; });

  if (os && data.cta && data.cta[os] && data.downloads) {
    var assetKey = os === "macos" ? "mac_arm64" : os === "windows" ? "win_setup" : "linux_deb";
    var dl = data.downloads[assetKey];
    $$("[data-dl-cta]").forEach(function (a) {
      var lbl = $("[data-dl-label]", a);
      if (lbl) lbl.textContent = data.cta[os];
      if (os === "linux" && data.linuxPage) a.href = data.linuxPage;
      else if (dl && dl.url) a.href = dl.url;
    });
    var meta = $("[data-dl-meta]");
    if (meta && data.labels && data.labels[assetKey]) {
      meta.textContent = data.labels[assetKey] + (dl && dl.size ? " (" + dl.size + ")" : "");
    }
  }

  $$("[data-copy]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      var text = btn.getAttribute("data-copy");
      if (navigator.clipboard && navigator.clipboard.writeText) {
        navigator.clipboard.writeText(text).then(function () {
          btn.classList.add("done");
          toast((data.copy && data.copy.copied) || "Copied");
          setTimeout(function () { btn.classList.remove("done"); }, 1600);
        });
      }
    });
  });

  // 404 locale adapter
  (function notFoundLocale() {
    var el = $("#notfound-data");
    if (!el) return;
    try {
      var map = JSON.parse(el.textContent);
      var p = location.pathname.toLowerCase();
      var code = p.indexOf("/zh-hans/") >= 0 ? "zh-Hans" : p.indexOf("/zh-hant/") >= 0 ? "zh-Hant" : "en";
      var nf = map[code];
      if (!nf) return;
      $('[data-nf="title"]').textContent = nf.title;
      $('[data-nf="text"]').textContent = nf.text;
      var home = $('[data-nf="home"]');
      home.textContent = nf.home;
      home.href = nf.href;
    } catch (e) {}
  })();

  // ---------------------------------------------------------------- Command Palette (⌘K / Ctrl K)

  (function palette() {
    var dlg = $("[data-pal]");
    if (!dlg) return;
    var input = $("[data-pal-input]", dlg);
    var list = $("[data-pal-list]", dlg);
    var empty = $("[data-pal-empty]", dlg);
    var items = $$('[role="option"]', list);
    var sel = 0;

    function visibleItems() { return items.filter(function (li) { return !li.hidden; }); }
    function highlight(idx) {
      var vis = visibleItems();
      items.forEach(function (li) { li.setAttribute("aria-selected", "false"); });
      if (!vis.length) { empty.hidden = false; return; }
      empty.hidden = true;
      sel = (idx + vis.length) % vis.length;
      vis[sel].setAttribute("aria-selected", "true");
      vis[sel].scrollIntoView({ block: "nearest" });
    }
    function filter() {
      var q = input.value.trim().toLowerCase();
      items.forEach(function (li) {
        li.hidden = q && li.textContent.toLowerCase().indexOf(q) < 0;
      });
      highlight(0);
    }
    function run(li) {
      if (!li) return;
      dlg.close();
      var th = li.getAttribute("data-pal-theme");
      if (th) {
        store("huncrow-theme", th === "auto" ? null : th);
        applyTheme(th);
        toast(data.theme && data.theme[th] ? data.theme[th] : th);
        return;
      }
      var lp = li.getAttribute("data-lang-pick");
      if (lp) store("huncrow-lang", lp);
      var href = li.getAttribute("data-href");
      if (href) {
        if (href.indexOf("http") === 0) window.open(href, "_blank", "noopener");
        else location.href = href;
      }
    }
    function open() {
      input.value = "";
      filter();
      if (dlg.showModal) dlg.showModal();
      input.focus();
    }
    $$("[data-palette]").forEach(function (b) { b.addEventListener("click", open); });
    input.addEventListener("input", filter);
    input.addEventListener("keydown", function (e) {
      if (e.key === "ArrowDown") { e.preventDefault(); highlight(sel + 1); }
      else if (e.key === "ArrowUp") { e.preventDefault(); highlight(sel - 1); }
      else if (e.key === "Enter") { e.preventDefault(); run(visibleItems()[sel]); }
    });
    list.addEventListener("click", function (e) {
      var li = e.target.closest('[role="option"]');
      if (li) run(li);
    });
    dlg.addEventListener("click", function (e) { if (e.target === dlg) dlg.close(); });
    document.addEventListener("keydown", function (e) {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        if (dlg.open) dlg.close(); else open();
      }
    });
  })();

  // ---------------------------------------------------------------- Hero Amber Dot Lattice Canvas

  (function heroField() {
    var canvas = $("[data-field]");
    var hero = $(".hero");
    if (!canvas || !hero) return;
    var ctx = canvas.getContext("2d");
    if (!ctx) return;

    var spacing = 26, dotR = 1.35;
    var w = 0, h = 0, dpr = 1, cols = 0, rows = 0, ox = 0, oy = 0;
    var trail = [], rings = [], hover = null;
    var t0 = performance.now(), last = t0, drift = 0, raf = 0, active = true;
    var inkRGB = [143, 139, 131], glowRGB = [242, 169, 59], restAlpha = 0.22;

    function syncColors() {
      var dark = isDarkNow();
      inkRGB = dark ? [164, 161, 154] : [143, 139, 131];
      restAlpha = dark ? 0.22 : 0.24;
    }
    syncColors();
    themeListeners.push(function () { syncColors(); draw(performance.now()); });

    function resize() {
      var r = hero.getBoundingClientRect();
      w = Math.max(1, Math.floor(r.width));
      h = Math.max(1, Math.floor(r.height));
      dpr = Math.min(window.devicePixelRatio || 1, 2);
      canvas.width = Math.floor(w * dpr);
      canvas.height = Math.floor(h * dpr);
      cols = Math.ceil(w / spacing) + 1;
      rows = Math.ceil(h / spacing) + 1;
      ox = (w - cols * spacing) / 2;
      oy = (h - rows * spacing) / 2;
      draw(performance.now());
    }
    function hash(x, y) {
      var v = Math.sin(x * 127.1 + y * 311.7) * 43758.5453;
      return v - Math.floor(v);
    }
    function draw(now) {
      var sec = (now - t0) / 1000;
      if (!reduced.matches) drift += Math.min((now - last) / 1000, 0.08);
      last = now;
      trail = trail.filter(function (m) { return sec - m.at < 1.25; });
      rings = rings.filter(function (r) { return sec - r.at < 1.65; });
      if (hover && sec - hover.at > 1.2) hover = null;

      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      ctx.clearRect(0, 0, w, h);

      var marks = trail.map(function (m) {
        var age = sec - m.at, fade = 1 - age / 1.25;
        return { x: m.x, y: m.y, w: m.f * fade * fade, r: 44 + 48 * age };
      });
      if (hover) {
        var hf = 1 - (sec - hover.at) / 1.2;
        marks.push({ x: hover.x, y: hover.y, w: 0.55 * hf * hf, r: 78 });
      }
      var aRings = rings.map(function (r) {
        var age = sec - r.at, fade = 1 - age / 1.65;
        return { x: r.x, y: r.y, rad: age * 400, spread: 18 + 36 * age, f: fade * fade };
      });

      for (var gy = 0; gy < rows; gy++) {
        var hy = oy + (gy + 0.5) * spacing;
        for (var gx = 0; gx < cols; gx++) {
          var hx = ox + (gx + 0.5) * spacing;
          var seed = hash(gx + 31, gy + 31);
          var wave = Math.sin(hx / 210 + drift * 0.35) * Math.cos(hy / 210 - drift * 0.25);
          var x = hx + Math.cos(wave * 5 + seed * 6) * 2.4;
          var y = hy + Math.sin(wave * 5 + seed * 6) * 2.4;
          var lit = 0;
          for (var i = 0; i < marks.length; i++) {
            var m = marks[i], dx = x - m.x, dy = y - m.y, d2 = dx * dx + dy * dy;
            if (d2 < m.r * m.r) {
              var k = 1 - Math.sqrt(d2) / m.r;
              lit = Math.max(lit, k * k * m.w);
            }
          }
          for (var j = 0; j < aRings.length; j++) {
            var rg = aRings[j], dist = Math.hypot(x - rg.x, y - rg.y), diff = Math.abs(dist - rg.rad);
            if (diff < rg.spread) {
              var rk = 1 - diff / rg.spread;
              lit = Math.max(lit, rk * rg.f * 0.9);
            }
          }
          var mix = clamp(lit, 0, 1);
          var rC = Math.round(inkRGB[0] + (glowRGB[0] - inkRGB[0]) * mix);
          var gC = Math.round(inkRGB[1] + (glowRGB[1] - inkRGB[1]) * mix);
          var bC = Math.round(inkRGB[2] + (glowRGB[2] - inkRGB[2]) * mix);
          var alpha = restAlpha + mix * 0.68;
          var rad = dotR + mix * 1.9;
          ctx.fillStyle = "rgba(" + rC + "," + gC + "," + bC + "," + alpha.toFixed(3) + ")";
          ctx.beginPath();
          ctx.arc(x, y, rad, 0, 6.2832);
          ctx.fill();
        }
      }
      if (active && !reduced.matches) raf = requestAnimationFrame(draw);
    }

    hero.addEventListener("pointermove", function (e) {
      var r = hero.getBoundingClientRect();
      var x = e.clientX - r.left, y = e.clientY - r.top;
      var sec = (performance.now() - t0) / 1000;
      hover = { x: x, y: y, at: sec };
      trail.push({ x: x, y: y, at: sec, f: 0.72 });
      if (trail.length > 26) trail.shift();
    }, { passive: true });
    hero.addEventListener("click", function (e) {
      if (e.target.closest("a, button, input, .win")) return;
      var r = hero.getBoundingClientRect();
      rings.push({ x: e.clientX - r.left, y: e.clientY - r.top, at: (performance.now() - t0) / 1000 });
    });

    resize();
    window.addEventListener("resize", resize, { passive: true });
    if ("IntersectionObserver" in window) {
      new IntersectionObserver(function (ens) {
        active = ens[0].isIntersecting;
        if (active && !reduced.matches) { cancelAnimationFrame(raf); raf = requestAnimationFrame(draw); }
      }).observe(hero);
    }
    if (!reduced.matches) raf = requestAnimationFrame(draw);
  })();

  // ---------------------------------------------------------------- Flowing Lyrics Stage (许嵩《乌鸦》)

  (function lyricsStage() {
    var stage = $("[data-lyrics]");
    if (!stage) return;
    var rows = $$("[data-lyric-idx]", stage);
    var toggleBtn = $("[data-lyrics-toggle]", stage);
    var marquee = $("[data-lyrics-marquee]", stage);
    if (marquee && rows.length) {
      var sel = data.lang === "en" ? ".lyric-sub" : ".lyric-main";
      var phrases = rows.map(function (el) {
        var node = el.querySelector(sel) || el.querySelector(".lyric-main");
        return node ? node.textContent.trim() : "";
      }).filter(Boolean);
      if (phrases.length) {
        function buildTrack(sep, reverse) {
          var grp = '<div class="marquee-group">' + phrases.map(function (p) {
            return "<span>" + escHtml(p) + "</span><i>" + sep + "</i>";
          }).join("") + "</div>";
          return '<div class="marquee-track' + (reverse ? " reverse" : "") + '">' + grp + grp + "</div>";
        }
        marquee.innerHTML = buildTrack("·", false) + buildTrack("✦", true);
      }
    }
    var idx = 0, paused = false, timer = 0;

    function activate(next) {
      idx = (next + rows.length) % rows.length;
      rows.forEach(function (el, i) {
        el.classList.remove("active");
        if (i === idx) {
          void el.offsetWidth; // restart progress bar animation
          el.classList.add("active");
        }
      });
    }
    function schedule() {
      clearInterval(timer);
      if (paused || reduced.matches) return;
      timer = setInterval(function () { activate(idx + 1); }, 3200);
    }
    rows.forEach(function (el, i) {
      el.addEventListener("click", function () { activate(i); schedule(); });
      el.addEventListener("keydown", function (e) {
        if (e.key === "Enter" || e.key === " ") { e.preventDefault(); activate(i); schedule(); }
      });
    });
    if (toggleBtn) {
      toggleBtn.addEventListener("click", function () {
        paused = !paused;
        stage.classList.toggle("paused", paused);
        toggleBtn.setAttribute("aria-pressed", String(paused));
        var lbl = paused ? (data.lyrics && data.lyrics.play) : (data.lyrics && data.lyrics.pause);
        if (lbl) { toggleBtn.setAttribute("aria-label", lbl); toggleBtn.title = lbl; }
        schedule();
      });
    }
    schedule();

    // Floating warm amber embers canvas
    var canvas = $("[data-embers]", stage);
    if (!canvas || reduced.matches) return;
    var ctx = canvas.getContext("2d");
    if (!ctx) return;
    var cw = 0, ch = 0, dpr = 1, embers = [], running = true, eraf = 0;

    function initEmbers() {
      var r = stage.getBoundingClientRect();
      cw = Math.max(1, r.width); ch = Math.max(1, r.height);
      dpr = Math.min(window.devicePixelRatio || 1, 2);
      canvas.width = Math.floor(cw * dpr); canvas.height = Math.floor(ch * dpr);
      embers = [];
      var count = Math.min(34, Math.max(14, Math.floor(cw / 34)));
      for (var i = 0; i < count; i++) {
        embers.push({
          x: Math.random() * cw,
          y: Math.random() * ch,
          vx: (Math.random() - 0.5) * 0.28,
          vy: -0.25 - Math.random() * 0.55,
          r: 1.1 + Math.random() * 2.2,
          a: 0.15 + Math.random() * 0.55,
          phase: Math.random() * 6.28
        });
      }
    }
    function tickEmbers() {
      if (!running) return;
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      ctx.clearRect(0, 0, cw, ch);
      if (!paused) {
        for (var i = 0; i < embers.length; i++) {
          var p = embers[i];
          p.phase += 0.02;
          p.x += p.vx + Math.sin(p.phase) * 0.22;
          p.y += p.vy;
          if (p.y < -10) { p.y = ch + 10; p.x = Math.random() * cw; }
          if (p.x < -10) p.x = cw + 10;
          if (p.x > cw + 10) p.x = -10;
        }
      }
      for (var j = 0; j < embers.length; j++) {
        var e = embers[j];
        var glow = e.a * (0.65 + 0.35 * Math.sin(e.phase * 1.5));
        ctx.fillStyle = "rgba(242, 169, 59, " + glow.toFixed(3) + ")";
        ctx.beginPath();
        ctx.arc(e.x, e.y, e.r, 0, 6.2832);
        ctx.fill();
      }
      eraf = requestAnimationFrame(tickEmbers);
    }
    initEmbers();
    window.addEventListener("resize", initEmbers, { passive: true });
    if ("IntersectionObserver" in window) {
      new IntersectionObserver(function (ens) {
        running = ens[0].isIntersecting;
        if (running) { cancelAnimationFrame(eraf); eraf = requestAnimationFrame(tickEmbers); }
      }).observe(stage);
    }
    eraf = requestAnimationFrame(tickEmbers);
  })();

  // ---------------------------------------------------------------- Stat Counters & Speed/Memory Race

  (function speedRace() {
    var nums = $$("[data-count]");
    function animateCount(el) {
      var raw = el.getAttribute("data-count") || "";
      var num = parseInt(raw, 10);
      var suffix = raw.replace(/^\d+/, "");
      if (isNaN(num) || reduced.matches) { el.textContent = raw; return; }
      var start = performance.now(), dur = 900;
      function step(now) {
        var t = clamp((now - start) / dur, 0, 1);
        var ease = 1 - Math.pow(1 - t, 3);
        el.textContent = Math.round(num * ease) + suffix;
        if (t < 1) requestAnimationFrame(step);
      }
      requestAnimationFrame(step);
    }
    if (nums.length && "IntersectionObserver" in window) {
      var cio = new IntersectionObserver(function (ens) {
        ens.forEach(function (en) {
          if (en.isIntersecting) { animateCount(en.target); cio.unobserve(en.target); }
        });
      }, { threshold: 0.3 });
      nums.forEach(function (el) { cio.observe(el); });
    }

    var race = $("[data-race]");
    if (!race) return;
    var rows = $$("[data-race-bar]", race);
    var replayBtn = $("[data-race-replay]", race);
    var btnLbl = $("[data-race-btn-label]", race);
    var racing = false;

    function runRace() {
      if (racing) return;
      racing = true;
      if (btnLbl && data.perf) btnLbl.textContent = data.perf.running;
      var start = performance.now();
      var totalDur = reduced.matches ? 10 : 1750;

      function frame(now) {
        var elapsed = now - start;
        var allDone = true;
        rows.forEach(function (row) {
          var target = parseFloat(row.getAttribute("data-target"));
          var max = parseFloat(row.getAttribute("data-max"));
          var unit = row.getAttribute("data-unit");
          var fillEl = $(".race-fill", row);
          var valEl = $("[data-race-val]", row);
          // Proportional duration: Huncrow finishes in ~160ms while heavy editors crawl!
          var itemDur = Math.max(150, (target / max) * totalDur);
          var p = clamp(elapsed / itemDur, 0, 1);
          var eased = 1 - Math.pow(1 - p, 2.4);
          var cur = Math.round(target * eased);
          var pct = Math.max(3.5, (cur / max) * 100);
          if (fillEl) fillEl.style.setProperty("--pct", pct.toFixed(1) + "%");
          if (valEl) valEl.textContent = cur.toLocaleString("en-US") + " " + unit;
          if (p < 1) allDone = false;
        });
        if (!allDone) {
          requestAnimationFrame(frame);
        } else {
          racing = false;
          if (btnLbl && data.perf) btnLbl.textContent = data.perf.replay;
        }
      }
      requestAnimationFrame(frame);
    }

    if (replayBtn) replayBtn.addEventListener("click", runRace);
    if ("IntersectionObserver" in window) {
      var rio = new IntersectionObserver(function (ens) {
        if (ens[0].isIntersecting) { runRace(); rio.unobserve(race); }
      }, { threshold: 0.25 });
      rio.observe(race);
    }
  })();

  // ---------------------------------------------------------------- screenshots tour & lightbox

  function tabs(list, onSelect) {
    var items = $$('[role="tab"]', list);
    function select(i, focus) {
      items.forEach(function (t, j) {
        t.setAttribute("aria-selected", String(i === j));
        t.tabIndex = i === j ? 0 : -1;
      });
      updateSegPill(list);
      if (focus) items[i].focus();
      onSelect(i);
    }
    items.forEach(function (t, i) {
      t.addEventListener("click", function () { select(i, false); list.dispatchEvent(new CustomEvent("picked")); });
    });
    list.addEventListener("keydown", function (e) {
      var i = items.indexOf(document.activeElement);
      if (i < 0) return;
      var n = { ArrowRight: i + 1, ArrowLeft: i - 1, Home: 0, End: items.length - 1 }[e.key];
      if (n === undefined) return;
      e.preventDefault();
      select((n + items.length) % items.length, true);
      list.dispatchEvent(new CustomEvent("picked"));
    });
    requestAnimationFrame(function () { updateSegPill(list); });
    return {
      select: select,
      count: items.length,
      current: function () { return items.findIndex(function (t) { return t.getAttribute("aria-selected") === "true"; }); },
    };
  }

  (function tour() {
    var root = $(".tour");
    if (!root) return;
    var shots = $$(".shot", root);
    var list = $(".tour-tabs", root);
    var ms = 7000;
    root.style.setProperty("--tour-ms", ms + "ms");
    shots.forEach(function (s, i) {
      if (i) s.setAttribute("aria-hidden", "true");
      var img = s.querySelector("img"), frame = s.querySelector(".shot-frame");
      if (img && frame) {
        if (img.complete && img.naturalWidth > 0) frame.classList.remove("loading");
        else img.addEventListener("load", function () { frame.classList.remove("loading"); }, { once: true });
      }
    });
    var t = tabs(list, function (i) {
      shots.forEach(function (s, j) {
        s.classList.toggle("on", i === j);
        if (i === j) s.removeAttribute("aria-hidden"); else s.setAttribute("aria-hidden", "true");
      });
      if (shots[i + 1]) { var img = shots[i + 1].querySelector("img"); if (img) img.loading = "eager"; }
    });
    function step(delta) {
      t.select((t.current() + delta + t.count) % t.count, false);
      list.dispatchEvent(new CustomEvent("picked"));
    }
    var prevBtn = $("[data-tour-prev]", root), nextBtn = $("[data-tour-next]", root);
    if (prevBtn) prevBtn.addEventListener("click", function () { step(-1); });
    if (nextBtn) nextBtn.addEventListener("click", function () { step(1); });

    if (reduced.matches) return;
    var timer = null, visible = false, hover = false, stopped = false;
    function schedule() {
      clearTimeout(timer);
      root.classList.remove("playing");
      if (stopped || !visible || hover || document.hidden) { root.classList.toggle("paused", !stopped); return; }
      root.classList.remove("paused");
      void root.offsetWidth;
      root.classList.add("playing");
      timer = setTimeout(function () { t.select((t.current() + 1) % t.count, false); schedule(); }, ms);
    }
    list.addEventListener("picked", function () { stopped = true; schedule(); root.classList.remove("paused"); });
    var stage = $(".tour-stage", root);
    stage.addEventListener("pointerenter", function () { hover = true; schedule(); });
    stage.addEventListener("pointerleave", function () { hover = false; schedule(); });
    document.addEventListener("visibilitychange", schedule);
    if ("IntersectionObserver" in window) {
      new IntersectionObserver(function (e) { visible = e[0].isIntersecting; schedule(); }, { threshold: 0.35 }).observe(stage);
    }
  })();

  (function lightbox() {
    var dlg = $("[data-lightbox]");
    if (!dlg || typeof dlg.showModal !== "function") return;
    var img = dlg.querySelector("img");
    var imgs = $$("[data-zoom]");
    var cur = 0;
    function show(idx) {
      cur = (idx + imgs.length) % imgs.length;
      var z = imgs[cur];
      img.src = (z.getAttribute("srcset") || "").split(",").pop().trim().split(" ")[0] || z.src;
      img.alt = z.alt;
    }
    imgs.forEach(function (z, idx) {
      z.tabIndex = 0;
      z.setAttribute("role", "button");
      function open() { show(idx); dlg.showModal(); }
      z.addEventListener("click", open);
      z.addEventListener("keydown", function (e) { if (e.key === "Enter" || e.key === " ") { e.preventDefault(); open(); } });
    });
    var prev = $("[data-lb-prev]", dlg), next = $("[data-lb-next]", dlg);
    if (prev) prev.addEventListener("click", function (e) { e.stopPropagation(); show(cur - 1); });
    if (next) next.addEventListener("click", function (e) { e.stopPropagation(); show(cur + 1); });
    dlg.addEventListener("keydown", function (e) {
      if (e.key === "ArrowLeft") { e.preventDefault(); show(cur - 1); }
      else if (e.key === "ArrowRight") { e.preventDefault(); show(cur + 1); }
    });
    dlg.addEventListener("click", function (e) { if (e.target === dlg || e.target === img) dlg.close(); });
  })();

  // ---------------------------------------------------------------- Feature Category Filters

  (function featureFilters() {
    var bar = $("[data-feat-filters]");
    var grid = $("[data-feat-grid]");
    if (!bar || !grid) return;
    var tabs = $$('[role="tab"]', bar);
    var cards = $$(".feat", grid);

    tabs.forEach(function (tab) {
      tab.addEventListener("click", function () {
        var key = tab.getAttribute("data-filter");
        tabs.forEach(function (t) {
          var on = t === tab;
          t.setAttribute("aria-selected", String(on));
          t.tabIndex = on ? 0 : -1;
        });
        updateSegPill(bar);
        cards.forEach(function (c) {
          var show = key === "all" || c.getAttribute("data-cat") === key;
          c.classList.toggle("is-hidden", !show);
          c.classList.remove("pop-in");
          if (show) { void c.offsetWidth; c.classList.add("pop-in"); }
        });
      });
    });
  })();

  // ---------------------------------------------------------------- Interactive Huncrow Workbench Demo

  (function workbenchDemo() {
    var root = $("[data-demo]");
    if (!root || !data.demo) return;
    var dm = data.demo;
    var win = $("[data-win]", root);
    var iconTpl = $("[data-icons]", root);

    function getIcon(name) {
      if (!iconTpl) return "";
      var s = iconTpl.content.querySelector('[data-i="' + name + '"]');
      return s ? s.innerHTML : "";
    }
    function getFileIcon(name) {
      if (!iconTpl) return "";
      var s = iconTpl.content.querySelector('[data-fi="' + name + '"]');
      return s ? s.outerHTML : "";
    }

    // Virtual files in Huncrow workspace
    var FILES = {
      "internal/app/workbench.go": {
        name: "workbench.go", icon: "go", lang: "Go",
        blame: ["Licoy · 2h ago", "Licoy · 2h ago", "Licoy · 1d ago", "Licoy · 3h ago", "Licoy · 3h ago", "Licoy · 3h ago", "Licoy · 3h ago", "Licoy · 1h ago", "Licoy · 1h ago", "Licoy · 1h ago", "Licoy · 1h ago", "Licoy · 1h ago", "Licoy · 20m ago", "Licoy · 20m ago", "Licoy · 20m ago", "Licoy · 5m ago", "Licoy · 5m ago", "Licoy · 5m ago", "Licoy · 5m ago"],
        lines: [
          "package app",
          "",
          "// Package app is Huncrow's pure-native UI workbench.",
          "// Eager to open your files in milliseconds.",
          "type Workbench struct {",
          "    mode       theme.Mode      // Auto, Light or Dark",
          "    leftOpen   bool            // Files / Search / Git panel",
          "    bottomOpen bool            // Terminal / Problems / Output",
          "    splitOpen  bool            // Side-by-side split editor",
          "    lsp        lspState        // gopls, pyright, rust-analyzer",
          "    git        gitState        // Diff, Blame & 6-lane graph",
          "}",
          "",
          "// New creates a workbench ready in ~42 ms with ~80 MB RAM.",
          "func New(opts Options) *Workbench {",
          "    w := &Workbench{leftOpen: true, mode: theme.ModeSystem}",
          "    w.initThemes() // 17 built-in palettes + VS Code import",
          "    return w",
          "}"
        ],
        symbols: [
          { name: "Workbench", kind: "struct", line: 5 },
          { name: "New", kind: "func", line: 15 }
        ],
        hover: {
          line: 15,
          sig: "func New(opts Options) *Workbench",
          doc: "Initializes Huncrow's native workbench without Electron or WebView. Loads settings.json, 17 color themes, and keybindings in under 42 ms.",
          source: "gopls v0.18 · 0.4 ms"
        },
        diag: { line: 16, msg: "hint: theme.ModeSystem follows OS light/dark automatically" }
      },
      "internal/theme/theme.go": {
        name: "theme.go", icon: "go", lang: "Go",
        blame: ["Licoy · 1d ago", "Licoy · 1d ago", "Licoy · 1d ago", "Licoy · 1d ago", "Licoy · 1d ago", "Licoy · 1d ago", "Licoy · 1d ago", "Licoy · 1d ago", "Licoy · 1d ago", "Licoy · 1d ago", "Licoy · 1d ago", "Licoy · 1d ago", "Licoy · 1d ago", "Licoy · 1d ago", "Licoy · 1d ago"],
        lines: [
          "package theme",
          "",
          "// Brand is Huncrow's signature amber accent across both palettes.",
          "var Brand = ui.Hex(\"#F2A93B\")",
          "",
          "var Light = Palette{",
          "    Base:   ui.Hex(\"#fcfbf8\"), Chrome: ui.Hex(\"#f4f2ed\"),",
          "    Text:   ui.Hex(\"#1d1c1a\"), Accent: Brand,",
          "    Added:  ui.Hex(\"#2f9e44\"), Deleted: ui.Hex(\"#d9443a\"),",
          "}",
          "var Dark = Palette{",
          "    Dark:   true,",
          "    Base:   ui.Hex(\"#141517\"), Chrome: ui.Hex(\"#0f1012\"),",
          "    Text:   ui.Hex(\"#e5e3de\"), Accent: Brand,",
          "}"
        ],
        symbols: [
          { name: "Brand", kind: "var", line: 4 },
          { name: "Light", kind: "var", line: 6 },
          { name: "Dark", kind: "var", line: 11 }
        ]
      },
      "internal/lsp/registry.go": {
        name: "registry.go", icon: "go", lang: "Go",
        blame: ["Licoy · 4h ago", "Licoy · 4h ago", "Licoy · 4h ago", "Licoy · 4h ago", "Licoy · 4h ago", "Licoy · 4h ago", "Licoy · 4h ago", "Licoy · 4h ago", "Licoy · 4h ago", "Licoy · 4h ago", "Licoy · 4h ago", "Licoy · 4h ago"],
        lines: [
          "package lsp",
          "",
          "// Builtin returns Huncrow's preconfigured language servers.",
          "func Builtin() []ServerSpec {",
          "    return []ServerSpec{",
          "        {Name: \"gopls\", Languages: []string{\"go\"}},",
          "        {Name: \"typescript-language-server\", Languages: []string{\"ts\", \"js\"}},",
          "        {Name: \"pyright\", Languages: []string{\"python\"}},",
          "        {Name: \"rust-analyzer\", Languages: []string{\"rust\"}},",
          "        {Name: \"clangd\", Languages: []string{\"c\", \"cpp\"}},",
          "    }",
          "}"
        ],
        symbols: [{ name: "Builtin", kind: "func", line: 4 }]
      },
      "main.go": {
        name: "main.go", icon: "go", lang: "Go",
        blame: ["Licoy · 2d ago", "Licoy · 2d ago", "Licoy · 2d ago", "Licoy · 2d ago", "Licoy · 2d ago", "Licoy · 2d ago", "Licoy · 2d ago", "Licoy · 2d ago", "Licoy · 2d ago", "Licoy · 2d ago", "Licoy · 2d ago"],
        lines: [
          "package main",
          "",
          "func main() {",
          "    fonts.Register() // Embedded JetBrains Mono",
          "    mygo.App.WhenReady(func() {",
          "        wb := app.New(app.Options{UserData: userData()})",
          "        win := mygo.NewWindow(mygo.WindowOptions{",
          "            Title: \"Huncrow\", Width: 1280, Height: 800,",
          "        })",
          "        wb.Attach(win)",
          "    })",
          "}"
        ],
        symbols: [{ name: "main", kind: "func", line: 3 }]
      },
      "README.md": {
        name: "README.md", icon: "markdown", lang: "Markdown",
        blame: ["Licoy · 1d ago", "Licoy · 1d ago", "Licoy · 1d ago", "Licoy · 1d ago", "Licoy · 1d ago", "Licoy · 1d ago", "Licoy · 1d ago", "Licoy · 1d ago", "Licoy · 1d ago", "Licoy · 1d ago", "Licoy · 1d ago"],
        lines: [
          "# Huncrow",
          "",
          "> 一只饥饿的乌鸦，想快点打开你的文件进行充饥。",
          "",
          "## Why Huncrow?",
          "- **42 ms** cold launch — zero Electron, zero WebView.",
          "- **80 MB** typical baseline memory footprint.",
          "- **Full IDE power**: LSP, Git graph, split panes, native terminal.",
          "",
          "> 当我又降落这里 / 穿行在蛮荒森林 / 但想到你 就不会勉强合群",
          "> —— 许嵩《乌鸦》"
        ],
        symbols: [{ name: "Why Huncrow?", kind: "heading", line: 5 }]
      },
      "mygo.json": {
        name: "mygo.json", icon: "json", lang: "JSON",
        blame: ["Licoy · 3h ago", "Licoy · 3h ago", "Licoy · 3h ago", "Licoy · 3h ago", "Licoy · 3h ago", "Licoy · 3h ago", "Licoy · 3h ago", "Licoy · 3h ago", "Licoy · 3h ago", "Licoy · 3h ago"],
        lines: [
          "{",
          "  \"name\": \"Huncrow\",",
          "  \"identifier\": \"com.huncrow.app\",",
          "  \"version\": \"" + (data.version || "0.0.1") + "\",",
          "  \"icon\": \"resources/icon.png\",",
          "  \"i18n\": { \"dir\": \"locales\", \"source\": \"en\" },",
          "  \"macos\": { \"minimumSystemVersion\": \"13.0\" },",
          "  \"linux\": { \"webview\": false, \"formats\": [\"deb\", \"rpm\"] }",
          "}"
        ],
        symbols: []
      }
    };

    var DIFF_DATA = {
      "internal/app/workbench.go": [
        { t: "ctx", ln: 13, s: "// New creates a workbench ready in ~42 ms with ~80 MB RAM." },
        { t: "ctx", ln: 14, s: "func New(opts Options) *Workbench {" },
        { t: "del", ln: 15, s: "-   w := &Workbench{leftOpen: true, mode: theme.ModeDark}" },
        { t: "add", ln: 15, s: "+   w := &Workbench{leftOpen: true, mode: theme.ModeSystem}" },
        { t: "add", ln: 16, s: "+   w.initThemes() // 17 built-in palettes + VS Code import" },
        { t: "ctx", ln: 17, s: "    return w" },
        { t: "ctx", ln: 18, s: "}" }
      ],
      "internal/lsp/registry.go": [
        { t: "ctx", ln: 4, s: "func Builtin() []ServerSpec {" },
        { t: "ctx", ln: 5, s: "    return []ServerSpec{" },
        { t: "add", ln: 6, s: "+       {Name: \"gopls\", Languages: []string{\"go\"}}," },
        { t: "add", ln: 7, s: "+       {Name: \"rust-analyzer\", Languages: []string{\"rust\"}}," },
        { t: "add", ln: 8, s: "+       {Name: \"pyright\", Languages: []string{\"python\"}}," },
        { t: "ctx", ln: 9, s: "    }" },
        { t: "ctx", ln: 10, s: "}" }
      ]
    };

    var state = {
      tabs: ["internal/app/workbench.go", "README.md", "internal/theme/theme.go"],
      activeFile: "internal/app/workbench.go",
      activeLine: 15,
      sideView: "files",
      splitOpen: false,
      diffFile: null,
      showBlame: false,
      wordWrap: false,
      bottomOpen: false,
      bottomTab: "terminal",
      branch: "main",
      themeId: "huncrow",
      gitFiles: [
        { path: "internal/app/workbench.go", status: "M", staged: true },
        { path: "internal/lsp/registry.go", status: "A", staged: false }
      ],
      commits: [
        { hash: "a8f31c2", msg: "feat: 6-lane git commit graph", ref: "main", lane: 0, color: "#f2a93b" },
        { hash: "7e2b91d", msg: "feat: native markdown split preview", ref: "", lane: 0, color: "#f2a93b" },
        { hash: "4c10e8a", msg: "perf: cut cold start to 42ms", ref: "fast", lane: 1, color: "#5a9ff0" },
        { hash: "1b9d4f0", msg: "feat: 17 built-in color themes", ref: "", lane: 0, color: "#4cbb5c" }
      ],
      termLines: [
        { cls: "tl-amber", txt: "Huncrow Native Terminal · PTY ready in 9 ms" },
        { cls: "tl-dim", txt: "Type 'help', 'bench', 'git status', or 'crow'" }
      ]
    };

    var winToast = $("[data-win-toast]", root);
    var toastTimer = 0;
    function showWinToast(msg) {
      if (!winToast) return;
      winToast.textContent = msg;
      winToast.hidden = false;
      clearTimeout(toastTimer);
      toastTimer = setTimeout(function () { winToast.hidden = true; }, 2200);
    }

    // Syntax highlighter (lightweight tokenizer using Huncrow syntax classes)
    function highlightLine(text, lang) {
      var s = escHtml(text);
      if (lang === "Markdown") {
        if (/^#/.test(text)) return '<span class="sk">' + s + "</span>";
        if (/^&gt;/.test(s)) return '<span class="ss">' + s + "</span>";
        return s.replace(/\*\*([^*]+)\*\*/g, '<span class="sk">**$1**</span>');
      }
      if (lang === "JSON") {
        return s
          .replace(/(&quot;[^&]+&quot;)(?=\s*:)/g, '<span class="sf">$1</span>')
          .replace(/(:\s*)(&quot;[^&]*&quot;)/g, '$1<span class="ss">$2</span>')
          .replace(/\b(true|false|null)\b/g, '<span class="sk">$1</span>');
      }
      // Go / code syntax
      var cIdx = s.indexOf("//");
      var codePart = cIdx >= 0 ? s.slice(0, cIdx) : s;
      var commentPart = cIdx >= 0 ? '<span class="sc">' + s.slice(cIdx) + "</span>" : "";
      // Protect strings first
      var strs = [];
      codePart = codePart.replace(/&quot;[^&]*&quot;/g, function (m) {
        strs.push('<span class="ss">' + m + "</span>");
        return "\x00S" + (strs.length - 1) + "\x00";
      });
      codePart = codePart
        .replace(/\b(package|type|struct|func|return|var|const|if|else|for|range|import)\b/g, '<span class="sk">$1</span>')
        .replace(/\b(Workbench|Options|Palette|ServerSpec|Mode|string|bool|int)\b/g, '<span class="st">$1</span>')
        .replace(/\b(New|Builtin|Hex|Register|WhenReady|NewWindow|Attach|initThemes)\b/g, '<span class="sf sym-hover">$1</span>')
        .replace(/\b(\d+)\b/g, '<span class="sn">$1</span>');
      codePart = codePart.replace(/\x00S(\d+)\x00/g, function (_, i) { return strs[+i]; });
      return codePart + commentPart;
    }

    // Apply any of the built-in themes to the demo workbench
    function applyDemoTheme(id, notify) {
      var themes = data.themes || [];
      var th = themes.find(function (x) { return x.id === id; }) || themes[0];
      if (!th) return;
      state.themeId = th.id;
      var dark = isDarkNow();
      var pal = (dark || !th.light) ? th.dark : th.light;
      var vars = {
        "--w-base": pal.base, "--w-chrome": pal.chrome, "--w-elev": pal.elev, "--w-line": pal.line,
        "--w-text": pal.text, "--w-text2": pal.text2, "--w-text3": pal.text3,
        "--w-accent": pal.accent, "--w-accent-text": pal.accentText,
        "--w-kw": pal.kw, "--w-fn": pal.fn, "--w-ty": pal.ty,
        "--w-str": pal.str, "--w-num": pal.num, "--w-cm": pal.cm
      };
      Object.keys(vars).forEach(function (k) { win.style.setProperty(k, vars[k]); });
      var sw = $("[data-st-swatch]", root);
      var nm = $("[data-st-theme-name]", root);
      if (sw) sw.style.background = pal.accent;
      if (nm) nm.textContent = th.name;
      $$("[data-pick-theme]").forEach(function (btn) {
        btn.classList.toggle("on", btn.getAttribute("data-pick-theme") === th.id);
      });
      renderThemePicker();
      if (notify) {
        var msg = fill(data.themeToast || "Theme: {name}", { name: th.name });
        showWinToast(msg);
        toast(msg);
      }
    }
    themeListeners.push(function () { applyDemoTheme(state.themeId, false); });

    // Renderers
    function renderTabs() {
      var wrap = $("[data-demo-tabs]", root);
      if (!wrap) return;
      wrap.innerHTML = state.tabs.map(function (p) {
        var f = FILES[p];
        var on = p === state.activeFile && !state.diffFile;
        return '<div class="ctab' + (on ? " on" : "") + '" data-tab-file="' + escHtml(p) + '">' +
          getFileIcon(f.icon) + "<span>" + escHtml(f.name) + "</span>" +
          (state.tabs.length > 1 ? '<button type="button" class="ctab-x" data-close-tab="' + escHtml(p) + '" aria-label="Close">' + getIcon("x") + "</button>" : "") +
          "</div>";
      }).join("") + (state.diffFile ? '<div class="ctab on">' + getIcon("file-diff") + "<span>" + escHtml(FILES[state.diffFile].name) + " (diff)</span></div>" : "");
    }

    function renderPathBar() {
      var bar = $("[data-path-bar]", root);
      if (!bar) return;
      var p = state.diffFile || state.activeFile;
      var parts = ["huncrow"].concat(p.split("/"));
      bar.innerHTML = parts.map(function (seg, i) {
        return (i ? getIcon("chevron-right") : "") + (i === parts.length - 1 ? "<strong>" + escHtml(seg) + "</strong>" : "<span>" + escHtml(seg) + "</span>");
      }).join("");
    }

    function renderCodeInto(container, path, isDiff) {
      var f = FILES[path];
      if (!f) return;
      if (isDiff && DIFF_DATA[path]) {
        container.innerHTML = '<div class="code-view">' + DIFF_DATA[path].map(function (row) {
          var cls = row.t === "add" ? " diff-add" : row.t === "del" ? " diff-del" : "";
          return '<div class="code-line' + cls + '"><span class="ln">' + row.ln + '</span><span class="lc">' + highlightLine(row.s, f.lang) + "</span></div>";
        }).join("") + "</div>";
        return;
      }
      var cls = "code-view" + (state.showBlame ? " show-blame" : "") + (state.wordWrap ? " wrap" : "");
      container.innerHTML = '<div class="' + cls + '">' + f.lines.map(function (line, i) {
        var ln = i + 1;
        var act = (path === state.activeFile && ln === state.activeLine) ? " active" : "";
        var blame = (f.blame && f.blame[i]) || "Licoy · 1d ago";
        var html = highlightLine(line, f.lang);
        if (f.diag && f.diag.line === ln) {
          html = '<span class="diag-warn" title="' + escHtml(f.diag.msg) + '">' + html + "</span>";
        }
        return '<div class="code-line' + act + '" data-line="' + ln + '">' +
          '<span class="ln">' + ln + "</span>" +
          '<span class="blame-tag">' + escHtml(blame) + "</span>" +
          '<span class="lc">' + (html || " ") + "</span></div>";
      }).join("") + "</div>";
    }

    function renderMarkdownPreview(container) {
      container.innerHTML =
        '<div class="md-preview">' +
        '<h1>Huncrow</h1>' +
        '<blockquote>一只饥饿的乌鸦，想快点打开你的文件进行充饥。</blockquote>' +
        '<h2>Native Performance</h2>' +
        '<table><thead><tr><th>Metric</th><th>Huncrow</th><th>Electron</th></tr></thead>' +
        '<tbody><tr><td>Cold Start</td><td><strong>42 ms</strong></td><td>1,280 ms</td></tr>' +
        '<tr><td>Baseline RAM</td><td><strong>80 MB</strong></td><td>620 MB</td></tr>' +
        '<tr><td>WebView</td><td><strong>None (Pure Go)</strong></td><td>Chromium</td></tr></tbody></table>' +
        '<blockquote>当我又降落这里 / 穿行在蛮荒森林 / 但想到你 就不会勉强合群<br>—— 许嵩《乌鸦》</blockquote>' +
        '</div>';
    }

    function renderEditor() {
      var prim = $("[data-editor-primary]", root);
      var sec = $("[data-editor-secondary]", root);
      var hoverEl = $("[data-lsp-hover]", root);
      var curPath = state.diffFile || state.activeFile;
      var codeHost = $("[data-code-view]", prim);
      if (!codeHost) {
        prim.innerHTML = '<div data-code-view></div><div class="lsp-hover" data-lsp-hover hidden></div>';
        codeHost = $("[data-code-view]", prim);
        hoverEl = $("[data-lsp-hover]", prim);
      }
      renderCodeInto(codeHost, curPath, !!state.diffFile);

      // Update status bar
      var f = FILES[curPath];
      var curEl = $("[data-st-cursor]", root);
      var langEl = $("[data-st-lang]", root);
      if (curEl) curEl.textContent = fill(dm.status_ln, { line: state.activeLine, col: 14 });
      if (langEl && f) langEl.textContent = f.lang;

      // Secondary split pane
      if (state.splitOpen && !state.diffFile) {
        sec.hidden = false;
        if (state.activeFile === "README.md") renderMarkdownPreview(sec);
        else renderCodeInto(sec, state.activeFile === "internal/theme/theme.go" ? "internal/app/workbench.go" : "internal/theme/theme.go", false);
      } else {
        sec.hidden = true;
      }

      // Update hover card visibility
      if (hoverEl) {
        if (!state.diffFile && f && f.hover && state.activeLine === f.hover.line && state.showHover) {
          hoverEl.innerHTML = "<code>" + escHtml(f.hover.sig) + "</code><p>" + escHtml(f.hover.doc) + '</p><span class="lsp-badge">' + getIcon("circle-check") + " " + escHtml(f.hover.source) + "</span>";
          hoverEl.hidden = false;
        } else {
          hoverEl.hidden = true;
        }
      }

      // Update file tree highlight
      $$("[data-open-file]", root).forEach(function (b) {
        b.classList.toggle("on", b.getAttribute("data-open-file") === state.activeFile);
      });
      $("[data-toggle-split]", root).classList.toggle("on", state.splitOpen);
      $("[data-toggle-blame]", root).classList.toggle("on", state.showBlame);
      $("[data-toggle-wrap]", root).classList.toggle("on", state.wordWrap);
      renderTabs();
      renderPathBar();
    }

    function openFile(path, line, opts) {
      if (!FILES[path]) return;
      state.diffFile = null;
      if (state.tabs.indexOf(path) < 0) state.tabs.push(path);
      state.activeFile = path;
      state.activeLine = line || 1;
      state.showHover = !!(opts && opts.hover);
      win.classList.remove("side-open");
      renderEditor();
    }

    function setSideView(view) {
      state.sideView = view;
      $$("[data-rail]", root).forEach(function (b) {
        var on = b.getAttribute("data-rail") === view;
        b.classList.toggle("on", on);
        b.setAttribute("aria-pressed", String(on));
      });
      $$("[data-side-view]", root).forEach(function (p) {
        p.hidden = p.getAttribute("data-side-view") !== view;
      });
      if (window.innerWidth <= 620) win.classList.add("side-open");
      if (view === "search") {
        var si = $("[data-search-input]", root);
        if (si) { runSearch(si.value || "Huncrow"); si.focus(); }
      } else if (view === "git") {
        renderGit();
      } else if (view === "themes") {
        renderThemePicker();
      }
    }

    // Search logic
    function runSearch(query) {
      var input = $("[data-search-input]", root);
      var meta = $("[data-search-meta]", root);
      var box = $("[data-search-results]", root);
      if (!box) return;
      if (input && input.value !== query) input.value = query;
      var q = (query || "").trim();
      if (!q) { meta.textContent = ""; box.innerHTML = ""; return; }
      var caseSens = $("[data-search-case]", root).classList.contains("on");
      var isRegex = $("[data-search-regex]", root).classList.contains("on");
      var re;
      try {
        re = new RegExp(isRegex ? q : q.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"), caseSens ? "g" : "gi");
      } catch (e) {
        meta.textContent = "Invalid regex"; box.innerHTML = ""; return;
      }
      var html = "", total = 0, fileCount = 0;
      Object.keys(FILES).forEach(function (path) {
        var f = FILES[path], hits = [];
        f.lines.forEach(function (line, i) {
          re.lastIndex = 0;
          if (re.test(line)) {
            re.lastIndex = 0;
            var marked = escHtml(line).replace(re, function (m) { return "<mark>" + m + "</mark>"; });
            hits.push('<button type="button" class="sr-hit" data-jump-file="' + escHtml(path) + '" data-jump-line="' + (i + 1) + '"><span class="sr-ln">' + (i + 1) + '</span><span class="sr-txt">' + marked + "</span></button>");
            total++;
          }
        });
        if (hits.length) {
          fileCount++;
          html += '<div class="sr-file">' + getFileIcon(f.icon) + "<span>" + escHtml(f.name) + "</span></div>" + hits.join("");
        }
      });
      meta.textContent = total ? fill(dm.search_hits, { n: total, f: fileCount }) : dm.search_none;
      box.innerHTML = html;
    }

    // Git panel + SVG 6-lane commit graph
    function renderGit() {
      var list = $("[data-git-list]", root);
      var graph = $("[data-git-graph]", root);
      var badge = $("[data-git-badge]", root);
      var dirtyStar = $("[data-branch-dirty]", root);
      if (badge) {
        badge.textContent = String(state.gitFiles.length);
        badge.hidden = state.gitFiles.length === 0;
      }
      if (dirtyStar) dirtyStar.hidden = state.gitFiles.length === 0;
      if (list) {
        if (!state.gitFiles.length) {
          list.innerHTML = '<p class="side-note">' + escHtml(dm.git_clean) + "</p>";
        } else {
          var staged = state.gitFiles.filter(function (g) { return g.staged; });
          var unstaged = state.gitFiles.filter(function (g) { return !g.staged; });
          var html = "";
          function groupHtml(title, arr) {
            if (!arr.length) return "";
            return '<div class="git-group-lbl">' + escHtml(title) + " (" + arr.length + ")</div>" + arr.map(function (g) {
              var f = FILES[g.path];
              return '<div class="git-row" data-diff-file="' + escHtml(g.path) + '">' +
                '<button type="button" class="git-chk' + (g.staged ? " on" : "") + '" data-stage-path="' + escHtml(g.path) + '" aria-label="Stage">' + (g.staged ? getIcon("check") : "") + "</button>" +
                getFileIcon(f.icon) + '<span class="git-fn">' + escHtml(f.name) + '</span><span class="git-st ' + g.status + '">' + g.status + "</span></div>";
            }).join("");
          }
          html += groupHtml(dm.git_staged, staged) + groupHtml(dm.git_changes, unstaged);
          list.innerHTML = html;
        }
      }
      if (graph) {
        graph.innerHTML = state.commits.map(function (c, i) {
          var x = 8 + c.lane * 12;
          var svg = '<svg class="gg-svg" viewBox="0 0 34 24">' +
            '<line x1="8" y1="0" x2="8" y2="24" stroke="#f2a93b" stroke-width="1.7" opacity="0.7"/>' +
            (c.lane === 1 ? '<path d="M8 0 C8 12, 20 12, 20 24" fill="none" stroke="#5a9ff0" stroke-width="1.7"/>' : "") +
            '<circle cx="' + x + '" cy="12" r="4" fill="' + c.color + '"/>' +
            (i === 0 ? '<circle cx="' + x + '" cy="12" r="6.5" fill="none" stroke="' + c.color + '" stroke-width="1.2" opacity="0.6"/>' : "") +
            "</svg>";
          return '<div class="gg-row">' + svg + '<span class="gg-msg">' + escHtml(c.msg) + "</span>" +
            (c.ref ? '<span class="gg-ref">' + escHtml(c.ref) + "</span>" : "") + "</div>";
        }).join("");
      }
    }

    // Theme Picker inside Demo Sidebar
    function renderThemePicker() {
      var box = $("[data-demo-theme-list]", root);
      if (!box) return;
      box.innerHTML = (data.themes || []).map(function (th) {
        var d = th.dark;
        return '<button type="button" class="tp-item' + (th.id === state.themeId ? " on" : "") + '" data-demo-pick-theme="' + escHtml(th.id) + '">' +
          '<span class="tp-dots"><i style="background:' + d.base + '"></i><i style="background:' + d.accent + '"></i><i style="background:' + d.fn + '"></i></span>' +
          "<span>" + escHtml(th.name) + "</span></button>";
      }).join("");
    }

    // Bottom Panel (Terminal / Problems / Output)
    function setBottom(open, tab) {
      state.bottomOpen = open;
      if (tab) state.bottomTab = tab;
      $("[data-bottom-panel]", root).hidden = !open;
      $("[data-rail-term]", root).classList.toggle("on", open);
      $("[data-rail-term]", root).setAttribute("aria-pressed", String(open));
      $$("[data-bottom-tab]", root).forEach(function (b) {
        b.classList.toggle("on", b.getAttribute("data-bottom-tab") === state.bottomTab);
      });
      $$("[data-bottom-view]", root).forEach(function (v) {
        v.hidden = v.getAttribute("data-bottom-view") !== state.bottomTab;
      });
      if (open && state.bottomTab === "terminal") renderTerminal();
      if (open && state.bottomTab === "problems") renderProblems();
      if (open && state.bottomTab === "output") renderOutput();
    }

    function renderTerminal() {
      var log = $("[data-term-log]", root);
      if (!log) return;
      log.innerHTML = state.termLines.map(function (l) {
        return '<div class="' + (l.cls || "") + '">' + escHtml(l.txt) + "</div>";
      }).join("");
      log.parentElement.scrollTop = log.parentElement.scrollHeight;
    }

    function runTermCmd(raw) {
      var cmd = (raw || "").trim();
      if (!cmd) return;
      state.termLines.push({ cls: "tl-blue", txt: "❯ " + cmd });
      var c = cmd.toLowerCase();
      if (c === "clear") {
        state.termLines = [];
      } else if (c === "help") {
        state.termLines.push(
          { cls: "tl-amber", txt: "Commands: help · bench · crow · ls · git status · git log · go test ./... · clear" }
        );
      } else if (c === "bench") {
        state.termLines.push(
          { cls: "tl-ok", txt: "Cold startup:  42 ms   (Electron avg: 1,280 ms — 30× faster)" },
          { cls: "tl-ok", txt: "Resident RAM:  80 MB   (Electron avg:   620 MB — 8× lighter)" },
          { cls: "tl-dim", txt: "Renderer:      MyGo pure-native GPU pipeline (zero WebView)" }
        );
      } else if (c === "crow") {
        state.termLines.push(
          { cls: "tl-amber", txt: "  /\\_/\\   Huncrow" },
          { cls: "tl-amber", txt: " ( o.o )  当我又降落这里 · 穿行在蛮荒森林" },
          { cls: "tl-amber", txt: "  > </> <  但想到你 就不会勉强合群 —— 许嵩《乌鸦》" }
        );
      } else if (c === "ls") {
        state.termLines.push({ cls: "", txt: Object.keys(FILES).join("   ") });
      } else if (c === "git status") {
        state.termLines.push({ cls: "tl-amber", txt: "On branch " + state.branch });
        if (!state.gitFiles.length) state.termLines.push({ cls: "tl-ok", txt: "nothing to commit, working tree clean" });
        else state.gitFiles.forEach(function (g) {
          state.termLines.push({ cls: g.staged ? "tl-ok" : "tl-dim", txt: "  " + g.status + "  " + g.path + (g.staged ? " (staged)" : "") });
        });
      } else if (c === "git log") {
        state.commits.forEach(function (cm) {
          state.termLines.push({ cls: "", txt: cm.hash + " " + cm.msg + (cm.ref ? " (" + cm.ref + ")" : "") });
        });
      } else if (c.indexOf("go test") === 0) {
        state.termLines.push(
          { cls: "tl-ok", txt: "ok  github.com/Licoy/huncrow/internal/search   0.018s" },
          { cls: "tl-ok", txt: "ok  github.com/Licoy/huncrow/internal/gitx     0.031s" },
          { cls: "tl-ok", txt: "ok  github.com/Licoy/huncrow/internal/lsp      0.022s" }
        );
      } else {
        state.termLines.push({ cls: "tl-dim", txt: "huncrow-sh: command executed (" + cmd + ") — try 'help', 'bench', or 'crow'" });
      }
      renderTerminal();
    }

    function renderProblems() {
      var box = $("[data-problems-list]", root);
      if (!box) return;
      box.innerHTML = '<button type="button" class="prob-row" data-jump-file="internal/app/workbench.go" data-jump-line="16">' +
        getIcon("triangle-alert") + '<span>hint: theme.ModeSystem follows OS light/dark automatically</span><span class="prob-loc">workbench.go:16</span></button>';
    }

    function renderOutput() {
      var box = $("[data-output-log]", root);
      if (!box) return;
      box.innerHTML =
        '<div class="tl-dim">[16:40:01.004] huncrow: native window ready in 42 ms (80.4 MB RSS)</div>' +
        '<div class="tl-ok">[16:40:01.022] lsp/gopls: attached workspace /huncrow (v0.18.1, 18 ms)</div>' +
        '<div class="tl-blue">[16:40:01.029] search: indexed 148 files in 7 ms</div>' +
        '<div class="tl-amber">[16:40:01.031] gitx: loaded branch ' + escHtml(state.branch) + ' & 6-lane commit graph</div>';
    }

    // Omnibar Controller
    var omniOverlay = $("[data-omni-overlay]", root);
    var omniInput = $("[data-omni-input]", root);
    var omniList = $("[data-omni-list]", root);
    var omniItems = [], omniSel = 0;

    function openOmnibar(prefix) {
      omniOverlay.hidden = false;
      omniInput.value = prefix || "";
      renderOmnibar();
      omniInput.focus();
    }
    function closeOmnibar() { omniOverlay.hidden = true; }

    function renderOmnibar() {
      var q = omniInput.value;
      var list = [];
      $$("[data-omni-prefix]", root).forEach(function (b) {
        var pr = b.getAttribute("data-omni-prefix");
        b.classList.toggle("on", pr ? q.indexOf(pr) === 0 : !/^[>@:]/.test(q));
      });
      if (q.indexOf(">") === 0) {
        var cq = q.slice(1).trim().toLowerCase();
        var cmds = [
          { icon: "columns-2", title: dm.split_toggle, detail: "View", run: function () { state.splitOpen = !state.splitOpen; renderEditor(); } },
          { icon: "terminal", title: dm.rail_terminal, detail: "Panel", run: function () { setBottom(true, "terminal"); } },
          { icon: "history", title: dm.blame_toggle, detail: "Git", run: function () { state.showBlame = !state.showBlame; renderEditor(); } },
          { icon: "eye", title: dm.md_preview, detail: "Markdown", run: function () { state.splitOpen = true; openFile("README.md", 1); } },
          { icon: "palette", title: "Theme: Tokyo Night", detail: "Appearance", run: function () { applyDemoTheme("tokyo-night", true); } },
          { icon: "zap", title: "Run Speed Benchmark in Terminal", detail: "Terminal", run: function () { setBottom(true, "terminal"); runTermCmd("bench"); } }
        ];
        list = cmds.filter(function (c) { return !cq || c.title.toLowerCase().indexOf(cq) >= 0; });
      } else if (q.indexOf(":") === 0) {
        var num = parseInt(q.slice(1), 10) || 1;
        var maxLn = FILES[state.activeFile].lines.length;
        var tgt = clamp(num, 1, maxLn);
        list = [{ icon: "square-code", title: "Go to line " + tgt + " / " + maxLn, detail: FILES[state.activeFile].name, run: function () { openFile(state.activeFile, tgt); } }];
      } else if (q.indexOf("@") === 0) {
        var sq = q.slice(1).trim().toLowerCase();
        var syms = FILES[state.activeFile].symbols || [];
        list = syms.filter(function (s) { return !sq || s.name.toLowerCase().indexOf(sq) >= 0; }).map(function (s) {
          return { icon: "square-function", title: s.name, detail: s.kind + " · L" + s.line, run: function () { openFile(state.activeFile, s.line, { hover: true }); } };
        });
      } else {
        var fq = q.trim().toLowerCase();
        list = Object.keys(FILES).filter(function (p) { return !fq || p.toLowerCase().indexOf(fq) >= 0; }).map(function (p) {
          return { fileIcon: FILES[p].icon, title: FILES[p].name, detail: p, run: function () { openFile(p, 1); } };
        });
      }
      omniItems = list;
      omniSel = 0;
      if (!list.length) {
        omniList.innerHTML = '<li class="omni-row">' + escHtml(dm.omni_empty) + "</li>";
        return;
      }
      omniList.innerHTML = list.map(function (it, i) {
        var ic = it.fileIcon ? getFileIcon(it.fileIcon) : getIcon(it.icon);
        return '<li class="omni-row' + (i === 0 ? " sel" : "") + '" data-omni-idx="' + i + '">' + ic + "<span>" + escHtml(it.title) + '</span><span class="omni-detail">' + escHtml(it.detail) + "</span></li>";
      }).join("");
    }

    // Event wiring inside Demo
    root.addEventListener("click", function (e) {
      var el;
      if ((el = e.target.closest("[data-open-file]"))) {
        openFile(el.getAttribute("data-open-file"), 1);
      } else if ((el = e.target.closest("[data-close-tab]"))) {
        e.stopPropagation();
        var p = el.getAttribute("data-close-tab");
        state.tabs = state.tabs.filter(function (x) { return x !== p; });
        if (state.activeFile === p && state.tabs.length) state.activeFile = state.tabs[0];
        renderEditor();
      } else if ((el = e.target.closest("[data-tab-file]"))) {
        openFile(el.getAttribute("data-tab-file"), 1);
      } else if ((el = e.target.closest("[data-rail]"))) {
        setSideView(el.getAttribute("data-rail"));
      } else if (e.target.closest("[data-rail-term]")) {
        setBottom(!state.bottomOpen, "terminal");
      } else if ((el = e.target.closest("[data-bottom-tab]"))) {
        setBottom(true, el.getAttribute("data-bottom-tab"));
      } else if (e.target.closest("[data-bottom-close]")) {
        setBottom(false);
      } else if (e.target.closest("[data-toggle-split]")) {
        state.diffFile = null;
        state.splitOpen = !state.splitOpen;
        renderEditor();
      } else if (e.target.closest("[data-toggle-blame]")) {
        state.showBlame = !state.showBlame;
        renderEditor();
      } else if (e.target.closest("[data-toggle-wrap]")) {
        state.wordWrap = !state.wordWrap;
        renderEditor();
      } else if (e.target.closest("[data-omni-open]")) {
        openOmnibar("");
      } else if (e.target === omniOverlay) {
        closeOmnibar();
      } else if ((el = e.target.closest("[data-omni-prefix]"))) {
        omniInput.value = el.getAttribute("data-omni-prefix");
        renderOmnibar();
        omniInput.focus();
      } else if ((el = e.target.closest("[data-omni-idx]"))) {
        var idx = parseInt(el.getAttribute("data-omni-idx"), 10);
        if (omniItems[idx]) { closeOmnibar(); omniItems[idx].run(); }
      } else if ((el = e.target.closest("[data-jump-file]"))) {
        openFile(el.getAttribute("data-jump-file"), parseInt(el.getAttribute("data-jump-line"), 10) || 1);
      } else if ((el = e.target.closest("[data-stage-path]"))) {
        e.stopPropagation();
        var sp = el.getAttribute("data-stage-path");
        state.gitFiles.forEach(function (g) { if (g.path === sp) g.staged = !g.staged; });
        renderGit();
      } else if ((el = e.target.closest("[data-diff-file]"))) {
        state.diffFile = el.getAttribute("data-diff-file");
        state.splitOpen = false;
        renderEditor();
      } else if ((el = e.target.closest("[data-demo-pick-theme]"))) {
        applyDemoTheme(el.getAttribute("data-demo-pick-theme"), true);
      } else if ((el = e.target.closest("[data-line]"))) {
        var ln = parseInt(el.getAttribute("data-line"), 10);
        if (el.closest("[data-editor-primary]")) {
          state.activeLine = ln;
          var curF = FILES[state.activeFile];
          state.showHover = !!(curF && curF.hover && curF.hover.line === ln);
          renderEditor();
        }
      } else if (e.target.closest("[data-st-problems]")) {
        setBottom(true, "problems");
      } else if (e.target.closest("[data-st-lsp]")) {
        setBottom(true, "output");
      } else if (e.target.closest("[data-st-theme-open]")) {
        setSideView("themes");
      } else if (e.target.closest("[data-demo-update]")) {
        showWinToast(fill(dm.up_to_date, { version: data.version || "0.0.1" }));
      } else if (e.target.closest("[data-branch-btn]")) {
        var pop = $("[data-branch-pop]", root);
        pop.hidden = !pop.hidden;
      } else if ((el = e.target.closest("[data-branch-pick]"))) {
        state.branch = el.getAttribute("data-branch-pick");
        $("[data-branch-label]", root).textContent = state.branch;
        $$("[data-branch-pick]", root).forEach(function (b) { b.classList.toggle("on", b === el); });
        $("[data-branch-pop]", root).hidden = true;
        showWinToast(fill(dm.branch_switched, { branch: state.branch }));
      } else if (e.target.closest("[data-search-case]")) {
        e.target.closest("[data-search-case]").classList.toggle("on");
        runSearch($("[data-search-input]", root).value);
      } else if (e.target.closest("[data-search-regex]")) {
        e.target.closest("[data-search-regex]").classList.toggle("on");
        runSearch($("[data-search-input]", root).value);
      }
    });

    if (omniInput) {
      omniInput.addEventListener("input", renderOmnibar);
      omniInput.addEventListener("keydown", function (e) {
        if (e.key === "Escape") { e.preventDefault(); closeOmnibar(); }
        else if (e.key === "ArrowDown" && omniItems.length) {
          e.preventDefault();
          omniSel = (omniSel + 1) % omniItems.length;
          $$(".omni-row", omniList).forEach(function (r, i) { r.classList.toggle("sel", i === omniSel); });
        } else if (e.key === "ArrowUp" && omniItems.length) {
          e.preventDefault();
          omniSel = (omniSel - 1 + omniItems.length) % omniItems.length;
          $$(".omni-row", omniList).forEach(function (r, i) { r.classList.toggle("sel", i === omniSel); });
        } else if (e.key === "Enter" && omniItems[omniSel]) {
          e.preventDefault();
          var act = omniItems[omniSel];
          closeOmnibar();
          act.run();
        }
      });
    }

    var searchIn = $("[data-search-input]", root);
    if (searchIn) searchIn.addEventListener("input", function () { runSearch(searchIn.value); });

    var gitForm = $("[data-git-form]", root);
    if (gitForm) {
      gitForm.addEventListener("submit", function (e) {
        e.preventDefault();
        var msgIn = $("[data-git-msg]", gitForm);
        var staged = state.gitFiles.filter(function (g) { return g.staged; });
        var msg = (msgIn.value || "").trim() || "feat: update native workbench";
        if (!staged.length && state.gitFiles.length) {
          state.gitFiles.forEach(function (g) { g.staged = true; });
        }
        if (!state.gitFiles.length) { showWinToast(dm.git_clean); return; }
        var hash = Math.random().toString(16).slice(2, 9);
        state.commits.unshift({ hash: hash, msg: msg, ref: state.branch, lane: 0, color: "#f2a93b" });
        state.gitFiles = state.gitFiles.filter(function (g) { return !g.staged; });
        state.diffFile = null;
        msgIn.value = "";
        renderGit();
        renderEditor();
        showWinToast(fill(dm.git_committed, { hash: hash, branch: state.branch }));
      });
    }

    var termForm = $("[data-term-form]", root);
    if (termForm) {
      termForm.addEventListener("submit", function (e) {
        e.preventDefault();
        var tin = $("[data-term-input]", termForm);
        runTermCmd(tin.value);
        tin.value = "";
      });
    }

    // Preset Pills below demo
    var presetBar = $("[data-demo-presets]");
    if (presetBar) {
      presetBar.addEventListener("click", function (e) {
        var btn = e.target.closest("[data-preset]");
        if (!btn) return;
        $$("[data-preset]", presetBar).forEach(function (b) { b.classList.toggle("on", b === btn); });
        var key = btn.getAttribute("data-preset");
        closeOmnibar();
        if (key === "code") {
          setBottom(false); setSideView("files"); state.splitOpen = false; state.showBlame = false;
          openFile("internal/app/workbench.go", 15, { hover: true });
        } else if (key === "omnibar") {
          openOmnibar(">");
        } else if (key === "git") {
          setBottom(false); setSideView("git");
          state.diffFile = state.gitFiles.length ? state.gitFiles[0].path : "internal/app/workbench.go";
          state.splitOpen = false;
          renderEditor();
        } else if (key === "markdown") {
          setBottom(false); setSideView("files"); state.splitOpen = true;
          openFile("README.md", 1);
        } else if (key === "search") {
          setBottom(false); setSideView("search"); runSearch("Huncrow");
        } else if (key === "terminal") {
          setBottom(true, "terminal"); runTermCmd("bench");
        } else if (key === "split") {
          setBottom(false); setSideView("files"); state.splitOpen = true;
          openFile("internal/app/workbench.go", 15);
        } else if (key === "themes") {
          setSideView("themes");
        }
      });
    }

    // Connect Theme Gallery cards in #themes section to live Demo Window
    $$("[data-pick-theme]").forEach(function (btn) {
      btn.addEventListener("click", function () {
        applyDemoTheme(btn.getAttribute("data-pick-theme"), true);
      });
    });

    // Initial render
    applyDemoTheme("huncrow", false);
    renderGit();
    openFile("internal/app/workbench.go", 15, { hover: true });
  })();
})();
