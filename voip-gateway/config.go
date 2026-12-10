package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Tenant is the subset of tenants/registry.json used by the gateway.
type Tenant struct {
	Name        string          `json:"name"`
	DisplayName string          `json:"display_name"`
	RangePrefix int             `json:"range_prefix"`
	Services    []string        `json:"services"`
	AIProvider  json.RawMessage `json:"ai_provider"`
	// OrgType es "empresa" (por defecto) o "educacion". InstitutionKind solo
	// aplica a educación: "colegio" atiende menores de edad.
	OrgType         string `json:"org_type"`
	InstitutionKind string `json:"institution_kind"`
}

// IsEducation indica si la organización es una institución educativa.
func (t Tenant) IsEducation() bool { return t.OrgType == "educacion" }

// EducationRoles son los grupos de Keycloak (sin el prefijo de la
// institución) que dan acceso al aula. Los apoderados solo existen en colegios.
func (t Tenant) EducationRoles() []string {
	if !t.IsEducation() {
		return nil
	}
	roles := []string{"docentes", "alumnos"}
	if t.InstitutionKind == "colegio" {
		roles = append(roles, "apoderados")
	}
	return roles
}

// HasAssistantService mirrors the Python check
// `TENANTS[tenant].get("ai_provider", "gemini") is not None`.
func (t Tenant) HasAssistantService() bool {
	if len(t.AIProvider) == 0 {
		return true
	}
	return strings.TrimSpace(string(t.AIProvider)) != "null"
}

type Config struct {
	NexoURL       string
	ClientSecret  string
	SessionSecret string
	AMI           AMIConfig
	SyncSecret    string
	KCAdminUser   string
	KCAdminPass   string
	KeycloakURL   string
	Tenants       map[string]Tenant
	TenantOrder   []string
	Port          string

	// Cuenta opcional del proveedor que se crea al arrancar.
	ProviderUser     string
	ProviderEmail    string
	ProviderPassword string
}

type AMIConfig struct {
	Host   string
	Port   int
	User   string
	Secret string
}

func envRequired(name string) (string, error) {
	value, ok := os.LookupEnv(name)
	if !ok || value == "" {
		return "", fmt.Errorf("falta la variable de entorno %s", name)
	}
	return value, nil
}

func loadConfig() (*Config, error) {
	nexoURL, err := envRequired("NEXO_URL")
	if err != nil {
		return nil, err
	}
	clientSecret, err := envRequired("KC_VOIP_CLIENT_SECRET")
	if err != nil {
		return nil, err
	}
	sessionSecret, err := envRequired("VOIP_SESSION_SECRET")
	if err != nil {
		return nil, err
	}
	amiUser, err := envRequired("VOIP_AMI_USER")
	if err != nil {
		return nil, err
	}
	amiSecret, err := envRequired("VOIP_AMI_SECRET")
	if err != nil {
		return nil, err
	}
	amiPort := 5038
	if raw := strings.TrimSpace(os.Getenv("VOIP_AMI_PORT")); raw != "" {
		parsed, parseErr := strconv.Atoi(raw)
		if parseErr != nil || parsed < 1 || parsed > 65535 {
			return nil, errors.New("VOIP_AMI_PORT inválido")
		}
		amiPort = parsed
	}
	tenants, order, err := loadTenants(os.Getenv("NEXO_TENANTS"))
	if err != nil {
		return nil, err
	}
	port := strings.TrimSpace(os.Getenv("PORT"))
	if port == "" {
		port = "5000"
	}
	return &Config{
		NexoURL:       strings.TrimRight(nexoURL, "/"),
		ClientSecret:  clientSecret,
		SessionSecret: sessionSecret,
		AMI: AMIConfig{
			Host:   envDefault("VOIP_AMI_HOST", "asterisk"),
			Port:   amiPort,
			User:   amiUser,
			Secret: amiSecret,
		},
		SyncSecret:  os.Getenv("NEXO_SYNC_SECRET"),
		KCAdminUser: envDefault("KC_ADMIN_USER", ""),
		KCAdminPass: os.Getenv("KC_ADMIN_PASSWORD"),
		KeycloakURL: envDefault("KEYCLOAK_INTERNAL_URL", "http://keycloak:8080"),
		Tenants:     tenants,
		TenantOrder: order,
		Port:        port,

		ProviderUser:     os.Getenv("PROVIDER_ADMIN_USER"),
		ProviderEmail:    os.Getenv("PROVIDER_ADMIN_EMAIL"),
		ProviderPassword: os.Getenv("PROVIDER_ADMIN_PASSWORD"),
	}, nil
}

func envDefault(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func loadTenants(path string) (map[string]Tenant, []string, error) {
	if strings.TrimSpace(path) == "" {
		return map[string]Tenant{}, nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("no se pudo leer NEXO_TENANTS: %w", err)
	}
	var registry struct {
		Tenants []Tenant `json:"tenants"`
	}
	if err := json.Unmarshal(raw, &registry); err != nil {
		return nil, nil, fmt.Errorf("NEXO_TENANTS no es JSON válido: %w", err)
	}
	tenants := make(map[string]Tenant, len(registry.Tenants))
	order := make([]string, 0, len(registry.Tenants))
	for _, tenant := range registry.Tenants {
		if tenant.Name == "" {
			return nil, nil, errors.New("NEXO_TENANTS contiene una empresa sin nombre")
		}
		tenants[tenant.Name] = tenant
		order = append(order, tenant.Name)
	}
	return tenants, order, nil
}
