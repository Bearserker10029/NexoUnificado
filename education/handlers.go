package main

import (
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
)

//go:embed static/*
var staticFiles embed.FS

// App contiene las dependencias del servicio del aula.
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
			// No seguir redirecciones: las cookies de Nextcloud no deben
			// viajar a otro host si el OCS responde con un redirect.
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
		},
		now: time.Now,
	}, nil
}

func (a *App) routes() http.Handler {
	staticRoot, err := fs.Sub(staticFiles, "static")
	if err != nil {
		panic(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /{$}", a.index)
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(http.FS(staticRoot))))

	// Sesión y cursos
	mux.HandleFunc("GET /api/me", a.user(a.apiMe))
	mux.HandleFunc("GET /api/courses", a.member(a.apiCourses))
	mux.HandleFunc("POST /api/courses", a.member(a.apiCreateCourse))
	mux.HandleFunc("DELETE /api/courses/{id}", a.member(a.apiDeleteCourse))
	mux.HandleFunc("POST /api/courses/{id}/sections", a.member(a.apiCreateSection))
	mux.HandleFunc("POST /api/courses/{id}/lessons", a.member(a.apiCreateLesson))
	mux.HandleFunc("DELETE /api/courses/{id}/lessons/{lesson}", a.member(a.apiDeleteLesson))
	mux.HandleFunc("POST /api/courses/{id}/lessons/{lesson}/done", a.member(a.apiLessonDone))

	// Secciones y alumnos
	mux.HandleFunc("GET /api/sections/{id}", a.member(a.apiSection))
	mux.HandleFunc("DELETE /api/sections/{id}", a.member(a.apiDeleteSection))
	mux.HandleFunc("POST /api/sections/{id}/teachers", a.member(a.apiAddTeacher))
	mux.HandleFunc("POST /api/sections/{id}/students", a.member(a.apiAddStudent))
	mux.HandleFunc("POST /api/sections/{id}/students/csv", a.member(a.apiImportStudents))
	mux.HandleFunc("DELETE /api/sections/{id}/students/{username}", a.member(a.apiRemoveStudent))

	// Tareas y notas
	mux.HandleFunc("GET /api/sections/{id}/assignments", a.member(a.apiAssignments))
	mux.HandleFunc("POST /api/sections/{id}/assignments", a.member(a.apiCreateAssignment))
	mux.HandleFunc("DELETE /api/assignments/{id}", a.member(a.apiDeleteAssignment))
	mux.HandleFunc("GET /api/assignments/{id}/submissions", a.member(a.apiSubmissions))
	mux.HandleFunc("PUT /api/assignments/{id}/submission", a.member(a.apiSubmit))
	mux.HandleFunc("PUT /api/assignments/{id}/submissions/{username}/grade", a.member(a.apiGrade))
	mux.HandleFunc("GET /api/sections/{id}/grades", a.member(a.apiGrades))
	mux.HandleFunc("GET /api/sections/{id}/libreta.csv", a.member(a.apiLibretaCSV))
	mux.HandleFunc("GET /api/me/grades", a.member(a.apiMyGrades))
	mux.HandleFunc("GET /api/me/libreta.csv", a.member(a.apiMyLibretaCSV))

	// Asistencia por clase
	mux.HandleFunc("GET /api/sections/{id}/classes", a.member(a.apiClasses))
	mux.HandleFunc("POST /api/sections/{id}/classes", a.member(a.apiCreateClass))
	mux.HandleFunc("PUT /api/classes/{id}/marks", a.member(a.apiMarks))
	mux.HandleFunc("GET /api/sections/{id}/attendance", a.member(a.apiAttendance))
	mux.HandleFunc("GET /api/sections/{id}/attendance.csv", a.member(a.apiAttendanceCSV))
	mux.HandleFunc("GET /api/me/attendance", a.member(a.apiMyAttendance))

	// Apoderados y reglas para menores (solo colegios)
	mux.HandleFunc("POST /api/guardians", a.member(a.apiLinkGuardian))
	mux.HandleFunc("GET /api/guardian/children", a.user(a.apiGuardianChildren))
	mux.HandleFunc("POST /api/guardian/consent", a.user(a.apiGuardianConsent))
	mux.HandleFunc("GET /api/guardian/children/{username}", a.user(a.apiGuardianChild))
	mux.HandleFunc("GET /api/policy/contacts", a.member(a.apiPolicyContacts))
	mux.HandleFunc("GET /api/policy/can-contact", a.member(a.apiPolicyCanContact))

	return a.headers(mux)
}

func (a *App) headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		w.Header().Set("Content-Security-Policy",
			"default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; "+
				"connect-src 'self'; frame-ancestors 'self'; base-uri 'none'; form-action 'self'; object-src 'none'")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) index(w http.ResponseWriter, _ *http.Request) {
	raw, err := staticFiles.ReadFile("static/index.html")
	if err != nil {
		http.Error(w, "No se pudo cargar la interfaz", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(raw)
}

// ---- envoltorios de autenticación ----

type handler func(w http.ResponseWriter, r *http.Request, c *callContext)

// callContext reúne a la persona y los datos de su institución.
type callContext struct {
	identity *Identity
	tenant   *TenantInfo
}

func validMutation(r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	if r.Header.Get("X-Nexo-Education") != "1" {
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

// user exige sesión de una institución educativa y, para cambios, una
// petición del propio sitio.
func (a *App) user(next handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !validMutation(r) {
			writeError(w, http.StatusForbidden, "Solicitud no válida. Recarga la página.")
			return
		}
		identity, err := a.authenticated(r)
		if err != nil || identity.Tenant == "" {
			writeError(w, http.StatusUnauthorized, "Inicia sesión con la cuenta de tu institución.")
			return
		}
		next(w, r, &callContext{identity: identity, tenant: a.config.Tenants[identity.Tenant]})
	}
}

// member es user más la regla de consentimiento: en un colegio, un alumno menor
// sin consentimiento de su apoderado no usa el aula.
func (a *App) member(next handler) http.HandlerFunc {
	return a.user(func(w http.ResponseWriter, r *http.Request, c *callContext) {
		if !c.identity.canTeach() {
			var blocked bool
			_ = a.store.view(func(d *database) error {
				blocked = d.needsConsent(c.tenant, c.identity.Username)
				return nil
			})
			if blocked {
				writeJSON(w, http.StatusForbidden, map[string]string{
					"error": "Tu apoderado todavía no dio su consentimiento para usar el aula.",
					"code":  "consent",
				})
				return
			}
		}
		next(w, r, c)
	})
}

// ---- JSON ----

func readJSON(w http.ResponseWriter, r *http.Request, value any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		writeError(w, http.StatusBadRequest, "La solicitud no es válida.")
		return false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "La solicitud no es válida.")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("aula: error al escribir JSON: %v", err)
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

// fail traduce errores de dominio a respuestas HTTP.
func fail(w http.ResponseWriter, err error) {
	var input inputError
	switch {
	case errors.As(err, &input):
		writeError(w, http.StatusBadRequest, input.Error())
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrForbidden):
		writeError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, ErrConflict):
		writeError(w, http.StatusConflict, err.Error())
	default:
		log.Printf("aula: error interno: %v", err)
		writeError(w, http.StatusInternalServerError, "No se pudo completar la operación. Inténtalo de nuevo.")
	}
}

// ErrConflict: la operación choca con el estado actual (por ejemplo, entregar
// una tarea ya calificada).
var ErrConflict = errors.New("la operación no es posible en este momento")

type conflict string

func (c conflict) Error() string        { return string(c) }
func (c conflict) Is(target error) bool { return target == ErrConflict }
