package main

import (
	"embed"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"strings"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

// App es el servicio del shell.
type App struct {
	config         *Config
	registry       *AppRegistry
	tenants        *TenantRegistry
	store          *StateStore
	templates      *template.Template
	voipCodec      *signedCodec
	assistantCodec *signedCodec
	upstream       *http.Client
}

func newApp(config *Config) (*App, error) {
	templates, err := template.ParseFS(templateFS, "templates/*.html")
	if err != nil {
		return nil, err
	}
	registry, err := loadApps(config.AppsFile)
	if err != nil {
		return nil, err
	}
	store, err := newStateStore(config.DataDir + "/workspace-state.json")
	if err != nil {
		return nil, err
	}
	return &App{
		config:         config,
		registry:       registry,
		tenants:        loadTenants(config.TenantsFile),
		store:          store,
		templates:      templates,
		voipCodec:      newSignedCodec(config.VoipSecret),
		assistantCodec: newSignedCodec(config.AssistantSecret),
		upstream:       newInternalHTTPClient(config.UpstreamTimeout),
	}, nil
}

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", a.healthz)
	mux.HandleFunc("GET /{$}", a.shell)
	mux.HandleFunc("GET /static/", a.assetsHandler)
	// Los assets se sirven tambien bajo la ruta publica configurada, para que
	// el shell funcione igual accesos directo (sin proxy) o a traves de Nginx.
	if prefix := strings.TrimSuffix(a.config.BasePath, "/"); prefix != "" {
		mux.HandleFunc("GET "+prefix+"/static/", a.assetsHandler)
	}
	mux.HandleFunc("GET /api/bootstrap", a.bootstrap)
	mux.HandleFunc("GET /api/state", a.readState)
	mux.HandleFunc("PUT /api/state", a.writeState)
	mux.HandleFunc("POST /api/state", a.writeState)
	return a.securityHeaders(mux)
}

// securityHeaders evita que el shell quede cacheado en proxies intermedios y
// marca las respuestas como privadas. La CSP y las Permissions-Policy las
// aplica Nginx (ver nginx/conf.d/default.conf), porque forman parte de la
// politica global del dominio.
func (a *App) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/healthz" {
			w.Header().Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) healthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok\n"))
}

// basePathFor devuelve la ruta publica del shell. Nginx la informa con
// X-Forwarded-Prefix; si no, se usa la configurada en el contenedor.
func (a *App) basePathFor(r *http.Request) string {
	if r != nil {
		if prefix := strings.TrimSpace(r.Header.Get("X-Forwarded-Prefix")); prefix != "" {
			return normalizeBasePath(prefix)
		}
	}
	return a.config.BasePath
}

// publicPathFor traduce una ruta interna del servicio a su ruta publica.
func (a *App) publicPathFor(r *http.Request, upstreamPath string) string {
	base := a.basePathFor(r)
	if base == "/" {
		return upstreamPath
	}
	return base + strings.TrimPrefix(upstreamPath, "/")
}

func (a *App) shell(w http.ResponseWriter, r *http.Request) {
	identity, err := a.resolveIdentity(r)
	if err != nil {
		a.loginRedirect(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	data := map[string]any{
		"BasePath": a.basePathFor(r),
		"User":     identity.DisplayName,
	}
	if err := a.templates.ExecuteTemplate(w, "shell.html", data); err != nil {
		// Las cabeceras ya salieron: no se Filtera el error interno al cliente.
		return
	}
}

// assetsHandler sirve los archivos embebidos (CSS y JS). Se leen del
// embed.FS directamente: no hay listado de directorios ni ruta manipulable.
func (a *App) assetsHandler(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/static/")
	if name == r.URL.Path {
		prefix := strings.TrimSuffix(a.config.BasePath, "/")
		name = strings.TrimPrefix(r.URL.Path, prefix+"/static/")
	}
	if name == "" || strings.Contains(name, "..") {
		http.NotFound(w, r)
		return
	}
	content, err := staticFS.ReadFile("static/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	switch {
	case strings.HasSuffix(name, ".css"):
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	case strings.HasSuffix(name, ".js"):
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	default:
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write(content)
}

type bootstrapResponse struct {
	Identity      *Identity      `json:"identity"`
	Apps          []AppEntry     `json:"apps"`
	State         WorkspaceState `json:"state"`
	BasePath      string         `json:"basePath"`
	LoginURL      string         `json:"loginUrl"`
	MaxTabs       int            `json:"maxTabs"`
	IframeSandbox string         `json:"iframeSandbox,omitempty"`
}

// bootstrap entrega todo lo que el shell necesita en una sola peticion:
// identidad, catalogo de aplicaciones y estado guardado.
func (a *App) bootstrap(w http.ResponseWriter, r *http.Request) {
	identity, err := a.resolveIdentity(r)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{
			"error":    "sin sesion",
			"loginUrl": a.config.LoginURL,
		})
		return
	}
	key := identity.Key(a.config.IdentityScope)
	state, _ := a.store.Get(key)
	if state.Tabs == nil {
		state.Tabs = []Tab{}
	}
	writeJSON(w, http.StatusOK, bootstrapResponse{
		Identity:      identity,
		Apps:          a.registry.List(identity.Tenant),
		State:         state,
		BasePath:      a.basePathFor(r),
		LoginURL:      a.config.LoginURL,
		MaxTabs:       a.config.MaxTabs,
		IframeSandbox: a.config.IframeSandbox,
	})
}

func (a *App) readState(w http.ResponseWriter, r *http.Request) {
	identity, err := a.resolveIdentity(r)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "sin sesion"})
		return
	}
	key := identity.Key(a.config.IdentityScope)
	state, ok := a.store.Get(key)
	if !ok {
		state = WorkspaceState{Tabs: []Tab{}}
	}
	writeJSON(w, http.StatusOK, state)
}

// writeState guarda el estado de la persona. El cuerpo se acota y se valida
// contra el catalogo: nada de lo que envie el navegador se guarda tal cual.
func (a *App) writeState(w http.ResponseWriter, r *http.Request) {
	identity, err := a.resolveIdentity(r)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "sin sesion"})
		return
	}
	if !sameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "origen no permitido"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, a.config.MaxStateBytes)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "estado demasiado grande"})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "estado invalido"})
		return
	}
	state, err := sanitizeState(raw, a.registry, identity.Tenant, a.config.MaxTabs)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	key := identity.Key(a.config.IdentityScope)
	if err := a.store.Save(key, identity, state); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "no se pudo guardar el estado"})
		return
	}
	writeJSON(w, http.StatusOK, state)
}

// sameOrigin comprueba que la peticion de escritura venga del propio shell.
// Las cookies de sesion son SameSite=Lax, asi que un formulario de otro sitio
// no las envia; esta comprobacion cubre ademas los navegadores que si las
// envian en peticiones CORS.
func sameOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Host == "" {
		return false
	}
	return strings.EqualFold(parsed.Host, r.Host)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
