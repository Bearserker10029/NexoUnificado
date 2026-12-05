package main

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

//go:embed static/*
var staticFiles embed.FS

var (
	idPattern   = regexp.MustCompile(`^[a-f0-9]{32}$`)
	areaPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
)

type fileType struct {
	contentType string
	inline      bool
}

// Lista cerrada: el material se sirve desde el mismo origen, así que nunca se
// admite nada que el navegador pueda ejecutar (HTML, SVG, scripts).
var fileTypes = map[string]fileType{
	".pdf":  {"application/pdf", true},
	".mp4":  {"video/mp4", true},
	".webm": {"video/webm", true},
	".mp3":  {"audio/mpeg", true},
	".png":  {"image/png", true},
	".jpg":  {"image/jpeg", true},
	".jpeg": {"image/jpeg", true},
	".txt":  {"text/plain; charset=utf-8", true},
	".docx": {"application/vnd.openxmlformats-officedocument.wordprocessingml.document", false},
	".pptx": {"application/vnd.openxmlformats-officedocument.presentationml.presentation", false},
	".xlsx": {"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", false},
	".odt":  {"application/vnd.oasis.opendocument.text", false},
	".odp":  {"application/vnd.oasis.opendocument.presentation", false},
	".zip":  {"application/zip", false},
}

// App contiene las dependencias del servicio de capacitación.
type App struct {
	config     *Config
	codec      *signedCodec
	store      *Store
	httpClient *http.Client
	now        func() time.Time
}

func newApp(config *Config) (*App, error) {
	store, err := newStore(config.DataDir)
	if err != nil {
		return nil, err
	}
	return &App{
		config: config,
		codec:  newSignedCodec(config.SessionSecret),
		store:  store,
		httpClient: &http.Client{
			Timeout: config.UpstreamTimeout,
			// No seguir redirecciones: las cookies de Nextcloud no deben salir.
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
		},
		now: time.Now,
	}, nil
}

func (a *App) routes() http.Handler {
	static, err := fs.Sub(staticFiles, "static")
	if err != nil {
		panic(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		http.ServeFileFS(w, r, static, "index.html")
	})
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))
	mux.HandleFunc("GET /api/courses", a.user(a.list))
	mux.HandleFunc("POST /api/courses", a.manager(a.create))
	mux.HandleFunc("DELETE /api/courses/{id}", a.manager(a.remove))
	mux.HandleFunc("GET /api/courses/{id}/report", a.manager(a.report))
	mux.HandleFunc("GET /api/report.csv", a.manager(a.reportCSV))
	mux.HandleFunc("POST /api/courses/{id}/lessons", a.manager(a.addLesson))
	mux.HandleFunc("DELETE /api/courses/{id}/lessons/{lesson}", a.manager(a.removeLesson))
	mux.HandleFunc("POST /api/courses/{id}/lessons/{lesson}/up", a.manager(a.raiseLesson))
	mux.HandleFunc("POST /api/courses/{id}/lessons/{lesson}/done", a.user(a.finishLesson))
	mux.HandleFunc("POST /api/courses/{id}/exam/start", a.user(a.startExam))
	mux.HandleFunc("GET /api/courses/{id}/exam", a.user(a.takeExam))
	mux.HandleFunc("POST /api/courses/{id}/exam", a.user(a.submitExam))
	mux.HandleFunc("GET /api/courses/{id}/exam/editor", a.manager(a.editExam))
	mux.HandleFunc("PUT /api/courses/{id}/exam", a.manager(a.saveExam))
	mux.HandleFunc("DELETE /api/courses/{id}/exam", a.manager(a.removeExam))
	mux.HandleFunc("DELETE /api/courses/{id}/attempts/{username}", a.manager(a.resetAttempts))
	mux.HandleFunc("GET /material/{id}", a.user(a.material))
	mux.HandleFunc("GET /material/{id}/{lesson}", a.user(a.material))
	return a.headers(mux)
}

func (a *App) headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy",
			"default-src 'self'; frame-ancestors 'self'; base-uri 'none'; form-action 'self'; object-src 'self'; style-src 'self' 'unsafe-inline'")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

type handler func(http.ResponseWriter, *http.Request, *Identity)

// user exige sesión de una empresa y, para cambios, una petición del propio sitio.
func (a *App) user(next handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !validMutation(r) {
			writeError(w, http.StatusForbidden, "Solicitud no válida. Recarga la página.")
			return
		}
		identity, err := a.authenticated(r)
		if err != nil || identity.Tenant == "" {
			writeError(w, http.StatusUnauthorized, "Inicia sesión con la cuenta de tu empresa.")
			return
		}
		next(w, r, identity)
	}
}

func (a *App) manager(next handler) http.HandlerFunc {
	return a.user(func(w http.ResponseWriter, r *http.Request, identity *Identity) {
		if !identity.canManage() {
			writeError(w, http.StatusForbidden, "Solo los administradores o Recursos Humanos pueden hacer esto.")
			return
		}
		next(w, r, identity)
	})
}

func validMutation(r *http.Request) bool {
	if r.Header.Get("X-Nexo-Training") != "1" {
		return false
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		parsed, err := url.Parse(origin)
		if err != nil || !strings.EqualFold(parsed.Host, r.Host) {
			return false
		}
	}
	return true
}

// accessible busca la capacitación y comprueba que le corresponda a la persona.
// Responde igual si no existe o si no está asignada.
func (a *App) accessible(w http.ResponseWriter, r *http.Request, identity *Identity) (Course, bool) {
	course, err := a.store.Course(identity.Tenant, r.PathValue("id"))
	if err != nil || !(identity.canManage() || course.assignedTo(identity.areas())) {
		writeError(w, http.StatusNotFound, ErrNotFound.Error())
		return Course{}, false
	}
	return course, true
}

func (a *App) list(w http.ResponseWriter, r *http.Request, identity *Identity) {
	if err := a.store.Remember(identity); err != nil {
		internalError(w, err)
		return
	}
	manage := identity.canManage()
	areas := identity.areas()
	people := a.store.People(identity.Tenant)
	courses := []map[string]any{}
	for _, course := range a.store.Courses(identity.Tenant) {
		assigned := course.assignedTo(areas)
		if !assigned && !manage {
			continue
		}
		progress := a.store.Progress(course.ID)
		mine, opened := progress[identity.Username]
		item := map[string]any{
			"id": course.ID, "title": course.Title, "description": course.Description,
			"areas":   course.Areas,
			"dueDate": course.DueDate, "assigned": assigned,
			"opened": opened, "completed": mine.CompletedAt != nil,
			"hasExam":   course.Exam != nil,
			"lessons":   course.lessonViews(mine, manage),
			"examReady": course.examReady(mine),
		}
		if course.Exam != nil {
			item["score"], item["attempts"] = mine.Score, mine.Attempts
		}
		if manage {
			total, done := 0, 0
			for name, person := range people {
				if course.assignedTo(person.Areas) {
					total++
					if progress[name].CompletedAt != nil {
						done++
					}
				}
			}
			item["people"], item["done"] = total, done
		}
		courses = append(courses, item)
	}
	response := map[string]any{
		"user":        map[string]any{"displayName": identity.DisplayName, "tenant": identity.Tenant, "canManage": manage},
		"courses":     courses,
		"maxUploadMB": a.config.MaxUploadBytes >> 20,
	}
	if manage {
		known := []string{}
		for _, person := range people {
			known = append(known, person.Areas...)
		}
		slices.Sort(known)
		response["areas"] = slices.Compact(known)
	}
	writeJSON(w, http.StatusOK, response)
}

// upload es un material recibido pero todavía no publicado.
type upload struct {
	path, name string
}

type inputError string

func (e inputError) Error() string { return string(e) }

// readForm lee el formulario sin cargar el archivo en memoria ni en /tmp.
func (a *App) readForm(r *http.Request) (url.Values, *upload, error) {
	reader, err := r.MultipartReader()
	if err != nil {
		return nil, nil, inputError("Formulario no válido.")
	}
	values := url.Values{}
	var file *upload
	for count := 0; ; count++ {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			return values, file, nil
		}
		if err != nil {
			return nil, file, err
		}
		if count > 20 {
			return nil, file, inputError("Formulario no válido.")
		}
		if part.FormName() != "file" {
			raw, err := io.ReadAll(io.LimitReader(part, 16<<10))
			if err != nil {
				return nil, file, err
			}
			values.Add(part.FormName(), string(raw))
			continue
		}
		if part.FileName() == "" {
			continue
		}
		if file != nil {
			return nil, file, inputError("Adjunta un solo archivo.")
		}
		name := cleanText(part.FileName())
		if _, ok := fileTypes[strings.ToLower(filepath.Ext(name))]; !ok || utf8.RuneCountInString(name) > 200 {
			return nil, file, inputError("Tipo de archivo no admitido. Usa PDF, video MP4/WebM, MP3, imagen, texto, Office, OpenDocument o ZIP.")
		}
		target, err := os.CreateTemp(filepath.Join(a.config.DataDir, "files"), ".subida-*")
		if err != nil {
			return nil, file, err
		}
		file = &upload{path: target.Name(), name: name}
		size, err := io.Copy(target, part)
		if err = errors.Join(err, target.Close()); err != nil {
			return nil, file, err
		}
		if size == 0 {
			return nil, file, inputError("El archivo está vacío.")
		}
	}
}

func cleanText(value string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r != '\n' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(value, "")))
}

func (a *App) newCourse(values url.Values, file *upload, identity *Identity) (Course, error) {
	course := Course{
		Tenant: identity.Tenant, CreatedBy: identity.Username, CreatedAt: a.now().UTC(),
		Title: cleanText(values.Get("title")), Description: cleanText(values.Get("description")),
		Link: strings.TrimSpace(values.Get("link")), DueDate: strings.TrimSpace(values.Get("dueDate")),
		Areas: []string{},
	}
	if course.Title == "" || utf8.RuneCountInString(course.Title) > 150 {
		return course, inputError("Escribe un título de hasta 150 caracteres.")
	}
	if utf8.RuneCountInString(course.Description) > 3000 {
		return course, inputError("La descripción admite hasta 3000 caracteres.")
	}
	if (course.Link == "") == (file == nil) {
		return course, inputError("Adjunta un archivo o escribe un enlace (solo una de las dos cosas).")
	}
	if course.Link != "" {
		if err := validLink(course.Link); err != nil {
			return course, err
		}
	}
	if course.DueDate != "" {
		if _, err := time.Parse("2006-01-02", course.DueDate); err != nil {
			return course, inputError("La fecha límite no es válida.")
		}
	}
	for _, raw := range strings.Split(values.Get("areas"), ",") {
		area := strings.ToLower(strings.TrimSpace(raw))
		area = strings.TrimPrefix(area, identity.Tenant+"-area-")
		if area == "" {
			continue
		}
		if !areaPattern.MatchString(area) {
			return course, inputError("Escribe las áreas como aparecen en Sectores y usuarios, separadas por comas.")
		}
		course.Areas = append(course.Areas, area)
	}
	slices.Sort(course.Areas)
	course.Areas = slices.Compact(course.Areas)
	if file != nil {
		course.FileName = file.name
	}
	id, err := newID()
	course.ID = id
	return course, err
}

func validLink(link string) error {
	parsed, err := url.Parse(link)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || len(link) > 2000 {
		return inputError("El enlace debe empezar por https://")
	}
	return nil
}

func newID() (string, error) {
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	return hex.EncodeToString(random), nil
}

func (a *App) create(w http.ResponseWriter, r *http.Request, identity *Identity) {
	r.Body = http.MaxBytesReader(w, r.Body, a.config.MaxUploadBytes+1<<20)
	values, file, err := a.readForm(r)
	if file != nil {
		// Si se publica, el archivo ya se habrá movido y esto no hace nada.
		defer func() { _ = os.Remove(file.path) }()
	}
	var course Course
	if err == nil {
		course, err = a.newCourse(values, file, identity)
	}
	if err == nil && file != nil {
		err = os.Rename(file.path, a.store.filePath(course.ID))
	}
	if err == nil {
		if err = a.store.Add(course); err != nil && file != nil {
			_ = os.Remove(a.store.filePath(course.ID))
		}
	}
	if err != nil {
		fail(w, err)
		return
	}
	log.Printf("capacitación: %s publicó %s en %s", identity.Username, course.ID, identity.Tenant)
	writeJSON(w, http.StatusCreated, map[string]string{"id": course.ID})
}

// fail traduce un error a la respuesta que ve la persona.
func fail(w http.ResponseWriter, err error) {
	var input inputError
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "El archivo supera el tamaño máximo.")
	case errors.As(err, &input):
		writeError(w, http.StatusBadRequest, input.Error())
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrNoExam), errors.Is(err, ErrNoLesson):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrNotOpened), errors.Is(err, ErrLocked), errors.Is(err, ErrExamChanged),
		errors.Is(err, ErrPassed), errors.Is(err, ErrNoAttempts), errors.Is(err, ErrNotYetOpened),
		errors.Is(err, ErrNotStarted), errors.Is(err, ErrTimeUp):
		writeError(w, http.StatusConflict, err.Error())
	default:
		internalError(w, err)
	}
}

func (a *App) remove(w http.ResponseWriter, r *http.Request, identity *Identity) {
	err := a.store.Delete(identity.Tenant, r.PathValue("id"))
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case err != nil:
		internalError(w, err)
	default:
		log.Printf("capacitación: %s eliminó %s en %s", identity.Username, r.PathValue("id"), identity.Tenant)
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

// material entrega el archivo o redirige al enlace de una lección y anota que
// se abrió.
func (a *App) material(w http.ResponseWriter, r *http.Request, identity *Identity) {
	if !idPattern.MatchString(r.PathValue("id")) {
		writeError(w, http.StatusNotFound, ErrNotFound.Error())
		return
	}
	course, ok := a.accessible(w, r, identity)
	if !ok {
		return
	}
	stepID := r.PathValue("lesson")
	if stepID == "" {
		stepID = mainStep
	}
	position, step, ok := course.step(stepID)
	if !ok || !step.hasMaterial() {
		fail(w, ErrNoLesson)
		return
	}
	progress := a.store.Progress(course.ID)[identity.Username]
	if !identity.canManage() && !progress.done(step.ID) && !course.unlocked(position, progress) {
		fail(w, ErrLocked)
		return
	}
	if err := errors.Join(a.store.Remember(identity), a.store.View(course.ID, identity.Username, step.ID, a.now())); err != nil {
		internalError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	if step.Link != "" {
		http.Redirect(w, r, step.Link, http.StatusFound)
		return
	}
	fileID := step.ID
	if fileID == mainStep {
		fileID = course.ID
	}
	file, err := os.Open(a.store.filePath(fileID))
	if err != nil {
		internalError(w, err)
		return
	}
	defer file.Close()
	kind, known := fileTypes[strings.ToLower(filepath.Ext(step.FileName))]
	if !known {
		kind = fileType{contentType: "application/octet-stream"}
	}
	disposition := "attachment"
	if kind.inline {
		disposition = "inline"
	}
	w.Header().Set("Content-Type", kind.contentType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": step.FileName}))
	http.ServeContent(w, r, "", step.CreatedAt, file)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("capacitación: error al escribir JSON: %v", err)
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func internalError(w http.ResponseWriter, err error) {
	log.Printf("capacitación: error interno: %v", err)
	writeError(w, http.StatusInternalServerError, "No se pudo completar la operación. Inténtalo de nuevo.")
}
