package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	_ "time/tzdata" // zona horaria de las reuniones aunque la imagen no traiga tzdata
)

// Videoconferencias programadas: se crea un evento en el calendario de la propia
// persona (con su acceso a Nextcloud, por CalDAV) con el enlace de una sala de
// Jitsi de su empresa. Nextcloud reparte la invitacion a los invitados que son
// usuarios locales; a direcciones externas solo si el servidor de correo de
// Nextcloud esta configurado.

const (
	actionMeeting = "agendar"

	maxMeetingTitle  = 120
	maxMeetingGuests = 20
	minMeetingMins   = 15
	maxMeetingMins   = 480
	meetingLayout    = "2006-01-02T15:04"
)

// Meeting describe una videoconferencia. Start es hora local de la empresa
// (sin zona) en formato AAAA-MM-DDTHH:MM.
type Meeting struct {
	Title   string   `json:"titulo"`
	Start   string   `json:"inicio"`
	Minutes int      `json:"minutos"`
	Guests  []string `json:"invitados,omitempty"`
}

var meetingRoomPattern = regexp.MustCompile(`[^a-z0-9]+`)

// normalizeMeeting valida y deja la reunion en su forma canonica.
func normalizeMeeting(m Meeting, loc *time.Location, now time.Time) (Meeting, time.Time, bool) {
	title := strings.Join(strings.Fields(m.Title), " ")
	if title == "" || utf8.RuneCountInString(title) > maxMeetingTitle || strings.ContainsAny(title, "\x00\r\n") {
		return Meeting{}, time.Time{}, false
	}
	start, err := time.ParseInLocation(meetingLayout, strings.TrimSpace(m.Start), loc)
	if err != nil || !start.After(now.Add(-5*time.Minute)) || start.After(now.AddDate(2, 0, 0)) {
		return Meeting{}, time.Time{}, false
	}
	if m.Minutes < minMeetingMins || m.Minutes > maxMeetingMins {
		return Meeting{}, time.Time{}, false
	}
	if len(m.Guests) > maxMeetingGuests {
		return Meeting{}, time.Time{}, false
	}
	seen := map[string]bool{}
	var guests []string
	for _, raw := range m.Guests {
		address, err := mail.ParseAddress(strings.TrimSpace(raw))
		if err != nil || address.Name != "" && address.Address != strings.TrimSpace(raw) {
			return Meeting{}, time.Time{}, false
		}
		email := strings.ToLower(address.Address)
		if len(email) > 254 || strings.ContainsAny(email, "\r\n;,\"") || seen[email] {
			if seen[email] {
				continue
			}
			return Meeting{}, time.Time{}, false
		}
		seen[email] = true
		guests = append(guests, email)
	}
	return Meeting{Title: title, Start: start.Format(meetingLayout), Minutes: m.Minutes, Guests: guests}, start, true
}

func (m Meeting) canonical() string {
	return FileAction{Action: actionMeeting, Meeting: &m}.canonical()
}

// meetingRoom devuelve un nombre de sala dificil de adivinar.
func meetingRoom(title string) (string, error) {
	slug := strings.Trim(meetingRoomPattern.ReplaceAllString(strings.ToLower(asciiFold(title)), "-"), "-")
	if len(slug) > 30 {
		slug = strings.Trim(slug[:30], "-")
	}
	if slug == "" {
		slug = "reunion"
	}
	random := make([]byte, 6)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	return slug + "-" + hex.EncodeToString(random), nil
}

func asciiFold(value string) string {
	replacer := strings.NewReplacer("á", "a", "é", "e", "í", "i", "ó", "o", "ú", "u", "ü", "u", "ñ", "n",
		"Á", "a", "É", "e", "Í", "i", "Ó", "o", "Ú", "u", "Ü", "u", "Ñ", "n")
	return replacer.Replace(value)
}

// meetingURL es el enlace de la sala: el Jitsi de la empresa (o el de Nexo si no hay empresa).
func meetingURL(nexoURL, tenant, room string) string {
	path := "/jitsi/"
	if tenant != "" {
		path = "/" + url.PathEscape(tenant) + "/jitsi/"
	}
	return strings.TrimRight(nexoURL, "/") + path + room
}

func icsEscape(value string) string {
	return strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\r\n", `\n`, "\n", `\n`, "\r", "").Replace(value)
}

// icsFold parte las lineas a 75 octetos, como pide RFC 5545.
func icsFold(line string) string {
	if len(line) <= 75 {
		return line
	}
	var out strings.Builder
	limit := 75
	for len(line) > 0 {
		cut := limit
		if cut > len(line) {
			cut = len(line)
		}
		for cut < len(line) && !utf8.RuneStart(line[cut]) {
			cut--
		}
		out.WriteString(line[:cut])
		line = line[cut:]
		if len(line) > 0 {
			out.WriteString("\r\n ")
			limit = 74
		}
	}
	return out.String()
}

// buildMeetingICS arma el evento. organizer es el correo de quien lo crea (puede ir vacio).
func buildMeetingICS(uid string, m Meeting, start time.Time, tzName, link, organizer string, now time.Time) string {
	end := start.Add(time.Duration(m.Minutes) * time.Minute)
	local := "20060102T150405"
	description := "Videoconferencia: " + link
	lines := []string{
		"BEGIN:VCALENDAR",
		"VERSION:2.0",
		"PRODID:-//NexoUnificado//Videoconferencia//ES",
		"CALSCALE:GREGORIAN",
		"BEGIN:VEVENT",
		"UID:" + uid,
		"DTSTAMP:" + now.UTC().Format("20060102T150405Z"),
		"DTSTART;TZID=" + tzName + ":" + start.Format(local),
		"DTEND;TZID=" + tzName + ":" + end.Format(local),
		"SUMMARY:" + icsEscape(m.Title),
		"LOCATION:" + icsEscape(link),
		"URL:" + link,
		"DESCRIPTION:" + icsEscape(description),
		"STATUS:CONFIRMED",
		"TRANSP:OPAQUE",
	}
	if len(m.Guests) > 0 {
		if organizer != "" {
			lines = append(lines, "ORGANIZER:mailto:"+organizer)
		}
		for _, guest := range m.Guests {
			lines = append(lines, "ATTENDEE;CUTYPE=INDIVIDUAL;ROLE=REQ-PARTICIPANT;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:"+guest)
		}
	}
	lines = append(lines,
		"BEGIN:VALARM", "ACTION:DISPLAY", "DESCRIPTION:"+icsEscape(m.Title), "TRIGGER:-PT10M", "END:VALARM",
		"END:VEVENT", "END:VCALENDAR")
	for i, line := range lines {
		lines[i] = icsFold(line)
	}
	return strings.Join(lines, "\r\n") + "\r\n"
}

var (
	errMeetingNoCalendar = errors.New("no se encontró tu calendario en Nextcloud")
	errMeetingRejected   = errors.New("Nextcloud rechazó el evento")
)

// MeetingWriter crea el evento en el calendario de quien lo pide.
type MeetingWriter interface {
	CreateMeeting(ctx context.Context, uid, token, ics, eventID string) error
	// UserEmail devuelve el correo de la persona en Nextcloud (organizador de la invitacion) o "".
	UserEmail(ctx context.Context, token string) string
}

func (n *NextcloudClient) UserEmail(ctx context.Context, token string) string {
	response, err := n.get(ctx, "/ocs/v2.php/cloud/user?format=json", token)
	if err != nil {
		return ""
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return ""
	}
	var payload struct {
		OCS struct {
			Data struct {
				Email string `json:"email"`
			} `json:"data"`
		} `json:"ocs"`
	}
	if json.NewDecoder(io.LimitReader(response.Body, 1<<16)).Decode(&payload) != nil {
		return ""
	}
	return payload.OCS.Data.Email
}

// CreateMeeting sube el evento al calendario "personal" de uid con su propio acceso a Nextcloud.
func (n *NextcloudClient) CreateMeeting(ctx context.Context, uid, token, ics, eventID string) error {
	requestPath := "/remote.php/dav/calendars/" + url.PathEscape(uid) + "/personal/" + url.PathEscape(eventID) + ".ics"
	request, err := http.NewRequestWithContext(ctx, http.MethodPut, n.base+requestPath, strings.NewReader(ics))
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "text/calendar; charset=utf-8")
	request.Header.Set("If-None-Match", "*")
	if n.host != "" {
		request.Host = n.host
	}
	response, err := n.client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	switch {
	case response.StatusCode == http.StatusCreated || response.StatusCode == http.StatusNoContent:
		return nil
	case response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusConflict:
		return errMeetingNoCalendar
	case response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden:
		return errMeetingRejected
	}
	return fmt.Errorf("CalDAV respondió %d", response.StatusCode)
}

// meetingLocation devuelve la zona horaria de las reuniones (MEETING_TZ, por defecto America/Lima).
func meetingLocation(name string) (*time.Location, string) {
	if name == "" {
		name = "America/Lima"
	}
	if loc, err := time.LoadLocation(name); err == nil {
		return loc, name
	}
	return time.FixedZone("UTC-5", -5*3600), "America/Lima"
}

// scheduleMeeting valida, crea el evento y devuelve su enlace y fecha legible.
func (a *App) scheduleMeeting(ctx context.Context, tenant string, user *User, token string, m Meeting) (string, string, error) {
	loc, tzName := meetingLocation(a.config.MeetingTZ)
	clean, start, ok := normalizeMeeting(m, loc, time.Now().In(loc))
	if !ok {
		return "", "", errors.New("datos de la reunión no válidos")
	}
	room, err := meetingRoom(clean.Title)
	if err != nil {
		return "", "", err
	}
	link := meetingURL(a.config.NexoURL, tenant, room)
	eventID, err := randomToken(16)
	if err != nil {
		return "", "", err
	}
	organizer := ""
	if address, err := mail.ParseAddress(a.meetings.UserEmail(ctx, token)); err == nil {
		organizer = strings.ToLower(address.Address)
	}
	ics := buildMeetingICS(eventID, clean, start, tzName, link, organizer, time.Now())
	if err := a.meetings.CreateMeeting(ctx, nextcloudRecipient(tenant, user), token, ics, eventID); err != nil {
		return "", "", err
	}
	return link, start.Format("02/01/2006 15:04") + " (" + tzName + ")", nil
}

// respondMeeting crea la reunion y responde con el enlace y la fecha.
func (a *App) respondMeeting(w http.ResponseWriter, r *http.Request, tenant string, user *User, filesID string, m Meeting) {
	if a.meetings == nil || nextcloudRecipient(tenant, user) == "" {
		writeJSONError(w, http.StatusServiceUnavailable, "Programar videoconferencias no está habilitado.")
		return
	}
	entry, found := a.fileTokens.get(filesID)
	if !found {
		writeJSONError(w, http.StatusUnauthorized, "La sesión caducó. Vuelve a abrir el asistente.")
		return
	}
	link, when, err := a.scheduleMeeting(r.Context(), tenant, user, entry.Token, m)
	switch {
	case err == nil:
		message := "Programada «" + m.Title + "» para el " + when + ". Está en tu Calendario de Nextcloud."
		if len(m.Guests) > 0 {
			message += " Nextcloud enviará la invitación a " + strings.Join(m.Guests, ", ") + "."
		}
		writeJSON(w, http.StatusOK, map[string]string{"url": link, "when": when, "message": message + " Enlace: " + link})
	case errors.Is(err, errMeetingNoCalendar):
		writeJSONError(w, http.StatusNotFound, "No encuentro tu calendario en Nextcloud. Abre el Calendario una vez y vuelve a intentarlo.")
	case errors.Is(err, errMeetingRejected):
		writeJSONError(w, http.StatusForbidden, "Nextcloud no permitió crear el evento. Vuelve a abrir el asistente.")
	default:
		writeJSONError(w, http.StatusBadGateway, "No se pudo crear la videoconferencia en el calendario.")
	}
}

// meetingPage muestra el formulario para programar una videoconferencia.
func (a *App) meetingPage(w http.ResponseWriter, r *http.Request) {
	tenant := r.URL.Query().Get("tenant")
	companies, err := a.tenants()
	if err != nil {
		http.Error(w, "No se pudo leer la configuración de las empresas.", http.StatusServiceUnavailable)
		return
	}
	company, ok := companies[tenant]
	if tenant != "" && !ok {
		http.Error(w, "Not Found", http.StatusNotFound)
		return
	}
	user, _ := a.userForRequest(r, tenant)
	if user == nil {
		a.beginLogin(w, r, tenant)
		return
	}
	status := ""
	if a.meetings == nil || nextcloudRecipient(tenant, user) == "" {
		status = "Programar videoconferencias no está habilitado."
	}
	companyName := "Nexo Unificado"
	if ok && company.DisplayName != "" {
		companyName = company.DisplayName
	}
	_, tz := meetingLocation(a.config.MeetingTZ)
	a.render(w, "meeting.html", http.StatusOK, map[string]any{
		"Tenant": tenant, "Company": companyName, "Status": status, "Timezone": tz,
	})
}

// meetingAPI crea la videoconferencia que la persona llenó en el formulario.
func (a *App) meetingAPI(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	user, filesID, _, failure := a.apiAccess(r, tenant)
	if failure != nil {
		writeJSONError(w, failure.status, failure.message)
		return
	}
	body, ok := decodeJSONBody(w, r)
	if !ok {
		return
	}
	raw, err := json.Marshal(body)
	var meeting Meeting
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err != nil || body == nil || decoder.Decode(&meeting) != nil {
		writeJSONError(w, http.StatusBadRequest, "Los datos de la reunión no son válidos.")
		return
	}
	loc, _ := meetingLocation(a.config.MeetingTZ)
	clean, _, valid := normalizeMeeting(meeting, loc, time.Now().In(loc))
	if !valid {
		writeJSONError(w, http.StatusBadRequest, "Revisa el título, que el inicio sea futuro, la duración y los correos de los invitados.")
		return
	}
	a.respondMeeting(w, r, tenant, user, filesID, clean)
}
