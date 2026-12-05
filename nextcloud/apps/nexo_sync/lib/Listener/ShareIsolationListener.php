<?php
declare(strict_types=1);

namespace OCA\NexoSync\Listener;

use OCA\NexoSync\Service\Alliances;
use OCP\EventDispatcher\Event;
use OCP\EventDispatcher\IEventListener;
use OCP\IUserSession;
use OCP\Share\Events\BeforeShareCreatedEvent;
use OCP\Share\IShare;
use Psr\Log\LoggerInterface;

/** Impide en el servidor que archivos y carpetas crucen de empresa fuera de una alianza. */
class ShareIsolationListener implements IEventListener {
    public function __construct(
        private Alliances $alliances,
        private IUserSession $session,
        private LoggerInterface $logger,
    ) {
    }

    public function handle(Event $event): void {
        if (!$event instanceof BeforeShareCreatedEvent) {
            return;
        }
        $share = $event->getShare();
        $actor = (string)($share->getSharedBy() ?: $this->session->getUser()?->getUID());
        if ($actor === '') {
            return;
        }
        $target = (string)$share->getSharedWith();
        $allowed = match ($share->getShareType()) {
            IShare::TYPE_USER => $this->alliances->mayShareWithUser($actor, $target, $this->owner($share)),
            IShare::TYPE_GROUP => $this->alliances->mayShareWithGroup($actor, $target, $this->owner($share)),
            IShare::TYPE_REMOTE, IShare::TYPE_REMOTE_GROUP => !$this->alliances->isRestricted($actor),
            default => true, // enlaces y correo tienen su propia política; los Teams, TeamsListener
        };
        if (!$allowed) {
            $this->logger->warning('nexo_sync: bloqueado compartido entre empresas de ' . $actor . ' con ' . $target);
            $event->setError('No puedes compartir con otra empresa fuera de una alianza activa.');
            $event->stopPropagation();
        }
    }

    private function owner(IShare $share): ?string {
        return $share->getNode()->getOwner()?->getUID();
    }
}
