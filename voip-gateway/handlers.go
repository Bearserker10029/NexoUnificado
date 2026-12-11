package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

//go:embed templates-go/*.html
var templateFiles embed.FS

var (
	statePattern      = regexp.MustCompile(`^[A-Za-z0-9_-]{32}$`)
	usernamePattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	identifierPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	authorizePattern  = regexp.MustCompile(`^/([a-z][a-z0-9-]{1,30})/(jitsi|attendance|training|aula)(?:/|$)`)
	localPathPattern  = regexp.MustCompile(`^/([A-Za-z0-9_-][A-Za-z0-9_?&=./%-]*)?$`)
	tenantNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,30}$`)
)

type App struct {
	config       *Config
	codec        *signedCodec
	oidcClient   *http.Client
	kc           *kcClient
	jwks         *jwksCache
	templates    *template.Template
	provisioning *Provisioning
}

func newApp(config *Config) (*App, error) {
	templates, err := template.ParseFS(templateFiles, "templates-go/*.html")
	if err != nil {
		return nil, err
	}
	client := newInternalHTTPClient(20 * time.Second)
	app := &App{
		config:     config,
		codec:      newSignedCodec(config.SessionSecret),
		oidcClient: client,
		kc:         newKCClient(config.KeycloakURL, config.KCAdminUser, config.KCAdminPass, config.TenantOrder),
		jwks:       newJWKSCache(client),
		templates:  templates,
	}
	app.provisioning = newProvisioning(
		"/data/users.json",
		"/data/pjsip-users.conf",
		config.AMI,
		func(ctx context.Context) error { return reloadAMI(ctx, config.AMI) },
	)
	return app, nil
}

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", a.healthz)
	mux.HandleFunc("GET /login", func(w http.ResponseWriter, r *http.Request) { a.startLogin(w, r, nil) })
	mux.HandleFunc("GET /callback", func(w http.ResponseWriter, r *http.Request) { a.finishCallback(w, r, nil) })
	mux.HandleFunc("GET /entrar", a.entrar)
	mux.HandleFunc("POST /entrar", a.entrar)
	mux.HandleFunc("POST /internal/sync", a.internalSync)
	mux.HandleFunc("GET /authorize", a.authorize)
	mux.HandleFunc("GET /config.json", a.voipConfig)
	mux.HandleFunc("GET /proveedor/{$}", a.providerAdminPanel)
	mux.HandleFunc("POST /proveedor/{$}", a.providerAdminPanel)
	mux.HandleFunc("GET /{tenant}/login", a.tenantLogin)
	mux.HandleFunc("GET /{tenant}/callback", a.tenantCallback)
	mux.HandleFunc("GET /{tenant}/empresa/", a.companyAdmin)
	mux.HandleFunc("POST /{tenant}/empresa/", a.companyAdmin)
	mux.HandleFunc("GET /{tenant}/config.json", a.tenantVoipConfig)
	return a.privateHeaders(mux)
}

func (a *App) privateHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Pragma", "no-cache")
		next.ServeHTTP(w, r)
	})
}

func (a *App) healthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func abort(w http.ResponseWriter, status int, message string) {
	http.Error(w, message, status)
}

func (a *App) render(w http.ResponseWriter, name string, status int, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := a.templates.ExecuteTemplate(w, name, data); err != nil {
		// The headers are already sent; do not leak template internals to the client.
		return
	}
}

func (a *App) tenantLogin(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	a.startLogin(w, r, &tenant)
}

func (a *App) tenantCallback(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	a.finishCallback(w, r, &tenant)
}

func (a *App) startLogin(w http.ResponseWriter, r *http.Request, tenant *string) {
	oidc, err := a.oidcFor(tenant)
	if err != nil {
		writeError(w, http.StatusNotFound, "Empresa no encontrada")
		return
	}
	state, err := randomToken(24)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "No se pudo iniciar el acceso")
		return
	}
	nonce, err := randomToken(24)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "No se pudo iniciar el acceso")
		return
	}
	verifier, err := randomToken(48)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "No se pudo iniciar el acceso")
		return
	}
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	next := r.URL.Query().Get("next")
	adminURL := ""
	if tenant == nil && next != "" && !localPathPattern.MatchString(next) {
		writeError(w, http.StatusBadRequest, "Destino de retorno inválido")
		return
	}
	if tenant != nil {
		adminURL = "/voip-sso/" + *tenant + "/empresa/"
		if next != "" && next != adminURL {
			pattern := regexp.MustCompile(`^/` + regexp.QuoteMeta(*tenant) + `/[A-Za-z0-9_?&=./%-]*$`)
			if !pattern.MatchString(next) {
				writeError(w, http.StatusBadRequest, "Destino de retorno inválido")
				return
			}
		}
	}
	scope := "openid profile email"
	if tenant != nil && next == adminURL {
		scope += " kc-admin-api"
	}
	query := url.Values{
		"client_id":             {oidc.ClientID},
		"response_type":         {"code"},
		"scope":                 {scope},
		"redirect_uri":          {oidc.RedirectURI},
		"state":                 {state},
		"nonce":                 {nonce},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	flow := &OIDCFlow{State: state, Tenant: tenant, Nonce: nonce, Verifier: verifier, Next: next}
	if err := a.saveFlow(w, flow, tenant); err != nil {
		writeError(w, http.StatusInternalServerError, "No se pudo iniciar el acceso")
		return
	}
	http.Redirect(w, r, oidc.AuthorizationURL+"?"+query.Encode(), http.StatusFound)
}

func (a *App) finishCallback(w http.ResponseWriter, r *http.Request, tenant *string) {
	state := r.URL.Query().Get("state")
	if !statePattern.MatchString(state) {
		writeError(w, http.StatusBadRequest, "Estado OIDC inválido")
		return
	}
	flow, err := a.loadFlow(r, state)
	if err != nil {
		a.render(w, "login_retry.html", http.StatusBadRequest, map[string]string{})
		return
	}
	if !sameTenant(flow.Tenant, tenant) || flow.State != state {
		writeError(w, http.StatusBadRequest, "La empresa no coincide con el inicio OIDC")
		return
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		writeError(w, http.StatusBadRequest, "Keycloak no devolvió un código")
		return
	}
	oidc, err := a.oidcFor(tenant)
	if err != nil {
		writeError(w, http.StatusNotFound, "Empresa no encontrada")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	tokens, err := a.exchangeCode(ctx, oidc, code, flow.Verifier)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "Keycloak no está disponible temporalmente")
		return
	}
	claims, err := a.verifyIDToken(ctx, tokens.IDToken, oidc, flow.Nonce)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "Keycloak no pudo verificar la sesión")
		return
	}
	subject, _ := claims["sub"].(string)
	username, _ := claims["preferred_username"].(string)
	if username == "" {
		username = subject
	}
	displayName, _ := claims["name"].(string)
	if displayName == "" {
		displayName = username
	}
	groups := stringList(claims["groups"])
	previous := a.loadSession(r)
	isAdmin := tenant != nil && containsString(groups, *tenant+"-administradores")
	session := &Session{}
	if previous.Identity != nil && isAdmin && sameTenant(previous.Identity.Tenant, tenant) && previous.Identity.Subject == subject {
		session = previous
	}
	session.Identity = &Identity{
		Subject:     subject,
		Username:    username,
		DisplayName: displayName,
		Tenant:      tenant,
		Groups:      groups,
	}
	if tenant != nil && flow.Next == "/voip-sso/"+*tenant+"/empresa/" {
		if !isAdmin {
			abort(w, http.StatusForbidden, "Se requiere una cuenta administradora de la empresa.")
			return
		}
		session.CompanyAccessToken = tokens.AccessToken
		csrf, csrfErr := randomToken(32)
		if csrfErr != nil {
			writeError(w, http.StatusInternalServerError, "No se pudo iniciar la sesión")
			return
		}
		session.CompanyCSRF = csrf
	}
	a.saveSession(w, session)
	a.clearFlow(w, state, tenant)
	target := flow.Next
	if target == "" {
		if tenant != nil {
			target = "/" + *tenant + "/voip/"
		} else {
			target = "/voip/"
		}
	}
	http.Redirect(w, r, target, http.StatusFound)
}

func stringList(value any) []string {
	items, ok := value.([]any)
	if !ok {
		if direct, ok := value.([]string); ok {
			return direct
		}
		return nil
	}
	result := make([]string, 0, len(items))
	for _, item := range items {
		if text, ok := item.(string); ok {
			result = append(result, text)
		}
	}
	return result
}

func (a *App) entrar(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		view := map[string]any{"Identifier": "", "Error": ""}
		if r.URL.Query().Get("salir") != "" {
			w.Header().Set("Clear-Site-Data", `"cookies"`)
		}
		a.render(w, "entrar.html", http.StatusOK, view)
		return
	}
	if err := r.ParseForm(); err != nil {
		writeError(w, http.StatusBadRequest, "Solicitud inválida")
		return
	}
	identifier := strings.ToLower(strings.TrimSpace(r.FormValue("identifier")))
	identifier = truncateRunes(identifier, 254)
	providerID := 0
	var err error
	if identifier != "" && a.config.KCAdminPass != "" {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		providerID, err = a.kc.findLoginProvider(ctx, identifier)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "No se pudo comprobar la cuenta en este momento")
			return
		}
	}
	if providerID == 0 {
		a.render(w, "entrar.html", http.StatusNotFound, map[string]any{
			"Identifier": identifier,
			"Error":      "No encontramos una cuenta con ese usuario o correo.",
		})
		return
	}
	http.Redirect(w, r,
		fmt.Sprintf("/docs/apps/user_oidc/login/%d?%s", providerID,
			url.Values{"login_hint": {identifier}}.Encode()),
		http.StatusSeeOther)
}

type companyView struct {
	Company    string
	Users      []kcUser
	Groups     []groupView
	CSRF       string
	Path       string
	Query      string
	AreaPrefix string
	Flashes    []Flash
}

type groupView struct {
	ID      string
	Display string
}

func (a *App) companyAdmin(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	tenantData, ok := a.config.Tenants[tenant]
	if !ok {
		abort(w, http.StatusNotFound, "Not Found")
		return
	}
	path := "/voip-sso/" + tenant + "/empresa/"
	loginURL := "/voip-sso/" + tenant + "/login?" + url.Values{"next": {path}}.Encode()
	session := a.loadSession(r)
	identity := session.Identity
	if identity == nil || !sameTenant(identity.Tenant, &tenant) || session.CompanyAccessToken == "" {
		if r.Method == http.MethodPost {
			abort(w, http.StatusForbidden, "Forbidden")
			return
		}
		http.Redirect(w, r, loginURL, http.StatusFound)
		return
	}
	if !containsString(identity.Groups, tenant+"-administradores") {
		abort(w, http.StatusForbidden, "Forbidden")
		return
	}
	if session.CompanyCSRF == "" {
		abort(w, http.StatusForbidden, "Forbidden")
		return
	}
	realmPath := "/admin/realms/nexo-" + url.PathEscape(tenant)
	token := session.CompanyAccessToken
	call := func(ctx context.Context, method, resource string, body any) ([]byte, error) {
		return a.kc.request(ctx, method, realmPath+resource, token, body)
	}
	services := make(map[string]bool)
	for _, service := range tenantData.Services {
		services[tenant+"-servicio-"+service] = true
	}
	areaPrefix := tenant + "-area-"
	action := ""
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if err := r.ParseForm(); err != nil {
			abort(w, http.StatusBadRequest, "Bad Request")
			return
		}
		action = r.FormValue("action")
		supplied := r.FormValue("csrf")
		if subtle.ConstantTimeCompare([]byte(supplied), []byte(session.CompanyCSRF)) != 1 {
			abort(w, http.StatusForbidden, "Forbidden")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		switch action {
		case "area":
			label := strings.TrimSpace(r.FormValue("area"))
			if label == "" || utf8.RuneCountInString(label) > 80 || strings.Contains(label, "/") || !isPrintable(label) {
				abort(w, http.StatusBadRequest, "Introduce un nombre de área válido.")
				return
			}
			if _, err := call(ctx, http.MethodPost, "/groups", map[string]string{"name": areaPrefix + label}); err != nil {
				a.companyError(w, r, session, err, action, path, loginURL)
				return
			}
			session.AddFlash("message", "Área creada.")
		case "user":
			fields := map[string]string{}
			for _, name := range []string{"username", "firstName", "lastName", "email"} {
				fields[name] = strings.TrimSpace(r.FormValue(name))
			}
			password := r.FormValue("password")
			complete := true
			for _, value := range fields {
				if value == "" {
					complete = false
				}
			}
			if !complete || utf8.RuneCountInString(password) < 8 || utf8.RuneCountInString(password) > 128 {
				abort(w, http.StatusBadRequest, "Completa todos los datos y usa una contraseña temporal de 8 a 128 caracteres.")
				return
			}
			if !hasTenantPrefix(tenant, strings.ToLower(fields["username"])) {
				session.AddFlash("error", "El usuario debe empezar por «"+tenant+".», por ejemplo "+tenant+".nombre.")
				a.saveSession(w, session)
				http.Redirect(w, r, path, http.StatusSeeOther)
				return
			}
			payload := map[string]any{
				"username":    fields["username"],
				"firstName":   fields["firstName"],
				"lastName":    fields["lastName"],
				"email":       fields["email"],
				"enabled":     true,
				"credentials": []map[string]any{{"type": "password", "value": password, "temporary": true}},
			}
			if _, err := call(ctx, http.MethodPost, "/users", payload); err != nil {
				a.companyError(w, r, session, err, action, path, loginURL)
				return
			}
			session.AddFlash("message", "Usuario creado. Ya puedes asignarle grupos.")
		case "assign":
			userID := r.FormValue("user_id")
			groupID := r.FormValue("group_id")
			if !identifierPattern.MatchString(userID) || !identifierPattern.MatchString(groupID) {
				abort(w, http.StatusBadRequest, "Bad Request")
				return
			}
			raw, err := call(ctx, http.MethodGet, "/groups/"+url.PathEscape(groupID), nil)
			if err != nil {
				a.companyError(w, r, session, err, action, path, loginURL)
				return
			}
			var group kcGroup
			if err := json.Unmarshal(raw, &group); err != nil {
				abort(w, http.StatusBadGateway, "Keycloak no pudo completar la operación.")
				return
			}
			if group.Path != "/"+group.Name || !(strings.HasPrefix(group.Name, areaPrefix) || services[group.Name]) {
				abort(w, http.StatusForbidden, "Solo se pueden asignar áreas y servicios de esta empresa.")
				return
			}
			if service, ok := strings.CutPrefix(group.Name, tenant+"-servicio-"); ok {
				realm := kcRealm{kc: a.kc, token: token, path: realmPath}
				paused, err := realm.pausedServices(ctx, tenant)
				if err != nil {
					a.companyError(w, r, session, err, action, path, loginURL)
					return
				}
				if paused[service] {
					abort(w, http.StatusForbidden, "El proveedor tiene desactivado ese servicio para la empresa.")
					return
				}
			}
			if _, err := call(ctx, http.MethodPut, "/users/"+url.PathEscape(userID)+"/groups/"+url.PathEscape(groupID), map[string]any{}); err != nil {
				a.companyError(w, r, session, err, action, path, loginURL)
				return
			}
			session.AddFlash("message", "Grupo asignado.")
		default:
			abort(w, http.StatusBadRequest, "Bad Request")
			return
		}
		a.saveSession(w, session)
		http.Redirect(w, r, path, http.StatusSeeOther)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	query := truncateRunes(strings.TrimSpace(r.URL.Query().Get("buscar")), 128)
	rawUsers, err := call(ctx, http.MethodGet, "/users?"+url.Values{"search": {query}, "max": {"50"}}.Encode(), nil)
	if err != nil {
		a.companyError(w, r, session, err, "", path, loginURL)
		return
	}
	var users []kcUser
	if err := json.Unmarshal(rawUsers, &users); err != nil {
		abort(w, http.StatusBadGateway, "Keycloak no pudo completar la operación.")
		return
	}
	var groups []groupView
	offset := 0
	for {
		rawGroups, err := call(ctx, http.MethodGet,
			"/groups?"+url.Values{"first": {strconv.Itoa(offset)}, "max": {"100"}}.Encode(), nil)
		if err != nil {
			a.companyError(w, r, session, err, "", path, loginURL)
			return
		}
		var batch []kcGroup
		if err := json.Unmarshal(rawGroups, &batch); err != nil {
			abort(w, http.StatusBadGateway, "Keycloak no pudo completar la operación.")
			return
		}
		for _, group := range batch {
			if strings.HasPrefix(group.Name, areaPrefix) || services[group.Name] {
				display := group.Name
				if strings.HasPrefix(display, areaPrefix) {
					display = strings.TrimPrefix(display, areaPrefix)
				}
				groups = append(groups, groupView{ID: group.ID, Display: display})
			}
		}
		if len(batch) < 100 {
			break
		}
		offset += len(batch)
	}
	flashes := session.TakeFlashes()
	if len(flashes) > 0 {
		a.saveSession(w, session)
	}
	a.render(w, "company_admin.html", http.StatusOK, companyView{
		Company:    tenantData.DisplayName,
		Users:      users,
		Groups:     groups,
		CSRF:       session.CompanyCSRF,
		Path:       path,
		Query:      query,
		AreaPrefix: areaPrefix,
		Flashes:    flashes,
	})
}

func (a *App) companyError(w http.ResponseWriter, r *http.Request, session *Session, err error, action, path, loginURL string) {
	var httpErr *kcHTTPError
	if errors.As(err, &httpErr) {
		switch {
		case httpErr.Status == http.StatusUnauthorized:
			session.CompanyAccessToken = ""
			a.saveSession(w, session)
			a.render(w, "login_retry.html", http.StatusUnauthorized, map[string]string{"RetryURL": loginURL})
			return
		case httpErr.Status == http.StatusConflict && action != "":
			messages := map[string]string{
				"area":   "Ya existe un área con ese nombre. Puedes seleccionarla en Asignar un grupo.",
				"user":   "El nombre de usuario o el correo ya está en uso. Busca la cuenta existente o utiliza otros datos.",
				"assign": "No se pudo completar la asignación. Revisa el usuario y el grupo e inténtalo de nuevo.",
			}
			session.AddFlash("error", messages[action])
			a.saveSession(w, session)
			http.Redirect(w, r, path, http.StatusSeeOther)
			return
		case httpErr.Status == http.StatusBadRequest || httpErr.Status == http.StatusForbidden ||
			httpErr.Status == http.StatusNotFound || httpErr.Status == http.StatusConflict:
			abort(w, httpErr.Status, "Keycloak rechazó la operación. Comprueba los datos y tu sesión de empresa.")
			return
		}
	}
	abort(w, http.StatusBadGateway, "No se pudo conectar con Keycloak.")
}

func isPrintable(value string) bool {
	for _, runeValue := range value {
		if !unicode.IsPrint(runeValue) {
			return false
		}
	}
	return true
}

func truncateRunes(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit])
}

func (a *App) internalSync(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Forwarded-Proto") != "" || a.config.SyncSecret == "" || a.config.KCAdminPass == "" {
		abort(w, http.StatusNotFound, "Not Found")
		return
	}
	supplied := r.Header.Get("X-Nexo-Sync-Secret")
	if subtle.ConstantTimeCompare([]byte(supplied), []byte(a.config.SyncSecret)) != 1 {
		abort(w, http.StatusForbidden, "Forbidden")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var data map[string]any
	if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
		data = map[string]any{}
	}
	tenant := valueString(data, "tenant")
	action := valueString(data, "action")
	tenantData, ok := a.config.Tenants[tenant]
	if !ok {
		writeError(w, http.StatusNotFound, "Empresa desconocida")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	token, err := a.kc.masterToken(ctx)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "Keycloak no está disponible temporalmente")
		return
	}
	realmPath := "/admin/realms/nexo-" + url.PathEscape(tenant)
	call := func(method, resource string, body any) ([]byte, error) {
		return a.kc.request(ctx, method, realmPath+resource, token, body)
	}
	findUser := func(username string) (map[string]any, error) {
		raw, err := call(http.MethodGet, "/users?"+url.Values{"username": {username}, "exact": {"true"}}.Encode(), nil)
		if err != nil {
			return nil, err
		}
		var users []map[string]any
		if err := json.Unmarshal(raw, &users); err != nil {
			return nil, err
		}
		if len(users) == 0 {
			return nil, nil
		}
		return users[0], nil
	}
	findGroup := func(name string) (*kcGroup, error) {
		raw, err := call(http.MethodGet, "/groups?"+url.Values{"search": {name}, "exact": {"true"}}.Encode(), nil)
		if err != nil {
			return nil, err
		}
		var groups []kcGroup
		if err := json.Unmarshal(raw, &groups); err != nil {
			return nil, err
		}
		for _, group := range groups {
			if group.Name == name {
				copy := group
				return &copy, nil
			}
		}
		return nil, nil
	}
	// pausedService indica si el grupo es de un servicio que el proveedor desactivó.
	pausedService := func(name string) (string, bool, error) {
		service, ok := strings.CutPrefix(name, tenant+"-servicio-")
		if !ok || !slices.Contains(pausableServices, service) {
			return "", false, nil
		}
		raw, err := call(http.MethodGet, "/groups?"+url.Values{"search": {tenant + "-pausado-" + service}}.Encode(), nil)
		if err != nil {
			return "", false, err
		}
		var groups []kcGroup
		if err := json.Unmarshal(raw, &groups); err != nil {
			return "", false, err
		}
		reserve := tenant + "-pausado-" + service
		return reserve, slices.ContainsFunc(groups, func(g kcGroup) bool { return g.Name == reserve }), nil
	}
	ensureGroup := func(name string) (*kcGroup, error) {
		if !syncGroupAllowed(tenantData, tenant, name) {
			return nil, &permissionError{Message: "Grupo no permitido para esta empresa"}
		}
		reserve, paused, err := pausedService(name)
		if err != nil {
			return nil, err
		}
		if paused {
			name = reserve
		}
		group, err := findGroup(name)
		if err != nil {
			return nil, err
		}
		if group == nil {
			if _, err := call(http.MethodPost, "/groups", map[string]string{"name": name}); err != nil {
				return nil, err
			}
			group, err = findGroup(name)
			if err != nil {
				return nil, err
			}
		}
		return group, nil
	}

	username := strings.ToLower(valueString(data, "username"))
	if action != "ensure_group" && !usernamePattern.MatchString(username) {
		writeError(w, http.StatusBadRequest, "Nombre de usuario no válido")
		return
	}
	switch action {
	case "ensure_group":
		groupName := valueString(data, "group")
		if _, err := ensureGroup(groupName); err != nil {
			if _, ok := err.(*permissionError); ok {
				abort(w, http.StatusForbidden, "Grupo no permitido para esta empresa")
				return
			}
			writeError(w, http.StatusServiceUnavailable, "Keycloak no está disponible temporalmente")
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	case "ensure_user":
		if !hasTenantPrefix(tenant, username) {
			writeError(w, http.StatusBadRequest,
				fmt.Sprintf("El usuario debe empezar por el prefijo de la empresa (%s)", tenant))
			return
		}
		user, err := findUser(username)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "Keycloak no está disponible temporalmente")
			return
		}
		created := user == nil
		if created {
			display := strings.TrimSpace(valueString(data, "display_name"))
			if display == "" {
				display = username
			}
			first, last := splitDisplayName(display)
			if first == "" {
				first = username
			}
			password := valueString(data, "password")
			if password == "" {
				password, err = randomToken(24)
				if err != nil {
					writeError(w, http.StatusInternalServerError, "No se pudo crear el usuario")
					return
				}
			}
			payload := map[string]any{
				"username":        username,
				"enabled":         true,
				"emailVerified":   true,
				"firstName":       first,
				"lastName":        last,
				"email":           valueString(data, "email"),
				"credentials": []map[string]any{{
					"type": "password", "temporary": true, "value": password,
				}},
			}
			if payload["email"] == "" {
				payload["email"] = username + "@" + tenant + ".nexo.local"
			}
			if _, err := call(http.MethodPost, "/users", payload); err != nil {
				writeError(w, http.StatusServiceUnavailable, "Keycloak no está disponible temporalmente")
				return
			}
			user, err = findUser(username)
			if err != nil || user == nil {
				writeError(w, http.StatusServiceUnavailable, "Keycloak no está disponible temporalmente")
				return
			}
			userID := valueString(user, "id")
			groupsToAdd := []string{tenant + "-todos"}
			for _, service := range tenantData.Services {
				groupsToAdd = append(groupsToAdd, tenant+"-servicio-"+service)
			}
			for _, groupName := range groupsToAdd {
				group, err := ensureGroup(groupName)
				if err != nil || group == nil {
					writeError(w, http.StatusServiceUnavailable, "Keycloak no está disponible temporalmente")
					return
				}
				if _, err := call(http.MethodPut,
					"/users/"+url.PathEscape(userID)+"/groups/"+url.PathEscape(group.ID),
					map[string]any{}); err != nil {
					writeError(w, http.StatusServiceUnavailable, "Keycloak no está disponible temporalmente")
					return
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "created": created})
		return
	}

	user, err := findUser(username)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "Keycloak no está disponible temporalmente")
		return
	}
	if user == nil {
		writeError(w, http.StatusNotFound, "Usuario inexistente en Keycloak")
		return
	}
	userID := valueString(user, "id")
	switch action {
	case "set_membership":
		// Con el servicio desactivado, Nextcloud retira el grupo al iniciar
		// sesión: no debe borrar la reserva de quién lo tenía.
		if !truthy(data["member"]) {
			_, paused, err := pausedService(valueString(data, "group"))
			if err != nil {
				writeError(w, http.StatusServiceUnavailable, "Keycloak no está disponible temporalmente")
				return
			}
			if paused {
				writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
				return
			}
		}
		group, err := ensureGroup(valueString(data, "group"))
		if err != nil {
			if _, ok := err.(*permissionError); ok {
				abort(w, http.StatusForbidden, "Grupo no permitido para esta empresa")
				return
			}
			writeError(w, http.StatusServiceUnavailable, "Keycloak no está disponible temporalmente")
			return
		}
		if group == nil {
			writeError(w, http.StatusServiceUnavailable, "Keycloak no está disponible temporalmente")
			return
		}
		method := http.MethodDelete
		var body any
		if truthy(data["member"]) {
			method = http.MethodPut
			body = map[string]any{}
		}
		if _, err := call(method,
			"/users/"+url.PathEscape(userID)+"/groups/"+url.PathEscape(group.ID), body); err != nil {
			writeError(w, http.StatusServiceUnavailable, "Keycloak no está disponible temporalmente")
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	case "update_user":
		display := strings.TrimSpace(valueString(data, "display_name"))
		update := map[string]any{}
		if display != "" && display != username {
			first, last := splitDisplayName(display)
			update["firstName"] = first
			update["lastName"] = last
		}
		if email := valueString(data, "email"); email != "" {
			update["email"] = email
		}
		if len(update) > 0 {
			for key, value := range update {
				user[key] = value
			}
			if _, err := call(http.MethodPut, "/users/"+url.PathEscape(userID), user); err != nil {
				writeError(w, http.StatusServiceUnavailable, "Keycloak no está disponible temporalmente")
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	case "set_password":
		if _, err := call(http.MethodPut, "/users/"+url.PathEscape(userID)+"/reset-password", map[string]any{
			"type": "password", "temporary": true, "value": valueString(data, "password"),
		}); err != nil {
			writeError(w, http.StatusServiceUnavailable, "Keycloak no está disponible temporalmente")
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	case "delete_user":
		if _, err := call(http.MethodDelete, "/users/"+url.PathEscape(userID), nil); err != nil {
			writeError(w, http.StatusServiceUnavailable, "Keycloak no está disponible temporalmente")
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	writeError(w, http.StatusBadRequest, "Acción desconocida")
}

func valueString(data map[string]any, key string) string {
	value, _ := data[key].(string)
	return value
}

func truthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case float64:
		return typed != 0
	}
	return true
}

func splitDisplayName(display string) (string, string) {
	first, rest, _ := strings.Cut(display, " ")
	last := strings.TrimSpace(rest)
	// "-" era el apellido de relleno antiguo; Nextcloud lo devolvía en el nombre.
	if last == "-" {
		last = ""
	}
	return first, last
}

func syncGroupAllowed(tenantData Tenant, tenant, name string) bool {
	services := make(map[string]bool)
	for _, service := range tenantData.Services {
		services[tenant+"-servicio-"+service] = true
	}
	if tenantData.HasAssistantService() {
		services[tenant+"-servicio-asistente-ia"] = true
	}
	for _, role := range tenantData.EducationRoles() {
		services[tenant+"-"+role] = true
	}
	isArea := strings.HasPrefix(name, tenant+"-area-") && utf8.RuneCountInString(name) <= 100
	return isArea || services[name] || name == tenant+"-administradores" || name == tenant+"-todos"
}

func (a *App) authorize(w http.ResponseWriter, r *http.Request) {
	original := r.Header.Get("X-Original-URI")
	match := authorizePattern.FindStringSubmatch(original)
	if match == nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	tenant := match[1]
	service := match[2]
	session := a.loadSession(r)
	identity := session.Identity
	if identity == nil || !sameTenant(identity.Tenant, &tenant) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	tenantData, ok := a.config.Tenants[tenant]
	if !ok {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	switch service {
	case "jitsi":
		if !containsString(tenantData.Services, "videoconferencia") ||
			!containsString(identity.Groups, tenant+"-servicio-videoconferencia") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
	case "training":
		if !containsString(tenantData.Services, "capacitacion") ||
			!(containsString(identity.Groups, tenant+"-servicio-capacitacion") ||
				containsString(identity.Groups, tenant+"-todos") ||
				containsString(identity.Groups, tenant+"-administradores")) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
	case "aula":
		// Solo las instituciones educativas tienen aula, y entra quien tenga
		// un rol académico. El servicio Go vuelve a validar el rol de cada
		// llamada (docente, alumno o apoderado) y el consentimiento de menores.
		allowed := containsString(identity.Groups, tenant+"-administradores") ||
			containsString(identity.Groups, tenant+"-servicio-aula")
		for _, role := range tenantData.EducationRoles() {
			allowed = allowed || containsString(identity.Groups, tenant+"-"+role)
		}
		if !tenantData.IsEducation() || !containsString(tenantData.Services, "aula") || !allowed {
			w.WriteHeader(http.StatusForbidden)
			return
		}
	case "attendance":
		// Cualquier persona de la empresa puede marcar su asistencia. El
		// servicio Go vuelve a validar la sesion y limita los reportes a
		// administradores y Recursos Humanos.
	}
	w.WriteHeader(http.StatusNoContent)
}

type socketConfig struct {
	URI          string `json:"uri"`
	ViaTransport string `json:"via_transport"`
}

type pcConfig struct {
	RTCPMuxPolicy string `json:"rtcpMuxPolicy"`
	ICEServers    []any  `json:"iceServers"`
}

type callstatsConfig struct {
	Enabled   bool `json:"enabled"`
	AppID     any  `json:"AppID"`
	AppSecret any  `json:"AppSecret"`
}

type voipConfig struct {
	Socket            socketConfig    `json:"socket"`
	RegistrarServer   string          `json:"registrar_server"`
	Realm             string          `json:"realm"`
	Register          bool            `json:"register"`
	RegisterExpires   int             `json:"register_expires"`
	SessionTimers     bool            `json:"session_timers"`
	ContactURI        any             `json:"contact_uri"`
	InstanceID        any             `json:"instance_id"`
	UsePreloadedRoute bool            `json:"use_preloaded_route"`
	PCConfig          pcConfig        `json:"pcConfig"`
	Callstats         callstatsConfig `json:"callstats"`
	URI               string          `json:"uri"`
	AuthorizationUser string          `json:"authorization_user"`
	Password          string          `json:"password"`
	DisplayName       string          `json:"display_name"`
	Extension         string          `json:"extension"`
	Tenant            *string         `json:"tenant"`
}

func (a *App) voipConfig(w http.ResponseWriter, r *http.Request) {
	session := a.loadSession(r)
	identity := session.Identity
	if identity == nil || identity.Tenant != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"login_url": "/voip-sso/login"})
		return
	}
	a.serveConfig(w, r, identity)
}

func (a *App) tenantVoipConfig(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	if _, ok := a.config.Tenants[tenant]; !ok {
		writeError(w, http.StatusNotFound, "Empresa no encontrada")
		return
	}
	session := a.loadSession(r)
	identity := session.Identity
	if identity == nil || !sameTenant(identity.Tenant, &tenant) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{
			"login_url": "/voip-sso/" + tenant + "/login?next=/" + tenant + "/voip/",
		})
		return
	}
	a.serveConfig(w, r, identity)
}

func (a *App) serveConfig(w http.ResponseWriter, r *http.Request, identity *Identity) {
	tenant := identity.Tenant
	services := map[string]bool{}
	rangePrefix := 0
	if tenant != nil {
		tenantData := a.config.Tenants[*tenant]
		for _, service := range tenantData.Services {
			services[service] = true
		}
		rangePrefix = tenantData.RangePrefix
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	entry, err := a.provisioning.provision(ctx, provisionRequest{
		Subject:     identity.Subject,
		Username:    identity.Username,
		DisplayName: identity.DisplayName,
		Tenant:      tenant,
		Groups:      identity.Groups,
		RangePrefix: rangePrefix,
	}, services)
	if err != nil {
		var permission *permissionError
		if errors.As(err, &permission) {
			writeError(w, http.StatusForbidden, permission.Message)
			return
		}
		writeError(w, http.StatusBadGateway, "No se pudo aprovisionar la extensión SIP")
		return
	}
	domain := "nexo.local"
	if tenant != nil {
		domain = *tenant + ".nexo.local"
	}
	extension := entryString(entry, "extension")
	writeJSON(w, http.StatusOK, voipConfig{
		Socket: socketConfig{
			URI:          "wss://" + r.Host + "/asterisk/ws",
			ViaTransport: "wss",
		},
		RegistrarServer:   "sip:" + domain,
		Realm:             domain,
		Register:          true,
		RegisterExpires:   600,
		SessionTimers:     false,
		ContactURI:        nil,
		InstanceID:        nil,
		UsePreloadedRoute: false,
		PCConfig:          pcConfig{RTCPMuxPolicy: "require", ICEServers: []any{}},
		Callstats:         callstatsConfig{Enabled: false, AppID: nil, AppSecret: nil},
		URI:               "sip:" + extension + "@" + domain,
		AuthorizationUser: extension,
		Password:          entryString(entry, "sip_password"),
		DisplayName:       entryString(entry, "display_name"),
		Extension:         extension,
		Tenant:            tenant,
	})
}

func (a *App) healthcheck() error {
	client := &http.Client{Timeout: 3 * time.Second}
	response, err := client.Get("http://127.0.0.1:" + a.config.Port + "/healthz")
	if err != nil {
		return err
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1024))
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("healthz respondió HTTP %d", response.StatusCode)
	}
	return nil
}
