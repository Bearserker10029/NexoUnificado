<?php
declare(strict_types=1);

namespace OCA\NexoSync\Controller;

use OCA\NexoSync\AppInfo\Application;
use OCA\NexoSync\Service\Alliances;
use OCP\AppFramework\Controller;
use OCP\AppFramework\Http\Attribute\NoAdminRequired;
use OCP\AppFramework\Http\RedirectResponse;
use OCP\IGroupManager;
use OCP\IRequest;
use OCP\IURLGenerator;
use OCP\IUserSession;

/** Acciones del apartado «Alianzas entre empresas»; solo para administradores de empresa. */
class AllianceController extends Controller {
    public function __construct(
        IRequest $request,
        private IUserSession $session,
        private IGroupManager $groups,
        private Alliances $alliances,
        private IURLGenerator $urls,
    ) {
        parent::__construct(Application::APP_ID, $request);
    }

    #[NoAdminRequired]
    public function request(string $company = ''): RedirectResponse {
        return $this->run(fn (string $tenant, string $uid) => $this->alliances->request($tenant, $company, $uid),
            'Solicitud enviada. El administrador de la otra empresa debe aceptarla.');
    }

    #[NoAdminRequired]
    public function accept(string $id = ''): RedirectResponse {
        return $this->run(fn (string $tenant, string $uid) => $this->alliances->accept($tenant, $id, $uid),
            'Alianza activa. Elige quiénes participan.');
    }

    #[NoAdminRequired]
    public function revoke(string $id = ''): RedirectResponse {
        return $this->run(fn (string $tenant, string $uid) => $this->alliances->revoke($tenant, $id, $uid),
            'Alianza o solicitud eliminada.');
    }

    #[NoAdminRequired]
    public function members(string $id = '', array $users = []): RedirectResponse {
        return $this->run(fn (string $tenant, string $uid) => $this->alliances->setMembers($tenant, $id, $users, $uid),
            'Participantes actualizados.');
    }

    /** La empresa sale siempre de la sesión, nunca del formulario. */
    private function run(callable $action, string $success): RedirectResponse {
        $user = $this->session->getUser();
        $tenant = $user ? Application::tenantOf($this->groups, $user) : null;
        $error = $tenant === null
            ? 'Solo el administrador de la empresa puede gestionar alianzas.'
            : $action($tenant, $user->getUID());
        return new RedirectResponse($this->urls->linkToRoute('nexo_sync.page.index',
            $error === null ? ['message' => $success] : ['error' => $error]));
    }
}
