<p align="center">
  <img src="docs/banner.svg" alt="Nexo Unificado" width="100%">
</p>

<h1 align="center">Nexo Unificado</h1>

<p align="center">
Plataforma de comunicaciones con un único acceso HTTPS y autenticación centralizada
mediante Keycloak. Nextcloud sirve como menú unificado; Element/Matrix y la
telefonía WebRTC delegan su autenticación en Keycloak, y Jitsi se abre dentro de
la misma plataforma sin una cuenta adicional. Incluye edición compartida
(Collabora), antivirus (ClamAV), monitoreo (Prometheus y Grafana), un asistente
de IA con chat y voz, y soporte para varias empresas aisladas.
</p>

<p align="center">
Enfocado en micro y pequeñas empresas (MYPES) y en preparación para la Xpostem.
</p>

<p align="center">
  [<a href="Guia.md">Guía de instalación</a>] [<a href="docs/asistente-ia/README.md">Asistente IA</a>] [<a href="docs/enfoque-mype.md">Enfoque MYPE</a>]
</p>

## Requisitos

- Docker Desktop con WSL2 (Docker Engine y Docker Compose v2 o superior).
- Puertos libres: `8081` y `8443` TCP, `10000–10002` y `20000–20019` UDP.
- Los servicios web no publican puertos independientes: todo pasa por Nginx.
- Para entrar desde otros equipos, el runtime de contenedores debe publicar `8443`
  en todas las interfaces (no solo en `localhost`); Docker Desktop lo hace por
  defecto. Algunos runtimes alternativos solo escuchan en `127.0.0.1`, y
  entonces `https://<NEXO_HOST>:8443` falla con «conexión rechazada».

## Configuración y arranque

Para una instalación completa en equipos nuevos, incluidos el certificado, el
firewall y la configuración inicial de Element, sigue [Guia.md](Guia.md).

En PowerShell, dentro del repositorio:

```powershell
# Solo si todavia no existe .env:
Copy-Item .env.example .env

# Genera los secretos tecnicos ausentes y conserva los existentes:
.\scripts\new-secrets.ps1

docker compose up -d --build
docker compose ps --all
```

`.env` contiene únicamente las credenciales de los administradores técnicos y
secretos internos de servicios. No contiene cuentas ni claves de usuarios finales.
Comprueba que las tareas de inicialización (`certs`, `synapse-oidc-patch`,
`nextcloud-init`, `nextcloud-menu-init`, `nextcloud-tenants-init`, etc.) terminan
con `Exited (0)` en `docker compose ps --all`.

### Cambio de IP o de nombre de host

Edita únicamente `NEXO_HOST` en `.env`, sin `https://` ni puerto, y ejecuta:

```powershell
docker compose up -d --build
```

Compose recrea los servicios afectados y realiza automáticamente estas tareas:

- Regenera el certificado si su SAN no incluye la nueva IP.
- Actualiza las URLs de los clientes `nextcloud`, `synapse` y `voip` en Keycloak.
- Actualiza `public_baseurl`, el callback OIDC y `trusted_domains`.
- Recrea Nginx para resolver las nuevas IP internas de los upstreams.

Diagnóstico:

```powershell
docker compose ps --all
docker compose logs host-update
docker compose logs voip-gateway
docker compose logs asterisk
```

### Modo develop o production

`MODE` en `.env` controla el acceso directo a los servicios:

- `develop` (por defecto): cada servicio se abre por su URL (`/element/`, `/airi/`, `/grafana/`…).
- `production`: abrir la portada de un servicio por su URL lleva a `/docs/workspace/`.
  Las salas de reunión, el inicio de sesión y los servicios dentro del espacio de
  trabajo no cambian. No es un control de acceso: los permisos siguen siendo los de
  cada servicio.

Después de cambiarlo, ejecuta `docker compose up -d proxy`.

### Apagado

```powershell
docker compose down
```

Conserva usuarios, datos y extensiones. No uses `down -v` salvo que quieras borrar
todos los volúmenes persistentes.

## Acceso

Sustituye `192.168.1.39` por el `NEXO_HOST` configurado. Todas las rutas usan el
mismo esquema, IP y puerto:

| Ruta | Servicio | Autenticación |
|---|---|---|
| `/` y `/docs/` | Nextcloud, menú unificado | Keycloak; detecta la empresa de la cuenta |
| `/voip-sso/entrar` | Entrada unificada de usuarios | Busca usuario/correo y abre el realm de su empresa |
| `/element/` | Chat Element/Matrix | Keycloak |
| `/jitsi/` | Videoconferencia Jitsi | Sin cuenta adicional |
| `/voip/` | Telefonía WebRTC | Keycloak; extensión SIP automática |
| `/airi/` | [Asistente IA con chat y voz en español](docs/asistente-ia/README.md) (AIRI v0.16.1; cada usuario personaliza su personaje y se guarda en su Nextcloud) | Keycloak; habilitación por empresa |
| `/docs/workspace/` | [Nexo Workspace](docs/nexo-workspace.md), página inicial dentro de Nextcloud: pestañas y pantalla dividida | La sesión ya iniciada de Nextcloud o Keycloak |
| `/attendance/` o `/<empresa>/attendance/` | [Asistencia](docs/asistencia.md): entrada, descansos, salida y reportes | Keycloak; reportes solo para administradores o RR. HH. |
| `/<empresa>/training/` | [Capacitación](docs/capacitacion.md): documentos, videos, enlaces y avance | Keycloak y servicio `capacitacion`; publica el administrador o RR. HH. |
| `/<institución>/aula/` | [Educación](docs/educacion.md): cursos, secciones, tareas, notas, libreta y asistencia por clase; docente y alumno (más apoderado en colegios) | Keycloak y servicio `aula`; el tipo de organización `educacion` cambia textos y módulos |
| `/docs/apps/forms/` | Formularios de Nextcloud | Sesión de Nextcloud |
| `/docs/apps/deck/` | Tableros de Nextcloud | Sesión de Nextcloud |
| `/docs/apps/calendar/` | Calendario de Nextcloud | Sesión de Nextcloud |
| `/docs/apps/files/` | Archivos, incluida la creación de pizarras Whiteboard | Sesión de Nextcloud |
| `/grafana/` | Monitoreo | Administrador de Grafana |
| `/keycloak/admin/` | Consola de identidad (proveedor) | Administrador de Keycloak |
| `/docs/admin-login` | Acceso local de administración de Nextcloud | `NC_ADMIN_USER` |

Collabora Online (edición compartida de documentos) no tiene una ruta propia para
las personas: se abre desde Nextcloud Office. Con `COLLABORA_LIVE=1`, el asistente
de IA puede editar un `.docx` compartido con él entrando al documento como «Asistente
IA» (ver [docs/asistente-ia](docs/asistente-ia/README.md)); la imagen de Collabora está
fijada a la versión probada.

El certificado es autofirmado y exclusivo del laboratorio. Para confiarlo solo
en el usuario actual de Windows:

```powershell
Import-Certificate -FilePath ".\certs\server.crt" -CertStoreLocation Cert:\CurrentUser\Root
```

## Administración de empresas y usuarios

Hay tres niveles. El detalle paso a paso está en la sección 6 de [Guia.md](Guia.md):

| Quién | Qué hace | Dónde |
|---|---|---|
| Proveedor | Da de alta empresas y su administrador | `tenants/registry.json`, `scripts/` y Keycloak |
| Administrador de empresa | Crea sectores y usuarios de su empresa | Nextcloud: **Sectores y usuarios** y **Cuentas** |
| Usuario | Usa Nextcloud, Telefonía, Videoconferencia, Chat y el asistente | Nextcloud |

El proveedor añade la empresa en `tenants/registry.json` y ejecuta
`python scripts/nexo-tenant.py render` seguido de `docker compose up -d --build`.
Si la empresa ya existía en el volumen de Keycloak, ejecuta también
`scripts/sincronizar-grupos-empresas.sh` para crear los grupos nuevos (por
ejemplo `servicio-capacitacion` o `todos`) sin borrar los existentes. Después
crea al administrador de la empresa con `scripts/crear-admin-empresa.sh`.
Desde ahí, los sectores y los usuarios se crean en Nextcloud y se sincronizan con
Keycloak. El administrador de empresa escribe un nombre corto en **Cuentas** (por
ejemplo, `kent`) y Nextcloud antepone el identificador de la empresa (`acme.kent`).
La clave inicial se replica a Keycloak como temporal y debe cambiarse en el primer
acceso. Para iniciar sesión, se usa el identificador de la cuenta, no el nombre
mostrado ni el correo del administrador que creó al usuario. El segundo factor
(TOTP) es obligatorio solo para los administradores de empresa y el proveedor; los
usuarios entran con su contraseña.

Nextcloud queda por defecto en Español (México) con formato regional de Perú, y su
sesión no usa «recordarme»: dura como máximo 8 horas de inactividad.

Los usuarios del modo tradicional (realm **nexo**) se crean desde la consola de
Keycloak, no desde `.env`, Nextcloud ni Matrix:

1. Abre `/keycloak/admin/` e inicia sesión con `KC_ADMIN_USER` y
   `KC_ADMIN_PASSWORD`.
2. Selecciona el realm **nexo**.
3. Entra en **Users → Add user**, completa el nombre y habilita la cuenta.
4. En **Credentials**, asigna una clave temporal o definitiva.

Al primer acceso:

- Nextcloud crea su cuenta mediante `user_oidc`.
- Synapse crea su identidad Matrix mediante OIDC.
- `voip-gateway` le asigna una extensión del rango `2000–2999` y genera una clave
  SIP aleatoria interna. El softphone recibe esa configuración tras completar
  OIDC; la persona no introduce ninguna clave SIP.

Los usuarios que ya existían en el volumen de Keycloak se conservan. Eliminar
sus variables antiguas de `.env` no borra sus cuentas.

La cuenta local de Nextcloud definida por `NC_ADMIN_USER` queda como acceso de
administración en `/docs/admin-login`. No es una cuenta para usuarios finales.

### Flujo de sesión única

1. La persona entra a la raíz y Nextcloud la deriva a Keycloak.
2. Al abrir **Chat**, Element utiliza la API de Matrix en `/_matrix/` y el
   callback OIDC en `/_synapse/client/oidc/callback`, ambos bajo el mismo HTTPS.
3. **Videoconferencia** abre Jitsi en `/jitsi/`; no pide una cuenta propia.
4. **Telefonía** ejecuta Authorization Code Flow con PKCE contra Keycloak. Si ya
   hay sesión, Keycloak no vuelve a pedir credenciales. El gateway valida el
   token, provisiona PJSIP mediante AMI y devuelve la configuración al softphone.

Las claves SIP no se comparten entre usuarios, no están en `.env` y solo se
transmiten por HTTPS/WSS. El volumen `asterisk_dynamic` conserva la asignación
de extensiones para que cada identidad mantenga la suya.

## Telefonía WebRTC

El plan de marcado solo permite llamadas entre extensiones dinámicas `2000–2999`.
No existe troncal PSTN ni salida internacional. Asterisk publica únicamente el
rango UDP de medios; WSS termina en Nginx en el mismo puerto 8443.

Comprobaciones técnicas:

```powershell
docker exec nexo-asterisk asterisk -rx "core show version"
docker exec nexo-asterisk asterisk -rx "pjsip show endpoints"
docker exec nexo-asterisk asterisk -rx "pjsip show contacts"
docker exec nexo-asterisk asterisk -rx "dialplan show internal"
```

## Nexo Workspace (pestañas y pantalla dividida)

`nexo-workspace` es un servicio propio en Go (sin dependencias de runtime) que
sirve un shell con pestañas persistentes y vista dividida. Su URL canónica es
`/docs/workspace/`: en la navegación de primer nivel Nginx sirve ahí mismo la
página de Nextcloud (topbar con el menú de aplicaciones) y esa página incrusta
el shell como iframe, de modo que debajo del topbar aparecen solo la barra de
pestañas y el contenido de la aplicación activa (la cabecera interna de cada
app de Nextcloud se retira en el servidor). El menú de aplicaciones de
Nextcloud abre o reutiliza una pestaña de Workspace en lugar de navegar; la
entrada «Espacio de trabajo» no aparece en la rejilla. Cuando no hay pestañas
se muestra el Dashboard de Nextcloud como vista de inicio. Es la página
inicial (`core defaultpage`); `/docs/apps/dashboard/` redirige a ella.

No duplica el acceso: deduce la identidad de las cookies que ya existen
(Keycloak/Nextcloud) y, si no hay sesión, redirige a `/voip-sso/entrar`.

Cada aplicación se incrusta en un `iframe` **del mismo origen HTTPS**, por lo
que conserva la sesión y no hay CORS ni cookies de terceros. Los `iframe` no
se destruyen al cambiar de pestaña: la aplicación mantiene su estado y su
scroll. La barra de pestañas está siempre visible y los botones de dividir y
orientación viven en ella. Al entrar se restaura una sola vista; el split solo
se activa manualmente.

Con la pantalla dividida, los selectores **Izquierda** y **Derecha** (o
**Arriba** y **Abajo**) permiten elegir qué aplicación se ve en cada lado, entre
las abiertas o abriendo otra del catálogo. Elegir la del otro lado las
intercambia.

El catálogo de aplicaciones se edita en `nexo-workspace/apps.json`; el estado
de las pestañas se guarda por usuario en el volumen `workspace_data`
(`/data/workspace-state.json`). Despliegue, seguridad y procedimiento de
reversión: [docs/nexo-workspace.md](docs/nexo-workspace.md).

## Modo multiempresa (H10)

`docker-compose.override.yml` incorpora automáticamente ACME (`1xxx`, empresa) y EDU (`2xxx`, institución
educativa) sin eliminar el modo tradicional. Cada empresa tiene su realm de Keycloak
(`nexo-<empresa>`), su Synapse, su Element y su Jitsi, y Nextcloud configura un
proveedor OIDC y un menú distintos para cada una. El archivo
`docker-compose.multiempresa.yml` conserva una copia equivalente por
compatibilidad; no es necesario indicarlo con `-f`. Element/Matrix gestiona las
llamadas 1:1 dentro de cada empresa; Asterisk solo interconecta empresas mediante
`9 + extensión`; Jitsi mantiene las videoconferencias grupales aisladas.

```powershell
python scripts/nexo-tenant.py render
python -m unittest tests.test_multiempresa -v
docker compose config --quiet
docker compose up -d --build
```

`scripts/new-secrets.ps1` genera los secretos SIP de ACME y EDU que faltan en
`.env`. El CDR interempresas queda en Asterisk bajo
`/var/log/asterisk/cdr-custom/interempresas.csv`.

El proveedor crea los administradores de cada empresa desde
[el panel del proveedor](docs/panel-proveedor.md).

La colaboración entre empresas en archivos, tableros, calendarios y formularios
requiere una alianza aceptada por ambos administradores:
[docs/alianzas.md](docs/alianzas.md).

## Seguridad de infraestructura

La configuración de límites de tasa, fail2ban y la auditoría TLS local se documenta en
[docs/seguridad-infra.md](docs/seguridad-infra.md).

Otros documentos técnicos:

- [docs/migracion-go.md](docs/migracion-go.md): migración de `voip-gateway` y
  `assistant` a Go (contrato HTTP, métricas, diferencias, seguridad y reversión).
- [docs/nexo-workspace.md](docs/nexo-workspace.md): catálogo, seguridad y estado
  del shell de pestañas.
- [docs/asistencia.md](docs/asistencia.md): asistencia, reportes, formularios,
  tableros, calendario y Whiteboard.
- [docs/capacitacion.md](docs/capacitacion.md): publicación de capacitaciones,
  lecciones, exámenes, avance y reporte.
- [docs/alianzas.md](docs/alianzas.md): colaboración entre empresas.
- [docs/panel-proveedor.md](docs/panel-proveedor.md): alta de administradores de empresa.
- [docs/enfoque-mype.md](docs/enfoque-mype.md): enfoque en micro y pequeñas empresas.
- [docs/nginx-cache.md](docs/nginx-cache.md): caché de estáticos en Nginx.

## Licencias

NexoUnificado es de **código disponible** (*source-available*), no open source.

- **Código propio** (`assistant`, `voip-gateway`, `nexo-workspace`, `training`,
  `attendance`, los scripts y el resto del repositorio):
  [PolyForm Noncommercial 1.0.0](LICENSE). Permite el uso personal, educativo y
  otros fines no comerciales que detalla la licencia (incluye instituciones
  públicas y organizaciones sin fines de lucro). **Todo uso por una empresa,
  aunque sea solo interno, requiere una licencia comercial**: solicítela a los
  autores desde [el repositorio](https://github.com/Bearserker10029/NexoUnificado).
- **Apps de Nextcloud** (`nextcloud/apps/nexo_sync` y `nextcloud/apps/nexo_workspace`):
  **AGPL-3.0-or-later**. Una empresa puede usarlas sin pagar, cumpliendo la AGPL.
- **Personaje Oshin**: [su propia licencia](assistant/vrm-optimized/LICENSE-Oshin.md).
- **Componentes de terceros**: conservan sus propias licencias.

Las versiones publicadas antes de este cambio bajo Apache-2.0 siguen disponibles
bajo esa licencia.

Los servicios de terceros se despliegan con sus imágenes oficiales, sin
redistribuir su código fuente, y conservan su propia licencia: Asterisk es
GPLv2+; Keycloak y Element Web usan Apache-2.0; Nextcloud Server, `user_oidc`,
Synapse y Grafana usan AGPLv3+; MariaDB y ClamAV usan GPLv2; Collabora Online
es MPLv2; Jitsi Meet es Apache-2.0. Tryit-JsSIP y JsSIP conservan su licencia
MIT en `voip/LICENSE` y `voip/ATTRIBUTION.txt`.

| Componente del asistente | Licencia |
| --- | --- |
| [AIRI Stage Web](https://github.com/moeru-ai/airi/blob/v0.16.1/LICENSE) | MIT |
| [Pocket TTS](https://github.com/kyutai-labs/pocket-tts/blob/v3.3.0/LICENSE) | MIT |
| [Pesos de Pocket TTS](https://huggingface.co/kyutai/pocket-tts-without-voice-cloning) | CC BY 4.0 |
| Gemini API | Servicio propietario opcional |

## Marca y presentación de Nextcloud

- **Marca:** el logo y el favicon de Nextcloud son el logo de Nexo Unificado (`nextcloud/branding/logo.svg`, aplicado con `occ theming:config` al arrancar `nextcloud-menu-init`).
- **Sin contenido de ejemplo:** se desactivan las apps *firstrunwizard* y *recommendations*, y los usuarios nuevos no reciben archivos, evento ni contacto de muestra. Solo reciben un `Readme.md` de bienvenida (`nextcloud/branding/skeleton/Readme.md`, plantilla `skeletondirectory`).
- **Cabecera de vidrio:** `nexo_workspace` aplica un efecto de vidrio (`css/glass.css`) a los botones de la cabecera. Al cambiar el CSS hay que subir la versión de la app para renovar la caché de Nextcloud.
- **Aislamiento de contactos:** Contactos y las búsquedas de usuarios solo muestran a quienes comparten grupo (`shareapi_restrict_user_enumeration_to_group`). La cuenta `<empresa>.asistente-ia` pertenece al grupo `<empresa>-servicio-asistente-ia` para que su empresa la vea; `nexo_sync` no la replica a Keycloak.
