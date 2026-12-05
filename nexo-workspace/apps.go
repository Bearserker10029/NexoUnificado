package main

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"strings"
)

// AppEntry es una entrada del catalogo de aplicaciones del shell.
type AppEntry struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	URL   string `json:"url"`
	Icon  string `json:"icon"`
	// Aliases son rutas del menu de Nextcloud que abren esta aplicacion. Sirve
	// para las entradas de External Sites (que apuntan a /apps/external/N/) y
	// para portadas que no coinciden con la URL canonica de la aplicacion.
	Aliases []string `json:"aliases,omitempty"`
	// External marca una URL de otro origen: se abre en un iframe propio y el
	// administrador debe permitir el embebido en ese sitio (X-Frame-Options).
	External bool `json:"external"`
	// OpenInNewTab fuerza abrir la aplicacion en una pestana del navegador en
	// lugar de incrustarla (sitios que no permiten iframes).
	OpenInNewTab bool `json:"openInNewTab"`
	// TenantOnly oculta la aplicacion en el despliegue tradicional de una sola
	// empresa, donde no existe la ruta /<empresa>/ correspondiente.
	TenantOnly bool `json:"tenantOnly,omitempty"`
}

// AppRegistry es el catalogo de aplicaciones que el administrador puede
// editar. Se carga una vez al arrancar y se puede recargar en caliente.
type AppRegistry struct {
	apps []AppEntry
}

// defaultApps es el catalogo minimo exigido: archivos, AIRI, Office
// (Collabora), Element, Grafana y telefonia. Las URLs son relativas al mismo
// origen HTTPS, de modo que las cookies de Keycloak/Nextcloud valen dentro
// del iframe.
func defaultApps() []AppEntry {
	return []AppEntry{
		{ID: "files", Title: "Archivos", URL: "/docs/apps/files/", Icon: "📁"},
		{ID: "office", Title: "Office (Collabora)", URL: "/docs/apps/office/", Icon: "📝"},
		{ID: "photos", Title: "Fotos", URL: "/docs/apps/photos/", Icon: "🖼️"},
		{ID: "activity", Title: "Actividad", URL: "/docs/apps/activity/", Icon: "🕒"},
		{ID: "teams", Title: "Equipos", URL: "/docs/apps/circles/", Icon: "👥",
			Aliases: []string{"/docs/apps/circles/teams"}},
		// Administracion de empresa (nexo_sync): crear sectores y usuarios.
		// La pagina avisa de "acceso restringido" a quien no administra.
		{ID: "sectores", Title: "Sectores y usuarios", URL: "/docs/apps/nexo_sync/", Icon: "🏢"},
		{ID: "forms", Title: "Formularios", URL: "/docs/apps/forms/", Icon: "📋"},
		{ID: "deck", Title: "Tableros", URL: "/docs/apps/deck/", Icon: "🗂️"},
		{ID: "calendar", Title: "Calendario", URL: "/docs/apps/calendar/", Icon: "📅"},
		{ID: "attendance", Title: "Asistencia", URL: "/{tenant}/attendance/", Icon: "⏱️"},
		// Kolibri se aprovisiona por empresa; en el modo tradicional no existe
		// una instancia global, asi que se oculta.
		// Kolibri envia X-Frame-Options: DENY; se abre en una pestana propia en
		// lugar de incrustarlo en el shell.
		{ID: "capacitacion", Title: "Capacitación", URL: "/{tenant}/kolibri/", Icon: "🎓",
			TenantOnly: true, OpenInNewTab: true},
		{ID: "airi", Title: "AIRI", URL: "/airi/?tenant={tenant}", Icon: "🤖",
			Aliases: []string{"/airi"}},
		{ID: "element", Title: "Element", URL: "/{tenant}/element/", Icon: "💬",
			Aliases: []string{"/docs/apps/external/3"}},
		{ID: "grafana", Title: "Grafana", URL: "/grafana/", Icon: "📈",
			Aliases: []string{"/docs/apps/external/4"}},
		{ID: "voip", Title: "Telefonía", URL: "/{tenant}/voip/embed.html", Icon: "☎️",
			Aliases: []string{"/docs/apps/external/1"}},
		{ID: "jitsi", Title: "Videoconferencia", URL: "/{tenant}/jitsi/", Icon: "🎥",
			Aliases: []string{"/docs/apps/external/2"}},
	}
}

// loadApps lee el catalogo del administrador. Si el archivo no existe se
// usa el catalogo por defecto; si existe pero esta vacio se respetan sus
// entradas. Un archivo invalido es un error de arranque (mejor fallar que
// servir un menu vacio por un typo en el JSON).
func loadApps(path string) (*AppRegistry, error) {
	registry := &AppRegistry{apps: defaultApps()}
	if strings.TrimSpace(path) == "" {
		return registry, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return registry, nil
		}
		return nil, err
	}
	var payload struct {
		Apps []AppEntry `json:"apps"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, errors.New("el catalogo de aplicaciones no es JSON valido: " + err.Error())
	}
	apps := make([]AppEntry, 0, len(payload.Apps))
	seen := map[string]bool{}
	for _, app := range payload.Apps {
		app.ID = strings.TrimSpace(app.ID)
		app.Title = strings.TrimSpace(app.Title)
		app.URL = strings.TrimSpace(app.URL)
		if app.ID == "" || app.Title == "" || app.URL == "" {
			return nil, errors.New("cada aplicacion necesita id, title y url")
		}
		if seen[app.ID] {
			return nil, errors.New("id de aplicacion duplicado: " + app.ID)
		}
		if !safeAppURL(app.URL) {
			return nil, errors.New("URL de aplicacion no permitida: " + app.URL)
		}
		for index := range app.Aliases {
			app.Aliases[index] = strings.TrimSpace(app.Aliases[index])
			if !safeAppURL(app.Aliases[index]) {
				return nil, errors.New("alias de aplicacion no permitido: " + app.Aliases[index])
			}
		}
		seen[app.ID] = true
		apps = append(apps, app)
	}
	registry.apps = apps
	return registry, nil
}

// safeAppURL admite rutas del mismo origen ("/docs/apps/files/") y URLs
// externas https. Se rechaza el protocolo relativo ("//evil.example") y el
// http plano (contenido mixto dentro de una pagina HTTPS).
func safeAppURL(value string) bool {
	if strings.ContainsAny(value, "\r\n\t") {
		return false
	}
	if strings.HasPrefix(value, "/") {
		return !strings.HasPrefix(value, "//")
	}
	return strings.HasPrefix(value, "https://") && len(value) > len("https://")
}

// List devuelve el catalogo resuelto para la empresa indicada. "{tenant}" en
// la URL se sustituye por el prefijo de la empresa (o por su cadena vacia en
// el despliegue tradicional).
func (r *AppRegistry) List(tenant string) []AppEntry {
	apps := make([]AppEntry, 0, len(r.apps))
	for _, app := range r.apps {
		if app.TenantOnly && strings.TrimSpace(tenant) == "" {
			continue
		}
		app.URL = resolveTenant(app.URL, tenant)
		apps = append(apps, app)
	}
	return apps
}

// ByID busca una aplicacion del catalogo por su identificador.
func (r *AppRegistry) ByID(id string) (AppEntry, bool) {
	for _, app := range r.apps {
		if app.ID == id {
			return app, true
		}
	}
	return AppEntry{}, false
}

// AllowedPrefixes devuelve los prefijos de URL admitidos para una pestana.
// Una pestana solo puede cargar una ruta que pertenezca a una aplicacion
// registrada: evita que un estado manipulado incruste paginas arbitrarias.
func (r *AppRegistry) AllowedPrefixes(tenant string) []string {
	prefixes := make([]string, 0, len(r.apps)*2)
	for _, app := range r.apps {
		if app.TenantOnly && strings.TrimSpace(tenant) == "" {
			continue
		}
		resolved := resolveTenant(app.URL, tenant)
		prefixes = append(prefixes, resolved)
		// Una app puede llevar query (AIRI: /airi/?tenant=acme). La pestana
		// puede navegar a una subruta que ya no repite la query, asi que se
		// admite tambien el prefijo de solo ruta.
		if strings.HasPrefix(resolved, "/") {
			if parsed, err := url.Parse(resolved); err == nil && parsed.Path != "" && parsed.Path != resolved {
				prefixes = append(prefixes, parsed.Path)
			}
		}
	}
	return prefixes
}

func resolveTenant(value, tenant string) string {
	if !strings.Contains(value, "{tenant}") {
		return value
	}
	tenant = strings.Trim(strings.TrimSpace(tenant), "/")
	if tenant == "" {
		// En el despliegue de una sola empresa se elimina la query de empresa
		// en lugar de dejar "{tenant}" literal en la URL.
		value = strings.ReplaceAll(value, "?tenant={tenant}", "")
		value = strings.ReplaceAll(value, "&tenant={tenant}", "")
		value = strings.ReplaceAll(value, "{tenant}/", "")
		return strings.ReplaceAll(value, "{tenant}", "")
	}
	return strings.ReplaceAll(value, "{tenant}", url.QueryEscape(tenant))
}
