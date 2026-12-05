<?php
declare(strict_types=1);

namespace OCA\NexoSync\Middleware;

use OCA\NexoSync\Service\Alliances;
use OCP\AppFramework\Http;
use OCP\AppFramework\Http\JSONResponse;
use OCP\AppFramework\Http\Response;
use OCP\AppFramework\Middleware;
use OCP\AppFramework\OCS\OCSForbiddenException;
use OCP\AppFramework\OCSController;
use OCP\IRequest;
use OCP\IUserSession;
use OCP\Share\IShare;

/**
 * Cubre las vías que no emiten un evento previo: compartidos y cambio de dueño de
 * Formularios, y transferencia de la propiedad de un tablero de Deck.
 */
class IsolationMiddleware extends Middleware {
    private const FORMS_SHARE = 'OCA\\Forms\\Controller\\ShareApiController';
    private const FORMS_API = 'OCA\\Forms\\Controller\\ApiController';
    private const DECK = 'OCA\\Deck\\Controller\\';

    public function __construct(
        private Alliances $alliances,
        private IRequest $request,
        private IUserSession $session,
    ) {
    }

    public function beforeController($controller, $methodName) {
        $actor = $this->session->getUser()?->getUID();
        if ($actor === null) {
            return;
        }
        $class = get_class($controller);
        $allowed = true;
        if ($class === self::FORMS_SHARE && $methodName === 'newShare') {
            $target = (string)$this->request->getParam('shareWith', '');
            $allowed = match ((int)$this->request->getParam('shareType', -1)) {
                IShare::TYPE_USER => $this->alliances->mayShareWithUser($actor, $target),
                IShare::TYPE_GROUP => $this->alliances->mayShareWithGroup($actor, $target),
                default => true,
            };
        } elseif ($class === self::FORMS_API && $methodName === 'updateForm') {
            $values = $this->request->getParam('keyValuePairs', []);
            if (is_array($values) && isset($values['ownerId'])) {
                $allowed = $this->alliances->mayShareWithUser($actor, (string)$values['ownerId']);
            }
        } elseif (str_starts_with($class, self::DECK) && stripos($methodName, 'transferOwner') !== false) {
            $allowed = $this->alliances->mayShareWithUser($actor, (string)$this->request->getParam('newOwner', ''));
        }
        if (!$allowed) {
            throw new OCSForbiddenException('No puedes compartir con otra empresa fuera de una alianza activa.');
        }
    }

    public function afterException($controller, $methodName, \Exception $exception): Response {
        // Los controladores OCS ya traducen la excepción; los demás necesitan la respuesta aquí.
        if ($exception instanceof OCSForbiddenException && !$controller instanceof OCSController) {
            return new JSONResponse(['message' => $exception->getMessage()], Http::STATUS_FORBIDDEN);
        }
        throw $exception;
    }
}
