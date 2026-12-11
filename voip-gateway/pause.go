package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// Un servicio desactivado para toda la empresa se representa en Keycloak con el
// grupo <empresa>-pausado-<servicio>: guarda a quienes lo tenían, para
// devolvérselo al reactivarlo. Nextcloud no importa ese grupo, así que el
// servicio desaparece del menú en el siguiente inicio de sesión.

// Solo los servicios cuyo acceso depende únicamente de su grupo.
var pausableServices = []string{"chat", "telefonia", "videoconferencia"}

func companyServiceOptions(data Tenant, paused map[string]bool) []serviceOption {
	var options []serviceOption
	for _, key := range data.Services {
		if slices.Contains(pausableServices, key) {
			options = append(options, serviceOption{Key: key, Label: serviceLabels[key], Enabled: !paused[key]})
		}
	}
	return options
}

func (r kcRealm) pausedServices(ctx context.Context, tenant string) (map[string]bool, error) {
	prefix := tenant + "-pausado-"
	groups, err := r.groups(ctx, "/groups?"+url.Values{"search": {prefix}, "max": {"100"}}.Encode())
	if err != nil {
		return nil, err
	}
	paused := map[string]bool{}
	for _, group := range groups {
		if service, ok := strings.CutPrefix(group.Name, prefix); ok {
			paused[service] = true
		}
	}
	return paused, nil
}

// serviceGroupName es el grupo donde se anota hoy a quien recibe el servicio.
func serviceGroupName(tenant, service string, paused map[string]bool) string {
	if paused[service] {
		return tenant + "-pausado-" + service
	}
	return tenant + "-servicio-" + service
}

// setServicePaused mueve a todos los miembros entre el grupo activo y el de
// reserva. Se puede repetir sin daño si una ejecución anterior quedó a medias.
func setServicePaused(ctx context.Context, realm kcRealm, tenant, service string, pause bool) error {
	active := tenant + "-servicio-" + service
	reserve := tenant + "-pausado-" + service
	activeID, err := realm.groupID(ctx, active, true)
	if err != nil {
		return err
	}
	if pause {
		reserveID, err := realm.groupID(ctx, reserve, true)
		if err != nil {
			return err
		}
		return realm.moveMembers(ctx, activeID, reserveID)
	}
	reserveID, err := realm.groupID(ctx, reserve, false)
	if err != nil {
		return err
	}
	if err := realm.moveMembers(ctx, reserveID, activeID); err != nil {
		return err
	}
	_, err = realm.call(ctx, http.MethodDelete, "/groups/"+url.PathEscape(reserveID), nil)
	return err
}

func (r kcRealm) moveMembers(ctx context.Context, from, to string) error {
	moved := map[string]bool{}
	for {
		raw, err := r.call(ctx, http.MethodGet, "/groups/"+url.PathEscape(from)+"/members?max=100", nil)
		if err != nil {
			return err
		}
		var users []kcUser
		if err := json.Unmarshal(raw, &users); err != nil {
			return err
		}
		progress := false
		for _, user := range users {
			if moved[user.ID] {
				continue
			}
			if err := r.setMembership(ctx, user.ID, to, true); err != nil {
				return err
			}
			if err := r.setMembership(ctx, user.ID, from, false); err != nil {
				return err
			}
			moved[user.ID], progress = true, true
		}
		if !progress {
			return nil
		}
	}
}

// updateCompanyServices deja activos exactamente los servicios marcados.
func updateCompanyServices(ctx context.Context, realm kcRealm, tenant string, data Tenant, wanted []string) error {
	paused, err := realm.pausedServices(ctx, tenant)
	if err != nil {
		return err
	}
	for _, option := range companyServiceOptions(data, paused) {
		want := slices.Contains(wanted, option.Key)
		// Un servicio que sigue desactivado se repasa por si quedó alguien activo.
		if want && option.Enabled {
			continue
		}
		if err := setServicePaused(ctx, realm, tenant, option.Key, !want); err != nil {
			return err
		}
	}
	return nil
}
