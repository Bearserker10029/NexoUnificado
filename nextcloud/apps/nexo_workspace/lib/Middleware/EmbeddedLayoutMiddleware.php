<?php
declare(strict_types=1);

namespace OCA\NexoWorkspace\Middleware;

use OCP\AppFramework\Controller;
use OCP\AppFramework\Middleware;
use OCP\IRequest;

/**
 * Cuando Nexo Workspace incrusta una aplicación nativa en un iframe, esa
 * aplicación no necesita la cabecera de Nextcloud (logo, buscador, menú de
 * aplicaciones): la página exterior ya la muestra.
 *
 * La cabecera se elimina en origen en beforeOutput(), que recibe el HTML ya
 * renderizado por Nextcloud con todo su procesado normal (nonce de la CSP,
 * estados iniciales y scripts completos), de modo que las apps siguen
 * funcionando igual que fuera del iframe. Renderizar con RENDER_AS_BASE se
 * descartó: el layout base deja las apps rotas (Files y Dashboard no llegan a
 * arrancar su aplicación Vue).
 *
 * El bloque <header id="header"> se retira del documento antes de enviarlo:
 * la cabecera no llega ni a existir en el iframe, así que no se pinta ni se
 * descarga ninguno de sus recursos. Solo se actúa en peticiones de navegación
 * de iframe y sobre las apps que el catálogo de Workspace puede incrustar; la
 * página exterior de External Sites y el login quedan intactos.
 */
class EmbeddedLayoutMiddleware extends Middleware {
    private const EMBEDDED_APPS = [
        'files' => true,
        'dashboard' => true,
        'photos' => true,
        'activity' => true,
        'circles' => true,
        // App propia de administracion de empresa (sectores y usuarios):
        // el shell la abre en una pestana propia.
        'nexo_sync' => true,
        // Nextcloud Office se publica en /apps/office/ aunque el id interno
        // de la app sea richdocuments.
        'office' => true,
        'richdocuments' => true,
        // Apps oficiales de trabajo compartido y pizarra. Se abren dentro
        // del shell para que la cabecera de Nextcloud no se duplique.
        'forms' => true,
        'deck' => true,
        'calendar' => true,
        'whiteboard' => true,
    ];

    public function __construct(
        private readonly IRequest $request,
    ) {
    }

    public function beforeOutput(Controller $controller, string $methodName, string $output) {
        if ($output === '' || !str_contains($output, '<header id="header"')) {
            return $output;
        }
        if (!$this->isIframeNavigation() || !$this->isEmbeddedApp()) {
            return $output;
        }
        $output = preg_replace('/<header id="header">.*?<\/header>/s', '', $output, 1) ?? $output;
        // El layout de usuario reserva el alto del topbar para posicionar el
        // contenido (#content{margin-top:var(--header-height)}). Sin cabecera,
        // esa reserva queda como un hueco con el fondo de la página, así que
        // se anula para que la app ocupe el iframe desde el primer píxel. La
        // regla de #header queda como respaldo por si el marcado cambia y el
        // bloque ya no se puede retirar con la expresión anterior.
        $output = preg_replace(
            '/<head(\s[^>]*)?>/i',
            '<head$1><style>:root{--header-height:0px!important}#header{display:none!important}</style>',
            $output,
            1
        ) ?? $output;
        return $output;
    }

    private function isIframeNavigation(): bool {
        $dest = strtolower(trim($this->request->getHeader('Sec-Fetch-Dest')));
        return $dest === 'iframe' || $dest === 'frame';
    }

    private function isEmbeddedApp(): bool {
        $path = $this->request->getPathInfo() ?: '';
        if (!str_starts_with($path, '/apps/')) {
            return false;
        }
        $rest = substr($path, strlen('/apps/'));
        $slash = strpos($rest, '/');
        $app = $slash === false ? $rest : substr($rest, 0, $slash);
        return isset(self::EMBEDDED_APPS[$app]);
    }
}
