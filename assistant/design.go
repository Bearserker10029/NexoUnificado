// SPDX-FileCopyrightText: 2026 Kent Lin, Luis Quillas, Jeniffer Castillo
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"time"
)

// El diseno del personaje (tarjetas y modelos 3D importados) vive en la carpeta
// "Asistente IA" del Nextcloud de cada usuario. El servidor solo hace de puente:
// usa el token del propio usuario, asi que nadie accede a archivos ajenos.
const (
	designFolder   = "Asistente IA"
	maxDesignJSON  = 8 << 20
	maxDesignModel = 128 << 20
)

var designName = regexp.MustCompile(`^(personaje\.json|[A-Za-z0-9_-]{1,80}\.(vrm|zip|img))$`)

type designStore interface {
	Design(ctx context.Context, token, method, name string, body io.Reader, size int64) (*http.Response, error)
}

func (n *NextcloudClient) userID(ctx context.Context, token string) (string, error) {
	response, err := n.get(ctx, "/ocs/v2.php/cloud/user?format=json", token)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil || response.StatusCode != http.StatusOK {
		return "", errors.New("Nextcloud no devolvió el usuario")
	}
	var user struct {
		OCS struct {
			Data struct {
				ID string `json:"id"`
			} `json:"data"`
		} `json:"ocs"`
	}
	if err := json.Unmarshal(raw, &user); err != nil || user.OCS.Data.ID == "" {
		return "", errors.New("usuario de Nextcloud inválido")
	}
	return user.OCS.Data.ID, nil
}

func (n *NextcloudClient) dav(ctx context.Context, token, method, target string, body io.Reader, size int64) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, n.base+target, body)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	if size >= 0 && body != nil {
		request.ContentLength = size
	}
	if n.host != "" {
		request.Host = n.host
	}
	return n.longClient.Do(request)
}

// Design lee (GET), guarda (PUT) o borra (DELETE) un archivo del diseno del usuario.
func (n *NextcloudClient) Design(ctx context.Context, token, method, name string, body io.Reader, size int64) (*http.Response, error) {
	uid, err := n.userID(ctx, token)
	if err != nil {
		return nil, err
	}
	folder := "/remote.php/dav/files/" + url.PathEscape(uid) + "/" + url.PathEscape(designFolder)
	if method == http.MethodPut {
		// 201 si se creo, 405 si ya existia: ambos sirven.
		if response, err := n.dav(ctx, token, "MKCOL", folder, nil, -1); err == nil {
			response.Body.Close()
		}
	}
	return n.dav(ctx, token, method, folder+"/"+url.PathEscape(name), body, size)
}

func (a *App) design(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	name := r.PathValue("name")
	if !designName.MatchString(name) {
		writeJSONError(w, http.StatusBadRequest, "Nombre de archivo inválido.")
		return
	}
	companies, err := a.tenants()
	if err != nil {
		writeJSONError(w, http.StatusServiceUnavailable, "No se pudo leer la configuración de las empresas.")
		return
	}
	if _, ok := companies[tenant]; !ok {
		writeJSONError(w, http.StatusNotFound, "Empresa desconocida.")
		return
	}
	user, filesID := a.userForRequest(r, tenant)
	if user == nil {
		writeJSONError(w, http.StatusUnauthorized, "La sesión caducó. Vuelve a abrir el asistente.")
		return
	}
	store, ok := a.nextcloud.(designStore)
	if !ok || !a.nextcloud.Enabled() {
		writeJSONError(w, http.StatusServiceUnavailable, "Nextcloud no está disponible.")
		return
	}
	entry, found := a.fileTokens.get(filesID)
	if filesID == "" || !found || entry.Issuer != user.Issuer {
		writeJSONError(w, http.StatusUnauthorized, "La sesión de Nextcloud caducó. Vuelve a abrir el asistente.")
		return
	}
	var body io.Reader
	size := int64(-1)
	if r.Method == http.MethodPut {
		origin := a.config.NexoURL
		if values, present := r.Header["Origin"]; present {
			origin = ""
			if len(values) > 0 {
				origin = values[0]
			}
		}
		if origin != a.config.NexoURL {
			writeJSONError(w, http.StatusForbidden, "Origen inválido.")
			return
		}
		limit := int64(maxDesignModel)
		if name == "personaje.json" {
			limit = maxDesignJSON
		}
		if r.ContentLength < 0 || r.ContentLength > limit {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "El archivo es demasiado grande.")
			return
		}
		body, size = http.MaxBytesReader(w, r.Body, limit), r.ContentLength
	}
	if r.Method == http.MethodDelete {
		origin := r.Header.Get("Origin")
		if origin != a.config.NexoURL {
			writeJSONError(w, http.StatusForbidden, "Origen inválido.")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	response, err := store.Design(ctx, entry.Token, r.Method, name, body, size)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "No se pudo hablar con Nextcloud.")
		return
	}
	defer response.Body.Close()
	switch {
	case r.Method == http.MethodGet && response.StatusCode == http.StatusOK:
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.Copy(w, response.Body)
	case response.StatusCode == http.StatusNotFound:
		writeJSONError(w, http.StatusNotFound, "No existe.")
	case response.StatusCode >= 200 && response.StatusCode < 300:
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		writeJSONError(w, http.StatusBadGateway, "Nextcloud rechazó la operación.")
	}
}
