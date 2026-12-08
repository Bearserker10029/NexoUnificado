package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const maxKCResponse = 4 << 20

type kcClient struct {
	base        string
	client      *http.Client
	adminUser   string
	adminPass   string
	tenantOrder []string
}

type kcHTTPError struct {
	Status int
}

func (e *kcHTTPError) Error() string {
	return fmt.Sprintf("Keycloak respondió HTTP %d", e.Status)
}

func newKCClient(base, adminUser, adminPass string, tenantOrder []string) *kcClient {
	return &kcClient{
		base:        strings.TrimRight(base, "/"),
		client:      newInternalHTTPClient(10 * time.Second),
		adminUser:   adminUser,
		adminPass:   adminPass,
		tenantOrder: append([]string(nil), tenantOrder...),
	}
}

func (k *kcClient) request(ctx context.Context, method, path, bearer string, body any) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(ctx, method, k.base+path, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		request.Header.Set("Authorization", "Bearer "+bearer)
	}
	response, err := k.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxKCResponse))
	if err != nil {
		return nil, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, &kcHTTPError{Status: response.StatusCode}
	}
	return raw, nil
}

func (k *kcClient) masterToken(ctx context.Context) (string, error) {
	form := url.Values{
		"grant_type": {"password"},
		"client_id":  {"admin-cli"},
		"username":   {k.adminUser},
		"password":   {k.adminPass},
	}
	request, err := http.NewRequestWithContext(
		ctx, http.MethodPost, k.base+"/realms/master/protocol/openid-connect/token",
		strings.NewReader(form.Encode()),
	)
	if err != nil {
		return "", err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := k.client.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxKCResponse))
	if err != nil {
		return "", err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", &kcHTTPError{Status: response.StatusCode}
	}
	var payload struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil || payload.AccessToken == "" {
		return "", errors.New("respuesta de token de administración inválida")
	}
	return payload.AccessToken, nil
}

type kcUser struct {
	ID              string `json:"id"`
	Username        string `json:"username"`
	FirstName       string `json:"firstName"`
	LastName        string `json:"lastName"`
	Email           string `json:"email"`
	TOTP            bool   `json:"totp"`
	RequiredActions []any  `json:"requiredActions"`
}

type kcGroup struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path string `json:"path"`
}

func (k *kcClient) searchUsers(ctx context.Context, realm, token string, params url.Values) ([]map[string]any, error) {
	path := "/admin/realms/" + url.PathEscape(realm) + "/users?" + params.Encode()
	raw, err := k.request(ctx, http.MethodGet, path, token, nil)
	if err != nil {
		return nil, err
	}
	var users []map[string]any
	if err := json.Unmarshal(raw, &users); err != nil {
		return nil, err
	}
	return users, nil
}

func (k *kcClient) findLoginProvider(ctx context.Context, identifier string) (int, error) {
	token, err := k.masterToken(ctx)
	if err != nil {
		return 0, err
	}
	realms := []struct {
		realm      string
		providerID int
	}{{realm: "nexo", providerID: 1}}
	for index, name := range k.tenantOrder {
		realms = append(realms, struct {
			realm      string
			providerID int
		}{realm: "nexo-" + name, providerID: index + 2})
	}
	for _, realm := range realms {
		for _, search := range []url.Values{
			{"username": {identifier}, "exact": {"true"}},
			{"email": {identifier}, "exact": {"true"}},
		} {
			users, err := k.searchUsers(ctx, realm.realm, token, search)
			if err != nil {
				return 0, err
			}
			if len(users) == 0 {
				continue
			}
			// El segundo factor solo es obligatorio para administradores y proveedor.
			if err := k.requireAdminTOTP(ctx, realm.realm, token, users[0]); err != nil {
				return 0, err
			}
			return realm.providerID, nil
		}
	}
	return 0, nil
}

// requireAdminTOTP exige TOTP a las cuentas del proveedor (realm "nexo") y a
// los miembros de <empresa>-administradores; el resto entra solo con contraseña.
func (k *kcClient) requireAdminTOTP(ctx context.Context, realm, token string, candidate map[string]any) error {
	tenant, isTenant := strings.CutPrefix(realm, "nexo-")
	if !isTenant {
		return k.requireTOTP(ctx, realm, token, candidate)
	}
	userID, _ := candidate["id"].(string)
	if userID == "" {
		return nil
	}
	raw, err := k.request(ctx, http.MethodGet,
		"/admin/realms/"+url.PathEscape(realm)+"/users/"+url.PathEscape(userID)+"/groups", token, nil)
	if err != nil {
		return err
	}
	var groups []kcGroup
	if err := json.Unmarshal(raw, &groups); err != nil {
		return err
	}
	for _, group := range groups {
		if group.Name == tenant+"-administradores" {
			return k.requireTOTP(ctx, realm, token, candidate)
		}
	}
	return nil
}

func (k *kcClient) requireTOTP(ctx context.Context, realm, token string, candidate map[string]any) error {
	userID, _ := candidate["id"].(string)
	if userID == "" {
		return nil
	}
	if totp, _ := candidate["totp"].(bool); totp {
		return nil
	}
	path := "/admin/realms/" + url.PathEscape(realm) + "/users/" + url.PathEscape(userID)
	raw, err := k.request(ctx, http.MethodGet, path, token, nil)
	if err != nil {
		return err
	}
	var user map[string]any
	if err := json.Unmarshal(raw, &user); err != nil {
		return err
	}
	if totp, _ := user["totp"].(bool); totp {
		return nil
	}
	actions, _ := user["requiredActions"].([]any)
	for _, action := range actions {
		if action == "CONFIGURE_TOTP" {
			return nil
		}
	}
	user["requiredActions"] = append(actions, "CONFIGURE_TOTP")
	_, err = k.request(ctx, http.MethodPut, path, token, user)
	return err
}
