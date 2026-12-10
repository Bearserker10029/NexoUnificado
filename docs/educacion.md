# Educación (`nexo-education`)

Servicio propio en Go (`education/`) para instituciones educativas. Reutiliza la
sesión `nexo_voip` (no tiene cuentas propias) y se abre dentro del espacio de
trabajo en `/<institución>/aula/` cuando el tenant tiene el servicio `aula`.
Sustituye al antiguo tenant de pruebas `beta`, que se eliminó.

## Tipo de organización

Cada entrada de `tenants/registry.json` declara qué es:

- `org_type`: `empresa` (por defecto) o `educacion`.
- `institution_kind` (solo educación): `superior` (por defecto) o `colegio`.

El tipo cambia los textos y los módulos: una empresa ofrece asistencia y
capacitación; una institución añade el aula. El generador
(`scripts/nexo-tenant.py`) rechaza combinaciones incoherentes (`aula` en una
empresa, `institution_kind` en una empresa, un colegio con asistente IA que no
declare `ai_minors_ok: true`).

Alta de una institución:

```
python3 scripts/nexo-tenant.py add edu2 --range-prefix 3 \
  --org-type educacion --institution-kind colegio
python3 scripts/nexo-tenant.py render
docker compose up -d --build
```

## Roles

Grupos de Keycloak por institución: `<t>-administradores`, `<t>-docentes`,
`<t>-alumnos` y, solo en colegios, `<t>-apoderados`. El servicio valida el rol
en cada llamada; la pantalla solo muestra lo que el rol puede hacer.

- Docente: crea cursos y secciones, carga alumnos por CSV, publica lecciones y
  tareas, califica y toma asistencia en sus secciones.
- Alumno: ve sus secciones, lecciones, entrega tareas y consulta notas y asistencia.
- Administrador: ve todo y gestiona la política de contactos.
- Apoderado (colegio): autoriza el consentimiento y ve notas y asistencia de sus hijos.

Las cuentas se crean con `scripts/crear-usuarios-edu.sh` (CSV con usuario,
nombre, rol[, correo]); los usuarios del tenant llevan el prefijo `<t>.`.

## Funciones

- Cursos y secciones. Alumnos por CSV (`usuario,nombre[,menor,apoderado]`, coma o
  punto y coma, hasta 2000 filas y 2 MB; las celdas que empiezan por `=`, `+`, `-`
  o `@` se neutralizan en las exportaciones).
- Capacitación por curso: lecciones que gestiona el docente y que el alumno marca
  como hechas.
- Tareas con fecha límite y entrega; la entrega tardía queda marcada.
- Notas en escala 0–20 con pesos por tarea y promedio ponderado. La libreta se
  exporta en CSV (`/api/.../libreta.csv`).
- Asistencia por clase: presente, tarde, ausente o justificado. El porcentaje es
  (presente + tarde) / (presente + tarde + ausente); lo justificado no cuenta.

## Reglas de colegio (menores)

- Un menor sin consentimiento del apoderado recibe 403 con código `consent`.
- Política de contactos: un menor solo puede contactar a sus docentes y
  apoderados (y a compañeros si `minors.peer_chat` está activo). La consulta es
  `GET /api/policy/contacts` y `/api/policy/can-contact` (solo administradores).
- Asterisk: el marcado entre instituciones (`9` + extensión) queda denegado.
- Matrix: sin búsqueda de salas ni salas públicas.
- Asistente IA: `ai_provider: null` salvo que se declare `ai_minors_ok: true`
  con un proveedor que admita menores.

## Verificación hecha

- `go vet` y `go test -race` del servicio (13 pruebas), de `voip-gateway` y de los
  tests Python del generador (`tests/test_multiempresa.py`, `tests/test_educacion.py`).
- Recorrido de interfaz con un navegador automatizado: docente, alumno menor
  bloqueado hasta el consentimiento, apoderado, administrador, sin errores de JavaScript.

## Pendiente y límites

Nada de esto se levantó con Docker en el entorno de desarrollo:

- Probar el stack completo (`docker compose up -d --build`) y el volumen de
  `education_data`. Si existía, `synapse_beta_data` puede borrarse con
  `docker volume rm`.
- La política de contactos es una API y refuerzos de configuración; falta que
  Element/Matrix y la pasarela de llamadas la consulten para bloquear en vivo.
- `scripts/crear-usuarios-edu.sh` no se ejecutó contra un Keycloak real.
- Lista "sin probar" del proyecto, sigue abierta: AIRI como administrador y subida
  de modelo, fondo y escena; recorrido de inicio de sesión con usuarios normales;
  llamadas entre redes distintas; capacitación con usuarios reales; integración
  completa de los servicios migrados a Go, incluida la reversión en Asterisk.
- La IA crea y edita archivos como el usuario «Asistente IA» de Nextcloud, con
  aprobación de la persona, desde el chat y desde el escenario de AIRI (ver
  [asistente-ia](asistente-ia/README.md#crear-y-editar-archivos-desde-el-chat-y-el-escenario-de-airi)).
  Falta probarlo contra un Nextcloud real. No aparece como participante con
  cursor dentro de Collabora: está pendiente y necesita un cliente del protocolo
  de Collabora probado contra el stack levantado.
