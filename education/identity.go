package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
)

var (
	tenantPattern   = regexp.MustCompile(`^[a-z][a-z0-9-]{1,30}$`)
	usernamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
)

// Identity es la persona autenticada. El aula solo funciona en modo
// multiinstitución: Tenant siempre identifica una institución del registro y
// todas las consultas se filtran por ella.
type Identity struct {
	Subject     string   `json:"-"`
	Username    string   `json:"username"`
	DisplayName string   `json:"displayName"`
	Tenant      string   `json:"tenant,omitempty"`
	Groups      []string `json:"-"`
}

// Roles del aula. Salen de los grupos de Keycloak de la institución:
// <tenant>-administradores, <tenant>-docentes, <tenant>-alumnos y, solo en
// colegios, <tenant>-apoderados. Un grupo distinto no da ningún permiso.
func (i *Identity) isAdmin() bool {
	return i != nil && i.Tenant != "" && hasGroup(i.Groups, i.Tenant+"-administradores")
}

func (i *Identity) isTeacher() bool {
	return i != nil && i.Tenant != "" && hasGroup(i.Groups, i.Tenant+"-docentes")
}

func (i *Identity) isStudent() bool {
	return i != nil && i.Tenant != "" && hasGroup(i.Groups, i.Tenant+"-alumnos")
}

func (i *Identity) isGuardian() bool {
	return i != nil && i.Tenant != "" && hasGroup(i.Groups, i.Tenant+"-apoderados")
}

// canTeach: crea cursos y secciones, y publica tareas. Las secciones ajenas
// siguen protegidas: solo se gestionan las propias, salvo administración.
func (i *Identity) canTeach() bool { return i.isAdmin() || i.isTeacher() }

func hasGroup(groups []string, wanted string) bool {
	for _, group := range groups {
		if strings.EqualFold(strings.TrimSpace(group), wanted) {
			return true
		}
	}
	return false
}

// signedCodec valida el mismo formato que emite voip-gateway:
// base64url(payload).base64url(HMAC-SHA256).
type signedCodec struct {
	secret []byte
}

func newSignedCodec(secret string) *signedCodec {
	return &signedCodec{secret: []byte(secret)}
}

func (c *signedCodec) encode(value any) (string, error) {
	payload, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, c.secret)
	_, _ = mac.Write([]byte(encoded))
	return encoded + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func (c *signedCodec) decode(raw string, value any) error {
	parts := strings.Split(raw, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return errors.New("cookie inválida")
	}
	mac := hmac.New(sha256.New, c.secret)
	_, _ = mac.Write([]byte(parts[0]))
	provided, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || !hmac.Equal(mac.Sum(nil), provided) {
		return errors.New("firma inválida")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return errors.New("contenido inválido")
	}
	return json.Unmarshal(payload, value)
}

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

// resolveIdentity reutiliza la sesión ya iniciada en Nexo. La cookie firmada
// evita una llamada de red; la sesión de Nextcloud por OCS es el respaldo para
// quien entró al menú pero todavía no abrió Telefonía.
func (a *App) resolveIdentity(r *http.Request) (*Identity, error) {
	if identity := a.identityFromVoipCookie(r); identity != nil {
		return identity, nil
	}
	if identity := a.identityFromNextcloud(r); identity != nil {
		return identity, nil
	}
	return nil, errors.New("sin sesión")
}

func (a *App) identityFromVoipCookie(r *http.Request) *Identity {
	cookie, err := r.Cookie("nexo_voip")
	if err != nil || cookie.Value == "" {
		return nil
	}
	session := &voipSession{}
	if err := a.codec.decode(cookie.Value, session); err != nil {
		return nil
	}
	if session.Expires != 0 && a.now().Unix() >= session.Expires {
		return nil
	}
	if session.Identity == nil {
		return nil
	}
	username := strings.ToLower(strings.TrimSpace(session.Identity.Username))
	if username == "" {
		username = strings.ToLower(strings.TrimSpace(session.Identity.Subject))
	}
	if !usernamePattern.MatchString(username) || len(session.Identity.Subject) > 255 {
		return nil
	}
	tenant := ""
	if session.Identity.Tenant != nil {
		tenant = strings.ToLower(strings.TrimSpace(*session.Identity.Tenant))
	}
	if tenant != "" && !a.config.knownTenant(tenant) {
		return nil
	}
	if tenant == "" {
		tenant = a.tenantForUID(username)
	}
	display := strings.TrimSpace(session.Identity.DisplayName)
	if display == "" {
		display = username
	}
	return &Identity{
		Subject:     session.Identity.Subject,
		Username:    username,
		DisplayName: truncateRunes(display, 255),
		Tenant:      tenant,
		Groups:      session.Identity.Groups,
	}
}

// identityFromNextcloud consulta /ocs/v2.php/cloud/user reenviando únicamente
// las cookies de Nextcloud. No se reenvían cookies de Keycloak ni de otros
// servicios, y el cliente no sigue redirecciones para no filtrarlas.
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
	response, err := a.httpClient.Do(request)
	if err != nil {
		return nil
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil
	}
	var payload struct {
		OCS struct {
			Data struct {
				ID          string   `json:"id"`
				DisplayName string   `json:"displayname"`
				Groups      []string `json:"groups"`
			} `json:"data"`
		} `json:"ocs"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil
	}
	username := strings.ToLower(strings.TrimSpace(payload.OCS.Data.ID))
	if !usernamePattern.MatchString(username) {
		return nil
	}
	display := strings.TrimSpace(payload.OCS.Data.DisplayName)
	if display == "" {
		display = username
	}
	return &Identity{
		Subject:     username,
		Username:    username,
		DisplayName: truncateRunes(display, 255),
		Tenant:      a.tenantForUID(username),
		Groups:      payload.OCS.Data.Groups,
	}
}

func nextcloudCookie(name string) bool {
	if strings.HasPrefix(name, "nc_") ||
		strings.HasPrefix(name, "oc_") ||
		name == "nc_session" ||
		name == "oc_sessionId" {
		return true
	}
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

func (a *App) tenantForUID(uid string) string {
	uid = strings.ToLower(uid)
	for name := range a.config.Tenants {
		if !strings.HasPrefix(uid, name) {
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

// expectedTenant llega de una cabecera fijada por Nginx para la ruta
// /<empresa>/training/. Nunca se acepta como fuente de autorización por sí
// sola: debe coincidir con la empresa de la sesión.
func expectedTenant(r *http.Request) (string, error) {
	value := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Nexo-Tenant")))
	if value == "" {
		return "", nil
	}
	if !tenantPattern.MatchString(value) {
		return "", errors.New("empresa inválida")
	}
	return value, nil
}

func (a *App) authenticated(r *http.Request) (*Identity, error) {
	identity, err := a.resolveIdentity(r)
	if err != nil {
		return nil, err
	}
	expected, err := expectedTenant(r)
	if err != nil {
		return nil, err
	}
	if expected != "" && !a.config.knownTenant(expected) {
		return nil, errors.New("empresa desconocida")
	}
	if expected != "" && identity.Tenant != "" && identity.Tenant != expected {
		return nil, errors.New("la empresa de la ruta no coincide con la sesión")
	}
	if expected != "" && identity.Tenant == "" {
		return nil, errors.New("la cuenta no pertenece a la empresa de la ruta")
	}
	if identity.Tenant != "" && !a.config.knownTenant(identity.Tenant) {
		return nil, errors.New("empresa desconocida")
	}
	return identity, nil
}

func truncateRunes(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit])
}
