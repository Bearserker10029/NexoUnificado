package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
)

const (
	prefix   = "/airi"
	clientID = "nexo-assistant"
	authAge  = 300
	maxBody  = 32 * 1024
)

type Tenant struct {
	Name        string          `json:"name"`
	DisplayName string          `json:"display_name"`
	AIProvider  json.RawMessage `json:"ai_provider"`
}

func (t Tenant) AIEnabled() bool {
	if len(t.AIProvider) == 0 {
		return true
	}
	return strings.TrimSpace(string(t.AIProvider)) != "null"
}

type Config struct {
	NexoURL       string
	Callback      string
	KeycloakURL   string
	RegistryPath  string
	ConfigPath    string
	StageDir      string
	SessionSecret string
	NextcloudURL  string
	NextcloudHost string
	GeminiAPIKey  string
	GeminiModel   string
	GeminiAPIKeys string
	GroqAPIKey    string
	GroqModel     string
	GroqAPIKeys   string
	Port          string
	PocketTTSURL  string
}

func envRequired(name string) (string, error) {
	value, ok := os.LookupEnv(name)
	if !ok || value == "" {
		return "", &configError{Name: name}
	}
	return value, nil
}

type configError struct{ Name string }

func (e *configError) Error() string { return "falta la variable de entorno " + e.Name }

func envDefault(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func loadConfig() (*Config, error) {
	nexoURL, err := envRequired("NEXO_URL")
	if err != nil {
		return nil, err
	}
	nexoURL = strings.TrimRight(nexoURL, "/")
	secret := os.Getenv("AI_SESSION_SECRET")
	if secret == "" {
		buffer := make([]byte, 32)
		if _, err := rand.Read(buffer); err != nil {
			return nil, err
		}
		secret = hex.EncodeToString(buffer)
	}
	dataDir := envDefault("ASSISTANT_DATA", "/data")
	port := envDefault("PORT", "8000")
	return &Config{
		NexoURL:       nexoURL,
		Callback:      nexoURL + prefix + "/callback",
		KeycloakURL:   envDefault("KEYCLOAK_INTERNAL_URL", "http://keycloak:8080"),
		RegistryPath:  envDefault("ASSISTANT_REGISTRY", "/tenants/registry.json"),
		ConfigPath:    dataDir + "/tenant-config.json",
		StageDir:      envDefault("ASSISTANT_STAGE", "/app/stage"),
		SessionSecret: secret,
		NextcloudURL:  strings.TrimRight(os.Getenv("NEXTCLOUD_INTERNAL_URL"), "/"),
		NextcloudHost: os.Getenv("NEXTCLOUD_HOST"),
		GeminiAPIKey:  strings.TrimSpace(os.Getenv("GEMINI_API_KEY")),
		GeminiModel:   envDefault("GEMINI_MODEL", "gemini-3.5-flash-lite"),
		GeminiAPIKeys: os.Getenv("GEMINI_API_KEYS"),
		GroqAPIKey:    strings.TrimSpace(os.Getenv("GROQ_API_KEY")),
		GroqModel:     envDefault("GROQ_MODEL", "openai/gpt-oss-20b"),
		GroqAPIKeys:   os.Getenv("GROQ_API_KEYS"),
		Port:          port,
		PocketTTSURL:  envDefault("POCKET_TTS_URL", "http://pocket-tts:8000"),
	}, nil
}
