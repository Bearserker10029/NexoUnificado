package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// Tipos de institución. "colegio" activa las reglas para menores de edad:
// consentimiento del apoderado, contactos restringidos y sin Asistente IA
// salvo que el proveedor lo admita (se decide en tenants/registry.json).
const (
	kindSuperior = "superior"
	kindColegio  = "colegio"
)

// TenantInfo es lo que el aula necesita saber de cada institución.
type TenantInfo struct {
	Name        string
	DisplayName string
	Kind        string
	// MinorsPeerChat permite que los menores se escriban entre compañeros de
	// una misma sección. Por defecto solo pueden contactar a sus docentes.
	MinorsPeerChat bool
}

func (t *TenantInfo) isSchool() bool { return t != nil && t.Kind == kindColegio }

// Config contiene únicamente configuración de despliegue. Las personas y sus
// grupos se resuelven desde la sesión existente de Nexo.
type Config struct {
	Port            string
	DataDir         string
	SessionSecret   string
	NextcloudURL    string
	NextcloudHost   string
	Tenants         map[string]*TenantInfo
	Location        *time.Location
	UpstreamTimeout time.Duration
}

func envDefault(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func loadConfig() (*Config, error) {
	secret := strings.TrimSpace(os.Getenv("VOIP_SESSION_SECRET"))
	if secret == "" {
		return nil, errors.New("falta la variable de entorno VOIP_SESSION_SECRET")
	}
	location, err := time.LoadLocation(envDefault("EDUCATION_TIMEZONE", "America/Lima"))
	if err != nil {
		return nil, fmt.Errorf("zona horaria inválida: %w", err)
	}
	tenants, err := loadTenants(strings.TrimSpace(os.Getenv("NEXO_TENANTS")))
	if err != nil {
		return nil, err
	}
	return &Config{
		Port:            envDefault("PORT", "8080"),
		DataDir:         envDefault("EDUCATION_DATA_DIR", "/data"),
		SessionSecret:   secret,
		NextcloudURL:    strings.TrimRight(strings.TrimSpace(os.Getenv("NEXTCLOUD_INTERNAL_URL")), "/"),
		NextcloudHost:   strings.TrimSpace(os.Getenv("NEXTCLOUD_HOST")),
		Tenants:         tenants,
		Location:        location,
		UpstreamTimeout: 5 * time.Second,
	}, nil
}

// loadTenants lee el registro y conserva solo las instituciones educativas:
// las empresas del mismo registro no tienen aula.
func loadTenants(path string) (map[string]*TenantInfo, error) {
	tenants := map[string]*TenantInfo{}
	if path == "" {
		return tenants, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("no se pudo leer NEXO_TENANTS: %w", err)
	}
	var payload struct {
		Tenants []struct {
			Name            string   `json:"name"`
			DisplayName     string   `json:"display_name"`
			OrgType         string   `json:"org_type"`
			InstitutionKind string   `json:"institution_kind"`
			Services        []string `json:"services"`
			Minors          struct {
				PeerChat bool `json:"peer_chat"`
			} `json:"minors"`
		} `json:"tenants"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("NEXO_TENANTS no es JSON válido: %w", err)
	}
	for _, item := range payload.Tenants {
		name := strings.ToLower(strings.TrimSpace(item.Name))
		if !tenantPattern.MatchString(name) {
			return nil, fmt.Errorf("institución inválida en NEXO_TENANTS: %q", item.Name)
		}
		if item.OrgType != "educacion" {
			continue
		}
		kind := item.InstitutionKind
		if kind == "" {
			kind = kindSuperior
		}
		if kind != kindSuperior && kind != kindColegio {
			return nil, fmt.Errorf("institution_kind inválido en %s: %q", name, kind)
		}
		tenants[name] = &TenantInfo{Name: name, DisplayName: item.DisplayName, Kind: kind,
			MinorsPeerChat: item.Minors.PeerChat}
	}
	return tenants, nil
}

func (c *Config) knownTenant(name string) bool {
	return name != "" && c.Tenants[name] != nil
}
