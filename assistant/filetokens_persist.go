package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// Los permisos de Nextcloud de cada sesion viven en memoria; sin persistirlos, cada reinicio del
// contenedor deja a los usuarios con la sesion abierta pero sin acceso a sus archivos hasta que
// vuelven a iniciar sesion. Se guardan cifrados (AES-256-GCM con una clave derivada del secreto de
// sesion) en el directorio de datos. Si el secreto cambia, el archivo no se puede abrir y se ignora.

type persistedFileToken struct {
	SID     string `json:"sid"`
	Token   string `json:"token"`
	Expires int64  `json:"expires"`
	Issuer  string `json:"issuer"`
}

func fileTokenAEAD(secret string) (cipher.AEAD, error) {
	key := sha256.Sum256([]byte("nexo-file-tokens\x00" + secret))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// enablePersistence carga las entradas vigentes de path y guarda cada cambio posterior.
func (s *fileTokenStore) enablePersistence(path, secret string) {
	aead, err := fileTokenAEAD(secret)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.path, s.aead = path, aead
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) <= aead.NonceSize() {
		return
	}
	plain, err := aead.Open(nil, raw[:aead.NonceSize()], raw[aead.NonceSize():], nil)
	if err != nil {
		return
	}
	var saved []persistedFileToken
	if json.Unmarshal(plain, &saved) != nil {
		return
	}
	now := s.now()
	for _, item := range saved {
		expires := time.Unix(item.Expires, 0)
		if item.SID == "" || item.Token == "" || !expires.After(now) || len(s.entries) >= s.max {
			continue
		}
		s.seq++
		s.entries[item.SID] = fileToken{Token: item.Token, Expires: expires, Issuer: item.Issuer, seq: s.seq}
	}
}

// persistLocked escribe las entradas vigentes; se llama con s.mu tomado. Un fallo no afecta a la sesion.
func (s *fileTokenStore) persistLocked() {
	if s.path == "" || s.aead == nil {
		return
	}
	now := s.now()
	saved := make([]persistedFileToken, 0, len(s.entries))
	for sid, entry := range s.entries {
		if entry.Expires.After(now) {
			saved = append(saved, persistedFileToken{SID: sid, Token: entry.Token, Expires: entry.Expires.Unix(), Issuer: entry.Issuer})
		}
	}
	plain, err := json.Marshal(saved)
	if err != nil {
		return
	}
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return
	}
	data := s.aead.Seal(nonce, nonce, plain, nil)
	temporary, err := os.CreateTemp(filepath.Dir(s.path), ".file-tokens-*")
	if err != nil {
		return
	}
	name := temporary.Name()
	_, writeErr := temporary.Write(data)
	closeErr := temporary.Close()
	if writeErr != nil || closeErr != nil || os.Chmod(name, 0o600) != nil || os.Rename(name, s.path) != nil {
		_ = os.Remove(name)
	}
}
