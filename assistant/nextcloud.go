package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	base          string
	host          string
	client        *http.Client
	longClient    *http.Client
	filesPassword string
	live          *liveEditor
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
		if !textExtensions[extension] && extension != ".pdf" && extension != ".docx" && extension != ".xlsx" {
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
		parts = append(parts, "--- Archivo: "+file.Path+" ---\n"+truncateRunes(text, contextLimit(extension)))
	}
	return strings.Join(parts, "\n\n"), nil
}

// contextLimit es el texto máximo que aporta cada archivo según su tipo.
func contextLimit(extension string) int {
	if extension == ".xlsx" || extension == ".csv" {
		return maxSheetChars
	}
	return maxChars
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
	case extension == ".xlsx":
		return extractXLSX(data)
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

// FileWriter guarda texto en Nextcloud con la cuenta de servicio "Asistente IA"
// de la empresa y lo comparte con quien lo pidió. Devuelve el nombre final.
type FileWriter interface {
	SaveShared(ctx context.Context, tenant, recipient, name, content string) (string, error)
	// EditShared reemplaza, en un archivo que la cuenta de servicio puede
	// editar, un texto que debe aparecer exactamente una vez.
	EditShared(ctx context.Context, tenant, remotePath, find, replace string) error
}

var (
	errEditNotFound  = errors.New("archivo no encontrado o no compartido con el asistente")
	errEditNoMatch   = errors.New("el texto a reemplazar no aparece en el archivo")
	errEditAmbiguous = errors.New("el texto a reemplazar aparece varias veces")
	errEditChanged   = errors.New("el archivo cambió mientras tanto")
	errEditTooBig    = errors.New("el archivo es demasiado grande para editarlo")
	errEditLocked    = errors.New("el archivo está abierto en un editor y Nextcloud lo tiene bloqueado")
	maxEditBytes     = 512 * 1024
)

var remoteSegmentPattern = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} _()-]*(\.[A-Za-z0-9]{1,4})?$`)

// cleanRemotePath valida la ruta de un archivo dentro de la cuenta de
// servicio: uno o dos niveles, sin "..", sin ocultos y con .md, .txt, .csv o
// .docx (este último solo se edita con la edición en vivo de Collabora).
func cleanRemotePath(value string) (string, bool) {
	value = strings.TrimSpace(value)
	segments := strings.Split(value, "/")
	if len(segments) < 1 || len(segments) > 2 {
		return "", false
	}
	for _, segment := range segments {
		if !remoteSegmentPattern.MatchString(segment) {
			return "", false
		}
	}
	switch strings.ToLower(path.Ext(segments[len(segments)-1])) {
	case ".md", ".txt", ".csv", ".docx", ".xlsx":
		return value, true
	}
	return "", false
}

const (
	aiFolder       = "Asistente IA"
	maxSavedCopies = 20
)

// aiAccount es el usuario de Nextcloud que firma los archivos del asistente.
func aiAccount(tenant string) string { return tenant + ".asistente-ia" }

var fileStemPattern = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} _-]*$`)

// cleanFileName normaliza el nombre pedido: sin rutas, sin puntos ocultos y
// con terminación .md, .txt, .csv, .docx, .xlsx o .pdf (.md si no se indica).
func cleanFileName(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		value = "Respuesta del asistente"
	}
	extension := ".md"
	switch found := strings.ToLower(path.Ext(value)); found {
	case ".md", ".txt", ".csv", ".docx", ".xlsx", ".pdf":
		value, extension = value[:len(value)-len(found)], found
	}
	value = strings.TrimSpace(value)
	if len([]rune(value)) > 80 || !fileStemPattern.MatchString(value) {
		return "", false
	}
	return value + extension, true
}

func (n *NextcloudClient) service(ctx context.Context, method, requestPath string, body io.Reader, headers map[string]string, account string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, n.base+requestPath, body)
	if err != nil {
		return nil, err
	}
	request.SetBasicAuth(account, n.filesPassword)
	request.Header.Set("OCS-APIRequest", "true")
	request.Header.Set("Accept", "application/json")
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	if n.host != "" {
		request.Host = n.host
	}
	// Nextcloud puede tardar más de 8 s en guardar: con el cliente corto el
	// archivo quedaba escrito pero sin compartir.
	return n.longClient.Do(request)
}

// SaveShared escribe el archivo en la carpeta "Asistente IA" de la cuenta de
// servicio de la empresa (sin pisar uno existente) y lo comparte con quien lo
// pidió con permiso de lectura y edición.
func (n *NextcloudClient) SaveShared(ctx context.Context, tenant, recipient, name, content string) (string, error) {
	if n.base == "" || n.filesPassword == "" {
		return "", errors.New("escritura de archivos no configurada")
	}
	account := aiAccount(tenant)
	root := "/remote.php/dav/files/" + url.PathEscape(account) + "/" + url.PathEscape(aiFolder)
	response, err := n.service(ctx, "MKCOL", root, nil, nil, account)
	if err != nil {
		return "", err
	}
	response.Body.Close()
	// 201 = creada; 405 = ya existía.
	if response.StatusCode != http.StatusCreated && response.StatusCode != http.StatusMethodNotAllowed {
		return "", fmt.Errorf("no se pudo preparar la carpeta (%d)", response.StatusCode)
	}
	stem, extension := name[:len(name)-len(path.Ext(name))], path.Ext(name)
	data, contentType, err := buildFile(extension, content)
	if err != nil {
		return "", err
	}
	final := ""
	for attempt := 0; attempt < maxSavedCopies && final == ""; attempt++ {
		candidate := name
		if attempt > 0 {
			candidate = fmt.Sprintf("%s (%d)%s", stem, attempt+1, extension)
		}
		put, err := n.service(ctx, http.MethodPut, root+"/"+url.PathEscape(candidate), bytes.NewReader(data),
			map[string]string{"Content-Type": contentType, "If-None-Match": "*"}, account)
		if err != nil {
			return "", err
		}
		put.Body.Close()
		switch put.StatusCode {
		case http.StatusCreated, http.StatusNoContent:
			final = candidate
		case http.StatusPreconditionFailed:
			// Ya existe: se prueba con el siguiente número.
		default:
			return "", fmt.Errorf("no se pudo escribir el archivo (%d)", put.StatusCode)
		}
	}
	if final == "" {
		return "", errors.New("demasiadas copias con el mismo nombre")
	}
	form := url.Values{
		"path":        {"/" + aiFolder + "/" + final},
		"shareType":   {"0"},
		"shareWith":   {recipient},
		"permissions": {"3"},
	}
	share, err := n.service(ctx, http.MethodPost, "/ocs/v2.php/apps/files_sharing/api/v1/shares",
		strings.NewReader(form.Encode()), map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, account)
	if err != nil {
		return "", err
	}
	share.Body.Close()
	if share.StatusCode != http.StatusOK {
		return "", fmt.Errorf("no se pudo compartir el archivo (%d)", share.StatusCode)
	}
	return final, nil
}

// EditShared edita con la cuenta de servicio un archivo que la persona
// compartió con el asistente (o que el asistente creó). Usa If-Match para no
// pisar un cambio hecho mientras tanto.
func (n *NextcloudClient) EditShared(ctx context.Context, tenant, remotePath, find, replace string) error {
	if n.base == "" || n.filesPassword == "" {
		return errors.New("escritura de archivos no configurada")
	}
	if isLiveDocument(remotePath) {
		if n.live == nil {
			return errEditUnsupported
		}
		return n.live.edit(ctx, tenant, remotePath, find, replace)
	}
	account := aiAccount(tenant)
	target := "/remote.php/dav/files/" + url.PathEscape(account) + "/" + escapePathPreservingSlashes(remotePath)
	response, err := n.service(ctx, http.MethodGet, target, nil, nil, account)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return errEditNotFound
	}
	if response.StatusCode == http.StatusLocked {
		return errEditLocked
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("no se pudo leer el archivo (%d)", response.StatusCode)
	}
	if response.ContentLength > int64(maxEditBytes) {
		return errEditTooBig
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, int64(maxEditBytes)+1))
	if err != nil {
		return err
	}
	if len(raw) > maxEditBytes {
		return errEditTooBig
	}
	var updated []byte
	contentType := "text/plain; charset=utf-8"
	if strings.EqualFold(path.Ext(remotePath), ".xlsx") {
		if updated, err = editXLSX(raw, find, replace); err != nil {
			return err
		}
		contentType = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	} else {
		current := string(raw)
		switch strings.Count(current, find) {
		case 0:
			return errEditNoMatch
		case 1:
		default:
			return errEditAmbiguous
		}
		updated = []byte(strings.Replace(current, find, replace, 1))
	}
	headers := map[string]string{"Content-Type": contentType}
	if etag := response.Header.Get("ETag"); etag != "" {
		headers["If-Match"] = etag
	}
	put, err := n.service(ctx, http.MethodPut, target, bytes.NewReader(updated), headers, account)
	if err != nil {
		return err
	}
	put.Body.Close()
	switch put.StatusCode {
	case http.StatusOK, http.StatusCreated, http.StatusNoContent:
		return nil
	case http.StatusPreconditionFailed:
		return errEditChanged
	case http.StatusLocked:
		// Nextcloud Office bloquea el archivo mientras alguien lo tiene abierto.
		return errEditLocked
	}
	return fmt.Errorf("no se pudo guardar el archivo (%d)", put.StatusCode)
}
