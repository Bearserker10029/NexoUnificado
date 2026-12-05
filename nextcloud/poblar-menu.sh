#!/bin/sh
# Pobla el menu unificado de Nextcloud (app External Sites) con las
# rutas reales detras del proxy Nginx (Documentos no va aqui: usa la app
# nativa de Archivos de Nextcloud). Se ejecuta desde el host, una vez
# desplegado el contenedor nexo-nextcloud (se puede volver a correr para
# agregar/actualizar entradas; es idempotente, siempre reescribe la lista
# completa de "sites").
#
# Uso:
#   ./nextcloud/poblar-menu.sh
#   docker exec nexo-nextcloud ... (lo hace el propio script via docker exec)
#
# Estructura verificada contra la version instalada (external 10.0.0, ver
# /var/www/html/custom_apps/external/lib/SitesManager.php dentro del
# contenedor): la app guarda sus entradas en la appconfig "external"/"sites"
# como un objeto JSON indexado por id, con los campos id, name, url, lang,
# type, device, icon, groups y redirect. No existe un comando "occ" propio
# para altas/bajas, asi que se escribe ese JSON directamente con
# "occ config:app:set external sites".
#
# Las URLs son relativas al mismo origen (sin esquema/host) para que el
# navegador las resuelva contra "https://<NEXO_HOST>:8443" sin importar el
# valor de NEXO_HOST, y para que la sesion de Nextcloud/Keycloak no se pierda
# al saltar de servicio (ver README > "Cambio de IP o de nombre de host").
set -eu

CONTENEDOR="${1:-nexo-nextcloud}"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"

# La configuracion de Whiteboard necesita el mismo secreto y host que .env.
# Se leen solo esas dos claves para no ejecutar el archivo .env como script.
if [ -z "${WHITEBOARD_JWT_SECRET:-}" ] && [ -f "$ROOT/.env" ]; then
  WHITEBOARD_JWT_SECRET=$(sed -n 's/^WHITEBOARD_JWT_SECRET=//p' "$ROOT/.env" | head -1 | tr -d '\r')
fi
if [ -z "${NEXO_HOST:-}" ] && [ -f "$ROOT/.env" ]; then
  NEXO_HOST=$(sed -n 's/^NEXO_HOST=//p' "$ROOT/.env" | head -1 | tr -d '\r')
fi
NEXO_HOST="${NEXO_HOST:-127.0.0.1}"

occ() {
  docker exec --user www-data "$CONTENEDOR" php occ "$@"
}

echo "Habilitando la app External Sites en $CONTENEDOR..."
occ app:install external >/dev/null 2>&1 || occ app:enable external

# App propia de Nextcloud que sirve el layout embebido (sin <header>) a las
# aplicaciones que carga Nexo Workspace dentro de sus iframes.
echo "Habilitando la app Nexo Workspace (layout embebido)..."
if ! occ app:enable nexo_workspace >/dev/null 2>&1; then
  echo "ERROR: no se pudo habilitar nexo_workspace. Revisa el montaje ./nextcloud/apps/nexo_workspace." >&2
  exit 1
fi

# Apps oficiales de trabajo compartido. El script se puede repetir: si ya
# estan instaladas solo se asegura que sigan habilitadas.
for app in forms deck calendar whiteboard; do
  if ! occ app:list --enabled --output=json 2>/dev/null | grep -q "\"$app\""; then
    occ app:install "$app" >/dev/null 2>&1 || true
  fi
  if ! occ app:enable "$app" >/dev/null 2>&1; then
    echo "AVISO: no se pudo instalar o habilitar la app $app." >&2
  fi
done

if occ app:list --enabled --output=json 2>/dev/null | grep -q '"whiteboard"'; then
  if [ -z "${WHITEBOARD_JWT_SECRET:-}" ]; then
    echo "ERROR: define WHITEBOARD_JWT_SECRET (o agregalo a .env) para configurar Whiteboard." >&2
    exit 1
  fi
  occ config:app:set whiteboard collabBackendUrl \
    --value="https://${NEXO_HOST}:8443/whiteboard"
  occ config:app:set whiteboard jwt_secret_key \
    --type=string --value="$WHITEBOARD_JWT_SECRET" --no-interaction
  echo "Whiteboard configurado contra https://${NEXO_HOST}:8443/whiteboard."
else
  echo "AVISO: Whiteboard no quedo habilitado; revisa la instalacion de la app." >&2
fi

# Iconos propios del menu (Telefonia, Videoconferencia, Chat, Asistente IA).
# External Sites los sirve desde su appdata y usa automaticamente la variante
# -dark en tema claro. Los SVG viven en nextcloud/external-icons. La version va
# en el nombre (nexo-chat-v2.svg) para invalidar el globo cacheado 24 h.
ICONS_DIR="$(cd "$(dirname "$0")" && pwd)/external-icons"
if [ -d "$ICONS_DIR" ] && ls "$ICONS_DIR"/nexo-*.svg >/dev/null 2>&1; then
  for icon in "$ICONS_DIR"/nexo-*.svg; do
    docker cp "$icon" "$CONTENEDOR:/tmp/$(basename "$icon")" >/dev/null
  done
  cat > /tmp/nexo-icons.php <<'PHP'
<?php
define('OC_CONSOLE', 1);
require_once '/var/www/html/lib/base.php';
$source = '/tmp';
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
  docker cp /tmp/nexo-icons.php "$CONTENEDOR:/tmp/nexo-icons.php" >/dev/null
  if ! docker exec --user www-data "$CONTENEDOR" php /tmp/nexo-icons.php; then
    docker exec "$CONTENEDOR" rm -f /tmp/nexo-icons.php /tmp/nexo-*.svg || true
    rm -f /tmp/nexo-icons.php
    echo "ERROR: no se pudieron copiar los iconos a External Sites." >&2
    exit 1
  fi
  docker exec "$CONTENEDOR" rm -f /tmp/nexo-icons.php /tmp/nexo-*.svg
  rm -f /tmp/nexo-icons.php
  # External Sites sustituye en silencio cualquier icono ausente por
  # external.svg, asi que se comprueba tambien el archivo fisico del appdata.
  DATA_DIR="$(occ config:system:get datadirectory)"
  INSTANCE_ID="$(occ config:system:get instanceid)"
  ICON_DIR="$DATA_DIR/appdata_$INSTANCE_ID/external/icons"
  for src in "$ICONS_DIR"/nexo-*.svg; do
    base=$(basename "$src")
    case "$base" in
      *-dark.svg) name=$(echo "$base" | sed 's/-dark\.svg$//')-v2-dark.svg ;;
      *) name=$(echo "$base" | sed 's/\.svg$//')-v2.svg ;;
    esac
    if ! docker exec "$CONTENEDOR" test -s "$ICON_DIR/$name"; then
      echo "ERROR: falta el icono fisico $ICON_DIR/$name" >&2
      exit 1
    fi
  done
  echo "Iconos propios cargados y verificados en External Sites."
else
  echo "ERROR: no se encontraron iconos en $ICONS_DIR; External Sites mostraria el globo generico." >&2
  exit 1
fi

# JSON que espera SitesManager::getSites(): objeto indexado por id (como
# string), con name/url relativa/tipo "link"/icon/device "" (todos)/groups
# vacio (visible para todos) y redirect=false (abre en iframe dentro de
# Nextcloud). No hay entrada de "Documentos": la app nativa de Archivos de
# Nextcloud ya cumple esa funcion (icono de apps, arriba a la izquierda), y
# agregarla aqui solo duplicaba Nextcloud embebido dentro de si mismo.
SITES_JSON=$(cat <<'JSON'
{
  "1": {"id": 1, "name": "Telefonía", "url": "/voip/embed.html", "lang": "", "type": "link", "device": "", "icon": "nexo-telefonia-v2.svg", "groups": [], "redirect": false},
  "2": {"id": 2, "name": "Videoconferencia", "url": "/jitsi/", "lang": "", "type": "link", "device": "", "icon": "nexo-videoconferencia-v2.svg", "groups": [], "redirect": false},
  "3": {"id": 3, "name": "Chat", "url": "/element/", "lang": "", "type": "link", "device": "", "icon": "nexo-chat-v2.svg", "groups": [], "redirect": false},
  "4": {"id": 4, "name": "Monitoreo", "url": "/grafana/", "lang": "", "type": "link", "device": "", "icon": "external.svg", "groups": ["admin"], "redirect": false},
  "5": {"id": 5, "name": "Asistente IA", "url": "/airi/", "lang": "", "type": "link", "device": "", "icon": "nexo-asistente-v2.svg", "groups": [], "redirect": true},
  "6": {"id": 6, "name": "Espacio de trabajo", "url": "/docs/workspace/", "lang": "", "type": "link", "device": "", "icon": "external.svg", "groups": [], "redirect": false},
  "7": {"id": 7, "name": "Asistencia", "url": "/attendance/", "lang": "", "type": "link", "device": "", "icon": "nexo-asistencia-v2.svg", "groups": [], "redirect": true}
}
JSON
)

# --- "Monitoreo" queda restringido al grupo integrado "admin" (solo
# nexo_admin y quien mas se agregue con "occ group:adduser admin <usuario>"
# lo ve en el menu); el resto de entradas no tiene "groups" y es visible
# para todas las personas usuarias.
#
# Para restringir cualquier otra entrada a un grupo propio (asignar
# servicios por cliente), agrega el/los nombres de grupo en "groups", por
# ejemplo para que solo lo vea el grupo "clienteA" creado con
# "occ group:add clienteA":
#   "groups": ["clienteA"]
# Si "groups" queda vacio, la entrada es visible para todas las personas
# usuarias.

echo "Escribiendo las 7 entradas en la appconfig de External Sites..."
occ config:app:set external sites --value="$SITES_JSON"
occ config:app:set external max_site --value=7

# Nexo Workspace es la pagina inicial en su URL canonica /docs/workspace/
# (aqui Nextcloud muestra su topbar y el shell va como iframe). Al ser una
# pagina predeterminada de core, se aplica tambien a usuarios con otra
# preferencia guardada y despues del login OIDC.
occ config:app:set core defaultpage --value="/docs/workspace/"

echo "Verificando que lo guardado sea JSON valido con la forma esperada..."
occ config:app:get external sites | docker exec -i "$CONTENEDOR" php -r '
  $sites = json_decode(stream_get_contents(STDIN), true);
  if (!is_array($sites) || count($sites) < 1) { fwrite(STDERR, "JSON invalido o vacio\n"); exit(1); }
  foreach ($sites as $id => $s) {
    foreach (["id","name","url","lang","type","device","icon","groups","redirect"] as $campo) {
      if (!array_key_exists($campo, $s)) { fwrite(STDERR, "Falta el campo $campo en el sitio $id\n"); exit(1); }
    }
  }
  echo "OK: " . count($sites) . " entradas con la estructura esperada.\n";
' 2>&1 || {
  echo "ADVERTENCIA: no se pudo verificar automaticamente. Revisa a mano con:" >&2
  echo "  docker exec --user www-data $CONTENEDOR php occ config:app:get external sites" >&2
}

echo "Listo. Entra a Nextcloud y revisa el menu (icono de apps, arriba a la izquierda)."
echo "Si una version mas nueva de la app 'external' cambio esta estructura, ajusta"
echo "este script: dentro del contenedor, revisa"
echo "  docker exec $CONTENEDOR cat /var/www/html/custom_apps/external/lib/SitesManager.php"
