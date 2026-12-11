package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Panel del proveedor: crea el administrador de una empresa y le habilita los
// servicios ya desplegados. También activa o desactiva servicios por empresa
// (pause.go). No toca contenedores ni tenants/registry.json.

const (
	providerPath  = "/voip-sso/proveedor/"
	providerLogin = "/voip-sso/login?next=" + providerPath
	providerRealm = "nexo"
	providerGroup = "nexo-administradores"
)

var shortUserPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,58}$`)

var serviceLabels = map[string]string{
	"chat":             "Chat",
	"telefonia":        "Telefonía",
	"videoconferencia": "Videoconferencia",
	"capacitacion":     "Capacitación",
	"aula":             "Aula",
	"asistente-ia":     "Asistente IA",
}

type serviceOption struct {
	Key     string
	Label   string
	Enabled bool
}

type providerAdmin struct {
	ID       string
	Username string
	Services []serviceOption
}

type providerCompany struct {
	Name    string
	Display string
}

type providerView struct {
	Companies   []providerCompany
	Selected    string
	CompanyName string
	Services    []serviceOption
	Company     []serviceOption
	Admins      []providerAdmin
	CSRF        string
	Path        string
	Message     string
	Error       string
	NewUser     string
	NewPassword string
}

// tenantUsername antepone el prefijo de la empresa: "kent" pasa a "acme.kent".
func tenantUsername(tenant, input string, known map[string]Tenant) (string, error) {
	name := strings.ToLower(strings.TrimSpace(input))
	for _, separator := range []string{".", "_", "-"} {
		name = strings.TrimPrefix(name, tenant+separator)
	}
	for other := range known {
		if other != tenant && hasTenantPrefix(other, name) {
			return "", errors.New("Ese usuario lleva el prefijo de otra empresa.")
		}
	}
	if !shortUserPattern.MatchString(name) {
		return "", errors.New("Usa letras minúsculas, números, punto, guion o guion bajo (por ejemplo, kent).")
	}
	return tenant + "." + name, nil
}

// hasTenantPrefix indica si el usuario cumple el formato <empresa>.nombre.
func hasTenantPrefix(tenant, username string) bool {
	if len(username) < len(tenant)+2 || !strings.HasPrefix(username, tenant) {
		return false
	}
	return strings.ContainsRune("._-", rune(username[len(tenant)]))
}

// tenantServiceKeys son los servicios que la empresa tiene desplegados.
func tenantServiceKeys(tenant Tenant) []string {
	keys := slices.Clone(tenant.Services)
	if tenant.HasAssistantService() {
		keys = append(keys, "asistente-ia")
	}
	return keys
}

func serviceOptions(tenant Tenant, enabled func(string) bool) []serviceOption {
	var options []serviceOption
	for _, key := range tenantServiceKeys(tenant) {
		label := serviceLabels[key]
		if label == "" {
			label = key
		}
		options = append(options, serviceOption{Key: key, Label: label, Enabled: enabled(key)})
	}
	return options
}

// kcRealm agrupa las llamadas de administración sobre un realm.
type kcRealm struct {
	kc    *kcClient
	token string
	path  string
}

func (r kcRealm) call(ctx context.Context, method, resource string, body any) ([]byte, error) {
	return r.kc.request(ctx, method, r.path+resource, r.token, body)
}

func (r kcRealm) userID(ctx context.Context, username string) (string, error) {
	raw, err := r.call(ctx, http.MethodGet, "/users?"+url.Values{"username": {username}, "exact": {"true"}}.Encode(), nil)
	if err != nil {
		return "", err
	}
	var users []kcUser
	if err := json.Unmarshal(raw, &users); err != nil || len(users) == 0 {
		return "", err
	}
	return users[0].ID, nil
}

func (r kcRealm) groups(ctx context.Context, resource string) ([]kcGroup, error) {
	raw, err := r.call(ctx, http.MethodGet, resource, nil)
	if err != nil {
		return nil, err
	}
	var groups []kcGroup
	return groups, json.Unmarshal(raw, &groups)
}

// groupID busca un grupo de primer nivel; con create lo crea si falta.
func (r kcRealm) groupID(ctx context.Context, name string, create bool) (string, error) {
	search := "/groups?" + url.Values{"search": {name}, "exact": {"true"}}.Encode()
	for attempt := 0; attempt < 2; attempt++ {
		groups, err := r.groups(ctx, search)
		if err != nil {
			return "", err
		}
		for _, group := range groups {
			if group.Name == name {
				return group.ID, nil
			}
		}
		if !create || attempt > 0 {
			break
		}
		if _, err := r.call(ctx, http.MethodPost, "/groups", map[string]string{"name": name}); err != nil {
			return "", err
		}
	}
	return "", errors.New("falta el grupo " + name)
}

func (r kcRealm) setMembership(ctx context.Context, userID, groupID string, member bool) error {
	method := http.MethodDelete
	var body any
	if member {
		method, body = http.MethodPut, map[string]any{}
	}
	_, err := r.call(ctx, method, "/users/"+url.PathEscape(userID)+"/groups/"+url.PathEscape(groupID), body)
	return err
}

type newAdmin struct {
	Username, FirstName, LastName, Email string
	Services                             []string
}

// createCompanyAdmin crea la cuenta completa o no deja nada: si falla la
// asignación de algún grupo, la borra.
func createCompanyAdmin(ctx context.Context, realm kcRealm, tenant string, admin newAdmin, password string) error {
	// El grupo de administradores lleva permisos del realm que solo define la
	// plantilla de la empresa: si falta, no se improvisa uno sin ellos.
	adminsID, err := realm.groupID(ctx, tenant+"-administradores", false)
	if err != nil {
		return err
	}
	groupIDs := []string{adminsID}
	names := []string{tenant + "-todos"}
	paused, err := realm.pausedServices(ctx, tenant)
	if err != nil {
		return err
	}
	for _, service := range admin.Services {
		names = append(names, serviceGroupName(tenant, service, paused))
	}
	for _, name := range names {
		id, err := realm.groupID(ctx, name, true)
		if err != nil {
			return err
		}
		groupIDs = append(groupIDs, id)
	}
	if _, err := realm.call(ctx, http.MethodPost, "/users", map[string]any{
		"username": admin.Username, "firstName": admin.FirstName, "lastName": admin.LastName,
		"email": admin.Email, "enabled": true, "emailVerified": true,
		"requiredActions": []string{"CONFIGURE_TOTP"},
		"credentials":     []map[string]any{{"type": "password", "value": password, "temporary": true}},
	}); err != nil {
		return err
	}
	userID, err := realm.userID(ctx, admin.Username)
	if err == nil && userID == "" {
		err = errors.New("la cuenta creada no aparece en Keycloak")
	}
	if err != nil {
		return err
	}
	for _, groupID := range groupIDs {
		if err := realm.setMembership(ctx, userID, groupID, true); err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			if _, deleteErr := realm.call(cleanup, http.MethodDelete, "/users/"+url.PathEscape(userID), nil); deleteErr != nil {
				log.Printf("proveedor: no se pudo retirar la cuenta incompleta %s: %v", admin.Username, deleteErr)
			}
			return err
		}
	}
	return nil
}

func companyAdmins(ctx context.Context, realm kcRealm, tenant string, data Tenant) ([]providerAdmin, error) {
	adminsID, err := realm.groupID(ctx, tenant+"-administradores", false)
	if err != nil {
		return nil, err
	}
	raw, err := realm.call(ctx, http.MethodGet, "/groups/"+url.PathEscape(adminsID)+"/members?max=100", nil)
	if err != nil {
		return nil, err
	}
	var users []kcUser
	if err := json.Unmarshal(raw, &users); err != nil {
		return nil, err
	}
	admins := make([]providerAdmin, 0, len(users))
	for _, user := range users {
		groups, err := realm.groups(ctx, "/users/"+url.PathEscape(user.ID)+"/groups?max=200")
		if err != nil {
			return nil, err
		}
		member := make(map[string]bool, len(groups))
		for _, group := range groups {
			member[group.Name] = true
		}
		admins = append(admins, providerAdmin{ID: user.ID, Username: user.Username,
			Services: serviceOptions(data, func(key string) bool { return member[tenant+"-servicio-"+key] || member[tenant+"-pausado-"+key] })})
	}
	return admins, nil
}

// updateAdminServices deja a un administrador exactamente con los servicios marcados.
func updateAdminServices(ctx context.Context, realm kcRealm, tenant string, data Tenant, userID string, wanted []string) error {
	admins, err := companyAdmins(ctx, realm, tenant, data)
	if err != nil {
		return err
	}
	index := slices.IndexFunc(admins, func(a providerAdmin) bool { return a.ID == userID })
	if index < 0 {
		return errors.New("la cuenta no es administradora de la empresa")
	}
	paused, err := realm.pausedServices(ctx, tenant)
	if err != nil {
		return err
	}
	for _, option := range admins[index].Services {
		want := slices.Contains(wanted, option.Key)
		if want == option.Enabled {
			continue
		}
		groupID, err := realm.groupID(ctx, serviceGroupName(tenant, option.Key, paused), true)
		if err != nil {
			return err
		}
		if err := realm.setMembership(ctx, userID, groupID, want); err != nil {
			return err
		}
	}
	return nil
}

// isProvider confirma en Keycloak, en cada petición, que la sesión es del realm
// principal y pertenece a nexo-administradores.
func (a *App) isProvider(ctx context.Context, token string, identity *Identity) (bool, error) {
	if !identifierPattern.MatchString(identity.Subject) {
		return false, nil
	}
	realm := kcRealm{kc: a.kc, token: token, path: "/admin/realms/" + providerRealm}
	groups, err := realm.groups(ctx, "/users/"+url.PathEscape(identity.Subject)+"/groups?max=200")
	var httpErr *kcHTTPError
	if errors.As(err, &httpErr) && httpErr.Status == http.StatusNotFound {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(groups, func(g kcGroup) bool { return g.Path == "/"+providerGroup }), nil
}

func (a *App) providerAdminPanel(w http.ResponseWriter, r *http.Request) {
	if a.config.KCAdminPass == "" || len(a.config.Tenants) == 0 {
		abort(w, http.StatusNotFound, "Not Found")
		return
	}
	session := a.loadSession(r)
	identity := session.Identity
	if identity == nil || identity.Tenant != nil {
		if r.Method == http.MethodPost {
			abort(w, http.StatusForbidden, "Forbidden")
			return
		}
		http.Redirect(w, r, providerLogin, http.StatusFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	token, err := a.kc.masterToken(ctx)
	if err != nil {
		abort(w, http.StatusServiceUnavailable, "Keycloak no está disponible temporalmente")
		return
	}
	allowed, err := a.isProvider(ctx, token, identity)
	if err != nil {
		abort(w, http.StatusServiceUnavailable, "Keycloak no está disponible temporalmente")
		return
	}
	if !allowed {
		abort(w, http.StatusForbidden, "Se requiere una cuenta administradora del proveedor.")
		return
	}
	if session.CompanyCSRF == "" {
		csrf, err := randomToken(32)
		if err != nil {
			abort(w, http.StatusInternalServerError, "No se pudo preparar el formulario")
			return
		}
		session.CompanyCSRF = csrf
		a.saveSession(w, session)
	}

	view := providerView{CSRF: session.CompanyCSRF, Path: providerPath, Selected: r.URL.Query().Get("empresa")}
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if err := r.ParseForm(); err != nil {
			abort(w, http.StatusBadRequest, "Bad Request")
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.PostFormValue("csrf")), []byte(session.CompanyCSRF)) != 1 {
			abort(w, http.StatusForbidden, "Forbidden")
			return
		}
		view.Selected = r.PostFormValue("empresa")
	}
	for _, name := range a.config.TenantOrder {
		view.Companies = append(view.Companies, providerCompany{Name: name, Display: a.config.Tenants[name].DisplayName})
	}
	if view.Selected == "" && len(a.config.TenantOrder) > 0 {
		view.Selected = a.config.TenantOrder[0]
	}
	data, ok := a.config.Tenants[view.Selected]
	if !ok {
		abort(w, http.StatusNotFound, "Empresa no encontrada")
		return
	}
	tenant := view.Selected
	view.CompanyName = data.DisplayName
	view.Services = serviceOptions(data, func(string) bool { return true })
	realm := kcRealm{kc: a.kc, token: token, path: "/admin/realms/nexo-" + url.PathEscape(tenant)}

	status := http.StatusOK
	if r.Method == http.MethodPost {
		services := r.PostForm["servicio"]
		available := tenantServiceKeys(data)
		for _, service := range services {
			if !slices.Contains(available, service) {
				abort(w, http.StatusBadRequest, "Ese servicio no está desplegado para la empresa.")
				return
			}
		}
		switch r.PostFormValue("action") {
		case "company":
			if err = updateCompanyServices(ctx, realm, tenant, data, services); err == nil {
				view.Message = "Servicios de la empresa actualizados. Cada persona verá el cambio cuando vuelva a iniciar sesión."
				log.Printf("proveedor: %s cambió los servicios de la empresa %s", identity.Username, tenant)
			}
		case "create":
			err = a.providerCreate(ctx, r, realm, tenant, services, &view)
		case "services":
			userID := r.PostFormValue("user_id")
			if !identifierPattern.MatchString(userID) {
				abort(w, http.StatusBadRequest, "Bad Request")
				return
			}
			if err = updateAdminServices(ctx, realm, tenant, data, userID, services); err == nil {
				view.Message = "Servicios actualizados. Se aplican cuando la persona vuelva a iniciar sesión."
				log.Printf("proveedor: %s actualizó servicios en %s", identity.Username, tenant)
			}
		default:
			abort(w, http.StatusBadRequest, "Bad Request")
			return
		}
		if err != nil {
			status = http.StatusBadRequest
			view.Error = providerMessage(err)
			log.Printf("proveedor: operación fallida en %s: %v", tenant, err)
		} else if view.NewUser != "" {
			log.Printf("proveedor: %s creó el administrador %s", identity.Username, view.NewUser)
		}
	}
	admins, err := companyAdmins(ctx, realm, tenant, data)
	if err != nil {
		log.Printf("proveedor: no se pudieron listar los administradores de %s: %v", tenant, err)
		if view.Error == "" {
			view.Error = "No se pudo leer la empresa en Keycloak. Comprueba que su realm esté desplegado."
		}
	}
	view.Admins = admins
	paused, err := realm.pausedServices(ctx, tenant)
	if err != nil {
		log.Printf("proveedor: no se pudo leer los servicios de %s: %v", tenant, err)
	} else {
		view.Company = companyServiceOptions(data, paused)
	}
	a.render(w, "provider_admin.html", status, view)
}

// inputError lleva un mensaje que se puede mostrar tal cual.
type inputError string

func (e inputError) Error() string { return string(e) }

func (a *App) providerCreate(ctx context.Context, r *http.Request, realm kcRealm, tenant string, services []string, view *providerView) error {
	username, err := tenantUsername(tenant, r.PostFormValue("username"), a.config.Tenants)
	if err != nil {
		return inputError(err.Error())
	}
	admin := newAdmin{
		Username:  username,
		FirstName: strings.TrimSpace(r.PostFormValue("firstName")),
		LastName:  strings.TrimSpace(r.PostFormValue("lastName")),
		Email:     strings.TrimSpace(r.PostFormValue("email")),
		Services:  services,
	}
	for _, value := range []string{admin.FirstName, admin.LastName} {
		if value == "" || utf8.RuneCountInString(value) > 128 || !isPrintable(value) {
			return inputError("Completa el nombre y el apellido.")
		}
	}
	if address, err := mail.ParseAddress(admin.Email); err != nil || address.Address != admin.Email || len(admin.Email) > 254 {
		return inputError("Escribe un correo válido.")
	}
	random, err := randomToken(12)
	if err != nil {
		return err
	}
	password := "Nx#7-" + random
	if err := createCompanyAdmin(ctx, realm, tenant, admin, password); err != nil {
		return err
	}
	view.NewUser, view.NewPassword = username, password
	return nil
}

func providerMessage(err error) string {
	var input inputError
	if errors.As(err, &input) {
		return input.Error()
	}
	var httpErr *kcHTTPError
	if errors.As(err, &httpErr) && httpErr.Status == http.StatusConflict {
		return "El usuario o el correo ya existe en esa empresa. No se cambió nada en la cuenta existente."
	}
	return "No se pudo completar la operación en Keycloak. No se creó ninguna cuenta nueva; revisa el registro del gateway."
}
