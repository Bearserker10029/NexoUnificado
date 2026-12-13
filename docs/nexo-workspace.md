# Nexo Workspace Shell (pestañas + vista dividida)

Servicio propio en Go que permite trabajar con dos aplicaciones de la
plataforma a la vez (por ejemplo AIRI y Office/Collabora) sin cerrar ni
volver a abrir nada entre navegaciones.

No es una app de Nextcloud (las apps de Nextcloud siguen siendo PHP): es un
servicio independiente que sirve un shell con pestañas y sirve las
aplicaciones dentro de `iframe`s **del mismo origen HTTPS**, de modo que
comparten las cookies de sesión de Keycloak/Nextcloud.

```
nexo-workspace/
  main.go                    servidor HTTP, apagado ordenado, --healthcheck
  config.go                  variables de entorno
  handlers.go                rutas, API JSON, cabeceras y assets
  identity.go                identidad a partir de las cookies ya existentes
  apps.go                    catálogo de aplicaciones (configurable)
  state.go                   persistencia por usuario + validación del estado
  tenants.go                 registro de empresas (multiempresa)
  templates/shell.html       plantilla html/template embebida
  static/app.js              interfaz (pestañas, split, divisor, persistencia)
  static/workspace-state.js  máquina de estado pura (compartida con las pruebas)
  static/app.css             estilos
  apps.json                  tabla de rutas del menú (ver sección 5)
  tests/workspace-state.test.js  pruebas de la máquina de estado (node --test)
  Dockerfile                 multietapa, binario estático, UID 10001
```

Dependencias de runtime: **ninguna**. Solo biblioteca estándar de Go (no hay
`go.sum`). No se valida ningún JWT: la identidad se deduce de las cookies ya
firmadas por el resto de la plataforma, así que no hace falta `golang-jwt`.
Compilación con `CGO_ENABLED=0`.

---

## 1. Puesta en marcha

El servicio ya está declarado en `docker-compose.yml` y publicado por Nginx
en `/docs/workspace/`, dentro del prefijo de Nextcloud para que viaje su cookie
de sesión. La ruta antigua `/workspace/` redirige a la nueva.

La URL canónica es `/docs/workspace/`. En la navegación de primer nivel
Nginx reescribe por dentro la petición a la página de External Sites id 6,
de modo que el topbar de Nextcloud queda arriba, debajo la barra de
pestañas y, a continuación, solo el contenido de la aplicación activa.
Esa página incrusta de nuevo `/docs/workspace/` como iframe y ese pedido
(`Sec-Fetch-Dest: iframe`) es el que recibe el shell. No hay bucle porque
cada contexto de navegación recibe una respuesta distinta. El shell no
tiene menú propio: su menú de aplicaciones es el de Nextcloud (la rejilla
del topbar), que abre o reutiliza una pestaña de Workspace en lugar de
navegar. Abrir la URL en una pestaña del navegador muestra exactamente
esa misma página, así que no existe modo independiente.

### Cabecera interna de Nextcloud (app `nexo_workspace`)

Las apps de Nextcloud abiertas en un `iframe` traerían su propia cabecera
(logo, buscador y menú): un Nextcloud dentro de otro. Ocultarla con CSS
después del `load` produce un parpadeo, así que se elimina **en origen**: la
app `nextcloud/apps/nexo_workspace` registra un middleware global
(`EmbeddedLayoutMiddleware`) que, cuando la petición llega destinada a un
`iframe` (`Sec-Fetch-Dest: iframe|frame`) y el path pertenece a una app
embebible (`files`, `dashboard`, `photos`, `activity`, `circles`,
`nexo_sync`, `office`/`richdocuments`), retira el bloque `<header id="header">` del HTML ya
renderizado en `beforeOutput`, y anula la reserva de alto del topbar
(`:root{--header-height:0px}`): el layout de usuario posiciona el contenido
con ese margen y, sin cabecera, quedaría un hueco azul antes de la app.

El documento conserva el layout completo de usuario (`body-user`), con el
nonce de la CSP, los estados iniciales y todos los scripts: renderizar con el
layout base (`RENDER_AS_BASE`) dejaba las apps rotas (Files y Dashboard no
llegaban a arrancar su aplicación Vue). Así el contenido empieza pegado al
borde del `iframe` y la cabecera no llega a existir en el documento.

La app no tiene rutas ni interfaz propia; se monta en `docker-compose.yml`
(`./nextcloud/apps/nexo_workspace:/var/www/html/custom_apps/nexo_workspace:ro`)
y se habilita en `nextcloud/poblar-menu-entrypoint.sh`. Si se quiere embeber
otra app de Nextcloud sin cabecera, hay que añadirla a `EMBEDDED_APPS` en
`lib/Middleware/EmbeddedLayoutMiddleware.php`.
`nextcloud/poblar-menu-entrypoint.sh` mantiene esa entrada con
`redirect: false` y configura `/docs/workspace/` como `core defaultpage`; por
eso Workspace es la página inicial después del login OIDC y `/docs/` no cae en
el Dashboard. La entrada «Espacio de trabajo» no aparece en la rejilla: la app
External Sites no permite ocultar una entrada sin ocultar también su página
(`getSiteById` filtra por grupos), así que Nginx inserta un estilo que oculta
solo ese enlace. La antigua `/docs/apps/dashboard/` redirige a esta vista,
salvo dentro de un `iframe`, donde sirve el Dashboard real.

Sin pestañas abiertas (al entrar o al cerrar la última) el panel principal
muestra el **Dashboard de Nextcloud** como vista de inicio. No es una pestaña:
no se guarda en el estado y desaparece al abrir una aplicación. La entrada
«Dashboard» del menú vuelve a esa vista sin cerrar las pestañas abiertas.

```bash
docker compose build nexo-workspace
docker compose up -d nexo-workspace
docker compose logs -f nexo-workspace
curl -k https://<NEXO_HOST>:8443/docs/workspace/    # 302 al login si no hay sesión
```

Entradas al menú: `nextcloud/poblar-menu-entrypoint.sh` y
`nextcloud/poblar-menu.sh` mantienen la entrada **«Espacio de trabajo»**
(`/docs/workspace/`, con `redirect: false`) y cargan los iconos propios de
Telefonía, Videoconferencia, Chat y Asistente IA desde
`nextcloud/external-icons` en el almacenamiento de External Sites. El menú y la
página inicial se repueblan solos en cada `docker compose up -d`; el script del
host permite reaplicarlos sin reiniciar.

Los iconos se copian con nombre versionado (`nexo-telefonia-v2.svg`, …) para
invalidar la caché de 24 h de External Sites, que sustituye en silencio un
icono ausente por el globo genérico `external.svg`; los tres scripts de menú
verifican que el archivo exista físicamente en el appdata
(`appdata_<id>/external/icons`) y fallan si falta. La clase correcta para
escribir en ese appdata es `\OCP\Files\AppData\IAppDataFactory` (la interfaz
`\OCP\Files\IAppDataFactory` no existe: con ella el script terminaba sin copiar
nada).

En multiempresa, `nextcloud/tenants-oidc-setup.sh` añade una entrada por
servicio y empresa (`Telefonía · ACME`, `Chat · EDU`, …) con `redirect: true`,
de modo que el `href` del menú es la URL real de la app de la empresa
(`/{empresa}/voip/embed.html`, `/{empresa}/jitsi/`, `/{empresa}/element/`,
`/airi/?tenant={empresa}`) y el shell la reconoce por su ruta. El `id` 6 de
External Sites queda **reservado** para «Espacio de trabajo» (es la
`core defaultpage` y la entrada que Nginx oculta de la rejilla) y el script
vuelve a fijar `defaultpage` después de reescribir las entradas, para que la
portada no caiga en un servicio de una empresa.

En ese modo `nextcloud-menu-init` no escribe la lista base
(`NEXO_MULTIEMPRESA=1`). Antes, al repetirse solo esa tarea, el menú perdía las
entradas por empresa: desaparecía Capacitación y el Asistente se abría sin
empresa («El asistente está deshabilitado para tu empresa»). Para reescribir el
menú por empresa a mano:

```sh
docker compose up -d --no-deps --force-recreate nextcloud-tenants-init
```

Comprobación de salud:

```bash
docker compose exec nexo-workspace /app/nexo-workspace --healthcheck
# o directamente
curl http://127.0.0.1:8080/healthz     # dentro del contenedor
```

### Variables de entorno

| Variable | Por defecto | Descripción |
| --- | --- | --- |
| `PORT` | `8080` | Puerto interno del servicio. |
| `NEXO_WORKSPACE_BASE_PATH` | `/docs/workspace/` | Ruta pública. Nginx la informa además con `X-Forwarded-Prefix`. |
| `NEXO_WORKSPACE_LOGIN_URL` | `/voip-sso/entrar` | A dónde se redirige cuando no hay sesión. |
| `NEXO_WORKSPACE_DATA` | `/data` | Carpeta del archivo de estado (`workspace-state.json`). |
| `NEXO_WORKSPACE_APPS` | `/config/apps.json` | Catálogo de aplicaciones. Si no existe, se usa la copia de `apps.json` incorporada al compilar. |
| `NEXO_WORKSPACE_TENANTS` | `/tenants/registry.json` | Registro de empresas (opcional). |
| `NEXO_WORKSPACE_MAX_TABS` | `24` | Máximo de pestañas por persona (1–64). |
| `NEXO_WORKSPACE_IDENTITY_SCOPE` | `global` | `global` = clave por UID; `realm` = clave por UID **y** realm de Keycloak. |
| `NEXO_WORKSPACE_IFRAME_SANDBOX` | *(vacío)* | Valor del atributo `sandbox` de los `iframe`. Vacío = sin sandbox. |
| `VOIP_SESSION_SECRET` | *(vacío)* | Clave de la cookie `nexo_voip`. Permite reconocer la sesión de OIDC/Keycloak sin pedir un login nuevo. |
| `AI_SESSION_SECRET` | *(vacío)* | Clave de la cookie `nexo_assistant` (AIRI) y del cifrado de sus permisos de Nextcloud. Opcional, pero vacía las sesiones en cada reinicio. |
| `NEXTCLOUD_INTERNAL_URL` | *(vacío)* | URL interna de Nextcloud para consultar la sesión por OCS. |
| `NEXTCLOUD_HOST` | *(vacío)* | Cabecera `Host` que se envía a Nextcloud (para que acepte el dominio externo). |

En `docker-compose.yml` el servicio usa `VOIP_SESSION_SECRET`,
`NEXTCLOUD_INTERNAL_URL=http://nextcloud`, `NEXTCLOUD_HOST=${NEXO_HOST}` y
monta `./tenants` en modo lectura.

---

## 2. Flujo de autenticación (sin login duplicado)

El shell **no** implementa autenticación propia. Para cada petición deduce la
identidad de la sesión que ya existe en el navegador, en este orden:

1. **Cookie `nexo_voip`** (firmada con `VOIP_SESSION_SECRET`, el mismo esquema
   HMAC-SHA256 que usa `voip-gateway`): aporta el `sub` de Keycloak, el
   usuario y la empresa (`tenant`).
2. **Cookie `nexo_assistant`** (firmada con `AI_SESSION_SECRET`): aporta el
   `sub` y el `issuer` de Keycloak de la sesión de AIRI.
3. **Sesión de Nextcloud**: se consulta `GET /ocs/v2.php/cloud/user?format=json`
   en la URL interna de Nextcloud reenviando únicamente las cookies `nc_*` /
   `oc_*` del navegador. La respuesta es la que Nextcloud ya usa para saber
   quién está dentro, así que no se duplica ninguna validación.

Si ninguna de las tres existe, el shell responde **302** a
`/voip-sso/entrar?next=<ruta actual>`; la API responde `401` con la URL de
login. La pestaña de la API no se renderiza sin sesión.

### Clave de persistencia por persona

La clave no es global: es el hash SHA-256 de `uid:<UID en minúsculas>`, donde
el UID es el identificador de Nextcloud o el `preferred_username` de Keycloak
(son el mismo valor: `nextcloud/apps/nexo_sync` crea la cuenta de Keycloak
con el UID de Nextcloud). Con `NEXO_WORKSPACE_IDENTITY_SCOPE=realm` se añade el
issuer de Keycloak a la clave, por si dos realms tuvieran usuarios homónimos.

La ventaja de usar el UID es que la persona conserva sus pestañas aunque
entre por Nextcloud, por AIRI o por el gateway de telefonía: la clave es la
misma en los tres casos.

---

## 3. Persistencia de las pestañas

Dos capas, con el servidor como fuente de verdad:

* **Servidor** — `workspace-state.json` (volumen `workspace_data`), una entrada
  por identidad. La escritura es atómica (archivo temporal + `rename`) y el
  archivo se escribe con permisos `0600`. El estado se valida **siempre** en el
  servidor antes de guardarlo.
* **Navegador** — espejo en `localStorage` (`nexo-workspace-state:<uid>`). Se
  usa para restaurar al instante si el servidor todavía no tiene estado para
  esa persona; a partir de ahí manda el servidor.

Estado guardado por persona:

```json
{
  "tabs": [
    {"id": "t1", "appId": "airi", "url": "/airi/", "title": "AIRI"},
    {"id": "t2", "appId": "office", "url": "/docs/apps/office/", "title": "Office (Collabora)"}
  ],
  "activeTab": "t1",
  "secondTab": "t2",
  "split": {"enabled": true, "orientation": "horizontal", "ratio": 0.5}
}
```

La URL de cada pestaña se actualiza sola: cuando la aplicación incrustada
navega dentro de su ruta registrada, el shell memoriza la ruta exacta (por
ejemplo `/docs/apps/files/?dir=/Documentos`) y la restaura al recargar. Los
parámetros de un solo uso (`loginToken`, `code`, `state`, `nonce`,
`session_state`) **no se persisten**: se quitan al guardar (cliente y
servidor) y al restaurar un estado antiguo. Si se guardaran, al recargar la
aplicación reintentaría consumir un token ya gastado y la sesión se rompería
(Element mostraba «No hemos podido iniciar tu sesión» y pedía verificar un
device nuevo en cada recarga, porque cada reintento creaba una sesión SSO
nueva).

Al entrar se restauran las pestañas, la orientación y la proporción, pero la
vista dividida **no se reactiva automáticamente**: el panel principal ocupa el
100 % y Dividir sigue siendo una acción manual. Abrir una segunda pestaña
tampoco activa el split.

API:

| Método | Ruta | Descripción |
| --- | --- | --- |
| `GET` | `/healthz` | Salud del servicio (sin sesión). |
| `GET` | `/docs/workspace/` | El shell (HTML). Con `Sec-Fetch-Dest: document`, Nginx sirve en su lugar la página de Nextcloud que lo incrusta. |
| `GET` | `/docs/workspace/api/bootstrap` | Identidad + catálogo + estado guardado, en una sola petición. |
| `GET` | `/docs/workspace/api/state` | Estado guardado de la persona. |
| `PUT` | `/docs/workspace/api/state` | Guarda el estado (JSON, máx. 64 KiB). |

---

## 4. Uso del shell

* **Menú de aplicaciones de Nextcloud** (la rejilla del topbar): dentro de
  Nextcloud sustituye al lanzador de Workspace. Al elegir una aplicación se
  crea y activa su pestaña; si ya estaba abierta, se reutiliza en lugar de
  duplicarla. Las entradas que apuntan al propio Workspace se ignoran para no
  recargar ni anidar el shell; **Dashboard** muestra la vista de inicio.
* **Vista de inicio**: cuando no hay pestañas, el panel principal muestra el
  Dashboard de Nextcloud. Al abrir una aplicación desaparece y, al cerrar la
  última pestaña, vuelve.
* **Barra de pestañas**: siempre visible, incluso sin pestañas abiertas. Se
  desplaza horizontalmente cuando hay muchas.
* **Pestañas**: clic para activar, `×` para cerrar, clic con el botón central
  para cerrar, arrastrar para reordenar. `←`/`→` mueven el foco.
* **Dividir / Unir** y **Lado a lado / Uno sobre otro**: están fijos al extremo
  derecho de la barra de pestañas. Dividir usa la pestaña activa y otra
  pestaña; con menos de dos avisa y no hace nada.
* **Separador**: se arrastra con el ratón o el dedo; con el teclado se mueve
  con las flechas (`Inicio`/`Fin` para los extremos) y expone
  `role="separator"` con `aria-valuenow`.
* **Pantallas pequeñas** (< 640 px): se fuerza un solo panel.

Los `iframe` se crean **una sola vez** en el contenedor estable `#frames` y
**nunca se destruyen ni se reinsertan**: cambiar de pestaña, dividir/unir,
cambiar la orientación, mover el divisor o reordenar solo ajusta posición
(`left`/`top`/`width`/`height`) y visibilidad (`hidden`). Por eso la aplicación
conserva su sesión, sus formularios a medio escribir y su scroll, y volver a la
pestaña no recarga nada (`contentWindow` permanece). En las apps de Nextcloud
la cabecera interna se retira del HTML antes de enviarlo (app `nexo_workspace`,
más arriba), de modo que el contenido empieza justo debajo de la barra de
pestañas sin parpadeos ni parches de CSS tras la carga.

---

### Menú desde otras páginas de Nextcloud

En Configuración, Cuentas o cualquier página fuera del espacio de trabajo, al
elegir una aplicación en el menú se abre `/docs/workspace/?abrir=<ruta>` y el
shell la muestra en una pestaña. Lo hace `nexo_workspace/js/menu.js`. Quedan
como siempre: abrir en otra pestaña con Ctrl o clic central y los enlaces
escritos o compartidos directamente. Capacitación también se abre
dentro.

### Elegir qué se ve en cada lado

Con la pantalla dividida aparecen dos selectores, **Izquierda** y **Derecha**
(o **Arriba** y **Abajo**). Cada uno lista las aplicaciones abiertas y, en
*Abrir otra*, las del catálogo que aún no lo están. Elegir la que está en el
otro lado los intercambia. En pantallas estrechas solo queda el principal.

## 5. Agregar una aplicación al menú

El **menú visible es siempre el de Nextcloud** (la rejilla del topbar): cada
app se da de alta ahí por sus propios medios (una app Nextcloud se registra
en su navegación; las apps de empresa, como entradas de External Sites en
`nextcloud/tenants-oidc-setup.sh`). `apps.json` **no es otro menú**: es la
tabla que traduce cada enlace de ese menú en la pestaña que abre el shell
(sin entrada, el clic navegaría fuera del workspace en lugar de abrir una
pestaña).

Para una app Nextcloud basta con su entrada en la tabla; para un servicio
propio hace falta además la entrada de External Sites que la publicite.
Editar `nexo-workspace/apps.json` y reiniciar el contenedor:

```json
{
  "apps": [
    {
      "id": "mi-app",
      "title": "Mi aplicación",
      "url": "/mi-app/",
      "icon": "🧭"
    },
    {
      "id": "wiki",
      "title": "Wiki externa",
      "url": "https://wiki.example.com/",
      "icon": "📚",
      "external": true
    },
    {
      "id": "erp",
      "title": "ERP (no se puede embeber)",
      "url": "https://erp.example.com/",
      "icon": "🏢",
      "external": true,
      "openInNewTab": true
    }
  ]
}
```

Reglas:

* **URL relativa** (`/mi-app/`): misma origen HTTPS. Es lo recomendable:
  conserva la sesión de Keycloak/Nextcloud y no hay CORS ni cookies de
  terceros. La ruta debe existir en Nginx (proxy inverso) y permitir el
  embebido (`X-Frame-Options: SAMEORIGIN` o `frame-ancestors 'self'`).
* **URL absoluta `https://`**: aplicación externa. El sitio remoto tiene que
  permitir el embebido (sin `X-Frame-Options: deny` ni `frame-ancestors`
  restrictivo). Si no lo permite, usar `"openInNewTab": true` para que se abra
  en una pestaña del navegador.
* **`http://` no se admite** (sería contenido mixto dentro de una página
  HTTPS); el servicio rechaza el catálogo en el arranque con un error claro.
* **`{tenant}`** en la URL se sustituye por la empresa de la persona, para el
  despliegue multiempresa (por ejemplo `/{tenant}/voip/embed.html`). Sin
  empresa (realm `nexo`) queda `/voip/embed.html`; con `acme`, queda
  `/acme/voip/embed.html`. Así cada usuario entra en el Element/Telefonía/
  Videoconferencia de **su** realm de Keycloak y no en el global, que pediría
  credenciales de otro realm. El catálogo incluye `airi` con
  `/airi/?tenant={tenant}`: sin empresa abre `/airi/` (realm `nexo`) y con
  `acme` abre `/airi/?tenant=acme`, que autentica contra `nexo-acme` en lugar
  de pedir inicio de sesión en el realm global.
* **`aliases`**: rutas del menú de Nextcloud que abren esta aplicación. Es lo
  que permite que las entradas de External Sites (`/docs/apps/external/1…4`)
  abran la URL real de la app (`/{tenant}/voip/embed.html`, `/{tenant}/jitsi/`,
  `/{tenant}/element/`, `/grafana/`) en vez de otra página de Nextcloud con su
  propia topbar. También sirve para portadas cuyo href no coincide con la URL
  canónica.
* `nexo-workspace/apps.json` es la única definición del catálogo. El binario
  incorpora una copia como respaldo; el archivo montado la sustituye **por
  completo**.

Para una aplicación nueva dentro de la plataforma hay que añadir además su
`location` en `nginx/conf.d/default.conf` (proxy al upstream) y, si aplica,
las cabeceras de permisos (`Permissions-Policy` para micrófono/cámara).

---

## 6. Diferencias de seguridad respecto al menú estándar

| Aspecto | Menú estándar (Nextcloud) | Nexo Workspace |
| --- | --- | --- |
| Autenticación | La de Nextcloud (Keycloak por OIDC) | La misma; el shell deduce la identidad de las cookies existentes y redirige al login si no hay sesión. |
| Aislamiento | Nextcloud muestra cada sitio en un `iframe` de External Sites | El shell muestra cada aplicación en su propio `iframe` del mismo origen. |
| `X-Frame-Options` | `SAMEORIGIN` | `SAMEORIGIN` (sin cambios en la política global). |
| CSP | La de cada aplicación | La del shell: `script-src 'self'; style-src 'self'` (sin scripts en línea), `frame-src 'self' https:`. |
| `Permissions-Policy` | Nextcloud la reescribe | `microphone=(self), camera=(self), display-capture=(self)` para que el softphone funcione dentro del `iframe`. |
| Cookies | `nc_session` y de Keycloak | Las mismas; el shell no crea ni modifica cookies de sesión. |
| Estado en el cliente | Ninguno | `localStorage` con el estado de las pestañas (copia no sensible). |
| Estado en el servidor | Ninguno | `workspace-state.json` con permisos `0600`, una entrada por identidad. |
| Clave compartida | — | `VOIP_SESSION_SECRET` y (opcional) `AI_SESSION_SECRET` se comparten con el shell: quien pueda leerlos puede *firmar* una sesión. Es el mismo nivel de confianza que el resto de la red interna (`srv`), pero implica que `nexo-workspace` no debe exponerse fuera de Docker. |
| Validación del estado | — | El servidor nunca guarda lo que envía el navegador sin validar: la URL de cada pestaña tiene que pertenecer a una aplicación del catálogo, se rechazan `javascript:`/`data:`/`//host` y el número de pestañas está acotado. |
| Escrituras | — | `PUT /api/state` exige que el `Origin` coincida con el `Host` (defensa CSRF) y limita el cuerpo a 64 KiB. |
| Red | — | El servicio solo está en la red `srv`; no publica puertos. Nginx es el único que lo expone. |

El shell **no** baja la seguridad global: el `include
/etc/nginx/snippets/seguridad.conf` sigue aplicando HSTS, `nosniff`,
`X-Frame-Options: SAMEORIGIN` y `Referrer-Policy: no-referrer`, y la CSP se
añade solo dentro de `location /docs/workspace/`.

---

## 7. Reversión (volver al menú estándar sin pestañas)

El cambio es reversible en un minuto y no toca datos de Nextcloud:

```bash
# 1. Retirar el servicio
docker compose stop nexo-workspace
docker compose rm -f nexo-workspace

# 2. Quitar la entrada del menú (ambos scripts, por si se repuebla)
#    - editar nextcloud/poblar-menu-entrypoint.sh
#    - editar nextcloud/poblar-menu.sh
#    y volver a poner max_site en 5
./nextcloud/poblar-menu.sh

# 3. Quitar el bloque location del proxy (nginx/conf.d/default.conf)
#    (las rutas "= /workspace", "^~ /workspace/" y "^~ /docs/workspace/")
docker compose up -d proxy

# 4. Opcional: borrar el estado guardado
docker volume rm nexo_workspace_data
```

Para una reversión **sin tocar ficheros**, basta con quitar el bloque
`location` de `nginx/conf.d/default.conf` y hacer `docker compose up -d proxy`:
el shell deja de publicarse y el menú estándar sigue igual (la entrada
«Espacio de trabajo» quedaría como un enlace que devuelve 404, así que lo
correcto es quitarla también del menú).

El estado guardado es independiente: se puede conservar para volver a
activarlo más adelante.

---

## 8. Pruebas

```bash
cd nexo-workspace
gofmt -l .          # sin salida
go vet ./...        # sin salida
go test ./...       # ok
go test -race ./... # ok (requiere CGO: en Linux, `CGO_ENABLED=1 go test -race ./...`)
node --test tests/workspace-state.test.js   # 23 pruebas, todas ok

# Desde la raíz del repositorio:
python -m unittest tests.test_nexo_workspace   # menú, iconos, app nexo_workspace, AIRI
```

Cobertura de las pruebas:

| Prueba | Archivo |
| --- | --- |
| Crear, cerrar y restaurar pestañas | `nexo-workspace_test.go` (`TestGuardarYRestaurarPestanas`, `TestCerrarPestanaEliminaDelEstado`) y `tests/workspace-state.test.js` |
| Activar/desactivar split (horizontal y vertical) | `TestGuardarYRestaurarPestanas`, `TestVistaDivididaSeDesactivaSinDosPestanas` y las pruebas de `workspace-state.test.js` |
| Persistencia (recargar y reiniciar el contenedor) | `TestEstadoSeConservaEnDisco`, `TestEstadoPorUsuarioNoSeComparte` |
| Redirección al login sin sesión | `TestShellRedirigeAlLoginSinSesion` |
| Carga de `iframe` a AIRI y a Office/Collabora | `TestBootstrapDevuelveCatalogoYEstado` (comprueba `/airi/` y `/docs/apps/office/`) + `TestGuardarYRestaurarPestanas` (las URLs sobreviven al guardado) |
| Menú de Nextcloud → pestañas (rutas, alias, subrutas, Dashboard y entradas propias) | `resolveMenuApp` en `tests/workspace-state.test.js` |
| AIRI con realm de empresa y migración de pestañas antiguas | `tests/workspace-state.test.js` (`resolveMenuApp`, `mergeAppQuery`) y `TestCatalogoResuelveRutasPorEmpresa` |
| Menú multiempresa, iconos versionados y app `nexo_workspace` | `tests/test_nexo_workspace.py` (scripts de menú, middleware `RENDER_AS_BASE`, `#frames` estable, AIRI por empresa) |
| Catálogo con apps de Nextcloud, alias y URLs por empresa | `TestCatalogoIncluyeAppsDeNextcloudYAlias`, `TestCatalogoResuelveRutasPorEmpresa`, `TestElCatalogoAdmiteSubrutasDeNextcloud` |
| Seguridad del estado | `TestSeRechazanURLsFueraDelCatalogo`, `TestEscrituraConOrigenAjenoSeRechaza`, `TestCuerpoDemasiadoGrandeSeRechaza` |
| Salud y assets | `TestHealthzRespondeOK`, `TestAssetsSeSirvenSinSesion` |

### Pruebas de integración con el stack real

No se han ejecutado en este entorno (no hay el stack completo con sus
secretos). Procedimiento recomendado con el despliegue real:

1. Entrar en `https://<NEXO_HOST>:8443/docs/workspace/` (o en
   `/docs/apps/dashboard/`, que redirige a ella): la URL debe seguir siendo
   `/docs/workspace/`, con el topbar de Nextcloud arriba y, debajo, la barra
   de pestañas y el Dashboard de Nextcloud (sin un segundo Nextcloud dentro).
   Si ya había pestañas guardadas, se restauran.
2. Abrir el menú de aplicaciones de Nextcloud: **«Espacio de trabajo» no debe
   aparecer** y Telefonía/Videoconferencia/Chat/Asistente IA deben mostrar sus
   iconos propios. Elegir Archivos: debe aparecer una pestaña nueva y el
   contenido de Archivos debe empezar justo bajo la barra de pestañas (sin la
   cabecera interna de Nextcloud).
3. Cerrar todas las pestañas: debe verse el Dashboard. Elegir «Dashboard» en el
   menú con pestañas abiertas: vuelve a la vista de inicio sin cerrarlas.
4. Con una sesión de la empresa `acme`, elegir Chat: la pestaña debe abrir
   `/acme/element/` y el SSO debe entrar sin pedir credenciales (realm
   `nexo-acme`, no `nexo`). Lo mismo con Telefonía
   (`/acme/voip/embed.html`) y Videoconferencia (`/acme/jitsi/`).
5. Pulsar «Dividir» y «Lado a lado / Uno sobre otro» desde la barra de
   pestañas; ambas aplicaciones deben seguir cargadas (sin errores de
   `X-Frame-Options` ni CORS en la consola).
6. Con AIRI en un panel y el softphone en el otro, hacer una llamada: el
   `iframe` debe obtener permisos de micrófono.
7. Recargar el navegador: las pestañas deben volver abiertas, pero en una sola
   vista; el split se activa únicamente con el botón.
8. Comprobar que ninguna pestaña carga recursos por `http://` (contenido
   mixto) en la pestaña «Network» del navegador.
9. `docker stats nexo-workspace` para la RSS en reposo y
   `curl -w '%{time_total}' https://<NEXO_HOST>:8443/docs/workspace/healthz` para el
   tiempo de respuesta.

---

## 9. Notas de operación

* El estado se guarda en el volumen `workspace_data`
  (`/data/workspace-state.json`). Es el único dato persistente del servicio.
* El catálogo se lee **al arrancar**. Para recargarlo sin reiniciar el
  contenedor: `docker compose restart nexo-workspace`.
* `core defaultpage` apunta a `/docs/workspace/`. Si se quiere conservar otra
  página inicial, hay que quitar esa línea de los scripts de menú (o
  cambiarla) antes del siguiente `docker compose up -d`.
* El servicio expone `--healthcheck` (usado por el `healthcheck` de Compose)
  y `/healthz`.
* La sesión SSO de Keycloak se alinea con la de Nextcloud
  (`ssoSessionIdleTimeout=28800`, `ssoSessionMaxLifespan=86400`) en
  `keycloak/realm-nexo.json.template`, en los realms que genera
  `scripts/nexo-tenant.py` y en `scripts/actualizar-host.sh` para los realms ya
  persistidos. Sin esto, Keycloak cerraba la sesión SSO a los 30 minutos y
  Element/Telefonía volvían a pedir credenciales aunque Nextcloud siguiera
  dentro.
* Los iconos del menú viven en `nextcloud/external-icons` y los carga
  `nextcloud/poblar-menu-entrypoint.sh` en el almacenamiento de External Sites;
  `docker-compose.yml` monta esa carpeta en `nextcloud-menu-init`.
* La cabecera interna de Nextcloud desaparece vía la app `nexo_workspace`
  (middleware con `RENDER_AS_BASE`, ver la sección 1): para embeber una app de
  Nextcloud nueva sin cabecera, añádela a `EMBEDDED_APPS` en
  `nextcloud/apps/nexo_workspace/lib/Middleware/EmbeddedLayoutMiddleware.php`.
* `nexo-workspace` se declara en `docker-compose.yml`, que es la plantilla
  base. El override multiempresa (`scripts/nexo-tenant.py`) no lo modifica,
  así que no hace falta regenerarlo para este servicio.

## Botón «Cerrar todas»

La barra de pestañas incluye **Cerrar todas**, junto a «Dividir» y «Lado a lado». Pide confirmación, cierra todas las pestañas abiertas (y la vista dividida) y vuelve al inicio. Está desactivado si no hay pestañas.
