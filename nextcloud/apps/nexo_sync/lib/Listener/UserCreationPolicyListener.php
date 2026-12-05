<?php
declare(strict_types=1);

namespace OCA\NexoSync\Listener;

use OCA\NexoSync\AppInfo\Application;
use OCA\NexoSync\Service\Gateway;
use OCP\EventDispatcher\Event;
use OCP\EventDispatcher\IEventListener;
use OCP\IGroupManager;
use OCP\IRequest;
use OCP\IUserSession;
use OCP\User\Events\BeforeUserCreatedEvent;

/** Rejects company user IDs that cannot be provisioned as matching Keycloak identities. */
class UserCreationPolicyListener implements IEventListener {
	public function __construct(
		private IUserSession $session,
		private IGroupManager $groups,
		private IRequest $request,
	) {
	}

	public function handle(Event $event): void {
		if (!$event instanceof BeforeUserCreatedEvent) {
			return;
		}

		$creator = $this->session->getUser();
		$tenant = $creator === null ? null : Application::tenantOf($this->groups, $creator);
		if ($tenant === null) {
			// El administrador de la plataforma elige la empresa con los grupos del alta.
			foreach ($creator === null ? [] : (array)$this->request->getParam('groups', []) as $gid) {
				$chosen = is_string($gid) ? Gateway::tenantOfGroup($gid) : null;
				if ($chosen !== null && $chosen !== 'nexo') {
					$tenant = $chosen;
					break;
				}
			}
		}
		if ($tenant === null) {
			return;
		}

		if (!Gateway::validTenantUsername($tenant, $event->getUid())) {
			throw new \InvalidArgumentException(
				'No se creó la cuenta. El identificador debe empezar por "' . $tenant
				. '.", ir en minúsculas y usar solo letras, números, punto, guion o guion bajo '
				. '(por ejemplo, "' . $tenant . '.quillas"). El nombre mostrado sí puede llevar espacios.'
			);
		}
	}
}
