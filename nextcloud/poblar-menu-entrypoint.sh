#!/bin/sh
# Version "contenedor" de nextcloud/poblar-menu.sh: mismas entradas y misma
# logica, pero pensada para correr DENTRO de un contenedor con el volumen de
# datos de Nextcloud montado (occ local, sin "docker exec" desde el host),
# para que "docker compose up -d" deje el menu poblado solo, sin pasos
# manuales. Si cambias las entradas, edita las DOS copias (este archivo y
# nextcloud/poblar-menu.sh, que sigue sirviendo para reasignar grupos a mano
# sin tener que reiniciar nada).
set -eu
cd /var/www/html

occ() {
  # "-- occ $@" preserva cada argumento como unidad (el JSON de --value
  # trae saltos de linea: con "php occ $*" se re-interpretan como comandos
  # nuevos dentro del "-c" de su, rompiendo el valor a la mitad). El primer
  # valor tras "--" se vuelve $0 dentro del "-c" (no $1), por eso el "occ"
  # de relleno: sin el, el primer argumento real se pierde.
  su -s /bin/sh www-data -c 'exec php occ "$@"' -- occ "$@"
}

echo "Esperando a que Nextcloud termine la instalacion inicial..."
i=0
until occ status --output=json 2>/dev/null | grep -q '"installed":true'; do
  i=$((i + 1))
  if [ "$i" -gt 60 ]; then
    echo "Nextcloud no reporto 'installed:true' a tiempo. Revisa 'docker logs nexo-nextcloud'." >&2
    exit 1
  fi
  sleep 5
done

echo "Habilitando la app External Sites..."
occ app:install external >/dev/null 2>&1 || occ app:enable external

# App propia de Nextcloud que sirve el layout embebido (sin <header>) a las
# aplicaciones que carga Nexo Workspace dentro de sus iframes. Es independiente
# de nexo_sync: solo registra un middleware global.
echo "Habilitando la app Nexo Workspace (layout embebido)..."
if ! occ app:enable nexo_workspace >/dev/null 2>&1; then
  echo "ERROR: no se pudo habilitar nexo_workspace. Revisa el montaje ./nextcloud/apps/nexo_workspace." >&2
  exit 1
fi

# Apps oficiales de trabajo compartido: formularios, tableros, calendario y
# pizarra. Si el servidor no tiene acceso a la tienda de apps se avisa y se
# continua: el resto de Nexo sigue funcionando.
for app in forms deck calendar whiteboard; do
  if ! occ app:list --enabled --output=json 2>/dev/null | grep -q "\"$app\""; then
    occ app:install "$app" >/dev/null 2>&1 || true
  fi
  if ! occ app:enable "$app" >/dev/null 2>&1; then
    echo "AVISO: no se pudo instalar o habilitar la app $app." >&2
  fi
done

# Whiteboard necesita el servidor WebSocket incluso para guardar una pizarra
# de una sola persona. La URL es la que ve el navegador y el secreto debe
# coincidir con JWT_SECRET_KEY de nextcloud-whiteboard.
if occ app:list --enabled --output=json 2>/dev/null | grep -q '"whiteboard"'; then
  : "${WHITEBOARD_JWT_SECRET:?Falta WHITEBOARD_JWT_SECRET}"
  occ config:app:set whiteboard collabBackendUrl \
    --value="https://${NEXO_HOST:-localhost}:8443/whiteboard"
  occ config:app:set whiteboard jwt_secret_key \
    --type=string --value="$WHITEBOARD_JWT_SECRET" --no-interaction
  echo "Whiteboard configurado contra https://${NEXO_HOST:-localhost}:8443/whiteboard."
else
  echo "AVISO: Whiteboard no quedo habilitado; revisa la instalacion de la app." >&2
fi

# Nextcloud crea el iframe exterior; sin este allow, Chromium bloquea el
# microfono aunque /voip/embed.html lo habilite en su propio iframe interior.
EXTERNAL_FRAME="/var/www/html/custom_apps/external/templates/frame.php"
if [ -f "$EXTERNAL_FRAME" ] && ! grep -q 'allow="microphone; camera"' "$EXTERNAL_FRAME"; then
  sed -i 's/allowfullscreen><\/iframe>/allow="microphone; camera" allowfullscreen><\/iframe>/' "$EXTERNAL_FRAME"
  echo "Permisos de microfono/camara habilitados en el iframe de External Sites."
fi

# Iconos propios del menu (Telefonia, Videoconferencia, Chat, Asistente IA).
# Llegan por el bind mount ./nextcloud/external-icons:/nexo-icons:ro. External
# Sites los sirve desde su appdata y usa automaticamente la variante -dark.
# La version va en el nombre (nexo-chat-v2.svg) para que ningun navegador
# conserve durante 24 h el globo generico cacheado con el nombre anterior.
if [ -d /nexo-icons ] && ls /nexo-icons/nexo-*.svg >/dev/null 2>&1; then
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
  # External Sites sustituye en silencio cualquier icono ausente por
  # external.svg, asi que se comprueba tambien el archivo fisico del appdata.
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
else
  echo "ERROR: /nexo-icons sin iconos nexo-*.svg; External Sites mostraria el globo generico." >&2
  exit 1
fi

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

# En multiempresa no se escribe: al repetirse solo esta tarea (por ejemplo,
# "docker compose up" de un servicio que depende de ella) borraria las entradas
# por empresa, y con ellas Capacitacion y el Asistente de cada una.
if [ "${NEXO_MULTIEMPRESA:-}" = "1" ]; then
  echo "Multiempresa: el menu por empresa lo escribe nextcloud-tenants-init."
else
  echo "Escribiendo las 7 entradas en la appconfig de External Sites..."
  occ config:app:set external sites --value="$SITES_JSON"
  occ config:app:set external max_site --value=7
fi

# Pagina inicial: el espacio de trabajo en su URL canonica (/docs/workspace/
# sirve el topbar de Nextcloud en primer nivel y el shell como iframe).
# defaultpage tiene prioridad sobre defaultapp y sobre preferencias
# personales, asi que el espacio de trabajo aparece al entrar y despues del
# login OIDC.
occ config:app:set core defaultpage --value="/docs/workspace/"

# Presentacion: sin archivos ni evento de ejemplo para usuarios nuevos, marca
# Nexo y un panel de inicio util. Todo es tolerante a fallos: si algun ajuste
# no existe en esta version de Nextcloud solo se avisa y el resto sigue.
echo "Ajustando la presentacion (marca, contenido de ejemplo y panel de inicio)..."
# Plantilla de usuarios nuevos: solo un Readme.md de bienvenida de Nexo (sin los
# archivos de ejemplo de Nextcloud). Vive en el volumen compartido para que la
# lea el contenedor de Nextcloud al crear cada usuario.
if [ -f /nexo-branding/skeleton/Readme.md ]; then
  rm -rf /var/www/html/nexo-skeleton
  mkdir -p /var/www/html/nexo-skeleton
  cp /nexo-branding/skeleton/Readme.md /var/www/html/nexo-skeleton/Readme.md
  chown -R www-data:www-data /var/www/html/nexo-skeleton 2>/dev/null || true
  occ config:system:set skeletondirectory --value="/var/www/html/nexo-skeleton" || echo "AVISO: no se pudo fijar skeletondirectory." >&2
else
  occ config:system:set skeletondirectory --value="" || echo "AVISO: no se pudo vaciar skeletondirectory." >&2
fi
# Aislamiento entre empresas: contactos y busquedas solo muestran a quienes
# comparten grupo (cada empresa tiene los suyos). La cuenta Asistente IA de la
# empresa sigue apareciendo al compartir porque nexo_sync la ofrece por separado.
occ config:app:set core shareapi_restrict_user_enumeration_to_group --value=yes || true
occ config:app:set dav create_example_event --type=boolean --value=false || true
occ config:app:set dav create_example_contact --type=boolean --value=false || true
# Solo afecta a usuarios sin un panel guardado; los que ya lo cambiaron lo conservan.
occ config:app:set dashboard layout --value="calendar,deck,activity" || true
occ theming:config name "Nexo Unificado" || echo "AVISO: no se pudo fijar el nombre." >&2
occ theming:config slogan "Comunicaciones unificadas para tu empresa" || true
occ theming:config primary_color "#1B6FE0" || occ theming:config color "#1B6FE0" || true
if [ -f /nexo-branding/fondo.png ]; then
  occ theming:config background /nexo-branding/fondo.png || echo "AVISO: no se pudo aplicar el fondo de Nexo." >&2
fi
# Logo de Nexo Unificado (el del banner del README) en lugar del de Nextcloud: logo de
# la pagina de acceso, de la cabecera y favicon.
if [ -f /nexo-branding/logo.svg ]; then
  for key in logo logoheader favicon; do
    occ theming:config "$key" /nexo-branding/logo.svg || echo "AVISO: no se pudo aplicar $key de Nexo." >&2
  done
fi
# Sin asistente de bienvenida ni archivos recomendados de Nextcloud al entrar.
occ app:disable firstrunwizard || true
occ app:disable recommendations || true


if [ "${NEXO_MULTIEMPRESA:-}" != "1" ]; then
  echo "Menu unificado poblado (Telefonía, Videoconferencia, Chat, Monitoreo, Asistente IA, Espacio de trabajo, Asistencia)."
  echo "Monitoreo queda restringido al grupo 'admin'. Para reasignar grupos sin"
  echo "reiniciar nada, usa ./nextcloud/poblar-menu.sh desde el host."
fi
