package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func buildDocx(t *testing.T, paragraphs [][]string) []byte {
	t.Helper()
	var xmlBody strings.Builder
	xmlBody.WriteString(`<?xml version="1.0" encoding="UTF-8"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`)
	for _, runs := range paragraphs {
		xmlBody.WriteString("<w:p>")
		for _, run := range runs {
			xmlBody.WriteString(`<w:r><w:t xml:space="preserve">` + run + `</w:t></w:r>`)
		}
		xmlBody.WriteString("</w:p>")
	}
	xmlBody.WriteString("</w:body></w:document>")
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	file, err := writer.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	file.Write([]byte(xmlBody.String()))
	writer.Close()
	return buffer.Bytes()
}

func TestDocxParagraphsJoinsRuns(t *testing.T) {
	data := buildDocx(t, [][]string{{"Ho", "la mun", "do"}, {"Segundo ", "párrafo"}})
	got, err := docxParagraphs(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "Hola mundo" || got[1] != "Segundo párrafo" {
		t.Fatalf("párrafos: %q", got)
	}
	if countInParagraphs(got, "mundo") != 1 || countInParagraphs(got, "o") < 3 {
		t.Fatal("conteo inesperado")
	}
}

// fakeCollabora reproduce, del lado servidor, la conversación capturada en una
// instancia real: token, página del editor, DAV y el WebSocket de Collabora.
type fakeCollabora struct {
	t        *testing.T
	mu       sync.Mutex
	docx     []byte
	messages []string
	pongs    []string
	wsQuery  url.Values
	perm     string // "perm: edit" o "perm: readonly"
	applies  bool   // si el servidor aplica el reemplazo
	server   *httptest.Server
	user     string
	pass     string
}

func newFakeCollabora(t *testing.T, docx []byte) *fakeCollabora {
	f := &fakeCollabora{t: t, docx: docx, perm: "perm: edit", applies: true}
	mux := http.NewServeMux()
	mux.HandleFunc("/remote.php/dav/files/", f.dav)
	mux.HandleFunc("/index.php/apps/richdocuments/token", f.token)
	mux.HandleFunc("/index.php/apps/richdocuments/index", f.index)
	mux.HandleFunc("/cool/ws", f.socket)
	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeCollabora) authOK(w http.ResponseWriter, r *http.Request) bool {
	user, pass, ok := r.BasicAuth()
	if !ok || user != "acme.asistente-ia" || pass != "clave-servicio" {
		http.Error(w, "no", http.StatusUnauthorized)
		return false
	}
	return true
}

func (f *fakeCollabora) dav(w http.ResponseWriter, r *http.Request) {
	if !f.authOK(w, r) {
		return
	}
	if !strings.HasSuffix(r.URL.Path, "/Informe.docx") {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case "PROPFIND":
		w.WriteHeader(http.StatusMultiStatus)
		io.WriteString(w, `<?xml version="1.0"?><d:multistatus xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns"><d:response><d:propstat><d:prop><oc:fileid>233</oc:fileid></d:prop></d:propstat></d:response></d:multistatus>`)
	case http.MethodGet:
		f.mu.Lock()
		data := append([]byte(nil), f.docx...)
		f.mu.Unlock()
		w.Write(data)
	default:
		http.Error(w, "no", http.StatusMethodNotAllowed)
	}
}

func (f *fakeCollabora) token(w http.ResponseWriter, r *http.Request) {
	if !f.authOK(w, r) {
		return
	}
	var body map[string]int64
	json.NewDecoder(r.Body).Decode(&body)
	if body["fileId"] != 233 {
		http.NotFound(w, r)
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"urlSrc": "https://x/browser/abc/cool.html?", "token": "TOKEN32TOKEN32TOKEN32TOKEN32TOKE", "token_ttl": 1796977323000})
}

func b64json(value string) string {
	raw, _ := json.Marshal(value)
	return base64.StdEncoding.EncodeToString(raw)
}

func (f *fakeCollabora) index(w http.ResponseWriter, r *http.Request) {
	if !f.authOK(w, r) {
		return
	}
	fmt.Fprintf(w, `<html><head><input type="hidden" id="initial-state-richdocuments-instanceId" value="%s">
<input type="hidden" id="initial-state-richdocuments-wopi_callback_url" value="%s"></head></html>`,
		b64json("oc8fb1qix1x2"), b64json("http://proxy:8082"))
}

// frame helpers del lado servidor (sin máscara al enviar, con máscara al recibir).
func serverFrame(opcode byte, payload []byte) []byte {
	out := []byte{0x80 | opcode}
	switch n := len(payload); {
	case n < 126:
		out = append(out, byte(n))
	case n <= 0xFFFF:
		out = append(out, 126, byte(n>>8), byte(n))
	default:
		out = append(out, 127)
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], uint64(n))
		out = append(out, size[:]...)
	}
	return append(out, payload...)
}

func readClientFrame(conn net.Conn) (byte, []byte, error) {
	var head [2]byte
	if _, err := io.ReadFull(conn, head[:]); err != nil {
		return 0, nil, err
	}
	opcode := head[0] & 0x0F
	if head[1]&0x80 == 0 {
		return 0, nil, errors.New("el cliente debe enmascarar")
	}
	length := uint64(head[1] & 0x7F)
	switch length {
	case 126:
		var b [2]byte
		io.ReadFull(conn, b[:])
		length = uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		io.ReadFull(conn, b[:])
		length = binary.BigEndian.Uint64(b[:])
	}
	var mask [4]byte
	if _, err := io.ReadFull(conn, mask[:]); err != nil {
		return 0, nil, err
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(conn, payload); err != nil {
		return 0, nil, err
	}
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	return opcode, payload, nil
}

func (f *fakeCollabora) socket(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.wsQuery = r.URL.Query()
	f.mu.Unlock()
	key := r.Header.Get("Sec-WebSocket-Key")
	hijacker, ok := w.(http.Hijacker)
	if !ok || key == "" {
		http.Error(w, "no", http.StatusBadRequest)
		return
	}
	conn, rw, err := hijacker.Hijack()
	if err != nil {
		return
	}
	defer conn.Close()
	sum := sha1.Sum([]byte(key + wsGUID))
	fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", base64.StdEncoding.EncodeToString(sum[:]))
	rw.Flush()
	send := func(opcode byte, payload string) { conn.Write(serverFrame(opcode, []byte(payload))) }
	loaded := false
	for {
		conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		opcode, payload, err := readClientFrame(conn)
		if err != nil || opcode == wsOpClose {
			return
		}
		if opcode == wsOpPong {
			f.mu.Lock()
			f.pongs = append(f.pongs, string(payload))
			f.mu.Unlock()
			continue
		}
		text := string(payload)
		f.mu.Lock()
		f.messages = append(f.messages, text)
		f.mu.Unlock()
		switch {
		case strings.HasPrefix(text, "load "):
			send(wsOpText, `progress: { "id":"find" }`)
			send(wsOpBinary, "\x00\x01tile")
			// mensaje de texto fragmentado en dos frames
			conn.Write(append([]byte{0x01, byte(len(f.perm) / 2)}, []byte(f.perm[:len(f.perm)/2])...))
			conn.Write(append([]byte{0x80, byte(len(f.perm) - len(f.perm)/2)}, []byte(f.perm[len(f.perm)/2:])...))
			send(wsOpPing, "hi")
			send(wsOpText, `filemode:{"readOnly": false, "editComment": true}`)
			send(wsOpText, `status: {"mode": 0,"type": "text"}`)
			send(wsOpText, "loaded: viewid:5 views:2 isfirst:false")
			loaded = true
		case strings.HasPrefix(text, "uno .uno:ExecuteSearch") && loaded && f.applies:
			var command map[string]struct {
				Value any `json:"value"`
			}
			if err := json.Unmarshal([]byte(strings.TrimPrefix(text, "uno .uno:ExecuteSearch ")), &command); err != nil {
				f.t.Errorf("JSON de búsqueda inválido: %v", err)
				return
			}
			find, _ := command["SearchItem.SearchString"].Value.(string)
			replace, _ := command["SearchItem.ReplaceString"].Value.(string)
			if command["SearchItem.Command"].Value.(float64) != 3 {
				f.t.Errorf("se esperaba reemplazar todo")
			}
			f.mu.Lock()
			paragraphs, _ := docxParagraphs(f.docx)
			var runs [][]string
			for _, p := range replaceInParagraphs(paragraphs, find, replace) {
				runs = append(runs, []string{p})
			}
			f.docx = buildDocx(f.t, runs)
			f.mu.Unlock()
			send(wsOpText, "statechanged: .uno:SelectionMode:")
		}
	}
}

func newTestEditor(t *testing.T, fake *fakeCollabora) (*NextcloudClient, *liveEditor) {
	t.Helper()
	nc := newNextcloud(fake.server.URL, "")
	nc.filesPassword = "clave-servicio"
	live := newLiveEditor(nc, "ws"+strings.TrimPrefix(fake.server.URL, "http"), false)
	live.hold = 200 * time.Millisecond
	live.confirm = 3 * time.Second
	live.poll = 100 * time.Millisecond
	nc.live = live
	return nc, live
}

func TestLiveEditReplacesThroughCollabora(t *testing.T) {
	fake := newFakeCollabora(t, buildDocx(t, [][]string{{"Hola mundo ", "de pru", "eba"}, {"Otro párrafo"}}))
	nc, _ := newTestEditor(t, fake)
	if err := nc.EditShared(context.Background(), "acme", "Informe.docx", "mundo de prueba", "equipo de ventas"); err != nil {
		t.Fatalf("EditShared: %v", err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	got, _ := docxParagraphs(fake.docx)
	if strings.Join(got, "|") != "Hola equipo de ventas|Otro párrafo" {
		t.Fatalf("documento: %q", got)
	}
	// Orden y forma de los mensajes enviados.
	if len(fake.messages) < 4 || !strings.HasPrefix(fake.messages[0], "coolclient 0.1 ") ||
		!strings.HasPrefix(fake.messages[1], "load url=http%3A%2F%2Fproxy%3A8082%2Findex.php%2Fapps%2Frichdocuments%2Fwopi%2Ffiles%2F233_oc8fb1qix1x2 ") ||
		fake.messages[2] != "useractive" || !strings.HasPrefix(fake.messages[3], "uno .uno:ExecuteSearch ") {
		t.Fatalf("mensajes: %q", fake.messages)
	}
	if len(fake.pongs) != 1 || fake.pongs[0] != "hi" {
		t.Fatalf("el cliente debe responder el ping con pong: %q", fake.pongs)
	}
	if strings.Contains(fake.messages[1], "access_token") {
		t.Fatal("el token no debe ir en el mensaje load")
	}
	query := fake.wsQuery
	if query.Get("WOPISrc") != "http://proxy:8082/index.php/apps/richdocuments/wopi/files/233_oc8fb1qix1x2" ||
		query.Get("access_token") != "TOKEN32TOKEN32TOKEN32TOKEN32TOKE" || query.Get("no_auth_header") != "1" ||
		query.Get("access_token_ttl") != "1796977323000" {
		t.Fatalf("parámetros del websocket: %v", query)
	}
}

func TestLiveEditRefusesBeforeConnecting(t *testing.T) {
	fake := newFakeCollabora(t, buildDocx(t, [][]string{{"uno dos uno"}}))
	nc, _ := newTestEditor(t, fake)
	if err := nc.EditShared(context.Background(), "acme", "Informe.docx", "uno", "x"); !errors.Is(err, errEditAmbiguous) {
		t.Fatalf("ambiguo: %v", err)
	}
	if err := nc.EditShared(context.Background(), "acme", "Informe.docx", "tres", "x"); !errors.Is(err, errEditNoMatch) {
		t.Fatalf("sin coincidencia: %v", err)
	}
	if err := nc.EditShared(context.Background(), "acme", "Informe.docx", "uno\ndos", "x"); !errors.Is(err, errEditNoMatch) {
		t.Fatalf("salto de línea: %v", err)
	}
	fake.mu.Lock()
	opened := len(fake.messages)
	fake.mu.Unlock()
	if opened != 0 {
		t.Fatalf("no debía abrir el websocket: %d mensajes", opened)
	}
}

func TestLiveEditReadOnlyAndUnconfirmed(t *testing.T) {
	fake := newFakeCollabora(t, buildDocx(t, [][]string{{"Hola mundo"}}))
	fake.perm = "perm: readonly"
	nc, _ := newTestEditor(t, fake)
	if err := nc.EditShared(context.Background(), "acme", "Informe.docx", "mundo", "equipo"); !errors.Is(err, errEditReadOnly) {
		t.Fatalf("solo lectura: %v", err)
	}
	fake.mu.Lock()
	for _, message := range fake.messages {
		if strings.HasPrefix(message, "uno ") {
			t.Error("no debe enviar comandos si es de solo lectura")
		}
	}
	fake.mu.Unlock()

	fake2 := newFakeCollabora(t, buildDocx(t, [][]string{{"Hola mundo"}}))
	fake2.applies = false
	nc2, live2 := newTestEditor(t, fake2)
	live2.confirm = 400 * time.Millisecond
	if err := nc2.EditShared(context.Background(), "acme", "Informe.docx", "mundo", "equipo"); !errors.Is(err, errLiveUnconfirmed) {
		t.Fatalf("sin confirmar: %v", err)
	}
}

func TestDocxNeedsLiveEditing(t *testing.T) {
	nc := newNextcloud("http://127.0.0.1:1", "")
	nc.filesPassword = "x"
	if err := nc.EditShared(context.Background(), "acme", "Informe.docx", "a", "b"); !errors.Is(err, errEditUnsupported) {
		t.Fatalf("esperaba errEditUnsupported: %v", err)
	}
	if _, ok := cleanRemotePath("Informe.docx"); !ok {
		t.Fatal(".docx debe validar")
	}
	if _, ok := cleanRemotePath("Informe.exe"); ok {
		t.Fatal(".exe no debe validar")
	}
}

func TestInitialStateParsing(t *testing.T) {
	page := `<input value="` + b64json("oc1") + `" type="hidden" id="initial-state-richdocuments-instanceId"><input id="otro" value="x">`
	if got, ok := initialState(page, "instanceId"); !ok || got != "oc1" {
		t.Fatalf("got %q %v", got, ok)
	}
	if _, ok := initialState(page, "falta"); ok {
		t.Fatal("no debe encontrar lo que no está")
	}
}

// Interoperabilidad con un servidor WebSocket independiente (p. ej. la
// biblioteca "websockets" de Python): WS_TEST_URL=ws://127.0.0.1:PUERTO/
func TestWSClientAgainstExternalServer(t *testing.T) {
	target := os.Getenv("WS_TEST_URL")
	if target == "" {
		t.Skip("WS_TEST_URL no definido")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	conn, _, err := wsDial(ctx, target, wsDialOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseGracefully()
	conn.setDeadline(time.Now().Add(10 * time.Second))
	big := strings.Repeat("áé€", 30000) // fuerza longitud de 64 bits y UTF-8
	for _, message := range []string{"hola", strings.Repeat("x", 200), big} {
		if err := conn.WriteText(message); err != nil {
			t.Fatal(err)
		}
		got, err := conn.ReadText()
		if err != nil {
			t.Fatal(err)
		}
		if got != "eco:"+message {
			t.Fatalf("eco inesperado (%d bytes)", len(got))
		}
	}
	// El servidor manda un binario y un ping antes del último texto.
	got, err := conn.ReadText()
	if err != nil || got != "fin" {
		t.Fatalf("fin: %q %v", got, err)
	}
}
