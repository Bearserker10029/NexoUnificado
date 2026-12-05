package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTenantUsernameAndProviderAccess(t *testing.T) {
	known := map[string]Tenant{"acme": {Name: "acme"}, "beta": {Name: "beta"}}
	for input, want := range map[string]string{"kent": "acme.kent", "ACME.Kent": "acme.kent", "kent-admin": "acme.kent-admin", "acme-kent": "acme.kent"} {
		if got, err := tenantUsername("acme", input, known); err != nil || got != want {
			t.Fatalf("%q = %q %v", input, got, err)
		}
	}
	for _, input := range []string{"beta.kent", "", "a b", "acme."} {
		if got, err := tenantUsername("acme", input, known); err == nil {
			t.Fatalf("%q aceptado como %q", input, got)
		}
	}
	config := testConfig(known)
	config.KCAdminPass = "pass"
	app := newTestApp(t, config)
	acme := "acme"
	cookie := signedSession(t, app, &Session{Identity: &Identity{Subject: "x", Tenant: &acme}})
	recorder := httptest.NewRecorder()
	app.routes().ServeHTTP(recorder, requestWithSession(http.MethodPost, "/proveedor/", nil, cookie))
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("admin de empresa en el panel del proveedor = %d", recorder.Code)
	}
}
