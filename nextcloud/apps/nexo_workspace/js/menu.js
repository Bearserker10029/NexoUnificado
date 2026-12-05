/* Las aplicaciones elegidas en el menu de Nextcloud se abren siempre en el
   espacio de trabajo, tambien desde Configuracion, Cuentas u otras paginas. */
(function () {
  'use strict';

  var WORKSPACE = '/docs/workspace/';
  // La pagina que ya envuelve al espacio de trabajo gestiona su propio menu.
  var HOST_PAGE = /^\/docs\/(index\.php\/)?(apps\/external\/6|workspace)(\/|$)/;

  if (window.top !== window) { return; }

  document.addEventListener('click', function (event) {
    if (HOST_PAGE.test(window.location.pathname)) { return; }
    // Abrir en otra pestana o ventana conserva el comportamiento del navegador.
    if (event.button !== 0 || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) { return; }
    var target = event.target;
    if (!target || typeof target.closest !== 'function') { return; }
    var link = target.closest('a.app-item[href]');
    if (!link) { return; }
    var url = new URL(link.getAttribute('href'), window.location.href);
    if (url.origin !== window.location.origin) { return; }
    event.preventDefault();
    event.stopPropagation();
    window.location.assign(WORKSPACE + '?abrir=' + encodeURIComponent(url.pathname + url.search + url.hash));
  }, true);
}());
