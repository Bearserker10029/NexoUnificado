package main

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config agrupa todos los parametros del shell. Todo llega por variables de
// entorno para que la imagen del contenedor sea inmutable y el administrador
// pueda cambiar la ruta publicada (/workspace/) sin recompilar.
type Config struct {
	Port            string
	BasePath        string
	NexoURL         string
	LoginURL        string
	DataDir         string
	AppsFile        string
	TenantsFile     string
	VoipSecret      string
	AssistantSecret string
	NextcloudURL    string
	NextcloudHost   string
	IdentityScope   string
	MaxTabs         int
	MaxStateBytes   int64
	UpstreamTimeout time.Duration
	IframeSandbox   string
}

func envDefault(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

// normalizeBasePath deja la ruta publica con barras en los dos extremos:
// "/workspace/" -> "/workspace/"; "/" se conserva. Solo se aceptan letras,
// digitos, barra, guion y guion bajo: la ruta puede venir de una cabecera
// del proxy y no debe poder inyectar caracteres en las URLs del HTML.
func normalizeBasePath(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || value == "/" {
		return "/"
	}
	if !strings.HasPrefix(value, "/") {
		value = "/" + value
	}
	if !strings.HasSuffix(value, "/") {
		value += "/"
	}
	for _, character := range value {
		switch {
		case character >= 'a' && character <= 'z':
		case character >= 'A' && character <= 'Z':
		case character >= '0' && character <= '9':
		case character == '/' || character == '-' || character == '_':
		default:
			return "/"
		}
	}
	return value
}

func loadConfig() (*Config, error) {
	maxTabs := 24
	if raw := strings.TrimSpace(os.Getenv("NEXO_WORKSPACE_MAX_TABS")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 64 {
			return nil, errors.New("NEXO_WORKSPACE_MAX_TABS invalido")
		}
		maxTabs = parsed
	}
	scope := strings.ToLower(envDefault("NEXO_WORKSPACE_IDENTITY_SCOPE", "global"))
	if scope != "global" && scope != "realm" {
		return nil, errors.New("NEXO_WORKSPACE_IDENTITY_SCOPE debe ser 'global' o 'realm'")
	}
	return &Config{
		Port:            envDefault("PORT", "8080"),
		BasePath:        normalizeBasePath(envDefault("NEXO_WORKSPACE_BASE_PATH", "/docs/workspace/")),
		NexoURL:         strings.TrimRight(envDefault("NEXO_URL", "https://localhost:8443"), "/"),
		LoginURL:        envDefault("NEXO_WORKSPACE_LOGIN_URL", "/voip-sso/entrar"),
		DataDir:         envDefault("NEXO_WORKSPACE_DATA", "/data"),
		AppsFile:        envDefault("NEXO_WORKSPACE_APPS", "/config/apps.json"),
		TenantsFile:     envDefault("NEXO_WORKSPACE_TENANTS", "/tenants/registry.json"),
		VoipSecret:      strings.TrimSpace(os.Getenv("VOIP_SESSION_SECRET")),
		AssistantSecret: strings.TrimSpace(os.Getenv("AI_SESSION_SECRET")),
		NextcloudURL:    strings.TrimRight(strings.TrimSpace(os.Getenv("NEXTCLOUD_INTERNAL_URL")), "/"),
		NextcloudHost:   strings.TrimSpace(os.Getenv("NEXTCLOUD_HOST")),
		IdentityScope:   scope,
		MaxTabs:         maxTabs,
		MaxStateBytes:   64 << 10,
		UpstreamTimeout: 5 * time.Second,
		IframeSandbox:   strings.TrimSpace(os.Getenv("NEXO_WORKSPACE_IFRAME_SANDBOX")),
	}, nil
}
