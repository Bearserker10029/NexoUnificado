/* Pruebas de la maquina de estado del shell.
   Ejecutar con:  node --test tests/workspace-state.test.js
   (Node 18+; no requiere dependencias externas). */
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const path = require('node:path');

const State = require(path.join(__dirname, '..', 'static', 'workspace-state.js'));

function tab(id, appId, url, title) {
  return { id: id, appId: appId, url: url, title: title || appId };
}

test('crea pestanas y marca la activa', () => {
  const model = State.emptyModel();
  const result = State.openTab(model, tab('t1', 'airi', '/airi/', 'AIRI'));
  assert.equal(result.ok, true);
  assert.equal(result.reused, false);
  assert.equal(model.tabs.length, 1);
  assert.equal(model.activeTab, 't1');

  const second = State.openTab(model, tab('t2', 'office', '/docs/apps/office/', 'Office'));
  assert.equal(second.ok, true);
  assert.equal(model.tabs.length, 2);
  assert.equal(model.activeTab, 't2');
  assert.equal(model.secondTab, '');
});

test('no duplica una aplicacion ya abierta', () => {
  const model = State.emptyModel();
  State.openTab(model, tab('t1', 'airi', '/airi/', 'AIRI'));
  State.openTab(model, tab('t2', 'office', '/docs/apps/office/', 'Office'));
  const again = State.openTab(model, tab('t3', 'airi', '/airi/', 'AIRI'));
  assert.equal(again.ok, true);
  assert.equal(again.reused, true);
  assert.equal(model.tabs.length, 2);
  assert.equal(model.activeTab, 't1');
});

test('respeta el maximo de pestanas', () => {
  const model = State.emptyModel();
  const result = State.openTab(model, tab('t1', 'airi', '/airi/'), 1);
  assert.equal(result.ok, true);
  const second = State.openTab(model, tab('t2', 'office', '/docs/apps/office/'), 1);
  assert.equal(second.ok, false);
  assert.equal(model.tabs.length, 1);
});

test('cierra pestanas y reasigna la activa', () => {
  const model = State.emptyModel();
  State.openTab(model, tab('t1', 'airi', '/airi/'));
  State.openTab(model, tab('t2', 'office', '/docs/apps/office/'));
  assert.equal(State.closeTab(model, 't2'), true);
  assert.equal(model.tabs.length, 1);
  assert.equal(model.activeTab, 't1');
  assert.equal(State.closeTab(model, 'no-existe'), false);
});

test('al cerrar la pestana activa se activa la vecina', () => {
  const model = State.emptyModel();
  State.openTab(model, tab('t1', 'airi', '/airi/'));
  State.openTab(model, tab('t2', 'office', '/docs/apps/office/'));
  State.openTab(model, tab('t3', 'element', '/element/'));
  State.closeTab(model, 't3');
  assert.equal(model.activeTab, 't2');
});

test('restaura un estado guardado (recargar la pagina)', () => {
  const model = State.emptyModel();
  State.applyState(model, {
    tabs: [tab('t1', 'airi', '/airi/'), tab('t2', 'office', '/docs/apps/office/')],
    activeTab: 't2',
    secondTab: 't1',
    split: { enabled: true, orientation: 'vertical', ratio: 0.35 }
  }, 24);
  assert.equal(model.tabs.length, 2);
  assert.equal(model.activeTab, 't2');
  assert.equal(model.secondTab, 't1');
  assert.equal(model.split.enabled, true);
  assert.equal(model.split.orientation, 'vertical');
  assert.equal(model.split.ratio, 0.35);
});

test('arranca en una sola vista aunque el estado guardado este dividido', () => {
  const model = State.emptyModel();
  State.applyState(model, {
    tabs: [tab('t1', 'airi', '/airi/'), tab('t2', 'office', '/docs/apps/office/')],
    activeTab: 't2',
    secondTab: 't1',
    split: { enabled: true, orientation: 'vertical', ratio: 0.35 }
  }, 24);
  State.startSingleView(model);
  assert.equal(model.tabs.length, 2);
  assert.equal(model.activeTab, 't2');
  assert.equal(model.secondTab, '');
  assert.equal(model.split.enabled, false);
  assert.equal(model.split.orientation, 'vertical');
  assert.equal(model.split.ratio, 0.35);

  State.openTab(model, tab('t3', 'element', '/element/'));
  assert.equal(model.split.enabled, false);
  assert.equal(model.secondTab, '');
});

test('descarta referencias a pestanas inexistentes', () => {
  const model = State.emptyModel();
  State.applyState(model, {
    tabs: [tab('t1', 'airi', '/airi/')],
    activeTab: 't9',
    secondTab: 't8'
  }, 24);
  assert.equal(model.activeTab, 't1');
  assert.equal(model.secondTab, '');
  assert.equal(model.split.enabled, false);
});

test('activa y desactiva la vista dividida horizontal', () => {
  const model = State.emptyModel();
  State.openTab(model, tab('t1', 'airi', '/airi/'));
  const refused = State.toggleSplit(model);
  assert.equal(refused.ok, false);
  assert.equal(model.split.enabled, false);

  State.openTab(model, tab('t2', 'office', '/docs/apps/office/'));
  const enabled = State.toggleSplit(model);
  assert.equal(enabled.ok, true);
  assert.equal(model.split.enabled, true);
  assert.equal(model.split.orientation, 'horizontal');
  assert.equal(model.secondTab, 't1');

  const disabled = State.toggleSplit(model);
  assert.equal(disabled.enabled, false);
  assert.equal(model.split.enabled, false);
  assert.equal(model.secondTab, '');
});

test('cambia la orientacion a vertical', () => {
  const model = State.emptyModel();
  State.openTab(model, tab('t1', 'airi', '/airi/'));
  State.openTab(model, tab('t2', 'office', '/docs/apps/office/'));
  State.toggleSplit(model);
  assert.equal(State.setOrientation(model, 'vertical'), true);
  assert.equal(model.split.orientation, 'vertical');
  assert.equal(State.setOrientation(model, 'diagonal'), false);
  assert.equal(model.split.orientation, 'vertical');
});

test('al activar la pestana secundaria se intercambian los paneles', () => {
  const model = State.emptyModel();
  State.openTab(model, tab('t1', 'airi', '/airi/'));
  State.openTab(model, tab('t2', 'office', '/docs/apps/office/'));
  State.toggleSplit(model);
  assert.equal(model.activeTab, 't2');
  assert.equal(model.secondTab, 't1');
  State.activate(model, 't1');
  assert.equal(model.activeTab, 't1');
  assert.equal(model.secondTab, 't2');
});

test('la vista dividida se apaga cuando quedan menos de dos pestanas', () => {
  const model = State.emptyModel();
  State.openTab(model, tab('t1', 'airi', '/airi/'));
  State.openTab(model, tab('t2', 'office', '/docs/apps/office/'));
  State.toggleSplit(model);
  State.closeTab(model, 't2');
  assert.equal(model.split.enabled, false);
  assert.equal(model.secondTab, '');
});

test('la proporcion del divisor se acota', () => {
  assert.equal(State.clampRatio(0.01), 0.15);
  assert.equal(State.clampRatio(0.99), 0.85);
  assert.equal(State.clampRatio(0.42), 0.42);
  assert.equal(State.clampRatio('x'), 0.5);
});

test('reordena pestanas arrastrando', () => {
  const model = State.emptyModel();
  State.openTab(model, tab('t1', 'airi', '/airi/'));
  State.openTab(model, tab('t2', 'office', '/docs/apps/office/'));
  State.openTab(model, tab('t3', 'element', '/element/'));
  assert.equal(State.reorder(model, 't3', 't1'), true);
  assert.deepEqual(model.tabs.map((item) => item.id), ['t3', 't1', 't2']);
  assert.equal(State.reorder(model, 't3', 't3'), false);
});

const menuCatalog = [
  { id: 'files', title: 'Archivos', url: '/docs/apps/files/' },
  { id: 'office', title: 'Office (Collabora)', url: '/docs/apps/office/' },
  { id: 'photos', title: 'Fotos', url: '/docs/apps/photos/' },
  { id: 'teams', title: 'Equipos', url: '/docs/apps/circles/', aliases: ['/docs/apps/circles/teams'] },
  { id: 'element', title: 'Element', url: '/element/', aliases: ['/docs/apps/external/3'] },
  { id: 'voip', title: 'Telefonía', url: '/voip/embed.html', aliases: ['/docs/apps/external/1'] }
];

test('resuelve una aplicacion del menu por su ruta canonica', () => {
  const resolved = State.resolveMenuApp(menuCatalog, '/docs/apps/files/', 'Files');
  assert.equal(resolved.action, 'open');
  assert.equal(resolved.appId, 'files');
  assert.equal(resolved.url, '/docs/apps/files/');
  assert.equal(resolved.title, 'Archivos');
});

test('el alias de External Sites abre la URL real de la aplicacion', () => {
  const voip = State.resolveMenuApp(menuCatalog, '/docs/apps/external/1/', 'Telefonía');
  assert.equal(voip.action, 'open');
  assert.equal(voip.appId, 'voip');
  assert.equal(voip.url, '/voip/embed.html');

  const chat = State.resolveMenuApp(menuCatalog, '/docs/apps/external/3', 'Chat');
  assert.equal(chat.appId, 'element');
  assert.equal(chat.url, '/element/');
});

test('un alias de empresa abre la URL de su empresa', () => {
  const tenantCatalog = [
    { id: 'element', title: 'Element', url: '/acme/element/', aliases: ['/docs/apps/external/3'] },
    { id: 'voip', title: 'Telefonía', url: '/acme/voip/embed.html', aliases: ['/docs/apps/external/1'] }
  ];
  const chat = State.resolveMenuApp(tenantCatalog, '/docs/apps/external/3', 'Chat');
  assert.equal(chat.appId, 'element');
  assert.equal(chat.url, '/acme/element/');

  const voip = State.resolveMenuApp(tenantCatalog, '/docs/apps/external/1', 'Telefonía');
  assert.equal(voip.url, '/acme/voip/embed.html');
});

test('AIRI conserva la empresa al abrirse desde el menu', () => {
  const airiCatalog = [
    { id: 'airi', title: 'AIRI', url: '/airi/?tenant=acme', aliases: ['/airi'] }
  ];
  const root = State.resolveMenuApp(airiCatalog, '/airi/', 'Asistente IA');
  assert.equal(root.action, 'open');
  assert.equal(root.appId, 'airi');
  assert.equal(root.url, '/airi/?tenant=acme');

  const sub = State.resolveMenuApp(airiCatalog, '/airi/stage', 'Asistente IA');
  assert.equal(sub.url, '/airi/stage?tenant=acme');
});

test('ignora el propio Workspace y abre el Dashboard como inicio', () => {
  assert.deepEqual(State.resolveMenuApp(menuCatalog, '/docs/apps/external/6/', 'Espacio de trabajo'), { action: 'self' });
  assert.deepEqual(State.resolveMenuApp(menuCatalog, '/docs/apps/dashboard/', 'Dashboard'), { action: 'home' });
  assert.deepEqual(State.resolveMenuApp(menuCatalog, '/docs/index.php/apps/dashboard/', 'Panel'), { action: 'home' });
  assert.deepEqual(State.resolveMenuApp(menuCatalog, '/docs/workspace/', 'Workspace'), { action: 'self' });
});

test('una subruta del catalogo abre su propia pestana', () => {
  const resolved = State.resolveMenuApp(menuCatalog, '/docs/apps/office/documents', 'Documents');
  assert.equal(resolved.action, 'open');
  assert.equal(resolved.appId, 'office:/docs/apps/office/documents');
  assert.equal(resolved.url, '/docs/apps/office/documents');
  assert.equal(resolved.title, 'Documents');
});

test('el alias de Teams conserva la ruta del menu', () => {
  const resolved = State.resolveMenuApp(menuCatalog, '/docs/apps/circles/teams', 'Teams');
  assert.equal(resolved.appId, 'teams');
  assert.equal(resolved.url, '/docs/apps/circles/teams');
});

test('deja pasar enlaces externos y desconocidos', () => {
  assert.equal(State.resolveMenuApp(menuCatalog, 'https://apps.nextcloud.com/', 'App store'), null);
  assert.equal(State.resolveMenuApp(menuCatalog, '/docs/apps/desconocida/', 'Otra'), null);
  assert.equal(State.resolveMenuApp(menuCatalog, '', 'Vacio'), null);
});

test('serializa y restaura sin perder datos', () => {
  const model = State.emptyModel();
  State.openTab(model, tab('t1', 'airi', '/airi/', 'AIRI'));
  State.openTab(model, tab('t2', 'office', '/docs/apps/office/', 'Office'));
  State.toggleSplit(model);
  const payload = JSON.parse(JSON.stringify(State.serialize(model)));

  const restored = State.emptyModel();
  State.applyState(restored, payload, 24);
  assert.deepEqual(State.serialize(restored), payload);
});

test('las URLs guardadas no conservan parametros de un solo uso', () => {
  const strip = State.stripOneTimeParams;
  assert.equal(strip('/acme/element/?loginToken=syl_abc#/home'), '/acme/element/#/home');
  assert.equal(strip('/airi/callback?code=a&state=b'), '/airi/callback');
  assert.equal(strip('/airi/?tenant=acme'), '/airi/?tenant=acme');
  assert.equal(strip('/acme/jitsi/?nonce=n&session_state=s&x=1'), '/acme/jitsi/?x=1');
  assert.equal(strip('/docs/apps/files/?dir=/Docs'), '/docs/apps/files/?dir=/Docs');
  assert.equal(strip('/acme/element/'), '/acme/element/');
});

test('restaurar un estado viejo limpia el loginToken guardado', () => {
  const model = State.emptyModel();
  State.applyState(model, {
    tabs: [{ id: 't1', appId: 'element', url: '/acme/element/?loginToken=syl_abc#/home', title: 'Element' }],
    activeTab: 't1'
  }, 24);
  assert.equal(model.tabs[0].url, '/acme/element/#/home');
});

test('solo admite rutas del mismo origen en ?abrir=', () => {
  const origin = 'https://nexo.test';
  assert.equal(State.requestedPath('?abrir=%2Fdocs%2Fapps%2Ffiles%2F', origin), '/docs/apps/files/');
  assert.equal(State.requestedPath('?abrir=%2F%2Fevil.test%2Fx', origin), '');
  assert.equal(State.requestedPath('?abrir=https%3A%2F%2Fevil.test', origin), '');
  assert.equal(State.requestedPath('?otro=1', origin), '');
});

test('cada lado de la vista dividida se elige y se intercambia', () => {
  const model = State.emptyModel();
  ['a', 'b', 'c'].forEach((id) => State.openTab(model, { id: id, appId: id, url: '/' + id }, 24));
  assert.equal(State.setPane(model, 'primary', 'a'), false);
  State.toggleSplit(model);
  State.setPane(model, 'primary', 'a');
  State.setPane(model, 'secondary', 'b');
  assert.deepEqual([model.activeTab, model.secondTab], ['a', 'b']);
  State.setPane(model, 'primary', 'b');
  assert.deepEqual([model.activeTab, model.secondTab], ['b', 'a']);
  State.setPane(model, 'secondary', 'c');
  assert.deepEqual([model.activeTab, model.secondTab], ['b', 'c']);
  assert.equal(State.setPane(model, 'secondary', 'no-existe'), false);
});
