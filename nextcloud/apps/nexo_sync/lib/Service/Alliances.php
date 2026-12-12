<?php
declare(strict_types=1);

namespace OCA\NexoSync\Service;

use OCA\NexoSync\AppInfo\Application;
use OCP\IAppConfig;
use OCP\IGroupManager;
use OCP\IUserManager;
use OCP\Security\ISecureRandom;
use Psr\Log\LoggerInterface;

/**
 * Alianzas entre empresas. Cada una la solicita un administrador y la acepta el
 * de la otra empresa; mientras está activa tiene un grupo propio de Nextcloud con
 * las personas que cada administrador elige. Cualquiera de los dos puede cortarla:
 * el grupo se borra y con él todo lo compartido a través de la alianza.
 */
class Alliances {
    public const GROUP_PREFIX = 'alianza-';
    private const KEY = 'alliances';

    public function __construct(
        private IAppConfig $config,
        private IGroupManager $groups,
        private IUserManager $users,
        private ISecureRandom $random,
        private LoggerInterface $logger,
    ) {
    }

    /** @return array<string, array{tenants: string[], status: string, requestedBy: string, requestedUser: string, requestedAt: int, acceptedUser: ?string, acceptedAt: ?int, group: ?string}> */
    public function all(): array {
        $data = json_decode($this->config->getValueString(Application::APP_ID, self::KEY, '{}'), true);
        return is_array($data) ? $data : [];
    }

    /** Empresas de la instalación: cada una tiene su grupo <empresa>-administradores. */
    public function companies(): array {
        $names = [];
        foreach ($this->groups->search('-administradores') as $group) {
            if (preg_match('/^([a-z][a-z0-9-]*?)-administradores$/', $group->getGID(), $m) && $m[1] !== 'nexo') {
                $names[] = $m[1];
            }
        }
        sort($names);
        return $names;
    }

    public function request(string $tenant, string $other, string $uid): ?string {
        if ($tenant === $other || !in_array($other, $this->companies(), true)) {
            return 'Selecciona otra empresa de la lista.';
        }
        $all = $this->all();
        $id = $this->id($tenant, $other);
        if (isset($all[$id])) {
            return 'Ya existe una solicitud o una alianza con esa empresa.';
        }
        $pair = [$tenant, $other];
        sort($pair);
        $all[$id] = [
            'tenants' => $pair, 'status' => 'pending',
            'requestedBy' => $tenant, 'requestedUser' => $uid, 'requestedAt' => time(),
            'acceptedUser' => null, 'acceptedAt' => null, 'group' => null,
        ];
        $this->save($all);
        $this->audit('solicitada', $id, $uid);
        return null;
    }

    /** Solo puede aceptar la empresa que recibió la solicitud. */
    public function accept(string $tenant, string $id, string $uid): ?string {
        $all = $this->all();
        $alliance = $all[$id] ?? null;
        if ($alliance === null || !in_array($tenant, $alliance['tenants'], true)
            || $alliance['status'] !== 'pending' || $alliance['requestedBy'] === $tenant) {
            return 'No hay una solicitud pendiente que puedas aceptar.';
        }
        // El sufijo evita que una alianza nueva herede permisos de una anterior.
        $gid = self::GROUP_PREFIX . implode('--', $alliance['tenants']) . '-'
            . $this->random->generate(4, ISecureRandom::CHAR_DIGITS);
        $group = $this->groups->createGroup($gid);
        if ($group === null) {
            return 'No se pudo crear el grupo de la alianza.';
        }
        $group->setDisplayName('Alianza ' . strtoupper(implode(' · ', $alliance['tenants'])));
        $all[$id] = array_merge($alliance, [
            'status' => 'active', 'acceptedUser' => $uid, 'acceptedAt' => time(), 'group' => $gid,
        ]);
        $this->save($all);
        $this->audit('aceptada', $id, $uid);
        return null;
    }

    /** Cancela, rechaza o revoca: cualquiera de las dos empresas puede hacerlo. */
    public function revoke(string $tenant, string $id, string $uid): ?string {
        $all = $this->all();
        $alliance = $all[$id] ?? null;
        if ($alliance === null || !in_array($tenant, $alliance['tenants'], true)) {
            return 'La alianza no existe.';
        }
        unset($all[$id]);
        $this->save($all);
        if ($alliance['group'] !== null) {
            $this->groups->get($alliance['group'])?->delete();
        }
        $this->audit('revocada', $id, $uid);
        return null;
    }

    /** Sustituye las personas de $tenant en la alianza; nunca toca las de la otra empresa. */
    public function setMembers(string $tenant, string $id, array $uids, string $actor): ?string {
        $alliance = $this->all()[$id] ?? null;
        if ($alliance === null || $alliance['status'] !== 'active' || !in_array($tenant, $alliance['tenants'], true)) {
            return 'La alianza no está activa.';
        }
        $group = $this->groups->get((string)$alliance['group']);
        if ($group === null) {
            return 'No se encontró el grupo de la alianza.';
        }
        $wanted = array_fill_keys(array_map('strval', $uids), true);
        foreach ($group->getUsers() as $member) {
            if ($this->tenantOfUser((string)$member->getUID()) === $tenant && !isset($wanted[(string)$member->getUID()])) {
                $group->removeUser($member);
            }
        }
        foreach (array_keys($wanted) as $uid) {
            $user = $this->users->get((string)$uid);
            if ($user !== null && $this->tenantOfUser((string)$uid) === $tenant && !$group->inGroup($user)) {
                $group->addUser($user);
            }
        }
        $this->audit('participantes de ' . $tenant . ' actualizados', $id, $actor);
        return null;
    }

    /** Empresa de una persona según sus grupos nexo; null para las cuentas de la plataforma. */
    public function tenantOfUser(string $uid): ?string {
        $user = $this->users->get($uid);
        if ($user === null) {
            return null;
        }
        foreach ($this->groups->getUserGroupIds($user) as $gid) {
            if ($tenant = Gateway::tenantOfGroup($gid)) {
                return $tenant;
            }
        }
        // La cuenta del asistente no pertenece a grupos: se reconoce por su nombre.
        return Gateway::tenantOfServiceAccount($uid);
    }

    public function isMemberOfActiveAlliance(string $uid, string $gid): bool {
        $user = $this->users->get($uid);
        $group = $this->groups->get($gid);
        if ($user === null || $group === null || !$group->inGroup($user)) {
            return false;
        }
        $tenant = $this->tenantOfUser($uid);
        foreach ($this->all() as $alliance) {
            if ($alliance['status'] === 'active' && $alliance['group'] === $gid) {
                return in_array($tenant, $alliance['tenants'], true);
            }
        }
        return false;
    }

    /**
     * Regla única de aislamiento. Una persona de empresa solo comparte:
     *  - con personas y grupos de su propia empresa;
     *  - con el grupo de una alianza activa en la que participa.
     * Lo que pertenece a otra empresa no se puede volver a compartir.
     * Las cuentas de la plataforma (sin empresa) no tienen restricción.
     */
    public function mayShareWithUser(string $actor, string $target, ?string $owner = null): bool {
        $tenant = $this->tenantOfUser($actor);
        if ($tenant === null) {
            return true;
        }
        return $this->ownedBy($tenant, $owner) && $this->tenantOfUser($target) === $tenant;
    }

    public function mayShareWithGroup(string $actor, string $gid, ?string $owner = null): bool {
        $tenant = $this->tenantOfUser($actor);
        if ($tenant === null) {
            return true;
        }
        if (!$this->ownedBy($tenant, $owner)) {
            return false;
        }
        return Gateway::tenantOfGroup($gid) === $tenant || $this->isMemberOfActiveAlliance($actor, $gid);
    }

    /** Destinos remotos o desconocidos: cerrados para las personas de empresa. */
    public function isRestricted(string $actor): bool {
        return $this->tenantOfUser($actor) !== null;
    }

    private function ownedBy(string $tenant, ?string $owner): bool {
        if ($owner === null) {
            return true;
        }
        $ownerTenant = $this->tenantOfUser($owner);
        return $ownerTenant === null || $ownerTenant === $tenant;
    }

    private function id(string $a, string $b): string {
        $pair = [$a, $b];
        sort($pair);
        return implode('--', $pair);
    }

    private function save(array $all): void {
        $this->config->setValueString(Application::APP_ID, self::KEY, json_encode((object)$all, JSON_THROW_ON_ERROR));
    }

    private function audit(string $what, string $id, string $uid): void {
        $this->logger->warning('nexo_sync: alianza ' . $id . ' ' . $what . ' por ' . $uid);
    }
}
