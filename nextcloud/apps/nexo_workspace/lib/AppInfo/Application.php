<?php
declare(strict_types=1);

namespace OCA\NexoWorkspace\AppInfo;

use OCA\NexoWorkspace\Middleware\EmbeddedLayoutMiddleware;
use OCP\AppFramework\App;
use OCP\AppFramework\Bootstrap\IBootContext;
use OCP\AppFramework\Bootstrap\IBootstrap;
use OCP\AppFramework\Bootstrap\IRegistrationContext;
use OCP\Util;

class Application extends App implements IBootstrap {
    public const APP_ID = 'nexo_workspace';

    public function __construct() {
        parent::__construct(self::APP_ID);
    }

    public function register(IRegistrationContext $context): void {
        // Global: debe actuar sobre los controladores de Files, Office,
        // Photos, Activity, Teams y Dashboard, no solo sobre esta app.
        $context->registerMiddleware(EmbeddedLayoutMiddleware::class, true);
    }

    public function boot(IBootContext $context): void {
        // Desde cualquier pagina de Nextcloud, el menu abre en el espacio de trabajo.
        Util::addScript(self::APP_ID, 'menu');
        Util::addStyle(self::APP_ID, 'glass');
    }
}
