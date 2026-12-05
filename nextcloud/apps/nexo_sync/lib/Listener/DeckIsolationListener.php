<?php
declare(strict_types=1);

namespace OCA\NexoSync\Listener;

use OCA\Deck\Db\AclMapper;
use OCA\Deck\Db\BoardMapper;
use OCA\Deck\Event\AclCreatedEvent;
use OCA\Deck\NoPermissionException;
use OCA\NexoSync\Service\Alliances;
use OCP\EventDispatcher\Event;
use OCP\EventDispatcher\IEventListener;
use OCP\IUserSession;
use OCP\Server;
use Psr\Log\LoggerInterface;

/**
 * Deck gestiona sus permisos aparte del compartido de Nextcloud. El evento llega
 * con el permiso ya guardado: si cruza de empresa se borra y se rechaza la petición.
 */
class DeckIsolationListener implements IEventListener {
    private const TYPE_USER = 0;
    private const TYPE_GROUP = 1;
    private const TYPE_REMOTE = 6;

    public function __construct(
        private Alliances $alliances,
        private IUserSession $session,
        private LoggerInterface $logger,
    ) {
    }

    public function handle(Event $event): void {
        if (!$event instanceof AclCreatedEvent) {
            return;
        }
        $actor = $this->session->getUser()?->getUID();
        if ($actor === null) {
            return;
        }
        $acl = $event->getAcl();
        $owner = Server::get(BoardMapper::class)->find($event->getBoardId())->getOwner();
        $target = (string)$acl->getParticipant();
        $allowed = match ((int)$acl->getType()) {
            self::TYPE_USER => $this->alliances->mayShareWithUser($actor, $target, $owner),
            self::TYPE_GROUP => $this->alliances->mayShareWithGroup($actor, $target, $owner),
            self::TYPE_REMOTE => !$this->alliances->isRestricted($actor),
            default => true, // Teams: sus miembros ya los limita TeamsListener
        };
        if (!$allowed) {
            Server::get(AclMapper::class)->delete($acl);
            $this->logger->warning('nexo_sync: bloqueado tablero entre empresas de ' . $actor . ' con ' . $target);
            throw new NoPermissionException('No puedes compartir con otra empresa fuera de una alianza activa.');
        }
    }
}
