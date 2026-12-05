# Asistencia, trabajo compartido y capacitación

Este documento describe los servicios que se suman al espacio de trabajo de Nexo
sin crear una segunda base de usuarios ni un segundo inicio de sesión.

## Asistencia (`nexo-attendance`)

`attendance/` es un servicio propio en Go. Reutiliza la cookie firmada
`nexo_voip` que emite `voip-gateway` y, como respaldo, la sesión de Nextcloud por
OCS. No tiene usuarios ni contraseñas propias.

| Ruta | Quién entra | Qué hace |
|---|---|---|
| `/attendance/` | Modo tradicional de una sola empresa | Marcaciones y reportes |
| `/<empresa>/attendance/` | Personas de esa empresa | Marcaciones y reportes de su empresa |

Cada persona puede registrar:

- entrada;
- uno o varios descansos (inicio y fin);
- salida.

La salida cierra automáticamente cualquier descanso que haya quedado abierto.
Las horas se guardan en UTC y la fecha de trabajo se calcula con
`ATTENDANCE_TIMEZONE` (por defecto `America/Lima`).

### Reportes

El reporte está disponible desde el primer arranque, aunque todavía no existan
sectores, usuarios ni marcaciones. En ese caso se muestra vacío y se llena a
medida que el equipo marca.

Pueden consultarlo y descargarlo:

- `<empresa>-administradores`;
- `<empresa>-area-recursos-humanos`;
- `<empresa>-area-rrhh`;
- en modo tradicional, `admin` o `nexo-administradores`.

El reporte se puede filtrar por rango de fechas y por persona, y se descarga en
CSV (UTF-8 con BOM para que Excel lo abra correctamente).

### Base de datos

La tarea `attendance-db-init` crea en la MariaDB existente:

- la base `nexo_attendance`;
- el usuario `nexo_attendance`;
- los permisos sobre esa base.

El servicio Go crea y actualiza sus tablas al arrancar:

- `attendance_days`: una fila por persona y día;
- `attendance_breaks`: descansos de cada jornada;
- `attendance_audit`: auditoría de las marcaciones.

Los datos de todas las empresas comparten la base, pero cada consulta se filtra
por la empresa de la sesión. Una cookie de ACME no puede leer ni escribir datos
de BETA.

### Puesta en marcha

Los secretos nuevos se generan con el script existente:

```powershell
.\scripts\new-secrets.ps1
docker compose up -d --build
```

El script agrega `ATTENDANCE_DB_PASSWORD` y `WHITEBOARD_JWT_SECRET` si faltan en
`.env`, sin cambiar los valores que ya existan. `ATTENDANCE_TIMEZONE` es
opcional; si no se define, se usa `America/Lima`.

## Formularios, tableros, calendario y pizarra

Las apps oficiales de Nextcloud se instalan y habilitan automáticamente:

| App | Uso | Dónde se abre |
|---|---|---|
| `forms` | Formularios y encuestas | `/docs/apps/forms/` |
| `deck` | Tableros de tareas | `/docs/apps/deck/` |
| `calendar` | Calendario compartido | `/docs/apps/calendar/` |
| `whiteboard` | Pizarra colaborativa | Desde **Archivos → Nuevo → Whiteboard** |

`whiteboard` no tiene una página índice propia: se crea y se abre desde
Archivos. El servidor WebSocket `nextcloud-whiteboard` es obligatorio incluso
cuando edita una sola persona; sin él los cambios quedan en el navegador y no se
guardan en Nextcloud.

La configuración se aplica en `nextcloud-menu-init`:

- `collabBackendUrl=https://<NEXO_HOST>:8443/whiteboard`;
- `jwt_secret_key` con el mismo valor que `WHITEBOARD_JWT_SECRET`;
- el secreto del contenedor se pasa como `JWT_SECRET_KEY`.

El grupo automático `<empresa>-todos` contiene a todas las personas de la
empresa. Sirve para compartir formularios, tableros, calendarios y pizarras sin
depender de que exista un sector.

## Capacitación con Kolibri

Kolibri no es multiempresa. Por eso se levanta una instancia y un volumen por
cada empresa que tenga el servicio `capacitacion` en
`tenants/registry.json`:

```json
"services": ["chat", "telefonia", "videoconferencia", "capacitacion"]
```

Rutas por empresa:

- `/<empresa>/kolibri/`: interfaz de Kolibri;
- `/<empresa>/kolibri-zip/`: contenido ZIP de Kolibri.

Ambas rutas pasan por `auth_request`; solo entran personas con sesión de esa
empresa y con el servicio contratado, el grupo `<empresa>-todos` o el grupo de
administradores.

El contenido se conserva en el volumen `kolibri_<empresa>_data`, montado en
`/kolibri`. Para cargar cursos se usa el puerto ZIP interno (`8081`) a través de
la ruta `/<empresa>/kolibri-zip/`, no se publica ese puerto al exterior.

## Comprobaciones

```powershell
docker compose --env-file .env.example config --quiet
docker compose ps --all
docker compose logs nexo-attendance
docker compose logs nextcloud-whiteboard
docker compose logs nextcloud-menu-init
docker compose logs kolibri-acme
```

En la interfaz, un administrador puede abrir **Asistencia** desde el espacio de
trabajo y ver el reporte vacío antes de que existan marcaciones.
