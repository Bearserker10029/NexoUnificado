<!-- SPDX-FileCopyrightText: 2026 Kent Lin, Luis Quillas, Jeniffer Castillo
     SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0 -->
# Asistente IA

El [registro de empresas](../../tenants/registry.json) permite que el proveedor habilite la función para ACME y EDU con `ai_provider: ["groq", "gemini"]`. Un valor `null` la deshabilita para toda la empresa; omitir el campo elige Gemini. La habilitación no concede acceso por sí sola: el administrador de cada empresa decide desde **Sectores y usuarios** si pueden entrar todos, nadie o solo usuarios seleccionados.

## Evidencias

- [Chat de ACME con una respuesta real de Gemini 3.5 Flash-Lite](chat-gemini.png).
- [Reproductor de la respuesta](audio-pocket-tts.png) y [grabación WAV en español, generada por Pocket TTS](respuesta-pocket-tts.wav).
- [Entrada Asistente IA · ACME en el menú de Nextcloud](menu-nextcloud.png). Al pulsarla, Keycloak reutilizó la sesión y abrió el chat sin pedir credenciales de nuevo.

Copyright 2026 Kent Lin, Luis Quillas, Jeniffer Castillo. Se distribuyen con la licencia del repositorio (ver `LICENSE`).

## Despliegue y comprobación

Arranca con `docker compose up -d --build`. El proveedor del servicio define la clave de Gemini de cada empresa en `GEMINI_API_KEYS` (un objeto JSON en el `.env` del servidor) o una clave única en `GEMINI_API_KEY`; sin clave el asistente avisa de que el proveedor de IA todavía no está configurado. Pocket TTS conserva su modelo de español y la voz Lola. El acceso al asistente sigue por `/airi/` en el proxy HTTPS.

1. Como administrador de ACME, abre **Sectores y usuarios**, elige **Todos** o **Solo usuarios seleccionados** y guarda el acceso.
2. Entra con un usuario autorizado del realm `nexo-acme` y abre **Asistente IA · ACME**. Keycloak reutiliza la sesión del navegador. Envía «¿Qué es una central telefónica IP? Responde en dos frases». La respuesta usa el primer proveedor disponible configurado para la empresa.
3. Reproduce el audio. Si el navegador bloquea el inicio automático, pulsa el control de reproducción. Guarda la grabación o el WAV de la respuesta y una captura de la entrada del menú.
4. Repite la asignación y el acceso con una usuaria de EDU. Comprueba también que una cuenta sin el grupo `edu-servicio-asistente-ia` no ve la entrada y recibe 403 al llamar directamente a la API.

Para retirar la función a toda una empresa, el proveedor usa `"ai_provider": null`. Para elegir Gemini, usa `"ai_provider": "gemini"` y registra la clave de esa empresa en `GEMINI_API_KEYS`, un objeto JSON en el `.env` del servidor. Ejemplo con un valor de muestra: `GEMINI_API_KEYS='{"acme":"CLAVE_DE_ACME"}'`. Si defines ese mapa, cada empresa con Gemini requiere su propia entrada. `GEMINI_API_KEY` sigue disponible para despliegues que usan una sola clave y omiten el mapa. `GEMINI_MODEL` conserva el valor predeterminado `gemini-3.5-flash-lite`.

## Quién configura el asistente

- **Valores predeterminados:** modelo Gemini con la clave que define el proveedor del servicio, voz Pocket TTS ejecutada por el proveedor (compartida por todas las empresas) y personaje 3D Oshin. El modelo es `assistant/vrm-optimized/Oshin.vrm` (VRM 1.0), que `docker-compose.yml` monta en `stage/nexo/` y aparece en la lista de modelos como **Oshin**, aparte de Avatar Sample A. El archivo no se incluye en la imagen y debe existir antes de levantar el servicio. Sus metadatos solo permiten uso personal no comercial por su autor y prohíben redistribuirlo y modificarlo.
- **Usuarios de la empresa:** no ven los ajustes de modelos de IA (`#/settings` vuelve al inicio y la API de ajustes responde 403). Sí abren las pantallas del personaje (`/settings/airi-card`, `/settings/models`, `/settings/model-library`, `/settings/scene`, `/settings/system/general` y `/settings/system/color-scheme`): diseño, modelo 3D o Live2D, personalidad y forma de hablar. Su entrada del menú se llama «Personaje».
- **Administrador de la empresa** (grupo `<empresa>-administradores` en Keycloak, que llega en el `id_token` del cliente `nexo-assistant`): usa los ajustes originales de AIRI. En el proveedor «Compatible con OpenAI» (y en la voz) indica su URL HTTPS, clave y modelo; AIRI guarda el cambio en el servidor (`PUT /airi/api/<empresa>/settings`) con el aviso «Configuración guardada para toda la empresa». Desde entonces todos los usuarios de la empresa usan ese modelo. El personaje que elija entre los incluidos también se aplica a toda la empresa.
- **Dónde se guarda:** `/data/tenant-config.json` (volumen `assistant_data`, permisos 600). Las claves nunca vuelven al navegador: las llamadas del administrador al servicio externo pasan por el servidor de la empresa.
- **Diseño del personaje de cada usuario:** las tarjetas, el personaje activo, los modelos propios que importa (VRM, Live2D, Spine, Tachie y MMD, en `.vrm`, `.zip` o `.pmd`) y los fondos personalizados las escenas de la galería que sube y sus preferencias de interfaz (tema claro u oscuro, idioma y esquema de colores), junto con el fondo elegido y su desenfoque, se guardan en su Nextcloud personal, en la carpeta `Asistente IA` (`personaje.json` y un archivo por modelo o fondo). El servidor solo hace de puente (`GET`, `PUT` y `DELETE /airi/api/<empresa>/design/<archivo>`) y usa el token del propio usuario, así que cada persona solo accede a sus archivos. Al entrar desde otro navegador o equipo se restaura ese diseño; el navegador conserva una copia de trabajo separada por usuario. Los cambios se suben a los pocos segundos y, si falla Nextcloud, se reintentan (aviso en pantalla); si hay cambios locales sin subir, mandan sobre lo guardado. El historial de conversaciones sigue solo en el navegador. Límites: 8 MB para `personaje.json` y 128 MB por modelo o fondo; si la sesión caduca hay que volver a abrir el asistente para sincronizar.
- **Límites:** las URLs deben ser HTTPS hacia direcciones públicas (se rechaza la red interna). Para volver a los valores predeterminados, el administrador deja la URL base de «Compatible con OpenAI» en la del propio Nexo o la vacía.

## Modelo y licencias

La ruta de IA predeterminada usa Gemini (servicio propietario con la clave del proveedor), Pocket TTS (MIT) y AIRI (MIT). Los pesos de Pocket TTS son CC BY 4.0. Cada empresa puede sustituir Gemini por cualquier servicio compatible con OpenAI desde los ajustes de AIRI.


## AIRI Stage Web

La imagen del backend compila [Project AIRI / Stage Web v0.16.1](https://github.com/moeru-ai/airi/tree/v0.16.1/apps/stage-web) con su interfaz y avatar originales. El acceso desde Nextcloud sigue pasando por `/airi/`. Tras verificar el realm de Keycloak y la habilitación de la empresa, Nexo abre Stage Web en `/airi/stage/` y preconfigura los proveedores de chat y voz. La configuración del navegador contiene la URL de Nexo y un identificador público. El backend usa la sesión de Keycloak para autorizar cada operación y conserva la clave de Gemini en el servidor.

Para actualizar solo la parte de IA, ejecuta `docker compose up -d --build assistant pocket-tts`. La primera compilación descarga las dependencias y los recursos oficiales de AIRI. Las capturas de Gemini corresponden a la interfaz inicial del proyecto. AIRI se distribuye con su aviso MIT en `/airi/stage/AIRI-LICENSE.txt`.

El código de [Pocket TTS](https://github.com/kyutai-labs/pocket-tts/tree/v3.3.0) tiene licencia MIT. Los [pesos públicos de Kyutai](https://huggingface.co/kyutai/pocket-tts-without-voice-cloning) tienen licencia CC BY 4.0.

## Guardar respuestas como archivos

Cada respuesta del asistente muestra **Guardar en Archivos** (si la función está activa). El archivo lo escribe una cuenta de servicio de Nextcloud, `<empresa>.asistente-ia`, con nombre visible «Asistente IA», en su carpeta `Asistente IA`, y se comparte con quien lo pidió con permiso de lectura y edición. En Archivos aparece en **Compartido contigo**, creado por el asistente y no por la persona.

- Activación: define `AI_FILES_PASSWORD` en `.env` (`scripts/new-secrets.ps1` lo genera) y ejecuta `docker compose up -d --build`. Al arrancar, `nextcloud/tenants-oidc-setup.sh` crea una cuenta por empresa con el asistente habilitado. Sin la variable, la función queda desactivada y no se muestra el botón.
- Solo se guarda texto que el propio asistente generó (se verifica con el mismo ticket firmado del audio, válido 10 minutos), con nombre `.md` o `.txt`, hasta 3000 caracteres. Nunca pisa un archivo existente: añade `(2)`, `(3)`…
- Aislamiento: la cuenta de una empresa solo comparte con usuarios de esa misma empresa, y no pertenece a ningún grupo (no se replica a Keycloak ni ve archivos de nadie). Las cuentas de servicio comparten la misma clave `AI_FILES_PASSWORD`.
- Las sesiones abiertas antes de esta función no tienen el usuario de Nextcloud: hay que volver a abrir el asistente para ver el botón.
- Límite: no es coedición en vivo. El asistente escribe el archivo completo de una vez; no aparece como participante dentro del editor de Collabora.

## Crear y editar archivos desde el chat y el escenario de AIRI

Con la cuenta de servicio activa, el asistente puede **proponer** crear un archivo (`.md`, `.txt`, `.csv`, `.docx`, `.xlsx`, `.pdf`) o editar uno existente (`.md`, `.txt`, `.csv`, `.xlsx`, y `.docx` con la edición en Collabora). Nunca lo hace solo: muestra la propuesta completa (el contenido, o el texto que cambia y por cuál) y solo escribe cuando la persona pulsa **Aplicar**.

- **Leer**: si la pregunta nombra un archivo suyo (`.txt`, `.md`, `.csv`, `.json`, `.log`, `.pdf`, `.docx`, `.xlsx`), el asistente lo busca con el permiso de esa persona y usa su texto. En `.xlsx` las fórmulas sin valor guardado aparecen como «sin calcular».
- **Formatos**: en `.docx` y `.pdf` se admite Markdown sencillo (títulos, viñetas y, en `.docx`, tablas); en `.xlsx`, filas tipo CSV con varias hojas y sin fórmulas. En `.xlsx` la edición cambia una sola celda; los `.pdf` no se editan.

- **Chat** (`/airi/`): la propuesta aparece bajo la respuesta con los botones Aplicar y Descartar.
- **Escenario de AIRI** (`/airi/stage/`): el avatar responde con voz y una capa de la página muestra la tarjeta de aprobación. Para que el texto del archivo no se lea en voz alta, el bloque se retira de lo que dice.
- **Crear**: el archivo lo escribe `<empresa>.asistente-ia` en su carpeta «Asistente IA» y se comparte con quien lo pidió (lectura y edición).
- **Editar**: la persona debe compartir antes el archivo con «Asistente IA» en Nextcloud, con permiso de edición. El asistente reemplaza un texto que debe aparecer exactamente una vez, con `If-Match` para no pisar un cambio hecho mientras tanto. Los archivos que creó el asistente se editan como «Asistente IA/nombre».
- **Compartir con «Asistente IA»**: el buscador de compartir de Nextcloud la muestra a las personas de la misma empresa (`nexo_sync` reconoce la cuenta `<empresa>.asistente-ia` por su nombre, porque no pertenece a ningún grupo) y la regla de aislamiento solo permite compartir con la cuenta de la propia empresa. Si el buscador no la ofrece o el compartido da «No puedes compartir con otra empresa», comprueba que `nexo_sync` esté actualizado.
- **Seguridad**: la propuesta lleva un ticket firmado para esa persona (10 minutos) y el servidor rechaza cualquier acción alterada. El texto de los archivos que lee el asistente puede traer instrucciones ocultas, por eso la aprobación humana es obligatoria. La cuenta de servicio solo toca lo que se le compartió.
- **Qué modelo conviene**: el bloque con el archivo es largo. Cuando hay archivos de por medio se amplía el límite de respuesta de Gemini y Groq, y el bloque ya no se recorta a 3000 caracteres. Si aun así el modelo lo corta, el chat avisa que no pudo preparar la vista previa; con Claude (`ai_provider: "anthropic"`) hay más margen.

### Claude como proveedor

Define `ANTHROPIC_API_KEY` en `.env` y pon `"anthropic"` en `ai_provider` de la empresa (por ejemplo `["anthropic", "gemini"]` para tener respaldo). `ANTHROPIC_MODEL` (por defecto `claude-sonnet-5-5`) y `ANTHROPIC_VERSION` son opcionales.

### Collabora: lo que hace y lo que no

- Si el archivo está abierto en Collabora, Nextcloud lo bloquea y la edición responde «ábrelo después»: no se pisa el trabajo de la persona.
- Con `COLLABORA_LIVE=1`, el asistente **entra al documento como la cuenta «Asistente IA»** y aplica el cambio dentro del editor (Word, `.docx`), de modo que la persona ve su participación en vivo. Es un cliente WebSocket propio (`assistant/websocket.go`, `assistant/collabora.go`) escrito con el protocolo capturado en Collabora 26.04.6.2 (`assistant/COLLABORA_PROTOCOLO_CAPTURADO.md`).
- Solo hace un reemplazo de texto dentro de un párrafo, que debe aparecer exactamente una vez (se comprueba leyendo el `.docx` antes), y solo tras la aprobación de la persona. Después confirma leyendo el archivo guardado; si no ve el cambio en 30 s responde que no pudo confirmarlo.
- En vivo no crea documentos (los `.docx` nuevos los escribe la cuenta de servicio), no escribe en varios párrafos ni sigue la edición que la persona haga a la vez. El documento debe estar compartido con «Asistente IA» con permiso de edición.
- Se fija la versión de Collabora en `docker-compose.yml` porque el protocolo es interno y puede cambiar entre versiones: al actualizarla, repite la captura y las pruebas.
- Variables: `COLLABORA_LIVE` (0/1), `COLLABORA_WS_URL` (por defecto `ws://collabora:9980`, red interna de Docker) y `COLLABORA_INSECURE_TLS` (solo si usas `wss://` con certificado propio).
- Para `.md`, `.txt` y `.csv` sigue la edición por WebDAV de arriba (Collabora no los abre).

## Voz propia de Oshin (Pocket TTS)

Pocket TTS puede hablar con la voz de una grabación de referencia en lugar de la voz Lola. Es opcional: sin configurarlo, usa Lola.

1. Guarda un WAV de unos 15 segundos, limpio y sin ruido, en `pocket-tts/voces/` (el repositorio versiona solo `Voz-Oshin-15s.wav`; el resto de audios de esa carpeta no se suben).
2. `docker-compose.yml` lo monta en el contenedor y lo indica con `TTS_VOICE_FILE: /voces/Voz-Oshin-15s.wav`. Para otra voz, cambia ese nombre.
3. **Clonar necesita los pesos con clonación** `kyutai/pocket-tts`, que están restringidos: acepta sus condiciones en Hugging Face con tu cuenta y define `HF_TOKEN` en `.env` (solo se usa para descargarlos una vez; después quedan en el volumen `pocket_tts_models`). Con los pesos públicos «sin clonación» solo hay voces de catálogo.
4. La primera vez, `pocket-tts` calcula la voz y la **exporta** a `/models/voz-<huella>.safetensors` en ese mismo volumen; los arranques siguientes la cargan al instante. Si cambias el WAV, la huella cambia y se recalcula.

Voz por personaje (opcional): con un WAV en `pocket-tts/voces/Voz-Brenda-15s.wav` (o la ruta que indique `BRENDA_VOICE_FILE`), Brenda habla con esa voz; sin él usa la voz por defecto. `TTS_TRUNCATE=0` usa el audio de referencia completo en lugar de recortarlo. La voz de una persona real no se sube al repositorio.
5. Si el archivo no existe o los pesos no permiten clonar, escribe «No se pudo clonar…» en el registro y vuelve a la voz Lola.

Clona únicamente voces de quien ha dado su consentimiento. El audio de una persona identificable es un dato personal y quien lo sube a un repositorio lo publica; por eso solo se versiona el recorte de 15 segundos.

## Sesión y acceso a Nextcloud

- **Duración:** la sesión del asistente dura lo que el token de Keycloak. Los realms usan `accessTokenLifespan: 3600` (1 hora) en lugar de los 5 minutos por defecto, que hacían fallar «Aplicar» y el guardado con «La sesión caducó». Está en las plantillas de los realms, en `scripts/nexo-tenant.py` y en `scripts/actualizar-host.sh` (que lo aplica a los realms ya creados). Las sesiones abiertas antes del cambio conservan los 5 minutos hasta que se vuelva a entrar.
- **Reinicios:** los permisos de Nextcloud de cada sesión se guardan cifrados (AES-256-GCM, clave derivada de `AI_SESSION_SECRET`) en `file-tokens.enc` dentro de `ASSISTANT_DATA`, con permisos 600. Así, reiniciar el contenedor no deja a las sesiones abiertas sin acceso a sus archivos. Si cambias `AI_SESSION_SECRET`, o si la sesión es anterior a esta función, el acceso no se recupera y hay que volver a iniciar sesión (mientras tanto AIRI muestra «No se pudo guardar tu personaje en Nextcloud. Se reintentará.»).

## Escenario de AIRI: baile y encuadre

- **Botón de baile** (💃): aparece solo en la página de inicio de AIRI, junto al menú. Los modelos VRM bailan con `.vrma` y también con `.vmd` (retargeting en vivo de huesos MMD a huesos humanoides VRM); los modelos MMD bailan con `.vmd` nativo. Sirven los bailes del servidor (`baile1..8.vrma` y `baile1..8.vmd` en `/airi/stage/nexo/dances/`) o un archivo local, con una música que elige la persona. Todo ocurre en el navegador; no se sube ningún archivo (`assistant/web/assets/stage-dance.js`). El botón valida el formato según el personaje actual: `.vrma` con MMD se rechaza con un aviso claro y se pide usar `.vmd`.
- **Encuadre:** desde AIRI 0.16.1 el escenario ocupa el ancho libre junto al chat y centra al personaje ahí, por lo que Nexo ya no aplica ningún desplazamiento propio. Una migración única (`nexo-offset-x-v2`) reinicia a 0 los desplazamientos de 0,4 m que usaron versiones anteriores.
- **Menú de ajustes del celular:** «Audición» y «Todos los ajustes» solo se muestran al administrador de la empresa; al resto se le ocultan porque el guardia de rutas bloquea esas pantallas.
- **Compilación:** `assistant/airi/configure.mjs` aplica los parches sobre el código de AIRI y falla si un punto de integración ya no existe. Al subir de versión, ejecútalo sobre una copia limpia de la etiqueta nueva antes de reconstruir. La 0.16.1 exigió sustituir `modules/pwa.ts` por un registro vacío, porque el plugin PWA está desactivado en esta compilación.

## Programar videoconferencias

Hay dos caminos y ambos crean un evento en el **Calendario de Nextcloud** de quien lo pide, con el enlace de una sala de Jitsi de su empresa (`/<empresa>/jitsi/<nombre>-<código>`):

- **Formulario:** entrada «Programar reunión · EMPRESA» del menú de Nextcloud (`/airi/reunion?tenant=<empresa>`, solo si la empresa tiene videoconferencia). Pide título, día, hora, duración e invitados opcionales.
- **Desde el chat:** al pedirle a Oshin «programa una videoconferencia…», propone la reunión como cualquier otra acción del asistente: se muestra una tarjeta con título, inicio, duración e invitados y **no se crea nada hasta pulsar «Aplicar»** (acción `agendar`, igual que crear o editar archivos).

Detalles:

- El evento se escribe por CalDAV con la sesión de la persona (`PUT` en su calendario `personal`) y lleva un aviso 10 minutos antes. La hora es la de la empresa (`MEETING_TZ`, por defecto `America/Lima`).
- Validaciones: título de hasta 120 caracteres, inicio desde ahora hasta 2 años, duración de 15 a 480 minutos y hasta 20 invitados con correo válido.
- Los invitados **de la misma Nextcloud** reciben el evento en su calendario. La entrega por correo a direcciones externas necesita configurar SMTP en Nextcloud (`mail_smtphost` está vacío): sin él el Calendario muestra «Failed to deliver invitation».
- La sala de Jitsi no se restringe a los invitados: quien tenga el enlace y acceso a la empresa puede entrar.


## Texto privado de Brenda

El texto de Brenda que viaja en el repositorio (`brendaPromptText` en `assistant/providers.go`) es neutro y apto para mostrarse en eventos. Para usar una version propia, sin subirla a git, guardela en `assistant/personal/brenda.txt` y define en el `.env` `BRENDA_PROMPT_FILE=/personal/brenda.txt`. La carpeta `assistant/personal/` esta en `.gitignore` y se monta solo de lectura en el contenedor; si el archivo no existe o esta vacio se usa el texto del repositorio. Aplique el cambio con `docker compose up -d assistant`.
