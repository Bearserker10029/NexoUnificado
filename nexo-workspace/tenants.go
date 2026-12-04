package main

import (
	"encoding/json"
	"os"
	"strings"
)

// TenantRegistry es la lista de empresas multiempresa. Solo se usa para
// deducir a que empresa pertenece una cuenta (por prefijo del UID) y para
// resolver las rutas "{tenant}" del catalogo de aplicaciones.
type TenantRegistry struct {
	names []string
}

// loadTenants lee el registro si existe. Si el archivo no esta montado el
// shell sigue funcionando: simplemente no habra resolucion por empresa.
func loadTenants(path string) *TenantRegistry {
	registry := &TenantRegistry{}
	if strings.TrimSpace(path) == "" {
		return registry
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return registry
	}
	var payload struct {
		Tenants []struct {
			Name string `json:"name"`
		} `json:"tenants"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return registry
	}
	for _, tenant := range payload.Tenants {
		name := strings.TrimSpace(tenant.Name)
		if name == "" {
			continue
		}
		registry.names = append(registry.names, name)
	}
	return registry
}

// Names devuelve los nombres de empresa en orden de registro.
func (t *TenantRegistry) Names() []string {
	if t == nil {
		return nil
	}
	return t.names
}
