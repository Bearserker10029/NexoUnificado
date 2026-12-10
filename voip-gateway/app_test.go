package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func testConfig(tenants map[string]Tenant) *Config {
	order := make([]string, 0, len(tenants))
	for name := range tenants {
		order = append(order, name)
	}
	return &Config{
		NexoURL:       "https://nexo.test:8443",
		ClientSecret:  "client-secret",
		SessionSecret: "session-secret",
		AMI:           AMIConfig{Host: "127.0.0.1", Port: 5038, User: "ami", Secret: "secret"},
		SyncSecret:    "sync-secret",
		KCAdminUser:   "admin",
		KCAdminPass:   "admin-pass",
		KeycloakURL:   "http://keycloak:8080",
		Tenants:       tenants,
		TenantOrder:   order,
		Port:          "5000",
	}
}

func newTestApp(t *testing.T, config *Config) *App {
	t.Helper()
	app, err := newApp(config)
	if err != nil {
		t.Fatal(err)
	}
	return app
}

func signedSession(t *testing.T, app *App, session *Session) *http.Cookie {
	t.Helper()
	recorder := httptest.NewRecorder()
	app.saveSession(recorder, session)
	cookies := recorder.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("la sesión no generó cookie")
	}
	return cookies[0]
}

func requestWithSession(method, target string, body io.Reader, cookie *http.Cookie) *http.Request {
	request := httptest.NewRequest(method, target, body)
	if cookie != nil {
		request.AddCookie(cookie)
	}
	return request
}

func TestExtensionForMatchesZlibCRC32(t *testing.T) {
	provisioning := newProvisioning("users.json", "pjsip.conf", AMIConfig{}, nil)
	extension, err := provisioning.extensionFor("user-1", map[string]map[string]any{}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if extension != "2524" {
		t.Fatalf("extensión principal = %s, se esperaba 2524", extension)
	}
	acme := "acme"
	extension, err = provisioning.extensionFor("acme-user", map[string]map[string]any{}, &acme, 1)
	if err != nil {
		t.Fatal(err)
	}
	if extension != "1273" {
		t.Fatalf("extensión acme = %s, se esperaba 1273", extension)
	}
	edu := "edu"
	extension, err = provisioning.extensionFor("edu-user", map[string]map[string]any{}, &edu, 2)
	if err != nil {
		t.Fatal(err)
	}
	// 2100 + zlib.crc32("edu-user") % 900, verificado con Python.
	if extension != "2554" {
		t.Fatalf("extensión edu = %s, se esperaba 2554", extension)
	}
}

func TestPJSIPConfigMatchesPythonGolden(t *testing.T) {
	users := map[string]map[string]any{
		"s1": {"username": "ana", "display_name": `Ana "<Admin>"`, "extension": "1101", "sip_password": "pw1", "tenant": "acme"},
		"s2": {"username": "bob", "display_name": "Bob", "extension": "1100", "sip_password": "pw2", "tenant": "acme"},
		"s3": {"username": "root", "display_name": "Root", "extension": "2000", "sip_password": "pw3", "tenant": nil},
	}
	golden, err := os.ReadFile(filepath.Join("testdata", "pjsip_golden.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if got := pjsipConfig(users); got != string(golden) {
		t.Fatalf("la configuración PJSIP difiere de la implementación Python\n--- Go ---\n%s\n--- Python ---\n%s", got, golden)
	}
}

func TestProvisioningNewAndReuse(t *testing.T) {
	dir := t.TempDir()
	var reloads int
	provisioning := newProvisioning(filepath.Join(dir, "users.json"), filepath.Join(dir, "pjsip-users.conf"), AMIConfig{}, func(context.Context) error {
		reloads++
		return nil
	})
	services := map[string]bool{"telefonia": true}
	acme := "acme"
	request := provisionRequest{
		Subject: "acme-user", Username: "acme-user", DisplayName: "Acme User",
		Tenant: &acme, Groups: []string{"acme-servicio-telefonia"}, RangePrefix: 1,
	}
	entry, err := provisioning.provision(context.Background(), request, services)
	if err != nil {
		t.Fatal(err)
	}
	if entryString(entry, "extension") != "1273" {
		t.Fatalf("extensión = %s", entryString(entry, "extension"))
	}
	if reloads != 1 {
		t.Fatalf("recargas = %d", reloads)
	}
	again, err := provisioning.provision(context.Background(), request, services)
	if err != nil {
		t.Fatal(err)
	}
	if entryString(again, "sip_password") != entryString(entry, "sip_password") {
		t.Fatal("la reutilización cambió la contraseña SIP")
	}
	if reloads != 1 {
		t.Fatalf("la reutilización recargó Asterisk: %d", reloads)
	}
	otherTenant := "edu"
	request.Tenant = &otherTenant
	request.Groups = []string{"edu-servicio-telefonia"}
	_, err = provisioning.provision(context.Background(), request, services)
	var permission *permissionError
	if !errors.As(err, &permission) {
		t.Fatalf("se esperaba PermissionError, se obtuvo %v", err)
	}
	request.Subject = "edu-user"
	request.Username = "edu-user"
	request.Tenant = &acme
	request.Groups = []string{"acme-servicio-chat"}
	_, err = provisioning.provision(context.Background(), request, services)
	if !errors.As(err, &permission) {
		t.Fatalf("se esperaba PermissionError por servicio no contratado, se obtuvo %v", err)
	}
}

func TestProvisioningRollsBackPJSIPWhenAMIRejects(t *testing.T) {
	dir := t.TempDir()
	usersPath := filepath.Join(dir, "users.json")
	pjsipPath := filepath.Join(dir, "pjsip-users.conf")
	if err := os.WriteFile(pjsipPath, []byte("; anterior\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	provisioning := newProvisioning(usersPath, pjsipPath, AMIConfig{}, func(context.Context) error {
		return errors.New("AMI rechazó module reload")
	})
	acme := "acme"
	_, err := provisioning.provision(context.Background(), provisionRequest{
		Subject: "acme-user", Username: "acme-user", Tenant: &acme,
		Groups: []string{"acme-servicio-telefonia"}, RangePrefix: 1,
	}, map[string]bool{"telefonia": true})
	if err == nil {
		t.Fatal("se esperaba error de AMI")
	}
	restored, readErr := os.ReadFile(pjsipPath)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(restored) != "; anterior\n" {
		t.Fatalf("PJSIP no se restauró: %q", restored)
	}
	if _, statErr := os.Stat(usersPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("users.json se escribió a pesar del fallo de AMI")
	}
}

func TestSessionCookieTamperAndExpiry(t *testing.T) {
	app := newTestApp(t, testConfig(map[string]Tenant{}))
	session := &Session{Identity: &Identity{Subject: "sub", Tenant: nil}}
	cookie := signedSession(t, app, session)
	if cookie.Secure != true || cookie.HttpOnly != true || cookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("atributos de cookie inseguros: %+v", cookie)
	}
	request := requestWithSession(http.MethodGet, "/", nil, cookie)
	if loaded := app.loadSession(request); loaded.Identity == nil || loaded.Identity.Subject != "sub" {
		t.Fatal("la cookie válida no se cargó")
	}
	tampered := *cookie
	tampered.Value = "A" + cookie.Value[1:]
	if loaded := app.loadSession(requestWithSession(http.MethodGet, "/", nil, &tampered)); loaded.Identity != nil {
		t.Fatal("se aceptó una cookie manipulada")
	}
	expired := &Session{Identity: &Identity{Subject: "sub"}, Expires: time.Now().Add(-time.Minute).Unix()}
	value, err := app.codec.encode(expired)
	if err != nil {
		t.Fatal(err)
	}
	expiredCookie := &http.Cookie{Name: "nexo_voip", Value: value}
	if loaded := app.loadSession(requestWithSession(http.MethodGet, "/", nil, expiredCookie)); loaded.Identity != nil {
		t.Fatal("se aceptó una sesión caducada")
	}
}

func TestLoginUsesPKCEAndTenantRealm(t *testing.T) {
	app := newTestApp(t, testConfig(map[string]Tenant{"acme": {Name: "acme", DisplayName: "ACME", RangePrefix: 1, Services: []string{"telefonia"}}}))
	recorder := httptest.NewRecorder()
	app.routes().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/acme/login?next=/acme/voip/", nil))
	response := recorder.Result()
	if response.StatusCode != http.StatusFound {
		t.Fatalf("status = %d", response.StatusCode)
	}
	location, err := url.Parse(response.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if location.Path != "/keycloak/realms/nexo-acme/protocol/openid-connect/auth" {
		t.Fatalf("path = %s", location.Path)
	}
	query := location.Query()
	if query.Get("client_id") != "nexo-portal" || query.Get("code_challenge_method") != "S256" {
		t.Fatalf("query OIDC = %v", query)
	}
	if query.Get("redirect_uri") != "https://nexo.test:8443/voip-sso/acme/callback" {
		t.Fatalf("redirect_uri = %s", query.Get("redirect_uri"))
	}
	if len(query.Get("state")) != 32 || len(query.Get("nonce")) != 32 {
		t.Fatalf("longitudes state/nonce inesperadas")
	}
	cookies := response.Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies = %d", len(cookies))
	}
	cookie := cookies[0]
	if cookie.Name != "nexo_oidc_"+query.Get("state") || cookie.Path != "/voip-sso/acme/callback" ||
		!cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.MaxAge != 600 {
		t.Fatalf("cookie de flujo inesperada: %+v", cookie)
	}
	if response.Header.Get("Cache-Control") != "no-store" || response.Header.Get("Pragma") != "no-cache" {
		t.Fatal("faltan cabeceras de no-store")
	}
}

func TestCallbackRejectsInvalidStateAndTenantMismatch(t *testing.T) {
	app := newTestApp(t, testConfig(map[string]Tenant{"acme": {Name: "acme"}, "edu": {Name: "edu"}}))
	recorder := httptest.NewRecorder()
	app.routes().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/callback?state=invalid", nil))
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("state inválido = %d", recorder.Code)
	}
	state, _ := randomToken(24)
	flow := &OIDCFlow{State: state, Tenant: stringPointer("acme"), Nonce: "n", Verifier: "v"}
	value, err := app.codec.encode(flow)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/edu/callback?state="+state+"&code=x", nil)
	request.AddCookie(&http.Cookie{Name: "nexo_oidc_" + state, Value: value})
	recorder = httptest.NewRecorder()
	app.routes().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("tenant distinto = %d", recorder.Code)
	}
}

func stringPointer(value string) *string { return &value }

func TestIDTokenValidation(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	jwksServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kid": "kid-1", "kty": "RSA", "use": "sig", "alg": "RS256",
			"n": base64URL(key.N.Bytes()), "e": base64URL(bigEndian(key.E)),
		}}})
	}))
	defer jwksServer.Close()
	app := newTestApp(t, testConfig(map[string]Tenant{}))
	app.jwks = newJWKSCache(jwksServer.Client())
	oidc := &OIDCConfig{Issuer: "https://nexo.test:8443/keycloak/realms/nexo", ClientID: "nexo-assistant", JWKSURL: jwksServer.URL}
	now := time.Now()
	makeToken := func(claims jwt.MapClaims, signingKey *rsa.PrivateKey, kid string) string {
		token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
		token.Header["kid"] = kid
		raw, signErr := token.SignedString(signingKey)
		if signErr != nil {
			t.Fatal(signErr)
		}
		return raw
	}
	base := jwt.MapClaims{
		"iss": oidc.Issuer, "aud": oidc.ClientID, "sub": "user", "nonce": "nonce",
		"iat": now.Unix(), "exp": now.Add(time.Minute).Unix(),
	}
	if _, err := app.verifyIDToken(context.Background(), makeToken(base, key, "kid-1"), oidc, "nonce"); err != nil {
		t.Fatalf("token válido rechazado: %v", err)
	}
	for name, mutate := range map[string]func(jwt.MapClaims){
		"issuer":   func(c jwt.MapClaims) { c["iss"] = "https://otro.test" },
		"audience": func(c jwt.MapClaims) { c["aud"] = "otro" },
		"nonce":    func(c jwt.MapClaims) { c["nonce"] = "otro" },
		"expired":  func(c jwt.MapClaims) { c["exp"] = now.Add(-time.Minute).Unix() },
		"no-sub":   func(c jwt.MapClaims) { delete(c, "sub") },
	} {
		claims := jwt.MapClaims{}
		for k, v := range base {
			claims[k] = v
		}
		mutate(claims)
		if _, err := app.verifyIDToken(context.Background(), makeToken(claims, key, "kid-1"), oidc, "nonce"); err == nil {
			t.Fatalf("se aceptó token con %s inválido", name)
		}
	}
	if _, err := app.verifyIDToken(context.Background(), makeToken(base, otherKey, "kid-1"), oidc, "nonce"); err == nil {
		t.Fatal("se aceptó una firma inválida")
	}
}

func base64URL(value []byte) string {
	return base64.RawURLEncoding.EncodeToString(value)
}

func bigEndian(value int) []byte {
	return []byte{byte(value >> 24), byte(value >> 16), byte(value >> 8), byte(value)}
}

func TestAuthorizeTenantServiceAndGroup(t *testing.T) {
	app := newTestApp(t, testConfig(map[string]Tenant{
		"acme": {Name: "acme", Services: []string{"videoconferencia"}},
		"edu": {Name: "edu", Services: []string{"videoconferencia"}},
	}))
	acme := "acme"
	session := &Session{Identity: &Identity{
		Subject: "sub", Tenant: &acme, Groups: []string{"acme-servicio-videoconferencia"},
	}}
	cookie := signedSession(t, app, session)
	cases := []struct {
		name   string
		uri    string
		cookie *http.Cookie
		status int
	}{
		{"sin sesión", "/acme/jitsi/sala", nil, http.StatusUnauthorized},
		{"URI inválida", "/acme/otra", cookie, http.StatusForbidden},
		{"otra empresa", "/edu/jitsi/sala", cookie, http.StatusUnauthorized},
		{"correcto", "/acme/jitsi/sala", cookie, http.StatusNoContent},
	}
	for _, test := range cases {
		request := requestWithSession(http.MethodGet, "/authorize", nil, test.cookie)
		request.Header.Set("X-Original-URI", test.uri)
		recorder := httptest.NewRecorder()
		app.routes().ServeHTTP(recorder, request)
		if recorder.Code != test.status {
			t.Fatalf("%s: status = %d, esperado %d", test.name, recorder.Code, test.status)
		}
	}
	edu := "edu"
	noService := &Session{Identity: &Identity{Subject: "sub", Tenant: &edu, Groups: []string{"edu-servicio-videoconferencia"}}}
	request := requestWithSession(http.MethodGet, "/authorize", nil, signedSession(t, app, noService))
	request.Header.Set("X-Original-URI", "/acme/jitsi/sala")
	recorder := httptest.NewRecorder()
	app.routes().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("tenant cruzado = %d", recorder.Code)
	}
}

func TestAuthorizeAttendanceAndTraining(t *testing.T) {
	app := newTestApp(t, testConfig(map[string]Tenant{
		"acme": {Name: "acme", Services: []string{"capacitacion"}},
		"edu": {Name: "edu", Services: []string{"capacitacion"}},
	}))
	acme := "acme"
	session := &Session{Identity: &Identity{
		Subject: "sub", Tenant: &acme, Groups: []string{"acme-todos"},
	}}
	cookie := signedSession(t, app, session)
	cases := []struct {
		name   string
		uri    string
		cookie *http.Cookie
		status int
	}{
		{"asistencia sin grupo de servicio", "/acme/attendance/", cookie, http.StatusNoContent},
		{"capacitacion con grupo todos", "/acme/training/", cookie, http.StatusNoContent},
		{"api de capacitacion", "/acme/training/api/courses", cookie, http.StatusNoContent},
		{"otra empresa", "/edu/training/", cookie, http.StatusUnauthorized},
	}
	for _, test := range cases {
		request := requestWithSession(http.MethodGet, "/authorize", nil, test.cookie)
		request.Header.Set("X-Original-URI", test.uri)
		recorder := httptest.NewRecorder()
		app.routes().ServeHTTP(recorder, request)
		if recorder.Code != test.status {
			t.Fatalf("%s: status = %d, esperado %d", test.name, recorder.Code, test.status)
		}
	}

	sinCapacitacion := newTestApp(t, testConfig(map[string]Tenant{
		"acme": {Name: "acme", Services: []string{"telefonia"}},
	}))
	request := requestWithSession(http.MethodGet, "/authorize", nil, signedSession(t, sinCapacitacion, &Session{Identity: &Identity{
		Subject: "sub", Tenant: &acme, Groups: []string{"acme-todos"},
	}}))
	request.Header.Set("X-Original-URI", "/acme/training/")
	recorder := httptest.NewRecorder()
	sinCapacitacion.routes().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("sin capacitacion contratada: status = %d", recorder.Code)
	}
}

func TestHealthAndConfigAuthorization(t *testing.T) {
	app := newTestApp(t, testConfig(map[string]Tenant{"acme": {Name: "acme", Services: []string{"telefonia"}}}))
	recorder := httptest.NewRecorder()
	app.routes().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"status":"ok"`) {
		t.Fatalf("healthz = %d %s", recorder.Code, recorder.Body.String())
	}
	recorder = httptest.NewRecorder()
	app.routes().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/config.json", nil))
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("config sin sesión = %d", recorder.Code)
	}
	recorder = httptest.NewRecorder()
	app.routes().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/otra/config.json", nil))
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("tenant inexistente = %d", recorder.Code)
	}
}

func TestConfigProvisioningAndRollback(t *testing.T) {
	dir := t.TempDir()
	app := newTestApp(t, testConfig(map[string]Tenant{
		"acme": {Name: "acme", RangePrefix: 1, Services: []string{"telefonia"}},
	}))
	app.provisioning = newProvisioning(filepath.Join(dir, "users.json"), filepath.Join(dir, "pjsip-users.conf"), AMIConfig{}, func(context.Context) error { return nil })
	acme := "acme"
	session := &Session{Identity: &Identity{
		Subject: "acme-user", Username: "acme-user", DisplayName: "Acme",
		Tenant: &acme, Groups: []string{"acme-servicio-telefonia"},
	}}
	request := requestWithSession(http.MethodGet, "/acme/config.json", nil, signedSession(t, app, session))
	request.Host = "nexo.test:8443"
	recorder := httptest.NewRecorder()
	app.routes().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("config = %d %s", recorder.Code, recorder.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["extension"] != "1273" || payload["tenant"] != "acme" {
		t.Fatalf("payload = %v", payload)
	}
	if payload["socket"].(map[string]any)["uri"] != "wss://nexo.test:8443/asterisk/ws" {
		t.Fatalf("socket = %v", payload["socket"])
	}
	app.provisioning.reload = func(context.Context) error { return errors.New("AMI caído") }
	session.Identity.Subject = "acme-otro"
	request = requestWithSession(http.MethodGet, "/acme/config.json", nil, signedSession(t, app, session))
	request.Host = "nexo.test:8443"
	recorder = httptest.NewRecorder()
	app.routes().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusBadGateway {
		t.Fatalf("fallo AMI = %d", recorder.Code)
	}
}

func TestAMIProtocolCorrelatesActionID(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	done := make(chan []string, 1)
	go func() {
		connection, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		defer connection.Close()
		reader := bufio.NewReader(connection)
		var actions []string
		for len(actions) < 3 {
			headers := map[string]string{}
			for {
				line, readErr := reader.ReadString('\n')
				if readErr != nil {
					return
				}
				line = strings.TrimRight(line, "\r\n")
				if line == "" {
					break
				}
				parts := strings.SplitN(line, ": ", 2)
				if len(parts) == 2 {
					headers[parts[0]] = parts[1]
				}
			}
			action := headers["Action"]
			actions = append(actions, action)
			fmt.Fprintf(connection, "Response: Success\r\nActionID: %s\r\nMessage: ok\r\n\r\n", headers["ActionID"])
		}
		done <- actions
	}()
	config := AMIConfig{Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, User: "u", Secret: "s"}
	if err := reloadAMI(context.Background(), config); err != nil {
		t.Fatal(err)
	}
	actions := <-done
	if strings.Join(actions, ",") != "Login,Command,Logoff" {
		t.Fatalf("acciones AMI = %v", actions)
	}
}

type fakeKeycloak struct {
	mu      sync.Mutex
	users   map[string]map[string]any
	groups  map[string]map[string]any
	actions []string
}

func newFakeKeycloak() *fakeKeycloak {
	return &fakeKeycloak{users: map[string]map[string]any{}, groups: map[string]map[string]any{}}
}

func (f *fakeKeycloak) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actions = append(f.actions, r.Method+" "+r.URL.Path)
	if r.URL.Path == "/realms/master/protocol/openid-connect/token" {
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "master"})
		return
	}
	path := r.URL.Path
	realm := ""
	if start := strings.Index(path, "/admin/realms/"); start >= 0 {
		rest := path[start+len("/admin/realms/"):]
		if end := strings.Index(rest, "/"); end >= 0 {
			realm = rest[:end]
		}
	}
	if strings.HasSuffix(path, "/users") && r.Method == http.MethodGet {
		username := r.URL.Query().Get("username")
		email := r.URL.Query().Get("email")
		var result []map[string]any
		for _, user := range f.users {
			if user["_realm"] != realm {
				continue
			}
			if (username != "" && user["username"] == username) || (email != "" && user["email"] == email) {
				result = append(result, user)
			}
		}
		_ = json.NewEncoder(w).Encode(result)
		return
	}
	if strings.HasSuffix(path, "/users") && r.Method == http.MethodPost {
		var user map[string]any
		_ = json.NewDecoder(r.Body).Decode(&user)
		user["id"] = fmt.Sprintf("id-%d", len(f.users)+1)
		user["_realm"] = realm
		f.users[user["username"].(string)] = user
		w.WriteHeader(http.StatusCreated)
		return
	}
	if strings.HasSuffix(path, "/groups") && r.Method == http.MethodGet {
		name := r.URL.Query().Get("search")
		var result []map[string]any
		for _, group := range f.groups {
			if name == "" || group["name"] == name {
				result = append(result, group)
			}
		}
		_ = json.NewEncoder(w).Encode(result)
		return
	}
	if strings.HasSuffix(path, "/groups") && r.Method == http.MethodPost {
		var group map[string]any
		_ = json.NewDecoder(r.Body).Decode(&group)
		group["id"] = fmt.Sprintf("g-%d", len(f.groups)+1)
		group["path"] = "/" + group["name"].(string)
		f.groups[group["name"].(string)] = group
		w.WriteHeader(http.StatusCreated)
		return
	}
	if strings.Contains(path, "/groups/") && (r.Method == http.MethodPut || r.Method == http.MethodDelete) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if strings.Contains(path, "/users/") && r.Method == http.MethodGet {
		id := path[strings.LastIndex(path, "/")+1:]
		for _, user := range f.users {
			if user["id"] == id {
				_ = json.NewEncoder(w).Encode(user)
				return
			}
		}
		http.NotFound(w, r)
		return
	}
	if strings.Contains(path, "/users/") && r.Method == http.MethodPut && !strings.Contains(path, "/groups/") && !strings.HasSuffix(path, "/reset-password") {
		id := path[strings.LastIndex(path, "/")+1:]
		var user map[string]any
		_ = json.NewDecoder(r.Body).Decode(&user)
		for username, existing := range f.users {
			if existing["id"] == id {
				user["id"] = id
				user["_realm"] = existing["_realm"]
				f.users[username] = user
				break
			}
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if strings.HasSuffix(path, "/reset-password") && r.Method == http.MethodPut {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if strings.Contains(path, "/users/") && r.Method == http.MethodDelete {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.NotFound(w, r)
}

func TestInternalSyncAuthorizationAndActions(t *testing.T) {
	fake := newFakeKeycloak()
	server := httptest.NewServer(fake)
	defer server.Close()
	app := newTestApp(t, testConfig(map[string]Tenant{
		"acme": {Name: "acme", Services: []string{"telefonia", "chat"}},
	}))
	app.kc = newKCClient(server.URL, "admin", "pass", []string{"acme"})
	post := func(body string, headers map[string]string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/internal/sync", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		for key, value := range headers {
			request.Header.Set(key, value)
		}
		recorder := httptest.NewRecorder()
		app.routes().ServeHTTP(recorder, request)
		return recorder
	}
	if recorder := post(`{}`, map[string]string{"X-Forwarded-Proto": "https"}); recorder.Code != http.StatusNotFound {
		t.Fatalf("X-Forwarded-Proto = %d", recorder.Code)
	}
	if recorder := post(`{}`, map[string]string{"X-Nexo-Sync-Secret": "mal"}); recorder.Code != http.StatusForbidden {
		t.Fatalf("secreto inválido = %d", recorder.Code)
	}
	headers := map[string]string{"X-Nexo-Sync-Secret": "sync-secret"}
	if recorder := post(`{"tenant":"otra","action":"ensure_group","group":"x"}`, headers); recorder.Code != http.StatusNotFound {
		t.Fatalf("tenant desconocido = %d", recorder.Code)
	}
	if recorder := post(`{"tenant":"acme","action":"ensure_user","username":"otro"}`, headers); recorder.Code != http.StatusBadRequest {
		t.Fatalf("prefijo incorrecto = %d", recorder.Code)
	}
	if recorder := post(`{"tenant":"acme","action":"ensure_group","group":"otra-area-x"}`, headers); recorder.Code != http.StatusForbidden {
		t.Fatalf("grupo no permitido = %d", recorder.Code)
	}
	recorder := post(`{"tenant":"acme","action":"ensure_user","username":"acme-ana","display_name":"Ana Prueba","email":"ana@example.test","password":"temporal123"}`, headers)
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"created":true`) {
		t.Fatalf("ensure_user = %d %s", recorder.Code, recorder.Body.String())
	}
	if fake.users["acme-ana"] == nil {
		t.Fatal("no se creó el usuario")
	}
	recorder = post(`{"tenant":"acme","action":"ensure_user","username":"acme-ana"}`, headers)
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"created":false`) {
		t.Fatalf("ensure_user existente = %d %s", recorder.Code, recorder.Body.String())
	}
	recorder = post(`{"tenant":"acme","action":"set_membership","username":"acme-ana","group":"acme-servicio-chat","member":true}`, headers)
	if recorder.Code != http.StatusOK {
		t.Fatalf("set_membership = %d %s", recorder.Code, recorder.Body.String())
	}
	recorder = post(`{"tenant":"acme","action":"update_user","username":"acme-ana","display_name":"Ana Nueva","email":"nueva@example.test"}`, headers)
	if recorder.Code != http.StatusOK {
		t.Fatalf("update_user = %d", recorder.Code)
	}
	recorder = post(`{"tenant":"acme","action":"set_password","username":"acme-ana","password":"otra12345"}`, headers)
	if recorder.Code != http.StatusOK {
		t.Fatalf("set_password = %d", recorder.Code)
	}
	recorder = post(`{"tenant":"acme","action":"delete_user","username":"acme-ana"}`, headers)
	if recorder.Code != http.StatusOK {
		t.Fatalf("delete_user = %d", recorder.Code)
	}
}

func TestEntrarSearchesRealmWithoutTOTPForUsers(t *testing.T) {
	fake := newFakeKeycloak()
	fake.users["edu.user"] = map[string]any{
		"id": "u1", "username": "edu.user", "email": "edu@example.test",
		"totp": false, "requiredActions": []any{}, "_realm": "nexo-edu",
	}
	server := httptest.NewServer(fake)
	defer server.Close()
	app := newTestApp(t, testConfig(map[string]Tenant{"edu": {Name: "edu"}}))
	app.kc = newKCClient(server.URL, "admin", "pass", []string{"edu"})
	recorder := httptest.NewRecorder()
	form := url.Values{"identifier": {"Edu@Example.test"}}
	request := httptest.NewRequest(http.MethodPost, "/entrar", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	app.routes().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusSeeOther {
		t.Fatalf("entrar = %d %s", recorder.Code, recorder.Body.String())
	}
	if recorder.Header().Get("Location") != "/docs/apps/user_oidc/login/2?login_hint=edu%40example.test" {
		t.Fatalf("location = %s", recorder.Header().Get("Location"))
	}
	user := fake.users["edu.user"]
	actions, _ := user["requiredActions"].([]any)
	if len(actions) != 0 {
		t.Fatalf("requiredActions = %v", actions)
	}
	recorder = httptest.NewRecorder()
	request = httptest.NewRequest(http.MethodPost, "/entrar", strings.NewReader(url.Values{"identifier": {"nadie"}}.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	app.routes().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusNotFound || !strings.Contains(recorder.Body.String(), `value="nadie"`) {
		t.Fatalf("entrar desconocido = %d", recorder.Code)
	}
}

func TestCompanyAdminRequiresCSRFAndFiltersGroups(t *testing.T) {
	fake := newFakeKeycloak()
	fake.groups["acme-area-ventas"] = map[string]any{"id": "g1", "name": "acme-area-ventas", "path": "/acme-area-ventas"}
	fake.groups["otra-area-x"] = map[string]any{"id": "g2", "name": "otra-area-x", "path": "/otra-area-x"}
	server := httptest.NewServer(fake)
	defer server.Close()
	app := newTestApp(t, testConfig(map[string]Tenant{
		"acme": {Name: "acme", DisplayName: "ACME", Services: []string{"telefonia"}},
	}))
	app.kc = newKCClient(server.URL, "admin", "pass", []string{"acme"})
	acme := "acme"
	session := &Session{
		Identity:           &Identity{Subject: "admin", Tenant: &acme, Groups: []string{"acme-administradores"}},
		CompanyAccessToken: "token", CompanyCSRF: "csrf-token",
	}
	cookie := signedSession(t, app, session)
	recorder := httptest.NewRecorder()
	app.routes().ServeHTTP(recorder, requestWithSession(http.MethodGet, "/acme/empresa/", nil, cookie))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), ">ventas<") ||
		strings.Contains(recorder.Body.String(), "otra-area-x") {
		t.Fatalf("panel = %d", recorder.Code)
	}
	form := url.Values{"action": {"area"}, "area": {"soporte"}}
	request := requestWithSession(http.MethodPost, "/acme/empresa/", strings.NewReader(form.Encode()), cookie)
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recorder = httptest.NewRecorder()
	app.routes().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("sin CSRF = %d", recorder.Code)
	}
	form.Set("csrf", "csrf-token")
	request = requestWithSession(http.MethodPost, "/acme/empresa/", strings.NewReader(form.Encode()), cookie)
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recorder = httptest.NewRecorder()
	app.routes().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusSeeOther {
		t.Fatalf("con CSRF = %d %s", recorder.Code, recorder.Body.String())
	}
	if fake.groups["acme-area-soporte"] == nil {
		t.Fatal("no se creó el área")
	}
}

func TestAuthorizeAula(t *testing.T) {
	app := newTestApp(t, testConfig(map[string]Tenant{
		"acme": {Name: "acme", Services: []string{"capacitacion"}},
		"uni":  {Name: "uni", OrgType: "educacion", InstitutionKind: "superior", Services: []string{"aula"}},
		"col":  {Name: "col", OrgType: "educacion", InstitutionKind: "colegio", Services: []string{"aula"}},
		"sin":  {Name: "sin", OrgType: "educacion", Services: []string{"capacitacion"}},
	}))
	cases := []struct {
		name, tenant, uri string
		groups            []string
		status            int
	}{
		{"alumno entra al aula", "uni", "/uni/aula/", []string{"uni-alumnos"}, http.StatusNoContent},
		{"docente usa la api", "uni", "/uni/aula/api/courses", []string{"uni-docentes"}, http.StatusNoContent},
		{"administración entra", "uni", "/uni/aula/", []string{"uni-administradores"}, http.StatusNoContent},
		{"apoderado en colegio", "col", "/col/aula/", []string{"col-apoderados"}, http.StatusNoContent},
		{"apoderado no existe en superior", "uni", "/uni/aula/", []string{"uni-apoderados"}, http.StatusForbidden},
		{"sin rol académico", "uni", "/uni/aula/", []string{"uni-todos"}, http.StatusForbidden},
		{"institución sin aula contratada", "sin", "/sin/aula/", []string{"sin-alumnos"}, http.StatusForbidden},
		{"una empresa no tiene aula", "acme", "/acme/aula/", []string{"acme-administradores"}, http.StatusForbidden},
	}
	for _, test := range cases {
		tenant := test.tenant
		cookie := signedSession(t, app, &Session{Identity: &Identity{Subject: "sub", Tenant: &tenant, Groups: test.groups}})
		request := requestWithSession(http.MethodGet, "/authorize", nil, cookie)
		request.Header.Set("X-Original-URI", test.uri)
		recorder := httptest.NewRecorder()
		app.routes().ServeHTTP(recorder, request)
		if recorder.Code != test.status {
			t.Fatalf("%s: status = %d, esperado %d", test.name, recorder.Code, test.status)
		}
	}
	// Una sesión de otra institución nunca entra por la ruta ajena.
	other := "col"
	cookie := signedSession(t, app, &Session{Identity: &Identity{Subject: "sub", Tenant: &other, Groups: []string{"uni-alumnos"}}})
	request := requestWithSession(http.MethodGet, "/authorize", nil, cookie)
	request.Header.Set("X-Original-URI", "/uni/aula/")
	recorder := httptest.NewRecorder()
	app.routes().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("sesión de otra institución: status = %d", recorder.Code)
	}
}

func TestSyncGroupAllowedRolesEducativos(t *testing.T) {
	school := Tenant{Name: "col", OrgType: "educacion", InstitutionKind: "colegio", Services: []string{"aula"}}
	higher := Tenant{Name: "uni", OrgType: "educacion", InstitutionKind: "superior", Services: []string{"aula"}}
	company := Tenant{Name: "acme", Services: []string{"chat"}}
	for _, test := range []struct {
		tenant Tenant
		group  string
		want   bool
	}{
		{school, "col-apoderados", true}, {school, "col-docentes", true}, {school, "col-alumnos", true},
		{higher, "uni-apoderados", false}, {higher, "uni-alumnos", true},
		{company, "acme-docentes", false}, {company, "acme-servicio-chat", true},
		{school, "col-servicio-aula", true}, {school, "otra-alumnos", false},
	} {
		if got := syncGroupAllowed(test.tenant, test.tenant.Name, test.group); got != test.want {
			t.Errorf("syncGroupAllowed(%s, %s) = %v, esperado %v", test.tenant.Name, test.group, got, test.want)
		}
	}
}
