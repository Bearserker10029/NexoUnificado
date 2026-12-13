#!/bin/sh
set -eu
cd /var/www/html
: "${KC_NEXTCLOUD_CLIENT_SECRET:?}" "${NEXO_URL:?}"

occ() {
  su -s /bin/sh www-data -c 'exec php occ "$@"' -- occ "$@"
}

i=0
until occ status --output=json 2>/dev/null | grep -q '"installed":true'; do
  i=$((i + 1)); [ "$i" -le 60 ] || exit 1
  sleep 5
done

php -r '
    $tenants = json_decode(file_get_contents("/tenants/registry.json"), true, 512, JSON_THROW_ON_ERROR)["tenants"];
    foreach ($tenants as $tenant) {
        echo $tenant["name"], PHP_EOL;
    }
' > /tmp/nexo-tenants.txt

while IFS= read -r tenant; do
  [ -n "$tenant" ] || continue
  echo "Configurando proveedor Nextcloud keycloak-${tenant}..."
  occ user_oidc:provider "keycloak-${tenant}" \
    --clientid='nextcloud' \
    --clientsecret="${KC_NEXTCLOUD_CLIENT_SECRET}" \
    --discoveryuri="http://keycloak:8080/realms/nexo-${tenant}/.well-known/openid-configuration"     --endsessionendpointuri="${NEXO_URL}/keycloak/realms/nexo-${tenant}/protocol/openid-connect/logout"     --postlogouturi="${NEXO_URL}/voip-sso/entrar?salir=1"     --send-id-token-hint=1 \
    --unique-uid=0 \
    --check-bearer=1 \
    --mapping-uid='preferred_username' \
    --mapping-display-name='name' \
    --mapping-email='email' \
    --mapping-groups='groups' \
    --group-provisioning=1 \
    --group-whitelist-regex="/^${tenant}-(servicio-|area-|administradores\$|todos\$)/"
done < /tmp/nexo-tenants.txt

occ user_oidc:provider --output=json

# App que permite al administrador de empresa crear sectores y usuarios desde Nextcloud.
occ app:enable nexo_sync

# Teams (circles): solo los administradores de cada empresa pueden crear Teams.
occ config:app:set circles limit_circle_creation \
  --value="$(php -r '
    $t = json_decode(file_get_contents("/tenants/registry.json"), true, 512, JSON_THROW_ON_ERROR)["tenants"];
    echo implode(",", array_map(static fn ($x) => $x["name"] . "-administradores", $t));
  ')"

# Empresas para las que el proveedor habilitó la función de Asistente IA.
occ config:app:set nexo_sync assistant_available \
  --value="$(php -r '
    $t = json_decode(file_get_contents("/tenants/registry.json"), true, 512, JSON_THROW_ON_ERROR)["tenants"];
    echo implode(",", array_map(
        static fn ($x) => $x["name"],
        array_filter($t, static fn ($x) => !array_key_exists("ai_provider", $x) || $x["ai_provider"] !== null)
    ));
  ')"

# Grupos base de cada empresa (servicios, administradores y todos) para poder delegarlos.
while IFS= read -r tenant; do
  [ -n "$tenant" ] || continue
  occ group:add "${tenant}-administradores" >/dev/null 2>&1 || true
  occ group:add "${tenant}-todos" >/dev/null 2>&1 || true
done < /tmp/nexo-tenants.txt
php -r '
    foreach (json_decode(file_get_contents("/tenants/registry.json"), true)["tenants"] as $t) {
        foreach ($t["services"] ?? [] as $s) { echo $t["name"], "-servicio-", $s, PHP_EOL; }
        if (!array_key_exists("ai_provider", $t) || $t["ai_provider"] !== null) {
            echo $t["name"], "-servicio-asistente-ia", PHP_EOL;
        }
    }
' | while IFS= read -r group; do occ group:add "$group" >/dev/null 2>&1 || true; done

# Cuenta de servicio "Asistente IA" de cada empresa con el asistente habilitado
# (<empresa>.asistente-ia). El asistente escribe con ella los archivos que se le
# piden y los comparte con quien los pidió. Solo pertenece al grupo de servicio
# del asistente de su empresa (no se replica a Keycloak ni ve datos de nadie) y
# solo se crea si el operador define AI_FILES_PASSWORD; la clave nunca se imprime.
if [ -n "${AI_FILES_PASSWORD:-}" ]; then
  php -r '
      foreach (json_decode(file_get_contents("/tenants/registry.json"), true)["tenants"] as $t) {
          if (!array_key_exists("ai_provider", $t) || $t["ai_provider"] !== null) { echo $t["name"], PHP_EOL; }
      }
  ' | while IFS= read -r tenant; do
    account="${tenant}.asistente-ia"
    if occ user:info "$account" >/dev/null 2>&1; then
      OC_PASS="$AI_FILES_PASSWORD" occ user:resetpassword --password-from-env "$account" >/dev/null 2>&1 \
        || echo "AVISO: no se pudo actualizar la clave de $account" >&2
    else
      OC_PASS="$AI_FILES_PASSWORD" occ user:add --password-from-env --display-name="Asistente IA" "$account" >/dev/null 2>&1 \
        || echo "AVISO: no se pudo crear $account" >&2
    fi
    # Comparte grupo con quienes usan el asistente: asi la ven en Contactos y al
    # compartir sin abrir la lista de usuarios de otras empresas. nexo_sync no la
    # replica a Keycloak.
    occ group:adduser "${tenant}-servicio-asistente-ia" "$account" >/dev/null 2>&1 || true
  done
fi

# Cada empresa recibe entradas propias, visibles solo para sus grupos sincronizados.
php <<'PHP' > /tmp/nexo-tenant-sites.json
<?php
$tenants = json_decode(file_get_contents('/tenants/registry.json'), true, 512, JSON_THROW_ON_ERROR)['tenants'];
$sites = [];
$nextId = 1;
$addSite = static function ($name, $url, $groups, $redirect, $icon) use (&$sites, &$nextId) {
    // El id 6 esta reservado para el espacio de trabajo: la pagina de inicio
    // (core defaultpage) y la regla de Nginx que oculta esa entrada apuntan a
    // /apps/external/6. Sin esta reserva, al reescribir el menu el id 6 caia en
    // una empresa y la portada abria su videoconferencia.
    if ($nextId === 6) {
        $nextId = 7;
    }
    $id = $nextId++;
    $sites[$id] = [
        'id' => $id, 'name' => $name, 'url' => $url, 'lang' => '', 'type' => 'link',
        'device' => '', 'icon' => $icon, 'groups' => $groups, 'redirect' => $redirect,
    ];
};
foreach ($tenants as $tenant) {
    $name = $tenant['name'];
    foreach ([
        'telefonia' => ['Telefonía', "/$name/voip/embed.html"],
        'videoconferencia' => ['Videoconferencia', "/$name/jitsi/"],
        'chat' => ['Chat', "/$name/element/"],
    ] as $service => [$label, $path]) {
        if (in_array($service, $tenant['services'] ?? [], true)) {
            // redirect=true: el href del menu es la URL real de la empresa (no
            // la pagina envoltorio de External Sites). Asi el shell reconoce la
            // aplicacion por su ruta y la abre en una pestana propia.
            $addSite($label . ' · ' . strtoupper($name), $path, ["$name-servicio-$service"], true, "nexo-$service-v2.svg");
        }
    }
    // Formulario para programar una videoconferencia: crea el evento en el
    // Calendario de la persona con el enlace de una sala de Jitsi de su empresa.
    if (in_array('videoconferencia', $tenant['services'] ?? [], true)) {
        $addSite('Programar reunión · ' . strtoupper($name), '/airi/reunion?tenant=' . rawurlencode($name),
            ["$name-servicio-videoconferencia"], true, 'nexo-videoconferencia-v2.svg');
    }
    if (!array_key_exists('ai_provider', $tenant) || $tenant['ai_provider'] !== null) {
        $addSite('Asistente IA · ' . $tenant['display_name'], '/airi/?tenant=' . rawurlencode($name),
            ["$name-servicio-asistente-ia", "$name-administradores"], true, 'nexo-asistente-v2.svg');
    }
    // Asistencia y capacitación no son apps nativas de Nextcloud: se publican
    // como entradas de menú por empresa. El grupo todos incluye a todo el
    // personal y evita depender de que exista un sector.
    $addSite('Asistencia · ' . strtoupper($name), "/$name/attendance/",
        ["$name-todos", "$name-administradores"], true, 'nexo-asistencia-v2.svg');
    if (in_array('capacitacion', $tenant['services'] ?? [], true)) {
        $addSite('Capacitación · ' . strtoupper($name), "/$name/training/",
            ["$name-servicio-capacitacion", "$name-todos", "$name-administradores"], true, 'nexo-capacitacion-v2.svg');
    }
    // Aula de las instituciones educativas: entran los roles académicos
    // (apoderados solo en colegios). El servicio valida el rol en cada llamada.
    if (in_array('aula', $tenant['services'] ?? [], true)) {
        $roles = ['administradores', 'docentes', 'alumnos'];
        if (($tenant['institution_kind'] ?? '') === 'colegio') {
            $roles[] = 'apoderados';
        }
        $addSite('Aula · ' . $tenant['display_name'], "/$name/aula/",
            array_map(fn($role) => "$name-$role", $roles), true, 'nexo-capacitacion-v2.svg');
    }
}
$sites[6] = [
    'id' => 6, 'name' => 'Espacio de trabajo', 'url' => '/docs/workspace/',
    'lang' => '', 'type' => 'link', 'device' => '', 'icon' => 'external.svg',
    'groups' => [], 'redirect' => false,
];
ksort($sites);
echo json_encode((object) $sites, JSON_UNESCAPED_UNICODE | JSON_THROW_ON_ERROR);
PHP
# Iconos del menu: se copian al almacenamiento de External Sites (blanco y
# variante -dark para tema claro). La version va en el nombre para invalidar
# el globo que External Sites cachea 24 h cuando falta el archivo.
if ! ls /nexo-icons/nexo-*.svg >/dev/null 2>&1; then
    echo "ERROR: /nexo-icons esta vacio. Revisa el bind mount ./nextcloud/external-icons" >&2
    exit 1
fi
cat > /tmp/nexo-icons.php <<'PHP'
<?php
define('OC_CONSOLE', 1);
require_once '/var/www/html/lib/base.php';
$source = '/nexo-icons';
$version = 'v2';
// La clase correcta vive en OCP\Files\AppData; OCP\Files\IAppDataFactory no
// existe y hacia que el script fallara sin copiar ni un solo icono.
$appData = \OCP\Server::get(\OCP\Files\AppData\IAppDataFactory::class)->get('external');
try {
    $folder = $appData->getFolder('icons');
} catch (\OCP\Files\NotFoundException $e) {
    $folder = $appData->newFolder('icons');
}
$files = glob($source . '/nexo-*.svg');
if (!$files) {
    fwrite(STDERR, "ERROR: no hay iconos en $source\n");
    exit(1);
}
$errors = [];
foreach ($files as $file) {
    $base = basename($file);
    $dark = str_ends_with($base, '-dark.svg');
    $stem = $dark ? substr($base, 0, -strlen('-dark.svg')) : substr($base, 0, -strlen('.svg'));
    $name = $stem . '-' . $version . ($dark ? '-dark' : '') . '.svg';
    $content = file_get_contents($file);
    if ($content === false) {
        $errors[] = "no se pudo leer $file";
        continue;
    }
    try {
        $folder->getFile($name)->putContent($content);
    } catch (\OCP\Files\NotFoundException $e) {
        $folder->newFile($name)->putContent($content);
    }
    try {
        $stored = $folder->getFile($name);
        if ($stored->getSize() !== strlen($content)) {
            $errors[] = "$name quedo con " . $stored->getSize() . " bytes (esperado " . strlen($content) . ")";
        } else {
            echo "icono $name (" . $stored->getSize() . " bytes)\n";
        }
    } catch (\Throwable $e) {
        $errors[] = "no se pudo verificar $name: " . $e->getMessage();
    }
}
if ($errors) {
    fwrite(STDERR, "ERROR: " . implode('; ', $errors) . "\n");
    exit(1);
}
echo "Iconos versionados copiados y verificados en External Sites.\n";
PHP
chmod 644 /tmp/nexo-icons.php
if ! su -s /bin/sh www-data -c 'php /tmp/nexo-icons.php'; then
    echo "ERROR: no se pudieron copiar los iconos a External Sites." >&2
    exit 1
fi
rm -f /tmp/nexo-icons.php
# Comprobacion fisica del appdata: si el archivo no existe, External Sites
# devuelve el globo generico sin avisar.
DATA_DIR="$(occ config:system:get datadirectory)"
INSTANCE_ID="$(occ config:system:get instanceid)"
ICON_DIR="$DATA_DIR/appdata_$INSTANCE_ID/external/icons"
for src in /nexo-icons/nexo-*.svg; do
    base=$(basename "$src")
    case "$base" in
        *-dark.svg) name=$(echo "$base" | sed 's/-dark\.svg$//')-v2-dark.svg ;;
        *) name=$(echo "$base" | sed 's/\.svg$//')-v2.svg ;;
    esac
    if [ ! -s "$ICON_DIR/$name" ]; then
        echo "ERROR: falta el icono fisico $ICON_DIR/$name" >&2
        exit 1
    fi
done
echo "Iconos del menu presentes en $ICON_DIR."
occ config:app:set external sites --value="$(cat /tmp/nexo-tenant-sites.json)"
occ config:app:set external max_site --value="$(php -r 'echo max(array_keys(json_decode(file_get_contents("/tmp/nexo-tenant-sites.json"), true, 512, JSON_THROW_ON_ERROR)));')"
# La portada sigue siendo el espacio de trabajo en su URL canonica
# (/docs/workspace/ sirve el topbar de Nextcloud en primer nivel y el shell
# como iframe). Se fija aqui para que reescribir las entradas de empresa no
# la mueva.
occ config:app:set core defaultpage --value="/docs/workspace/"
