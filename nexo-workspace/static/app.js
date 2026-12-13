/* Nexo Workspace Shell
   JavaScript sin dependencias: pestanas, vista dividida, divisor arrastrable
   y persistencia del estado por persona.

   Los iframes nunca se destruyen al cambiar de pestana: solo se ocultan.
   Asi la aplicacion embebida conserva su sesion, sus formularios y su
   scroll, y volver a la pestana no recarga nada.

   La logica de estado vive en workspace-state.js (funciones puras, probadas
   con node --test); aqui solo se manipula el DOM. */
(function () {
  'use strict';

  var State = window.NexoWorkspaceState;
  if (!State) {
    document.getElementById('status').textContent = 'No se pudo cargar el modulo de estado.';
    return;
  }

  var body = document.body;
  var basePath = body.getAttribute('data-base-path') || '/';
  if (basePath.charAt(basePath.length - 1) !== '/') {
    basePath += '/';
  }
  var apiBase = basePath + 'api/';

  var el = {
    tabstrip: document.getElementById('tabstrip'),
    panes: document.getElementById('panes'),
    frames: document.getElementById('frames'),
    paneA: document.getElementById('pane-a'),
    paneB: document.getElementById('pane-b'),
    divider: document.getElementById('divider'),
    workspace: document.getElementById('workspace'),
    home: document.getElementById('home'),
    splitToggle: document.getElementById('split-toggle'),
    closeAll: document.getElementById('close-all'),
    splitPickers: document.getElementById('split-pickers'),
    pickPrimary: document.getElementById('pick-primary'),
    pickSecondary: document.getElementById('pick-secondary'),
    labelPrimary: document.getElementById('label-primary'),
    labelSecondary: document.getElementById('label-secondary'),
    orientationToggle: document.getElementById('orientation-toggle'),
    status: document.getElementById('status')
  };

  var model = State.emptyModel();
  var identity = null;
  var apps = [];
  var maxTabs = 24;
  var iframeSandbox = '';

  var frames = {};
  var homeFrame = null;
  var homeVisible = false;
  var statusTimer = null;
  var persistTimer = null;
  var dragTabId = '';
  var dragging = false;

  // El shell no tiene interfaz propia de menu: siempre vive dentro de la
  // pagina de Nextcloud (la que lleva el topbar con el menu de aplicaciones).
  // Se engancha ese menu para que elegir una aplicacion abra una pestana
  // en lugar de navegar fuera del espacio de trabajo.
  var embeddedDoc = embeddedMenuDocument();
  if (embeddedDoc) {
    body.classList.add('is-embedded');
    hookAppMenu(embeddedDoc);
  }

  /* --------------------------------------------------------------------- */
  /* Utilidades                                                            */
  /* --------------------------------------------------------------------- */

  function uuid() {
    if (window.crypto && typeof window.crypto.randomUUID === 'function') {
      return window.crypto.randomUUID();
    }
    return 't' + Date.now().toString(36) + Math.random().toString(36).slice(2, 10);
  }

  function notify(message) {
    if (!el.status) { return; }
    el.status.textContent = message;
    el.status.classList.add('is-visible');
    if (statusTimer) { window.clearTimeout(statusTimer); }
    statusTimer = window.setTimeout(function () {
      el.status.classList.remove('is-visible');
    }, 3200);
  }

  function api(path, options) {
    var opts = options || {};
    opts.credentials = 'same-origin';
    opts.headers = opts.headers || {};
    if (opts.body) {
      opts.headers['Content-Type'] = 'application/json';
    }
    return fetch(apiBase + path, opts).then(function (response) {
      if (!response.ok) {
        throw new Error('HTTP ' + response.status);
      }
      return response.json();
    });
  }

  /* --------------------------------------------------------------------- */
  /* Integracion con Nextcloud                                              */
  /* --------------------------------------------------------------------- */

  // Devuelve el documento de Nextcloud que contiene al shell, si lo hay.
  // Es del mismo origen (https://host/docs/apps/external/6), asi que se puede
  // leer; si el acceso falla (acceso directo o marco ajeno) se ignora.
  function embeddedMenuDocument() {
    try {
      if (window.parent === window) { return null; }
      var doc = window.parent.document;
      if (!doc || !doc.getElementById('header')) { return null; }
      return doc;
    } catch (error) {
      return null;
    }
  }

  // Las aplicaciones nativas dentro de una pestana ya se sirven sin la
  // cabecera de Nextcloud: el layout embebido lo hace el middleware de la app
  // nexo_workspace en el servidor. Aqui no se oculta nada a posteriori; si el
  // documento no es inspeccionable (otro origen) simplemente se ignora.

  /* Un unico listener delegado (fase de captura) por documento: sirve para el
     menu de Nextcloud que envuelve al shell y para cualquier menu propio que
     una aplicacion incrustada pudiera mostrar. */
  function hookAppMenu(doc) {
    if (!doc || doc.__nexoWorkspaceMenuHooked) { return; }
    doc.__nexoWorkspaceMenuHooked = true;
    doc.addEventListener('click', function (event) {
      var target = event.target;
      if (!target || typeof target.closest !== 'function') { return; }
      var link = target.closest('a.app-item[href]');
      if (!link) { return; }
      var href = link.getAttribute('href') || '';
      var title = (link.textContent || '').replace(/\s+/g, ' ').trim();
      var resolved = State.resolveMenuApp(apps, href, title);
      if (!resolved) { return; }
      event.preventDefault();
      event.stopPropagation();
      closeNextcloudMenu(doc);
      if (resolved.action === 'home') {
        showHome();
        return;
      }
      if (resolved.action === 'self') { return; }
      var app = appById(resolved.appId);
      if (app && app.openInNewTab) {
        // Aplicaciones que no permiten iframes se abren en una pestana propia
        // con la sesion ya iniciada.
        window.open(resolved.url, '_blank', 'noopener');
        return;
      }
      openTabModel({
        id: uuid(),
        appId: resolved.appId,
        url: resolved.url,
        title: resolved.title
      });
    }, true);
  }

  function closeNextcloudMenu(doc) {
    try {
      var view = doc.defaultView || window;
      doc.dispatchEvent(new view.KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
      if (doc.activeElement && typeof doc.activeElement.blur === 'function') {
        doc.activeElement.blur();
      }
    } catch (error) {
      /* documento ajeno: no hay menu que cerrar */
    }
  }

  /* Aplicacion elegida en el menu de una pagina de Nextcloud ajena al shell
     (Configuracion, Cuentas...): llega como /docs/workspace/?abrir=<ruta>. */
  function openRequestedApp() {
    var host = embeddedMenuDocument() ? window.parent : window;
    var requested = State.requestedPath(host.location.search, window.location.origin);
    if (!requested) { return; }
    // Se consume una sola vez: recargar no debe reabrirla.
    host.history.replaceState(null, '', host.location.pathname);
    var resolved = State.resolveMenuApp(apps, requested, '');
    if (!resolved) {
      // No esta en el catalogo: se abre tal cual, fuera del espacio de trabajo.
      host.location.assign(requested);
      return;
    }
    if (resolved.action !== 'open') { return; }
    openTabModel({ id: uuid(), appId: resolved.appId, url: resolved.url, title: resolved.title });
  }

  /* --------------------------------------------------------------------- */
  /* Arranque                                                               */
  /* --------------------------------------------------------------------- */

  function boot() {
    api('bootstrap').then(function (data) {
      identity = data.identity || null;
      apps = data.apps || [];
      maxTabs = data.maxTabs || maxTabs;
      if (data.iframeSandbox) { iframeSandbox = data.iframeSandbox; }
      if (data.state && data.state.tabs && data.state.tabs.length) {
        State.applyState(model, data.state, maxTabs);
      } else {
        var local = readLocal();
        if (local && local.tabs && local.tabs.length) {
          State.applyState(model, local, maxTabs);
          persist(true);
        }
      }
      // El split guardado no se reactiva al entrar: la primera vista siempre
      // es de una sola aplicacion y Dividir sigue siendo una accion manual.
      migrateLegacyTabs();
      State.startSingleView(model);
      model.tabs.forEach(function (tab) { frameFor(tab); });
      homeVisible = model.tabs.length === 0;
      renderAll();
      openRequestedApp();
    }).catch(function (error) {
      notify('No se pudo cargar el espacio de trabajo: ' + error.message);
    });
  }

  /* --------------------------------------------------------------------- */
  /* Persistencia                                                           */
  /* --------------------------------------------------------------------- */

  // Estados guardados antes de que el catalogo fuera por empresa pueden tener
  // la URL global (/element/, /jitsi/, /voip/). Se reescriben a la de la
  // empresa de la sesion para que no abran el servicio equivocado (que pide
  // credenciales de otro realm).
  function migrateLegacyTabs() {
    var legacy = { element: '/element/', jitsi: '/jitsi/', voip: '/voip/' };
    model.tabs.forEach(function (tab) {
      var app = null;
      for (var index = 0; index < apps.length; index += 1) {
        if (apps[index].id === tab.appId) { app = apps[index]; break; }
      }
      if (!app || !app.url) { return; }
      // AIRI necesita la empresa en la query (?tenant=acme) para usar el realm
      // correcto. Las pestanas antiguas guardadas como /airi/ o /airi/stage/
      // se migran conservando la subruta.
      if (tab.appId === 'airi') {
        var tenant = tenantFromURL(app.url);
        if (!tenant) { return; }
        if (tab.url === '/airi/' || tab.url === '/airi') {
          tab.url = app.url;
          return;
        }
        if (tab.url.indexOf('/airi/') === 0) {
          try {
            var airi = new URL(tab.url, window.location.origin);
            if (!airi.searchParams.get('tenant')) {
              airi.searchParams.set('tenant', tenant);
              tab.url = airi.pathname + airi.search + airi.hash;
            }
          } catch (error) {
            /* URL invalida: se deja como esta y el servidor la filtrara */
          }
        }
        return;
      }
      var base = legacy[tab.appId];
      if (!base) { return; }
      if (tab.appId === 'voip') {
        if (tab.url === base) { tab.url = app.url; }
        return;
      }
      if (tab.url === base) {
        tab.url = app.url;
      } else if (tab.url.indexOf(base) === 0) {
        tab.url = app.url.replace(/\/$/, '') + '/' + tab.url.slice(base.length);
      }
    });
  }

  function tenantFromURL(value) {
    try {
      return new URL(value, window.location.origin).searchParams.get('tenant') || '';
    } catch (error) {
      return '';
    }
  }

  function storageKey() {
    var name = identity && identity.username ? identity.username : 'anon';
    return 'nexo-workspace-state:' + name;
  }

  function readLocal() {
    try {
      var raw = window.localStorage.getItem(storageKey());
      if (!raw) { return null; }
      return JSON.parse(raw);
    } catch (error) {
      return null;
    }
  }

  function writeLocal() {
    try {
      window.localStorage.setItem(storageKey(), JSON.stringify(State.serialize(model)));
    } catch (error) {
      /* almacenamiento lleno o bloqueado: el estado del servidor manda */
    }
  }

  function persist(immediate) {
    writeLocal();
    if (persistTimer) { window.clearTimeout(persistTimer); }
    if (immediate) {
      sendState();
      return;
    }
    persistTimer = window.setTimeout(function () {
      persistTimer = null;
      sendState();
    }, 500);
  }

  function sendState() {
    api('state', { method: 'PUT', body: JSON.stringify(State.serialize(model)) })
      .then(function (state) {
        if (state && state.split && state.split.ratio) {
          model.split.ratio = state.split.ratio;
        }
      })
      .catch(function () {
        notify('No se pudo guardar el estado en el servidor.');
      });
  }

  /* --------------------------------------------------------------------- */
  /* Iframes                                                                */
  /* --------------------------------------------------------------------- */

  function frameFor(tab) {
    var frame = frames[tab.id];
    if (frame) { return frame; }
    frame = document.createElement('iframe');
    frame.className = 'app-frame';
    frame.title = tab.title || tab.appId || 'Aplicacion';
    frame.setAttribute('allow', 'microphone; camera; display-capture; fullscreen; clipboard-read; clipboard-write; autoplay');
    frame.setAttribute('referrerpolicy', 'same-origin');
    if (iframeSandbox) {
      frame.setAttribute('sandbox', iframeSandbox);
    }
    // El iframe se engancha UNA sola vez al contenedor estable y nunca se
    // mueve de padre: moverlo o reinsertarlo recargaria la aplicacion.
    frame.addEventListener('load', function () {
      syncFrameUrl(tab, frame);
    });
    frame.src = tab.url;
    el.frames.appendChild(frame);
    frames[tab.id] = frame;
    return frame;
  }

  // syncFrameUrl recuerda en que ruta quedo la aplicacion para que, al
  // recargar el shell, la pestana vuelva al mismo sitio y no a la portada.
  function syncFrameUrl(tab, frame) {
    try {
      var href = frame.contentWindow.location.href;
      var parsed = new URL(href, window.location.origin);
      if (parsed.origin !== window.location.origin) { return; }
      if (!underRegisteredApp(parsed.pathname)) { return; }
      // Nunca se persisten parametros de un solo uso (loginToken, code,
      // state): la URL guardada tiene que poder reabrirse siempre.
      var next = State.stripOneTimeParams(parsed.pathname + parsed.search + parsed.hash);
      if (next !== tab.url) {
        tab.url = next;
        persist();
      }
    } catch (error) {
      /* origen distinto: la app externa no es inspeccionable */
    }
  }

  function underRegisteredApp(pathname) {
    for (var index = 0; index < apps.length; index += 1) {
      var url = apps[index].url;
      if (!url || url.charAt(0) !== '/') { continue; }
      // La URL del catalogo puede llevar query (?tenant=acme); para comparar
      // con location.pathname solo cuenta la ruta.
      var path = url.split('?')[0].split('#')[0];
      if (pathname === path || pathname.indexOf(path) === 0) { return true; }
      var trimmed = path.replace(/\/$/, '');
      if (trimmed && (pathname === trimmed || pathname.indexOf(trimmed + '/') === 0)) { return true; }
    }
    return false;
  }

  // Coloca un iframe sobre el panel indicado. No se reinserta el elemento:
  // solo cambian left/top/width/height. El contenedor #frames es estable y
  // todos los iframes viven siempre en el mismo padre.
  function positionFrame(tabId, pane, base) {
    if (!tabId) { return; }
    var tab = State.findTab(model, tabId);
    if (!tab) { return; }
    var frame = frameFor(tab);
    var rect = pane.getBoundingClientRect();
    frame.style.left = (rect.left - base.left + pane.clientLeft) + 'px';
    frame.style.top = (rect.top - base.top + pane.clientTop) + 'px';
    frame.style.width = pane.clientWidth + 'px';
    frame.style.height = pane.clientHeight + 'px';
    frame.hidden = false;
  }

  // Oculta todos los iframes y vuelve a mostrar solo los del panel primario
  // (y secundario si hay split). Cambiar de pestana, dividir, unir, girar o
  // reordenar solo alterna hidden y geometria: ninguna aplicacion se recarga.
  function layoutFrames() {
    if (!el.frames) { return; }
    Object.keys(frames).forEach(function (id) {
      frames[id].hidden = true;
    });
    if (el.panes.hidden) { return; }
    var split = model.split.enabled && model.tabs.length > 1 && model.secondTab !== '';
    var base = el.frames.getBoundingClientRect();
    positionFrame(model.activeTab, el.paneA, base);
    if (split) {
      positionFrame(model.secondTab, el.paneB, base);
    }
  }

  /* --------------------------------------------------------------------- */
  /* Vista de inicio (Dashboard de Nextcloud)                               */
  /* --------------------------------------------------------------------- */

  // Mientras no hay pestanas el panel principal muestra el Dashboard. No es
  // una pestana: no se guarda en el estado y desaparece al abrir una app.
  function dashboardURL() {
    var root = basePath.replace(/workspace\/$/, '');
    return root + 'index.php/apps/dashboard/';
  }

  function ensureHomeFrame() {
    if (homeFrame) { return homeFrame; }
    homeFrame = document.createElement('iframe');
    homeFrame.className = 'app-frame';
    homeFrame.title = 'Inicio';
    homeFrame.setAttribute('allow', 'microphone; camera; display-capture; fullscreen; clipboard-read; clipboard-write; autoplay');
    homeFrame.setAttribute('referrerpolicy', 'same-origin');
    homeFrame.src = dashboardURL();
    el.home.appendChild(homeFrame);
    return homeFrame;
  }

  function showHome() {
    homeVisible = true;
    ensureHomeFrame();
    renderAll();
  }

  /* --------------------------------------------------------------------- */
  /* Render                                                                 */
  /* --------------------------------------------------------------------- */

  function renderAll() {
    renderTabs();
    renderPanes();
    renderControls();
  }

  function renderTabs() {
    var homeShown = homeVisible || model.tabs.length === 0;
    el.tabstrip.textContent = '';
    model.tabs.forEach(function (tab, index) {
      var button = document.createElement('button');
      button.type = 'button';
      button.className = 'tab';
      button.draggable = true;
      button.dataset.tabId = tab.id;
      button.dataset.index = String(index);
      button.setAttribute('role', 'tab');
      button.setAttribute('aria-selected', tab.id === model.activeTab && !homeShown ? 'true' : 'false');
      if (tab.id === model.activeTab && !homeShown) { button.classList.add('is-active'); }
      if (model.split.enabled && tab.id === model.secondTab) { button.classList.add('is-secondary'); }

      var label = document.createElement('span');
      label.className = 'tab__label';
      label.textContent = tab.title || tab.appId || 'Aplicacion';
      button.appendChild(label);

      var close = document.createElement('span');
      close.className = 'tab__close';
      close.setAttribute('role', 'button');
      close.setAttribute('tabindex', '0');
      close.setAttribute('aria-label', 'Cerrar ' + label.textContent);
      close.textContent = '×';
      close.addEventListener('click', function (event) {
        event.stopPropagation();
        closeTab(tab.id);
      });
      close.addEventListener('keydown', function (event) {
        if (event.key === 'Enter' || event.key === ' ') {
          event.preventDefault();
          event.stopPropagation();
          closeTab(tab.id);
        }
      });
      button.appendChild(close);

      button.addEventListener('click', function () { activate(tab.id); });
      button.addEventListener('auxclick', function (event) {
        if (event.button === 1) {
          event.preventDefault();
          closeTab(tab.id);
        }
      });
      button.addEventListener('keydown', function (event) {
        if (event.key === 'ArrowRight' || event.key === 'ArrowLeft') {
          event.preventDefault();
          moveFocus(index, event.key === 'ArrowRight' ? 1 : -1);
        }
      });
      button.addEventListener('dragstart', function (event) {
        dragTabId = tab.id;
        if (event.dataTransfer) {
          event.dataTransfer.effectAllowed = 'move';
          try { event.dataTransfer.setData('text/plain', tab.id); } catch (error) { /* ignora */ }
        }
      });
      button.addEventListener('dragover', function (event) {
        if (!dragTabId) { return; }
        event.preventDefault();
      });
      button.addEventListener('drop', function (event) {
        event.preventDefault();
        if (dragTabId && dragTabId !== tab.id) { reorder(dragTabId, tab.id); }
        dragTabId = '';
      });
      button.addEventListener('dragend', function () { dragTabId = ''; });

      el.tabstrip.appendChild(button);
    });
  }

  function renderPanes() {
    var split = model.split.enabled && model.tabs.length > 1 && model.secondTab !== '';
    var showHomeView = homeVisible || model.tabs.length === 0;
    if (showHomeView) { ensureHomeFrame(); }
    el.home.hidden = !showHomeView;
    el.panes.hidden = showHomeView;
    el.panes.classList.toggle('is-split', split);
    el.panes.setAttribute('data-orientation', model.split.orientation);
    el.panes.style.setProperty('--split-ratio', String(model.split.ratio));
    el.divider.setAttribute('aria-orientation', model.split.orientation === 'vertical' ? 'horizontal' : 'vertical');
    el.divider.setAttribute('aria-valuenow', String(Math.round(model.split.ratio * 100)));
    layoutFrames();
  }

  function renderControls() {
    var homeShown = homeVisible || model.tabs.length === 0;
    el.splitToggle.disabled = homeShown;
    el.orientationToggle.disabled = homeShown;
    el.closeAll.disabled = model.tabs.length === 0;
    el.splitToggle.setAttribute('aria-pressed', model.split.enabled ? 'true' : 'false');
    el.splitToggle.textContent = model.split.enabled ? 'Unir' : 'Dividir';
    el.orientationToggle.textContent = model.split.orientation === 'vertical' ? 'Uno sobre otro' : 'Lado a lado';
    renderPickers(homeShown);
  }

  // Un selector por lado: lista las aplicaciones abiertas y las que se pueden
  // abrir directamente ahi.
  function renderPickers(homeShown) {
    var visible = !homeShown && model.split.enabled && model.secondTab !== '';
    el.splitPickers.hidden = !visible;
    if (!visible) { return; }
    var stacked = model.split.orientation === 'vertical';
    el.labelPrimary.textContent = stacked ? 'Arriba' : 'Izquierda';
    el.labelSecondary.textContent = stacked ? 'Abajo' : 'Derecha';
    fillPicker(el.pickPrimary, model.activeTab);
    fillPicker(el.pickSecondary, model.secondTab);
  }

  function fillPicker(select, selected) {
    select.textContent = '';
    var openIds = {};
    var opened = document.createElement('optgroup');
    opened.label = 'Abiertas';
    model.tabs.forEach(function (tab) {
      openIds[tab.appId] = true;
      opened.appendChild(new Option(tab.title || tab.appId || 'Aplicacion', 'tab:' + tab.id));
    });
    select.appendChild(opened);
    var others = document.createElement('optgroup');
    others.label = 'Abrir otra';
    apps.forEach(function (app) {
      if (openIds[app.id] || app.openInNewTab) { return; }
      others.appendChild(new Option(app.title, 'app:' + app.id));
    });
    if (others.children.length) { select.appendChild(others); }
    select.value = 'tab:' + selected;
  }

  function pickPane(side, value) {
    var kind = value.slice(0, 4);
    var id = value.slice(4);
    if (kind === 'app:') {
      var app = appById(id);
      if (!app) { return; }
      var primary = model.activeTab;
      var secondary = model.secondTab;
      var tab = { id: uuid(), appId: app.id, url: app.url, title: app.title };
      if (!openTabModel(tab)) { renderAll(); return; }
      // Abrir cambia el panel principal: se repone lo que habia en cada lado.
      model.activeTab = primary;
      model.secondTab = secondary;
      id = tab.id;
    }
    State.setPane(model, side, id);
    renderAll();
    persist();
  }

  function moveFocus(index, step) {
    var buttons = el.tabstrip.querySelectorAll('.tab');
    if (!buttons.length) { return; }
    var next = (index + step + buttons.length) % buttons.length;
    buttons[next].focus();
  }

  /* --------------------------------------------------------------------- */
  /* Acciones                                                               */
  /* --------------------------------------------------------------------- */

  function openTabModel(tab) {
    var result = State.openTab(model, tab, maxTabs);
    if (!result.ok) {
      notify(result.error === 'maximo de pestanas abiertas'
        ? 'Ya hay el maximo de pestanas abiertas (' + maxTabs + ').'
        : result.error);
      return false;
    }
    frameFor(result.tab);
    homeVisible = false;
    renderAll();
    persist();
    return true;
  }

  function appById(id) {
    for (var index = 0; index < apps.length; index += 1) {
      if (apps[index].id === id) { return apps[index]; }
    }
    return null;
  }

  function openApp(app) {
    if (app.openInNewTab) {
      window.open(app.url, '_blank', 'noopener');
      return;
    }
    openTabModel({
      id: uuid(),
      appId: app.id,
      url: app.url,
      title: app.title
    });
  }

  function activate(id) {
    if (!State.activate(model, id)) { return; }
    homeVisible = false;
    renderAll();
    persist();
  }

  function closeTab(id) {
    if (!State.closeTab(model, id)) { return; }
    if (frames[id]) {
      frames[id].remove();
      delete frames[id];
    }
    if (model.tabs.length === 0) { homeVisible = true; }
    renderAll();
    persist();
  }

  function closeAllTabs() {
    if (!model.tabs.length) { return; }
    if (!window.confirm('¿Cerrar todas las pestañas abiertas?')) { return; }
    model.tabs.slice().forEach(function (tab) {
      if (State.closeTab(model, tab.id) && frames[tab.id]) {
        frames[tab.id].remove();
        delete frames[tab.id];
      }
    });
    homeVisible = true;
    renderAll();
    persist();
  }

  function reorder(fromId, toId) {
    if (!State.reorder(model, fromId, toId)) { return; }
    renderAll();
    persist();
  }

  function toggleSplit() {
    var result = State.toggleSplit(model);
    if (!result.ok) {
      notify('Abre al menos dos aplicaciones para dividir la pantalla.');
      return;
    }
    renderAll();
    persist();
  }

  function toggleOrientation() {
    State.setOrientation(model, model.split.orientation === 'vertical' ? 'horizontal' : 'vertical');
    renderAll();
    persist();
  }

  /* --------------------------------------------------------------------- */
  /* Divisor arrastrable                                                    */
  /* --------------------------------------------------------------------- */

  function ratioFromEvent(event) {
    var rect = el.workspace.getBoundingClientRect();
    var ratio;
    if (model.split.orientation === 'vertical') {
      ratio = (event.clientY - rect.top) / Math.max(rect.height, 1);
    } else {
      ratio = (event.clientX - rect.left) / Math.max(rect.width, 1);
    }
    if (!isFinite(ratio)) { return model.split.ratio; }
    return State.clampRatio(ratio);
  }

  function onDividerDown(event) {
    if (!model.split.enabled) { return; }
    dragging = true;
    try { el.divider.setPointerCapture(event.pointerId); } catch (error) { /* ignora */ }
    event.preventDefault();
  }

  function onDividerMove(event) {
    if (!dragging) { return; }
    model.split.ratio = ratioFromEvent(event);
    el.panes.style.setProperty('--split-ratio', String(model.split.ratio));
    el.divider.setAttribute('aria-valuenow', String(Math.round(model.split.ratio * 100)));
    layoutFrames();
  }

  function onDividerUp(event) {
    if (!dragging) { return; }
    dragging = false;
    try { el.divider.releasePointerCapture(event.pointerId); } catch (error) { /* ignora */ }
    persist();
  }

  function onDividerKey(event) {
    if (!model.split.enabled) { return; }
    var step = 0;
    if (model.split.orientation === 'vertical') {
      if (event.key === 'ArrowUp') { step = -0.05; }
      if (event.key === 'ArrowDown') { step = 0.05; }
    } else {
      if (event.key === 'ArrowLeft') { step = -0.05; }
      if (event.key === 'ArrowRight') { step = 0.05; }
    }
    if (event.key === 'Home') { step = -1; }
    if (event.key === 'End') { step = 1; }
    if (!step) { return; }
    event.preventDefault();
    model.split.ratio = State.clampRatio(model.split.ratio + step);
    el.panes.style.setProperty('--split-ratio', String(model.split.ratio));
    el.divider.setAttribute('aria-valuenow', String(Math.round(model.split.ratio * 100)));
    layoutFrames();
    persist();
  }

  /* --------------------------------------------------------------------- */
  /* Eventos                                                                */
  /* --------------------------------------------------------------------- */

  el.splitToggle.addEventListener('click', toggleSplit);
  el.closeAll.addEventListener('click', closeAllTabs);
  el.orientationToggle.addEventListener('click', toggleOrientation);
  el.pickPrimary.addEventListener('change', function () { pickPane('primary', el.pickPrimary.value); });
  el.pickSecondary.addEventListener('change', function () { pickPane('secondary', el.pickSecondary.value); });

  el.divider.addEventListener('pointerdown', onDividerDown);
  el.divider.addEventListener('pointermove', onDividerMove);
  el.divider.addEventListener('pointerup', onDividerUp);
  el.divider.addEventListener('pointercancel', onDividerUp);
  el.divider.addEventListener('keydown', onDividerKey);

  window.addEventListener('resize', layoutFrames);

  window.addEventListener('beforeunload', function () {
    if (persistTimer) { window.clearTimeout(persistTimer); }
    writeLocal();
  });

  boot();
})();
