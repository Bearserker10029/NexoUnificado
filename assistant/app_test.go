package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/golang-jwt/jwt/v5"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func testConfig(t *testing.T) *Config {
	t.Helper()
	dir := t.TempDir()
	return &Config{
		NexoURL:       "https://nexo.test:8443",
		Callback:      "https://nexo.test:8443/airi/callback",
		KeycloakURL:   "http://keycloak:8080",
		RegistryPath:  filepath.Join(dir, "registry.json"),
		ConfigPath:    filepath.Join(dir, "tenant-config.json"),
		StageDir:      filepath.Join(dir, "stage"),
		SessionSecret: "session-secret",
		GeminiModel:   "gemini-3.5-flash-lite",
		GeminiAPIKeys: "",
		GroqModel:     "openai/gpt-oss-20b",
		Port:          "8000",
		PocketTTSURL:  "http://pocket-tts:8000",
	}
}

func writeRegistry(t *testing.T, config *Config, tenants []map[string]any) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"tenants": tenants})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.RegistryPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeTenantConfig(t *testing.T, config *Config, value any) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(config.ConfigPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ConfigPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func newTestApp(t *testing.T, config *Config) *App {
	t.Helper()
	app, err := newApp(config)
	if err != nil {
		t.Fatal(err)
	}
	app.lookupIP = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}
	return app
}

func sessionCookie(t *testing.T, app *App, session *Session) *http.Cookie {
	t.Helper()
	recorder := httptest.NewRecorder()
	app.saveSession(recorder, session)
	cookies := recorder.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("la sesión no generó cookie")
	}
	return cookies[0]
}

func userCookie(t *testing.T, app *App, tenant string, admin, assistant bool) *http.Cookie {
	t.Helper()
	return sessionCookie(t, app, &Session{User: &User{
		Sub:       "test-user",
		Issuer:    app.issuer(tenant),
		Expires:   time.Now().Add(time.Hour).Unix(),
		Admin:     admin,
		Assistant: assistant,
	}})
}

func requestWithCookie(method, target string, body io.Reader, cookie *http.Cookie) *http.Request {
	request := httptest.NewRequest(method, target, body)
	if cookie != nil {
		request.AddCookie(cookie)
	}
	return request
}

func jsonRequest(method, target, origin, body string, cookie *http.Cookie) *http.Request {
	request := requestWithCookie(method, target, strings.NewReader(body), cookie)
	request.Header.Set("Content-Type", "application/json")
	if origin != "" {
		request.Header.Set("Origin", origin)
	}
	return request
}

func serve(app *App, request *http.Request) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	app.routes().ServeHTTP(recorder, request)
	return recorder
}

func customProviderApp(t *testing.T, answer string) (*App, *map[string]any) {
	t.Helper()
	config := testConfig(t)
	writeRegistry(t, config, []map[string]any{
		{"name": "acme", "display_name": "ACME", "ai_provider": "gemini"},
		{"name": "edu", "display_name": "Educación", "ai_provider": nil},
	})
	writeTenantConfig(t, config, map[string]any{
		"acme": map[string]any{
			"chat": map[string]any{
				"provider": "openai",
				"base_url": "https://api.example.test/v1",
				"model":    "modelo-prueba",
				"api_key":  "clave-prueba",
			},
		},
	})
	app := newTestApp(t, config)
	captured := map[string]any{}
	app.providerClient = &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(io.LimitReader(request.Body, 1<<20))
		_ = json.Unmarshal(raw, &captured)
		return jsonResponse(http.StatusOK, `{"choices":[{"message":{"content":"`+answer+`"}}]}`), nil
	})}
	return app, &captured
}

func TestProviderSelectionAndFallback(t *testing.T) {
	config := testConfig(t)
	app := newTestApp(t, config)
	provider, err := app.providerFor("acme", &Tenant{}, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if provider == nil {
		t.Fatal("se esperaba el proveedor Gemini por defecto")
	}
	if provider, err := app.providerFor("", nil, nil); err != nil || provider != nil {
		t.Fatalf("empresa desconocida = %v, %v", provider, err)
	}
	if provider, err := app.providerFor("edu", &Tenant{AIProvider: json.RawMessage("null")}, nil); err != nil || provider != nil {
		t.Fatalf("empresa deshabilitada = %v, %v", provider, err)
	}
	if provider, err := app.providerFor("edu", &Tenant{AIProvider: json.RawMessage(`"invalid"`)}, nil); err != nil || provider != nil {
		t.Fatalf("proveedor inválido = %v, %v", provider, err)
	}
	custom, err := app.providerFor("acme", &Tenant{}, map[string]any{
		"chat": map[string]any{"provider": "openai", "base_url": "https://api.example.test/v1", "model": "m"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := custom.(*OpenAICompatible); !ok {
		t.Fatalf("proveedor personalizado = %T", custom)
	}
	if _, err := publicHTTPSURL(context.Background(), "https://127.0.0.1/v1", nil); err == nil {
		t.Fatal("se aceptó una URL privada")
	}
}

type fakeProvider struct {
	ready bool
	reply func(context.Context, []Message, string) (string, error)
}

func (f *fakeProvider) Ready() bool { return f.ready }
func (f *fakeProvider) Reply(ctx context.Context, messages []Message, contextText string) (string, error) {
	return f.reply(ctx, messages, contextText)
}

func TestFallbackUsesNextProvider(t *testing.T) {
	broken := &fakeProvider{ready: true, reply: func(context.Context, []Message, string) (string, error) {
		return "", &ProviderError{Message: "sin cuota"}
	}}
	working := &fakeProvider{ready: true, reply: func(context.Context, []Message, string) (string, error) {
		return "respuesta", nil
	}}
	unconfigured := &fakeProvider{ready: false, reply: func(context.Context, []Message, string) (string, error) {
		t.Fatal("no se debe llamar al proveedor sin configurar")
		return "", nil
	}}
	chain := &Fallback{providers: []Provider{unconfigured, broken, working}}
	if !chain.Ready() {
		t.Fatal("la cadena debería estar lista")
	}
	answer, err := chain.Reply(context.Background(), []Message{{Role: "user", Text: "Hola"}}, "")
	if err != nil || answer != "respuesta" {
		t.Fatalf("respuesta = %q, %v", answer, err)
	}
	if _, err := (&Fallback{providers: []Provider{broken}}).Reply(context.Background(), nil, ""); err == nil {
		t.Fatal("se esperaba el error del proveedor")
	}
	if (&Fallback{providers: []Provider{unconfigured}}).Ready() {
		t.Fatal("la cadena vacía no debería estar lista")
	}
}

func TestSessionCookieTamperAndExpiry(t *testing.T) {
	app := newTestApp(t, testConfig(t))
	session := &Session{User: &User{Sub: "sub", Issuer: "issuer", Expires: time.Now().Add(time.Hour).Unix()}}
	cookie := sessionCookie(t, app, session)
	if !cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.Path != "/airi/" {
		t.Fatalf("atributos de cookie inseguros: %+v", cookie)
	}
	request := requestWithCookie(http.MethodGet, "/airi/", nil, cookie)
	if loaded := app.loadSession(request); loaded.User == nil || loaded.User.Sub != "sub" {
		t.Fatal("la cookie válida no se cargó")
	}
	tampered := *cookie
	tampered.Value = "A" + cookie.Value[1:]
	if loaded := app.loadSession(requestWithCookie(http.MethodGet, "/airi/", nil, &tampered)); loaded.User != nil {
		t.Fatal("se aceptó una cookie manipulada")
	}
	expired := &Session{User: &User{Sub: "sub", Issuer: "issuer", Expires: time.Now().Add(-time.Minute).Unix()}}
	expiredCookie := sessionCookie(t, app, expired)
	if user, _ := app.userForRequest(requestWithCookie(http.MethodGet, "/airi/", nil, expiredCookie), ""); user != nil {
		t.Fatal("se aceptó una sesión caducada")
	}
}

func TestSpeechTicketsBindReplyAndExpire(t *testing.T) {
	tickets := newSpeechTickets("secret")
	base := time.Unix(1_700_000_000, 0)
	tickets.now = func() time.Time { return base }
	digest := sha256Hex("Hola")
	ticket, err := tickets.issue("issuer", "subject", digest)
	if err != nil {
		t.Fatal(err)
	}
	if err := tickets.verify(ticket, "issuer", "subject", digest, 600*time.Second); err != nil {
		t.Fatalf("ticket válido rechazado: %v", err)
	}
	if err := tickets.verify(ticket, "issuer", "subject", sha256Hex("Otro"), 600*time.Second); !errors.Is(err, errTicketMismatch) {
		t.Fatalf("ticket de otra respuesta = %v", err)
	}
	if err := tickets.verify(ticket, "issuer", "otro", digest, 600*time.Second); !errors.Is(err, errTicketMismatch) {
		t.Fatalf("ticket de otro usuario = %v", err)
	}
	tickets.now = func() time.Time { return base.Add(601 * time.Second) }
	if err := tickets.verify(ticket, "issuer", "subject", digest, 600*time.Second); !errors.Is(err, errTicketExpired) {
		t.Fatalf("ticket caducado = %v", err)
	}
}

func TestFileTokensExpireAndKeepIssuer(t *testing.T) {
	store := newFileTokenStore(2)
	now := time.Unix(1_700_000_000, 0)
	store.now = func() time.Time { return now }
	store.put("a", "token-a", now.Add(time.Minute), "issuer-a")
	store.put("b", "token-b", now.Add(time.Minute), "issuer-b")
	store.put("c", "token-c", now.Add(time.Minute), "issuer-c")
	if _, ok := store.get("a"); ok {
		t.Fatal("no se desalojó el token más antiguo")
	}
	entry, ok := store.get("c")
	if !ok || entry.Issuer != "issuer-c" || entry.Token != "token-c" {
		t.Fatalf("token = %+v, %v", entry, ok)
	}
	now = now.Add(2 * time.Minute)
	if _, ok := store.get("b"); ok {
		t.Fatal("se aceptó un token caducado")
	}
}

func TestIndexRedirectsToTenantRealmWithPKCE(t *testing.T) {
	config := testConfig(t)
	writeRegistry(t, config, []map[string]any{{"name": "acme", "display_name": "ACME", "ai_provider": "gemini"}})
	app := newTestApp(t, config)
	recorder := serve(app, httptest.NewRequest(http.MethodGet, "/airi/?tenant=acme", nil))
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
	if query.Get("client_id") != "nexo-assistant" || query.Get("code_challenge_method") != "S256" ||
		query.Get("redirect_uri") != "https://nexo.test:8443/airi/callback" {
		t.Fatalf("query = %v", query)
	}
	cookies := response.Cookies()
	if len(cookies) != 1 || cookies[0].Name != "nexo_assistant" || cookies[0].Path != "/airi/" ||
		!cookies[0].Secure || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteLaxMode {
		t.Fatalf("cookie = %+v", cookies)
	}
	if response.Header.Get("Cache-Control") != "no-store" ||
		!strings.Contains(response.Header.Get("Content-Security-Policy"), "default-src 'self'") {
		t.Fatal("faltan cabeceras privadas")
	}
	recorder = serve(app, httptest.NewRequest(http.MethodGet, "/airi/callback?state=invalid", nil))
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("callback inválido = %d", recorder.Code)
	}
}

func TestDisabledAndCrossTenantRequestsDoNotReachProvider(t *testing.T) {
	config := testConfig(t)
	writeRegistry(t, config, []map[string]any{
		{"name": "acme", "ai_provider": "gemini"},
		{"name": "edu", "ai_provider": nil},
	})
	app := newTestApp(t, config)
	eduCookie := userCookie(t, app, "edu", false, true)
	recorder := serve(app, requestWithCookie(http.MethodGet, "/airi/?tenant=edu", nil, eduCookie))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), "deshabilitado") {
		t.Fatalf("index edu = %d %s", recorder.Code, recorder.Body.String())
	}
	body := `{"messages":[{"role":"user","text":"Hola"}]}`
	recorder = serve(app, jsonRequest(http.MethodPost, "/airi/api/edu/chat", config.NexoURL, body, eduCookie))
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("chat edu = %d", recorder.Code)
	}
	acmeCookie := userCookie(t, app, "acme", false, true)
	recorder = serve(app, jsonRequest(http.MethodPost, "/airi/api/acme/chat", config.NexoURL, body, eduCookie))
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("chat cruzado = %d", recorder.Code)
	}
	recorder = serve(app, jsonRequest(http.MethodPost, "/airi/api/acme/chat", "https://otro.test", body, acmeCookie))
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("origen inválido = %d", recorder.Code)
	}
}

func TestChatRequiresGrantAndReadyProvider(t *testing.T) {
	config := testConfig(t)
	writeRegistry(t, config, []map[string]any{{"name": "acme", "ai_provider": "gemini"}})
	app := newTestApp(t, config)
	body := `{"messages":[{"role":"user","text":"Hola"}]}`
	noGrant := userCookie(t, app, "acme", false, false)
	recorder := serve(app, jsonRequest(http.MethodPost, "/airi/api/acme/chat", config.NexoURL, body, noGrant))
	if recorder.Code != http.StatusForbidden || !strings.Contains(recorder.Body.String(), "no te ha dado acceso") {
		t.Fatalf("sin acceso = %d %s", recorder.Code, recorder.Body.String())
	}
	granted := userCookie(t, app, "acme", false, true)
	recorder = serve(app, jsonRequest(http.MethodPost, "/airi/api/acme/chat", config.NexoURL, body, granted))
	if recorder.Code != http.StatusServiceUnavailable || !strings.Contains(recorder.Body.String(), "no está configurado") {
		t.Fatalf("proveedor sin clave = %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestChatSpeechAndAdminAccess(t *testing.T) {
	app, _ := customProviderApp(t, "Hola desde Nexo.")
	app.pocketClient = &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"audio/wav"}},
			Body:       io.NopCloser(strings.NewReader("RIFF")),
		}, nil
	})}
	cookie := userCookie(t, app, "acme", true, false)
	body := `{"messages":[{"role":"user","text":"Hola"}]}`
	recorder := serve(app, jsonRequest(http.MethodPost, "/airi/api/acme/chat", app.config.NexoURL, body, cookie))
	if recorder.Code != http.StatusOK {
		t.Fatalf("chat = %d %s", recorder.Code, recorder.Body.String())
	}
	var answer map[string]string
	if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if answer["text"] != "Hola desde Nexo." || answer["speech_ticket"] == "" {
		t.Fatalf("respuesta = %v", answer)
	}
	recorder = serve(app, jsonRequest(http.MethodPost, "/airi/api/acme/speech", app.config.NexoURL,
		`{"text":"Otro","ticket":"`+answer["speech_ticket"]+`"}`, cookie))
	if recorder.Code != http.StatusForbidden || !strings.Contains(recorder.Body.String(), "no corresponde") {
		t.Fatalf("ticket distinto = %d %s", recorder.Code, recorder.Body.String())
	}
	recorder = serve(app, jsonRequest(http.MethodPost, "/airi/api/acme/speech", app.config.NexoURL,
		`{"text":"Hola desde Nexo.","ticket":"`+answer["speech_ticket"]+`"}`, cookie))
	if recorder.Code != http.StatusOK || recorder.Header().Get("Content-Type") != "audio/wav" || recorder.Body.String() != "RIFF" {
		t.Fatalf("voz = %d %s %q", recorder.Code, recorder.Header().Get("Content-Type"), recorder.Body.String())
	}
}

func TestChatValidationAndProviderFailure(t *testing.T) {
	app, _ := customProviderApp(t, "respuesta")
	cookie := userCookie(t, app, "acme", false, true)
	cases := []string{
		`{"messages":[]}`,
		`{"messages":[{"role":"user","text":""}]}`,
		`{"messages":[{"role":"user","text":"Hola"},{"role":"assistant","text":"Hola"}]}`,
		`{"messages":[{"role":"assistant","text":"Hola"}]}`,
	}
	for _, body := range cases {
		recorder := serve(app, jsonRequest(http.MethodPost, "/airi/api/acme/chat", app.config.NexoURL, body, cookie))
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("body %s = %d", body, recorder.Code)
		}
	}
	app.providerClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return jsonResponse(http.StatusInternalServerError, `{}`), nil
	})}
	recorder := serve(app, jsonRequest(http.MethodPost, "/airi/api/acme/chat", app.config.NexoURL,
		`{"messages":[{"role":"user","text":"Hola"}]}`, cookie))
	if recorder.Code != http.StatusBadGateway || !strings.Contains(recorder.Body.String(), "no pudo generar") {
		t.Fatalf("fallo del proveedor = %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestStageChatStreamsOpenAICompatibleChunks(t *testing.T) {
	app, captured := customProviderApp(t, "Hola desde Nexo.")
	cookie := userCookie(t, app, "acme", false, true)
	body := `{"stream":true,"messages":[{"role":"system","content":"Contexto"},{"role":"user","content":[{"type":"text","text":"Hola"}]}]}`
	recorder := serve(app, jsonRequest(http.MethodPost, "/airi/api/acme/v1/chat/completions", app.config.NexoURL, body, cookie))
	if recorder.Code != http.StatusOK {
		t.Fatalf("stream = %d %s", recorder.Code, recorder.Body.String())
	}
	if !strings.HasPrefix(recorder.Header().Get("Content-Type"), "text/event-stream") ||
		recorder.Header().Get("X-Accel-Buffering") != "no" {
		t.Fatalf("cabeceras SSE = %v", recorder.Header())
	}
	text := recorder.Body.String()
	if !strings.Contains(text, "Hola desde Nexo.") || !strings.HasSuffix(text, "data: [DONE]\n\n") {
		t.Fatalf("cuerpo SSE = %q", text)
	}
	messages, _ := (*captured)["messages"].([]any)
	if len(messages) != 2 {
		t.Fatalf("mensajes enviados = %v", *captured)
	}
	first, _ := messages[0].(map[string]any)
	second, _ := messages[1].(map[string]any)
	if first["role"] != "system" || second["role"] != "user" || second["content"] != "Hola" {
		t.Fatalf("mensajes = %v", messages)
	}
	recorder = serve(app, jsonRequest(http.MethodPost, "/airi/api/acme/v1/chat/completions", app.config.NexoURL,
		`{"messages":[{"role":"user","content":"Hola"}]}`, cookie))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"object":"chat.completion"`) {
		t.Fatalf("respuesta no stream = %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestStageSpeechAndModels(t *testing.T) {
	app, _ := customProviderApp(t, "respuesta")
	var speechBody map[string]any
	app.pocketClient = &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(io.LimitReader(request.Body, 1<<20))
		_ = json.Unmarshal(raw, &speechBody)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"audio/wav"}},
			Body:       io.NopCloser(strings.NewReader("RIFF")),
		}, nil
	})}
	cookie := userCookie(t, app, "acme", false, true)
	recorder := serve(app, jsonRequest(http.MethodPost, "/airi/api/acme/v1/audio/speech", app.config.NexoURL,
		`{"input":" Hola ","voice":"lola"}`, cookie))
	if recorder.Code != http.StatusOK || recorder.Body.String() != "RIFF" {
		t.Fatalf("voz = %d %q", recorder.Code, recorder.Body.String())
	}
	if speechBody["text"] != "Hola" {
		t.Fatalf("cuerpo TTS = %v", speechBody)
	}
	recorder = serve(app, requestWithCookie(http.MethodGet, "/airi/api/acme/v1/models", nil, cookie))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), "modelo-prueba") ||
		!strings.Contains(recorder.Body.String(), "pocket-tts") {
		t.Fatalf("modelos = %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestStageInjectionCSPAndAssets(t *testing.T) {
	app, _ := customProviderApp(t, "respuesta")
	stage := app.config.StageDir
	if err := os.MkdirAll(stage, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "index.html"), []byte("<head><script>boot()</script></head>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "app.js"), []byte("console.log(1)"), 0o644); err != nil {
		t.Fatal(err)
	}
	cookie := userCookie(t, app, "acme", true, false)
	recorder := serve(app, requestWithCookie(http.MethodGet, "/airi/stage/?tenant=acme", nil, cookie))
	if recorder.Code != http.StatusOK {
		t.Fatalf("stage = %d %s", recorder.Code, recorder.Body.String())
	}
	body := recorder.Body.String()
	if !strings.Contains(body, `name="nexo-profile"`) || !strings.Contains(body, `name="nexo-admin" content="true"`) {
		t.Fatalf("inyección = %s", body)
	}
	sum := sha256.Sum256([]byte("boot()"))
	expectedHash := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	if !strings.Contains(recorder.Header().Get("Content-Security-Policy"), expectedHash) ||
		recorder.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("CSP = %s", recorder.Header().Get("Content-Security-Policy"))
	}
	recorder = serve(app, requestWithCookie(http.MethodGet, "/airi/stage/index.html", nil, cookie))
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("index.html directo = %d", recorder.Code)
	}
	recorder = serve(app, requestWithCookie(http.MethodGet, "/airi/stage/app.js", nil, cookie))
	if recorder.Code != http.StatusOK || recorder.Body.String() != "console.log(1)" {
		t.Fatalf("asset = %d %q", recorder.Code, recorder.Body.String())
	}
	recorder = serve(app, httptest.NewRequest(http.MethodGet, "/airi/assets/app.js", nil))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), "fetch(") {
		t.Fatalf("asset embebido = %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestSettingsValidationAndKeyPlaceholder(t *testing.T) {
	config := testConfig(t)
	writeRegistry(t, config, []map[string]any{
		{"name": "acme", "ai_provider": "gemini"},
		{"name": "edu", "ai_provider": nil},
	})
	app := newTestApp(t, config)
	admin := userCookie(t, app, "acme", true, true)
	recorder := serve(app, requestWithCookie(http.MethodGet, "/airi/api/edu/settings", nil, admin))
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("empresa deshabilitada = %d", recorder.Code)
	}
	recorder = serve(app, requestWithCookie(http.MethodGet, "/airi/api/acme/settings", nil, userCookie(t, app, "acme", false, true)))
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("no admin = %d", recorder.Code)
	}
	put := func(body, origin string) *httptest.ResponseRecorder {
		return serve(app, jsonRequest(http.MethodPut, "/airi/api/acme/settings", origin, body, admin))
	}
	recorder = put(`{"chat":{"base_url":"https://api.example.test/v1","model":"modelo","api_key":"secreta"}}`, config.NexoURL)
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"api_key_set":true`) {
		t.Fatalf("guardar = %d %s", recorder.Code, recorder.Body.String())
	}
	recorder = put(`{"chat":{"base_url":"https://api.example.test/v1","model":"modelo","api_key":"nexo-session"}}`, config.NexoURL)
	if recorder.Code != http.StatusOK {
		t.Fatalf("marcador = %d %s", recorder.Code, recorder.Body.String())
	}
	saved := app.loadConfig("acme")
	chat, _ := saved["chat"].(map[string]any)
	if chat["api_key"] != "secreta" {
		t.Fatalf("clave preservada = %v", chat["api_key"])
	}
	app.lookupIP = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("10.0.0.1")}, nil
	}
	recorder = put(`{"chat":{"base_url":"https://10.0.0.1/v1","model":"modelo"}}`, config.NexoURL)
	if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), "público") {
		t.Fatalf("SSRF = %d %s", recorder.Code, recorder.Body.String())
	}
	app.lookupIP = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}
	recorder = put(`{"chat":{"base_url":"https://api.example.test/v1","model":"modelo"}}`, "https://otro.test")
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("origen = %d", recorder.Code)
	}
	recorder = put(`{"chat":{"reset":true}}`, config.NexoURL)
	if recorder.Code != http.StatusOK {
		t.Fatalf("reset = %d %s", recorder.Code, recorder.Body.String())
	}
	if _, ok := app.loadConfig("acme")["chat"]; ok {
		t.Fatal("el reset no eliminó la configuración")
	}
}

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
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString([]byte{1, 0, 1}),
		}}})
	}))
	defer jwksServer.Close()
	app := newTestApp(t, testConfig(t))
	app.jwks = newJWKSCache(jwksServer.Client())
	oidc := &OIDCConfig{Issuer: "https://issuer.test", ClientID: "nexo-assistant", JWKSURL: jwksServer.URL}
	now := time.Now()
	makeToken := func(claims jwt.MapClaims, signingKey *rsa.PrivateKey) string {
		token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
		token.Header["kid"] = "kid-1"
		raw, signErr := token.SignedString(signingKey)
		if signErr != nil {
			t.Fatal(signErr)
		}
		return raw
	}
	base := jwt.MapClaims{
		"iss": oidc.Issuer, "aud": oidc.ClientID, "azp": oidc.ClientID, "sub": "user",
		"nonce": "nonce", "iat": now.Unix(), "exp": now.Add(time.Minute).Unix(),
	}
	if _, err := app.verifyIDToken(context.Background(), makeToken(base, key), oidc, "nonce"); err != nil {
		t.Fatalf("token válido rechazado: %v", err)
	}
	for name, mutate := range map[string]func(jwt.MapClaims){
		"issuer":   func(c jwt.MapClaims) { c["iss"] = "https://otro.test" },
		"audience": func(c jwt.MapClaims) { c["aud"] = "otro" },
		"azp":      func(c jwt.MapClaims) { c["azp"] = "otro" },
		"nonce":    func(c jwt.MapClaims) { c["nonce"] = "otro" },
		"expired":  func(c jwt.MapClaims) { c["exp"] = now.Add(-time.Minute).Unix() },
		"no-iat":   func(c jwt.MapClaims) { delete(c, "iat") },
		"no-sub":   func(c jwt.MapClaims) { delete(c, "sub") },
	} {
		claims := jwt.MapClaims{}
		for key, value := range base {
			claims[key] = value
		}
		mutate(claims)
		if _, err := app.verifyIDToken(context.Background(), makeToken(claims, key), oidc, "nonce"); err == nil {
			t.Fatalf("se aceptó token con %s inválido", name)
		}
	}
	if _, err := app.verifyIDToken(context.Background(), makeToken(base, otherKey), oidc, "nonce"); err == nil {
		t.Fatal("se aceptó una firma inválida")
	}
}

func TestSSRFRejectsPrivateAndRebinding(t *testing.T) {
	private := func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("10.0.0.1")}, nil
	}
	if _, err := publicHTTPSURL(context.Background(), "https://internal.example.test", private); !errors.Is(err, errPrivateEndpoint) {
		t.Fatalf("IP privada = %v", err)
	}
	mixed := func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("127.0.0.1")}, nil
	}
	if _, err := publicHTTPSURL(context.Background(), "https://mixed.example.test", mixed); !errors.Is(err, errPrivateEndpoint) {
		t.Fatalf("DNS rebinding = %v", err)
	}
	dialer := &safeDialer{lookup: private, dialer: net.Dialer{}}
	if _, err := dialer.DialContext(context.Background(), "tcp", "internal.example.test:443"); !errors.Is(err, errPrivateEndpoint) {
		t.Fatalf("dialer privado = %v", err)
	}
	if err := noRedirect(nil, nil); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("redirect = %v", err)
	}
}

func TestNextcloudExtractionAndFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/ocs/v2.php/cloud/user":
			_, _ = io.WriteString(w, `{"ocs":{"data":{"id":"alice"}}}`)
		case r.URL.Path == "/ocs/v2.php/search/providers/files/search":
			_, _ = io.WriteString(w, `{"ocs":{"data":{"entries":[{"title":"nota.txt","attributes":{"path":"/Docs/nota.txt"}}]}}}`)
		case r.URL.Path == "/remote.php/dav/files/alice/Docs/nota.txt":
			_, _ = io.WriteString(w, "Hola desde Nextcloud")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := newNextcloud(server.URL, "")
	contextText := client.ContextFor(context.Background(), "token", "resumen de la nota")
	if !strings.Contains(contextText, "--- Archivo: /Docs/nota.txt ---") || !strings.Contains(contextText, "Hola desde Nextcloud") {
		t.Fatalf("contexto = %q", contextText)
	}
	if got := client.ContextFor(context.Background(), "", "nota"); got != "" {
		t.Fatalf("sin token = %q", got)
	}
	downClient := newNextcloud("http://127.0.0.1:1", "")
	if got := downClient.ContextFor(context.Background(), "token", "nota"); got != "" {
		t.Fatalf("Nextcloud caído = %q", got)
	}
}

func TestDocumentExtraction(t *testing.T) {
	text, err := extractText(context.Background(), "nota.txt", []byte("Hola"))
	if err != nil || text != "Hola" {
		t.Fatalf("TXT = %q, %v", text, err)
	}
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	entry, err := archive.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte("<w:p>Hola</w:p><w:p>Mundo</w:p>")); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	text, err = extractText(context.Background(), "nota.docx", buffer.Bytes())
	if err != nil || !strings.Contains(text, "Hola") || !strings.Contains(text, "Mundo") {
		t.Fatalf("DOCX = %q, %v", text, err)
	}
	if _, err := extractText(context.Background(), "nota.exe", []byte("x")); err == nil {
		t.Fatal("se aceptó un formato no soportado")
	}
	if !safeNextcloudPath("/Docs/nota.txt") || safeNextcloudPath("/Docs/../secreto") {
		t.Fatal("validación de rutas de Nextcloud incorrecta")
	}
}

func buildPDF(text string) []byte {
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 200] /Contents 4 0 R " +
			"/Resources << /Font << /F1 5 0 R >> >> >>",
		"<< /Length 52 >>\nstream\nBT /F1 18 Tf 20 100 Td (" + text + ") Tj ET\nendstream",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	var buffer bytes.Buffer
	buffer.WriteString("%PDF-1.4\n")
	offsets := make([]int, 0, len(objects))
	for index, object := range objects {
		offsets = append(offsets, buffer.Len())
		buffer.WriteString(fmt.Sprintf("%d 0 obj\n%s\nendobj\n", index+1, object))
	}
	xref := buffer.Len()
	buffer.WriteString(fmt.Sprintf("xref\n0 %d\n", len(objects)+1))
	buffer.WriteString("0000000000 65535 f \n")
	for _, offset := range offsets {
		buffer.WriteString(fmt.Sprintf("%010d 00000 n \n", offset))
	}
	buffer.WriteString(fmt.Sprintf("trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n",
		len(objects)+1, xref))
	return buffer.Bytes()
}

func TestPDFExtraction(t *testing.T) {
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext no está disponible en este entorno")
	}
	text, err := extractText(context.Background(), "nota.pdf", buildPDF("Hola PDF"))
	if err != nil {
		t.Fatalf("PDF = %v", err)
	}
	if !strings.Contains(text, "Hola PDF") {
		t.Fatalf("PDF = %q", text)
	}
}

func TestNextcloudLimits(t *testing.T) {
	long := strings.Repeat("a", maxChars+500)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/ocs/v2.php/cloud/user":
			_, _ = io.WriteString(w, `{"ocs":{"data":{"id":"alice"}}}`)
		case r.URL.Path == "/ocs/v2.php/search/providers/files/search":
			entries := make([]map[string]any, 0, 5)
			for index := 1; index <= 5; index++ {
				name := fmt.Sprintf("nota%d.txt", index)
				entries = append(entries, map[string]any{
					"title": name,
					"attributes": map[string]any{
						"path": "/Docs/" + name,
					},
				})
			}
			raw, _ := json.Marshal(map[string]any{"ocs": map[string]any{"data": map[string]any{"entries": entries}}})
			_, _ = w.Write(raw)
		case strings.HasPrefix(r.URL.Path, "/remote.php/dav/files/alice/Docs/"):
			_, _ = io.WriteString(w, long)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := newNextcloud(server.URL, "")
	contextText := client.ContextFor(context.Background(), "token", "facturación del cliente")
	if strings.Count(contextText, "--- Archivo:") != maxFiles {
		t.Fatalf("no se limitaron los archivos: %d", strings.Count(contextText, "--- Archivo:"))
	}
	if utf8.RuneCountInString(contextText) > maxChars*maxFiles+200 {
		t.Fatalf("no se truncó el texto: %d caracteres", utf8.RuneCountInString(contextText))
	}
}

func TestChatCancellationPropagates(t *testing.T) {
	app, _ := customProviderApp(t, "respuesta")
	ctx, cancel := context.WithCancel(context.Background())
	app.providerClient = &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		<-request.Context().Done()
		return nil, request.Context().Err()
	})}
	cookie := userCookie(t, app, "acme", false, true)
	request := jsonRequest(http.MethodPost, "/airi/api/acme/chat", app.config.NexoURL,
		`{"messages":[{"role":"user","text":"Hola"}]}`, cookie)
	request = request.WithContext(ctx)
	cancel()
	recorder := serve(app, request)
	if recorder.Code != http.StatusBadGateway {
		t.Fatalf("chat cancelado = %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestKeywords(t *testing.T) {
	words := keywords("¿Dónde está el resumen del documento de Nextcloud sobre facturación?")
	if len(words) == 0 || len(words) > 3 {
		t.Fatalf("palabras = %v", words)
	}
	for _, word := range words {
		if stopwords[word] {
			t.Fatalf("se conservó una palabra vacía: %v", words)
		}
	}
}

func TestCleanFileName(t *testing.T) {
	good := map[string]string{
		"":                      "Respuesta del asistente.md",
		"Resumen":               "Resumen.md",
		"  Acta de reunión 2  ": "Acta de reunión 2.md",
		"notas.TXT":             "notas.txt",
		"plan-semanal_v2.md":    "plan-semanal_v2.md",
	}
	for input, want := range good {
		if got, ok := cleanFileName(input); !ok || got != want {
			t.Errorf("cleanFileName(%q) = %q, %v; quiero %q", input, got, ok, want)
		}
	}
	for _, input := range []string{"../secreto", "a/b", ".oculto", "x.exe", "a.b.md", "nombre\x00", strings.Repeat("a", 81)} {
		if got, ok := cleanFileName(input); ok {
			t.Errorf("cleanFileName(%q) aceptó %q", input, got)
		}
	}
}

func TestSaveSharedWritesAsServiceAccountAndShares(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	existing := map[string]bool{"/remote.php/dav/files/acme.asistente-ia/Asistente%20IA/Resumen.md": true}
	var shareForm url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		user, pass, _ := r.BasicAuth()
		if user != "acme.asistente-ia" || pass != "clave-servicio" {
			t.Errorf("credenciales inesperadas: %q %q", user, pass)
		}
		calls = append(calls, r.Method+" "+r.URL.EscapedPath())
		switch {
		case r.Method == "MKCOL":
			w.WriteHeader(http.StatusMethodNotAllowed)
		case r.Method == http.MethodPut:
			if r.Header.Get("If-None-Match") != "*" {
				t.Error("el PUT debe llevar If-None-Match: * para no pisar archivos")
			}
			if existing[r.URL.EscapedPath()] {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			raw, _ := io.ReadAll(r.Body)
			if string(raw) != "contenido" {
				t.Errorf("cuerpo = %q", raw)
			}
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodPost && r.URL.Path == "/ocs/v2.php/apps/files_sharing/api/v1/shares":
			_ = r.ParseForm()
			shareForm = r.PostForm
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := newNextcloud(server.URL, "")
	client.filesPassword = "clave-servicio"
	name, err := client.SaveShared(context.Background(), "acme", "acme.ana", "Resumen.md", "contenido")
	if err != nil {
		t.Fatal(err)
	}
	if name != "Resumen (2).md" {
		t.Fatalf("nombre final = %q; no debe pisar el existente", name)
	}
	if shareForm.Get("path") != "/Asistente IA/Resumen (2).md" || shareForm.Get("shareWith") != "acme.ana" ||
		shareForm.Get("shareType") != "0" || shareForm.Get("permissions") != "3" {
		t.Fatalf("compartido = %v", shareForm)
	}
	sin := newNextcloud(server.URL, "")
	if _, err := sin.SaveShared(context.Background(), "acme", "acme.ana", "x.md", "y"); err == nil {
		t.Fatal("sin clave de servicio no debe escribir")
	}
}

type recordingWriter struct {
	tenant, recipient, name, content string
	calls                            int
	edits                            []string
	editErr                          error
}

func (w *recordingWriter) SaveShared(_ context.Context, tenant, recipient, name, content string) (string, error) {
	w.calls++
	w.tenant, w.recipient, w.name, w.content = tenant, recipient, name, content
	return name, nil
}

func (w *recordingWriter) EditShared(_ context.Context, tenant, remotePath, find, replace string) error {
	w.edits = append(w.edits, tenant+"|"+remotePath+"|"+find+"|"+replace)
	return w.editErr
}

func TestSaveFileEndpoint(t *testing.T) {
	app, _ := customProviderApp(t, "Hola desde Nexo.")
	cookieFor := func(username string) *http.Cookie {
		return sessionCookie(t, app, &Session{User: &User{
			Sub: "test-user", Username: username, Issuer: app.issuer("acme"),
			Expires: time.Now().Add(time.Hour).Unix(), Assistant: true,
		}})
	}
	chatBody := `{"messages":[{"role":"user","text":"Hola"}]}`
	post := func(cookie *http.Cookie, path, body string) *httptest.ResponseRecorder {
		return serve(app, jsonRequest(http.MethodPost, "/airi/api/acme/"+path, app.config.NexoURL, body, cookie))
	}
	ask := func(cookie *http.Cookie) map[string]string {
		recorder := post(cookie, "chat", chatBody)
		if recorder.Code != http.StatusOK {
			t.Fatalf("chat = %d %s", recorder.Code, recorder.Body.String())
		}
		var answer map[string]string
		if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil {
			t.Fatal(err)
		}
		return answer
	}
	ana := cookieFor("acme.ana")

	// Sin cuenta de servicio configurada: no se ofrece guardar y el endpoint responde 503.
	if ask(ana)["can_save"] != "" {
		t.Fatal("sin cuenta de servicio no debe ofrecerse guardar")
	}
	answer := ask(ana)
	save := func(cookie *http.Cookie, text, name string) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(map[string]string{"text": text, "ticket": answer["speech_ticket"], "name": name})
		return post(cookie, "save", string(raw))
	}
	if got := save(ana, answer["text"], "Resumen"); got.Code != http.StatusServiceUnavailable {
		t.Fatalf("sin escritor = %d", got.Code)
	}

	writer := &recordingWriter{}
	app.fileWriter = writer
	if ask(ana)["can_save"] != "1" {
		t.Fatal("con cuenta de servicio y usuario de la empresa debe ofrecerse guardar")
	}
	if ask(cookieFor("otra.ana"))["can_save"] != "" || ask(cookieFor(""))["can_save"] != "" {
		t.Fatal("no se ofrece guardar a usuarios de otra empresa ni a sesiones sin usuario")
	}
	answer = ask(ana)

	if got := save(ana, "Texto inventado por el cliente", "Resumen"); got.Code != http.StatusForbidden || writer.calls != 0 {
		t.Fatalf("texto que no generó el asistente = %d, llamadas %d", got.Code, writer.calls)
	}
	if got := save(cookieFor("otra.ana"), answer["text"], "Resumen"); got.Code != http.StatusForbidden || writer.calls != 0 {
		t.Fatalf("usuario de otra empresa = %d, llamadas %d", got.Code, writer.calls)
	}
	if got := save(cookieFor(""), answer["text"], "Resumen"); got.Code != http.StatusForbidden || writer.calls != 0 {
		t.Fatalf("sesión sin usuario = %d", got.Code)
	}
	if got := save(ana, answer["text"], "../secreto"); got.Code != http.StatusBadRequest || writer.calls != 0 {
		t.Fatalf("nombre inválido = %d", got.Code)
	}
	got := save(ana, answer["text"], "Resumen")
	if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"name":"Resumen.md"`) {
		t.Fatalf("guardar = %d %s", got.Code, got.Body.String())
	}
	if writer.tenant != "acme" || writer.recipient != "acme.ana" || writer.content != "Hola desde Nexo." || writer.calls != 1 {
		t.Fatalf("escritor = %+v", writer)
	}
}

func TestExtractAction(t *testing.T) {
	text, action := extractAction("Oli, te preparo el resumen. " + actionStart + ` {"accion":"crear","nombre":"Resumen","contenido":"# Hola\nTexto"} ` + actionEnd)
	if text != "Oli, te preparo el resumen." || action == nil || action.Action != actionCreate ||
		action.Name != "Resumen.md" || action.Content != "# Hola\nTexto" {
		t.Fatalf("crear = %q %+v", text, action)
	}
	_, action = extractAction(actionStart + `{"accion":"editar","nombre":"Asistente IA/Plan.md","buscar":"viejo","reemplazar":"nuevo"}` + actionEnd)
	if action == nil || action.Action != actionEdit || action.Name != "Asistente IA/Plan.md" || action.Find != "viejo" {
		t.Fatalf("editar = %+v", action)
	}
	invalid := []string{
		actionStart + `{"accion":"borrar","nombre":"a.md"}` + actionEnd,
		actionStart + `{"accion":"crear","nombre":"../a.md","contenido":"x"}` + actionEnd,
		actionStart + `{"accion":"crear","nombre":"a.md","contenido":"x","extra":1}` + actionEnd,
		actionStart + `{"accion":"editar","nombre":"a.md","buscar":""}` + actionEnd,
		actionStart + `{"accion":"editar","nombre":"a/b/c.md","buscar":"x"}` + actionEnd,
		actionStart + `{"accion":"editar","nombre":"programa.sh","buscar":"x"}` + actionEnd,
		actionStart + `{"accion":"crear","nombre":"a.md","conte`, // cortado por el límite del modelo
	}
	for _, answer := range invalid {
		text, action := extractAction("Hecho. " + answer)
		if action != nil || strings.Contains(text, "nexo-archivo") || text != "Hecho." {
			t.Errorf("%q => %q %+v", answer, text, action)
		}
	}
	if text, action := extractAction("Solo texto."); text != "Solo texto." || action != nil {
		t.Fatalf("sin bloque = %q %+v", text, action)
	}
}

func TestEditSharedReplacesOnceWithIfMatch(t *testing.T) {
	var mu sync.Mutex
	content := "Plan\nmeta: viejo\nfin\n"
	var putBody, ifMatch string
	changed, locked := false, false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if user, pass, _ := r.BasicAuth(); user != "acme.asistente-ia" || pass != "clave-servicio" {
			t.Errorf("credenciales %q %q", user, pass)
		}
		switch {
		case r.URL.EscapedPath() == "/remote.php/dav/files/acme.asistente-ia/Plan.md" && r.Method == http.MethodGet:
			w.Header().Set("ETag", `"v1"`)
			_, _ = io.WriteString(w, content)
		case r.URL.EscapedPath() == "/remote.php/dav/files/acme.asistente-ia/Plan.md" && r.Method == http.MethodPut:
			ifMatch = r.Header.Get("If-Match")
			raw, _ := io.ReadAll(r.Body)
			putBody = string(raw)
			if locked {
				w.WriteHeader(http.StatusLocked)
				return
			}
			if changed {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case r.URL.EscapedPath() == "/remote.php/dav/files/acme.asistente-ia/Doble.md":
			_, _ = io.WriteString(w, "a a")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := newNextcloud(server.URL, "")
	client.filesPassword = "clave-servicio"
	ctx := context.Background()
	if err := client.EditShared(ctx, "acme", "Plan.md", "viejo", "nuevo"); err != nil {
		t.Fatal(err)
	}
	if putBody != "Plan\nmeta: nuevo\nfin\n" || ifMatch != `"v1"` {
		t.Fatalf("PUT = %q If-Match %q", putBody, ifMatch)
	}
	if err := client.EditShared(ctx, "acme", "Plan.md", "no existe", "x"); !errors.Is(err, errEditNoMatch) {
		t.Fatalf("sin coincidencia = %v", err)
	}
	if err := client.EditShared(ctx, "acme", "Doble.md", "a", "b"); !errors.Is(err, errEditAmbiguous) {
		t.Fatalf("ambiguo = %v", err)
	}
	if err := client.EditShared(ctx, "acme", "Otro.md", "a", "b"); !errors.Is(err, errEditNotFound) {
		t.Fatalf("sin archivo = %v", err)
	}
	changed = true
	if err := client.EditShared(ctx, "acme", "Plan.md", "viejo", "nuevo"); !errors.Is(err, errEditChanged) {
		t.Fatalf("cambió = %v", err)
	}
	locked = true
	if err := client.EditShared(ctx, "acme", "Plan.md", "viejo", "nuevo"); !errors.Is(err, errEditLocked) {
		t.Fatalf("bloqueado = %v", err)
	}
}

func TestAnthropicProviderAndActionFlow(t *testing.T) {
	config := testConfig(t)
	config.AnthropicKey = "clave-anthropic"
	config.AnthropicModel = "claude-sonnet-5-5"
	config.AnthropicVersion = "2026-10-21"
	writeRegistry(t, config, []map[string]any{{"name": "acme", "ai_provider": "anthropic"}})
	app := newTestApp(t, config)
	var captured map[string]any
	var headers http.Header
	reply := "Oli, ahí va. " + actionStart + ` {"accion":"crear","nombre":"Acta","contenido":"# Acta\nPunto 1"} ` + actionEnd
	app.providerClient = &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		if request.URL.String() != anthropicURL {
			t.Errorf("URL = %s", request.URL)
		}
		headers = request.Header.Clone()
		raw, _ := io.ReadAll(request.Body)
		_ = json.Unmarshal(raw, &captured)
		body, _ := json.Marshal(map[string]any{"content": []map[string]string{{"type": "text", "text": reply}}})
		return jsonResponse(http.StatusOK, string(body)), nil
	})}
	writer := &recordingWriter{}
	app.fileWriter = writer
	cookie := sessionCookie(t, app, &Session{User: &User{
		Sub: "u", Username: "acme.ana", Issuer: app.issuer("acme"),
		Expires: time.Now().Add(time.Hour).Unix(), Assistant: true,
	}})
	post := func(path, body string) *httptest.ResponseRecorder {
		return serve(app, jsonRequest(http.MethodPost, "/airi/api/acme/"+path, app.config.NexoURL, body, cookie))
	}
	recorder := post("chat", `{"messages":[{"role":"user","text":"Crea un acta"}]}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("chat = %d %s", recorder.Code, recorder.Body.String())
	}
	if headers.Get("x-api-key") != "clave-anthropic" || headers.Get("anthropic-version") != "2026-10-21" || captured["model"] != "claude-sonnet-5-5" {
		t.Fatalf("petición a Anthropic: %v %v", headers, captured)
	}
	if system, _ := captured["system"].(string); !strings.Contains(system, actionStart) {
		t.Fatal("el asistente debe recibir las instrucciones de archivos")
	}
	var answer map[string]string
	if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if answer["text"] != "Oli, ahí va." || answer["action"] == "" || answer["action_ticket"] == "" {
		t.Fatalf("respuesta = %v", answer)
	}
	apply := func(action, ticket string) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(map[string]string{"action": action, "ticket": ticket})
		return post("apply", string(raw))
	}
	// Una acción alterada o con el ticket del audio no se ejecuta.
	altered := strings.Replace(answer["action"], "Punto 1", "Punto 2", 1)
	if got := apply(altered, answer["action_ticket"]); got.Code != http.StatusForbidden || writer.calls != 0 {
		t.Fatalf("acción alterada = %d", got.Code)
	}
	if got := apply(answer["action"], answer["speech_ticket"]); got.Code != http.StatusForbidden || writer.calls != 0 {
		t.Fatalf("ticket de audio = %d", got.Code)
	}
	got := apply(answer["action"], answer["action_ticket"])
	if got.Code != http.StatusOK || writer.calls != 1 || writer.name != "Acta.md" || writer.recipient != "acme.ana" || writer.content != "# Acta\nPunto 1" {
		t.Fatalf("aplicar = %d %s %+v", got.Code, got.Body.String(), writer)
	}

	// Edición: se pasa tal cual a la cuenta de servicio y los errores se traducen.
	reply = actionStart + `{"accion":"editar","nombre":"Informe.md","buscar":"enero","reemplazar":"febrero"}` + actionEnd
	recorder = post("chat", `{"messages":[{"role":"user","text":"Cambia enero por febrero en Informe.md"}]}`)
	if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if answer["action"] == "" || answer["text"] == "" {
		t.Fatalf("editar = %v", answer)
	}
	if got := apply(answer["action"], answer["action_ticket"]); got.Code != http.StatusOK ||
		len(writer.edits) != 1 || writer.edits[0] != "acme|Informe.md|enero|febrero" {
		t.Fatalf("editar = %d %v", got.Code, writer.edits)
	}
	for err, status := range map[error]int{
		errEditNotFound: http.StatusNotFound, errEditNoMatch: http.StatusConflict,
		errEditAmbiguous: http.StatusConflict, errEditChanged: http.StatusConflict, errEditLocked: http.StatusLocked,
	} {
		writer.editErr = err
		if got := apply(answer["action"], answer["action_ticket"]); got.Code != status {
			t.Errorf("%v => %d, quiero %d", err, got.Code, status)
		}
	}

	// Sin cuenta de servicio no se ofrecen acciones aunque el modelo las proponga.
	app.fileWriter = nil
	recorder = post("chat", `{"messages":[{"role":"user","text":"Hola"}]}`)
	var plain map[string]string
	_ = json.Unmarshal(recorder.Body.Bytes(), &plain)
	if plain["action"] != "" || plain["can_save"] != "" || strings.Contains(recorder.Body.String(), "nexo-archivo") {
		t.Fatalf("sin escritor = %v", plain)
	}
}

func TestStageActionFlowNeedsApproval(t *testing.T) {
	app, _ := customProviderApp(t, "")
	reply := "Pucha, listo. " + actionStart + ` {"accion":"crear","nombre":"Ideas","contenido":"1. Uno\n2. Dos"} ` + actionEnd
	app.providerClient = &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		body, _ := json.Marshal(map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": reply}}}})
		return jsonResponse(http.StatusOK, string(body)), nil
	})}
	stage := app.config.StageDir
	if err := os.MkdirAll(stage, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "index.html"), []byte("<head></head>"), 0o644); err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, app, &Session{User: &User{
		Sub: "u", Username: "acme.ana", Issuer: app.issuer("acme"),
		Expires: time.Now().Add(time.Hour).Unix(), Assistant: true,
	}})
	get := func(path string) *httptest.ResponseRecorder {
		return serve(app, requestWithCookie(http.MethodGet, path, nil, cookie))
	}
	if body := get("/airi/stage/?tenant=acme").Body.String(); strings.Contains(body, "stage-files.js") {
		t.Fatal("sin cuenta de servicio no se carga la capa de archivos")
	}
	writer := &recordingWriter{}
	app.fileWriter = writer
	if body := get("/airi/stage/?tenant=acme").Body.String(); !strings.Contains(body, `/airi/assets/stage-files.js`) {
		t.Fatalf("falta la capa de archivos en el escenario: %s", body)
	}
	if got := get("/airi/assets/stage-files.js"); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), "/apply") {
		t.Fatalf("capa = %d", got.Code)
	}
	if got := get("/airi/api/acme/pending"); got.Code != http.StatusNoContent {
		t.Fatalf("pendiente inicial = %d", got.Code)
	}

	chat := `{"stream":true,"messages":[{"role":"user","content":"Crea un archivo con ideas"}]}`
	recorder := serve(app, jsonRequest(http.MethodPost, "/airi/api/acme/v1/chat/completions", app.config.NexoURL, chat, cookie))
	if recorder.Code != http.StatusOK || strings.Contains(recorder.Body.String(), "nexo-archivo") ||
		!strings.Contains(recorder.Body.String(), "Pucha, listo.") || writer.calls != 0 {
		t.Fatalf("stage = %d %s (llamadas %d)", recorder.Code, recorder.Body.String(), writer.calls)
	}
	pending := get("/airi/api/acme/pending")
	var item map[string]string
	if err := json.Unmarshal(pending.Body.Bytes(), &item); err != nil || pending.Code != http.StatusOK || item["action"] == "" {
		t.Fatalf("pendiente = %d %s", pending.Code, pending.Body.String())
	}
	raw, _ := json.Marshal(item)
	applied := serve(app, jsonRequest(http.MethodPost, "/airi/api/acme/apply", app.config.NexoURL,
		string(raw), cookie))
	if applied.Code != http.StatusOK || writer.calls != 1 || writer.name != "Ideas.md" || writer.content != "1. Uno\n2. Dos" {
		t.Fatalf("aplicar = %d %s %+v", applied.Code, applied.Body.String(), writer)
	}
	if got := get("/airi/api/acme/pending"); got.Code != http.StatusNoContent {
		t.Fatalf("después de aplicar = %d", got.Code)
	}

	// Descartar retira la propuesta sin escribir nada.
	serve(app, jsonRequest(http.MethodPost, "/airi/api/acme/v1/chat/completions", app.config.NexoURL, chat, cookie))
	if got := get("/airi/api/acme/pending"); got.Code != http.StatusOK {
		t.Fatalf("segunda propuesta = %d", got.Code)
	}
	if got := serve(app, jsonRequest(http.MethodPost, "/airi/api/acme/dismiss", app.config.NexoURL, `{}`, cookie)); got.Code != http.StatusNoContent {
		t.Fatalf("descartar = %d", got.Code)
	}
	if got := get("/airi/api/acme/pending"); got.Code != http.StatusNoContent || writer.calls != 1 {
		t.Fatalf("tras descartar = %d, llamadas %d", got.Code, writer.calls)
	}
	// Otra persona no ve la propuesta ajena.
	other := sessionCookie(t, app, &Session{User: &User{
		Sub: "otra", Username: "acme.luis", Issuer: app.issuer("acme"),
		Expires: time.Now().Add(time.Hour).Unix(), Assistant: true,
	}})
	serve(app, jsonRequest(http.MethodPost, "/airi/api/acme/v1/chat/completions", app.config.NexoURL, chat, cookie))
	if got := serve(app, requestWithCookie(http.MethodGet, "/airi/api/acme/pending", nil, other)); got.Code != http.StatusNoContent {
		t.Fatalf("propuesta de otra persona = %d", got.Code)
	}
}

func TestMaxBodyCoversLongStageHistory(t *testing.T) {
	if maxBody < 4*(maxActionContent+maxActionFind) {
		t.Fatalf("maxBody (%d) no cubre una acción de archivo", maxBody)
	}
}
