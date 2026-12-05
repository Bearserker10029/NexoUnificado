package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type fakeStore struct {
	day         *DayRecord
	records     []*DayRecord
	users       []UserSummary
	dayErr      error
	recordsErr  error
	usersErr    error
	mutationErr error
	lastAction  string
	lastIP      string
}

func (f *fakeStore) Day(context.Context, string, string, string) (*DayRecord, error) {
	if f.dayErr != nil {
		return nil, f.dayErr
	}
	if f.day == nil {
		return nil, ErrNotFound
	}
	return f.day, nil
}

func (f *fakeStore) Records(context.Context, string, string, string, string) ([]*DayRecord, error) {
	if f.recordsErr != nil {
		return nil, f.recordsErr
	}
	return f.records, nil
}

func (f *fakeStore) Users(context.Context, string) ([]UserSummary, error) {
	if f.usersErr != nil {
		return nil, f.usersErr
	}
	return f.users, nil
}

func (f *fakeStore) mutation(action string, identity *Identity) (*DayRecord, error) {
	f.lastAction = action
	if f.mutationErr != nil {
		return nil, f.mutationErr
	}
	if f.day != nil {
		return f.day, nil
	}
	now := time.Date(2026, 12, 5, 14, 30, 0, 0, time.UTC)
	return &DayRecord{
		ID: 1, Tenant: identity.Tenant, Username: identity.Username,
		DisplayName: identity.DisplayName, WorkDate: "2026-12-05", CheckIn: &now,
	}, nil
}

func (f *fakeStore) CheckIn(_ context.Context, identity *Identity, _ time.Time, ip string) (*DayRecord, error) {
	f.lastIP = ip
	return f.mutation("check_in", identity)
}

func (f *fakeStore) CheckOut(_ context.Context, identity *Identity, _ time.Time, ip string) (*DayRecord, error) {
	f.lastIP = ip
	return f.mutation("check_out", identity)
}

func (f *fakeStore) StartBreak(_ context.Context, identity *Identity, _ time.Time, ip string) (*DayRecord, error) {
	f.lastIP = ip
	return f.mutation("break_start", identity)
}

func (f *fakeStore) EndBreak(_ context.Context, identity *Identity, _ time.Time, ip string) (*DayRecord, error) {
	f.lastIP = ip
	return f.mutation("break_end", identity)
}

func (f *fakeStore) Ping(context.Context) error { return nil }
func (f *fakeStore) Close() error               { return nil }

func serve(app *App, request *http.Request) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	app.routes().ServeHTTP(recorder, request)
	return recorder
}

func TestAPIMeWithoutSession(t *testing.T) {
	app := testApp(&fakeStore{})
	recorder := serve(app, httptest.NewRequest(http.MethodGet, "http://nexo.local/api/me", nil))
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("código %d, se esperaba 401", recorder.Code)
	}
	if !strings.Contains(recorder.Body.String(), "Inicia sesión") {
		t.Fatalf("respuesta inesperada: %s", recorder.Body.String())
	}
}

func TestAPIMeReturnsIdentityAndToday(t *testing.T) {
	store := &fakeStore{}
	app := testApp(store)
	request := httptest.NewRequest(http.MethodGet, "http://nexo.local/api/me", nil)
	request.AddCookie(sessionCookie(t, "acme", "acme.ana", []string{"acme-area-ventas"}))
	request.Header.Set("X-Nexo-Tenant", "acme")
	recorder := serve(app, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("código %d: %s", recorder.Code, recorder.Body.String())
	}
	body := recorder.Body.String()
	for _, expected := range []string{`"username":"acme.ana"`, `"tenant":"acme"`, `"canReport":false`, `"status":"sin-registro"`, `"timeZone":"UTC"`} {
		if !strings.Contains(body, expected) {
			t.Fatalf("falta %s en %s", expected, body)
		}
	}
}

func TestReportRequiresAdminOrHR(t *testing.T) {
	store := &fakeStore{}
	app := testApp(store)
	request := httptest.NewRequest(http.MethodGet, "http://nexo.local/api/report", nil)
	request.AddCookie(sessionCookie(t, "acme", "acme.ana", []string{"acme-area-ventas"}))
	request.Header.Set("X-Nexo-Tenant", "acme")
	recorder := serve(app, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("código %d, se esperaba 403", recorder.Code)
	}
}

func TestReportForAdminIncludesRows(t *testing.T) {
	checkIn := time.Date(2026, 12, 4, 13, 0, 0, 0, time.UTC)
	checkOut := time.Date(2026, 12, 4, 22, 0, 0, 0, time.UTC)
	store := &fakeStore{records: []*DayRecord{{
		ID: 1, Tenant: "acme", Username: "acme.ana", DisplayName: "Ana Torres",
		WorkDate: "2026-12-04", CheckIn: &checkIn, CheckOut: &checkOut,
	}}}
	app := testApp(store)
	request := httptest.NewRequest(http.MethodGet, "http://nexo.local/api/report?from=2026-12-01&to=2026-12-05", nil)
	request.AddCookie(sessionCookie(t, "acme", "acme.jefe", []string{"acme-administradores"}))
	request.Header.Set("X-Nexo-Tenant", "acme")
	recorder := serve(app, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("código %d: %s", recorder.Code, recorder.Body.String())
	}
	body := recorder.Body.String()
	for _, expected := range []string{`"displayName":"Ana Torres"`, `"days":1`, `"workedSeconds":32400`} {
		if !strings.Contains(body, expected) {
			t.Fatalf("falta %s en %s", expected, body)
		}
	}
}

func TestMutationNeedsAntiCSRFHeader(t *testing.T) {
	store := &fakeStore{}
	app := testApp(store)
	request := httptest.NewRequest(http.MethodPost, "http://nexo.local/api/check-in", nil)
	request.AddCookie(sessionCookie(t, "acme", "acme.ana", []string{"acme-area-ventas"}))
	request.Header.Set("X-Nexo-Tenant", "acme")
	recorder := serve(app, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("código %d, se esperaba 403", recorder.Code)
	}
	if store.lastAction != "" {
		t.Fatalf("se ejecutó la marcación sin la cabecera: %s", store.lastAction)
	}
}

func TestMutationRegistersCheckIn(t *testing.T) {
	store := &fakeStore{}
	app := testApp(store)
	request := httptest.NewRequest(http.MethodPost, "http://nexo.local/api/check-in", nil)
	request.AddCookie(sessionCookie(t, "acme", "acme.ana", []string{"acme-area-ventas"}))
	request.Header.Set("X-Nexo-Tenant", "acme")
	request.Header.Set("X-Nexo-Attendance", "1")
	request.Header.Set("Origin", "http://nexo.local")
	request.Header.Set("X-Real-IP", "10.0.0.7")
	recorder := serve(app, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("código %d: %s", recorder.Code, recorder.Body.String())
	}
	if store.lastAction != "check_in" {
		t.Fatalf("acción %q, se esperaba check_in", store.lastAction)
	}
	if store.lastIP != "10.0.0.7" {
		t.Fatalf("IP %q, se esperaba 10.0.0.7", store.lastIP)
	}
	if !strings.Contains(recorder.Body.String(), `"status":"trabajando"`) {
		t.Fatalf("respuesta inesperada: %s", recorder.Body.String())
	}
}

func TestMutationConflictMessage(t *testing.T) {
	store := &fakeStore{mutationErr: ErrAlreadyCheckedIn}
	app := testApp(store)
	request := httptest.NewRequest(http.MethodPost, "http://nexo.local/api/check-in", nil)
	request.AddCookie(sessionCookie(t, "acme", "acme.ana", []string{"acme-area-ventas"}))
	request.Header.Set("X-Nexo-Tenant", "acme")
	request.Header.Set("X-Nexo-Attendance", "1")
	recorder := serve(app, request)
	if recorder.Code != http.StatusConflict {
		t.Fatalf("código %d, se esperaba 409", recorder.Code)
	}
	if !strings.Contains(recorder.Body.String(), "ya registraste") {
		t.Fatalf("respuesta inesperada: %s", recorder.Body.String())
	}
}

func TestReportCSV(t *testing.T) {
	checkIn := time.Date(2026, 12, 4, 13, 0, 0, 0, time.UTC)
	checkOut := time.Date(2026, 12, 4, 22, 0, 0, 0, time.UTC)
	store := &fakeStore{records: []*DayRecord{{
		ID: 1, Tenant: "acme", Username: "acme.ana", DisplayName: "Ana Torres",
		WorkDate: "2026-12-04", CheckIn: &checkIn, CheckOut: &checkOut,
	}}}
	app := testApp(store)
	request := httptest.NewRequest(http.MethodGet, "http://nexo.local/api/report.csv?from=2026-12-01&to=2026-12-05", nil)
	request.AddCookie(sessionCookie(t, "acme", "acme.jefe", []string{"acme-administradores"}))
	request.Header.Set("X-Nexo-Tenant", "acme")
	recorder := serve(app, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("código %d: %s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("Content-Type %q", recorder.Header().Get("Content-Type"))
	}
	body := recorder.Body.String()
	for _, expected := range []string{"Empresa,Usuario,Nombre", "Ana Torres", "9.00"} {
		if !strings.Contains(body, expected) {
			t.Fatalf("falta %q en %s", expected, body)
		}
	}
}

func TestRecordJSONComputesWorkedAndBreakTime(t *testing.T) {
	app := testApp(&fakeStore{})
	checkIn := time.Date(2026, 12, 5, 13, 0, 0, 0, time.UTC)
	checkOut := time.Date(2026, 12, 5, 22, 0, 0, 0, time.UTC)
	breakStart := time.Date(2026, 12, 5, 17, 0, 0, 0, time.UTC)
	breakEnd := time.Date(2026, 12, 5, 18, 0, 0, 0, time.UTC)
	record := &DayRecord{
		WorkDate: "2026-12-05", CheckIn: &checkIn, CheckOut: &checkOut,
		Breaks: []BreakRecord{{ID: 1, StartedAt: breakStart, EndedAt: &breakEnd}},
	}
	result := app.recordJSON(record, checkOut)
	if result["status"] != "finalizado" {
		t.Fatalf("estado %v", result["status"])
	}
	if result["breakSeconds"].(int64) != 3600 {
		t.Fatalf("descanso %v", result["breakSeconds"])
	}
	if result["workedSeconds"].(int64) != 8*3600 {
		t.Fatalf("trabajado %v", result["workedSeconds"])
	}
}

func TestRecordJSONOpenBreak(t *testing.T) {
	app := testApp(&fakeStore{})
	checkIn := time.Date(2026, 12, 5, 13, 0, 0, 0, time.UTC)
	breakStart := time.Date(2026, 12, 5, 15, 0, 0, 0, time.UTC)
	now := time.Date(2026, 12, 5, 15, 30, 0, 0, time.UTC)
	record := &DayRecord{
		WorkDate: "2026-12-05", CheckIn: &checkIn,
		Breaks: []BreakRecord{{ID: 1, StartedAt: breakStart}},
	}
	result := app.recordJSON(record, now)
	if result["status"] != "descanso" || result["openBreak"] != true {
		t.Fatalf("resultado inesperado: %#v", result)
	}
	if result["workedSeconds"].(int64) != 7200 {
		t.Fatalf("trabajado %v, se esperaba 7200", result["workedSeconds"])
	}
}

func TestRangeFromRequest(t *testing.T) {
	app := testApp(&fakeStore{})
	request := httptest.NewRequest(http.MethodGet, "http://nexo.local/api/report?from=2026-12-01&to=2026-12-05", nil)
	from, to, err := app.rangeFromRequest(request, 0)
	if err != nil || from != "2026-12-01" || to != "2026-12-05" {
		t.Fatalf("rango %q..%q, error %v", from, to, err)
	}
	request = httptest.NewRequest(http.MethodGet, "http://nexo.local/api/report", nil)
	from, to, err = app.rangeFromRequest(request, 14)
	if err != nil || from != "2026-11-22" || to != "2026-12-05" {
		t.Fatalf("rango por defecto %q..%q, error %v", from, to, err)
	}
	request = httptest.NewRequest(http.MethodGet, "http://nexo.local/api/report?from=2026-12-06&to=2026-12-05", nil)
	if _, _, err := app.rangeFromRequest(request, 0); err == nil {
		t.Fatal("se aceptó un rango invertido")
	}
}

func TestValidMutationRejectsCrossSite(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, "http://nexo.local/api/check-in", nil)
	request.Header.Set("X-Nexo-Attendance", "1")
	request.Header.Set("Origin", "https://otro.example")
	if validMutation(request) {
		t.Fatal("se aceptó un origen distinto")
	}
	request.Header.Set("Origin", "http://nexo.local")
	if !validMutation(request) {
		t.Fatal("se rechazó el mismo origen")
	}
}
