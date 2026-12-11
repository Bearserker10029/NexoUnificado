package main

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// Un servicio desactivado para toda la empresa se marca en Keycloak con el grupo
// vacío <empresa>-pausado-<servicio>. Los grupos de cada persona no cambian: el
// gateway bloquea el acceso y Nextcloud oculta la opción del menú, sin que nadie
// tenga que volver a iniciar sesión.

var toggleableServices = []string{"chat", "telefonia", "videoconferencia", "capacitacion", "asistente-ia"}

// disabledTTL limita las consultas a Keycloak; es lo que tarda en notarse un cambio.
const disabledTTL = 5 * time.Second

type disabledCache struct {
	mu      sync.Mutex
	entries map[string]disabledEntry
}

type disabledEntry struct {
	services map[string]bool
	expires  time.Time
}

func companyServiceOptions(data Tenant, disabled map[string]bool) []serviceOption {
	options := serviceOptions(data, func(key string) bool { return !disabled[key] })
	return slices.DeleteFunc(options, func(o serviceOption) bool { return !slices.Contains(toggleableServices, o.Key) })
}

func (r kcRealm) disabledServices(ctx context.Context, tenant string) (map[string]bool, error) {
	prefix := tenant + "-pausado-"
	groups, err := r.groups(ctx, "/groups?"+url.Values{"search": {prefix}, "max": {"100"}}.Encode())
	if err != nil {
		return nil, err
	}
	disabled := map[string]bool{}
	for _, group := range groups {
		if service, ok := strings.CutPrefix(group.Name, prefix); ok {
			disabled[service] = true
		}
	}
	return disabled, nil
}

// updateCompanyServices deja activos exactamente los servicios marcados.
func updateCompanyServices(ctx context.Context, realm kcRealm, tenant string, data Tenant, wanted []string) error {
	disabled, err := realm.disabledServices(ctx, tenant)
	if err != nil {
		return err
	}
	for _, option := range companyServiceOptions(data, disabled) {
		want := slices.Contains(wanted, option.Key)
		if want == option.Enabled {
			continue
		}
		name := tenant + "-pausado-" + option.Key
		id, err := realm.groupID(ctx, name, !want)
		if err != nil {
			return err
		}
		if want {
			if _, err := realm.call(ctx, http.MethodDelete, "/groups/"+url.PathEscape(id), nil); err != nil {
				return err
			}
		}
	}
	return nil
}

// disabledFor devuelve los servicios desactivados de la empresa. Si Keycloak no
// responde se conserva el último dato conocido.
func (a *App) disabledFor(ctx context.Context, tenant string) map[string]bool {
	a.disabled.mu.Lock()
	defer a.disabled.mu.Unlock()
	entry := a.disabled.entries[tenant]
	if time.Now().Before(entry.expires) || a.config.KCAdminPass == "" {
		return entry.services
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	token, err := a.kc.masterToken(ctx)
	if err == nil {
		realm := kcRealm{kc: a.kc, token: token, path: "/admin/realms/nexo-" + url.PathEscape(tenant)}
		var services map[string]bool
		if services, err = realm.disabledServices(ctx, tenant); err == nil {
			entry.services = services
		}
	}
	entry.expires = time.Now().Add(disabledTTL)
	if a.disabled.entries == nil {
		a.disabled.entries = map[string]disabledEntry{}
	}
	a.disabled.entries[tenant] = entry
	return entry.services
}

func (a *App) forgetDisabled(tenant string) {
	a.disabled.mu.Lock()
	defer a.disabled.mu.Unlock()
	delete(a.disabled.entries, tenant)
}
