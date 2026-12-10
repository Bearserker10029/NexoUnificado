package main

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Estados de asistencia por clase.
var attendanceStatuses = []string{"presente", "tarde", "ausente", "justificado"}

// escalaNotas: las notas se llevan a la escala vigesimal (0–20) usada en Perú.
const gradeScale = 20.0

type inputError string

// qualify lleva un usuario a la forma que usan las cuentas de la institución,
// <institución>.<nombre> (por ejemplo, "ana" pasa a "edu.ana"), igual que la
// pasarela de voz al crear usuarios. Así el CSV y los formularios aceptan el
// nombre corto o el completo.
func qualify(tenant, raw string) string {
	name := strings.ToLower(strings.TrimSpace(raw))
	for _, separator := range []string{".", "_", "-"} {
		name = strings.TrimPrefix(name, tenant+separator)
	}
	if name == "" {
		return ""
	}
	return tenant + "." + name
}

func (e inputError) Error() string { return string(e) }

func cleanText(value string, limit int) string {
	value = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.TrimSpace(value))
	if utf8.RuneCountInString(value) > limit {
		runes := []rune(value)
		value = string(runes[:limit])
	}
	return value
}

func requiredText(value, label string, limit int) (string, error) {
	value = cleanText(value, limit)
	if value == "" {
		return "", inputError(label + " es obligatorio.")
	}
	return value, nil
}

func validLink(link string) error {
	if link == "" {
		return nil
	}
	parsed, err := url.Parse(link)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" || len(link) > 500 {
		return inputError("El enlace debe empezar con http:// o https://.")
	}
	return nil
}

// parseDue acepta RFC 3339 o el formato de <input type="datetime-local">, que
// se interpreta en la zona horaria de la institución.
func parseDue(value string, loc *time.Location) (time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, nil
	}
	if parsed, err := time.Parse(time.RFC3339, value); err == nil {
		return parsed.UTC(), nil
	}
	for _, layout := range []string{"2006-01-02T15:04", "2006-01-02 15:04", "2006-01-02"} {
		if parsed, err := time.ParseInLocation(layout, value, loc); err == nil {
			if layout == "2006-01-02" {
				parsed = parsed.Add(23*time.Hour + 59*time.Minute)
			}
			return parsed.UTC(), nil
		}
	}
	return time.Time{}, inputError("La fecha límite no es válida.")
}

// ---- carga de alumnos por CSV ----

type csvRow struct {
	Line      int
	Username  string
	Name      string
	Minor     *bool
	Guardians []string
}

type csvIssue struct {
	Line    int    `json:"line"`
	Message string `json:"message"`
}

const (
	maxCSVBytes = 2 << 20
	maxCSVRows  = 2000
)

func normalizeHeader(value string) string {
	value = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(value, "\xef\xbb\xbf")))
	replacer := strings.NewReplacer("á", "a", "é", "e", "í", "i", "ó", "o", "ú", "u", "ñ", "n", " ", "", "_", "")
	return replacer.Replace(value)
}

func parseBool(value string) (*bool, bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "":
		return nil, true
	case "si", "sí", "s", "true", "1", "yes", "y":
		yes := true
		return &yes, true
	case "no", "n", "false", "0":
		no := false
		return &no, true
	}
	return nil, false
}

// parseStudentsCSV lee usuario, nombre y, opcionalmente, menor y apoderado.
// Acepta coma o punto y coma (Excel en español) y un BOM inicial.
func parseStudentsCSV(raw, tenant string) ([]csvRow, []csvIssue, error) {
	raw = strings.TrimPrefix(raw, "\xef\xbb\xbf")
	firstLine, _, _ := strings.Cut(raw, "\n")
	reader := csv.NewReader(strings.NewReader(raw))
	reader.FieldsPerRecord = -1
	reader.TrimLeadingSpace = true
	if strings.Count(firstLine, ";") > strings.Count(firstLine, ",") {
		reader.Comma = ';'
	}
	header, err := reader.Read()
	if err != nil {
		return nil, nil, inputError("El CSV está vacío o no tiene encabezado.")
	}
	columns := map[string]int{}
	for index, name := range header {
		switch normalizeHeader(name) {
		case "usuario", "username", "user", "codigo", "id":
			columns["usuario"] = index
		case "nombre", "nombres", "name", "alumno", "apellidosynombres", "nombrecompleto":
			columns["nombre"] = index
		case "menor", "menordeedad":
			columns["menor"] = index
		case "apoderado", "apoderados", "guardian":
			columns["apoderado"] = index
		}
	}
	_, hasUser := columns["usuario"]
	_, hasName := columns["nombre"]
	if !hasUser || !hasName {
		return nil, nil, inputError("El CSV necesita las columnas «usuario» y «nombre».")
	}
	cell := func(record []string, key string) string {
		index, ok := columns[key]
		if !ok || index >= len(record) {
			return ""
		}
		return strings.TrimSpace(record[index])
	}
	var rows []csvRow
	var issues []csvIssue
	seen := map[string]bool{}
	line := 1
	for {
		record, err := reader.Read()
		line++
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			issues = append(issues, csvIssue{Line: line, Message: "Fila ilegible."})
			continue
		}
		if len(rows)+len(issues) >= maxCSVRows {
			return nil, nil, inputError(fmt.Sprintf("El CSV supera las %d filas permitidas.", maxCSVRows))
		}
		if len(record) == 1 && strings.TrimSpace(record[0]) == "" {
			continue
		}
		username := qualify(tenant, cell(record, "usuario"))
		name := cleanText(cell(record, "nombre"), 255)
		switch {
		case !usernamePattern.MatchString(username):
			issues = append(issues, csvIssue{Line: line, Message: "Usuario inválido: use minúsculas, números, punto, guion o guion bajo (máximo 60 caracteres)."})
			continue
		case name == "":
			issues = append(issues, csvIssue{Line: line, Message: "Falta el nombre."})
			continue
		case seen[username]:
			issues = append(issues, csvIssue{Line: line, Message: "Usuario repetido en el archivo."})
			continue
		}
		minor, ok := parseBool(cell(record, "menor"))
		if !ok {
			issues = append(issues, csvIssue{Line: line, Message: "La columna «menor» solo admite sí o no."})
			continue
		}
		var guardians []string
		for _, guardian := range strings.FieldsFunc(cell(record, "apoderado"), func(r rune) bool { return r == '|' || r == ' ' }) {
			guardian = qualify(tenant, guardian)
			if !usernamePattern.MatchString(guardian) || guardian == username {
				issues = append(issues, csvIssue{Line: line, Message: "Apoderado inválido: " + guardian})
				guardians = nil
				break
			}
			guardians = append(guardians, guardian)
		}
		if len(issues) > 0 && issues[len(issues)-1].Line == line {
			continue
		}
		seen[username] = true
		rows = append(rows, csvRow{Line: line, Username: username, Name: name, Minor: minor, Guardians: guardians})
	}
	return rows, issues, nil
}

// enroll agrega o actualiza alumnos en la sección. En un colegio se asume
// menor de edad salvo que el CSV diga lo contrario.
func (d *database) enroll(tenant *TenantInfo, section *Section, rows []csvRow) (added, updated int) {
	for _, row := range rows {
		minor := tenant.isSchool()
		if row.Minor != nil {
			minor = *row.Minor
		}
		if existing := section.student(row.Username); existing != nil {
			existing.DisplayName, existing.Minor = row.Name, minor
			updated++
		} else {
			section.Students = append(section.Students, Student{Username: row.Username, DisplayName: row.Name, Minor: minor})
			added++
		}
		for _, guardian := range row.Guardians {
			d.link(tenant.Name, guardian, row.Username)
		}
	}
	slices.SortFunc(section.Students, func(a, b Student) int { return strings.Compare(a.DisplayName, b.DisplayName) })
	return added, updated
}

func (d *database) link(tenant, guardian, student string) {
	for _, g := range d.Guardians {
		if g.Tenant == tenant && g.Guardian == guardian && g.Student == student {
			return
		}
	}
	d.Guardians = append(d.Guardians, &Guardianship{Tenant: tenant, Guardian: guardian, Student: student})
}

// ---- menores, consentimiento y contactos ----

func (d *database) isMinor(tenant, username string) bool {
	for _, s := range d.sectionsOfStudent(tenant, username) {
		if student := s.student(username); student != nil && student.Minor {
			return true
		}
	}
	return false
}

func (d *database) hasConsent(tenant, username string) bool {
	for _, g := range d.Guardians {
		if g.Tenant == tenant && g.Student == username && g.ConsentAt != nil {
			return true
		}
	}
	return false
}

// needsConsent: en un colegio, un menor sin consentimiento de un apoderado no
// usa el aula, ni puede ser contactado ni contactar a nadie.
func (d *database) needsConsent(info *TenantInfo, username string) bool {
	return info.isSchool() && d.isMinor(info.Name, username) && !d.hasConsent(info.Name, username)
}

func (d *database) guardiansOf(tenant, student string) []string {
	var result []string
	for _, g := range d.Guardians {
		if g.Tenant == tenant && g.Student == student {
			result = append(result, g.Guardian)
		}
	}
	slices.Sort(result)
	return result
}

func (d *database) childrenOf(tenant, guardian string) []string {
	var result []string
	for _, g := range d.Guardians {
		if g.Tenant == tenant && g.Guardian == guardian {
			result = append(result, g.Student)
		}
	}
	slices.Sort(result)
	return result
}

func (d *database) teachersOfStudent(tenant, student string) []string {
	var result []string
	for _, s := range d.sectionsOfStudent(tenant, student) {
		result = append(result, s.Teachers...)
	}
	slices.Sort(result)
	return slices.Compact(result)
}

func (d *database) peersOf(tenant, student string) []string {
	var result []string
	for _, s := range d.sectionsOfStudent(tenant, student) {
		for _, p := range s.Students {
			if p.Username != student {
				result = append(result, p.Username)
			}
		}
	}
	slices.Sort(result)
	return slices.Compact(result)
}

// allowedContacts lista con quién puede chatear o llamar un menor. Vacío para
// quien no es menor (no tiene restricción) o no tiene consentimiento.
func (d *database) allowedContacts(info *TenantInfo, minor string) []string {
	if !info.isSchool() || !d.isMinor(info.Name, minor) || d.needsConsent(info, minor) {
		return nil
	}
	contacts := append(d.teachersOfStudent(info.Name, minor), d.guardiansOf(info.Name, minor)...)
	if info.MinorsPeerChat {
		for _, peer := range d.peersOf(info.Name, minor) {
			// Un compañero menor sin consentimiento no puede ser contactado.
			if !d.needsConsent(info, peer) {
				contacts = append(contacts, peer)
			}
		}
	}
	slices.Sort(contacts)
	return slices.Compact(contacts)
}

// canContact decide si dos personas pueden chatear o llamarse. Fuera de un
// colegio no hay restricción. Si uno es menor, el otro debe estar en su lista
// de contactos permitidos; si ambos lo son, deben permitirse mutuamente.
func (d *database) canContact(info *TenantInfo, from, to string) (bool, string) {
	if from == to {
		return false, "no es un contacto distinto"
	}
	if !info.isSchool() {
		return true, ""
	}
	for _, pair := range [][2]string{{from, to}, {to, from}} {
		minor, other := pair[0], pair[1]
		if !d.isMinor(info.Name, minor) {
			continue
		}
		if d.needsConsent(info, minor) {
			return false, minor + " no tiene el consentimiento de su apoderado"
		}
		if !slices.Contains(d.allowedContacts(info, minor), other) {
			return false, minor + " es menor y " + other + " no está entre sus contactos permitidos"
		}
	}
	return true, ""
}

// ---- notas ----

func round2(value float64) float64 { return math.Round(value*100) / 100 }

type GradeRow struct {
	Username    string     `json:"username"`
	DisplayName string     `json:"displayName"`
	Scores      []*float64 `json:"scores"`
	Average     *float64   `json:"average,omitempty"`
}

type Libreta struct {
	Assignments []*Assignment `json:"assignments"`
	Rows        []GradeRow    `json:"rows"`
	Scale       float64       `json:"scale"`
}

// libreta calcula el promedio ponderado en escala vigesimal solo con las
// tareas que ya tienen nota; una tarea sin calificar no baja el promedio.
func (d *database) libreta(section *Section) Libreta {
	assignments := d.assignmentsOf(section.ID)
	result := Libreta{Assignments: assignments, Scale: gradeScale}
	for _, student := range section.Students {
		row := GradeRow{Username: student.Username, DisplayName: student.DisplayName}
		var weighted, weights float64
		for _, assignment := range assignments {
			submission := d.submission(assignment.ID, student.Username)
			if submission == nil || submission.Score == nil {
				row.Scores = append(row.Scores, nil)
				continue
			}
			score := *submission.Score
			row.Scores = append(row.Scores, &score)
			weighted += score / assignment.MaxScore * gradeScale * assignment.Weight
			weights += assignment.Weight
		}
		if weights > 0 {
			average := round2(weighted / weights)
			row.Average = &average
		}
		result.Rows = append(result.Rows, row)
	}
	return result
}

// ---- asistencia ----

type AttendanceRow struct {
	Username    string         `json:"username"`
	DisplayName string         `json:"displayName"`
	Counts      map[string]int `json:"counts"`
	Percent     *float64       `json:"percent,omitempty"`
}

// attendanceSummary: el porcentaje cuenta presente y tarde como asistencia y
// deja fuera las faltas justificadas.
func (d *database) attendanceSummary(section *Section) []AttendanceRow {
	classes := d.classesOf(section.ID)
	var rows []AttendanceRow
	for _, student := range section.Students {
		row := AttendanceRow{Username: student.Username, DisplayName: student.DisplayName, Counts: map[string]int{}}
		for _, class := range classes {
			if status, ok := class.Marks[student.Username]; ok {
				row.Counts[status]++
			}
		}
		considered := row.Counts["presente"] + row.Counts["tarde"] + row.Counts["ausente"]
		if considered > 0 {
			percent := round2(float64(row.Counts["presente"]+row.Counts["tarde"]) / float64(considered) * 100)
			row.Percent = &percent
		}
		rows = append(rows, row)
	}
	return rows
}

// csvCell evita que una hoja de cálculo interprete texto como fórmula.
func csvCell(value string) string {
	if value != "" && strings.ContainsRune("=+-@\t\r", rune(value[0])) {
		return "'" + value
	}
	return value
}
