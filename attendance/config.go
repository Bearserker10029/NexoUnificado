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
// grupos se resuelven desde la sesión existente de Nexo, nunca desde .env.
type Config struct {
	Port            string
	DBHost          string
	DBPort          int
	DBName          string
	DBUser          string
	DBPassword      string
	SessionSecret   string
	NextcloudURL    string
	NextcloudHost   string
	TenantsFile     string
	Tenants         map[string]bool
	Location        *time.Location
	UpstreamTimeout time.Duration
}

func envDefault(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func envRequired(name string) (string, error) {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value, nil
	}
	return "", fmt.Errorf("falta la variable de entorno %s", name)
}

func loadConfig() (*Config, error) {
	sessionSecret, err := envRequired("VOIP_SESSION_SECRET")
	if err != nil {
		return nil, err
	}
	dbPassword, err := envRequired("ATTENDANCE_DB_PASSWORD")
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(envDefault("ATTENDANCE_DB_PORT", "3306"))
	if err != nil || port < 1 || port > 65535 {
		return nil, errors.New("ATTENDANCE_DB_PORT inválido")
	}
	location, err := time.LoadLocation(envDefault("ATTENDANCE_TIMEZONE", "America/Lima"))
	if err != nil {
		return nil, fmt.Errorf("zona horaria inválida: %w", err)
	}
	tenantsFile := strings.TrimSpace(os.Getenv("NEXO_TENANTS"))
	tenants, err := loadTenantNames(tenantsFile)
	if err != nil {
		return nil, err
	}
	return &Config{
		Port:            envDefault("PORT", "8080"),
		DBHost:          envDefault("ATTENDANCE_DB_HOST", "nextcloud-db"),
		DBPort:          port,
		DBName:          envDefault("ATTENDANCE_DB_NAME", "nexo_attendance"),
		DBUser:          envDefault("ATTENDANCE_DB_USER", "nexo_attendance"),
		DBPassword:      dbPassword,
		SessionSecret:   sessionSecret,
		NextcloudURL:    strings.TrimRight(strings.TrimSpace(os.Getenv("NEXTCLOUD_INTERNAL_URL")), "/"),
		NextcloudHost:   strings.TrimSpace(os.Getenv("NEXTCLOUD_HOST")),
		TenantsFile:     tenantsFile,
		Tenants:         tenants,
		Location:        location,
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
