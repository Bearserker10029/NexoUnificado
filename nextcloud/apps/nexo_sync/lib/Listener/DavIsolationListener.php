<?php
declare(strict_types=1);

namespace OCA\NexoSync\Listener;

use OCA\DAV\Events\AddressBookShareUpdatedEvent;
use OCA\DAV\Events\CalendarShareUpdatedEvent;
use OCA\NexoSync\Service\Alliances;
use OCP\EventDispatcher\Event;
use OCP\EventDispatcher\IEventListener;
use OCP\IUserSession;
use Psr\Log\LoggerInterface;
use Sabre\DAV\Exception\Forbidden;

/**
 * Calendarios y libretas de contactos se comparten por DAV. El evento se emite
 * dentro de la transacción: lanzar una excepción deshace el permiso.
 */
class DavIsolationListener implements IEventListener {
    public function __construct(
        private Alliances $alliances,
        private IUserSession $session,
        private LoggerInterface $logger,
    ) {
    }

    public function handle(Event $event): void {
        if (!$event instanceof CalendarShareUpdatedEvent && !$event instanceof AddressBookShareUpdatedEvent) {
            return;
        }
        $actor = $this->session->getUser()?->getUID();
        if ($actor === null || !$this->alliances->isRestricted($actor)) {
            return;
        }
        $data = $event instanceof CalendarShareUpdatedEvent ? $event->getCalendarData() : $event->getAddressBookData();
        $owner = $this->principalName((string)($data['principaluri'] ?? ''), 'users');
        foreach ($event->getAdded() as $share) {
            $href = (string)($share['href'] ?? '');
            $user = $this->principalName($href, 'users');
            $group = $this->principalName($href, 'groups');
            $allowed = match (true) {
                $user !== null => $this->alliances->mayShareWithUser($actor, $user, $owner),
                $group !== null => $this->alliances->mayShareWithGroup($actor, $group, $owner),
                // Teams los limita TeamsListener; correo, remotos y otros formatos se rechazan.
                default => $this->principalName($href, 'circles') !== null,
            };
            if (!$allowed) {
                $this->logger->warning('nexo_sync: bloqueado calendario o contactos entre empresas de ' . $actor);
                throw new Forbidden('No puedes compartir con otra empresa fuera de una alianza activa.');
            }
        }
    }

    private function principalName(string $href, string $kind): ?string {
        return preg_match('#principals/' . $kind . '/([^/]+)/?$#', $href, $m) ? urldecode($m[1]) : null;
    }
}
