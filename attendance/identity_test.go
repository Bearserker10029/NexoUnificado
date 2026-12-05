package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func testConfig() *Config {
	return &Config{
		Port:            "8080",
		SessionSecret:   "test-session-secret",
		Tenants:         map[string]bool{"acme": true, "beta": true},
		Location:        time.UTC,
		UpstreamTimeout: time.Second,
	}
}

func testApp(store attendanceStore) *App {
	config := testConfig()
	return &App{
		config:     config,
		codec:      newSignedCodec(config.SessionSecret),
		store:      store,
		httpClient: &http.Client{Timeout: time.Second},
		now: func() time.Time {
			return time.Date(2026, 12, 5, 14, 30, 0, 0, time.UTC)
		},
	}
}

func sessionCookie(t *testing.T, tenant, username string, groups []string) *http.Cookie {
	t.Helper()
	codec := newSignedCodec("test-session-secret")
	identity := map[string]any{
		"subject":      username,
		"username":     username,
		"display_name": "Ana Torres",
		"groups":       groups,
	}
	if tenant != "" {
		identity["tenant"] = tenant
	}
	value, err := codec.encode(map[string]any{
		"identity": identity,
		"exp":      time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC).Unix(),
	})
	if err != nil {
		t.Fatalf("no se pudo firmar la cookie: %v", err)
	}
	return &http.Cookie{Name: "nexo_voip", Value: value}
}

func TestCodecRoundTripAndTamper(t *testing.T) {
	codec := newSignedCodec("secret")
	value, err := codec.encode(map[string]any{"identity": map[string]any{"username": "acme.ana"}})
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := codec.decode(value, &decoded); err != nil {
		t.Fatalf("no se pudo decodificar: %v", err)
	}
	if err := codec.decode(value+"x", &decoded); err == nil {
		t.Fatal("se aceptó una firma alterada")
	}
	if err := codec.decode("sin.punto.valido", &decoded); err == nil {
		t.Fatal("se aceptó una cookie con formato inválido")
	}
}

func TestCanReport(t *testing.T) {
	cases := []struct {
		name     string
		identity *Identity
		want     bool
	}{
		{"sin identidad", nil, false},
		{"tradicional admin", &Identity{Groups: []string{"admin"}}, true},
		{"tradicional usuario", &Identity{Groups: []string{"usuarios"}}, false},
		{"administrador de empresa", &Identity{Tenant: "acme", Groups: []string{"acme-administradores"}}, true},
		{"recursos humanos", &Identity{Tenant: "acme", Groups: []string{"acme-area-recursos-humanos"}}, true},
		{"rrhh corto", &Identity{Tenant: "acme", Groups: []string{"acme-area-rrhh"}}, true},
		{"otra empresa", &Identity{Tenant: "acme", Groups: []string{"beta-administradores"}}, false},
		{"empleado", &Identity{Tenant: "acme", Groups: []string{"acme-area-ventas"}}, false},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			if got := item.identity.canReport(); got != item.want {
				t.Fatalf("canReport()=%v, se esperaba %v", got, item.want)
			}
		})
	}
}

func TestTenantForUID(t *testing.T) {
	app := testApp(&fakeStore{})
	for uid, want := range map[string]string{
		"acme.ana":  "acme",
		"beta_ana":  "beta",
		"acme-ana":  "acme",
		"acmecorp":  "",
		"otro.user": "",
	} {
		if got := app.tenantForUID(uid); got != want {
			t.Fatalf("tenantForUID(%q)=%q, se esperaba %q", uid, got, want)
		}
	}
}

func TestAuthenticatedTenantMismatch(t *testing.T) {
	app := testApp(&fakeStore{})
	request := httptest.NewRequest("GET", "http://nexo.local/acme/attendance/api/me", nil)
	request.AddCookie(sessionCookie(t, "acme", "acme.ana", []string{"acme-area-ventas"}))
	request.Header.Set("X-Nexo-Tenant", "beta")
	if _, err := app.authenticated(request); err == nil {
		t.Fatal("se aceptó una sesión de acme en la ruta de beta")
	}
}

func TestAuthenticatedWithoutCookie(t *testing.T) {
	app := testApp(&fakeStore{})
	request := httptest.NewRequest("GET", "http://nexo.local/attendance/api/me", nil)
	if _, err := app.authenticated(request); err == nil {
		t.Fatal("se aceptó una petición sin sesión")
	}
}
