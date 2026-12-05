package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config contiene únicamente configuración de despliegue. Las personas y sus
// grupos se resuelven desde la sesión existente de Nexo.
type Config struct {
	Port            string
	DataDir         string
	MaxUploadBytes  int64
	SessionSecret   string
	NextcloudURL    string
	NextcloudHost   string
	Tenants         map[string]bool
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
	megabytes, err := strconv.ParseInt(envDefault("TRAINING_MAX_UPLOAD_MB", "500"), 10, 64)
	if err != nil || megabytes < 1 || megabytes > 4096 {
		return nil, errors.New("TRAINING_MAX_UPLOAD_MB debe estar entre 1 y 4096")
	}
	tenants, err := loadTenantNames(strings.TrimSpace(os.Getenv("NEXO_TENANTS")))
	if err != nil {
		return nil, err
	}
	return &Config{
		Port:            envDefault("PORT", "8080"),
		DataDir:         envDefault("TRAINING_DATA_DIR", "/data"),
		MaxUploadBytes:  megabytes << 20,
		SessionSecret:   secret,
		NextcloudURL:    strings.TrimRight(strings.TrimSpace(os.Getenv("NEXTCLOUD_INTERNAL_URL")), "/"),
		NextcloudHost:   strings.TrimSpace(os.Getenv("NEXTCLOUD_HOST")),
		Tenants:         tenants,
		UpstreamTimeout: 5 * time.Second,
	}, nil
}

func loadTenantNames(path string) (map[string]bool, error) {
	tenants := map[string]bool{}
	if path == "" {
		return tenants, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("no se pudo leer NEXO_TENANTS: %w", err)
	}
	var payload struct {
		Tenants []struct {
			Name string `json:"name"`
		} `json:"tenants"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("NEXO_TENANTS no es JSON válido: %w", err)
	}
	for _, item := range payload.Tenants {
		name := strings.ToLower(strings.TrimSpace(item.Name))
		if !tenantPattern.MatchString(name) {
			return nil, fmt.Errorf("empresa inválida en NEXO_TENANTS: %q", item.Name)
		}
		tenants[name] = true
	}
	return tenants, nil
}

func (c *Config) knownTenant(name string) bool {
	return name != "" && c.Tenants[name]
}
