package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

const sessionLifetime = 8 * time.Hour

type Flash struct {
	Category string `json:"category"`
	Message  string `json:"message"`
}

type Identity struct {
	Subject     string   `json:"subject"`
	Username    string   `json:"username"`
	DisplayName string   `json:"display_name"`
	Tenant      *string  `json:"tenant"`
	Groups      []string `json:"groups"`
}

type Session struct {
	Identity           *Identity `json:"identity,omitempty"`
	CompanyAccessToken string    `json:"company_access_token,omitempty"`
	CompanyCSRF        string    `json:"company_csrf,omitempty"`
	Flashes            []Flash   `json:"flashes,omitempty"`
	Expires            int64     `json:"exp,omitempty"`
}

func (s *Session) AddFlash(category, message string) {
	s.Flashes = append(s.Flashes, Flash{Category: category, Message: message})
}

func (s *Session) TakeFlashes() []Flash {
	flashes := s.Flashes
	s.Flashes = nil
	return flashes
}

func (s *Session) empty() bool {
	return s.Identity == nil && s.CompanyAccessToken == "" && s.CompanyCSRF == "" && len(s.Flashes) == 0
}

type OIDCFlow struct {
	State    string  `json:"state"`
	Tenant   *string `json:"tenant"`
	Nonce    string  `json:"nonce"`
	Verifier string  `json:"verifier"`
	Next     string  `json:"next"`
	Expires  int64   `json:"exp"`
}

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
	signature := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return encoded + "." + signature, nil
}

func (c *signedCodec) decode(raw string, value any) error {
	parts := strings.Split(raw, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return errors.New("cookie firmada inválida")
	}
	mac := hmac.New(sha256.New, c.secret)
	_, _ = mac.Write([]byte(parts[0]))
	expected := mac.Sum(nil)
	provided, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || !hmac.Equal(expected, provided) {
		return errors.New("firma de cookie inválida")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return errors.New("contenido de cookie inválido")
	}
	return json.Unmarshal(payload, value)
}

func (a *App) loadSession(r *http.Request) *Session {
	session := &Session{}
	cookie, err := r.Cookie("nexo_voip")
	if err != nil || cookie.Value == "" {
		return session
	}
	if err := a.codec.decode(cookie.Value, session); err != nil {
		return &Session{}
	}
	if session.Expires != 0 && time.Now().Unix() >= session.Expires {
		return &Session{}
	}
	return session
}

func (a *App) saveSession(w http.ResponseWriter, session *Session) {
	if session.empty() {
		a.clearSession(w)
		return
	}
	session.Expires = time.Now().Add(sessionLifetime).Unix()
	value, err := a.codec.encode(session)
	if err != nil {
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     "nexo_voip",
		Value:    value,
		Path:     "/",
		MaxAge:   int(sessionLifetime.Seconds()),
		Expires:  time.Now().Add(sessionLifetime),
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

func (a *App) clearSession(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     "nexo_voip",
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(1, 0),
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

func (a *App) loadFlow(r *http.Request, state string) (*OIDCFlow, error) {
	cookie, err := r.Cookie("nexo_oidc_" + state)
	if err != nil || cookie.Value == "" {
		return nil, errors.New("flujo OIDC ausente")
	}
	flow := &OIDCFlow{}
	if err := a.codec.decode(cookie.Value, flow); err != nil {
		return nil, err
	}
	if flow.Expires != 0 && time.Now().Unix() >= flow.Expires {
		return nil, errors.New("flujo OIDC caducado")
	}
	return flow, nil
}

func (a *App) saveFlow(w http.ResponseWriter, flow *OIDCFlow, tenant *string) error {
	flow.Expires = time.Now().Add(oidcFlowLifetime).Unix()
	value, err := a.codec.encode(flow)
	if err != nil {
		return err
	}
	path := "/voip-sso/callback"
	if tenant != nil {
		path = "/voip-sso/" + *tenant + "/callback"
	}
	http.SetCookie(w, &http.Cookie{
		Name:     "nexo_oidc_" + flow.State,
		Value:    value,
		Path:     path,
		MaxAge:   int(oidcFlowLifetime.Seconds()),
		Expires:  time.Now().Add(oidcFlowLifetime),
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	return nil
}

func (a *App) clearFlow(w http.ResponseWriter, state string, tenant *string) {
	path := "/voip-sso/callback"
	if tenant != nil {
		path = "/voip-sso/" + *tenant + "/callback"
	}
	http.SetCookie(w, &http.Cookie{
		Name:     "nexo_oidc_" + state,
		Value:    "",
		Path:     path,
		MaxAge:   -1,
		Expires:  time.Unix(1, 0),
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}
