package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Edición en vivo de documentos de Nextcloud Office (Collabora): el asistente
// entra al documento como la cuenta de servicio "Asistente IA", así que su
// cursor y su nombre aparecen en el editor junto al de la persona.
//
// El protocolo se capturó de una instancia real (Collabora 26.04.6.2); ver
// COLLABORA_PROTOCOLO_CAPTURADO.md. Solo hace un reemplazo de texto que ya fue
// aprobado por la persona y comprobado (aparece exactamente una vez).

var (
	errEditUnsupported = errors.New("editar este tipo de archivo requiere la edición en vivo de Collabora, que no está activada")
	errEditReadOnly    = errors.New("el asistente no tiene permiso de edición sobre ese documento")
	errLiveUnconfirmed = errors.New("envié el cambio a Collabora pero no pude confirmar que se guardó")
	errLiveProtocol    = errors.New("Collabora no respondió como se esperaba")
)

const (
	maxLiveDocBytes = 20 << 20
	liveLanguage    = "es-MX"
	liveTimezone    = "America/Bogota"
)

type liveEditor struct {
	nc       *NextcloudClient
	wsBase   string // ws://collabora:9980 o wss://host
	insecure bool
	hold     time.Duration // cuánto se queda visible el asistente tras el cambio
	loadWait time.Duration // espera máxima de la carga del documento
	confirm  time.Duration // espera máxima de la confirmación en el archivo
	poll     time.Duration
}

func newLiveEditor(nc *NextcloudClient, wsBase string, insecure bool) *liveEditor {
	return &liveEditor{
		nc:       nc,
		wsBase:   strings.TrimRight(wsBase, "/"),
		insecure: insecure,
		hold:     3 * time.Second,
		loadWait: 20 * time.Second,
		confirm:  30 * time.Second,
		poll:     2 * time.Second,
	}
}

// docxParagraphs devuelve el texto de cada párrafo de un .docx uniendo las
// partes (w:t) sin separadores, como las ve el editor.
func docxParagraphs(data []byte) ([]string, error) {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	if len(reader.File) > maxZipFiles {
		return nil, errors.New("DOCX con demasiadas entradas")
	}
	for _, file := range reader.File {
		if file.Name != "word/document.xml" {
			continue
		}
		if file.UncompressedSize64 > maxZipEntry ||
			(file.CompressedSize64 == 0 && file.UncompressedSize64 > 0) ||
			(file.CompressedSize64 > 0 && file.UncompressedSize64/file.CompressedSize64 > maxZipRatio) {
			return nil, errors.New("DOCX con contenido desproporcionado")
		}
		stream, err := file.Open()
		if err != nil {
			return nil, err
		}
		raw, readErr := io.ReadAll(io.LimitReader(stream, maxZipEntry))
		stream.Close()
		if readErr != nil {
			return nil, readErr
		}
		decoder := xml.NewDecoder(bytes.NewReader(raw))
		var paragraphs []string
		var current strings.Builder
		inText := false
		for {
			token, err := decoder.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, err
			}
			switch element := token.(type) {
			case xml.StartElement:
				if element.Name.Space != "" && !strings.HasSuffix(element.Name.Space, "wordprocessingml/2006/main") {
					continue
				}
				switch element.Name.Local {
				case "t":
					inText = true
				case "tab":
					current.WriteByte('\t')
				}
			case xml.EndElement:
				switch element.Name.Local {
				case "t":
					inText = false
				case "p":
					paragraphs = append(paragraphs, current.String())
					current.Reset()
				}
			case xml.CharData:
				if inText {
					current.Write(element)
				}
			}
		}
		return paragraphs, nil
	}
	return nil, errors.New("DOCX sin word/document.xml")
}

func countInParagraphs(paragraphs []string, needle string) int {
	total := 0
	for _, paragraph := range paragraphs {
		total += strings.Count(paragraph, needle)
	}
	return total
}

func replaceInParagraphs(paragraphs []string, find, replace string) []string {
	out := make([]string, len(paragraphs))
	replaced := false
	for i, paragraph := range paragraphs {
		if !replaced && strings.Contains(paragraph, find) {
			paragraph = strings.Replace(paragraph, find, replace, 1)
			replaced = true
		}
		out[i] = paragraph
	}
	return out
}

func (l *liveEditor) davPath(account, remotePath string) string {
	return "/remote.php/dav/files/" + url.PathEscape(account) + "/" + escapePathPreservingSlashes(remotePath)
}

// download lee el documento con la cuenta de servicio.
func (l *liveEditor) download(ctx context.Context, account, remotePath string) ([]byte, error) {
	response, err := l.nc.service(ctx, http.MethodGet, l.davPath(account, remotePath), nil, nil, account)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, errEditNotFound
	default:
		return nil, fmt.Errorf("no se pudo leer el archivo (%d)", response.StatusCode)
	}
	if response.ContentLength > maxLiveDocBytes {
		return nil, errEditTooBig
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxLiveDocBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxLiveDocBytes {
		return nil, errEditTooBig
	}
	return data, nil
}

var fileIDPattern = regexp.MustCompile(`<oc:fileid>(\d+)</oc:fileid>`)

func (l *liveEditor) fileID(ctx context.Context, account, remotePath string) (int64, error) {
	body := `<?xml version="1.0"?><d:propfind xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns"><d:prop><oc:fileid/></d:prop></d:propfind>`
	response, err := l.nc.service(ctx, "PROPFIND", l.davPath(account, remotePath), strings.NewReader(body),
		map[string]string{"Depth": "0", "Content-Type": "application/xml", "Accept": "application/xml"}, account)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return 0, errEditNotFound
	}
	if response.StatusCode != http.StatusMultiStatus {
		return 0, fmt.Errorf("no se pudo identificar el archivo (%d)", response.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	if err != nil {
		return 0, err
	}
	match := fileIDPattern.FindSubmatch(raw)
	if match == nil {
		return 0, errLiveProtocol
	}
	return strconv.ParseInt(string(match[1]), 10, 64)
}

type liveSession struct {
	wopiSrc string
	token   string
	ttl     string
}

var inputTagPattern = regexp.MustCompile(`(?is)<input\b[^>]*>`)
var attrPattern = regexp.MustCompile(`(?is)\b(id|name|value)\s*=\s*"([^"]*)"`)

// initialState lee los <input> "initial-state-*" de la página de Nextcloud
// Office: su valor es JSON en base64.
func initialState(page string, key string) (string, bool) {
	want := "initial-state-richdocuments-" + key
	for _, tag := range inputTagPattern.FindAllString(page, -1) {
		var id, value string
		for _, attr := range attrPattern.FindAllStringSubmatch(tag, -1) {
			switch strings.ToLower(attr[1]) {
			case "id", "name":
				if id == "" {
					id = attr[2]
				}
			case "value":
				value = html.UnescapeString(attr[2])
			}
		}
		if id != want {
			continue
		}
		decoded, err := base64.StdEncoding.DecodeString(value)
		if err != nil {
			return "", false
		}
		var text string
		if json.Unmarshal(decoded, &text) == nil {
			return text, true
		}
		return string(decoded), true
	}
	return "", false
}

// openSession pide a Nextcloud el token WOPI de la cuenta de servicio y arma la
// dirección WOPI del documento (la misma que usa el editor del navegador).
func (l *liveEditor) openSession(ctx context.Context, account string, id int64) (liveSession, error) {
	payload, _ := json.Marshal(map[string]int64{"fileId": id})
	response, err := l.nc.service(ctx, http.MethodPost, "/index.php/apps/richdocuments/token", bytes.NewReader(payload),
		map[string]string{"Content-Type": "application/json"}, account)
	if err != nil {
		return liveSession{}, err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusForbidden || response.StatusCode == http.StatusNotFound {
		return liveSession{}, errEditNotFound
	}
	if response.StatusCode != http.StatusOK {
		return liveSession{}, fmt.Errorf("no se pudo obtener el token del documento (%d)", response.StatusCode)
	}
	var token struct {
		Token string          `json:"token"`
		TTL   json.RawMessage `json:"token_ttl"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&token); err != nil || token.Token == "" {
		return liveSession{}, errLiveProtocol
	}

	page, err := l.nc.service(ctx, http.MethodGet, "/index.php/apps/richdocuments/index?fileId="+strconv.FormatInt(id, 10), nil,
		map[string]string{"Accept": "text/html"}, account)
	if err != nil {
		return liveSession{}, err
	}
	defer page.Body.Close()
	if page.StatusCode != http.StatusOK {
		return liveSession{}, fmt.Errorf("no se pudo leer la página del editor (%d)", page.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(page.Body, 4<<20))
	if err != nil {
		return liveSession{}, err
	}
	instance, ok := initialState(string(raw), "instanceId")
	if !ok || instance == "" {
		return liveSession{}, errLiveProtocol
	}
	callback, _ := initialState(string(raw), "wopi_callback_url")
	if callback == "" {
		callback = strings.TrimRight(l.nc.base, "/")
	}
	return liveSession{
		wopiSrc: strings.TrimRight(callback, "/") + "/index.php/apps/richdocuments/wopi/files/" + strconv.FormatInt(id, 10) + "_" + instance,
		token:   token.Token,
		ttl:     strings.Trim(string(token.TTL), `" `),
	}, nil
}

func (l *liveEditor) socketURL(s liveSession) string {
	query := url.Values{}
	query.Set("WOPISrc", s.wopiSrc)
	query.Set("access_token", s.token)
	if s.ttl != "" {
		query.Set("access_token_ttl", s.ttl)
	}
	query.Set("no_auth_header", "1")
	query.Set("compat", "")
	return l.wsBase + "/cool/ws?" + query.Encode()
}

func searchReplaceCommand(find, replace string) string {
	command := map[string]map[string]any{
		"SearchItem.SearchString":  {"type": "string", "value": find},
		"SearchItem.ReplaceString": {"type": "string", "value": replace},
		"SearchItem.Command":       {"type": "long", "value": 3}, // 3 = reemplazar todo (hay una sola coincidencia)
		"SearchItem.Backward":      {"type": "boolean", "value": false},
	}
	raw, _ := json.Marshal(command)
	return "uno .uno:ExecuteSearch " + string(raw)
}

// liveReplace entra al documento, espera a que cargue, envía el reemplazo y
// se queda un momento para que se vea al asistente antes de salir.
func (l *liveEditor) liveReplace(ctx context.Context, s liveSession, find, replace string) error {
	dialCtx, cancel := context.WithTimeout(ctx, l.loadWait)
	defer cancel()
	conn, _, err := wsDial(dialCtx, l.socketURL(s), wsDialOptions{SkipTLSVerify: l.insecure})
	if err != nil {
		return err
	}
	defer conn.CloseGracefully()

	deadline := time.Now().Add(l.loadWait)
	conn.setDeadline(deadline)
	if err := conn.WriteText(fmt.Sprintf("coolclient 0.1 %d 0", time.Now().UnixMilli())); err != nil {
		return err
	}
	load := "load url=" + url.QueryEscape(s.wopiSrc) + " lang=" + liveLanguage +
		" deviceFormFactor=desktop timezone=" + liveTimezone +
		" formattingMarks=false darkTheme=false darkBackground=false accessibilityState=false clientvisiblearea=0"
	if err := conn.WriteText(load); err != nil {
		return err
	}
	if err := conn.WriteText("useractive"); err != nil {
		return err
	}

	readOnly := false
	loaded := false
	for !loaded {
		message, err := conn.ReadText()
		if err != nil {
			if errors.Is(err, errWSClosed) {
				return errLiveProtocol
			}
			return err
		}
		switch {
		case strings.HasPrefix(message, "perm:"):
			readOnly = strings.Contains(message, "readonly")
		case strings.HasPrefix(message, "filemode:") && strings.Contains(message, `"readOnly": true`):
			readOnly = true
		case strings.HasPrefix(message, "error:"):
			return fmt.Errorf("%w (%s)", errLiveProtocol, strings.TrimSpace(strings.TrimPrefix(message, "error:")))
		case strings.HasPrefix(message, "loaded:"):
			loaded = true
		}
	}
	if readOnly {
		return errEditReadOnly
	}

	conn.setDeadline(time.Now().Add(l.hold + 5*time.Second))
	if err := conn.WriteText(searchReplaceCommand(find, replace)); err != nil {
		return err
	}
	// Presencia visible y espera a que el servidor procese el comando.
	stop := time.Now().Add(l.hold)
	for time.Now().Before(stop) {
		conn.setDeadline(stop)
		if _, err := conn.ReadText(); err != nil {
			break
		}
	}
	conn.setDeadline(time.Now().Add(2 * time.Second))
	_ = conn.WriteText("save dontTerminateEdit=1 dontSaveIfUnmodified=1")
	// Respiro corto para que el mensaje de guardado salga antes de cerrar.
	time.Sleep(300 * time.Millisecond)
	return nil
}

// edit aplica el reemplazo en un .docx compartido con el asistente.
func (l *liveEditor) edit(ctx context.Context, tenant, remotePath, find, replace string) error {
	if strings.ContainsAny(find, "\n\r") || strings.ContainsAny(replace, "\n\r") {
		// El reemplazo en vivo es de texto dentro de un párrafo.
		return errEditNoMatch
	}
	account := aiAccount(tenant)
	before, err := l.download(ctx, account, remotePath)
	if err != nil {
		return err
	}
	paragraphs, err := docxParagraphs(before)
	if err != nil {
		return err
	}
	switch countInParagraphs(paragraphs, find) {
	case 0:
		return errEditNoMatch
	case 1:
	default:
		return errEditAmbiguous
	}
	expected := strings.Join(replaceInParagraphs(paragraphs, find, replace), "\n")

	id, err := l.fileID(ctx, account, remotePath)
	if err != nil {
		return err
	}
	session, err := l.openSession(ctx, account, id)
	if err != nil {
		return err
	}
	if err := l.liveReplace(ctx, session, find, replace); err != nil {
		return err
	}

	// Confirmación: el cambio debe verse en el archivo guardado.
	until := time.Now().Add(l.confirm)
	for {
		after, err := l.download(ctx, account, remotePath)
		if err == nil {
			if got, parseErr := docxParagraphs(after); parseErr == nil && strings.Join(got, "\n") == expected {
				return nil
			}
		}
		if time.Now().After(until) {
			return errLiveUnconfirmed
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(l.poll):
		}
	}
}

// isLiveDocument indica si la ruta es un documento que se edita en vivo.
func isLiveDocument(remotePath string) bool {
	return strings.EqualFold(path.Ext(remotePath), ".docx")
}
