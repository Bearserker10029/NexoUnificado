package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// hmacSHA256 firma un payload con el mismo esquema que usan el gateway de
// telefonia y el asistente para sus cookies de sesion.
func hmacSHA256(secret, payload string) []byte {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(payload))
	return mac.Sum(nil)
}

// testApp arma un App con un catalogo por defecto y un archivo de estado
// temporal. La sesion se simula con la cookie firmada nexo_voip.
func testApp(t *testing.T) (*App, string) {
	t.Helper()
	directory := t.TempDir()
	config := &Config{
		Port:            "8080",
		BasePath:        "/workspace/",
		NexoURL:         "https://nexo.local:8443",
		LoginURL:        "/voip-sso/entrar",
		DataDir:         directory,
		AppsFile:        filepath.Join(directory, "apps.json"),
		VoipSecret:      "secreto-de-prueba",
		AssistantSecret: "",
		NextcloudURL:    "",
		IdentityScope:   "global",
		MaxTabs:         24,
		MaxStateBytes:   64 << 10,
		UpstreamTimeout: 2 * time.Second,
	}
	app, err := newApp(config)
	if err != nil {
		t.Fatalf("newApp: %v", err)
	}
	return app, config.VoipSecret
}

// sessionCookie firma una sesion nexo_voip igual que el gateway de telefonia.
func sessionCookie(t *testing.T, secret, username string) *http.Cookie {
	t.Helper()
	session := map[string]any{
		"identity": map[string]any{
			"subject":      "sub-" + username,
			"username":     username,
			"display_name": username,
			"groups":       []string{},
		},
		"exp": time.Now().Add(time.Hour).Unix(),
	}
	payload, err := json.Marshal(session)
	if err != nil {
		t.Fatalf("json: %v", err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmacSHA256(secret, encoded)
	return &http.Cookie{
		Name:  "nexo_voip",
		Value: encoded + "." + base64.RawURLEncoding.EncodeToString(mac),
		Path:  "/",
	}
}

func withSession(request *http.Request, cookie *http.Cookie) {
	request.AddCookie(cookie)
}

func doRequest(app *App, request *http.Request) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	app.routes().ServeHTTP(recorder, request)
	return recorder
}

func TestHealthzRespondeOK(t *testing.T) {
	app, _ := testApp(t)
	request := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recorder := doRequest(app, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("healthz devolvio %d, se esperaba 200", recorder.Code)
	}
}

func TestIdentityFromNextcloudForwardsInstanceSessionCookie(t *testing.T) {
	const sessionCookieName = "ocab12cd34ef"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("OCS-APIRequest") != "true" {
			http.Error(w, "missing OCS header", http.StatusBadRequest)
			return
		}
		if _, err := r.Cookie(sessionCookieName); err != nil {
			http.Error(w, "missing Nextcloud session cookie", http.StatusUnauthorized)
			return
		}
		if _, err := r.Cookie("nexo_voip"); err == nil {
			http.Error(w, "forwarded unrelated cookie", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ocs":{"data":{"id":"acme.kent-admin","displayname":"Kent Admin"}}}`))
	}))
	defer upstream.Close()

	app, _ := testApp(t)
	app.config.NextcloudURL = upstream.URL
	app.upstream = upstream.Client()
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "session-value"})
	request.AddCookie(&http.Cookie{Name: "nexo_voip", Value: "unrelated-value"})

	identity := app.identityFromNextcloud(request)
	if identity == nil || identity.Username != "acme.kent-admin" {
		t.Fatalf("no se resolvio la sesion Nextcloud con la cookie %q: %+v", sessionCookieName, identity)
	}
}

func TestShellRedirigeAlLoginSinSesion(t *testing.T) {
	app, _ := testApp(t)
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	recorder := doRequest(app, request)
	if recorder.Code != http.StatusFound {
		t.Fatalf("la pagina sin sesion devolvio %d, se esperaba 302", recorder.Code)
	}
	location := recorder.Header().Get("Location")
	if !strings.HasPrefix(location, "/voip-sso/entrar") {
		t.Fatalf("redireccion inesperada: %s", location)
	}
	if !strings.Contains(location, "next=%2Fworkspace%2F") {
		t.Fatalf("la redireccion no conserva el destino: %s", location)
	}
}

func TestShellRenderizaConSesion(t *testing.T) {
	app, secret := testApp(t)
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	withSession(request, sessionCookie(t, secret, "ana"))
	recorder := doRequest(app, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("la pagina con sesion devolvio %d", recorder.Code)
	}
	body := recorder.Body.String()
	if !strings.Contains(body, "/workspace/static/app.js") {
		t.Fatal("la plantilla no referencia los assets con la ruta publica")
	}
	if !strings.Contains(body, "/workspace/static/workspace-state.js") {
		t.Fatal("la plantilla no carga el modulo de estado")
	}
	if strings.Contains(body, "javascript:") {
		t.Fatal("la plantilla contiene un esquema ejecutable")
	}
}

func TestBootstrapDevuelveCatalogoYEstado(t *testing.T) {
	app, secret := testApp(t)
	request := httptest.NewRequest(http.MethodGet, "/api/bootstrap", nil)
	withSession(request, sessionCookie(t, secret, "ana"))
	recorder := doRequest(app, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("bootstrap devolvio %d", recorder.Code)
	}
	var payload struct {
		Identity struct {
			Username string `json:"username"`
		} `json:"identity"`
		Apps []struct {
			ID  string `json:"id"`
			URL string `json:"url"`
		} `json:"apps"`
		State struct {
			Tabs []Tab `json:"tabs"`
		} `json:"state"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("respuesta invalida: %v", err)
	}
	if payload.Identity.Username != "ana" {
		t.Fatalf("identidad inesperada: %q", payload.Identity.Username)
	}
	found := map[string]string{}
	for _, entry := range payload.Apps {
		found[entry.ID] = entry.URL
	}
	for _, expected := range []string{
		"files", "office", "photos", "activity", "teams", "sectores",
		"forms", "deck", "calendar", "attendance", "airi", "element",
		"grafana", "voip",
	} {
		if _, ok := found[expected]; !ok {
			t.Fatalf("falta la aplicacion %q en el catalogo", expected)
		}
	}
	if found["attendance"] != "/attendance/" {
		t.Fatalf("sin empresa Asistencia deberia usar /attendance/, no %q", found["attendance"])
	}
	if _, ok := found["capacitacion"]; ok {
		t.Fatal("sin empresa no debe aparecer Capacitacion (Kolibri es por empresa)")
	}
	if found["airi"] != "/airi/" {
		t.Fatalf("AIRI deberia apuntar a /airi/, no a %q", found["airi"])
	}
}

func TestCatalogoIncluyeAppsDeNextcloudYAlias(t *testing.T) {
	apps := defaultApps()
	byID := map[string]AppEntry{}
	for _, app := range apps {
		byID[app.ID] = app
	}
	for _, id := range []string{
		"files", "office", "photos", "activity", "teams", "sectores",
		"forms", "deck", "calendar", "attendance", "capacitacion",
		"airi", "element", "grafana", "voip", "jitsi",
	} {
		if _, ok := byID[id]; !ok {
			t.Fatalf("falta la aplicacion %q en el catalogo", id)
		}
	}
	if byID["attendance"].URL != "/{tenant}/attendance/" {
		t.Fatalf("la URL de asistencia es inesperada: %q", byID["attendance"].URL)
	}
	if !byID["capacitacion"].TenantOnly {
		t.Fatal("capacitacion deberia marcarse como exclusiva de empresas")
	}
	if got := byID["voip"].Aliases; len(got) != 1 || got[0] != "/docs/apps/external/1" {
		t.Fatalf("el alias de telefonia es inesperado: %v", got)
	}
	if byID["teams"].URL != "/docs/apps/circles/" {
		t.Fatalf("la URL de equipos es inesperada: %q", byID["teams"].URL)
	}
	if byID["sectores"].URL != "/docs/apps/nexo_sync/" {
		t.Fatalf("la URL de sectores es inesperada: %q", byID["sectores"].URL)
	}
}

func TestCatalogoResuelveRutasPorEmpresa(t *testing.T) {
	registry := &AppRegistry{apps: defaultApps()}

	root := map[string]string{}
	for _, app := range registry.List("") {
		root[app.ID] = app.URL
	}
	if root["element"] != "/element/" {
		t.Fatalf("sin empresa Element deberia usar /element/, no %q", root["element"])
	}
	if root["voip"] != "/voip/embed.html" {
		t.Fatalf("sin empresa telefonia deberia usar /voip/embed.html, no %q", root["voip"])
	}
	if root["jitsi"] != "/jitsi/" {
		t.Fatalf("sin empresa videoconferencia deberia usar /jitsi/, no %q", root["jitsi"])
	}
	if root["airi"] != "/airi/" {
		t.Fatalf("sin empresa AIRI deberia usar /airi/, no %q", root["airi"])
	}

	acme := map[string]string{}
	for _, app := range registry.List("acme") {
		acme[app.ID] = app.URL
	}
	if acme["element"] != "/acme/element/" {
		t.Fatalf("la empresa acme deberia usar /acme/element/, no %q", acme["element"])
	}
	if acme["voip"] != "/acme/voip/embed.html" {
		t.Fatalf("la empresa acme deberia usar /acme/voip/embed.html, no %q", acme["voip"])
	}
	if acme["jitsi"] != "/acme/jitsi/" {
		t.Fatalf("la empresa acme deberia usar /acme/jitsi/, no %q", acme["jitsi"])
	}
	if acme["airi"] != "/airi/?tenant=acme" {
		t.Fatalf("AIRI de acme deberia usar el realm de la empresa, no %q", acme["airi"])
	}
	if acme["attendance"] != "/acme/attendance/" {
		t.Fatalf("la asistencia de acme deberia usar /acme/attendance/, no %q", acme["attendance"])
	}
	if acme["capacitacion"] != "/acme/kolibri/" {
		t.Fatalf("la capacitacion de acme deberia usar /acme/kolibri/, no %q", acme["capacitacion"])
	}

	prefixes := registry.AllowedPrefixes("acme")
	foundElement := false
	foundAiri := false
	for _, prefix := range prefixes {
		if prefix == "/acme/element/" {
			foundElement = true
		}
		// La pestana puede navegar a una subruta de AIRI sin la query, asi que
		// tambien se admite el prefijo de solo ruta.
		if prefix == "/airi/" {
			foundAiri = true
		}
	}
	if !foundElement {
		t.Fatalf("AllowedPrefixes no incluye la ruta de la empresa: %v", prefixes)
	}
	if !foundAiri {
		t.Fatalf("AllowedPrefixes no incluye la ruta de AIRI: %v", prefixes)
	}
}

func TestElCatalogoAdmiteSubrutasDeNextcloud(t *testing.T) {
	app, secret := testApp(t)
	cookie := sessionCookie(t, secret, "ana")
	body := `{"tabs":[
		{"id":"t1","appId":"photos","url":"/docs/apps/photos/","title":"Fotos"},
		{"id":"t2","appId":"teams:/docs/apps/circles/teams","url":"/docs/apps/circles/teams","title":"Teams"},
		{"id":"t3","appId":"office:/docs/apps/office/documents","url":"/docs/apps/office/documents","title":"Documents"}],
		"activeTab":"t1"}`
	request := httptest.NewRequest(http.MethodPut, "/api/state", strings.NewReader(body))
	withSession(request, cookie)
	recorder := doRequest(app, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("guardar devolvio %d: %s", recorder.Code, recorder.Body.String())
	}
	var state WorkspaceState
	if err := json.Unmarshal(recorder.Body.Bytes(), &state); err != nil {
		t.Fatalf("estado invalido: %v", err)
	}
	if len(state.Tabs) != 3 {
		t.Fatalf("se esperaban 3 pestanas, hay %d: %+v", len(state.Tabs), state.Tabs)
	}
}

func TestGuardarYRestaurarPestanas(t *testing.T) {
	app, secret := testApp(t)
	cookie := sessionCookie(t, secret, "ana")

	body := `{"tabs":[{"id":"t1","appId":"airi","url":"/airi/","title":"AIRI"},
	                 {"id":"t2","appId":"office","url":"/docs/apps/office/","title":"Office"}],
	          "activeTab":"t2","secondTab":"t1",
	          "split":{"enabled":true,"orientation":"vertical","ratio":0.4}}`
	request := httptest.NewRequest(http.MethodPut, "/api/state", strings.NewReader(body))
	withSession(request, cookie)
	recorder := doRequest(app, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("guardar estado devolvio %d: %s", recorder.Code, recorder.Body.String())
	}

	// Recargar el shell: otra peticion debe devolver el estado guardado.
	read := httptest.NewRequest(http.MethodGet, "/api/state", nil)
	withSession(read, cookie)
	recorder = doRequest(app, read)
	if recorder.Code != http.StatusOK {
		t.Fatalf("leer estado devolvio %d", recorder.Code)
	}
	var state WorkspaceState
	if err := json.Unmarshal(recorder.Body.Bytes(), &state); err != nil {
		t.Fatalf("estado invalido: %v", err)
	}
	if len(state.Tabs) != 2 {
		t.Fatalf("se esperaban 2 pestanas, hay %d", len(state.Tabs))
	}
	if state.ActiveTab != "t2" {
		t.Fatalf("la pestana activa no se guardo: %q", state.ActiveTab)
	}
	if !state.Split.Enabled || state.Split.Orientation != "vertical" {
		t.Fatalf("la vista dividida no se guardo: %+v", state.Split)
	}
	if state.Split.Ratio != 0.4 {
		t.Fatalf("la proporcion no se guardo: %v", state.Split.Ratio)
	}
}

func TestCerrarPestanaEliminaDelEstado(t *testing.T) {
	app, secret := testApp(t)
	cookie := sessionCookie(t, secret, "ana")

	body := `{"tabs":[{"id":"t1","appId":"airi","url":"/airi/","title":"AIRI"},
	                 {"id":"t2","appId":"office","url":"/docs/apps/office/","title":"Office"}],
	          "activeTab":"t1"}`
	request := httptest.NewRequest(http.MethodPut, "/api/state", strings.NewReader(body))
	withSession(request, cookie)
	doRequest(app, request)

	body = `{"tabs":[{"id":"t2","appId":"office","url":"/docs/apps/office/","title":"Office"}],
	         "activeTab":"t2"}`
	request = httptest.NewRequest(http.MethodPut, "/api/state", strings.NewReader(body))
	withSession(request, cookie)
	doRequest(app, request)

	read := httptest.NewRequest(http.MethodGet, "/api/state", nil)
	withSession(read, cookie)
	recorder := doRequest(app, read)
	var state WorkspaceState
	if err := json.Unmarshal(recorder.Body.Bytes(), &state); err != nil {
		t.Fatalf("estado invalido: %v", err)
	}
	if len(state.Tabs) != 1 || state.Tabs[0].ID != "t2" {
		t.Fatalf("la pestana cerrada no se elimino: %+v", state.Tabs)
	}
}

func TestEstadoSeConservaEnDisco(t *testing.T) {
	directory := t.TempDir()
	config := &Config{
		BasePath:      "/workspace/",
		NexoURL:       "https://nexo.local:8443",
		LoginURL:      "/voip-sso/entrar",
		DataDir:       directory,
		VoipSecret:    "secreto-de-prueba",
		IdentityScope: "global",
		MaxTabs:       24,
		MaxStateBytes: 64 << 10,
	}
	app, err := newApp(config)
	if err != nil {
		t.Fatalf("newApp: %v", err)
	}
	cookie := sessionCookie(t, config.VoipSecret, "ana")
	body := `{"tabs":[{"id":"t1","appId":"airi","url":"/airi/","title":"AIRI"}],"activeTab":"t1"}`
	request := httptest.NewRequest(http.MethodPut, "/api/state", strings.NewReader(body))
	withSession(request, cookie)
	doRequest(app, request)

	if _, err := os.Stat(filepath.Join(directory, "workspace-state.json")); err != nil {
		t.Fatalf("no se escribio el archivo de estado: %v", err)
	}

	// Un proceso nuevo (por ejemplo, tras reiniciar el contenedor) lee el
	// mismo archivo y devuelve las mismas pestanas.
	reloaded, err := newApp(config)
	if err != nil {
		t.Fatalf("newApp: %v", err)
	}
	read := httptest.NewRequest(http.MethodGet, "/api/state", nil)
	withSession(read, cookie)
	recorder := doRequest(reloaded, read)
	var state WorkspaceState
	if err := json.Unmarshal(recorder.Body.Bytes(), &state); err != nil {
		t.Fatalf("estado invalido: %v", err)
	}
	if len(state.Tabs) != 1 || state.Tabs[0].URL != "/airi/" {
		t.Fatalf("el estado no sobrevivio al reinicio: %+v", state.Tabs)
	}
}

func TestEstadoPorUsuarioNoSeComparte(t *testing.T) {
	app, secret := testApp(t)
	ana := sessionCookie(t, secret, "ana")
	bob := sessionCookie(t, secret, "bob")

	body := `{"tabs":[{"id":"t1","appId":"airi","url":"/airi/","title":"AIRI"}],"activeTab":"t1"}`
	request := httptest.NewRequest(http.MethodPut, "/api/state", strings.NewReader(body))
	withSession(request, ana)
	doRequest(app, request)

	read := httptest.NewRequest(http.MethodGet, "/api/state", nil)
	withSession(read, bob)
	recorder := doRequest(app, read)
	var state WorkspaceState
	if err := json.Unmarshal(recorder.Body.Bytes(), &state); err != nil {
		t.Fatalf("estado invalido: %v", err)
	}
	if len(state.Tabs) != 0 {
		t.Fatalf("el estado de una persona se filtro a otra: %+v", state.Tabs)
	}
}

func TestSeRechazanURLsFueraDelCatalogo(t *testing.T) {
	app, secret := testApp(t)
	cookie := sessionCookie(t, secret, "ana")
	body := `{"tabs":[{"id":"t1","appId":"malo","url":"https://sitio-malicioso.example/","title":"Malo"},
	                 {"id":"t2","appId":"js","url":"javascript:alert(1)","title":"JS"},
	                 {"id":"t3","appId":"ok","url":"/airi/","title":"AIRI"}]}`
	request := httptest.NewRequest(http.MethodPut, "/api/state", strings.NewReader(body))
	withSession(request, cookie)
	recorder := doRequest(app, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("guardar devolvio %d", recorder.Code)
	}
	var state WorkspaceState
	if err := json.Unmarshal(recorder.Body.Bytes(), &state); err != nil {
		t.Fatalf("estado invalido: %v", err)
	}
	if len(state.Tabs) != 1 || state.Tabs[0].ID != "t3" {
		t.Fatalf("se aceptaron URLs no permitidas: %+v", state.Tabs)
	}
}

func TestVistaDivididaSeDesactivaSinDosPestanas(t *testing.T) {
	app, secret := testApp(t)
	cookie := sessionCookie(t, secret, "ana")
	body := `{"tabs":[{"id":"t1","appId":"airi","url":"/airi/","title":"AIRI"}],
	          "activeTab":"t1","secondTab":"t1",
	          "split":{"enabled":true,"orientation":"horizontal","ratio":0.5}}`
	request := httptest.NewRequest(http.MethodPut, "/api/state", strings.NewReader(body))
	withSession(request, cookie)
	recorder := doRequest(app, request)
	var state WorkspaceState
	if err := json.Unmarshal(recorder.Body.Bytes(), &state); err != nil {
		t.Fatalf("estado invalido: %v", err)
	}
	if state.Split.Enabled {
		t.Fatal("la vista dividida quedo activa con una sola pestana")
	}
}

func TestEstadoVacioSeNormaliza(t *testing.T) {
	app, secret := testApp(t)
	request := httptest.NewRequest(http.MethodPut, "/api/state", strings.NewReader(`{"tabs":[]}`))
	withSession(request, sessionCookie(t, secret, "ana"))
	recorder := doRequest(app, request)
	var state WorkspaceState
	if err := json.Unmarshal(recorder.Body.Bytes(), &state); err != nil {
		t.Fatalf("estado invalido: %v", err)
	}
	if state.Split.Orientation != "horizontal" || state.Split.Ratio != 0.5 {
		t.Fatalf("el estado vacio no se normalizo: %+v", state.Split)
	}
	if len(state.Tabs) != 0 {
		t.Fatalf("se guardaron pestanas de mas: %+v", state.Tabs)
	}
}

func TestEscrituraConOrigenAjenoSeRechaza(t *testing.T) {
	app, secret := testApp(t)
	request := httptest.NewRequest(http.MethodPut, "/api/state", strings.NewReader(`{"tabs":[]}`))
	request.Host = "nexo.local:8443"
	request.Header.Set("Origin", "https://atacante.example")
	withSession(request, sessionCookie(t, secret, "ana"))
	recorder := doRequest(app, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("una escritura de otro origen devolvio %d, se esperaba 403", recorder.Code)
	}
}

func TestCuerpoDemasiadoGrandeSeRechaza(t *testing.T) {
	app, secret := testApp(t)
	request := httptest.NewRequest(http.MethodPut, "/api/state", strings.NewReader(strings.Repeat("a", 100000)))
	withSession(request, sessionCookie(t, secret, "ana"))
	recorder := doRequest(app, request)
	if recorder.Code != http.StatusRequestEntityTooLarge && recorder.Code != http.StatusBadRequest {
		t.Fatalf("un cuerpo enorme devolvio %d", recorder.Code)
	}
}

func TestRutaPublicaSeTomaDelProxy(t *testing.T) {
	app, secret := testApp(t)
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.Header.Set("X-Forwarded-Prefix", "/espacio")
	withSession(request, sessionCookie(t, secret, "ana"))
	recorder := doRequest(app, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("la pagina devolvio %d", recorder.Code)
	}
	if !strings.Contains(recorder.Body.String(), "/espacio/static/app.js") {
		t.Fatal("no se respeto X-Forwarded-Prefix")
	}
}

func TestAssetsSeSirvenSinSesion(t *testing.T) {
	app, _ := testApp(t)
	for _, path := range []string{"/static/app.css", "/static/app.js", "/static/workspace-state.js"} {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		recorder := doRequest(app, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s devolvio %d", path, recorder.Code)
		}
		if recorder.Body.Len() == 0 {
			t.Fatalf("%s esta vacio", path)
		}
	}
}

func TestAssetsSeSirvenBajoLaRutaPublica(t *testing.T) {
	app, _ := testApp(t)
	request := httptest.NewRequest(http.MethodGet, "/workspace/static/app.js", nil)
	recorder := doRequest(app, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("el asset bajo la ruta publica devolvio %d", recorder.Code)
	}
}

func TestNoSeSirvenArchivosFueraDelCatalogo(t *testing.T) {
	app, _ := testApp(t)
	for _, path := range []string{"/static/../main.go", "/static/inexistente.js", "/workspace/static/../../go.mod"} {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		recorder := doRequest(app, request)
		// El mux de Go redirige las rutas con ".." a su forma limpia; lo
		// importante es que el contenido nunca se sirva.
		if recorder.Code == http.StatusOK {
			t.Fatalf("%s devolvio 200", path)
		}
		if strings.Contains(recorder.Body.String(), "package main") {
			t.Fatalf("%s filtro el codigo fuente", path)
		}
	}
}

func TestLasURLsGuardadasSinParametrosDeUnSoloUso(t *testing.T) {
	casos := map[string]string{
		"/acme/element/?loginToken=syl_abc#/home":  "/acme/element/#/home",
		"/airi/callback?code=abc&state=xyz":        "/airi/callback",
		"/airi/?tenant=acme":                       "/airi/?tenant=acme",
		"/acme/jitsi/?nonce=n&session_state=s&x=1": "/acme/jitsi/?x=1",
		"/docs/apps/files/?dir=/Docs":              "/docs/apps/files/?dir=/Docs",
	}
	for entrada, esperado := range casos {
		if got := stripOneTimeParams(entrada); got != esperado {
			t.Fatalf("stripOneTimeParams(%q) = %q, quiero %q", entrada, got, esperado)
		}
	}
}

func TestElEstadoGuardadoSeLimpiaAlSanitizar(t *testing.T) {
	app, secret := testApp(t)
	cookie := sessionCookie(t, secret, "ana")
	body := `{"tabs":[{"id":"t1","appId":"element","url":"/element/?loginToken=syl_abc#/home","title":"Element"}],
	          "activeTab":"t1"}`
	request := httptest.NewRequest(http.MethodPut, "/api/state", strings.NewReader(body))
	withSession(request, cookie)
	recorder := doRequest(app, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("guardar devolvio %d", recorder.Code)
	}
	var state WorkspaceState
	if err := json.Unmarshal(recorder.Body.Bytes(), &state); err != nil {
		t.Fatalf("estado invalido: %v", err)
	}
	if len(state.Tabs) != 1 {
		t.Fatalf("quiero 1 pestana, hay %d", len(state.Tabs))
	}
	if state.Tabs[0].URL != "/element/#/home" {
		t.Fatalf("la pestana conservo el loginToken: %q", state.Tabs[0].URL)
	}
}
