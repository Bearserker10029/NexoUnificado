package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxFileBytes = 2 * 1024 * 1024
	maxFiles     = 3
	maxChars     = 4000
	maxZipEntry  = 64 * 1024 * 1024
	maxZipRatio  = 1000
	maxZipFiles  = 10000
)

var textExtensions = map[string]bool{
	".txt": true, ".md": true, ".csv": true, ".json": true, ".log": true,
}

var stopwords = map[string]bool{
	"para": true, "como": true, "cual": true, "cuales": true, "donde": true,
	"esta": true, "este": true, "estos": true, "esto": true, "hola": true,
	"sobre": true, "tiene": true, "tengo": true, "quiero": true, "puedes": true,
	"dime": true, "archivo": true, "archivos": true, "documento": true,
	"documentos": true, "nextcloud": true, "mis": true, "que": true, "los": true,
	"las": true, "una": true, "uno": true, "con": true, "por": true, "del": true,
	"resumen": true, "resume": true, "lee": true, "busca": true,
}

var keywordPattern = regexp.MustCompile(`[\p{L}\p{N}_]{4,}`)

type Nextcloud interface {
	Enabled() bool
	ContextFor(ctx context.Context, token, question string) string
}

type NextcloudClient struct {
	base       string
	host       string
	client     *http.Client
	longClient *http.Client
}

func newNextcloud(base, host string) *NextcloudClient {
	return &NextcloudClient{
		base:       strings.TrimRight(base, "/"),
		host:       host,
		client:     newPlainHTTPClient(3*time.Second, 8*time.Second, 12*time.Second),
		longClient: newPlainHTTPClient(3*time.Second, 30*time.Second, 5*time.Minute),
	}
}

func (n *NextcloudClient) Enabled() bool { return n.base != "" }

func (n *NextcloudClient) get(ctx context.Context, requestPath, token string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, n.base+requestPath, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("OCS-APIRequest", "true")
	request.Header.Set("Accept", "application/json")
	if n.host != "" {
		request.Host = n.host
	}
	return n.client.Do(request)
}

func keywords(question string) []string {
	seen := make(map[string]bool)
	words := make([]string, 0, 8)
	for _, word := range keywordPattern.FindAllString(strings.ToLower(question), -1) {
		if stopwords[word] || seen[word] {
			continue
		}
		seen[word] = true
		words = append(words, word)
	}
	sort.SliceStable(words, func(i, j int) bool {
		return utf8.RuneCountInString(words[i]) > utf8.RuneCountInString(words[j])
	})
	if len(words) > 3 {
		words = words[:3]
	}
	return words
}

func (n *NextcloudClient) ContextFor(ctx context.Context, token, question string) string {
	terms := keywords(question)
	if !n.Enabled() || token == "" || len(terms) == 0 {
		return ""
	}
	result, err := n.contextFor(ctx, token, terms)
	if err != nil {
		return ""
	}
	return result
}

func (n *NextcloudClient) contextFor(ctx context.Context, token string, terms []string) (string, error) {
	response, err := n.get(ctx, "/ocs/v2.php/cloud/user?format=json", token)
	if err != nil {
		return "", err
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	response.Body.Close()
	if err != nil || response.StatusCode != http.StatusOK {
		return "", errors.New("Nextcloud no devolvió el usuario")
	}
	var user struct {
		OCS struct {
			Data struct {
				ID string `json:"id"`
			} `json:"data"`
		} `json:"ocs"`
	}
	if err := json.Unmarshal(raw, &user); err != nil || user.OCS.Data.ID == "" {
		return "", errors.New("usuario de Nextcloud inválido")
	}
	uid := user.OCS.Data.ID
	found := make([]struct {
		Path string
		Name string
	}, 0)
	seen := make(map[string]bool)
	for _, term := range terms {
		searchPath := "/ocs/v2.php/search/providers/files/search?term=" +
			url.QueryEscape(term) + "&limit=5"
		searchResponse, err := n.get(ctx, searchPath, token)
		if err != nil {
			return "", err
		}
		searchRaw, readErr := io.ReadAll(io.LimitReader(searchResponse.Body, 1<<20))
		searchResponse.Body.Close()
		if readErr != nil || searchResponse.StatusCode != http.StatusOK {
			return "", errors.New("búsqueda de Nextcloud fallida")
		}
		var search struct {
			OCS struct {
				Data struct {
					Entries []struct {
						Title      string `json:"title"`
						Attributes struct {
							Path string `json:"path"`
						} `json:"attributes"`
					} `json:"entries"`
				} `json:"data"`
			} `json:"ocs"`
		}
		if err := json.Unmarshal(searchRaw, &search); err != nil {
			return "", err
		}
		for _, entry := range search.OCS.Data.Entries {
			filePath := entry.Attributes.Path
			if !safeNextcloudPath(filePath) || seen[filePath] {
				continue
			}
			name := entry.Title
			if name == "" {
				name = path.Base(filePath)
			}
			seen[filePath] = true
			found = append(found, struct {
				Path string
				Name string
			}{Path: filePath, Name: name})
		}
	}
	parts := make([]string, 0, maxFiles)
	for _, file := range found {
		if len(parts) >= maxFiles {
			break
		}
		extension := strings.ToLower(path.Ext(file.Name))
		if !textExtensions[extension] && extension != ".pdf" && extension != ".docx" {
			continue
		}
		data, err := n.download(ctx, uid, file.Path, token)
		if err != nil || len(data) == 0 {
			continue
		}
		text, err := extractText(ctx, file.Name, data)
		if err != nil {
			continue
		}
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		parts = append(parts, "--- Archivo: "+file.Path+" ---\n"+truncateRunes(text, maxChars))
	}
	return strings.Join(parts, "\n\n"), nil
}

func safeNextcloudPath(value string) bool {
	if !strings.HasPrefix(value, "/") {
		return false
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == ".." {
			return false
		}
	}
	return true
}

func escapePathPreservingSlashes(value string) string {
	segments := strings.Split(value, "/")
	for index, segment := range segments {
		segments[index] = url.PathEscape(segment)
	}
	return strings.Join(segments, "/")
}

func (n *NextcloudClient) download(ctx context.Context, uid, filePath, token string) ([]byte, error) {
	requestPath := "/remote.php/dav/files/" + url.PathEscape(uid) + escapePathPreservingSlashes(filePath)
	response, err := n.get(ctx, requestPath, token)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, errors.New("descarga de Nextcloud fallida")
	}
	if length := response.ContentLength; length > maxFileBytes {
		return nil, errors.New("archivo demasiado grande")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxFileBytes {
		data = data[:maxFileBytes]
	}
	return data, nil
}

func extractText(ctx context.Context, name string, data []byte) (string, error) {
	extension := strings.ToLower(path.Ext(name))
	switch {
	case textExtensions[extension]:
		return strings.ToValidUTF8(string(data), "\uFFFD"), nil
	case extension == ".docx":
		return extractDOCX(data)
	case extension == ".pdf":
		return extractPDF(ctx, data)
	}
	return "", errors.New("formato no soportado")
}

func extractDOCX(data []byte) (string, error) {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", err
	}
	if len(reader.File) > maxZipFiles {
		return "", errors.New("DOCX con demasiadas entradas")
	}
	for _, file := range reader.File {
		if file.Name != "word/document.xml" {
			continue
		}
		if file.UncompressedSize64 > maxZipEntry {
			return "", errors.New("DOCX con contenido desproporcionado")
		}
		if file.CompressedSize64 == 0 && file.UncompressedSize64 > 0 {
			return "", errors.New("DOCX comprimido inválido")
		}
		if file.CompressedSize64 > 0 && file.UncompressedSize64/file.CompressedSize64 > maxZipRatio {
			return "", errors.New("DOCX con contenido desproporcionado")
		}
		stream, err := file.Open()
		if err != nil {
			return "", err
		}
		raw, readErr := io.ReadAll(io.LimitReader(stream, maxFileBytes))
		stream.Close()
		if readErr != nil {
			return "", readErr
		}
		xml := strings.ToValidUTF8(string(raw), "\uFFFD")
		xml = strings.ReplaceAll(xml, "</w:p>", "\n")
		xml = regexp.MustCompile(`<[^>]+>`).ReplaceAllString(xml, " ")
		return regexp.MustCompile(`[\s\p{Zs}]+`).ReplaceAllString(xml, " "), nil
	}
	return "", errors.New("DOCX sin word/document.xml")
}

func extractPDF(ctx context.Context, data []byte) (string, error) {
	return runPDFToText(ctx, data)
}
