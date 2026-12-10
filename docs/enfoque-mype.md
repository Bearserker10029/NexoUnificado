# Nexo Unificado para MYPES (Xpostem)

Nexo Unificado dejó de ser un proyecto de curso: se prepara para la Xpostem como
plataforma de comunicación y colaboración para micro y pequeñas empresas.

## Qué ofrece

| Necesidad de la empresa | Componente | Estado (2026-12-05) |
|---|---|---|
| Acceso único | Keycloak | Operativo; falta probar el recorrido completo con usuarios normales |
| Chat y llamadas internas 1:1 | Element/Matrix | Desplegado; falta probar llamadas entre redes distintas |
| Videoconferencia grupal | Jitsi por empresa | Desplegado |
| Llamadas entre empresas | Asterisk (`9 + extensión`) | Aún no depende de las alianzas |
| Archivos, tableros, pizarra, formularios, calendario | Nextcloud | Colaboración probada en tableros; pizarra probada a nivel de servidor |
| Asistencia | `nexo-attendance` ([detalle](asistencia.md)) | Operativo; reporte para administradores y, a futuro, Recursos Humanos |
| Capacitación | `nexo-training` ([detalle](capacitacion.md)) | Operativo; falta probar con usuarios reales |
| Aula virtual (instituciones educativas) | `nexo-education` ([detalle](educacion.md)) | Implementado y probado con pruebas unitarias y de interfaz; sin desplegar con Docker |
| Colaboración entre empresas | [Alianzas](alianzas.md) | Archivos, tableros, calendarios y formularios |

## Criterio técnico: Go para el código propio

Los servicios propios se escriben en Go: un binario por servicio, imágenes más
pequeñas y menor consumo de memoria. La migración de `voip-gateway` y
`assistant` está en [migracion-go.md](migracion-go.md).

- El código nuevo de servicios y herramientas se escribe en Go.
- Las extensiones de Nextcloud siguen en PHP, que es lo que admite la plataforma.
- Los productos de terceros (Synapse, Jitsi) conservan su lenguaje.

Python propio que queda:

| Archivo | Función | Recomendación |
|---|---|---|
| `scripts/nexo-tenant.py` | Genera la configuración por empresa | Primer candidato a Go. Se ejecuta puntualmente: la ganancia es una sola cadena de herramientas, no velocidad |
| `tests/*.py` | Pruebas de configuración | Pasar a Go junto con el generador |
| `scripts/h7-totp.py` | Utilidad de TOTP | Migrar o retirar |
| `pocket-tts/app.py` | Voz sintética sobre una librería de Python | Mantener |
| `assistant/vrm-optimized/resize_vrm.py` | Preparación de recursos | Mantener salvo que se use con frecuencia |

## Pendientes antes de ofrecerlo a una empresa

- Crear el administrador de cada empresa (EDU no tiene).
- Sustituir el certificado autofirmado por uno válido.
- Conectar las llamadas entre empresas con las alianzas.
- Retirar del repositorio `compose-build.log` y `compose-up.log`.
