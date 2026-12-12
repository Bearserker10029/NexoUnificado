package main

import (
	"context"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type User struct {
	Sub       string `json:"sub"`
	Username  string `json:"username,omitempty"`
	Issuer    string `json:"issuer"`
	Expires   int64  `json:"expires"`
	Admin     bool   `json:"admin"`
	Assistant bool   `json:"assistant"`
}

type PendingLogin struct {
	Tenant   string `json:"tenant"`
	Verifier string `json:"verifier"`
	State    string `json:"state"`
	Nonce    string `json:"nonce"`
	Expires  int64  `json:"expires"`
	After    string `json:"after"`
}

type Session struct {
	User  *User         `json:"user,omitempty"`
	OIDC  *PendingLogin `json:"oidc,omitempty"`
	Files string        `json:"files,omitempty"`
}

func (s *Session) empty() bool {
	return s.User == nil && s.OIDC == nil && s.Files == ""
}

type signedCodec struct {
	secret []byte
}

func newSignedCodec(secret string) *signedCodec {
	return &signedCodec{secret: []byte(secret)}
}

func (c *signedCodec) encode(value any) (string, error) {
	payload, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, c.secret)
	_, _ = mac.Write([]byte(encoded))
	return encoded + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func (c *signedCodec) decode(raw string, value any) error {
	parts := strings.Split(raw, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return errors.New("cookie inválida")
	}
	mac := hmac.New(sha256.New, c.secret)
	_, _ = mac.Write([]byte(parts[0]))
	provided, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || !hmac.Equal(mac.Sum(nil), provided) {
		return errors.New("firma inválida")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return errors.New("contenido inválido")
	}
	return json.Unmarshal(payload, value)
}

func (a *App) loadSession(r *http.Request) *Session {
	session := &Session{}
	cookie, err := r.Cookie("nexo_assistant")
	if err != nil || cookie.Value == "" {
		return session
	}
	if err := a.codec.decode(cookie.Value, session); err != nil {
		return &Session{}
	}
	return session
}

func (a *App) saveSession(w http.ResponseWriter, session *Session) {
	if session.empty() {
		a.clearSession(w)
		return
	}
	value, err := a.codec.encode(session)
	if err != nil {
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     "nexo_assistant",
		Value:    value,
		Path:     prefix + "/",
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

func (a *App) clearSession(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     "nexo_assistant",
		Value:    "",
		Path:     prefix + "/",
		MaxAge:   -1,
		Expires:  time.Unix(1, 0),
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

type fileToken struct {
	Token   string
	Expires time.Time
	Issuer  string
	seq     uint64
}

type fileTokenStore struct {
	mu      sync.Mutex
	entries map[string]fileToken
	max     int
	seq     uint64
	now     func() time.Time
	path    string
	aead    cipher.AEAD
}

func newFileTokenStore(max int) *fileTokenStore {
	return &fileTokenStore{entries: make(map[string]fileToken), max: max, now: time.Now}
}

func (s *fileTokenStore) put(sid, token string, expires time.Time, issuer string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for key, entry := range s.entries {
		if !entry.Expires.After(now) {
			delete(s.entries, key)
		}
	}
	if len(s.entries) >= s.max {
		var oldestKey string
		var oldestSeq uint64
		for key, entry := range s.entries {
			if oldestKey == "" || entry.seq < oldestSeq {
				oldestKey = key
				oldestSeq = entry.seq
			}
		}
		delete(s.entries, oldestKey)
	}
	s.seq++
	s.entries[sid] = fileToken{Token: token, Expires: expires, Issuer: issuer, seq: s.seq}
	s.persistLocked()
}

func (s *fileTokenStore) get(sid string) (fileToken, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[sid]
	if !ok {
		return fileToken{}, false
	}
	if !entry.Expires.After(s.now()) {
		delete(s.entries, sid)
		return fileToken{}, false
	}
	return entry, true
}

func (s *fileTokenStore) janitor(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			s.mu.Lock()
			for key, entry := range s.entries {
				if !entry.Expires.After(now) {
					delete(s.entries, key)
				}
			}
			s.mu.Unlock()
		}
	}
}

type speechTickets struct {
	secret []byte
	now    func() time.Time
}

func newSpeechTickets(secret string) *speechTickets {
	return &speechTickets{secret: []byte(secret), now: time.Now}
}

func (s *speechTickets) issue(issuer, subject, digest string) (string, error) {
	payload, err := json.Marshal([]string{issuer, subject, digest})
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	timestamp := strconv.FormatInt(s.now().Unix(), 10)
	mac := hmac.New(sha256.New, s.secret)
	_, _ = mac.Write([]byte(encoded))
	_, _ = mac.Write([]byte("."))
	_, _ = mac.Write([]byte(timestamp))
	return encoded + "." + base64.RawURLEncoding.EncodeToString([]byte(timestamp)) + "." +
		base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

var (
	errTicketInvalid  = errors.New("ticket inválido")
	errTicketExpired  = errors.New("ticket caducado")
	errTicketMismatch = errors.New("ticket de otra respuesta")
)

func (s *speechTickets) verify(ticket, issuer, subject, digest string, maxAge time.Duration) error {
	parts := strings.Split(ticket, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return errTicketInvalid
	}
	timestampBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return errTicketInvalid
	}
	mac := hmac.New(sha256.New, s.secret)
	_, _ = mac.Write([]byte(parts[0]))
	_, _ = mac.Write([]byte("."))
	_, _ = mac.Write(timestampBytes)
	provided, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(mac.Sum(nil), provided) {
		return errTicketInvalid
	}
	timestamp, err := strconv.ParseInt(string(timestampBytes), 10, 64)
	if err != nil {
		return errTicketInvalid
	}
	age := s.now().Unix() - timestamp
	if age < 0 {
		age = -age
	}
	if age > int64(maxAge.Seconds()) {
		return errTicketExpired
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return errTicketInvalid
	}
	var claims []string
	if err := json.Unmarshal(payload, &claims); err != nil || len(claims) != 3 {
		return errTicketInvalid
	}
	if !hmac.Equal([]byte(claims[0]), []byte(issuer)) ||
		!hmac.Equal([]byte(claims[1]), []byte(subject)) ||
		!hmac.Equal([]byte(claims[2]), []byte(digest)) {
		return errTicketMismatch
	}
	return nil
}
