# Alianzas entre empresas

Por defecto ninguna persona de una empresa puede compartir con otra. El bloqueo se
aplica en el servidor (app `nexo_sync`), no solo en el buscador.

## Uso

En Nextcloud, **Sectores y usuarios → Alianzas entre empresas** (solo
administradores de empresa):

1. Un administrador solicita la alianza.
2. El administrador de la otra empresa la acepta o la rechaza.
3. Cada administrador elige a las personas de su empresa que participan.
4. Esas personas comparten con el grupo `Alianza A · B`.

Cualquiera de los dos puede revocarla: el grupo se borra y se pierde el acceso a
lo compartido a través de él. Los eventos quedan en el registro de Nextcloud.

## Qué se controla

| Contenido | Dentro de la empresa | Con otra empresa |
|---|---|---|
| Archivos, carpetas y pizarras | Permitido | Solo mediante el grupo de alianza |
| Tableros de Deck | Permitido | Solo mediante el grupo de alianza |
| Calendarios y contactos | Permitido | Solo mediante el grupo de alianza |
| Formularios | Permitido | Solo mediante el grupo de alianza |
| Asistencia y Capacitación | Por empresa | Nunca |

Quien recibe contenido de la otra empresa no puede volver a compartirlo ni ceder
su propiedad.

## Límites

- Los enlaces públicos y el compartido por correo siguen la política general de
  Nextcloud; no los controla esta función.
- Lo compartido entre empresas antes de activar el bloqueo no se retira solo.
- Las llamadas (Asterisk) siguen gobernadas por `tenants/registry.json`; todavía
  no dependen de las alianzas. Tampoco hay reuniones ni chat compartidos.
- Las cuentas de plataforma, sin empresa, no tienen restricción.
