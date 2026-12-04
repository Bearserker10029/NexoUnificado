package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Tab es una pestana abierta en el shell.
type Tab struct {
	ID    string `json:"id"`
	AppID string `json:"appId"`
	URL   string `json:"url"`
	Title string `json:"title"`
}

// SplitState describe la vista dividida.
type SplitState struct {
	Enabled     bool    `json:"enabled"`
	Orientation string  `json:"orientation"`
	Ratio       float64 `json:"ratio"`
}

// WorkspaceState es el estado completo del shell de una persona.
type WorkspaceState struct {
	Tabs      []Tab      `json:"tabs"`
	ActiveTab string     `json:"activeTab"`
	SecondTab string     `json:"secondTab"`
	Split     SplitState `json:"split"`
	UpdatedAt int64      `json:"updatedAt"`
}

// UserRecord es lo que se guarda por usuario en el archivo JSON.
type UserRecord struct {
	Provider  string         `json:"provider"`
	Username  string         `json:"username"`
	Tenant    string         `json:"tenant,omitempty"`
	UpdatedAt int64          `json:"updatedAt"`
	State     WorkspaceState `json:"state"`
}

type stateFile struct {
	Version int                   `json:"version"`
	Users   map[string]UserRecord `json:"users"`
}

// StateStore guarda el estado por identidad en un unico archivo JSON. La
// escritura es atomica (archivo temporal + rename) para que un reinicio a
// mitad de camino no deje el archivo truncado.
type StateStore struct {
	mu   sync.RWMutex
	path string
	data stateFile
}

var tabIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func newStateStore(path string) (*StateStore, error) {
	store := &StateStore{path: path, data: stateFile{Version: 1, Users: map[string]UserRecord{}}}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return store, nil
		}
		return nil, err
	}
	if len(raw) == 0 {
		return store, nil
	}
	var loaded stateFile
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return nil, errors.New("el archivo de estado no es JSON valido: " + err.Error())
	}
	if loaded.Users == nil {
		loaded.Users = map[string]UserRecord{}
	}
	loaded.Version = 1
	store.data = loaded
	return store, nil
}

// Get devuelve el estado guardado de una identidad.
func (s *StateStore) Get(key string) (WorkspaceState, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	record, ok := s.data.Users[key]
	if !ok {
		return WorkspaceState{}, false
	}
	return record.State, true
}

// Save guarda el estado de una identidad y lo escribe en disco.
func (s *StateStore) Save(key string, identity *Identity, state WorkspaceState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	state.UpdatedAt = time.Now().Unix()
	record := UserRecord{
		Provider:  identity.Provider,
		Username:  identity.Username,
		Tenant:    identity.Tenant,
		UpdatedAt: state.UpdatedAt,
		State:     state,
	}
	s.data.Users[key] = record
	return s.persistLocked()
}

// persistLocked escribe el archivo completo de forma atomica. El llamador
// debe tener el mutex de escritura tomado.
func (s *StateStore) persistLocked() error {
	raw, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(dir, ".workspace-state-*.tmp")
	if err != nil {
		return err
	}
	name := temporary.Name()
	defer os.Remove(name)
	if _, err := temporary.Write(raw); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, 0o600); err != nil {
		return err
	}
	return os.Rename(name, s.path)
}

// sanitizeState valida y normaliza el estado que envia el navegador. Ningun
// dato se acepta tal cual: las URLs se comprueban contra el catalogo de
// aplicaciones y el resto de campos se acotan.
func sanitizeState(raw []byte, apps *AppRegistry, tenant string, maxTabs int) (WorkspaceState, error) {
	var incoming WorkspaceState
	if err := json.Unmarshal(raw, &incoming); err != nil {
		return WorkspaceState{}, errors.New("estado invalido")
	}
	prefixes := apps.AllowedPrefixes(tenant)
	state := WorkspaceState{Tabs: []Tab{}}
	seen := map[string]bool{}
	for _, tab := range incoming.Tabs {
		if len(state.Tabs) >= maxTabs {
			break
		}
		if !tabIDPattern.MatchString(tab.ID) || seen[tab.ID] {
			continue
		}
		url := strings.TrimSpace(tab.URL)
		// Los parametros de un solo uso (loginToken de Matrix, code/state de
		// OAuth) no se guardan: al restaurar la pestana la aplicacion
		// reintentaria consumirlos y la sesion fallaria.
		url = stripOneTimeParams(url)
		if !safeTabURL(url) || !urlAllowed(url, prefixes) {
			continue
		}
		title := strings.TrimSpace(tab.Title)
		if title == "" {
			title = tab.AppID
		}
		if len([]rune(title)) > 80 {
			title = string([]rune(title)[:80])
		}
		seen[tab.ID] = true
		state.Tabs = append(state.Tabs, Tab{ID: tab.ID, AppID: strings.TrimSpace(tab.AppID), URL: url, Title: title})
	}
	ids := map[string]bool{}
	for _, tab := range state.Tabs {
		ids[tab.ID] = true
	}
	if ids[incoming.ActiveTab] {
		state.ActiveTab = incoming.ActiveTab
	} else if len(state.Tabs) > 0 {
		state.ActiveTab = state.Tabs[0].ID
	}
	if ids[incoming.SecondTab] && incoming.SecondTab != state.ActiveTab {
		state.SecondTab = incoming.SecondTab
	}
	state.Split.Enabled = incoming.Split.Enabled && len(state.Tabs) > 1 && state.SecondTab != ""
	state.Split.Orientation = "horizontal"
	if incoming.Split.Orientation == "vertical" {
		state.Split.Orientation = "vertical"
	}
	ratio := incoming.Split.Ratio
	if ratio <= 0 {
		ratio = 0.5
	}
	if ratio < 0.15 {
		ratio = 0.15
	}
	if ratio > 0.85 {
		ratio = 0.85
	}
	state.Split.Ratio = ratio
	if len(state.Tabs) == 0 {
		state.Split.Enabled = false
		state.SecondTab = ""
	}
	return state, nil
}

// oneTimeParams son parametros de SSO/OAuth de un solo uso.
var oneTimeParams = map[string]bool{
	"loginToken":    true,
	"code":          true,
	"state":         true,
	"nonce":         true,
	"session_state": true,
}

// stripOneTimeParams elimina de la query los parametros de un solo uso,
// conservando el resto de la query y el fragmento (la ruta interna de las
// SPA). Sin esto, una pestana guardada con ?loginToken=... reintenta
// consumir el token en cada recarga y la sesion de la aplicacion se rompe.
func stripOneTimeParams(value string) string {
	queryStart := strings.IndexByte(value, '?')
	if queryStart < 0 {
		return value
	}
	rest := value[queryStart+1:]
	tail := ""
	if hash := strings.IndexByte(rest, '#'); hash >= 0 {
		tail = rest[hash:]
		rest = rest[:hash]
	}
	kept := make([]string, 0, 4)
	for _, pair := range strings.Split(rest, "&") {
		if pair == "" {
			continue
		}
		key := pair
		if eq := strings.IndexByte(pair, '='); eq >= 0 {
			key = pair[:eq]
		}
		if oneTimeParams[key] {
			continue
		}
		kept = append(kept, pair)
	}
	if len(kept) == 0 {
		return value[:queryStart] + tail
	}
	return value[:queryStart] + "?" + strings.Join(kept, "&") + tail
}

// safeTabURL descarta esquemas peligrosos (javascript:, data:, blob:) y
// cualquier ruta relativa al protocolo ("//host").
func safeTabURL(value string) bool {
	if value == "" || len(value) > 2048 {
		return false
	}
	if strings.ContainsAny(value, "\r\n\t ") {
		return false
	}
	if strings.HasPrefix(value, "//") {
		return false
	}
	if strings.HasPrefix(value, "/") {
		return true
	}
	return strings.HasPrefix(value, "https://") && len(value) > len("https://")
}

// urlAllowed comprueba que la URL de la pestana pertenezca a una aplicacion
// registrada en el catalogo.
func urlAllowed(value string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if prefix == "" {
			continue
		}
		if value == prefix || strings.HasPrefix(value, prefix) {
			return true
		}
		trimmed := strings.TrimSuffix(prefix, "/")
		if trimmed == "" {
			continue
		}
		if value == trimmed ||
			strings.HasPrefix(value, trimmed+"/") ||
			strings.HasPrefix(value, trimmed+"?") ||
			strings.HasPrefix(value, trimmed+"#") {
			return true
		}
	}
	return false
}
