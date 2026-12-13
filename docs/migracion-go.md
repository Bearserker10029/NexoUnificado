# Migración de los servicios propios a Go

Este documento resume la migración de los dos servicios propios de NexoUnificado
desde Python/Flask a Go:

| Fase | Servicio | Antes | Ahora |
| --- | --- | --- | --- |
| A | `voip-gateway` | `voip-gateway/app.py` (Flask + Gunicorn) | `voip-gateway/*.go` (binario único) |
| B | `assistant` | `assistant/app.py`, `providers.py`, `nextcloud.py` (Flask + Gunicorn) | `assistant/*.go` (binario único) |

Los ficheros Python originales **se retiraron** una vez validada la
migración (comparativa de contrato HTTP ejecutada, pruebas unitarias y
`-race` en verde, `govulncheck` y Trivy sin hallazgos): el repositorio no
conserva código muerto y las imágenes de Docker construyen y ejecutan
únicamente el binario Go. La tabla anterior conserva los nombres solo como
referencia histórica de lo que sustituyó cada fase.

Estado: fases A y B implementadas, compiladas, con pruebas unitarias, `-race`,
`govulncheck`, Trivy y comparativa de contrato HTTP ejecutadas. La prueba de
integración con el stack real (Keycloak, Asterisk, Nextcloud, AIRI y pocket-tts)
**no se ha ejecutado**: falta el entorno completo con sus secretos (ver
«Trabajo pendiente»).

---

## 1. Estructura del código nuevo

```
voip-gateway/
  main.go           servidor HTTP, apagado ordenado, --healthcheck
  config.go         variables de entorno, tenants y orden del registro
  handlers.go       rutas, middleware y plantillas (go:embed)
  oidc.go           OIDC/PKCE, validación de ID token y caché de JWKS
  keycloak.go       administración de usuarios/grupos en Keycloak
  provisioning.go   extensiones, PJSIP y recarga AMI con reversión
  session.go        cookie firmada (HMAC-SHA256)
  templates-go/     plantillas html/template embebidas
  testdata/         golden PJSIP generado con la implementación Python

assistant/
  main.go           servidor HTTP, apagado ordenado, --healthcheck
  config.go         variables de entorno y registro de empresas
  app.go            rutas, middleware, ajustes, chat, voz, SSE y stage AIRI
  providers.go      Gemini, Groq, OpenAI-compatible, cadena de respaldo
  ssrf.go           validación de destinos públicos y dialer seguro
  nextcloud.go      búsqueda/descarga/extracción de ficheros de Nextcloud
  pdf.go            extracción de PDF con pdftotext (sin shell)
  oidc.go           OIDC/PKCE, validación de ID token y caché de JWKS
  session.go        cookie firmada, tickets de voz y almacén de tokens
  web/templates/    plantilla html/template embebida
```

Dependencias de runtime: **solo** `github.com/golang-jwt/jwt/v5 v5.4.0`. Todo lo
demás (HMAC, base64, RSA, templates, SSE) es biblioteca estándar. Compilación con
`CGO_ENABLED=0`.

---

## 2. Compatibilidad del contrato HTTP

Se compararon las dos implementaciones en paralelo (contenedores Python y Go con
la misma configuración) en estado, `Content-Type`, `Location`, cookies y
cabeceras de seguridad.

| Comprobación | Python | Go | Resultado |
| --- | --- | --- | --- |
| `GET /healthz` (voip) | 200 `application/json` | 200 `application/json` | Igual (cuerpo idéntico) |
| `GET /healthz` (assistant) | 200 `application/json` | 200 `application/json` | Igual |
| `GET /login`, `/<tenant>/login` | 302 a Keycloak | 302 a Keycloak | Igual: mismo `redirect_uri`, `client_id`, `scope`, `code_challenge_method=S256` y mismas claves de query |
| `GET /airi/?tenant=<t>` | 302 a Keycloak | 302 a Keycloak | Igual (mismos parámetros PKCE) |
| `GET /airi/callback?state=inválido` | 400 | 400 | Igual (cuerpo HTML de Flask frente a texto plano) |
| `GET /airi/stage/?tenant=<t>` | 302 a `/airi/?tenant=…` | 302 a `/airi/?tenant=…` | Igual |
| `GET /airi/assets/app.js` | 200 `text/javascript` | 200 `text/javascript` | Cuerpo idéntico |
| `GET /airi/api/<t>/settings` sin sesión | 401 JSON | 401 JSON | Igual (mismo mensaje) |
| `POST /airi/api/<t>/chat` sin sesión | 401 JSON | 401 JSON | Igual |
| `GET /<tenant>/config.json` sin sesión | 401 `{"login_url":…}` | 401 `{"login_url":…}` | Cuerpo idéntico |
| `POST /internal/sync` sin secreto | 403 | 403 | Igual |
| `GET /authorize` sin sesión | 403 | 403 | Igual |
| Rutas inexistentes | 404 HTML (Flask) | 404 texto plano (`http.Error`) | Estado igual; **cuerpo y `Content-Type` distintos** |
| Cookie `nexo_assistant` | `Secure; HttpOnly; Path=/airi/; SameSite=Lax` | Igual | Atributos idénticos; valor con formato nuevo |
| Cookie `nexo_oidc_<state>` (voip) | `Secure; HttpOnly; Path=/voip-sso/callback; SameSite=Lax; Max-Age=600` | Igual | Atributos idénticos |
| `Cache-Control` / `Pragma` | `no-store` / `no-cache` (voip) | Igual | Igual |
| CSP del asistente | `default-src 'self'; media-src 'self' blob:; …` | Igual | Igual (stage sobrescribe con sus `sha256`) |

Las cookies de sesión cambian de formato (se abandona `itsdangerous`): el valor es
`base64url(payload).base64url(HMAC-SHA256)`. **Consecuencia:** las sesiones
abiertas antes del despliegue se invalidan y las personas usuarias deben volver a
iniciarse una vez. No se comparte estado con Python.

---

## 3. Métricas antes y después

Medido en el mismo equipo, con Docker Desktop (Engine 29.10.1), contenedores
aislados y las mismas variables de entorno. RSS es `VmRSS` del proceso principal
en reposo (3 s después de arrancar); la carga son 500 peticiones a `/healthz`
con 10 hilos simultáneos (mediana de 3 rondas).

### 3.1 `voip-gateway`

| Métrica | Python (Flask/Gunicorn) | Go | Variación |
| --- | --- | --- | --- |
| Tamaño de imagen | 117,4 MiB | 37,5 MiB | **−68 %** |
| RSS en reposo (PID 1) | 22.172 kB (21,6 MiB) | 9.844 kB (9,6 MiB) | **−55 %** |
| Memoria del contenedor (`docker stats`) | 44,3 MiB | 10,9 MiB | **−75 %** |
| Arranque → `/healthz` sano | 2,39 s | 1,69 s | **−30 %** |
| 500 × `/healthz` (10 hilos) | 2,45 s (186,7 rps) | 1,98 s (189,5 rps) | **−19 %** |
| Construcción en frío (`--no-cache`) | 46,18 s | 99,69 s | **+116 %** |
| Construcción con caché (cambio de código) | 4,21 s | 10,66 s | **+153 %** |
| Trivy HIGH+CRITICAL | 15 (4 SO + 11 Python) | **0** | **−100 %** |

### 3.2 `assistant`

| Métrica | Python (Flask/Gunicorn) | Go | Variación |
| --- | --- | --- | --- |
| Tamaño de imagen | 630,5 MiB | 490,8 MiB | **−22 %** |
| RSS en reposo (PID 1) | 28.280 kB (27,6 MiB) | 9.788 kB (9,6 MiB) | **−65 %** |
| Memoria del contenedor (`docker stats`) | 49,2 MiB | 9,7 MiB | **−80 %** |
| Arranque → `/healthz` sano | 2,79 s | 1,64 s | **−41 %** |
| 500 × `/healthz` (10 hilos) | 2,39 s (180,9 rps) | 1,89 s (272,3 rps) | **−21 %** |
| Construcción en frío (completa) | 1.099,87 s | La etapa AIRI no cambia; la etapa Go en frío son 112,64 s | n/d |
| Construcción con caché (cambio de código) | 39,52 s | 42,11 s | +7 % |
| Trivy HIGH+CRITICAL | 80 (54 SO + 26 Python) | **0** | **−100 %** |

Notas sobre las cifras:

- El tamaño de `assistant` apenas baja porque la imagen incluye el front-end
  AIRI compilado (capa de 288 MiB), que no se ha migrado. La diferencia
  (≈140 MiB) corresponde al runtime y a las dependencias del backend.
- La construcción Go en frío es más lenta porque compila el binario y descarga
  el toolchain. Se han añadido cachés de BuildKit (`/go/pkg/mod` y
  `/root/.cache/go-build`) para que las reconstrucciones con caché sean
  praticamente instantáneas en CI.
- La imagen `voip-gateway` Go mide 37,5 MiB (26,9 MiB antes de `apk upgrade`): el
  `apk upgrade` elimina 4 vulnerabilidades HIGH del `openssl`/`libssl3` de
  Alpine 3.22.
- El arranque medido incluye el `docker run` y el sondeo del healthcheck, por lo
  que la mayor parte del tiempo es del runtime de Docker.

---

## 4. Diferencias de comportamiento explícitas

1. **Cuerpo y `Content-Type` de los errores HTML.** Flask devuelve su página de
   error estándar (`text/html`); Go devuelve el mensaje en `text/plain`. El
   **código de estado es idéntico** en todos los casos comparados. Los errores de
   API (`jsonify`) sí mantienen formato JSON.
2. **Cuerpo de las redirecciones.** Flask renderiza «Redirecting…»; Go emite el
   `<a href>` estándar de `http.Redirect`. Cabecera `Location` y estado 302
   idénticos.
3. **Comentarios HTML eliminados.** `html/template` descarta los comentarios de
   las plantillas (`<!-- … -->`), por lo que la pantalla de acceso pierde una
   línea de comentario interno. No afecta al estilo ni a la funcionalidad.
4. **Formato de cookies.** Se abandona `itsdangerous`; las sesiones previas al
   despliegue se invalidan (un único nuevo inicio de sesión por persona).
5. **Tickets de voz.** El ticket `speech_ticket` pasa de `URLSafeTimedSerializer`
   a HMAC propio con caducidad de 600 s. Los tickets emitidos por la versión
   Python dejan de ser válidos (solo afectan a la reproducción de audio ya
   iniciada).
6. **Escapado JSON.** Flask escapa los caracteres no ASCII (`"La sesi\u00f3n…"`);
   Go emite UTF-8 directo (`"La sesión…"`). Ambos son JSON válido y equivalentes
   para cualquier cliente (`JSON.parse`).
7. **Separadores en el SSE.** Los eventos `data: {...}` se serializan sin espacios
   (Go) y con espacios (Python). El contenido y la secuencia son los mismos; el
   flujo termina igual con `data: [DONE]\n\n`.
8. **Cuerpos demasiado grandes.** El asistente acepta como máximo 32 KiB, igual
   que Python (`MAX_CONTENT_LENGTH`), pero responde 413 en JSON en lugar de la
   página HTML de Flask. En `voip-gateway` el límite es 1 MiB (Python no lo
   limitaba): es un endurecimiento deliberado.
9. **Audio generado.** La respuesta de voz se limita a 32 MiB; si se supera, se
   responde 503 en lugar de reenviar el audio completo.
10. **`Pragma: no-cache`** se mantiene en `voip-gateway`; el asistente nunca lo
    enviaba y Go tampoco.
11. **Redirecciones automáticas de `net/http`.** Las rutas con barra final
    (`/airi` → `/airi/`) responden 301 en Go y 308 en Flask. Ambos son
    redirecciones permanentes y el destino es el mismo.

---

## 5. Revisión de seguridad

| Aspecto | Decisión |
| --- | --- |
| Cookie de sesión | HMAC-SHA256 con comparación en tiempo constante, `Secure`, `HttpOnly`, `SameSite=Lax`, `Path` restringido, sin `Max-Age` (cookie de sesión) |
| Estado OIDC (voip) | Cookie propia firmada, `Max-Age=600`, `Path=/voip-sso/callback` |
| PKCE | `code_challenge_method=S256` obligatorio, *verifier* de 48 bytes y *state*/`nonce` de 32 bytes, comparación en tiempo constante |
| Validación de ID token | RS256 con JWKS cacheado (10 min), se exige `iss`, `aud`, `exp`, `iat`, `sub`, `nonce` y `azp` opcional igual al `client_id` |
| CSRF / Origin | `POST` de API exige `Origin` exactamente igual a `NEXO_URL` y `Content-Type` JSON; los `PUT` de ajustes aceptan `NEXO_URL` o `null` (mismo comportamiento que Python) |
| SSRF | Se valida esquema HTTPS y que todas las IP resueltas sean públicas **al guardar** y **al usar**; el dialer resuelve y valida la IP real (anti DNS rebinding), desactiva proxies y redirecciones, y preserva `Host`/SNI al conectar por IP |
| Descargas de Nextcloud | Sin redirecciones, 2 MiB por fichero, 3 ficheros, 4000 caracteres por fichero, rutas bloqueadas (`..`), DOCX con límites de ZIP (entradas, tamaño, ratio) y PDF limited a las 10 primeras páginas |
| Extracción de PDF | `pdftotext` invocado sin shell, con `stdin`/`stdout`, salida acotada y contexto de 15 s; si falla, el asistente responde sin contexto en lugar de fallar |
| Secretos | No se registran tokens, contraseñas, cookies ni contenidos de ficheros; los registros solo contienen mensajes de error genéricos |
| Contenedor | Imagen multietapa, runtime mínimo (Alpine 3.23 + CA), usuario y grupo 10001, sin `root`, `no-new-privileges` en Compose, volúmenes de solo lectura preservados |
| Análisis | `govulncheck`: **sin vulnerabilidades** en ambos módulos; Trivy: **0 vulnerabilidades** (ningún nivel) en ambas imágenes Go; 15 y 80 hallazgos HIGH/CRITICAL en las imágenes Python |

---

## 6. Pruebas ejecutadas

### 6.1 Go

```
gofmt -l .            # sin diferencias
go vet ./...          # sin avisos (voip-gateway y assistant)
go test ./...         # 16 pruebas (voip) y 23 pruebas (assistant): todas OK
CGO_ENABLED=1 go test -race ./...   # OK en contenedor golang:1.25 (Linux)
go run golang.org/x/vuln/cmd/govulncheck ./...   # No vulnerabilities found.
```

Cobertura highlights (detalle en `voip-gateway/app_test.go` y
`assistant/app_test.go`):

- **voip-gateway**: CRC32/extensiones, PJSIP contra el *golden* generado por
  Python, reutilización y conflicto de extensiones, reversión de AMI, cookie
  manipulada/caducada, PKCE, `state` y tenant incorrectos en el callback,
  validación de ID token, `/authorize`, salud y autenticación de `/config`,
  aprovisionamiento con reversión, protocolo AMI con `ActionID`, acciones internas
  de sincronización, `/entrar` con TOTP y filtrado de grupos/CSRF en el panel de
  empresa.
- **assistant**: selección de proveedor y cadena de respaldo, cookie manipulada y
  caducada, tickets de voz (firma, usuario y caducidad), almacén de tokens de
  fichero (desalojo FIFO y caducidad), redirección OIDC con PKCE, empresas
  deshabilitadas y peticiones cruzadas, permisos y proveedor sin configurar,
  chat + voz + panel de empresa, validación del historial y error del proveedor,
  SSE compatible con OpenAI, modelos y voz de AIRI, inyección del stage y CSP con
  `sha256`, ajustes (marcador de clave, reset, SSRF, Origin), validación de ID
  token (issuer/audience/azp/nonce/exp/iat/sub y firma), SSRF y DNS rebinding,
  extracción TXT/DOCX/PDF, límites de Nextcloud, cancelación del chat y
  palabras clave.

El test de PDF se ejecuta dentro de la imagen con `poppler-utils`
(`alpine:3.23`): `TestPDFExtraction` OK. En Windows se omite (`t.Skip`) porque no
hay `pdftotext`.

### 6.2 Python (caracterización, sin cambios)

```
python -m unittest discover -s tests -v
Ran 32 tests ... FAILED (failures=1)
```

El único fallo es **preexistente y ajeno a la migración**:
`tests/test_nexo_sync.py::test_tarjetas_y_acciones_comparten_una_rejilla_adaptable`
(`template.count('<section class="nx-card')` devuelve 3 y espera 4). Se verificó
que ya fallaba antes de tocar los servicios.

Para ejecutar la suite Python hacen falta las dependencias de
`assistant/requirements.txt` y `voip-gateway/requirements.txt`.

### 6.3 Imágenes

```
docker build -t nexo-voip-gateway:go ./voip-gateway
docker build -t nexo-assistant:go ./assistant
docker run --rm -v /var/run/docker.sock:/var/run/docker.sock aquasec/trivy:latest \
  image --scanners vuln nexo-voip-gateway:go     # 0 vulnerabilidades
docker run --rm -v /var/run/docker.sock:/var/run/docker.sock aquasec/trivy:latest \
  image --scanners vuln nexo-assistant:go         # 0 vulnerabilidades
```

Las imágenes Python de referencia (`nexo-voip-gateway:python-baseline`,
`nexo-assistant:python-baseline`) se reconstruyen con el Dockerfile original:

```powershell
git show HEAD:voip-gateway/Dockerfile | Set-Content voip-gateway/Dockerfile.python-baseline
git show HEAD:assistant/Dockerfile    | Set-Content assistant/Dockerfile.python-baseline
docker build -f voip-gateway/Dockerfile.python-baseline -t nexo-voip-gateway:python-baseline ./voip-gateway
docker build -f assistant/Dockerfile.python-baseline    -t nexo-assistant:python-baseline    ./assistant
```

---

## 7. Despliegue

### 7.1 Requisitos previos

- El `.env` debe seguir conteniendo `KC_VOIP_CLIENT_SECRET`, `VOIP_SESSION_SECRET`,
  `VOIP_AMI_SECRET`, `NEXO_SYNC_SECRET` y `KC_ADMIN_PASSWORD`: los servicios Go
  **exigen** las mismas variables (no hay valores por defecto inseguros).
- `AI_SESSION_SECRET` puede seguir vacío: si lo está, el servicio genera un
  secreto aleatorio en cada arranque (igual que Flask), lo que invalida las
  sesiones al reiniciar. Con el secreto definido las sesiones sobreviven, y
  también el acceso a Nextcloud, que se guarda cifrado con una clave derivada
  de él (ver `docs/asistente-ia/README.md`, «Sesión y acceso a Nextcloud»).

### 7.2 Procedimiento

```powershell
docker compose build voip-gateway assistant
docker compose up -d voip-gateway assistant
docker compose ps --all            # ambos servicios deben quedar "healthy"
docker compose exec voip-gateway /app/voip-gateway --healthcheck
docker compose exec assistant /app/assistant --healthcheck
```

Comprobaciones manuales:

1. `/airi/?tenant=<empresa>` redirige a Keycloak y vuelve con la sesión iniciada.
2. El chat del asistente responde y la reproducción de voz funciona.
3. La administración de empresa (`/voip-sso/<empresa>/empresa/`) permite crear
   usuarios y recargar el PJSIP.
4. `POST /internal/sync` con el secreto correcto sigue sincronizando empresas.

El healthcheck del asistente se añadió al `docker-compose.yml` (no lo tenía) y el
de `pocket-tts` se dejó intacto.

### 7.3 Reversión

```powershell
# 1. Volver a las imágenes Python publicadas y recrear los servicios
docker compose up -d --no-build voip-gateway assistant   # usando los tags previos
# o, reconstruyendo las imágenes de referencia:
git show HEAD:voip-gateway/Dockerfile | Set-Content voip-gateway/Dockerfile.python-baseline
git show HEAD:assistant/Dockerfile    | Set-Content assistant/Dockerfile.python-baseline
docker build -f voip-gateway/Dockerfile.python-baseline -t nexo-voip-gateway:python-baseline ./voip-gateway
docker build -f assistant/Dockerfile.python-baseline    -t nexo-assistant:python-baseline    ./assistant
```

Notas de reversión:

- Los datos persistidos no cambian de formato: `assistant_data` sigue guardando
  `tenant-config.json` (mismo esquema JSON) y `asterisk_dynamic` los ficheros
  PJSIP.
- Al volver a Python, las sesiones en curso de Go no son válidas para Flask
  (formato de cookie distinto): hay que iniciar sesión de nuevo.
- El fichero `voip-gateway/users.json` no se escribe si falla la recarga de AMI,
  igual que en Python.

---

## 8. Trabajo pendiente

- **Integración real con el stack completo** (Keycloak, Asterisk/AMI, Nextcloud,
  AIRI y pocket-tts). No se ha ejecutado porque requiere el entorno completo con
  sus secretos; la comparación de contrato se hizo con servicios Python y Go
  aislados, sin dependencias externas.
- Prueba de extremo a extremo del flujo OIDC contra un Keycloak real (la
  validación del ID token se cubre con JWKS simulados).
- Prueba de la reversión de AMI contra un Asterisk real (cubierta con un AMI
  simulado en las pruebas).
- `govulncheck` y Trivy se ejecutan en contenedores; conviene integrarlos en CI.
