package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

//go:embed web/templates/index.html web/templates/meeting.html web/assets/*
var webFiles embed.FS

const (
	defaultCSP = "default-src 'self'; media-src 'self' blob:; frame-ancestors 'self'; " +
		"form-action 'self'; base-uri 'none'; object-src 'none'"
	keyPlaceholder = "nexo-session"
	maxAudioBytes  = 32 * 1024 * 1024
)

var (
	tenantNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,30}$`)
	configTextPattern = regexp.MustCompile(`^[A-Za-z0-9._:/@+-]{1,80}$`)
	scriptPattern     = regexp.MustCompile(`(?s)<script\b[^>]*>(.*?)</script>`)
)

type NextcloudService interface {
	Enabled() bool
	ContextFor(ctx context.Context, token, question string) string
}

type App struct {
	config         *Config
	codec          *signedCodec
	oidcClient     *http.Client
	jwks           *jwksCache
	providerClient *http.Client
	speechClient   *http.Client
	pocketClient   *http.Client
	lookupIP       ipLookup
	nextcloud      NextcloudService
	fileTokens     *fileTokenStore
	fileWriter     FileWriter
	meetings       MeetingWriter
	pending        *pendingActions
	tickets        *speechTickets
	templates      *template.Template
	configMu       sync.Mutex
	voices         sync.Map // personaje con el que habla cada persona, para elegir su voz
}

func newApp(config *Config) (*App, error) {
	templates, err := template.ParseFS(webFiles, "web/templates/index.html", "web/templates/meeting.html")
	if err != nil {
		return nil, err
	}
	lookup := ipLookup(defaultLookup)
	app := &App{
		config:         config,
		codec:          newSignedCodec(config.SessionSecret),
		oidcClient:     newInternalHTTPClient(8 * time.Second),
		providerClient: newSafeHTTPClient(lookup, 5*time.Second, 60*time.Second, 65*time.Second),
		speechClient:   newSafeHTTPClient(lookup, 5*time.Second, 115*time.Second, 125*time.Second),
		pocketClient:   newPlainHTTPClient(3*time.Second, 115*time.Second, 125*time.Second),
		lookupIP:       lookup,
		nextcloud:      newNextcloud(config.NextcloudURL, config.NextcloudHost),
		fileTokens:     newFileTokenStore(4096),
		pending:        newPendingActions(),
		tickets:        newSpeechTickets(config.SessionSecret),
		templates:      templates,
	}
	app.fileTokens.enablePersistence(filepath.Join(filepath.Dir(config.ConfigPath), "file-tokens.enc"), config.SessionSecret)
	app.jwks = newJWKSCache(app.oidcClient)
	if client, ok := app.nextcloud.(*NextcloudClient); ok && client.Enabled() && config.AIFilesPassword != "" {
		client.filesPassword = config.AIFilesPassword
		if config.CollaboraLive {
			client.live = newLiveEditor(client, config.CollaboraWSURL, config.CollaboraInsecure)
		}
		app.fileWriter = client
		app.meetings = client
	}
	return app, nil
}

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", a.health)
	mux.HandleFunc("GET /airi/{$}", a.index)
	mux.HandleFunc("GET /airi/reunion", a.meetingPage)
	mux.HandleFunc("GET /airi/stage/{$}", a.stageIndex)
	mux.HandleFunc("GET /airi/stage/{asset...}", a.stageAsset)
	mux.HandleFunc("GET /airi/assets/{asset...}", a.staticAsset)
	mux.HandleFunc("GET /airi/callback", a.callback)
	mux.HandleFunc("GET /airi/api/{tenant}/settings", a.settings)
	mux.HandleFunc("PUT /airi/api/{tenant}/settings", a.settings)
	mux.HandleFunc("GET /airi/api/{tenant}/design/{name}", a.design)
	mux.HandleFunc("PUT /airi/api/{tenant}/design/{name}", a.design)
	mux.HandleFunc("DELETE /airi/api/{tenant}/design/{name}", a.design)
	mux.HandleFunc("POST /airi/api/{tenant}/chat", a.chat)
	mux.HandleFunc("POST /airi/api/{tenant}/speech", a.speech)
	mux.HandleFunc("POST /airi/api/{tenant}/save", a.saveFile)
	mux.HandleFunc("POST /airi/api/{tenant}/apply", a.applyAction)
	mux.HandleFunc("POST /airi/api/{tenant}/meeting", a.meetingAPI)
	mux.HandleFunc("GET /airi/api/{tenant}/pending", a.pendingAction)
	mux.HandleFunc("POST /airi/api/{tenant}/dismiss", a.dismissAction)
	mux.HandleFunc("GET /airi/api/{tenant}/v1/models", a.stageModels)
	mux.HandleFunc("POST /airi/api/{tenant}/v1/chat/completions", a.stageChat)
	mux.HandleFunc("POST /airi/api/{tenant}/v1/audio/speech", a.stageSpeech)
	return a.privateHeaders(mux)
}

func (a *App) privateHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", defaultCSP)
		next.ServeHTTP(w, r)
	})
}

func (a *App) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func (a *App) issuer(tenant string) string {
	realm := "nexo"
	if tenant != "" {
		realm = "nexo-" + tenant
	}
	return a.config.NexoURL + "/keycloak/realms/" + realm
}

func (a *App) assistantURL(tenant string) string {
	if tenant == "" {
		return prefix + "/"
	}
	return prefix + "/?tenant=" + url.QueryEscape(tenant)
}

func (a *App) tenants() (map[string]Tenant, error) {
	raw, err := os.ReadFile(a.config.RegistryPath)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Tenants []Tenant `json:"tenants"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	result := make(map[string]Tenant, len(payload.Tenants))
	for _, tenant := range payload.Tenants {
		if tenantNamePattern.MatchString(tenant.Name) {
			result[tenant.Name] = tenant
		}
	}
	return result, nil
}

func (a *App) loadConfig(tenant string) map[string]any {
	raw, err := os.ReadFile(a.config.ConfigPath)
	if err != nil {
		return map[string]any{}
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return map[string]any{}
	}
	config, _ := data[tenant].(map[string]any)
	if config == nil {
		return map[string]any{}
	}
	return config
}

func (a *App) saveConfig(tenant string, config map[string]any) error {
	a.configMu.Lock()
	defer a.configMu.Unlock()
	data := map[string]any{}
	if raw, err := os.ReadFile(a.config.ConfigPath); err == nil {
		_ = json.Unmarshal(raw, &data)
		if data == nil {
			data = map[string]any{}
		}
	}
	if len(config) > 0 {
		data[tenant] = config
	} else {
		delete(data, tenant)
	}
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(data); err != nil {
		return err
	}
	return writeAtomic(a.config.ConfigPath, strings.TrimSuffix(encoded.String(), "\n"), 0o600)
}

func writeAtomic(filePath, content string, mode os.FileMode) error {
	dir := filepath.Dir(filePath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(dir, "."+filepath.Base(filePath)+".tmp-*")
	if err != nil {
		return err
	}
	temporaryName := temporary.Name()
	defer func() { _ = os.Remove(temporaryName) }()
	if _, err := temporary.WriteString(content); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Chmod(mode); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporaryName, filePath)
}

func (a *App) userForRequest(r *http.Request, tenant string) (*User, string) {
	session := a.loadSession(r)
	if session.User == nil {
		return nil, ""
	}
	if session.User.Issuer != a.issuer(tenant) || session.User.Expires <= time.Now().Unix() {
		return nil, ""
	}
	return session.User, session.Files
}

func (a *App) index(w http.ResponseWriter, r *http.Request) {
	tenant := r.URL.Query().Get("tenant")
	companies, err := a.tenants()
	if err != nil {
		http.Error(w, "No se pudo leer la configuración de las empresas.", http.StatusServiceUnavailable)
		return
	}
	company, ok := companies[tenant]
	if tenant != "" && !ok {
		http.Error(w, "Not Found", http.StatusNotFound)
		return
	}
	user, _ := a.userForRequest(r, tenant)
	if user == nil {
		a.beginLogin(w, r, tenant)
		return
	}
	var companyPtr *Tenant
	if ok {
		companyPtr = &company
	}
	provider, err := a.providerFor(tenant, companyPtr, a.loadConfig(tenant))
	if err != nil {
		http.Error(w, "La configuración del asistente no es válida.", http.StatusInternalServerError)
		return
	}
	status := ""
	switch {
	case provider == nil:
		status = "El asistente está deshabilitado para tu empresa."
	case !(user.Assistant || user.Admin):
		status = "El administrador de tu empresa no te ha dado acceso al asistente."
	case !provider.Ready():
		status = "El proveedor de IA todavía no está configurado."
	default:
		if _, err := os.Stat(filepath.Join(a.config.StageDir, "index.html")); err == nil {
			target := prefix + "/stage/?" + url.Values{"tenant": {tenant}}.Encode() + "#/"
			http.Redirect(w, r, target, http.StatusFound)
			return
		}
	}
	companyName := "Nexo Unificado"
	if ok && company.DisplayName != "" {
		companyName = company.DisplayName
	}
	a.render(w, "index.html", http.StatusOK, map[string]any{
		"Tenant":  tenant,
		"Company": companyName,
		"Status":  status,
	})
}

func (a *App) render(w http.ResponseWriter, name string, status int, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = a.templates.ExecuteTemplate(w, name, data)
}

func (a *App) beginLogin(w http.ResponseWriter, r *http.Request, tenant string) {
	verifier, err := randomToken(48)
	if err != nil {
		http.Error(w, "No se pudo iniciar el acceso.", http.StatusInternalServerError)
		return
	}
	state, err := randomToken(32)
	if err != nil {
		http.Error(w, "No se pudo iniciar el acceso.", http.StatusInternalServerError)
		return
	}
	nonce, err := randomToken(32)
	if err != nil {
		http.Error(w, "No se pudo iniciar el acceso.", http.StatusInternalServerError)
		return
	}
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	session := a.loadSession(r)
	session.OIDC = &PendingLogin{
		Tenant:   tenant,
		Verifier: verifier,
		State:    state,
		Nonce:    nonce,
		Expires:  time.Now().Add(authAge * time.Second).Unix(),
	}
	a.saveSession(w, session)
	query := url.Values{
		"client_id":             {clientID},
		"redirect_uri":          {a.config.Callback},
		"response_type":         {"code"},
		"scope":                 {"openid profile"},
		"state":                 {state},
		"nonce":                 {nonce},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	http.Redirect(w, r, a.issuer(tenant)+"/protocol/openid-connect/auth?"+query.Encode(), http.StatusFound)
}

func (a *App) callback(w http.ResponseWriter, r *http.Request) {
	session := a.loadSession(r)
	pending := session.OIDC
	session.OIDC = nil
	if pending == nil || pending.Expires < time.Now().Unix() ||
		!constantTimeEqual(r.URL.Query().Get("state"), pending.State) {
		a.saveSession(w, session)
		http.Error(w, "La solicitud de inicio de sesión ha caducado o es inválida.", http.StatusBadRequest)
		return
	}
	a.saveSession(w, session)
	tenant := pending.Tenant
	companies, err := a.tenants()
	if err != nil {
		http.Error(w, "No se pudo leer la configuración de las empresas.", http.StatusServiceUnavailable)
		return
	}
	if tenant != "" {
		if _, ok := companies[tenant]; !ok {
			http.Error(w, "Not Found", http.StatusNotFound)
			return
		}
	}
	expectedIssuer := a.issuer(tenant)
	if values, present := r.URL.Query()["iss"]; present {
		if len(values) == 0 || values[0] != expectedIssuer {
			http.Error(w, "Emisor de sesión inválido.", http.StatusBadRequest)
			return
		}
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		http.Error(w, "No se pudo iniciar sesión en el asistente.", http.StatusUnauthorized)
		return
	}
	oidc, err := a.oidcFor(tenant)
	if err != nil {
		http.Error(w, "Not Found", http.StatusNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	tokens, err := a.exchangeCode(ctx, oidc, code, pending.Verifier)
	if err != nil {
		http.Error(w, "Keycloak no pudo verificar la sesión del asistente.", http.StatusUnauthorized)
		return
	}
	claims, err := a.verifyIDToken(ctx, tokens.IDToken, oidc, pending.Nonce)
	if err != nil {
		http.Error(w, "Keycloak no pudo verificar la sesión del asistente.", http.StatusUnauthorized)
		return
	}
	subject, _ := claims["sub"].(string)
	issuerClaim, _ := claims["iss"].(string)
	username, _ := claims["preferred_username"].(string)
	groups := stringList(claims["groups"])
	session = &Session{}
	if tokens.AccessToken != "" && a.nextcloud.Enabled() && tenant != "" && strings.HasPrefix(username, tenant) {
		sid, sidErr := randomToken(32)
		if sidErr == nil {
			expires := time.Now().Add(time.Duration(tokens.ExpiresIn-10) * time.Second)
			a.fileTokens.put(sid, tokens.AccessToken, expires, issuerClaim)
			session.Files = sid
		}
	}
	session.User = &User{
		Sub:       subject,
		Username:  username,
		Issuer:    issuerClaim,
		Expires:   claimInt64(claims["exp"]),
		Admin:     tenant != "" && containsString(groups, tenant+"-administradores"),
		Assistant: tenant != "" && containsString(groups, tenant+"-servicio-asistente-ia"),
	}
	a.saveSession(w, session)
	http.Redirect(w, r, a.assistantURL(tenant), http.StatusFound)
}

func claimInt64(value any) int64 {
	switch typed := value.(type) {
	case float64:
		return int64(typed)
	case json.Number:
		parsed, _ := typed.Int64()
		return parsed
	case int64:
		return typed
	case int:
		return int64(typed)
	}
	return 0
}

func constantTimeEqual(left, right string) bool {
	return subtle.ConstantTimeCompare([]byte(left), []byte(right)) == 1
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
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

func randomToken(bytesCount int) (string, error) {
	buffer := make([]byte, bytesCount)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buffer), nil
}

func randomHex(bytesCount int) string {
	buffer := make([]byte, bytesCount)
	if _, err := rand.Read(buffer); err != nil {
		return strings.Repeat("0", bytesCount*2)
	}
	return hex.EncodeToString(buffer)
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
	case json.Number:
		return typed.String() != "0"
	}
	return true
}

func stringValue(value any) string {
	text, _ := value.(string)
	return text
}

func isJSONRequest(r *http.Request) bool {
	contentType := r.Header.Get("Content-Type")
	if contentType == "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}
	mediaType = strings.ToLower(mediaType)
	return mediaType == "application/json" || strings.HasSuffix(mediaType, "+json")
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	var payload any
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "La solicitud es demasiado grande.")
			return nil, false
		}
		return nil, true
	}
	body, _ := payload.(map[string]any)
	return body, true
}

func (a *App) stageIndex(w http.ResponseWriter, r *http.Request) {
	tenant := r.URL.Query().Get("tenant")
	user, _ := a.userForRequest(r, tenant)
	if user == nil {
		http.Redirect(w, r, a.assistantURL(tenant), http.StatusFound)
		return
	}
	companies, err := a.tenants()
	if err != nil {
		http.Error(w, "No se pudo leer la configuración de las empresas.", http.StatusServiceUnavailable)
		return
	}
	company, ok := companies[tenant]
	var companyPtr *Tenant
	if ok {
		companyPtr = &company
	}
	provider, err := a.providerFor(tenant, companyPtr, a.loadConfig(tenant))
	if err != nil {
		http.Error(w, "La configuración del asistente no es válida.", http.StatusInternalServerError)
		return
	}
	if !(user.Assistant || user.Admin) || provider == nil || !provider.Ready() {
		http.Redirect(w, r, a.assistantURL(tenant), http.StatusFound)
		return
	}
	indexPath := filepath.Join(a.config.StageDir, "index.html")
	raw, err := os.ReadFile(indexPath)
	if err != nil {
		http.Error(w, "Not Found", http.StatusNotFound)
		return
	}
	profile := stageProfile(a.config.SessionSecret, user.Issuer, user.Sub)
	admin := "false"
	if user.Admin {
		admin = "true"
	}
	metas := `<meta name="nexo-profile" content="` + profile + `">` +
		`<meta name="nexo-admin" content="` + admin + `">`
	if a.canSaveFiles(tenant, user) {
		// Capa que muestra las propuestas de archivo del asistente para aprobarlas.
		metas += `<script src="` + prefix + `/assets/stage-files.js" defer></script>`
	}
	// Boton flotante para que el modelo VRM o MMD baile con musica (stage-dance.js).
	metas += `<script src="` + prefix + `/assets/stage-dance.js" defer></script>`
	html := strings.Replace(string(raw), "<head>", "<head>"+metas, 1)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", stageCSP(raw))
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, html)
}

func stageProfile(secret, issuer, subject string) string {
	issuerJSON, _ := json.Marshal(issuer)
	subjectJSON, _ := json.Marshal(subject)
	payload := "[" + string(issuerJSON) + ", " + string(subjectJSON) + "]"
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

func stageCSP(html []byte) string {
	var hashes []string
	for _, match := range scriptPattern.FindAllSubmatch(html, -1) {
		if len(match) < 2 || len(match[1]) == 0 {
			continue
		}
		sum := sha256.Sum256(match[1])
		hashes = append(hashes, "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'")
	}
	return "default-src 'self'; script-src 'self' 'wasm-unsafe-eval' 'unsafe-eval' data: " +
		strings.Join(hashes, " ") + "; style-src 'self' 'unsafe-inline'; " +
		"img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self' blob: data:; " +
		"worker-src 'self' blob:; media-src 'self' blob: data:; frame-ancestors 'self'; " +
		"form-action 'self'; base-uri 'none'; object-src 'none'"
}

func (a *App) stageAsset(w http.ResponseWriter, r *http.Request) {
	asset := r.PathValue("asset")
	if strings.HasSuffix(strings.ToLower(asset), ".html") || unsafeRelativePath(asset) {
		http.Error(w, "Not Found", http.StatusNotFound)
		return
	}
	fullPath := filepath.Join(a.config.StageDir, filepath.FromSlash(asset))
	info, err := os.Stat(fullPath)
	if err != nil || !info.Mode().IsRegular() {
		http.Error(w, "Not Found", http.StatusNotFound)
		return
	}
	http.ServeFile(w, r, fullPath)
}

func unsafeRelativePath(value string) bool {
	if value == "" || strings.HasPrefix(value, "/") || strings.Contains(value, "\\") {
		return true
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return true
		}
	}
	return path.Clean(value) != value
}

func (a *App) staticAsset(w http.ResponseWriter, r *http.Request) {
	asset := r.PathValue("asset")
	if unsafeRelativePath(asset) {
		http.Error(w, "Not Found", http.StatusNotFound)
		return
	}
	raw, err := webFiles.ReadFile("web/assets/" + asset)
	if err != nil {
		http.Error(w, "Not Found", http.StatusNotFound)
		return
	}
	contentType := mime.TypeByExtension(path.Ext(asset))
	if contentType == "" {
		contentType = http.DetectContentType(raw)
	}
	w.Header().Set("Content-Type", contentType)
	http.ServeContent(w, r, path.Base(asset), time.Time{}, bytes.NewReader(raw))
}

func (a *App) settings(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	companies, err := a.tenants()
	if err != nil {
		writeJSONError(w, http.StatusServiceUnavailable, "No se pudo leer la configuración de las empresas.")
		return
	}
	company, ok := companies[tenant]
	if !ok || !company.AIEnabled() {
		writeJSONError(w, http.StatusNotFound, "El asistente no está habilitado para esta empresa.")
		return
	}
	user, _ := a.userForRequest(r, tenant)
	if user == nil {
		writeJSONError(w, http.StatusUnauthorized, "La sesión caducó. Vuelve a abrir el asistente.")
		return
	}
	if !user.Admin {
		writeJSONError(w, http.StatusForbidden, "Solo el administrador de la empresa puede configurar el asistente.")
		return
	}
	if r.Method == http.MethodPut {
		origin := a.config.NexoURL
		if values, present := r.Header["Origin"]; present {
			origin = ""
			if len(values) > 0 {
				origin = values[0]
			}
		}
		if (origin != a.config.NexoURL && origin != "null") || !isJSONRequest(r) {
			writeJSONError(w, http.StatusForbidden, "Origen o formato inválido.")
			return
		}
		body, ok := decodeJSONBody(w, r)
		if !ok {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		if err := a.applySettings(ctx, tenant, body); err != nil {
			var validation *settingsValidationError
			if errors.As(err, &validation) {
				writeJSONError(w, http.StatusBadRequest, validation.Message)
				return
			}
			http.Error(w, "No se pudieron guardar los ajustes.", http.StatusInternalServerError)
			return
		}
	}
	writeJSON(w, http.StatusOK, a.settingsPayload(tenant))
}

type settingsValidationError struct{ Message string }

func (e *settingsValidationError) Error() string { return e.Message }

func (a *App) applySettings(ctx context.Context, tenant string, data map[string]any) error {
	config := a.loadConfig(tenant)
	for _, part := range []string{"chat", "speech"} {
		raw, present := data[part]
		if !present {
			continue
		}
		item, ok := raw.(map[string]any)
		if !ok {
			return &settingsValidationError{Message: "Formato de ajustes inválido."}
		}
		baseURL := stringValue(item["base_url"])
		if truthy(item["reset"]) || strings.TrimSpace(baseURL) == "" {
			delete(config, part)
			continue
		}
		old, _ := config[part].(map[string]any)
		key := strings.TrimSpace(stringValue(item["api_key"]))
		validated, err := publicHTTPSURL(ctx, baseURL, a.lookupIP)
		if err != nil {
			return &settingsValidationError{Message: err.Error()}
		}
		model, err := cleanConfigText(stringValue(item["model"]), "El modelo")
		if err != nil {
			return err
		}
		entry := map[string]any{
			"provider": "openai",
			"base_url": validated,
			"model":    model,
		}
		if key == "" || key == keyPlaceholder {
			entry["api_key"] = stringValue(old["api_key"])
		} else {
			entry["api_key"] = key
		}
		if part == "chat" && model == "" {
			return &settingsValidationError{Message: "Indica el modelo de lenguaje."}
		}
		if part == "speech" {
			voice, err := cleanConfigText(stringValue(item["voice"]), "La voz")
			if err != nil {
				return err
			}
			entry["voice"] = voice
		}
		config[part] = entry
	}
	return a.saveConfig(tenant, config)
}

func cleanConfigText(value, label string) (string, error) {
	value = strings.TrimSpace(value)
	if value != "" && !configTextPattern.MatchString(value) {
		return "", &settingsValidationError{Message: label + " contiene caracteres no permitidos."}
	}
	return value, nil
}

func (a *App) settingsPayload(tenant string) map[string]any {
	config := a.loadConfig(tenant)
	chat, _ := config["chat"].(map[string]any)
	speech, _ := config["speech"].(map[string]any)
	return map[string]any{
		"chat": map[string]any{
			"base_url":    stringValue(chat["base_url"]),
			"model":       stringValue(chat["model"]),
			"api_key_set": stringValue(chat["api_key"]) != "",
		},
		"speech": map[string]any{
			"base_url":    stringValue(speech["base_url"]),
			"model":       stringValue(speech["model"]),
			"voice":       stringValue(speech["voice"]),
			"api_key_set": stringValue(speech["api_key"]) != "",
		},
	}
}

type apiFailure struct {
	status  int
	message string
}

func (a *App) apiAccess(r *http.Request, tenant string) (*User, string, Provider, *apiFailure) {
	user, files := a.userForRequest(r, tenant)
	if user == nil {
		return nil, "", nil, &apiFailure{http.StatusUnauthorized, "La sesión caducó. Vuelve a abrir el asistente."}
	}
	if r.Method == http.MethodPost {
		if values, present := r.Header["Origin"]; !present || len(values) == 0 || values[0] != a.config.NexoURL || !isJSONRequest(r) {
			return nil, "", nil, &apiFailure{http.StatusForbidden, "Origen o formato inválido."}
		}
	}
	companies, err := a.tenants()
	if err != nil {
		return nil, "", nil, &apiFailure{http.StatusServiceUnavailable, "No se pudo leer la configuración de las empresas."}
	}
	company, ok := companies[tenant]
	var companyPtr *Tenant
	if ok {
		companyPtr = &company
	}
	provider, err := a.providerFor(tenant, companyPtr, a.loadConfig(tenant))
	if err != nil {
		return nil, "", nil, &apiFailure{http.StatusInternalServerError, "La configuración del asistente no es válida."}
	}
	if provider == nil {
		return nil, "", nil, &apiFailure{http.StatusForbidden, "El asistente está deshabilitado para esta empresa."}
	}
	if !(user.Assistant || user.Admin) {
		return nil, "", nil, &apiFailure{http.StatusForbidden, "El administrador de tu empresa no te ha dado acceso al asistente."}
	}
	if !provider.Ready() {
		return nil, "", nil, &apiFailure{http.StatusServiceUnavailable, "El proveedor de IA todavía no está configurado."}
	}
	return user, files, provider, nil
}

func (a *App) filesContext(ctx context.Context, user *User, filesID string, messages []Message) string {
	if filesID == "" || len(messages) == 0 || a.nextcloud == nil {
		return ""
	}
	entry, ok := a.fileTokens.get(filesID)
	if !ok || entry.Issuer != user.Issuer {
		return ""
	}
	return a.nextcloud.ContextFor(ctx, entry.Token, messages[len(messages)-1].Text)
}

func messageHistory(body map[string]any) ([]Message, bool) {
	raw, ok := body["messages"]
	if !ok {
		return nil, false
	}
	items, ok := raw.([]any)
	if !ok || len(items) < 1 || len(items) > 5 || len(items)%2 == 0 {
		return nil, false
	}
	messages := make([]Message, 0, len(items))
	for index, item := range items {
		message, ok := item.(map[string]any)
		if !ok {
			return nil, false
		}
		role := "user"
		if index%2 == 1 {
			role = "assistant"
		}
		if stringValue(message["role"]) != role {
			return nil, false
		}
		text, ok := message["text"].(string)
		if !ok {
			return nil, false
		}
		limit := 2000
		if role == "assistant" {
			limit = 3000
		}
		trimmed := strings.TrimSpace(text)
		if utf8.RuneCountInString(trimmed) < 1 || utf8.RuneCountInString(trimmed) > limit {
			return nil, false
		}
		messages = append(messages, Message{Role: role, Text: text})
	}
	return messages, true
}

func (a *App) chat(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	user, files, provider, failure := a.apiAccess(r, tenant)
	if failure != nil {
		writeJSONError(w, failure.status, failure.message)
		return
	}
	body, ok := decodeJSONBody(w, r)
	if !ok {
		return
	}
	messages, ok := messageHistory(body)
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "La pregunta o el historial tienen un formato inválido.")
		return
	}
	contextText := a.filesContext(r.Context(), user, files, messages)
	canSave := a.canSaveFiles(tenant, user)
	if canSave {
		if contextText != "" {
			contextText += "\n\n"
		}
		contextText += a.fileInstructions()
	}
	answer, err := provider.Reply(r.Context(), messages, contextText)
	if err != nil {
		var providerErr *ProviderError
		if errors.As(err, &providerErr) {
			writeJSONError(w, http.StatusBadGateway, providerErr.Message)
			return
		}
		writeJSONError(w, http.StatusBadGateway, "El asistente no pudo generar una respuesta.")
		return
	}
	rawAnswer := answer
	answer, action := extractAction(answer)
	if action == nil && strings.Contains(rawAnswer, actionStart) {
		answer = withActionWarning(answer)
	}
	answer = truncateRunes(answer, 3000)
	if strings.TrimSpace(answer) == "" {
		answer = "Listo, revisa la propuesta de abajo."
		if action == nil {
			answer = "No pude preparar ese archivo. Prueba de nuevo con una petición más corta."
		}
	}
	digest := sha256Hex(answer)
	ticket, err := a.tickets.issue(user.Issuer, user.Sub, digest)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "No se pudo autorizar el audio.")
		return
	}
	reply := map[string]string{"text": answer, "speech_ticket": ticket}
	if canSave {
		reply["can_save"] = "1"
		if action != nil {
			canonical := action.canonical()
			if actionTicket, ticketErr := a.tickets.issue(user.Issuer, user.Sub, actionDigest(canonical)); ticketErr == nil {
				reply["action"] = canonical
				reply["action_ticket"] = actionTicket
			}
		}
	}
	writeJSON(w, http.StatusOK, reply)
}

// canSaveFiles indica si esta sesión puede pedir que el asistente guarde una
// respuesta en Nextcloud: hace falta la cuenta de servicio y saber qué usuario
// de Nextcloud es quien pregunta (las sesiones antiguas no lo guardaban).
func (a *App) canSaveFiles(tenant string, user *User) bool {
	return a.fileWriter != nil && nextcloudRecipient(tenant, user) != ""
}

// nextcloudRecipient devuelve el usuario de Nextcloud con quien se comparte el
// archivo, o "" si no pertenece a la empresa de la ruta: la cuenta de servicio
// de una empresa nunca comparte con personas de otra.
func nextcloudRecipient(tenant string, user *User) string {
	name := user.Username
	if tenant == "" || len(name) <= len(tenant)+1 || !strings.HasPrefix(name, tenant) {
		return ""
	}
	if separator := name[len(tenant)]; separator != '.' && separator != '-' && separator != '_' {
		return ""
	}
	return name
}

// saveFile guarda una respuesta del asistente como archivo de Nextcloud. Solo
// admite texto que el propio asistente generó (el mismo ticket firmado que
// autoriza el audio), lo escribe la cuenta "Asistente IA" de la empresa y lo
// comparte con quien lo pidió, así que en Archivos aparece como creado por el
// asistente y no como si lo hubiera escrito la persona.
func (a *App) saveFile(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	user, _, _, failure := a.apiAccess(r, tenant)
	if failure != nil {
		writeJSONError(w, failure.status, failure.message)
		return
	}
	if a.fileWriter == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Guardar en Archivos no está habilitado.")
		return
	}
	recipient := nextcloudRecipient(tenant, user)
	if recipient == "" {
		writeJSONError(w, http.StatusForbidden, "Vuelve a abrir el asistente para poder guardar archivos.")
		return
	}
	body, ok := decodeJSONBody(w, r)
	if !ok {
		return
	}
	text, textOK := body["text"].(string)
	ticket, ticketOK := body["ticket"].(string)
	name, _ := body["name"].(string)
	if !textOK || !ticketOK || utf8.RuneCountInString(text) < 1 || utf8.RuneCountInString(text) > 3000 {
		writeJSONError(w, http.StatusBadRequest, "Se requiere una respuesta válida.")
		return
	}
	if err := a.tickets.verify(ticket, user.Issuer, user.Sub, sha256Hex(text), 600*time.Second); err != nil {
		if errors.Is(err, errTicketMismatch) {
			writeJSONError(w, http.StatusForbidden, "La autorización no corresponde a esta respuesta.")
			return
		}
		writeJSONError(w, http.StatusForbidden, "La autorización caducó. Vuelve a preguntar.")
		return
	}
	fileName, ok := cleanFileName(name)
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "Nombre de archivo no válido: usa letras, números, espacios, guion y terminación .md, .txt, .csv, .docx, .xlsx o .pdf.")
		return
	}
	saved, err := a.fileWriter.SaveShared(r.Context(), tenant, recipient, fileName, text)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "No se pudo guardar el archivo en Nextcloud.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"name": saved})
}

// applyAction ejecuta una acción de archivo que la persona aprobó. La acción
// debe ser exactamente la que firmó el servidor para esta persona (ticket de
// 10 minutos) y la ejecuta la cuenta "Asistente IA" de la empresa.
func (a *App) applyAction(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	user, filesID, _, failure := a.apiAccess(r, tenant)
	if failure != nil {
		writeJSONError(w, failure.status, failure.message)
		return
	}
	if a.fileWriter == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Guardar en Archivos no está habilitado.")
		return
	}
	recipient := nextcloudRecipient(tenant, user)
	if recipient == "" {
		writeJSONError(w, http.StatusForbidden, "Vuelve a abrir el asistente para poder guardar archivos.")
		return
	}
	body, ok := decodeJSONBody(w, r)
	if !ok {
		return
	}
	raw, rawOK := body["action"].(string)
	ticket, ticketOK := body["ticket"].(string)
	if !rawOK || !ticketOK || len(raw) > 4*(maxActionContent+maxActionFind) {
		writeJSONError(w, http.StatusBadRequest, "La acción no es válida.")
		return
	}
	if err := a.tickets.verify(ticket, user.Issuer, user.Sub, actionDigest(raw), 600*time.Second); err != nil {
		writeJSONError(w, http.StatusForbidden, "La aprobación caducó o no corresponde a esta propuesta. Vuelve a pedirlo.")
		return
	}
	a.pending.clear(pendingKey(tenant, user.Issuer, user.Sub))
	var action FileAction
	if err := json.Unmarshal([]byte(raw), &action); err != nil {
		writeJSONError(w, http.StatusBadRequest, "La acción no es válida.")
		return
	}
	clean, valid := action.normalize()
	if !valid || clean.canonical() != raw {
		writeJSONError(w, http.StatusBadRequest, "La acción no es válida.")
		return
	}
	switch clean.Action {
	case actionMeeting:
		a.respondMeeting(w, r, tenant, user, filesID, *clean.Meeting)
	case actionCreate:
		saved, err := a.fileWriter.SaveShared(r.Context(), tenant, recipient, clean.Name, clean.Content)
		if err != nil {
			log.Printf("crear archivo: %v", err)
			writeJSONError(w, http.StatusBadGateway, "No se pudo crear el archivo en Nextcloud.")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"name": saved, "message": "Creado «" + saved + "». Lo verás en Archivos, en Compartido contigo."})
	case actionEdit:
		err := a.fileWriter.EditShared(r.Context(), tenant, clean.Name, clean.Find, clean.Replace)
		switch {
		case err == nil:
			writeJSON(w, http.StatusOK, map[string]string{"name": clean.Name, "message": "Editado «" + clean.Name + "»."})
		case errors.Is(err, errEditNotFound):
			writeJSONError(w, http.StatusNotFound, "No encuentro ese archivo. Compártelo con «Asistente IA» en Nextcloud (permiso de edición) y vuelve a pedirlo.")
		case errors.Is(err, errEditNoMatch):
			writeJSONError(w, http.StatusConflict, "El texto que había que cambiar ya no está en el archivo.")
		case errors.Is(err, errEditAmbiguous):
			writeJSONError(w, http.StatusConflict, "Ese texto aparece varias veces en el archivo; pide el cambio con más contexto.")
		case errors.Is(err, errEditChanged):
			writeJSONError(w, http.StatusConflict, "El archivo cambió mientras tanto. Vuelve a pedirlo.")
		case errors.Is(err, errEditLocked):
			writeJSONError(w, http.StatusLocked, "El archivo está abierto en un editor (Collabora) y Nextcloud lo tiene bloqueado. Ciérralo y vuelve a pedirlo.")
		case errors.Is(err, errEditTooBig):
			writeJSONError(w, http.StatusRequestEntityTooLarge, "El archivo es demasiado grande para editarlo.")
		case errors.Is(err, errEditUnsupported):
			writeJSONError(w, http.StatusUnsupportedMediaType, "Editar archivos de Word requiere la edición en vivo de Collabora, que no está activada en esta instalación.")
		case errors.Is(err, errEditReadOnly):
			writeJSONError(w, http.StatusForbidden, "El asistente solo tiene permiso de lectura sobre ese documento. Compártelo con «Asistente IA» con permiso de edición.")
		case errors.Is(err, errLiveUnconfirmed):
			writeJSONError(w, http.StatusBadGateway, "Envié el cambio al documento pero no pude confirmar que se guardó. Revisa el documento antes de repetirlo.")
		default:
			writeJSONError(w, http.StatusBadGateway, "No se pudo editar el archivo en Nextcloud.")
		}
	}
}

// pendingAction devuelve la propuesta de archivo pendiente de esta persona en el
// escenario (204 si no hay). No la consume: se retira al aplicarla o descartarla.
func (a *App) pendingAction(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	user, _, _, failure := a.apiAccess(r, tenant)
	if failure != nil {
		writeJSONError(w, failure.status, failure.message)
		return
	}
	item, ok := a.pending.get(pendingKey(tenant, user.Issuer, user.Sub))
	if !ok || !a.canSaveFiles(tenant, user) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"action": item.Action, "ticket": item.Ticket})
}

func (a *App) dismissAction(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	user, _, _, failure := a.apiAccess(r, tenant)
	if failure != nil {
		writeJSONError(w, failure.status, failure.message)
		return
	}
	a.pending.clear(pendingKey(tenant, user.Issuer, user.Sub))
	w.WriteHeader(http.StatusNoContent)
}

func sha256Hex(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func (a *App) speech(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	user, _, _, failure := a.apiAccess(r, tenant)
	if failure != nil {
		writeJSONError(w, failure.status, failure.message)
		return
	}
	body, ok := decodeJSONBody(w, r)
	if !ok {
		return
	}
	text, textOK := body["text"].(string)
	ticket, ticketOK := body["ticket"].(string)
	if !textOK || !ticketOK || utf8.RuneCountInString(text) < 1 || utf8.RuneCountInString(text) > 3000 {
		writeJSONError(w, http.StatusBadRequest, "Se requiere una respuesta válida.")
		return
	}
	err := a.tickets.verify(ticket, user.Issuer, user.Sub, sha256Hex(text), 600*time.Second)
	if errors.Is(err, errTicketMismatch) {
		writeJSONError(w, http.StatusForbidden, "La autorización de audio no corresponde a esta respuesta.")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusForbidden, "La autorización de audio caducó.")
		return
	}
	a.synthesize(w, r, tenant, text, a.personaVoice(user))
}

// personaVoice devuelve el nombre de la voz del personaje con el que habla esta persona ("" = voz por defecto).
func (a *App) personaVoice(user *User) string {
	if user == nil {
		return ""
	}
	value, _ := a.voices.Load(user.Issuer + "|" + user.Sub)
	name, _ := value.(string)
	return name
}

func (a *App) synthesize(w http.ResponseWriter, r *http.Request, tenant, text, voice string) {
	speechConfig, _ := a.loadConfig(tenant)["speech"].(map[string]any)
	contentType := "audio/wav"
	var response *http.Response
	var err error
	if stringValue(speechConfig["provider"]) == "openai" && stringValue(speechConfig["base_url"]) != "" {
		baseURL, validateErr := a.validatePublicURL(r.Context(), stringValue(speechConfig["base_url"]))
		if validateErr != nil {
			writeJSONError(w, http.StatusServiceUnavailable, "La voz no está disponible. Puedes volver a intentar reproducirla.")
			return
		}
		model := stringValue(speechConfig["model"])
		if model == "" {
			model = "tts-1"
		}
		voice := stringValue(speechConfig["voice"])
		if voice == "" {
			voice = "alloy"
		}
		payload, _ := json.Marshal(map[string]any{
			"model": model, "input": text, "voice": voice, "response_format": "wav",
		})
		request, requestErr := http.NewRequestWithContext(r.Context(), http.MethodPost,
			baseURL+"/audio/speech", bytes.NewReader(payload))
		if requestErr != nil {
			writeJSONError(w, http.StatusServiceUnavailable, "La voz no está disponible. Puedes volver a intentar reproducirla.")
			return
		}
		request.Header.Set("Content-Type", "application/json")
		if key := stringValue(speechConfig["api_key"]); key != "" {
			request.Header.Set("Authorization", "Bearer "+key)
		}
		response, err = a.speechClient.Do(request)
	} else {
		payload, _ := json.Marshal(map[string]string{"text": text, "voice": voice})
		request, requestErr := http.NewRequestWithContext(r.Context(), http.MethodPost,
			a.config.PocketTTSURL+"/speech", bytes.NewReader(payload))
		if requestErr != nil {
			writeJSONError(w, http.StatusServiceUnavailable, "La voz no está disponible. Puedes volver a intentar reproducirla.")
			return
		}
		request.Header.Set("Content-Type", "application/json")
		response, err = a.pocketClient.Do(request)
	}
	if err != nil {
		writeJSONError(w, http.StatusServiceUnavailable, "La voz no está disponible. Puedes volver a intentar reproducirla.")
		return
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		writeJSONError(w, http.StatusServiceUnavailable, "La voz no está disponible. Puedes volver a intentar reproducirla.")
		return
	}
	if header := response.Header.Get("Content-Type"); header != "" {
		contentType = header
	}
	audio, err := io.ReadAll(io.LimitReader(response.Body, maxAudioBytes+1))
	if err != nil || len(audio) > maxAudioBytes {
		writeJSONError(w, http.StatusServiceUnavailable, "La voz no está disponible. Puedes volver a intentar reproducirla.")
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(audio)
}

func (a *App) stageModels(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	_, _, _, failure := a.apiAccess(r, tenant)
	if failure != nil {
		writeJSONError(w, failure.status, failure.message)
		return
	}
	config := a.loadConfig(tenant)
	chat, _ := config["chat"].(map[string]any)
	speech, _ := config["speech"].(map[string]any)
	chatModel := stringValue(chat["model"])
	if chatModel == "" {
		chatModel = "nexo-chat"
	}
	speechModel := stringValue(speech["model"])
	if speechModel == "" {
		speechModel = "pocket-tts"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"object": "list",
		"data": []map[string]any{
			{"id": chatModel, "object": "model", "created": 0, "owned_by": "nexo"},
			{"id": speechModel, "object": "model", "created": 0, "owned_by": "nexo"},
		},
	})
}

func (a *App) stageChat(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	user, files, provider, failure := a.apiAccess(r, tenant)
	if failure != nil {
		writeJSONError(w, failure.status, failure.message)
		return
	}
	body, ok := decodeJSONBody(w, r)
	if !ok {
		return
	}
	rawMessages, _ := body["messages"].([]any)
	if rawMessages == nil {
		stageError(w, "Historial inválido.", http.StatusBadRequest)
		return
	}
	for _, item := range rawMessages {
		if _, ok := item.(map[string]any); !ok {
			stageError(w, "Historial inválido.", http.StatusBadRequest)
			return
		}
	}
	start := 0
	if len(rawMessages) > 12 {
		start = len(rawMessages) - 12
	}
	history := make([]Message, 0, len(rawMessages)-start)
	// La tarjeta activa de AIRI llega como mensaje de sistema: si es Brenda, se usa su texto.
	brendaCard := false
	for _, raw := range rawMessages {
		if message := raw.(map[string]any); stringValue(message["role"]) == "system" {
			if text, ok := message["content"].(string); ok && strings.Contains(text, "Tu nombre es Brenda") {
				brendaCard = true
			}
		}
	}
	for _, raw := range rawMessages[start:] {
		message := raw.(map[string]any)
		role := stringValue(message["role"])
		if role != "user" && role != "assistant" {
			continue
		}
		content := message["content"]
		if parts, ok := content.([]any); ok {
			texts := make([]string, 0, len(parts))
			for _, rawPart := range parts {
				part, ok := rawPart.(map[string]any)
				if !ok || stringValue(part["type"]) != "text" {
					continue
				}
				if text, ok := part["text"].(string); ok {
					texts = append(texts, text)
				}
			}
			content = strings.Join(texts, " ")
		}
		text, ok := content.(string)
		if !ok || strings.TrimSpace(text) == "" {
			continue
		}
		if len(history) > 0 && history[len(history)-1].Role == role {
			history = history[:len(history)-1]
		}
		if len(history) > 0 || role == "user" {
			limit := 2000
			if role == "assistant" {
				limit = 3000
			}
			history = append(history, Message{Role: role, Text: truncateRunes(strings.TrimSpace(text), limit)})
		}
	}
	if len(history) == 0 || history[len(history)-1].Role != "user" {
		stageError(w, "Se requiere una pregunta de texto.", http.StatusBadRequest)
		return
	}
	trimmed := history
	if len(trimmed) > 5 {
		trimmed = trimmed[len(trimmed)-5:]
	}
	contextText := a.filesContext(r.Context(), user, files, history)
	canSave := a.canSaveFiles(tenant, user)
	if canSave {
		if contextText != "" {
			contextText += "\n\n"
		}
		contextText += a.fileInstructions()
	}
	if brendaCard {
		contextText = personaBrendaMarker + contextText
		a.voices.Store(user.Issuer+"|"+user.Sub, "brenda")
	} else {
		a.voices.Store(user.Issuer+"|"+user.Sub, "")
	}
	answer, err := provider.Reply(r.Context(), trimmed, contextText)
	if err != nil {
		var providerErr *ProviderError
		if errors.As(err, &providerErr) {
			stageError(w, providerErr.Message, http.StatusBadGateway)
			return
		}
		stageError(w, "El asistente no pudo generar una respuesta.", http.StatusBadGateway)
		return
	}
	rawAnswer := answer
	answer, action := extractAction(answer)
	if action == nil && strings.Contains(rawAnswer, actionStart) {
		answer = withActionWarning(answer)
	}
	answer = truncateRunes(answer, 3000)
	if action != nil && canSave {
		canonical := action.canonical()
		if ticket, ticketErr := a.tickets.issue(user.Issuer, user.Sub, actionDigest(canonical)); ticketErr == nil {
			a.pending.put(pendingKey(tenant, user.Issuer, user.Sub), pendingAction{
				Action: canonical, Ticket: ticket, Expires: time.Now().Add(600 * time.Second)})
			if strings.TrimSpace(answer) == "" {
				answer = "Listo, revisa la propuesta en pantalla."
			}
		}
	}
	if strings.TrimSpace(answer) == "" {
		answer = "No pude preparar ese archivo. Prueba de nuevo con una petición más corta."
	}
	meta := map[string]any{
		"id":      "chatcmpl-" + randomHex(12),
		"created": time.Now().Unix(),
		"model":   "nexo-chat",
	}
	stream, _ := body["stream"].(bool)
	if !stream {
		writeJSON(w, http.StatusOK, map[string]any{
			"id":      meta["id"],
			"object":  "chat.completion",
			"created": meta["created"],
			"model":   meta["model"],
			"choices": []map[string]any{{
				"index":         0,
				"message":       map[string]string{"role": "assistant", "content": answer},
				"finish_reason": "stop",
			}},
		})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	for _, event := range []map[string]any{
		{
			"id": meta["id"], "object": "chat.completion.chunk", "created": meta["created"], "model": meta["model"],
			"choices": []map[string]any{{"index": 0, "delta": map[string]string{"role": "assistant"}, "finish_reason": nil}},
		},
		{
			"id": meta["id"], "object": "chat.completion.chunk", "created": meta["created"], "model": meta["model"],
			"choices": []map[string]any{{"index": 0, "delta": map[string]string{"content": answer}, "finish_reason": nil}},
		},
		{
			"id": meta["id"], "object": "chat.completion.chunk", "created": meta["created"], "model": meta["model"],
			"choices": []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
		},
	} {
		payload, _ := json.Marshal(event)
		_, _ = io.WriteString(w, "data: "+string(payload)+"\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
	if flusher != nil {
		flusher.Flush()
	}
}

func stageError(w http.ResponseWriter, message string, status int) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"message": message}})
}

func (a *App) stageSpeech(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	user, _, _, failure := a.apiAccess(r, tenant)
	if failure != nil {
		writeJSONError(w, failure.status, failure.message)
		return
	}
	body, ok := decodeJSONBody(w, r)
	if !ok {
		return
	}
	text, ok := body["input"].(string)
	if !ok {
		stageError(w, "Se requiere texto para sintetizar.", http.StatusBadRequest)
		return
	}
	trimmed := strings.TrimSpace(text)
	if utf8.RuneCountInString(trimmed) < 1 || utf8.RuneCountInString(trimmed) > 3000 {
		stageError(w, "Se requiere texto para sintetizar.", http.StatusBadRequest)
		return
	}
	a.synthesize(w, r, tenant, trimmed, a.personaVoice(user))
}
