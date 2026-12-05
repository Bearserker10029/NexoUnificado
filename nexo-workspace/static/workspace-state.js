/* Maquina de estado del Nexo Workspace Shell.
   Funciones puras (sin DOM) para que se puedan probar de forma automatica
   con el runner de Node (node --test tests/workspace-state.test.js) y a la vez
   reutilizar desde el navegador.

   El servidor vuelve a validar todo lo que llega aqui: este modulo solo
   mantiene la coherencia de la interfaz. */
(function (root, factory) {
  'use strict';
  var api = factory();
  if (typeof module === 'object' && module.exports) {
    module.exports = api;
  } else {
    root.NexoWorkspaceState = api;
  }
}(typeof globalThis !== 'undefined' ? globalThis : this, function () {
  'use strict';

  var ORIENTATIONS = ['horizontal', 'vertical'];

  // Entradas del menu de Nextcloud que representan al propio shell: se
  // interceptan para no recargar la pagina, pero no abren una pestana nueva.
  var MENU_SELF_PATHS = [
    '/docs/apps/external/6',
    '/docs/workspace'
  ];

  // Entradas que muestran la vista de inicio (Dashboard de Nextcloud) cuando
  // no hay pestanas abiertas.
  var MENU_HOME_PATHS = [
    '/docs/apps/dashboard',
    '/docs/index.php/apps/dashboard'
  ];

  function emptyModel() {
    return {
      tabs: [],
      activeTab: '',
      secondTab: '',
      split: { enabled: false, orientation: 'horizontal', ratio: 0.5 }
    };
  }

  function indexOfTab(model, id) {
    for (var index = 0; index < model.tabs.length; index += 1) {
      if (model.tabs[index].id === id) { return index; }
    }
    return -1;
  }

  function findTab(model, id) {
    var index = indexOfTab(model, id);
    return index < 0 ? null : model.tabs[index];
  }

  function clampRatio(ratio) {
    if (typeof ratio !== 'number' || !isFinite(ratio) || ratio <= 0) { return 0.5; }
    if (ratio < 0.15) { return 0.15; }
    if (ratio > 0.85) { return 0.85; }
    return ratio;
  }

  // Parametros de SSO/OAuth de un solo uso: si la pestana los persiste, al
  // recargar el shell la aplicacion reintenta consumirlos y la sesion falla
  // (el loginToken de Matrix se gasta una vez y Element vuelve a entrar con
  // un device nuevo sin verificar en cada recarga).
  var ONE_TIME_PARAMS = {
    loginToken: true,
    code: true,
    state: true,
    nonce: true,
    session_state: true
  };

  /* Quita los parametros de un solo uso de una URL, conservando el resto de
     la query y el hash (la ruta interna de las SPA). */
  function stripOneTimeParams(url) {
    if (typeof url !== 'string') { return url; }
    var queryStart = url.indexOf('?');
    if (queryStart < 0) { return url; }
    var hashStart = url.indexOf('#', queryStart);
    var query = hashStart >= 0 ? url.slice(queryStart + 1, hashStart) : url.slice(queryStart + 1);
    var tail = hashStart >= 0 ? url.slice(hashStart) : '';
    var kept = [];
    query.split('&').forEach(function (pair) {
      if (!pair) { return; }
      var key = pair.split('=')[0];
      if (Object.prototype.hasOwnProperty.call(ONE_TIME_PARAMS, key)) { return; }
      kept.push(pair);
    });
    if (!kept.length) { return url.slice(0, queryStart) + tail; }
    return url.slice(0, queryStart) + '?' + kept.join('&') + tail;
  }

  /* Restaura un estado guardado (el del servidor o el espejo local). */
  function applyState(model, state, maxTabs) {
    var limit = maxTabs || 24;
    var source = state || {};
    var seen = {};
    model.tabs = [];
    (source.tabs || []).forEach(function (tab) {
      if (model.tabs.length >= limit) { return; }
      if (!tab || typeof tab.id !== 'string' || !tab.id) { return; }
      if (seen[tab.id]) { return; }
      seen[tab.id] = true;
      model.tabs.push({
        id: tab.id,
        appId: typeof tab.appId === 'string' ? tab.appId : '',
        url: stripOneTimeParams(typeof tab.url === 'string' ? tab.url : ''),
        title: typeof tab.title === 'string' ? tab.title : ''
      });
    });
    model.activeTab = '';
    model.secondTab = '';
    if (typeof source.activeTab === 'string' && findTab(model, source.activeTab)) {
      model.activeTab = source.activeTab;
    }
    if (!model.activeTab && model.tabs.length) {
      model.activeTab = model.tabs[0].id;
    }
    if (typeof source.secondTab === 'string' &&
        source.secondTab !== model.activeTab &&
        findTab(model, source.secondTab)) {
      model.secondTab = source.secondTab;
    }
    var split = source.split || {};
    model.split.enabled = !!(split.enabled && model.tabs.length > 1 && model.secondTab);
    model.split.orientation = ORIENTATIONS.indexOf(split.orientation) >= 0 ? split.orientation : 'horizontal';
    model.split.ratio = clampRatio(split.ratio);
    return model;
  }

  /* Arranca siempre con una sola vista. Las pestanas, la orientacion y la
     proporcion se restauran, pero el split es una accion manual de la sesion:
     abrir o restaurar una segunda pestana no lo activa por si solo. */
  function startSingleView(model) {
    model.split.enabled = false;
    model.secondTab = '';
    return model;
  }

  function serialize(model) {
    return {
      tabs: model.tabs.map(function (tab) {
        return { id: tab.id, appId: tab.appId, url: tab.url, title: tab.title };
      }),
      activeTab: model.activeTab,
      secondTab: model.secondTab,
      split: {
        enabled: model.split.enabled,
        orientation: model.split.orientation,
        ratio: model.split.ratio
      }
    };
  }

  /* Abre una pestana. Si la aplicacion ya estaba abierta, se activa. */
  function openTab(model, tab, maxTabs) {
    var limit = maxTabs || 24;
    if (!tab || typeof tab.id !== 'string' || !tab.id || typeof tab.url !== 'string' || !tab.url) {
      return { ok: false, error: 'pestana invalida' };
    }
    var existing = null;
    model.tabs.forEach(function (item) {
      if (!existing && item.appId === tab.appId) { existing = item; }
    });
    if (existing) {
      activate(model, existing.id);
      return { ok: true, tab: existing, reused: true };
    }
    if (model.tabs.length >= limit) {
      return { ok: false, error: 'maximo de pestanas abiertas' };
    }
    var previousActive = model.activeTab;
    var opened = {
      id: tab.id,
      appId: typeof tab.appId === 'string' ? tab.appId : '',
      url: tab.url,
      title: typeof tab.title === 'string' ? tab.title : ''
    };
    model.tabs.push(opened);
    model.activeTab = opened.id;
    if (model.split.enabled) {
      if (!model.secondTab || model.secondTab === opened.id) {
        model.secondTab = previousActive && previousActive !== opened.id
          ? previousActive
          : model.tabs[0].id;
      }
    }
    return { ok: true, tab: opened, reused: false };
  }

  function activate(model, id) {
    if (!findTab(model, id)) { return false; }
    if (model.split.enabled && model.secondTab === id) {
      var previous = model.activeTab;
      model.activeTab = id;
      model.secondTab = previous;
    } else {
      model.activeTab = id;
    }
    return true;
  }

  function closeTab(model, id) {
    var index = indexOfTab(model, id);
    if (index < 0) { return false; }
    model.tabs.splice(index, 1);
    if (model.activeTab === id) {
      model.activeTab = model.tabs.length ? model.tabs[Math.min(index, model.tabs.length - 1)].id : '';
    }
    if (model.secondTab === id) {
      model.secondTab = model.activeTab || (model.tabs.length ? model.tabs[0].id : '');
    }
    if (model.tabs.length < 2) {
      model.split.enabled = false;
      model.secondTab = '';
    }
    return true;
  }

  function toggleSplit(model) {
    if (model.split.enabled) {
      model.split.enabled = false;
      model.secondTab = '';
      return { ok: true, enabled: false };
    }
    if (model.tabs.length < 2) {
      return { ok: false, error: 'se necesitan dos pestanas para dividir' };
    }
    var other = null;
    model.tabs.forEach(function (tab) {
      if (!other && tab.id !== model.activeTab) { other = tab; }
    });
    model.split.enabled = true;
    model.secondTab = other ? other.id : '';
    return { ok: true, enabled: true };
  }

  /* Pone una pestana en un lado de la vista dividida ('primary' o
     'secondary'). Si ya estaba en el otro, los lados se intercambian. */
  function setPane(model, side, id) {
    if (!model.split.enabled || !findTab(model, id)) { return false; }
    var primary = side === 'primary';
    if (!primary && side !== 'secondary') { return false; }
    var current = primary ? model.activeTab : model.secondTab;
    var other = primary ? model.secondTab : model.activeTab;
    if (id === other) { other = current; }
    model.activeTab = primary ? id : other;
    model.secondTab = primary ? other : id;
    return true;
  }

  function setOrientation(model, orientation) {
    if (ORIENTATIONS.indexOf(orientation) < 0) { return false; }
    model.split.orientation = orientation;
    return true;
  }

  function reorder(model, fromId, toId) {
    var from = indexOfTab(model, fromId);
    var to = indexOfTab(model, toId);
    if (from < 0 || to < 0 || from === to) { return false; }
    var moved = model.tabs.splice(from, 1)[0];
    model.tabs.splice(to, 0, moved);
    return true;
  }

  /* Normaliza el href de una entrada del menu de Nextcloud: solo rutas del
     mismo origen (las absolutas como https://... se dejan pasar sin resolver). */
  function normalizeMenuPath(href) {
    if (typeof href !== 'string') { return ''; }
    var value = href.trim();
    if (!value || value.charAt(0) !== '/') { return ''; }
    var cut = value.search(/[?#]/);
    if (cut >= 0) { value = value.slice(0, cut); }
    if (value.length > 1) { value = value.replace(/\/+$/, ''); }
    return value;
  }

  /* Conserva los parametros de la URL canonica (por ejemplo ?tenant=acme)
     cuando el menu abre una subruta de la aplicacion. */
  function mergeAppQuery(appURL, path) {
    var queryIndex = appURL.indexOf('?');
    if (queryIndex < 0) { return path; }
    var query = appURL.slice(queryIndex + 1).split('#')[0];
    if (!query) { return path; }
    var hashIndex = path.indexOf('#');
    var base = hashIndex >= 0 ? path.slice(0, hashIndex) : path;
    var hash = hashIndex >= 0 ? path.slice(hashIndex) : '';
    return base + (base.indexOf('?') >= 0 ? '&' : '?') + query + hash;
  }

  /* Ruta pedida con ?abrir=<ruta>. Solo se admiten rutas del mismo origen. */
  function requestedPath(search, origin) {
    var prefix = '?abrir=';
    if (typeof search !== 'string' || search.indexOf(prefix) !== 0) { return ''; }
    try {
      var value = decodeURIComponent(search.slice(prefix.length));
      var parsed = new URL(value, origin);
      if (value.charAt(0) !== '/' || parsed.origin !== origin) { return ''; }
      return parsed.pathname + parsed.search + parsed.hash;
    } catch (error) {
      return '';
    }
  }

  /* Traduce la entrada pulsada en el menu de aplicaciones de Nextcloud a la
     pestana que debe abrir el shell. Devuelve:
       { action: 'open', appId, title, url }  -> abrir o reutilizar la pestana
       { action: 'home' }                     -> mostrar la vista de inicio
       { action: 'self' }                     -> es el propio Workspace
       null                                   -> enlace ajeno o desconocido */
  function resolveMenuApp(apps, href, title) {
    var path = normalizeMenuPath(href);
    if (!path) { return null; }
    for (var home = 0; home < MENU_HOME_PATHS.length; home += 1) {
      if (path === MENU_HOME_PATHS[home]) { return { action: 'home' }; }
    }
    for (var self = 0; self < MENU_SELF_PATHS.length; self += 1) {
      if (path === MENU_SELF_PATHS[self]) { return { action: 'self' }; }
    }
    var list = Array.isArray(apps) ? apps : [];
    var aliasApp = null;
    var best = null;
    var bestLength = -1;
    for (var index = 0; index < list.length; index += 1) {
      var app = list[index] || {};
      var canonical = normalizeMenuPath(app.url);
      if (!canonical) { continue; }
      var aliases = Array.isArray(app.aliases) ? app.aliases : [];
      for (var aliasIndex = 0; aliasIndex < aliases.length; aliasIndex += 1) {
        var alias = normalizeMenuPath(aliases[aliasIndex]);
        if (alias && path === alias) { aliasApp = app; }
      }
      if (path === canonical || path.indexOf(canonical + '/') === 0) {
        if (canonical.length > bestLength) {
          best = app;
          bestLength = canonical.length;
        }
      }
    }
    if (aliasApp) {
      var aliasURL = normalizeMenuPath(aliasApp.url);
      var underApp = aliasURL && (path === aliasURL || path.indexOf(aliasURL + '/') === 0);
      // La portada de la app usa su URL canonica (con barra final y query de
      // empresa); una subruta conserva la ruta pulsada y hereda la query.
      var url = path === aliasURL ? aliasApp.url : (underApp ? mergeAppQuery(aliasApp.url, path) : aliasApp.url);
      return {
        action: 'open',
        appId: aliasApp.id,
        title: aliasApp.title || title || '',
        url: url
      };
    }
    if (!best) { return null; }
    var base = normalizeMenuPath(best.url);
    if (path === base) {
      return {
        action: 'open',
        appId: best.id,
        title: best.title || title || '',
        url: best.url
      };
    }
    // Subruta de una app (por ejemplo /docs/apps/office/documents): se abre en
    // su propia pestana para no cambiar el contenido de la pestana principal.
    return {
      action: 'open',
      appId: best.id + ':' + path,
      title: title || best.title || '',
      url: mergeAppQuery(best.url, path)
    };
  }

  return {
    emptyModel: emptyModel,
    applyState: applyState,
    startSingleView: startSingleView,
    serialize: serialize,
    openTab: openTab,
    activate: activate,
    closeTab: closeTab,
    toggleSplit: toggleSplit,
    setPane: setPane,
    setOrientation: setOrientation,
    reorder: reorder,
    clampRatio: clampRatio,
    stripOneTimeParams: stripOneTimeParams,
    findTab: findTab,
    resolveMenuApp: resolveMenuApp,
    requestedPath: requestedPath
  };
}));
