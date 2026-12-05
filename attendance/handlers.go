package main

import (
	"context"
	"embed"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

//go:embed static/*
var staticFiles embed.FS

var dateLayout = "2006-01-02"

// App contiene las dependencias del servicio de asistencia.
type App struct {
	config     *Config
	codec      *signedCodec
	store      attendanceStore
	httpClient *http.Client
	now        func() time.Time
}

func newApp(config *Config) (*App, error) {
	store, err := newStore(config)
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
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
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
	mux.HandleFunc("GET /healthz", a.healthz)
	mux.HandleFunc("GET /{$}", a.index)
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(http.FS(staticRoot))))

	mux.HandleFunc("GET /api/me", a.apiMe)
	mux.HandleFunc("GET /api/today", a.apiToday)
	mux.HandleFunc("GET /api/history", a.apiHistory)
	mux.HandleFunc("GET /api/report", a.apiReport)
	mux.HandleFunc("GET /api/report.csv", a.apiReportCSV)
	mux.HandleFunc("GET /api/users", a.apiUsers)
	mux.HandleFunc("POST /api/check-in", a.apiCheckIn)
	mux.HandleFunc("POST /api/check-out", a.apiCheckOut)
	mux.HandleFunc("POST /api/break/start", a.apiBreakStart)
	mux.HandleFunc("POST /api/break/end", a.apiBreakEnd)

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

func (a *App) index(w http.ResponseWriter, r *http.Request) {
	raw, err := staticFiles.ReadFile("static/index.html")
	if err != nil {
		http.Error(w, "No se pudo cargar la interfaz", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(raw)
}

func (a *App) healthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if err := a.store.Ping(ctx); err != nil {
		http.Error(w, "base de datos no disponible", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("ok\n"))
}

func (a *App) apiMe(w http.ResponseWriter, r *http.Request) {
	identity, err := a.authenticated(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "Inicia sesión para registrar tu asistencia.")
		return
	}
	now := a.now()
	record, err := a.store.Day(r.Context(), identity.Tenant, identity.Username, a.localDate(now))
	if errors.Is(err, ErrNotFound) {
		record = nil
	} else if err != nil {
		a.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user": map[string]any{
			"username":    identity.Username,
			"displayName": identity.DisplayName,
			"tenant":      identity.Tenant,
			"canReport":   identity.canReport(),
		},
		"today":      a.recordJSON(record, now),
		"serverTime": a.isoLocal(now),
		"timeZone":   a.config.Location.String(),
	})
}

func (a *App) apiToday(w http.ResponseWriter, r *http.Request) {
	identity, err := a.authenticated(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "Inicia sesión para registrar tu asistencia.")
		return
	}
	now := a.now()
	record, err := a.store.Day(r.Context(), identity.Tenant, identity.Username, a.localDate(now))
	if errors.Is(err, ErrNotFound) {
		record = nil
	} else if err != nil {
		a.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"today":      a.recordJSON(record, now),
		"serverTime": a.isoLocal(now),
	})
}

func (a *App) apiHistory(w http.ResponseWriter, r *http.Request) {
	identity, err := a.authenticated(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "Inicia sesión para consultar tu asistencia.")
		return
	}
	from, to, err := a.rangeFromRequest(r, 14)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	records, err := a.store.Records(r.Context(), identity.Tenant, identity.Username, from, to)
	if err != nil {
		a.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"from": from,
		"to":   to,
		"rows": a.recordsJSON(records, a.now()),
	})
}

func (a *App) apiReport(w http.ResponseWriter, r *http.Request) {
	identity, err := a.authenticated(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "Inicia sesión para consultar el reporte.")
		return
	}
	if !identity.canReport() {
		writeError(w, http.StatusForbidden, "Solo los administradores o Recursos Humanos pueden ver el reporte.")
		return
	}
	from, to, username, err := a.reportFilters(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	records, err := a.store.Records(r.Context(), identity.Tenant, username, from, to)
	if err != nil {
		a.internalError(w, err)
		return
	}
	now := a.now()
	rows := a.recordsJSON(records, now)
	writeJSON(w, http.StatusOK, map[string]any{
		"from":   from,
		"to":     to,
		"rows":   rows,
		"totals": totalsJSON(rows),
	})
}

func (a *App) apiReportCSV(w http.ResponseWriter, r *http.Request) {
	identity, err := a.authenticated(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "Inicia sesión para descargar el reporte.")
		return
	}
	if !identity.canReport() {
		writeError(w, http.StatusForbidden, "Solo los administradores o Recursos Humanos pueden descargar el reporte.")
		return
	}
	from, to, username, err := a.reportFilters(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	records, err := a.store.Records(r.Context(), identity.Tenant, username, from, to)
	if err != nil {
		a.internalError(w, err)
		return
	}
	now := a.now()
	filenameTenant := identity.Tenant
	if filenameTenant == "" {
		filenameTenant = "empresa"
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition",
		fmt.Sprintf(`attachment; filename="asistencia-%s-%s-%s.csv"`, filenameTenant, from, to))
	_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF}) // BOM: Excel abre UTF-8 correctamente.
	writer := csv.NewWriter(w)
	writer.UseCRLF = true
	_ = writer.Write([]string{
		"Empresa", "Usuario", "Nombre", "Fecha", "Entrada", "Salida",
		"Descanso (min)", "Trabajado (h)", "Estado",
	})
	for _, record := range records {
		row := a.recordJSON(record, now)
		_ = writer.Write([]string{
			identity.Tenant,
			record.Username,
			record.DisplayName,
			record.WorkDate,
			a.clock(record.CheckIn),
			a.clock(record.CheckOut),
			strconv.FormatInt(row["breakSeconds"].(int64)/60, 10),
			fmt.Sprintf("%.2f", float64(row["workedSeconds"].(int64))/3600),
			row["status"].(string),
		})
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		log.Printf("asistencia: error al escribir CSV: %v", err)
	}
}

func (a *App) apiUsers(w http.ResponseWriter, r *http.Request) {
	identity, err := a.authenticated(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "Inicia sesión para consultar las personas.")
		return
	}
	if !identity.canReport() {
		writeError(w, http.StatusForbidden, "Solo los administradores o Recursos Humanos pueden ver esta lista.")
		return
	}
	users, err := a.store.Users(r.Context(), identity.Tenant)
	if err != nil {
		a.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": users})
}

func (a *App) apiCheckIn(w http.ResponseWriter, r *http.Request) {
	a.mutation(w, r, a.store.CheckIn)
}

func (a *App) apiCheckOut(w http.ResponseWriter, r *http.Request) {
	a.mutation(w, r, a.store.CheckOut)
}

func (a *App) apiBreakStart(w http.ResponseWriter, r *http.Request) {
	a.mutation(w, r, a.store.StartBreak)
}

func (a *App) apiBreakEnd(w http.ResponseWriter, r *http.Request) {
	a.mutation(w, r, a.store.EndBreak)
}

type mutationFunc func(context.Context, *Identity, time.Time, string) (*DayRecord, error)

func (a *App) mutation(w http.ResponseWriter, r *http.Request, action mutationFunc) {
	if !validMutation(r) {
		writeError(w, http.StatusForbidden, "Solicitud no válida. Recarga la página e inténtalo de nuevo.")
		return
	}
	identity, err := a.authenticated(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "Tu sesión venció. Inicia sesión de nuevo.")
		return
	}
	now := a.now()
	record, err := action(r.Context(), identity, now, clientIP(r))
	if err != nil {
		switch {
		case errors.Is(err, ErrAlreadyCheckedIn),
			errors.Is(err, ErrNotCheckedIn),
			errors.Is(err, ErrAlreadyCheckedOut),
			errors.Is(err, ErrOpenBreak),
			errors.Is(err, ErrNoOpenBreak):
			writeError(w, http.StatusConflict, err.Error())
		default:
			a.internalError(w, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"today":      a.recordJSON(record, now),
		"serverTime": a.isoLocal(now),
	})
}

func (a *App) reportFilters(r *http.Request) (string, string, string, error) {
	from, to, err := a.rangeFromRequest(r, 0)
	if err != nil {
		return "", "", "", err
	}
	username := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("username")))
	if username != "" && !usernamePattern.MatchString(username) {
		return "", "", "", errors.New("el usuario del filtro no es válido")
	}
	return from, to, username, nil
}

// rangeFromRequest interpreta from/to en la zona horaria de la empresa. Con
// defaultDays=0 el rango inicial es el mes en curso; con N, los últimos N días.
func (a *App) rangeFromRequest(r *http.Request, defaultDays int) (string, string, error) {
	location := a.config.Location
	now := a.now().In(location)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, location)
	to := today
	from := today
	if defaultDays > 0 {
		from = today.AddDate(0, 0, -(defaultDays - 1))
	} else {
		from = time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, location)
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("to")); raw != "" {
		parsed, err := time.ParseInLocation(dateLayout, raw, location)
		if err != nil {
			return "", "", errors.New("la fecha 'hasta' debe tener formato AAAA-MM-DD")
		}
		to = parsed
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("from")); raw != "" {
		parsed, err := time.ParseInLocation(dateLayout, raw, location)
		if err != nil {
			return "", "", errors.New("la fecha 'desde' debe tener formato AAAA-MM-DD")
		}
		from = parsed
	}
	if from.After(to) {
		return "", "", errors.New("la fecha 'desde' no puede ser posterior a 'hasta'")
	}
	if to.Sub(from) > 366*24*time.Hour {
		return "", "", errors.New("el rango no puede superar 366 días")
	}
	return from.Format(dateLayout), to.Format(dateLayout), nil
}

func (a *App) localDate(now time.Time) string {
	return now.In(a.config.Location).Format(dateLayout)
}

func (a *App) isoLocal(value time.Time) string {
	return value.In(a.config.Location).Format(time.RFC3339)
}

func (a *App) isoLocalPtr(value *time.Time) any {
	if value == nil {
		return nil
	}
	return a.isoLocal(*value)
}

func (a *App) clock(value *time.Time) string {
	if value == nil {
		return ""
	}
	return value.In(a.config.Location).Format("15:04")
}

func (a *App) recordJSON(record *DayRecord, now time.Time) map[string]any {
	result := map[string]any{
		"date":          a.localDate(now),
		"checkIn":       nil,
		"checkOut":      nil,
		"breaks":        []any{},
		"breakSeconds":  int64(0),
		"workedSeconds": int64(0),
		"openBreak":     false,
		"status":        "sin-registro",
	}
	if record == nil {
		return result
	}
	result["date"] = record.WorkDate
	result["checkIn"] = a.isoLocalPtr(record.CheckIn)
	result["checkOut"] = a.isoLocalPtr(record.CheckOut)

	breaks := make([]any, 0, len(record.Breaks))
	openBreak := false
	for _, item := range record.Breaks {
		breaks = append(breaks, map[string]any{
			"startedAt": a.isoLocal(item.StartedAt),
			"endedAt":   a.isoLocalPtr(item.EndedAt),
		})
		if item.EndedAt == nil {
			openBreak = true
		}
	}
	result["breaks"] = breaks
	result["openBreak"] = openBreak

	var breakSeconds int64
	for _, item := range record.Breaks {
		end := now
		if item.EndedAt != nil {
			end = *item.EndedAt
		}
		if end.After(item.StartedAt) {
			breakSeconds += int64(end.Sub(item.StartedAt).Seconds())
		}
	}
	result["breakSeconds"] = breakSeconds

	var workedSeconds int64
	if record.CheckIn != nil {
		end := now
		if record.CheckOut != nil {
			end = *record.CheckOut
		}
		if end.After(*record.CheckIn) {
			workedSeconds = int64(end.Sub(*record.CheckIn).Seconds()) - breakSeconds
		}
		if workedSeconds < 0 {
			workedSeconds = 0
		}
	}
	result["workedSeconds"] = workedSeconds

	switch {
	case record.CheckIn == nil:
		result["status"] = "incompleto"
	case record.CheckOut != nil:
		result["status"] = "finalizado"
	case openBreak:
		result["status"] = "descanso"
	default:
		result["status"] = "trabajando"
	}
	return result
}

func (a *App) recordsJSON(records []*DayRecord, now time.Time) []map[string]any {
	result := make([]map[string]any, 0, len(records))
	for _, record := range records {
		item := a.recordJSON(record, now)
		item["username"] = record.Username
		item["displayName"] = record.DisplayName
		result = append(result, item)
	}
	return result
}

func totalsJSON(rows []map[string]any) map[string]any {
	var worked, breaks int64
	for _, row := range rows {
		worked += row["workedSeconds"].(int64)
		breaks += row["breakSeconds"].(int64)
	}
	return map[string]any{
		"days":          len(rows),
		"workedSeconds": worked,
		"breakSeconds":  breaks,
	}
}

func validMutation(r *http.Request) bool {
	if strings.TrimSpace(r.Header.Get("X-Nexo-Attendance")) != "1" {
		return false
	}
	if site := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); site != "" &&
		site != "same-origin" && site != "none" {
		return false
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		parsed, err := url.Parse(origin)
		if err != nil || !strings.EqualFold(parsed.Host, r.Host) {
			return false
		}
	}
	return true
}

func clientIP(r *http.Request) string {
	if value := strings.TrimSpace(r.Header.Get("X-Real-IP")); value != "" {
		return value
	}
	if value := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); value != "" {
		if first, _, found := strings.Cut(value, ","); found {
			return strings.TrimSpace(first)
		}
		return value
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("asistencia: error al escribir JSON: %v", err)
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func (a *App) internalError(w http.ResponseWriter, err error) {
	log.Printf("asistencia: error interno: %v", err)
	writeError(w, http.StatusInternalServerError, "No se pudo completar la operación. Inténtalo de nuevo.")
}
