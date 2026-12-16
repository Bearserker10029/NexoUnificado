# Panel del proveedor

`https://<NEXO_HOST>:8443/voip-sso/proveedor/` (servicio `voip-gateway`, en Go)
permite crear el administrador de una empresa y elegir sus servicios. El botón **Cerrar sesión** del panel termina la sesión del panel y la de Keycloak.

## Primera vez: crear la cuenta del proveedor

### Desde `.env`

```
PROVIDER_ADMIN_USER=proveedor
PROVIDER_ADMIN_EMAIL=proveedor@tu-dominio.com
PROVIDER_ADMIN_PASSWORD=una-clave-temporal-de-12-o-mas
```

```powershell
docker compose up -d voip-gateway
```

El gateway crea la cuenta si no existe, con cambio de clave y TOTP obligatorios.
Una cuenta existente no se modifica: estas variables no sirven para restablecer
una clave. Después del primer acceso, borra la clave de `.env`. El resultado
aparece en `docker compose logs voip-gateway`.

### Con el script

La cuenta vive en el realm `nexo` de Keycloak, dentro de `nexo-administradores`.
No es la cuenta `nexo_admin` de Nextcloud ni la de la consola de Keycloak.
En PowerShell, desde la raíz del repositorio (cambia correo y clave):

```powershell
cmd.exe /c "docker exec -i -e ADMIN_USER=proveedor -e ADMIN_EMAIL=proveedor@nexo.test -e ADMIN_PASSWORD=CambiaEstaClave#2026 nexo-keycloak sh -s < scripts\crear-admin-proveedor.sh"
```

Al primer acceso se cambia la clave y se configura TOTP.

## Crear el administrador de una empresa

1. Elige la empresa.
2. Escribe el usuario corto (`kent`): se crea `acme.kent`.
3. Completa nombre, apellido y correo. Recibe todos los servicios de la empresa.
4. Copia la clave temporal: se muestra una sola vez.

La cuenta queda en `<empresa>-administradores`, `<empresa>-todos` y los
servicios de la empresa. Si falla la asignación de un grupo, la cuenta se borra. Una
cuenta existente nunca se modifica al intentar crearla de nuevo.

## Activar o desactivar servicios de una empresa

1. Elige la empresa.
2. En **Servicios de <empresa>**, desmarca Chat, Telefonía, Videoconferencia,
   Capacitación o Asistente IA y pulsa **Guardar**.

En unos segundos la opción desaparece del menú de Nextcloud de toda la empresa,
sin cerrar sesión ni recargar. Al marcarla de nuevo, reaparece. Los grupos de
cada persona no cambian: el servicio desactivado se marca con un grupo vacío
`<empresa>-pausado-<servicio>` en Keycloak.

Además del menú, el servidor bloquea Videoconferencia y Capacitación, y no
entrega la configuración de Telefonía. Chat y Asistente IA solo se ocultan del
menú: quien conozca la dirección todavía puede abrirlos.

## Límites

- Solo ofrece servicios desplegados para la empresa en `tenants/registry.json`.
- Aula no se puede desactivar desde el panel.
- Añadir un servicio que la empresa no tiene, o crear una empresa, sigue
  requiriendo editar el registro, `python scripts/nexo-tenant.py render` y `docker compose up -d --build`.
- Los administradores conservan siempre Asistencia, Capacitación y Asistente IA.
- No gestiona usuarios normales: eso lo hace cada administrador de empresa.

## Nombres de usuario

Todo usuario de empresa empieza por `<empresa>.` (también se admiten `_` y `-`).
Lo exigen el panel del proveedor, el panel de empresa, `crear-admin-empresa.sh`
y las altas desde Cuentas de Nextcloud.
