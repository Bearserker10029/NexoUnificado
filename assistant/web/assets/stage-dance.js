/* Baile del asistente: boton flotante para que el modelo baile con musica.
   Reproduce animaciones .vrma (solo modelos VRM) y .vmd (modelos MMD nativo o
   retargeting en vivo sobre modelos VRM), del servidor o un archivo local, y
   una musica elegida por el usuario. Todo ocurre en el navegador: ningun
   archivo se sube al servidor. El modelo recibe eventos nexo-dance* (ver configure.mjs). */
(function () {
  'use strict';
  if (window.__nexoDanceUi) { return; }
  window.__nexoDanceUi = true;

  var DANCE_BASE = '/airi/stage/nexo/dances/';
  var MAX_DANCES = 8;
  var DANCE_NAMES = { 1: 'Disco', 2: 'Hip hop', 3: 'Wave dance', 4: 'Breakdance' };
  var DANCE_FORMATS = ['vrma', 'vmd'];
  var st = {
    dancing: false, customDance: null, customName: '', customKind: '',
    serverPromise: null, music: null, musicName: '',
    audio: null, ctx: null, analyser: null, raf: 0, smooth: 0, avg: 0, lastSend: 0
  };
  var el = {};

  function create(tag, props, parent) {
    var node = document.createElement(tag);
    Object.keys(props || {}).forEach(function (key) { node[key] = props[key]; });
    if (parent) { parent.appendChild(node); }
    return node;
  }

  function say(text) { if (el.msg) { el.msg.textContent = text || ''; } }

  function injectStyle() {
    var css = [
      '#nxd-fab{position:fixed;right:68px;top:13px;z-index:9990;width:48px;height:48px;border-radius:50%;border:0;cursor:pointer;font-size:22px;color:#fff;background:linear-gradient(135deg,#1b6fe0,#7c3aed);box-shadow:0 4px 14px rgba(0,0,0,.35)}',
      '#nxd-fab:hover{filter:brightness(1.1)}',
      '#nxd-fab[hidden]{display:none}',
      '#nxd-panel{position:fixed;right:16px;top:68px;z-index:9990;width:280px;max-width:calc(100vw - 32px);padding:14px;border-radius:14px;color:#e2e8f0;background:rgba(15,23,42,.96);font:13px system-ui,sans-serif;box-shadow:0 8px 28px rgba(0,0,0,.45)}',
      '#nxd-panel[hidden]{display:none}',
      '#nxd-panel h3{margin:0 0 10px;font-size:15px}',
      '#nxd-panel label{display:block;margin:8px 0 3px;color:#94a3b8;font-size:12px}',
      '#nxd-panel select,#nxd-panel button{width:100%;box-sizing:border-box;font:inherit;color:#e2e8f0;background:#1e293b;border:1px solid #334155;border-radius:8px;padding:7px 9px;cursor:pointer}',
      '#nxd-panel button:hover{background:#334155}',
      '#nxd-panel input[type=range]{width:100%}',
      '#nxd-go{margin-top:12px;background:linear-gradient(135deg,#1b6fe0,#7c3aed)!important;border:0!important;font-weight:600;color:#fff!important}',
      '#nxd-msg{min-height:16px;margin-top:8px;color:#fbbf24;font-size:12px}',
      '#nxd-panel .nxd-row{display:flex;align-items:center;gap:6px;margin-top:8px}',
      '#nxd-panel .nxd-row input{width:auto}'
    ].join('');
    create('style', { textContent: css }, document.head);
  }

  function build() {
    if (el.fab) { return; }
    injectStyle();
    el.fab = create('button', { id: 'nxd-fab', type: 'button', title: 'Bailar con musica', textContent: '💃' }, document.body);
    el.panel = create('div', { id: 'nxd-panel', hidden: true }, document.body);
    create('h3', { textContent: 'Baile del asistente' }, el.panel);

    create('label', { textContent: 'Baile' }, el.panel);
    el.select = create('select', {}, el.panel);
    el.danceFile = create('input', { type: 'file', accept: '.vrma,.vmd', hidden: true }, el.panel);
    el.loadDance = create('button', { type: 'button', textContent: 'Cargar baile (.vrma o .vmd)' }, el.panel);

    create('label', { textContent: 'Musica' }, el.panel);
    el.musicFile = create('input', { type: 'file', accept: 'audio/*', hidden: true }, el.panel);
    el.musicBtn = create('button', { type: 'button', textContent: 'Elegir musica' }, el.panel);

    create('label', { textContent: 'Volumen' }, el.panel);
    el.volume = create('input', { type: 'range', min: '0', max: '1', step: '0.05', value: '0.8' }, el.panel);
    create('label', { textContent: 'Velocidad del baile' }, el.panel);
    el.speed = create('input', { type: 'range', min: '0.5', max: '1.6', step: '0.05', value: '1' }, el.panel);

    var row = create('div', { className: 'nxd-row' }, el.panel);
    el.beat = create('input', { type: 'checkbox', id: 'nxd-beat' }, row);
    create('label', { htmlFor: 'nxd-beat', textContent: 'Seguir el ritmo (experimental)', style: 'margin:0;color:#e2e8f0' }, row);

    el.go = create('button', { id: 'nxd-go', type: 'button', textContent: 'Bailar' }, el.panel);
    el.msg = create('div', { id: 'nxd-msg' }, el.panel);

    el.fab.addEventListener('click', function () { el.panel.hidden = !el.panel.hidden; });
    el.loadDance.addEventListener('click', function () { el.danceFile.click(); });
    el.musicBtn.addEventListener('click', function () { el.musicFile.click(); });
    el.danceFile.addEventListener('change', onDanceFile);
    el.musicFile.addEventListener('change', onMusicFile);
    el.volume.addEventListener('input', function () { if (st.audio) { st.audio.volume = Number(el.volume.value); } });
    el.speed.addEventListener('input', function () { send('nexo-dance-speed', { speed: Number(el.speed.value) }); });
    el.go.addEventListener('click', function () { if (st.dancing) { stop(); } else { start(); } });
    fillDances();
    syncVisibility();
  }

  // El boton solo se ve en la pagina de inicio de AIRI (ruta #/ del escenario).
  function isHome() {
    var hash = window.location.hash.replace(/^#/, '');
    return hash === '' || hash === '/';
  }

  function syncVisibility() {
    if (!el.fab) { return; }
    var home = isHome();
    el.fab.hidden = !home;
    if (!home) { el.panel.hidden = true; }
    placeFab();
  }

  // El boton se coloca a la izquierda del control mas a la izquierda de la esquina superior derecha
  // (menu o cuenta, segun el ancho de la pantalla), para no taparlo en ninguna vista.
  function placeFab() {
    if (!el.fab || el.fab.hidden) { return; }
    var left = null;
    var buttons = document.querySelectorAll('button, a[role="button"]');
    for (var i = 0; i < buttons.length; i++) {
      var node = buttons[i];
      if (node === el.fab || (el.panel && el.panel.contains(node))) { continue; }
      var box = node.getBoundingClientRect();
      if (box.width < 16 || box.height < 16 || box.width > 140) { continue; }
      if (box.top < -1 || box.top > 70 || box.right < window.innerWidth * 0.55) { continue; }
      if (left === null || box.left < left) { left = box.left; }
    }
    var right = left === null ? 68 : Math.max(8, Math.round(window.innerWidth - left + 8));
    el.fab.style.right = right + 'px';
    el.panel.style.right = Math.max(8, right - 52) + 'px';
  }

  function nexoDanceTarget() {
    var target = window.__nexoDanceTarget;
    return typeof target === 'string' ? target : '';
  }

  // Compatibilidad entre formato de baile y tipo de modelo del escenario.
  function kindAllowed(kind) {
    var target = nexoDanceTarget();
    if (!target) { return true; }
    if (target === 'mmd') { return kind === 'vmd'; }
    if (target === 'vrm') { return kind === 'vrma' || kind === 'vmd'; }
    return false;
  }

  function incompatibility(kind) {
    if (kind !== 'vrma' && kind !== 'vmd') { return 'Formato de baile no reconocido: usa .vrma o .vmd.'; }
    var target = nexoDanceTarget();
    if (!target) { return 'Espera a que cargue el personaje en el escenario.'; }
    if (target === 'vrm') { return ''; }
    if (target === 'mmd') {
      if (kind === 'vmd') { return ''; }
      return 'Los bailes .vrma solo funcionan con modelos VRM. Para un modelo MMD usa un .vmd.';
    }
    return 'El personaje actual no admite bailes.';
  }

  function kindOfOption(option) {
    if (!option) { return ''; }
    var kind = option.dataset ? option.dataset.kind : '';
    if (kind) { return kind; }
    if (/\.vmd(\?|#|$)/i.test(option.value)) { return 'vmd'; }
    if (/\.vrma(\?|#|$)/i.test(option.value)) { return 'vrma'; }
    return '';
  }

  // Lista los bailes del servidor bailando por N para .vrma y .vmd (una sola vez).
  function loadServerDances() {
    if (!st.serverPromise) {
      var checks = [];
      for (var i = 1; i <= MAX_DANCES; i += 1) {
        (function (n) {
          DANCE_FORMATS.forEach(function (kind) {
            var url = DANCE_BASE + 'baile' + n + '.' + kind;
            checks.push(fetch(url, { method: 'HEAD' }).then(function (res) {
              return res.ok ? { n: n, url: url, kind: kind } : null;
            }).catch(function () { return null; }));
          });
        })(i);
      }
      st.serverPromise = Promise.all(checks).then(function (results) {
        return results.filter(function (item) { return !!item; });
      });
    }
    return st.serverPromise;
  }

  function fillDances(wantValue) {
    if (!el.select) { return; }
    var wanted = wantValue !== undefined ? wantValue : el.select.value;
    loadServerDances().then(function (items) {
      if (!el.select) { return; }
      el.select.innerHTML = '';
      var added = 0;
      items.forEach(function (item) {
        if (!kindAllowed(item.kind)) { return; }
        var label = (DANCE_NAMES[item.n] || ('Baile ' + item.n)) + ' (' + item.kind.toUpperCase() + ')';
        var option = create('option', { value: item.url, textContent: label }, el.select);
        option.dataset.kind = item.kind;
        added += 1;
      });
      if (st.customDance && kindAllowed(st.customKind)) {
        var custom = create('option', {
          value: st.customDance,
          textContent: st.customName + ' (' + st.customKind.toUpperCase() + ')'
        }, el.select);
        custom.dataset.kind = st.customKind;
        added += 1;
      }
      if (!added) {
        var hint = nexoDanceTarget() === 'mmd' ? 'carga un .vmd' : 'carga un .vrma o .vmd';
        create('option', { value: '', textContent: 'Sin bailes del servidor: ' + hint }, el.select);
        return;
      }
      var found = false;
      for (var i = 0; i < el.select.options.length; i += 1) {
        if (el.select.options[i].value === wanted) {
          el.select.options[i].selected = true;
          found = true;
          break;
        }
      }
      if (!found && el.select.options.length) { el.select.options[0].selected = true; }
    });
  }

  function onDanceFile() {
    var file = el.danceFile.files && el.danceFile.files[0];
    if (!file) { return; }
    var name = file.name || '';
    var kind = /\.vmd$/i.test(name) ? 'vmd' : (/\.vrma$/i.test(name) ? 'vrma' : '');
    var problem = incompatibility(kind);
    if (problem) {
      say(problem);
      el.danceFile.value = '';
      return;
    }
    if (st.customDance) { URL.revokeObjectURL(st.customDance); }
    st.customDance = URL.createObjectURL(file);
    st.customName = name;
    st.customKind = kind;
    fillDances(st.customDance);
    say('Baile cargado: ' + name);
  }

  function onMusicFile() {
    var file = el.musicFile.files && el.musicFile.files[0];
    if (!file) { return; }
    if (st.music) { URL.revokeObjectURL(st.music); }
    st.music = URL.createObjectURL(file);
    st.musicName = file.name;
    el.musicBtn.textContent = 'Musica: ' + (file.name.length > 28 ? file.name.slice(0, 25) + '...' : file.name);
    say('');
  }

  function send(name, detail) { window.dispatchEvent(new CustomEvent(name, { detail: detail || {} })); }

  function startBeatFollow() {
    if (!st.audio) { return; }
    try {
      var Ctx = window.AudioContext || window.webkitAudioContext;
      st.ctx = new Ctx();
      var source = st.ctx.createMediaElementSource(st.audio);
      st.analyser = st.ctx.createAnalyser();
      st.analyser.fftSize = 256;
      source.connect(st.analyser);
      st.analyser.connect(st.ctx.destination);
    } catch (error) {
      st.analyser = null;
      return;
    }
    var data = new Uint8Array(st.analyser.frequencyBinCount);
    st.smooth = 0; st.avg = 0.2;
    function tick(now) {
      if (!st.dancing || !st.analyser) { return; }
      st.analyser.getByteFrequencyData(data);
      var sum = 0;
      for (var i = 1; i < 9; i += 1) { sum += data[i]; }
      var bass = sum / 8 / 255;
      st.smooth = st.smooth * 0.85 + bass * 0.15;
      st.avg = st.avg * 0.995 + bass * 0.005;
      if (now - st.lastSend > 120) {
        var ratio = st.smooth / (st.avg + 0.02);
        var factor = Math.max(0.85, Math.min(1.25, 0.92 + 0.2 * (ratio - 1) + 0.08));
        send('nexo-dance-speed', { speed: Number(el.speed.value) * factor });
        st.lastSend = now;
      }
      st.raf = requestAnimationFrame(tick);
    }
    st.raf = requestAnimationFrame(tick);
  }

  function start() {
    var option = el.select.options[el.select.selectedIndex];
    var url = el.select.value;
    if (!url) { say('Elige o carga un baile primero.'); return; }
    var kind = kindOfOption(option);
    var problem = incompatibility(kind);
    if (problem) { say(problem); return; }
    say('');
    st.dancing = true;
    el.go.textContent = 'Detener';
    if (st.music) {
      st.audio = new Audio(st.music);
      st.audio.volume = Number(el.volume.value);
      st.audio.addEventListener('ended', stop);
      st.audio.play().catch(function () { say('El navegador no dejo reproducir la musica.'); });
      if (el.beat.checked) { startBeatFollow(); }
    }
    send('nexo-dance', { url: url, speed: Number(el.speed.value), kind: kind });
  }

  function stop() {
    st.dancing = false;
    cancelAnimationFrame(st.raf);
    if (st.audio) { st.audio.pause(); st.audio = null; }
    if (st.ctx) { try { st.ctx.close(); } catch (error) { /* ya cerrado */ } st.ctx = null; st.analyser = null; }
    if (el.go) { el.go.textContent = 'Bailar'; }
    send('nexo-dance-stop');
  }

  window.addEventListener('nexo-dance-ready', function () {
    if (st.dancing) { stop(); }
    var hadUi = !!el.fab;
    build();
    if (hadUi) { fillDances(); }
  });
  window.addEventListener('hashchange', syncVisibility);
  window.addEventListener('resize', placeFab);
  setInterval(placeFab, 1500);
  window.addEventListener('nexo-dance-state', function (event) {
    var detail = event.detail || {};
    if (detail.error) { say('No se pudo cargar ese baile (' + detail.error + ').'); if (st.dancing) { stop(); } }
  });
  if (window.__nexoDanceReady) { build(); }
})();
