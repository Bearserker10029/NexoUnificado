<!-- SPDX-FileCopyrightText: 2026 Kent Lin, Luis Quillas, Jeniffer Castillo
     SPDX-License-Identifier: Apache-2.0 -->
# Asistente IA

El [registro de empresas](../../tenants/registry.json) permite que el proveedor habilite la función para ACME y EDU con `ai_provider: ["groq", "gemini"]`. Un valor `null` la deshabilita para toda la empresa; omitir el campo elige Gemini. La habilitación no concede acceso por sí sola: el administrador de cada empresa decide desde **Sectores y usuarios** si pueden entrar todos, nadie o solo usuarios seleccionados.

## Evidencias

- [Chat de ACME con una respuesta real de Gemini 3.5 Flash-Lite](chat-gemini.png).
- [Reproductor de la respuesta](audio-pocket-tts.png) y [grabación WAV en español, generada por Pocket TTS](respuesta-pocket-tts.wav).
- [Entrada Asistente IA · ACME en el menú de Nextcloud](menu-nextcloud.png). Al pulsarla, Keycloak reutilizó la sesión y abrió el chat sin pedir credenciales de nuevo.

Copyright 2026 Kent Lin, Luis Quillas, Jeniffer Castillo. Las evidencias del grupo se entregan bajo Apache-2.0.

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

Con la cuenta de servicio activa, el asistente puede **proponer** crear un archivo de texto (`.md`, `.txt`) o editar uno existente (`.md`, `.txt`, `.csv`). Nunca lo hace solo: muestra la propuesta completa (el contenido, o el texto que cambia y por cuál) y solo escribe cuando la persona pulsa **Aplicar**.

- **Chat** (`/airi/`): la propuesta aparece bajo la respuesta con los botones Aplicar y Descartar.
- **Escenario de AIRI** (`/airi/stage/`): el avatar responde con voz y una capa de la página muestra la tarjeta de aprobación. Para que el texto del archivo no se lea en voz alta, el bloque se retira de lo que dice.
- **Crear**: el archivo lo escribe `<empresa>.asistente-ia` en su carpeta «Asistente IA» y se comparte con quien lo pidió (lectura y edición).
- **Editar**: la persona debe compartir antes el archivo con «Asistente IA» en Nextcloud, con permiso de edición. El asistente reemplaza un texto que debe aparecer exactamente una vez, con `If-Match` para no pisar un cambio hecho mientras tanto. Los archivos que creó el asistente se editan como «Asistente IA/nombre».
- **Seguridad**: la propuesta lleva un ticket firmado para esa persona (10 minutos) y el servidor rechaza cualquier acción alterada. El texto de los archivos que lee el asistente puede traer instrucciones ocultas, por eso la aprobación humana es obligatoria. La cuenta de servicio solo toca lo que se le compartió.
- **Qué modelo conviene**: el bloque con el archivo es largo. Con Claude (`ai_provider: "anthropic"`) cabe completo; Gemini y Groq cortan las respuestas hacia los 3000 caracteres y, si la propuesta queda cortada, se descarta.

### Claude como proveedor

Define `ANTHROPIC_API_KEY` en `.env` y pon `"anthropic"` en `ai_provider` de la empresa (por ejemplo `["anthropic", "gemini"]` para tener respaldo). `ANTHROPIC_MODEL` (por defecto `claude-sonnet-5-5`) y `ANTHROPIC_VERSION` son opcionales.

### Collabora: lo que hace y lo que no

- Si el archivo está abierto en Collabora, Nextcloud lo bloquea y la edición responde «ábrelo después»: no se pisa el trabajo de la persona.
- Con `COLLABORA_LIVE=1`, el asistente **entra al documento como la cuenta «Asistente IA»** y aplica el cambio dentro del editor (Word, `.docx`), de modo que la persona ve su participación en vivo. Es un cliente WebSocket propio (`assistant/websocket.go`, `assistant/collabora.go`) escrito con el protocolo capturado en Collabora 26.04.6.2 (`assistant/COLLABORA_PROTOCOLO_CAPTURADO.md`).
- Solo hace un reemplazo de texto dentro de un párrafo, que debe aparecer exactamente una vez (se comprueba leyendo el `.docx` antes), y solo tras la aprobación de la persona. Después confirma leyendo el archivo guardado; si no ve el cambio en 30 s responde que no pudo confirmarlo.
- No crea `.docx`, no escribe en varios párrafos ni sigue la edición que la persona haga a la vez. El documento debe estar compartido con «Asistente IA» con permiso de edición.
- Se fija la versión de Collabora en `docker-compose.yml` porque el protocolo es interno y puede cambiar entre versiones: al actualizarla, repite la captura y las pruebas.
- Variables: `COLLABORA_LIVE` (0/1), `COLLABORA_WS_URL` (por defecto `ws://collabora:9980`, red interna de Docker) y `COLLABORA_INSECURE_TLS` (solo si usas `wss://` con certificado propio).
- Para `.md`, `.txt` y `.csv` sigue la edición por WebDAV de arriba (Collabora no los abre).

## Texto privado de Brenda

El texto de Brenda que viaja en el repositorio (`brendaPromptText` en `assistant/providers.go`) es neutro y apto para mostrarse en eventos. Para usar una version propia, sin subirla a git, guardela en `assistant/personal/brenda.txt` y define en el `.env` `BRENDA_PROMPT_FILE=/personal/brenda.txt`. La carpeta `assistant/personal/` esta en `.gitignore` y se monta solo de lectura en el contenedor; si el archivo no existe o esta vacio se usa el texto del repositorio. Aplique el cambio con `docker compose up -d assistant`.
