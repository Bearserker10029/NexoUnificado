// Oculta del menú los servicios que el proveedor desactivó para la empresa.
// Se consulta cada pocos segundos: no hace falta recargar ni volver a entrar.
(() => {
    'use strict'
    const links = {
        chat: (t) => `/${t}/element/`,
        telefonia: (t) => `/${t}/voip/`,
        videoconferencia: (t) => `/${t}/jitsi/`,
        capacitacion: (t) => `/${t}/training/`,
        'asistente-ia': (t) => `/airi/?tenant=${t}`,
    }
    const style = document.createElement('style')
    document.head.append(style)

    async function refresh() {
        if (document.hidden) return
        try {
            const response = await fetch(OC.generateUrl('/apps/nexo_sync/servicios'), { credentials: 'same-origin' })
            if (!response.ok) return
            const { tenant, disabled } = await response.json()
            style.textContent = disabled.filter((key) => links[key]).map((key) => {
                const link = `a[href*="${links[key](tenant)}"]`
                return `li:has(> ${link}), ${link} { display: none !important; }`
            }).join('\n')
        } catch {
            // Sin conexión se conserva el menú actual.
        }
    }
    refresh()
    setInterval(refresh, 10000)
    document.addEventListener('visibilitychange', refresh)
})()
