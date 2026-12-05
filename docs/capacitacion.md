# Capacitación (`nexo-training`)

Servicio propio en Go (`training/`) que sustituye a Kolibri. Usa la sesión
`nexo_voip` de Nexo (o la de Nextcloud como respaldo): no tiene cuentas ni
segundo inicio de sesión. Se abre dentro del espacio de trabajo en
`/<empresa>/training/` si la empresa tiene el servicio `capacitacion`.

## Quién hace qué

| Persona | Puede |
|---|---|
| `<empresa>-administradores` y áreas `recursos-humanos` o `rrhh` | Publicar, eliminar y ver el avance |
| Resto de la empresa | Ver lo asignado a toda la empresa o a su área, y marcarlo como completado |

## Publicar

Cada capacitación tiene título, descripción, fecha límite opcional y **un
archivo o un enlace `https://`**. En *Áreas* se escribe el nombre del área sin
prefijo (`ventas` para `acme-area-ventas`), separadas por comas; vacío significa
toda la empresa.

Archivos admitidos: PDF, MP4, WebM, MP3, PNG, JPG, TXT, DOCX, PPTX, XLSX, ODT,
ODP y ZIP. No se admite HTML ni SVG, porque se ejecutarían en el dominio de Nexo.
El máximo por archivo es `TRAINING_MAX_UPLOAD_MB` (500 por defecto); Nginx corta
en 512 MB. No hay cuota total: hay que vigilar el disco.

## Lecciones en orden

El archivo o enlace con el que se publica es la lección 1. **Añadir lección**
agrega más al final, con texto, archivo o enlace; **Subir** cambia el orden
(la lección 1 no se mueve). Hasta 50.

- Cada lección se habilita al terminar la anterior. El contenido bloqueado no se
  envía a quien cursa.
- Si tiene archivo o enlace, hay que abrirlo antes de marcarla como terminada.
- Sin examen, la capacitación se completa al terminar la última lección; con
  examen, este se habilita en ese momento.
- Quien ya completó sigue completado si se añaden lecciones después.

## Examen (opcional)

En cada capacitación, **Añadir examen** abre el editor. Cada opción va en una
línea y las correctas empiezan con `*`; con una sola correcta la pregunta es de
opción única y con varias, múltiple (hay que acertarlas todas). Se define la
nota mínima sobre 100 y los intentos (0 = sin límite). Hasta 50 preguntas.

- Con una sola lección hay que abrir el material antes de rendirlo; con varias,
  terminarlas todas.
- **Temporizador** opcional, hasta 240 minutos. El intento se descuenta al pulsar
  *Comenzar* y el tiempo corre aunque se cierre la página. Al llegar a cero se
  envía lo marcado; el servidor admite 15 segundos de margen y rechaza lo que
  llegue después.
- Se califica en el servidor y las respuestas correctas no se envían a quien rinde.
- La capacitación solo queda completada al aprobar.
- El avance muestra mejor nota e intentos, y permite reiniciar intentos.
- **Guardar cambios en el examen borra notas, intentos y completadas.** Quitarlo
  borra notas e intentos y conserva las completadas.

## Avance

En las capacitaciones sin examen, para marcar una capacitación como completada hay que haber abierto el material
desde Nexo. El estado lo declara la persona: no se comprueba que haya leído o
visto todo.

El avance **solo incluye a quienes han entrado alguna vez a Capacitación**,
porque el servicio no consulta el directorio de Keycloak. Los cambios de área se
reflejan cuando la persona vuelve a entrar.

## Reporte

**Descargar reporte general (CSV)** incluye todas las capacitaciones de la
empresa; cada una tiene además **Descargar CSV**. Columnas: capacitación, fecha
límite, usuario, nombre, estado, lecciones, mejor nota, intentos y fecha de
completada (UTC). Se abre en Excel.

## Datos y respaldo

Archivos y registros se guardan en el volumen `training_data`
(`capacitacion.json` y `files/`). No usa base de datos y admite una sola réplica.
Para respaldarlo:

```sh
docker run --rm -v nexo_training_data:/data -v "$PWD":/respaldo alpine \
  tar czf /respaldo/capacitacion.tgz -C /data .
```

## Desde Kolibri

Se retiraron los servicios `kolibri-<empresa>`. Docker no borra sus volúmenes
(`nexo_kolibri_<empresa>_data`); el contenido no se migra.

## Desplegar

```sh
docker compose up -d --build --remove-orphans
docker compose up -d --no-deps --force-recreate nextcloud-tenants-init
```

`--remove-orphans` retira los contenedores de Kolibri. La segunda orden
reescribe el menú por empresa.
