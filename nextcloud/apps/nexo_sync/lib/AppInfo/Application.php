<?php
declare(strict_types=1);

namespace OCA\NexoSync\AppInfo;

use OCA\Circles\Events\AddingCircleMemberEvent;
use OCA\NexoSync\Listener\LoginListener;
use OCA\NexoSync\Listener\MemberSearchListener;
use OCA\NexoSync\Listener\TeamsListener;
use OCA\NexoSync\Listener\UserCreationPolicyListener;
use OCA\NexoSync\Listener\UserSyncListener;
use OCP\AppFramework\App;
use OCP\AppFramework\Bootstrap\IBootContext;
use OCP\AppFramework\Bootstrap\IBootstrap;
use OCP\AppFramework\Bootstrap\IRegistrationContext;
use OCP\Collaboration\AutoComplete\AutoCompleteFilterEvent;
use OCP\Group\Events\UserAddedEvent;
use OCP\Group\Events\UserRemovedEvent;
use OCP\IGroupManager;
use OCP\INavigationManager;
use OCP\IURLGenerator;
use OCP\IUserSession;
use OCP\Util;
use OCP\User\Events\PasswordUpdatedEvent;
use OCP\User\Events\PostLoginEvent;
use OCP\User\Events\UserChangedEvent;
use OCP\User\Events\BeforeUserDeletedEvent;
use OCP\User\Events\BeforeUserCreatedEvent;
use OCP\User\Events\UserCreatedEvent;
use OCP\User\Events\UserDeletedEvent;

class Application extends App implements IBootstrap {
    public const APP_ID = 'nexo_sync';

    public function __construct() {
        parent::__construct(self::APP_ID);
    }

    public function register(IRegistrationContext $context): void {
        foreach ([UserCreatedEvent::class, UserAddedEvent::class, UserRemovedEvent::class,
                  PasswordUpdatedEvent::class, UserDeletedEvent::class, UserChangedEvent::class,
                  BeforeUserDeletedEvent::class] as $event) {
            $context->registerEventListener($event, UserSyncListener::class);
        }
        $context->registerEventListener(PostLoginEvent::class, LoginListener::class);
        $context->registerEventListener(BeforeUserCreatedEvent::class, UserCreationPolicyListener::class);
        $context->registerEventListener(AutoCompleteFilterEvent::class, MemberSearchListener::class);
        $context->registerEventListener(AddingCircleMemberEvent::class, TeamsListener::class);
    }

    public function boot(IBootContext $context): void {
        $server = $context->getServerContainer();
        $user = $server->get(IUserSession::class)->getUser();
        if ($user !== null && ($tenant = self::tenantOf($server->get(IGroupManager::class), $user)) !== null) {
            // La vista estándar de Cuentas no permite modificar el UID en el evento de alta.
            // El script solo actúa en el formulario de creación para anteponer el tenant.
            // IInitialState (servicio del AppFramework) ya no se resuelve desde el
            // contenedor del servidor: boot() moría ahí y la entrada de navegación
            // nunca llegaba a registrarse. El servicio de bajo nivel publica el
            // mismo estado que lee account-prefix.js con OCP.InitialState.loadState.
            $server->get(\OCP\IInitialStateService::class)
                ->provideInitialState(self::APP_ID, 'accountTenant', $tenant);
            Util::addScript(self::APP_ID, 'account-prefix');
        }
        $server->get(INavigationManager::class)->add(function () use ($server) {
            $user = $server->get(IUserSession::class)->getUser();
            if ($user === null || self::tenantOf($server->get(IGroupManager::class), $user) === null) {
                return null;
            }
            $urls = $server->get(IURLGenerator::class);
            return [
                'id' => self::APP_ID, 'order' => 5,
                'href' => $urls->linkToRoute('nexo_sync.page.index'),
                'icon' => $urls->imagePath('core', 'places/contacts.svg'),
                'name' => 'Sectores y usuarios',
            ];
        });
    }

    public static function tenantOf(IGroupManager $groups, $user): ?string {
        foreach ($groups->getUserGroupIds($user) as $gid) {
            if (preg_match('/^([a-z][a-z0-9-]*?)-administradores$/', $gid, $m)) {
                return $m[1];
            }
        }
        return null;
    }
}
