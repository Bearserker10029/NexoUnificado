package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Identity es la identidad efectiva de la persona frente al shell. El shell no
// tiene login propio: la deduce de la sesion que ya existe en el navegador.
type Identity struct {
	Provider    string `json:"provider"`
	Subject     string `json:"-"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Tenant      string `json:"tenant,omitempty"`
	issuer      string
}

// Key devuelve la clave con la que se indexa el estado guardado. Se usa el
// identificador de usuario (UID de Nextcloud == preferred_username de
// Keycloak, ver nextcloud/apps/nexo_sync) para que la persona conserve sus
// pestañas aunque cambie de servicio (solo Nextcloud, solo AIRI, ...).
//
// Con scope "realm" la clave incluye el issuer de Keycloak, por si el
// administrador quiere aislar realms homonimos.
func (i *Identity) Key(scope string) string {
	username := strings.ToLower(strings.TrimSpace(i.Username))
	seed := "uid:" + username
	if scope == "realm" && i.issuer != "" {
		seed = "realm:" + i.issuer + "|" + username
	}
	sum := sha256.Sum256([]byte(seed))
	return hex.EncodeToString(sum[:])
}

// signedCodec replica el formato de las cookies firmadas del gateway y del
// asistente: base64url(payload).base64url(HMAC-SHA256).
type signedCodec struct {
	secret []byte
}

func newSignedCodec(secret string) *signedCodec {
	return &signedCodec{secret: []byte(secret)}
}

func (c *signedCodec) decode(raw string, value any) error {
	parts := strings.Split(raw, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return errors.New("cookie invalida")
	}
	mac := hmac.New(sha256.New, c.secret)
	_, _ = mac.Write([]byte(parts[0]))
	provided, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || !hmac.Equal(mac.Sum(nil), provided) {
		return errors.New("firma invalida")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return errors.New("contenido invalido")
	}
	return json.Unmarshal(payload, value)
}

// voipSession es el formato de la cookie nexo_voip (gateway de telefonia).
type voipSession struct {
	Identity *struct {
		Subject     string   `json:"subject"`
		Username    string   `json:"username"`
		DisplayName string   `json:"display_name"`
		Tenant      *string  `json:"tenant"`
		Groups      []string `json:"groups"`
	} `json:"identity"`
	Expires int64 `json:"exp"`
}

// assistantSession es el formato de la cookie nexo_assistant (AIRI).
type assistantSession struct {
	User *struct {
		Sub     string `json:"sub"`
		Issuer  string `json:"issuer"`
		Expires int64  `json:"expires"`
	} `json:"user"`
}

// resolveIdentity deduce la identidad de la sesion existente. El orden es
// deliberado: primero las cookies firmadas (locales, sin red) y despues la
// sesion de Nextcloud por OCS, que es la fuente de verdad del directorio.
func (a *App) resolveIdentity(r *http.Request) (*Identity, error) {
	if identity := a.identityFromVoipCookie(r); identity != nil {
		return identity, nil
	}
	if identity := a.identityFromAssistantCookie(r); identity != nil {
		return identity, nil
	}
	if identity := a.identityFromNextcloud(r); identity != nil {
		return identity, nil
	}
	return nil, errors.New("sin sesion")
}

func (a *App) identityFromVoipCookie(r *http.Request) *Identity {
	if a.config.VoipSecret == "" {
		return nil
	}
	cookie, err := r.Cookie("nexo_voip")
	if err != nil || cookie.Value == "" {
		return nil
	}
	session := &voipSession{}
	if err := a.voipCodec.decode(cookie.Value, session); err != nil {
		return nil
	}
	if session.Expires != 0 && time.Now().Unix() >= session.Expires {
		return nil
	}
	if session.Identity == nil || session.Identity.Subject == "" {
		return nil
	}
	realm := "nexo"
	tenant := ""
	if session.Identity.Tenant != nil && *session.Identity.Tenant != "" {
		realm = "nexo-" + *session.Identity.Tenant
		tenant = *session.Identity.Tenant
	}
	username := strings.TrimSpace(session.Identity.Username)
	if username == "" {
		username = session.Identity.Subject
	}
	display := strings.TrimSpace(session.Identity.DisplayName)
	if display == "" {
		display = username
	}
	return &Identity{
		Provider:    "keycloak",
		Subject:     session.Identity.Subject,
		Username:    username,
		DisplayName: display,
		Tenant:      tenant,
		issuer:      a.config.NexoURL + "/keycloak/realms/" + realm,
	}
}

func (a *App) identityFromAssistantCookie(r *http.Request) *Identity {
	if a.config.AssistantSecret == "" {
		return nil
	}
	cookie, err := r.Cookie("nexo_assistant")
	if err != nil || cookie.Value == "" {
		return nil
	}
	session := &assistantSession{}
	if err := a.assistantCodec.decode(cookie.Value, session); err != nil {
		return nil
	}
	if session.User == nil || session.User.Sub == "" {
		return nil
	}
	if session.User.Expires != 0 && time.Now().Unix() >= session.User.Expires {
		return nil
	}
	identity := &Identity{
		Provider:    "keycloak",
		Subject:     session.User.Sub,
		Username:    session.User.Sub,
		DisplayName: session.User.Sub,
		issuer:      session.User.Issuer,
	}
	identity.Tenant = a.tenantForUID(identity.Username)
	return identity
}

// identityFromNextcloud pregunta a Nextcloud quien es la persona usando la
// cookie de sesion que ya viaja en el navegador. Nextcloud usa el instance ID
// como nombre de cookie (normalmente "oc" seguido de caracteres alfanumericos).
// No se reenvia el token de Keycloak: solo cookies de Nextcloud.
func (a *App) identityFromNextcloud(r *http.Request) *Identity {
	if a.config.NextcloudURL == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), a.config.UpstreamTimeout)
	defer cancel()

	endpoint := a.config.NextcloudURL + "/ocs/v2.php/cloud/user?format=json"
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil
	}
	request.Header.Set("OCS-APIRequest", "true")
	request.Header.Set("Accept", "application/json")
	if a.config.NextcloudHost != "" {
		request.Host = a.config.NextcloudHost
	}
	for _, cookie := range r.Cookies() {
		if nextcloudCookie(cookie.Name) {
			request.AddCookie(&http.Cookie{Name: cookie.Name, Value: cookie.Value})
		}
	}

	response, err := a.upstream.Do(request)
	if err != nil {
		return nil
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil || response.StatusCode != http.StatusOK {
		return nil
	}
	var payload struct {
		OCS struct {
			Data struct {
				ID          string `json:"id"`
				DisplayName string `json:"displayname"`
			} `json:"data"`
		} `json:"ocs"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil
	}
	uid := strings.TrimSpace(payload.OCS.Data.ID)
	if uid == "" {
		return nil
	}
	display := strings.TrimSpace(payload.OCS.Data.DisplayName)
	if display == "" {
		display = uid
	}
	return &Identity{
		Provider:    "nextcloud",
		Subject:     uid,
		Username:    uid,
		DisplayName: display,
		Tenant:      a.tenantForUID(uid),
		issuer:      "nextcloud",
	}
}

// nextcloudCookie filtra las cookies que Nextcloud necesita para resolver la
// sesion. No se reenvian cookies de otros servicios.
func nextcloudCookie(name string) bool {
	if strings.HasPrefix(name, "nc_") ||
		strings.HasPrefix(name, "oc_") ||
		name == "nc_session" ||
		name == "oc_sessionId" {
		return true
	}
	// The primary Nextcloud session cookie is named after the instance ID,
	// commonly "oc" plus ten or more alphanumeric characters (no underscore).
	if len(name) < 10 || !strings.HasPrefix(name, "oc") {
		return false
	}
	for _, char := range name[2:] {
		if !((char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || (char >= '0' && char <= '9')) {
			return false
		}
	}
	return true
}

// tenantForUID deduce la empresa a la que pertenece una cuenta por el
// prefijo del UID, igual que hace nextcloud/apps/nexo_sync.
func (a *App) tenantForUID(uid string) string {
	uid = strings.ToLower(uid)
	for _, name := range a.tenants.Names() {
		if !strings.HasPrefix(uid, strings.ToLower(name)) {
			continue
		}
		rest := uid[len(name):]
		if rest == "" {
			continue
		}
		switch rest[0] {
		case '.', '_', '-':
			return name
		}
	}
	return ""
}

// loginRedirect arma la redireccion al acceso unico. "next" conserva el
// destino dentro del shell para que la persona vuelva donde estaba.
func (a *App) loginRedirect(w http.ResponseWriter, r *http.Request) {
	target := a.config.LoginURL
	if r != nil && r.URL != nil {
		next := a.publicPathFor(r, r.URL.Path)
		separator := "?"
		if strings.Contains(target, "?") {
			separator = "&"
		}
		target += separator + "next=" + url.QueryEscape(next)
	}
	http.Redirect(w, r, target, http.StatusFound)
}
