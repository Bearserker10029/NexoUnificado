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
	// maxBody cubre el historial del escenario de AIRI (crece con la charla) y
	// las acciones de archivo (hasta ~100 KB). Debe ir con client_max_body_size
	// de nginx para /airi/.
	maxBody = 512 * 1024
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
	// AIFilesPassword es la clave de las cuentas de servicio "Asistente IA" de
	// Nextcloud (una por empresa: <empresa>.asistente-ia). Vacía = el asistente
	// no puede escribir archivos.
	AIFilesPassword string
	// MeetingTZ es la zona horaria de las videoconferencias programadas (por defecto America/Lima).
	MeetingTZ string
	AnthropicKey    string
	// CollaboraLive activa la edición en vivo de .docx (el asistente aparece
	// como usuario dentro de Collabora). CollaboraWSURL es la dirección interna
	// de Collabora (ws://collabora:9980) y CollaboraInsecure permite un
	// certificado propio si se usa wss://.
	CollaboraLive     bool
	CollaboraWSURL    string
	CollaboraInsecure bool
	AnthropicModel    string
	AnthropicVersion  string
	GeminiAPIKey      string
	GeminiModel       string
	GeminiAPIKeys     string
	GroqAPIKey        string
	GroqModel         string
	GroqAPIKeys       string
	Port              string
	PocketTTSURL      string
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
		NexoURL:           nexoURL,
		Callback:          nexoURL + prefix + "/callback",
		KeycloakURL:       envDefault("KEYCLOAK_INTERNAL_URL", "http://keycloak:8080"),
		RegistryPath:      envDefault("ASSISTANT_REGISTRY", "/tenants/registry.json"),
		ConfigPath:        dataDir + "/tenant-config.json",
		StageDir:          envDefault("ASSISTANT_STAGE", "/app/stage"),
		SessionSecret:     secret,
		NextcloudURL:      strings.TrimRight(os.Getenv("NEXTCLOUD_INTERNAL_URL"), "/"),
		NextcloudHost:     os.Getenv("NEXTCLOUD_HOST"),
		AIFilesPassword:   os.Getenv("AI_FILES_PASSWORD"),
		MeetingTZ:         os.Getenv("MEETING_TZ"),
		AnthropicKey:      strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY")),
		CollaboraLive:     os.Getenv("COLLABORA_LIVE") == "1",
		CollaboraWSURL:    envDefault("COLLABORA_WS_URL", "ws://collabora:9980"),
		CollaboraInsecure: os.Getenv("COLLABORA_INSECURE_TLS") == "1",
		AnthropicModel:    envDefault("ANTHROPIC_MODEL", "claude-sonnet-5-5"),
		AnthropicVersion:  envDefault("ANTHROPIC_VERSION", "2026-10-21"),
		GeminiAPIKey:      strings.TrimSpace(os.Getenv("GEMINI_API_KEY")),
		GeminiModel:       envDefault("GEMINI_MODEL", "gemini-3.5-flash-lite"),
		GeminiAPIKeys:     os.Getenv("GEMINI_API_KEYS"),
		GroqAPIKey:        strings.TrimSpace(os.Getenv("GROQ_API_KEY")),
		GroqModel:         envDefault("GROQ_MODEL", "openai/gpt-oss-20b"),
		GroqAPIKeys:       os.Getenv("GROQ_API_KEYS"),
		Port:              port,
		PocketTTSURL:      envDefault("POCKET_TTS_URL", "http://pocket-tts:8000"),
	}, nil
}
