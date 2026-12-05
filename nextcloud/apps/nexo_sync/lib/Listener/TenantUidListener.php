<?php
declare(strict_types=1);

namespace OCA\NexoSync\Listener;

use OCA\NexoSync\Service\Gateway;
use OCP\EventDispatcher\Event;
use OCP\EventDispatcher\IEventListener;
use OCP\Group\Events\BeforeUserAddedEvent;
use OCP\IUserSession;

/**
 * Impide que desde Cuentas se meta en una empresa a un usuario sin su prefijo,
 * también cuando lo hace el administrador de la plataforma: esa cuenta no se
 * puede crear en el Keycloak de la empresa y nunca podría iniciar sesión.
 */
class TenantUidListener implements IEventListener {
    public function __construct(private IUserSession $session) {
    }

    public function handle(Event $event): void {
        if (!$event instanceof BeforeUserAddedEvent) {
            return;
        }
        $actor = $this->session->getUser();
        $uid = $event->getUser()->getUID();
        // Sin sesión (occ) o al aprovisionarse uno mismo (inicio SSO) no se interviene.
        if ($actor === null || $actor->getUID() === $uid) {
            return;
        }
        $tenant = Gateway::tenantOfGroup($event->getGroup()->getGID());
        if ($tenant !== null && $tenant !== 'nexo' && !Gateway::validTenantUsername($tenant, $uid)) {
            throw new \InvalidArgumentException(
                'El identificador debe empezar por "' . $tenant . '." para pertenecer a esa empresa.');
        }
    }
}
