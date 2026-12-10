package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testSecret = "secreto-de-prueba"

type actor struct {
	username, tenant string
	groups           []string
}

func newTestApp(t *testing.T) *App {
	t.Helper()
	config := &Config{
		DataDir: t.TempDir(), SessionSecret: testSecret, Location: time.UTC, UpstreamTimeout: time.Second,
		Tenants: map[string]*TenantInfo{
			"uni": {Name: "uni", DisplayName: "Universidad", Kind: kindSuperior},
			"col": {Name: "col", DisplayName: "Colegio", Kind: kindColegio},
		},
	}
	app, err := newApp(config)
	if err != nil {
		t.Fatal(err)
	}
	app.now = func() time.Time { return time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC) }
	return app
}

func (a *App) cookieFor(t *testing.T, who actor) *http.Cookie {
	t.Helper()
	tenant := who.tenant
	value, err := a.codec.encode(map[string]any{
		"identity": map[string]any{"subject": who.username, "username": who.username, "display_name": strings.ToUpper(who.username),
			"tenant": &tenant, "groups": who.groups},
		"exp": a.now().Add(time.Hour).Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return &http.Cookie{Name: "nexo_voip", Value: value}
}

type reply struct {
	Code int
	Body string
}

func (r reply) json(t *testing.T) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(r.Body), &out); err != nil {
		t.Fatalf("respuesta no es JSON (%d): %s", r.Code, r.Body)
	}
	return out
}

func call(t *testing.T, app *App, who actor, method, path string, body any) reply {
	t.Helper()
	var reader *strings.Reader
	switch value := body.(type) {
	case nil:
		reader = strings.NewReader("")
	case string:
		reader = strings.NewReader(value)
	default:
		raw, _ := json.Marshal(value)
		reader = strings.NewReader(string(raw))
	}
	request := httptest.NewRequest(method, path, reader)
	request.Header.Set("X-Nexo-Education", "1")
	request.Header.Set("X-Nexo-Tenant", who.tenant)
	if who.username != "" {
		request.AddCookie(app.cookieFor(t, who))
	}
	recorder := httptest.NewRecorder()
	app.routes().ServeHTTP(recorder, request)
	return reply{Code: recorder.Code, Body: recorder.Body.String()}
}

func want(t *testing.T, r reply, code int) reply {
	t.Helper()
	if r.Code != code {
		t.Fatalf("código %d, se esperaba %d: %s", r.Code, code, r.Body)
	}
	return r
}

func idOf(t *testing.T, r reply) string {
	t.Helper()
	id, _ := r.json(t)["id"].(string)
	if id == "" {
		t.Fatalf("sin id: %s", r.Body)
	}
	return id
}

var (
	admin   = actor{"uni.dir", "uni", []string{"uni-administradores"}}
	docente = actor{"uni.profe", "uni", []string{"uni-docentes"}}
	otro    = actor{"uni.otro", "uni", []string{"uni-docentes"}}
	ana     = actor{"uni.ana", "uni", []string{"uni-alumnos"}}
	beto    = actor{"uni.beto", "uni", []string{"uni-alumnos"}}
)

// setupSection crea un curso con una sección dictada por "profe" y dos alumnos.
func setupSection(t *testing.T, app *App) (courseID, sectionID string) {
	t.Helper()
	courseID = idOf(t, want(t, call(t, app, docente, "POST", "/api/courses", map[string]string{"name": "Redes"}), 201))
	sectionID = idOf(t, want(t, call(t, app, docente, "POST", "/api/courses/"+courseID+"/sections", map[string]string{"name": "A"}), 201))
	csv := "\xef\xbb\xbfUsuario;Nombre\nana;Ana Quispe\nbeto;Beto Rojas\n"
	result := want(t, call(t, app, docente, "POST", "/api/sections/"+sectionID+"/students/csv", csv), 200).json(t)
	if result["added"].(float64) != 2 {
		t.Fatalf("se esperaban 2 alumnos: %v", result)
	}
	return courseID, sectionID
}

func TestSesionYProteccionDeCambios(t *testing.T) {
	app := newTestApp(t)
	want(t, call(t, app, actor{tenant: "uni"}, "GET", "/api/me", nil), 401)
	// Una cuenta de otra institución no entra por la ruta de esta.
	intruso := actor{"col.ana", "col", []string{"col-alumnos"}}
	request := httptest.NewRequest("GET", "/api/me", nil)
	request.Header.Set("X-Nexo-Tenant", "uni")
	request.AddCookie(app.cookieFor(t, intruso))
	recorder := httptest.NewRecorder()
	app.routes().ServeHTTP(recorder, request)
	if recorder.Code != 401 {
		t.Fatalf("la sesión de otra institución debe rechazarse, fue %d", recorder.Code)
	}
	// Sin la cabecera propia del sitio, los cambios se rechazan.
	post := httptest.NewRequest("POST", "/api/courses", strings.NewReader(`{"name":"X"}`))
	post.Header.Set("X-Nexo-Tenant", "uni")
	post.AddCookie(app.cookieFor(t, docente))
	recorder = httptest.NewRecorder()
	app.routes().ServeHTTP(recorder, post)
	if recorder.Code != 403 {
		t.Fatalf("se esperaba 403 sin X-Nexo-Education, fue %d", recorder.Code)
	}
	me := want(t, call(t, app, docente, "GET", "/api/me", nil), 200).json(t)
	if me["kind"] != "superior" || me["roles"].(map[string]any)["teacher"] != true {
		t.Fatalf("/api/me inesperado: %v", me)
	}
}

func TestRolesYAislamientoEntreSecciones(t *testing.T) {
	app := newTestApp(t)
	courseID, sectionID := setupSection(t, app)
	// Un alumno no crea cursos ni ve la lista de la sección.
	want(t, call(t, app, ana, "POST", "/api/courses", map[string]string{"name": "Mío"}), 403)
	section := want(t, call(t, app, ana, "GET", "/api/sections/"+sectionID, nil), 200).json(t)
	if _, hasStudents := section["students"]; hasStudents {
		t.Fatal("el alumno no debe ver a sus compañeros")
	}
	// Otro docente no gestiona una sección ajena.
	want(t, call(t, app, otro, "GET", "/api/sections/"+sectionID, nil), 404)
	want(t, call(t, app, otro, "POST", "/api/sections/"+sectionID+"/students/csv", "usuario,nombre\nx,X\n"), 404)
	want(t, call(t, app, otro, "DELETE", "/api/courses/"+courseID, nil), 404)
	// Quien no está matriculado no ve el curso.
	cursos := want(t, call(t, app, actor{"uni.carla", "uni", []string{"uni-alumnos"}}, "GET", "/api/courses", nil), 200).json(t)
	if len(cursos["courses"].([]any)) != 0 {
		t.Fatalf("carla no debe ver cursos: %v", cursos)
	}
	// La administración ve todo y puede asignar docentes.
	want(t, call(t, app, admin, "GET", "/api/sections/"+sectionID, nil), 200)
	want(t, call(t, app, admin, "POST", "/api/sections/"+sectionID+"/teachers", map[string]string{"username": "otro"}), 204)
	want(t, call(t, app, otro, "GET", "/api/sections/"+sectionID, nil), 200)
	want(t, call(t, app, docente, "POST", "/api/sections/"+sectionID+"/teachers", map[string]string{"username": "x"}), 403)
}

func TestTareasEntregaNotasYLibreta(t *testing.T) {
	app := newTestApp(t)
	_, sectionID := setupSection(t, app)
	// dueAt en el pasado respecto del reloj de la prueba: la entrega queda tardía.
	pasada := idOf(t, want(t, call(t, app, docente, "POST", "/api/sections/"+sectionID+"/assignments",
		map[string]any{"title": "Laboratorio 1", "dueAt": "2026-12-01T10:00", "maxScore": 20, "weight": 1}), 201))
	futura := idOf(t, want(t, call(t, app, docente, "POST", "/api/sections/"+sectionID+"/assignments",
		map[string]any{"title": "Informe", "dueAt": "2026-12-31", "maxScore": 10, "weight": 3}), 201))

	entrega := want(t, call(t, app, ana, "PUT", "/api/assignments/"+pasada+"/submission", map[string]string{"text": "listo"}), 200).json(t)
	if entrega["late"] != true {
		t.Fatalf("la entrega tardía debe marcarse: %v", entrega)
	}
	want(t, call(t, app, ana, "PUT", "/api/assignments/"+futura+"/submission", map[string]string{"link": "https://ejemplo.pe/informe"}), 200)
	want(t, call(t, app, ana, "PUT", "/api/assignments/"+futura+"/submission", map[string]string{"link": "javascript:alert(1)"}), 400)
	want(t, call(t, app, ana, "PUT", "/api/assignments/"+futura+"/submission", map[string]string{}), 400)

	// Solo el docente califica; la nota respeta el máximo.
	want(t, call(t, app, ana, "PUT", "/api/assignments/"+pasada+"/submissions/ana/grade", map[string]any{"score": 20}), 404)
	want(t, call(t, app, docente, "PUT", "/api/assignments/"+pasada+"/submissions/ana/grade", map[string]any{"score": 21}), 400)
	want(t, call(t, app, docente, "PUT", "/api/assignments/"+pasada+"/submissions/ana/grade", map[string]any{"score": 16, "feedback": "bien"}), 204)
	want(t, call(t, app, docente, "PUT", "/api/assignments/"+futura+"/submissions/ana/grade", map[string]any{"score": 9}), 204)
	// Lo calificado ya no se reemplaza.
	want(t, call(t, app, ana, "PUT", "/api/assignments/"+pasada+"/submission", map[string]string{"text": "otra"}), 409)

	// Promedio ponderado en escala 20: (16/20*20*1 + 9/10*20*3) / 4 = 17.5
	grades := want(t, call(t, app, docente, "GET", "/api/sections/"+sectionID+"/grades", nil), 200).json(t)
	rows := grades["rows"].([]any)
	ana0 := rows[0].(map[string]any)
	if ana0["username"] != "uni.ana" || ana0["average"].(float64) != 17.5 {
		t.Fatalf("promedio de ana inesperado: %v", ana0)
	}
	if beto0 := rows[1].(map[string]any); beto0["average"] != nil {
		t.Fatalf("beto no tiene notas todavía: %v", beto0)
	}
	// Libreta del alumno y exportación.
	mine := want(t, call(t, app, ana, "GET", "/api/me/grades", nil), 200).json(t)
	if mine["grades"].([]any)[0].(map[string]any)["average"].(float64) != 17.5 {
		t.Fatalf("libreta personal inesperada: %v", mine)
	}
	exported := want(t, call(t, app, docente, "GET", "/api/sections/"+sectionID+"/libreta.csv", nil), 200)
	if !strings.Contains(exported.Body, "uni.ana,Ana Quispe") {
		t.Fatalf("la libreta exportada no incluye a ana: %s", exported.Body)
	}
	if !strings.Contains(exported.Body, "17.5") {
		t.Fatalf("la libreta exportada no incluye el promedio: %s", exported.Body)
	}
	want(t, call(t, app, ana, "GET", "/api/sections/"+sectionID+"/libreta.csv", nil), 404)
	// Un alumno ve sus tareas con su entrega, no las de otros.
	lista := want(t, call(t, app, beto, "GET", "/api/sections/"+sectionID+"/assignments", nil), 200).json(t)
	for _, item := range lista["assignments"].([]any) {
		if item.(map[string]any)["submission"] != nil {
			t.Fatalf("beto no entregó nada: %v", item)
		}
	}
	want(t, call(t, app, beto, "GET", "/api/assignments/"+pasada+"/submissions", nil), 404)
}

func TestAsistenciaPorClase(t *testing.T) {
	app := newTestApp(t)
	_, sectionID := setupSection(t, app)
	var ids []string
	for _, date := range []string{"2026-12-01", "2026-12-02", "2026-12-03", "2026-12-04"} {
		ids = append(ids, idOf(t, want(t, call(t, app, docente, "POST", "/api/sections/"+sectionID+"/classes",
			map[string]string{"date": date, "topic": "Tema " + date}), 201)))
	}
	marks := [][2]string{{"presente", "presente"}, {"tarde", "presente"}, {"ausente", "justificado"}, {"presente", "ausente"}}
	for i, id := range ids {
		want(t, call(t, app, docente, "PUT", "/api/classes/"+id+"/marks",
			map[string]any{"marks": map[string]string{"ana": marks[i][0], "beto": marks[i][1]}}), 204)
	}
	want(t, call(t, app, docente, "PUT", "/api/classes/"+ids[0]+"/marks", map[string]any{"marks": map[string]string{"ana": "dormida"}}), 400)
	want(t, call(t, app, docente, "PUT", "/api/classes/"+ids[0]+"/marks", map[string]any{"marks": map[string]string{"intruso": "presente"}}), 400)
	want(t, call(t, app, docente, "POST", "/api/sections/"+sectionID+"/classes", map[string]string{"date": "ayer"}), 400)
	want(t, call(t, app, ana, "PUT", "/api/classes/"+ids[0]+"/marks", map[string]any{"marks": map[string]string{"ana": "presente"}}), 404)

	// ana: 3 asistencias (2 presente + 1 tarde) de 3 consideradas (1 ausente) = 3/4 = 75
	// beto: presente, presente, justificado(excluida), ausente => 2/3 = 66.67
	rows := want(t, call(t, app, docente, "GET", "/api/sections/"+sectionID+"/attendance", nil), 200).json(t)["rows"].([]any)
	if got := rows[0].(map[string]any)["percent"].(float64); got != 75 {
		t.Fatalf("asistencia de ana = %v", got)
	}
	if got := rows[1].(map[string]any)["percent"].(float64); got != 66.67 {
		t.Fatalf("asistencia de beto = %v", got)
	}
	mine := want(t, call(t, app, ana, "GET", "/api/me/attendance", nil), 200).json(t)["attendance"].([]any)
	if len(mine[0].(map[string]any)["classes"].([]any)) != 4 {
		t.Fatalf("ana debe ver sus 4 clases: %v", mine)
	}
	csv := want(t, call(t, app, docente, "GET", "/api/sections/"+sectionID+"/attendance.csv", nil), 200)
	if !strings.Contains(csv.Body, "asistencia %") || !strings.Contains(csv.Body, "66.67") {
		t.Fatalf("CSV de asistencia inesperado: %s", csv.Body)
	}
}

func TestCapacitacionPorCurso(t *testing.T) {
	app := newTestApp(t)
	courseID, _ := setupSection(t, app)
	lessonID := idOf(t, want(t, call(t, app, docente, "POST", "/api/courses/"+courseID+"/lessons",
		map[string]string{"title": "Introducción", "link": "https://ejemplo.pe/video"}), 201))
	want(t, call(t, app, ana, "POST", "/api/courses/"+courseID+"/lessons", map[string]string{"title": "x"}), 404)
	want(t, call(t, app, docente, "POST", "/api/courses/"+courseID+"/lessons", map[string]string{"title": "x", "link": "ftp://x"}), 400)
	want(t, call(t, app, ana, "POST", "/api/courses/"+courseID+"/lessons/"+lessonID+"/done", nil), 200)
	course := want(t, call(t, app, docente, "GET", "/api/courses", nil), 200).json(t)["courses"].([]any)[0].(map[string]any)
	if course["lessons"].([]any)[0].(map[string]any)["doneCount"].(float64) != 1 {
		t.Fatalf("el docente debe ver 1 avance: %v", course)
	}
	want(t, call(t, app, actor{"uni.carla", "uni", []string{"uni-alumnos"}}, "POST", "/api/courses/"+courseID+"/lessons/"+lessonID+"/done", nil), 404)
}

func TestImportacionCSV(t *testing.T) {
	rows, issues, err := parseStudentsCSV("\xef\xbb\xbfUsuario;Nombre;Menor;Apoderado\nana;Ana;sí;mama|x.papa\nBETO;Beto;no;\nx_ana;Repetida;;\n!!;Mal;;\nceci;;;\ndino;Dino;quizá;\n", "x")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Username != "x.ana" || rows[1].Username != "x.beto" {
		t.Fatalf("filas válidas inesperadas: %+v", rows)
	}
	if rows[0].Minor == nil || !*rows[0].Minor || len(rows[0].Guardians) != 2 {
		t.Fatalf("menor/apoderados mal leídos: %+v", rows[0])
	}
	if len(issues) != 4 {
		t.Fatalf("se esperaban 4 observaciones: %+v", issues)
	}
	if _, _, err := parseStudentsCSV("nombre\nAna\n", "x"); err == nil {
		t.Fatal("sin columna de usuario debe fallar")
	}
	if _, _, err := parseStudentsCSV("", "x"); err == nil {
		t.Fatal("un CSV vacío debe fallar")
	}
	if qualify("edu", "Ana") != "edu.ana" || qualify("edu", "edu.ana") != "edu.ana" || qualify("edu", " EDU_Ana ") != "edu.ana" || qualify("edu", "") != "" {
		t.Fatal("qualify debe normalizar el prefijo de la institución")
	}
	if csvCell("=CMD()") != "'=CMD()" || csvCell("normal") != "normal" {
		t.Fatal("csvCell no neutraliza fórmulas")
	}
}

// ---- colegios: menores, apoderados y contactos ----

var (
	dirCol    = actor{"col.dir", "col", []string{"col-administradores"}}
	profeCol  = actor{"col.profe", "col", []string{"col-docentes"}}
	luisCol   = actor{"col.luis", "col", []string{"col-alumnos"}}
	mariaCol  = actor{"col.maria", "col", []string{"col-alumnos"}}
	madreLuis = actor{"col.madre.luis", "col", []string{"col-apoderados"}}
)

func setupColegio(t *testing.T, app *App) string {
	t.Helper()
	courseID := idOf(t, want(t, call(t, app, profeCol, "POST", "/api/courses", map[string]string{"name": "Matemática"}), 201))
	sectionID := idOf(t, want(t, call(t, app, profeCol, "POST", "/api/courses/"+courseID+"/sections", map[string]string{"name": "3A"}), 201))
	csv := "usuario,nombre,apoderado\nluis,Luis Paz,madre.luis\nmaria,María Gil,\n"
	want(t, call(t, app, profeCol, "POST", "/api/sections/"+sectionID+"/students/csv", csv), 200)
	return sectionID
}

func TestColegioMenorSinConsentimientoNoUsaElAula(t *testing.T) {
	app := newTestApp(t)
	sectionID := setupColegio(t, app)
	blocked := want(t, call(t, app, luisCol, "GET", "/api/courses", nil), 403).json(t)
	if blocked["code"] != "consent" {
		t.Fatalf("se esperaba el código consent: %v", blocked)
	}
	if me := want(t, call(t, app, luisCol, "GET", "/api/me", nil), 200).json(t); me["consentPending"] != true {
		t.Fatalf("/api/me debe avisar del consentimiento pendiente: %v", me)
	}
	want(t, call(t, app, luisCol, "GET", "/api/sections/"+sectionID+"/assignments", nil), 403)
	// El apoderado ve a su hijo y da el consentimiento; otro apoderado no puede.
	children := want(t, call(t, app, madreLuis, "GET", "/api/guardian/children", nil), 200).json(t)["children"].([]any)
	if len(children) != 1 || children[0].(map[string]any)["consent"] != false {
		t.Fatalf("hijos inesperados: %v", children)
	}
	want(t, call(t, app, actor{"col.otra", "col", []string{"col-apoderados"}}, "POST", "/api/guardian/consent",
		map[string]any{"student": "luis", "granted": true}), 404)
	want(t, call(t, app, madreLuis, "POST", "/api/guardian/consent", map[string]any{"student": "luis", "granted": true}), 204)
	want(t, call(t, app, luisCol, "GET", "/api/courses", nil), 200)
	// Revocar el consentimiento vuelve a bloquear.
	want(t, call(t, app, madreLuis, "POST", "/api/guardian/consent", map[string]any{"student": "luis", "granted": false}), 204)
	want(t, call(t, app, luisCol, "GET", "/api/courses", nil), 403)
	// María no tiene apoderado vinculado: también queda bloqueada.
	want(t, call(t, app, mariaCol, "GET", "/api/courses", nil), 403)
	// Un docente o la administración nunca se bloquean.
	want(t, call(t, app, profeCol, "GET", "/api/courses", nil), 200)
}

func TestColegioContactosDeMenores(t *testing.T) {
	app := newTestApp(t)
	sectionID := setupColegio(t, app)
	// Vincular un apoderado para María y autorizar a ambos.
	want(t, call(t, app, profeCol, "POST", "/api/guardians", map[string]string{"guardian": "madre.maria", "student": "maria"}), 204)
	want(t, call(t, app, madreLuis, "POST", "/api/guardian/consent", map[string]any{"student": "luis", "granted": true}), 204)
	want(t, call(t, app, actor{"col.madre.maria", "col", []string{"col-apoderados"}}, "POST", "/api/guardian/consent",
		map[string]any{"student": "maria", "granted": true}), 204)
	// Un alumno no vincula apoderados.
	want(t, call(t, app, luisCol, "POST", "/api/guardians", map[string]string{"guardian": "x", "student": "luis"}), 404)

	can := func(from, to string) bool {
		r := want(t, call(t, app, dirCol, "GET", "/api/policy/can-contact?from="+from+"&to="+to, nil), 200).json(t)
		return r["allowed"] == true
	}
	if !can("luis", "profe") || !can("profe", "luis") || !can("luis", "madre.luis") {
		t.Fatal("un menor debe poder contactar a su docente y a su apoderado")
	}
	if can("luis", "maria") {
		t.Fatal("por defecto los menores no se escriben entre compañeros")
	}
	if can("luis", "madre.maria") || can("profe", "luis") == false {
		t.Fatal("un menor no contacta al apoderado de otro")
	}
	// Con chat entre compañeros activado en el registro, sí.
	app.config.Tenants["col"].MinorsPeerChat = true
	if !can("luis", "maria") {
		t.Fatal("con peer_chat los compañeros de sección sí pueden")
	}
	// Sin consentimiento, nadie puede contactar al menor ni él a nadie.
	want(t, call(t, app, madreLuis, "POST", "/api/guardian/consent", map[string]any{"student": "luis", "granted": false}), 204)
	if can("luis", "profe") || can("profe", "luis") || can("maria", "luis") {
		t.Fatal("un menor sin consentimiento queda aislado")
	}
	policy := want(t, call(t, app, dirCol, "GET", "/api/policy/contacts", nil), 200).json(t)
	if len(policy["minors"].([]any)) != 2 {
		t.Fatalf("política inesperada: %v", policy)
	}
	want(t, call(t, app, profeCol, "GET", "/api/policy/contacts", nil), 403)
	_ = sectionID
}

func TestInstitucionSuperiorNoTieneApoderadosNiRestricciones(t *testing.T) {
	app := newTestApp(t)
	setupSection(t, app)
	want(t, call(t, app, admin, "GET", "/api/policy/contacts", nil), 404)
	want(t, call(t, app, actor{"uni.papa", "uni", []string{"uni-apoderados"}}, "GET", "/api/guardian/children", nil), 404)
	want(t, call(t, app, docente, "POST", "/api/guardians", map[string]string{"guardian": "a", "student": "ana"}), 404)
	// Un alumno de una universidad no necesita consentimiento.
	want(t, call(t, app, ana, "GET", "/api/courses", nil), 200)
	// Aunque un alumno figure como menor en el CSV, fuera de un colegio no se restringe.
	d := app.store.data
	if ok, _ := d.canContact(app.config.Tenants["uni"], "ana", "beto"); !ok {
		t.Fatal("sin colegio no hay restricción de contactos")
	}
}

func TestApoderadoVeLibretaYAsistenciaDeSuHijo(t *testing.T) {
	app := newTestApp(t)
	sectionID := setupColegio(t, app)
	want(t, call(t, app, madreLuis, "POST", "/api/guardian/consent", map[string]any{"student": "luis", "granted": true}), 204)
	tarea := idOf(t, want(t, call(t, app, profeCol, "POST", "/api/sections/"+sectionID+"/assignments", map[string]any{"title": "Práctica"}), 201))
	want(t, call(t, app, profeCol, "PUT", "/api/assignments/"+tarea+"/submissions/luis/grade", map[string]any{"score": 15}), 204)
	child := want(t, call(t, app, madreLuis, "GET", "/api/guardian/children/luis", nil), 200).json(t)
	if child["grades"].([]any)[0].(map[string]any)["average"].(float64) != 15 {
		t.Fatalf("libreta del hijo inesperada: %v", child)
	}
	want(t, call(t, app, madreLuis, "GET", "/api/guardian/children/maria", nil), 404)
	want(t, call(t, app, luisCol, "GET", "/api/guardian/children/luis", nil), 403)
}

func TestPersistenciaYAislamientoEntreInstituciones(t *testing.T) {
	app := newTestApp(t)
	_, sectionID := setupSection(t, app)
	// Otra institución no ve la sección por su id.
	want(t, call(t, app, profeCol, "GET", "/api/sections/"+sectionID, nil), 404)
	// Reabrir el almacenamiento conserva los datos.
	reopened, err := newStore(app.config.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(reopened.data.Sections) != 1 || len(reopened.data.Sections[0].Students) != 2 {
		t.Fatalf("los datos no se conservaron: %+v", reopened.data.Sections)
	}
	info, err := os.Stat(filepath.Join(app.config.DataDir, "aula.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("el archivo de datos debe ser 0600: %v %v", info, err)
	}
	// Un archivo dañado detiene el arranque en lugar de borrar los registros.
	if err := os.WriteFile(filepath.Join(app.config.DataDir, "aula.json"), []byte("{no es json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newStore(app.config.DataDir); err == nil {
		t.Fatal("un JSON dañado debe impedir el arranque")
	}
}

func TestEliminarCursoArrastraSusDatos(t *testing.T) {
	app := newTestApp(t)
	courseID, sectionID := setupSection(t, app)
	tarea := idOf(t, want(t, call(t, app, docente, "POST", "/api/sections/"+sectionID+"/assignments", map[string]any{"title": "T"}), 201))
	want(t, call(t, app, ana, "PUT", "/api/assignments/"+tarea+"/submission", map[string]string{"text": "ok"}), 200)
	want(t, call(t, app, otro, "DELETE", "/api/courses/"+courseID, nil), 404)
	want(t, call(t, app, docente, "DELETE", "/api/courses/"+courseID, nil), 204)
	d := app.store.data
	if len(d.Courses)+len(d.Sections)+len(d.Assignments)+len(d.Submissions) != 0 {
		t.Fatalf("quedaron datos huérfanos: %+v", d)
	}
}

func TestQuitarAlumnoBorraSusDatos(t *testing.T) {
	app := newTestApp(t)
	_, sectionID := setupSection(t, app)
	tarea := idOf(t, want(t, call(t, app, docente, "POST", "/api/sections/"+sectionID+"/assignments", map[string]any{"title": "T"}), 201))
	want(t, call(t, app, ana, "PUT", "/api/assignments/"+tarea+"/submission", map[string]string{"text": "ok"}), 200)
	want(t, call(t, app, docente, "DELETE", "/api/sections/"+sectionID+"/students/ana", nil), 204)
	if len(app.store.data.Submissions) != 0 {
		t.Fatal("las entregas del alumno retirado deben eliminarse")
	}
	want(t, call(t, app, docente, "DELETE", "/api/sections/"+sectionID+"/students/ana", nil), 404)
}
