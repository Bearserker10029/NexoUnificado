package main

import (
	"context"
	"crypto/rsa"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	oidcFlowLifetime = 10 * time.Minute
	jwksTTL          = 5 * time.Minute
	maxOIDCResponse  = 1 << 20
)

type OIDCConfig struct {
	ClientID         string
	Issuer           string
	AuthorizationURL string
	TokenURL         string
	JWKSURL          string
	RedirectURI      string
}

type oidcError struct {
	Message string
}

func (e *oidcError) Error() string { return e.Message }

func noRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

func newInternalHTTPClient(timeout time.Duration) *http.Client {
	transport := &http.Transport{
		Proxy:                 nil,
		MaxIdleConns:          20,
		MaxIdleConnsPerHost:   5,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	return &http.Client{
		Transport:     transport,
		Timeout:       timeout,
		CheckRedirect: noRedirect,
	}
}

func (a *App) oidcFor(tenant *string) (*OIDCConfig, error) {
	realm := "nexo"
	clientID := "voip"
	redirectURI := a.config.NexoURL + "/voip-sso/callback"
	if tenant != nil {
		if _, ok := a.config.Tenants[*tenant]; !ok {
			return nil, errors.New("tenant desconocido")
		}
		realm = "nexo-" + *tenant
		clientID = "nexo-portal"
		redirectURI = a.config.NexoURL + "/voip-sso/" + *tenant + "/callback"
	}
	issuer := a.config.NexoURL + "/keycloak/realms/" + realm
	internalIssuer := strings.TrimRight(a.config.KeycloakURL, "/") + "/realms/" + realm
	return &OIDCConfig{
		ClientID:         clientID,
		Issuer:           issuer,
		AuthorizationURL: issuer + "/protocol/openid-connect/auth",
		TokenURL:         internalIssuer + "/protocol/openid-connect/token",
		JWKSURL:          internalIssuer + "/protocol/openid-connect/certs",
		RedirectURI:      redirectURI,
	}, nil
}

type tokenResponse struct {
	IDToken     string `json:"id_token"`
	AccessToken string `json:"access_token"`
	ExpiresIn   int64  `json:"expires_in"`
}

func (a *App) exchangeCode(ctx context.Context, oidc *OIDCConfig, code, verifier string) (*tokenResponse, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {oidc.RedirectURI},
		"client_id":     {oidc.ClientID},
		"client_secret": {a.config.ClientSecret},
		"code_verifier": {verifier},
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, oidc.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := a.oidcClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxOIDCResponse))
	if err != nil {
		return nil, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("Keycloak rechazó el intercambio de código (HTTP %d)", response.StatusCode)
	}
	var tokens tokenResponse
	if err := json.Unmarshal(body, &tokens); err != nil {
		return nil, errors.New("respuesta de token inválida")
	}
	if tokens.IDToken == "" {
		return nil, errors.New("Keycloak no devolvió id_token")
	}
	return &tokens, nil
}

type jwkSet struct {
	Keys []jwk `json:"keys"`
}

type jwk struct {
	KID string `json:"kid"`
	KTY string `json:"kty"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
}

type cachedJWKS struct {
	keys      map[string]*rsa.PublicKey
	fetchedAt time.Time
}

type jwksCache struct {
	mu      sync.Mutex
	client  *http.Client
	entries map[string]*cachedJWKS
	now     func() time.Time
}

func newJWKSCache(client *http.Client) *jwksCache {
	return &jwksCache{
		client:  client,
		entries: make(map[string]*cachedJWKS),
		now:     time.Now,
	}
}

func (c *jwksCache) key(ctx context.Context, uri, kid string) (*rsa.PublicKey, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.entries[uri]
	if entry != nil && c.now().Sub(entry.fetchedAt) < jwksTTL {
		if key := pickKey(entry.keys, kid); key != nil {
			return key, nil
		}
	}
	fetched, err := c.fetch(ctx, uri)
	if err != nil {
		if entry != nil {
			if key := pickKey(entry.keys, kid); key != nil {
				return key, nil
			}
		}
		return nil, err
	}
	c.entries[uri] = fetched
	if key := pickKey(fetched.keys, kid); key != nil {
		return key, nil
	}
	return nil, errors.New("JWKS no contiene la clave del token")
}

func pickKey(keys map[string]*rsa.PublicKey, kid string) *rsa.PublicKey {
	if kid != "" {
		return keys[kid]
	}
	if len(keys) == 1 {
		for _, key := range keys {
			return key
		}
	}
	return nil
}

func (c *jwksCache) fetch(ctx context.Context, uri string) (*cachedJWKS, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
	if err != nil {
		return nil, err
	}
	response, err := c.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxOIDCResponse))
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("JWKS respondió HTTP %d", response.StatusCode)
	}
	var set jwkSet
	if err := json.Unmarshal(body, &set); err != nil {
		return nil, err
	}
	keys := make(map[string]*rsa.PublicKey)
	for _, item := range set.Keys {
		if item.KTY != "RSA" || (item.Use != "" && item.Use != "sig") {
			continue
		}
		if item.Alg != "" && item.Alg != "RS256" {
			continue
		}
		key, parseErr := parseRSAKey(item)
		if parseErr != nil {
			continue
		}
		keyID := item.KID
		if keyID == "" {
			keyID = fmt.Sprintf("key-%d", len(keys))
		}
		keys[keyID] = key
	}
	if len(keys) == 0 {
		return nil, errors.New("JWKS no contiene claves RSA válidas")
	}
	return &cachedJWKS{keys: keys, fetchedAt: c.now()}, nil
}

func parseRSAKey(item jwk) (*rsa.PublicKey, error) {
	modulusBytes, err := base64.RawURLEncoding.DecodeString(item.N)
	if err != nil {
		return nil, err
	}
	exponentBytes, err := base64.RawURLEncoding.DecodeString(item.E)
	if err != nil {
		return nil, err
	}
	if len(modulusBytes) == 0 || len(exponentBytes) == 0 || len(exponentBytes) > 4 {
		return nil, errors.New("clave RSA inválida")
	}
	exponent := 0
	for _, value := range exponentBytes {
		exponent = exponent<<8 | int(value)
	}
	if exponent < 3 {
		return nil, errors.New("exponente RSA inválido")
	}
	return &rsa.PublicKey{N: new(big.Int).SetBytes(modulusBytes), E: exponent}, nil
}

func (a *App) verifyIDToken(ctx context.Context, raw string, oidc *OIDCConfig, nonce string) (jwt.MapClaims, error) {
	parser := jwt.NewParser(
		jwt.WithValidMethods([]string{"RS256"}),
		jwt.WithIssuer(oidc.Issuer),
		jwt.WithAudience(oidc.ClientID),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
	)
	claims := jwt.MapClaims{}
	token, err := parser.ParseWithClaims(raw, claims, func(token *jwt.Token) (any, error) {
		kid, _ := token.Header["kid"].(string)
		return a.jwks.key(ctx, oidc.JWKSURL, kid)
	})
	if err != nil {
		return nil, err
	}
	if !token.Valid {
		return nil, errors.New("token inválido")
	}
	subject, _ := claims["sub"].(string)
	if subject == "" {
		return nil, errors.New("token sin sub")
	}
	tokenNonce, _ := claims["nonce"].(string)
	if subtle.ConstantTimeCompare([]byte(tokenNonce), []byte(nonce)) != 1 {
		return nil, errors.New("nonce inválido")
	}
	return claims, nil
}
