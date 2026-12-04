module nexo/nexo-workspace

// El shell no valida JWT: reutiliza las sesiones ya firmadas del navegador
// (cookies nexo_voip / nexo_assistant) y consulta la sesion de Nextcloud por
// OCS. Por eso no hay dependencias externas ni go.sum: solo biblioteca estandar.
go 1.25
