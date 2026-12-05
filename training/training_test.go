package main

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func testApp(t *testing.T) *App {
	t.Helper()
	app, err := newApp(&Config{DataDir: t.TempDir(), MaxUploadBytes: 1 << 20, SessionSecret: "secreto",
		Tenants: map[string]bool{"acme": true, "beta": true}, UpstreamTimeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return app
}

func call(t *testing.T, app *App, method, path, user, tenant string, groups []string, body *bytes.Buffer, contentType string) *httptest.ResponseRecorder {
	t.Helper()
	if body == nil {
		body = &bytes.Buffer{}
	}
	request := httptest.NewRequest(method, path, body)
	cookie, err := app.codec.encode(map[string]any{"identity": map[string]any{
		"subject": user, "username": user, "tenant": tenant, "groups": groups}, "exp": time.Now().Add(time.Hour).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	request.AddCookie(&http.Cookie{Name: "nexo_voip", Value: cookie})
	request.Header.Set("X-Nexo-Training", "1")
	request.Header.Set("Content-Type", contentType)
	response := httptest.NewRecorder()
	app.routes().ServeHTTP(response, request)
	return response
}

func form(t *testing.T, fields map[string]string, fileName string) (*bytes.Buffer, string) {
	t.Helper()
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	for key, value := range fields {
		_ = writer.WriteField(key, value)
	}
	if fileName != "" {
		part, err := writer.CreateFormFile("file", fileName)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = part.Write([]byte("%PDF-1.4 contenido"))
	}
	_ = writer.Close()
	return body, writer.FormDataContentType()
}

func TestFlujoCompleto(t *testing.T) {
	app := testApp(t)
	admin := []string{"acme-administradores", "acme-todos"}
	ventas := []string{"acme-todos", "acme-area-ventas"}
	otro := []string{"acme-todos", "acme-area-almacen"}

	body, kind := form(t, map[string]string{"title": "Seguridad", "areas": "Ventas"}, "guia.pdf")
	if got := call(t, app, "POST", "/api/courses", "acme.eva", "acme", ventas, body, kind); got.Code != 403 {
		t.Fatalf("un empleado no publica: %d", got.Code)
	}
	body, kind = form(t, map[string]string{"title": "Seguridad", "areas": "Ventas"}, "guia.pdf")
	created := call(t, app, "POST", "/api/courses", "acme.admin", "acme", admin, body, kind)
	if created.Code != 201 {
		t.Fatalf("crear: %d %s", created.Code, created.Body)
	}
	var result struct{ ID string }
	_ = json.Unmarshal(created.Body.Bytes(), &result)
	course := "/api/courses/" + result.ID
	material := "/material/" + result.ID

	for name, test := range map[string]struct {
		user, tenant string
		groups       []string
		want         int
	}{
		"asignada":     {"acme.eva", "acme", ventas, 200},
		"otra área":    {"acme.luis", "acme", otro, 404},
		"otra empresa": {"beta.admin", "beta", []string{"beta-administradores"}, 404},
	} {
		if got := call(t, app, "GET", material, test.user, test.tenant, test.groups, nil, ""); got.Code != test.want {
			t.Errorf("%s: %d, se esperaba %d", name, got.Code, test.want)
		}
	}
	if got := call(t, app, "POST", course+"/lessons/main/done", "acme.ana", "acme", ventas, nil, ""); got.Code != 409 {
		t.Errorf("completar sin abrir: %d", got.Code)
	}
	if got := call(t, app, "POST", course+"/lessons/main/done", "acme.eva", "acme", ventas, nil, ""); got.Code != 200 {
		t.Errorf("completar: %d %s", got.Code, got.Body)
	}
	if got := call(t, app, "GET", course+"/report", "acme.eva", "acme", ventas, nil, ""); got.Code != 403 {
		t.Errorf("un empleado no ve el avance: %d", got.Code)
	}
	report := call(t, app, "GET", course+"/report", "acme.admin", "acme", admin, nil, "")
	if !bytes.Contains(report.Body.Bytes(), []byte(`"username":"acme.eva","displayName":"acme.eva","status":"completada"`)) {
		t.Errorf("avance: %s", report.Body)
	}

	// Sobrevive a un reinicio.
	reloaded, err := newStore(app.config.DataDir)
	if err != nil || len(reloaded.Courses("acme")) != 1 || reloaded.Progress(result.ID)["acme.eva"].CompletedAt == nil {
		t.Fatalf("no se conservaron los datos: %v", err)
	}
	if got := call(t, app, "DELETE", course, "beta.admin", "beta", []string{"beta-administradores"}, nil, ""); got.Code != 404 {
		t.Errorf("otra empresa no elimina: %d", got.Code)
	}
	if got := call(t, app, "DELETE", course, "acme.admin", "acme", admin, nil, ""); got.Code != 200 {
		t.Errorf("eliminar: %d", got.Code)
	}
	if left, _ := os.ReadDir(filepath.Join(app.config.DataDir, "files")); len(left) != 0 {
		t.Errorf("quedaron archivos: %d", len(left))
	}
}

func TestEntradasRechazadas(t *testing.T) {
	app := testApp(t)
	admin := []string{"acme-administradores"}
	for name, test := range map[string]struct {
		fields map[string]string
		file   string
	}{
		"html":             {map[string]string{"title": "x"}, "pagina.html"},
		"svg":              {map[string]string{"title": "x"}, "dibujo.svg"},
		"sin material":     {map[string]string{"title": "x"}, ""},
		"enlace inseguro":  {map[string]string{"title": "x", "link": "javascript:alert(1)"}, ""},
		"archivo y enlace": {map[string]string{"title": "x", "link": "https://example.com"}, "a.pdf"},
		"sin título":       {map[string]string{}, "a.pdf"},
	} {
		body, kind := form(t, test.fields, test.file)
		if got := call(t, app, "POST", "/api/courses", "acme.admin", "acme", admin, body, kind); got.Code != 400 {
			t.Errorf("%s: %d %s", name, got.Code, got.Body)
		}
	}
	if left, _ := os.ReadDir(filepath.Join(app.config.DataDir, "files")); len(left) != 0 {
		t.Errorf("quedaron temporales: %d", len(left))
	}
}

func TestExamen(t *testing.T) {
	app := testApp(t)
	admin := []string{"acme-administradores"}
	staff := []string{"acme-todos"}
	body, kind := form(t, map[string]string{"title": "Seguridad"}, "guia.pdf")
	var created struct{ ID string }
	_ = json.Unmarshal(call(t, app, "POST", "/api/courses", "acme.admin", "acme", admin, body, kind).Body.Bytes(), &created)
	course := "/api/courses/" + created.ID
	send := func(method, path, user string, groups []string, payload string, want int) string {
		t.Helper()
		got := call(t, app, method, path, user, "acme", groups, bytes.NewBufferString(payload), "application/json")
		if got.Code != want {
			t.Fatalf("%s %s: %d %s (se esperaba %d)", method, path, got.Code, got.Body, want)
		}
		return got.Body.String()
	}
	exam := `{"passScore":100,"maxAttempts":2,"questions":[{"text":"a","options":["x","y"],"correct":[1]},{"text":"b","options":["x","y","z"],"correct":[0,2]}]}`
	send("PUT", course+"/exam", "acme.eva", staff, exam, 403)
	send("PUT", course+"/exam", "acme.admin", admin, `{"passScore":50,"questions":[{"text":"a","options":["x","y"],"correct":[5]}]}`, 400)
	send("PUT", course+"/exam", "acme.admin", admin, exam, 200)
	send("GET", course+"/exam", "acme.eva", staff, "", 409)
	send("GET", "/material/"+created.ID, "acme.eva", staff, "", 200)
	if view := send("GET", course+"/exam", "acme.eva", staff, "", 200); bytes.Contains([]byte(view), []byte("correct")) {
		t.Fatalf("se filtran las respuestas: %s", view)
	}
	send("GET", course+"/exam/editor", "acme.eva", staff, "", 403)
	bad := `{"version":1,"answers":[[1],[0]]}`
	good := `{"version":1,"answers":[[1],[2,0]]}`
	send("POST", course+"/exam", "acme.eva", staff, bad, 200)
	send("POST", course+"/exam", "acme.eva", staff, bad, 200)
	send("POST", course+"/exam", "acme.eva", staff, good, 409)
	send("DELETE", course+"/attempts/acme.eva", "acme.admin", admin, "", 200)
	if result := send("POST", course+"/exam", "acme.eva", staff, good, 200); !bytes.Contains([]byte(result), []byte(`"passed":true`)) {
		t.Fatal(result)
	}
	send("PUT", course+"/exam", "acme.admin", admin, exam, 200)
	if app.store.Progress(created.ID)["acme.eva"].CompletedAt != nil {
		t.Fatal("cambiar el examen debe anular la completada")
	}
	send("POST", course+"/exam", "acme.eva", staff, good, 409)
	send("DELETE", course+"/exam", "acme.admin", admin, "", 200)
	send("POST", course+"/lessons/main/done", "acme.eva", staff, "", 200)
}

func TestLeccionesTemporizadorYReporte(t *testing.T) {
	app := testApp(t)
	clock := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	app.now = func() time.Time { return clock }
	admin, staff := []string{"acme-administradores"}, []string{"acme-todos"}
	body, kind := form(t, map[string]string{"title": "=Inducción"}, "guia.pdf")
	var created struct{ ID string }
	_ = json.Unmarshal(call(t, app, "POST", "/api/courses", "acme.admin", "acme", admin, body, kind).Body.Bytes(), &created)
	course := "/api/courses/" + created.ID
	add := func(fields map[string]string, file string) string {
		body, kind := form(t, fields, file)
		got := call(t, app, "POST", course+"/lessons", "acme.admin", "acme", admin, body, kind)
		var lesson struct{ ID string }
		_ = json.Unmarshal(got.Body.Bytes(), &lesson)
		if got.Code != 201 {
			t.Fatalf("lección: %d %s", got.Code, got.Body)
		}
		return lesson.ID
	}
	second := add(map[string]string{"title": "Dos", "text": "secreto-dos"}, "")
	third := add(map[string]string{"title": "Tres"}, "tres.pdf")
	send := func(method, path, payload string, want int) string {
		t.Helper()
		got := call(t, app, method, path, "acme.eva", "acme", staff, bytes.NewBufferString(payload), "application/json")
		if got.Code != want {
			t.Fatalf("%s %s: %d %s (se esperaba %d)", method, path, got.Code, got.Body, want)
		}
		return got.Body.String()
	}
	if list := send("GET", "/api/courses", "", 200); bytes.Contains([]byte(list), []byte("secreto-dos")) {
		t.Fatal("se filtra una lección bloqueada")
	}
	send("GET", "/material/"+created.ID+"/"+third, "", 409)
	send("POST", course+"/lessons/"+second+"/done", "", 409)
	send("POST", course+"/lessons/main/done", "", 409)
	send("GET", "/material/"+created.ID, "", 200)
	send("POST", course+"/lessons/main/done", "", 200)
	send("POST", course+"/lessons/"+second+"/done", "", 200)

	exam := `{"passScore":100,"maxAttempts":2,"timeLimit":1,"questions":[{"text":"a","options":["x","y"],"correct":[1]}]}`
	if got := call(t, app, "PUT", course+"/exam", "acme.admin", "acme", admin, bytes.NewBufferString(exam), "application/json"); got.Code != 200 {
		t.Fatal(got.Body)
	}
	send("POST", course+"/exam/start", "", 409)
	send("GET", "/material/"+created.ID+"/"+third, "", 200)
	send("POST", course+"/lessons/"+third+"/done", "", 200)
	if app.store.Progress(created.ID)["acme.eva"].CompletedAt != nil {
		t.Fatal("con examen no basta con las lecciones")
	}
	if view := send("GET", course+"/exam", "", 200); bytes.Contains([]byte(view), []byte(`"questions"`)) {
		t.Fatal("preguntas antes de empezar: " + view)
	}
	good := `{"version":1,"answers":[[1]]}`
	send("POST", course+"/exam", good, 409)
	send("POST", course+"/exam/start", "", 200)
	send("POST", course+"/exam/start", "", 200)
	if got := app.store.Progress(created.ID)["acme.eva"].Attempts; got != 1 {
		t.Fatalf("reanudar no gasta intentos: %d", got)
	}
	clock = clock.Add(2 * time.Minute)
	send("POST", course+"/exam", good, 409)
	send("POST", course+"/exam", good, 409)
	send("POST", course+"/exam/start", "", 200)
	clock = clock.Add(70 * time.Second)
	if result := send("POST", course+"/exam", good, 200); !bytes.Contains([]byte(result), []byte(`"passed":true`)) {
		t.Fatal(result)
	}
	send("GET", "/api/report.csv", "", 403)
	report := call(t, app, "GET", "/api/report.csv", "acme.admin", "acme", admin, nil, "").Body.String()
	if !bytes.Contains([]byte(report), []byte("'=Inducción,,acme.eva,acme.eva,completada,3 de 3,100,2,2026-12-05 12:03")) {
		t.Fatal(report)
	}
	other := call(t, app, "GET", "/api/report.csv?course="+created.ID, "beta.admin", "beta", []string{"beta-administradores"}, nil, "")
	if other.Code != 404 {
		t.Fatal("otra empresa no descarga")
	}
	if got := call(t, app, "DELETE", course, "acme.admin", "acme", admin, nil, ""); got.Code != 200 {
		t.Fatal(got.Body)
	}
	if left, _ := os.ReadDir(filepath.Join(app.config.DataDir, "files")); len(left) != 0 {
		t.Fatalf("quedaron archivos: %d", len(left))
	}
}
