package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// Alta opcional de la cuenta del proveedor a partir de .env, para que una
// instalación nueva quede lista con "docker compose up". Solo crea: una cuenta
// que ya existe no se toca, aunque cambien las variables.

type providerSeed struct {
	Username, Email, Password string
}

// valid devuelve el motivo por el que no se puede usar la configuración.
func (s providerSeed) valid() error {
	if !usernamePattern.MatchString(s.Username) {
		return errors.New("PROVIDER_ADMIN_USER solo admite minúsculas, números, punto, guion o guion bajo")
	}
	if address, err := mail.ParseAddress(s.Email); err != nil || address.Address != s.Email {
		return errors.New("PROVIDER_ADMIN_EMAIL debe ser un correo válido")
	}
	if length := utf8.RuneCountInString(s.Password); length < 12 || length > 128 {
		return errors.New("PROVIDER_ADMIN_PASSWORD debe tener entre 12 y 128 caracteres")
	}
	return nil
}

// ensureProviderAccount informa si creó la cuenta.
func ensureProviderAccount(ctx context.Context, kc *kcClient, seed providerSeed) (bool, error) {
	token, err := kc.masterToken(ctx)
	if err != nil {
		return false, err
	}
	realm := kcRealm{kc: kc, token: token, path: "/admin/realms/" + providerRealm}
	existing, err := realm.userID(ctx, seed.Username)
	if err != nil || existing != "" {
		return false, err
	}
	groupID, err := realm.groupID(ctx, providerGroup, true)
	if err != nil {
		return false, err
	}
	if _, err := realm.call(ctx, http.MethodPost, "/users", map[string]any{
		"username": seed.Username, "email": seed.Email, "firstName": "Proveedor", "lastName": "Nexo",
		"enabled": true, "emailVerified": true,
		"requiredActions": []string{"CONFIGURE_TOTP"},
		"credentials":     []map[string]any{{"type": "password", "value": seed.Password, "temporary": true}},
	}); err != nil {
		return false, err
	}
	userID, err := realm.userID(ctx, seed.Username)
	if err == nil && userID == "" {
		err = errors.New("la cuenta creada no aparece en Keycloak")
	}
	if err != nil {
		return false, err
	}
	if err := realm.setMembership(ctx, userID, groupID, true); err != nil {
		// Sin el grupo la cuenta no sirve y bloquearía el siguiente intento.
		_, deleteErr := realm.call(ctx, http.MethodDelete, "/users/"+url.PathEscape(userID), nil)
		return false, errors.Join(err, deleteErr)
	}
	return true, nil
}

// seedProviderAccount reintenta mientras Keycloak termina de arrancar.
func (a *App) seedProviderAccount(ctx context.Context) {
	seed := providerSeed{
		Username: strings.ToLower(strings.TrimSpace(a.config.ProviderUser)),
		Email:    strings.TrimSpace(a.config.ProviderEmail),
		Password: a.config.ProviderPassword,
	}
	if seed.Username == "" && seed.Email == "" && seed.Password == "" {
		return
	}
	if err := seed.valid(); err != nil {
		log.Printf("proveedor: no se creó la cuenta desde .env: %v", err)
		return
	}
	if a.config.KCAdminPass == "" {
		log.Print("proveedor: no se creó la cuenta desde .env: falta KC_ADMIN_PASSWORD")
		return
	}
	var last error
	for attempt := 0; attempt < 60; attempt++ {
		attemptCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		created, err := ensureProviderAccount(attemptCtx, a.kc, seed)
		cancel()
		if err == nil {
			if created {
				log.Printf("proveedor: cuenta %s creada desde .env; cambia la clave y configura TOTP al entrar", seed.Username)
			} else {
				log.Printf("proveedor: la cuenta %s ya existe; no se modificó", seed.Username)
			}
			return
		}
		last = err
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
	log.Printf("proveedor: no se pudo crear la cuenta desde .env: %v", last)
}
