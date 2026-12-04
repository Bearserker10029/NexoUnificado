package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Provisioning struct {
	mu        sync.Mutex
	usersPath string
	pjsipPath string
	ami       AMIConfig
	reload    func(context.Context) error
}

type provisionRequest struct {
	Subject     string
	Username    string
	DisplayName string
	Tenant      *string
	Groups      []string
	RangePrefix int
}

func newProvisioning(usersPath, pjsipPath string, ami AMIConfig, reload func(context.Context) error) *Provisioning {
	return &Provisioning{
		usersPath: usersPath,
		pjsipPath: pjsipPath,
		ami:       ami,
		reload:    reload,
	}
}

func (p *Provisioning) loadUsers() (map[string]map[string]any, error) {
	users := map[string]map[string]any{}
	raw, err := os.ReadFile(p.usersPath)
	if errors.Is(err, os.ErrNotExist) {
		return users, nil
	}
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return users, nil
	}
	if err := json.Unmarshal(raw, &users); err != nil {
		return nil, err
	}
	return users, nil
}

func writeAtomic(path, content string, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	temporaryName := temporary.Name()
	defer func() { _ = os.Remove(temporaryName) }()
	if _, err := temporary.WriteString(content); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Chmod(mode); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporaryName, path)
}

func entryString(entry map[string]any, key string) string {
	value, _ := entry[key].(string)
	return value
}

func entryTenant(entry map[string]any) *string {
	value, ok := entry["tenant"]
	if !ok || value == nil {
		return nil
	}
	text, ok := value.(string)
	if !ok {
		return nil
	}
	return &text
}

func (p *Provisioning) extensionFor(subject string, users map[string]map[string]any, tenant *string, rangePrefix int) (string, error) {
	used := make(map[string]bool, len(users))
	for _, entry := range users {
		used[entryString(entry, "extension")] = true
	}
	start := 2000
	size := 1000
	if tenant != nil {
		if rangePrefix <= 0 {
			return "", errors.New("range_prefix inválido para la empresa")
		}
		start = rangePrefix*1000 + 100
		size = 900
	}
	candidate := start + int(crc32.ChecksumIEEE([]byte(subject))%uint32(size))
	for i := 0; i < size; i++ {
		extension := strconv.Itoa(candidate)
		if !used[extension] {
			return extension, nil
		}
		candidate = start + ((candidate - start + 1) % size)
	}
	return "", errors.New("No quedan extensiones SIP disponibles en esta empresa")
}

func randomToken(bytesCount int) (string, error) {
	buffer := make([]byte, bytesCount)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buffer), nil
}

func (p *Provisioning) provision(ctx context.Context, request provisionRequest, allowedServices map[string]bool) (map[string]any, error) {
	if request.Tenant != nil {
		if !allowedServices["telefonia"] || !containsString(request.Groups, *request.Tenant+"-servicio-telefonia") {
			return nil, &permissionError{Message: "La identidad no tiene contratada Telefonía"}
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	users, err := p.loadUsers()
	if err != nil {
		return nil, err
	}
	if existing, ok := users[request.Subject]; ok {
		existingTenant := entryTenant(existing)
		if !sameTenant(existingTenant, request.Tenant) {
			return nil, &permissionError{Message: "La identidad pertenece a otra empresa"}
		}
		return existing, nil
	}
	extension, err := p.extensionFor(request.Subject, users, request.Tenant, request.RangePrefix)
	if err != nil {
		return nil, err
	}
	password, err := randomToken(24)
	if err != nil {
		return nil, err
	}
	displayName := request.DisplayName
	if displayName == "" {
		displayName = request.Username
	}
	entry := map[string]any{
		"username":     request.Username,
		"display_name": displayName,
		"extension":    extension,
		"sip_password": password,
		"tenant":       nil,
	}
	if request.Tenant != nil {
		entry["tenant"] = *request.Tenant
	}
	previous, err := os.ReadFile(p.pjsipPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	updated := make(map[string]map[string]any, len(users)+1)
	for key, value := range users {
		updated[key] = value
	}
	updated[request.Subject] = entry
	if err := writeAtomic(p.pjsipPath, pjsipConfig(updated), 0o644); err != nil {
		return nil, err
	}
	if err := p.reload(ctx); err != nil {
		// Asterisk did not accept the reload: leave the previous PJSIP file and
		// do not write users.json, so the next attempt is a clean retry.
		_ = writeAtomic(p.pjsipPath, string(previous), 0o644)
		return nil, err
	}
	var encoded strings.Builder
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(updated); err != nil {
		return nil, err
	}
	if err := writeAtomic(p.usersPath, strings.TrimSuffix(encoded.String(), "\n"), 0o600); err != nil {
		return nil, err
	}
	return entry, nil
}

func sameTenant(left, right *string) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

type permissionError struct {
	Message string
}

func (e *permissionError) Error() string { return e.Message }

func pjsipConfig(users map[string]map[string]any) string {
	type item struct {
		extension string
		entry     map[string]any
	}
	items := make([]item, 0, len(users))
	for _, entry := range users {
		items = append(items, item{extension: entryString(entry, "extension"), entry: entry})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].extension < items[j].extension })

	sections := []string{"; Generado por voip-gateway desde identidades de Keycloak.\n"}
	for _, current := range items {
		entry := current.entry
		extension := current.extension
		tenant := entryTenant(entry)
		context := "internal"
		domain := "nexo.local"
		if tenant != nil {
			context = "tenant-" + *tenant
			domain = *tenant + ".nexo.local"
		}
		displayName := entryString(entry, "display_name")
		if displayName == "" {
			displayName = entryString(entry, "username")
		}
		displayName = strings.NewReplacer("\r", " ", "\n", " ", `"`, "", "<", "", ">", "").Replace(displayName)
		sections = append(sections, fmt.Sprintf(`
[%s]
type=endpoint
transport=transport-ws
context=%s
disallow=all
allow=opus,ulaw,alaw
auth=auth-%s
aors=%s
callerid="%s" <%s>
webrtc=yes
from_domain=%s
media_encryption=dtls
media_encryption_optimistic=no
dtls_cert_file=/etc/asterisk/keys/server.crt
dtls_private_key=/etc/asterisk/keys/server.key
dtls_verify=fingerprint
dtls_setup=actpass
ice_support=yes
rtcp_mux=yes
use_avpf=yes
bundle=yes
direct_media=no
rewrite_contact=yes
force_rport=yes
rtp_symmetric=yes
dtmf_mode=rfc4733
device_state_busy_at=1
tos_audio=ef
cos_audio=5

[auth-%s]
type=auth
auth_type=userpass
username=%s
password=%s

[%s]
type=aor
max_contacts=3
remove_existing=yes
qualify_frequency=0
`, extension, context, extension, extension, displayName, extension, domain,
			extension, extension, entryString(entry, "sip_password"), extension))
	}
	return strings.Join(sections, "\n")
}

func reloadAMI(ctx context.Context, config AMIConfig) error {
	address := net.JoinHostPort(config.Host, strconv.Itoa(config.Port))
	dialer := net.Dialer{Timeout: 10 * time.Second}
	connection, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return err
	}
	defer connection.Close()
	reader := bufio.NewReader(connection)
	_ = connection.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := amiAction(connection, reader, "Login", map[string]string{
		"Username": config.User,
		"Secret":   config.Secret,
	}); err != nil {
		return err
	}
	_, commandErr := amiAction(connection, reader, "Command", map[string]string{
		"Command": "module reload res_pjsip.so",
	})
	_, _ = amiAction(connection, reader, "Logoff", nil)
	return commandErr
}

func amiAction(connection net.Conn, reader *bufio.Reader, action string, fields map[string]string) (string, error) {
	actionID, err := randomToken(8)
	if err != nil {
		return "", err
	}
	var payload strings.Builder
	payload.WriteString("Action: " + action + "\r\n")
	payload.WriteString("ActionID: " + actionID + "\r\n")
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		payload.WriteString(key + ": " + fields[key] + "\r\n")
	}
	payload.WriteString("\r\n")
	_ = connection.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := connection.Write([]byte(payload.String())); err != nil {
		return "", err
	}
	response, err := amiResponse(reader, actionID)
	if err != nil {
		return "", err
	}
	if !strings.Contains(response, "Response: Success") {
		return "", fmt.Errorf("AMI rechazó %s", action)
	}
	return response, nil
}

func amiResponse(reader *bufio.Reader, actionID string) (string, error) {
	lines := make([]string, 0, 8)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return "", errors.New("AMI cerró la conexión")
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			for _, item := range lines {
				if item == "ActionID: "+actionID {
					return strings.Join(lines, "\n"), nil
				}
			}
			lines = lines[:0]
			continue
		}
		if len(line) > 8192 {
			return "", errors.New("respuesta AMI demasiado grande")
		}
		lines = append(lines, line)
	}
}
