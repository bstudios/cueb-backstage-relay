// Shared overlay renderer, used by the OBS overlay, the control page preview
// and the layout editor. Written conservatively (no build step, no libraries)
// so it runs on older embedded browsers too.
(function () {
  'use strict';

  var KEYS = ['title', 'page', 'line', 'scene', 'next', 'showClock', 'actClock', 'timeOfDay', 'pause', 'message', 'qr'];
  var CAPTIONS = { page: 'PAGE', showClock: 'SHOW', actClock: 'ACT', timeOfDay: 'TIME', scene: 'SCENE', next: 'NEXT', title: 'SHOW', line: 'NOW' };
  // Elements that describe where we are in the show; dimmed when contact is lost.
  var TRACKING = { title: 1, page: 1, line: 1, scene: 1, next: 1, showClock: 1, actClock: 1, timeOfDay: 1 };
  var NAMES = {
    title: 'Show title', page: 'Page number', line: 'Page message', scene: 'Scene', next: 'Next scene',
    showClock: 'Show clock', actClock: 'Act clock', timeOfDay: 'Time of day', pause: 'Paused label',
    message: 'Message banner', qr: 'QR code'
  };

  function pad(n) { return n < 10 ? '0' + n : '' + n; }

  function fmtElapsed(ms) {
    var s = Math.max(0, Math.floor(ms / 1000));
    var h = Math.floor(s / 3600), m = Math.floor((s % 3600) / 60), sec = s % 60;
    return h > 0 ? h + ':' + pad(m) + ':' + pad(sec) : m + ':' + pad(sec);
  }

  function clockMs(c, now) {
    if (!c) return 0;
    return (c.accum || 0) + (c.running ? Math.max(0, now - c.startedAt) : 0);
  }

  function rgba(hex, opacity) {
    var m = /^#([0-9a-f]{2})([0-9a-f]{2})([0-9a-f]{2})$/i.exec(hex || '');
    if (!m) return 'rgba(0,0,0,' + opacity + ')';
    return 'rgba(' + parseInt(m[1], 16) + ',' + parseInt(m[2], 16) + ',' + parseInt(m[3], 16) + ',' + opacity + ')';
  }

  function createStage(root, opts) {
    opts = opts || {};
    var editing = !!opts.editing;
    var stage = document.createElement('div');
    stage.className = 'relay-stage';
    var cover = document.createElement('div');
    cover.className = 'relay-cover';
    var coverText = document.createElement('div');
    cover.appendChild(coverText);
    stage.appendChild(cover);

    var els = {};
    KEYS.forEach(function (k) {
      var el = document.createElement('div');
      el.className = 'relay-el relay-' + k;
      var cap = document.createElement('div');
      cap.className = 'relay-cap';
      cap.textContent = CAPTIONS[k] || '';
      var txt = document.createElement('div');
      txt.className = 'relay-txt';
      el.appendChild(cap);
      el.appendChild(txt);
      var img = null;
      if (k === 'qr') {
        img = document.createElement('img');
        img.alt = '';
        el.appendChild(img);
      }
      stage.appendChild(el);
      els[k] = { el: el, cap: cap, txt: txt, img: img, text: null, size: 0, shown: null };
    });
    root.appendChild(stage);

    var snap = null, offset = 0, stale = false, layoutKey = '';

    function serverNow() { return Date.now() + offset; }

    function setText(k, text) {
      var e = els[k];
      if (e.text === text) return;
      e.text = text;
      e.txt.textContent = text;
      fit(k);
    }

    // Shrink the font until the text fits its box (down to 35% of the set size).
    function fit(k) {
      var e = els[k];
      if (!e.size) return;
      var size = e.size, min = e.size * 0.35;
      e.txt.style.fontSize = size + 'px';
      var guard = 0;
      while (size > min && guard++ < 40 &&
        (e.txt.scrollWidth > e.txt.clientWidth + 1 || e.el.scrollHeight > e.el.clientHeight + 1)) {
        size = Math.max(min, size * 0.93);
        e.txt.style.fontSize = size + 'px';
      }
    }

    function show(k, on) {
      var e = els[k];
      if (e.shown === on) return;
      e.shown = on;
      e.el.classList.toggle('relay-on', on);
    }

    function applyLayout(l) {
      stage.style.width = l.width + 'px';
      stage.style.height = l.height + 'px';
      cover.style.background = l.cover.bg;
      cover.style.color = l.cover.color;
      cover.style.fontSize = l.cover.size + 'px';
      KEYS.forEach(function (k) {
        var c = l.elements[k], e = els[k];
        if (!c) return;
        var s = e.el.style;
        s.left = c.x + 'px'; s.top = c.y + 'px'; s.width = c.w + 'px'; s.height = c.h + 'px';
        s.color = c.color;
        s.background = rgba(c.bg, c.bgOpacity);
        s.borderRadius = l.radius + 'px';
        s.textAlign = c.align;
        s.alignItems = c.align === 'left' ? 'flex-start' : c.align === 'right' ? 'flex-end' : 'center';
        s.padding = '0 ' + Math.round(Math.max(6, c.size * 0.35)) + 'px';
        e.size = c.size;
        e.cap.style.display = c.label && CAPTIONS[k] ? 'block' : 'none';
        e.cap.style.fontSize = Math.max(10, Math.round(c.size * 0.3)) + 'px';
        e.el.classList.toggle('relay-wrap', k === 'message' || k === 'line' || k === 'pause');
        fit(k);
      });
    }

    function render() {
      if (!snap) return;
      var l = snap.layout, st = snap.state, info = snap.info;
      var key = JSON.stringify(l);
      if (key !== layoutKey) { layoutKey = key; applyLayout(l); }

      setText('title', info.title || (editing ? 'Show title' : ''));
      setText('page', String(info.page));
      setText('line', info.line || '');
      setText('scene', info.sceneText || (editing ? 'Act 2 · Scene 3' : ''));
      setText('next', info.nextText || (editing ? 'Scene 4 in 2 pages' : ''));
      setText('pause', st.pauseText || 'Relay paused');
      var now = serverNow();
      var msgOn = !!st.message && (!st.messageUntil || st.messageUntil > now);
      setText('message', msgOn ? st.message : (editing ? 'Message banner' : els.message.text || ''));
      coverText.textContent = st.pauseText || 'Relay paused';
      if (els.qr.img && (st.qr || editing) && !els.qr.img.getAttribute('src')) els.qr.img.src = '/qr.svg';
      tick();

      var mode = editing ? 'live' : st.mode;
      cover.classList.toggle('relay-on', mode === 'covered');
      stage.classList.toggle('relay-stale', stale && !editing);
      KEYS.forEach(function (k) {
        var c = l.elements[k];
        var on;
        if (editing) on = true;
        else if (k === 'message') on = msgOn && c.visible;
        else if (k === 'qr') on = !!st.qr;
        else if (k === 'pause') on = mode === 'paused' && c.visible;
        else on = mode === 'live' && c.visible && !!els[k].text;
        show(k, on);
        if (editing) els[k].el.classList.toggle('relay-ghost', !c.visible);
      });
    }

    // tick refreshes the clocks; cheap enough to call several times a second.
    function tick() {
      if (!snap) return;
      var now = serverNow(), st = snap.state;
      setText('showClock', fmtElapsed(clockMs(st.showClock, now)));
      setText('actClock', fmtElapsed(clockMs(st.actClock, now)));
      var d = new Date(now);
      setText('timeOfDay', pad(d.getHours()) + ':' + pad(d.getMinutes()) + ':' + pad(d.getSeconds()));
      if (!editing && st.message && st.messageUntil && st.messageUntil <= now && els.message.shown) show('message', false);
    }

    return {
      el: stage,
      update: function (s) {
        snap = s;
        if (typeof s.now === 'number') offset = s.now - Date.now();
        render();
      },
      setStale: function (v) { if (stale !== v) { stale = v; render(); } },
      tick: tick,
      // scaleTo fits the canvas inside a box of w x h, keeping its shape.
      scaleTo: function (w, h) {
        if (!snap) return 1;
        var sc = Math.min(w / snap.layout.width, h / snap.layout.height);
        stage.style.transform = 'scale(' + sc + ')';
        return sc;
      }
    };
  }

  // connect keeps a live snapshot flowing: Server-Sent Events, a watchdog that
  // reconnects a silent stream, and plain polling as a fallback.
  function connect(onSnap, onStale) {
    var es = null, lastSeen = 0, lastTry = 0, build = null, stale = false, reloadAt = 0;

    function seen() {
      lastSeen = Date.now();
      if (stale) { stale = false; onStale(false); }
    }
    function handle(s) {
      if (build && s.build !== build && Date.now() - reloadAt > 15000) {
        // The app was updated or restarted: reload to pick up any new page code.
        reloadAt = Date.now();
        try { sessionStorage.setItem('relayReload', String(reloadAt)); } catch (e) {}
        location.reload();
        return;
      }
      build = s.build;
      seen();
      onSnap(s);
    }
    function open() {
      lastTry = Date.now();
      if (es) { try { es.close(); } catch (e) {} }
      try {
        es = new EventSource('/events');
        es.addEventListener('state', function (ev) { try { handle(JSON.parse(ev.data)); } catch (e) {} });
        es.addEventListener('ping', seen);
      } catch (e) { es = null; }
    }
    function poll() {
      var x = new XMLHttpRequest();
      x.open('GET', '/api/state');
      x.timeout = 3000;
      x.onload = function () { if (x.status === 200) { try { handle(JSON.parse(x.responseText)); } catch (e) {} } };
      x.send();
    }
    try { reloadAt = Number(sessionStorage.getItem('relayReload')) || 0; } catch (e) {}
    open();
    setInterval(function () {
      var quiet = Date.now() - lastSeen;
      if (quiet > 8000) {
        if (!stale) { stale = true; onStale(true); }
        if (Date.now() - lastTry > 2000) { open(); poll(); }
      }
    }, 1000);
  }

  function send(address, args) {
    return fetch('/api/cmd', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ address: address, args: args || [] })
    }).then(function (r) {
      if (!r.ok) return r.text().then(function (t) { throw new Error(t.trim() || 'Request failed'); });
      return r.json();
    });
  }

  window.Relay = { KEYS: KEYS, NAMES: NAMES, createStage: createStage, connect: connect, send: send, fmtElapsed: fmtElapsed, clockMs: clockMs };
})();
