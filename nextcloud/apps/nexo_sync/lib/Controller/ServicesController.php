<?php
declare(strict_types=1);

namespace OCA\NexoSync\Controller;

use OCA\NexoSync\AppInfo\Application;
use OCA\NexoSync\Service\Gateway;
use OCP\AppFramework\Controller;
use OCP\AppFramework\Http\Attribute\NoAdminRequired;
use OCP\AppFramework\Http\Attribute\NoCSRFRequired;
use OCP\AppFramework\Http\JSONResponse;
use OCP\IGroupManager;
use OCP\IRequest;
use OCP\IUserSession;

/** Servicios desactivados por el proveedor para la empresa de quien pregunta. */
class ServicesController extends Controller {
    public function __construct(
        IRequest $request,
        private IUserSession $session,
        private IGroupManager $groups,
        private Gateway $gateway,
    ) {
        parent::__construct(Application::APP_ID, $request);
    }

    #[NoAdminRequired]
    #[NoCSRFRequired]
    public function disabled(): JSONResponse {
        $user = $this->session->getUser();
        foreach ($user === null ? [] : $this->groups->getUserGroupIds($user) as $gid) {
            if ($tenant = Gateway::tenantOfGroup($gid)) {
                $disabled = $this->gateway->disabledServices($tenant);
                return $disabled === null
                    ? new JSONResponse([], 503)
                    : new JSONResponse(['tenant' => $tenant, 'disabled' => $disabled]);
            }
        }
        return new JSONResponse(['tenant' => null, 'disabled' => []]);
    }
}
