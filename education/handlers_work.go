package main

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var unsafeFileChars = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// ---- tareas ----

type assignmentView struct {
	*Assignment
	Submitted  int         `json:"submitted,omitempty"`
	Graded     int         `json:"graded,omitempty"`
	Total      int         `json:"total,omitempty"`
	Submission *Submission `json:"submission,omitempty"`
	Overdue    bool        `json:"overdue,omitempty"`
}

func (a *App) apiAssignments(w http.ResponseWriter, r *http.Request, c *callContext) {
	result := []assignmentView{}
	err := a.store.view(func(d *database) error {
		section := d.section(c.tenant.Name, r.PathValue("id"))
		if section == nil {
			return ErrNotFound
		}
		manage := d.canManageSection(c.identity, section)
		if !manage && section.student(c.identity.Username) == nil {
			return ErrNotFound
		}
		for _, assignment := range d.assignmentsOf(section.ID) {
			view := assignmentView{Assignment: assignment}
			if manage {
				view.Total = len(section.Students)
				for _, s := range section.Students {
					if sub := d.submission(assignment.ID, s.Username); sub != nil {
						if !sub.SubmittedAt.IsZero() {
							view.Submitted++
						}
						if sub.Score != nil {
							view.Graded++
						}
					}
				}
			} else {
				view.Submission = d.submission(assignment.ID, c.identity.Username)
				view.Overdue = !assignment.DueAt.IsZero() && a.now().After(assignment.DueAt) &&
					(view.Submission == nil || view.Submission.SubmittedAt.IsZero())
			}
			result = append(result, view)
		}
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"assignments": result})
}

func (a *App) apiCreateAssignment(w http.ResponseWriter, r *http.Request, c *callContext) {
	var body struct {
		Title, Description, DueAt string
		MaxScore, Weight          float64
	}
	if !readJSON(w, r, &body) {
		return
	}
	title, err := requiredText(body.Title, "El título de la tarea", 150)
	if err != nil {
		fail(w, err)
		return
	}
	due, err := parseDue(body.DueAt, a.config.Location)
	if err != nil {
		fail(w, err)
		return
	}
	if body.MaxScore == 0 {
		body.MaxScore = gradeScale
	}
	if body.Weight == 0 {
		body.Weight = 1
	}
	if body.MaxScore <= 0 || body.MaxScore > 1000 || body.Weight <= 0 || body.Weight > 100 {
		fail(w, inputError("El puntaje máximo y el peso deben ser positivos."))
		return
	}
	id, err := newID()
	if err != nil {
		fail(w, err)
		return
	}
	err = a.store.update(func(d *database) error {
		section := d.section(c.tenant.Name, r.PathValue("id"))
		if section == nil || !d.canManageSection(c.identity, section) {
			return ErrNotFound
		}
		d.Assignments = append(d.Assignments, &Assignment{ID: id, Tenant: c.tenant.Name, SectionID: section.ID,
			Title: title, Description: cleanText(body.Description, 4000), DueAt: due, MaxScore: body.MaxScore,
			Weight: body.Weight, CreatedBy: c.identity.Username, CreatedAt: a.now().UTC()})
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (a *App) apiDeleteAssignment(w http.ResponseWriter, r *http.Request, c *callContext) {
	err := a.store.update(func(d *database) error {
		assignment := d.assignment(c.tenant.Name, r.PathValue("id"))
		if assignment == nil {
			return ErrNotFound
		}
		section := d.section(c.tenant.Name, assignment.SectionID)
		if section == nil || !d.canManageSection(c.identity, section) {
			return ErrNotFound
		}
		d.Assignments = slices.DeleteFunc(d.Assignments, func(x *Assignment) bool { return x.ID == assignment.ID })
		d.Submissions = slices.DeleteFunc(d.Submissions, func(s *Submission) bool { return s.AssignmentID == assignment.ID })
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type submissionRow struct {
	Student    Student     `json:"student"`
	Submission *Submission `json:"submission,omitempty"`
}

func (a *App) apiSubmissions(w http.ResponseWriter, r *http.Request, c *callContext) {
	rows := []submissionRow{}
	var assignment *Assignment
	err := a.store.view(func(d *database) error {
		assignment = d.assignment(c.tenant.Name, r.PathValue("id"))
		if assignment == nil {
			return ErrNotFound
		}
		section := d.section(c.tenant.Name, assignment.SectionID)
		if section == nil || !d.canManageSection(c.identity, section) {
			return ErrNotFound
		}
		for _, s := range section.Students {
			rows = append(rows, submissionRow{Student: s, Submission: d.submission(assignment.ID, s.Username)})
		}
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"assignment": assignment, "rows": rows})
}

// apiSubmit registra o reemplaza la entrega del alumno mientras no esté
// calificada. Entregar después del plazo se permite y queda marcado.
func (a *App) apiSubmit(w http.ResponseWriter, r *http.Request, c *callContext) {
	var body struct{ Text, Link string }
	if !readJSON(w, r, &body) {
		return
	}
	text, link := cleanText(body.Text, 8000), strings.TrimSpace(body.Link)
	if text == "" && link == "" {
		fail(w, inputError("Escribe tu respuesta o agrega un enlace."))
		return
	}
	if err := validLink(link); err != nil {
		fail(w, err)
		return
	}
	var saved Submission
	err := a.store.update(func(d *database) error {
		assignment := d.assignment(c.tenant.Name, r.PathValue("id"))
		if assignment == nil {
			return ErrNotFound
		}
		section := d.section(c.tenant.Name, assignment.SectionID)
		if section == nil || section.student(c.identity.Username) == nil {
			return ErrNotFound
		}
		now := a.now().UTC()
		submission := d.submission(assignment.ID, c.identity.Username)
		if submission == nil {
			submission = &Submission{AssignmentID: assignment.ID, Username: c.identity.Username}
			d.Submissions = append(d.Submissions, submission)
		} else if submission.Score != nil {
			return conflict("La tarea ya fue calificada y no admite cambios.")
		}
		submission.Text, submission.Link, submission.SubmittedAt = text, link, now
		submission.Late = !assignment.DueAt.IsZero() && now.After(assignment.DueAt)
		saved = *submission
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (a *App) apiGrade(w http.ResponseWriter, r *http.Request, c *callContext) {
	var body struct {
		Score    float64
		Feedback string
	}
	if !readJSON(w, r, &body) {
		return
	}
	err := a.store.update(func(d *database) error {
		assignment := d.assignment(c.tenant.Name, r.PathValue("id"))
		if assignment == nil {
			return ErrNotFound
		}
		section := d.section(c.tenant.Name, assignment.SectionID)
		if section == nil || !d.canManageSection(c.identity, section) {
			return ErrNotFound
		}
		username := qualify(c.tenant.Name, r.PathValue("username"))
		if section.student(username) == nil {
			return ErrNotFound
		}
		if body.Score < 0 || body.Score > assignment.MaxScore {
			return inputError(fmt.Sprintf("La nota debe estar entre 0 y %g.", assignment.MaxScore))
		}
		submission := d.submission(assignment.ID, username)
		if submission == nil {
			// Sin entrega: se puede calificar (por ejemplo, con 0).
			submission = &Submission{AssignmentID: assignment.ID, Username: username}
			d.Submissions = append(d.Submissions, submission)
		}
		score, now := round2(body.Score), a.now().UTC()
		submission.Score, submission.Feedback = &score, cleanText(body.Feedback, 2000)
		submission.GradedBy, submission.GradedAt = c.identity.Username, &now
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- notas y libreta ----

func (a *App) apiGrades(w http.ResponseWriter, r *http.Request, c *callContext) {
	var libreta Libreta
	err := a.store.view(func(d *database) error {
		section := d.section(c.tenant.Name, r.PathValue("id"))
		if section == nil || !d.canManageSection(c.identity, section) {
			return ErrNotFound
		}
		libreta = d.libreta(section)
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, libreta)
}

func writeCSV(w http.ResponseWriter, filename string, records [][]string) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+unsafeFileChars.ReplaceAllString(filename, "-")+`"`)
	// BOM para que Excel abra los acentos bien.
	_, _ = w.Write([]byte("\xef\xbb\xbf"))
	writer := csv.NewWriter(w)
	_ = writer.WriteAll(records)
}

func formatScore(value *float64) string {
	if value == nil {
		return ""
	}
	return strconv.FormatFloat(*value, 'f', -1, 64)
}

func libretaRecords(l Libreta) [][]string {
	header := []string{"usuario", "nombre"}
	for _, assignment := range l.Assignments {
		header = append(header, csvCell(fmt.Sprintf("%s (/%g)", assignment.Title, assignment.MaxScore)))
	}
	header = append(header, "promedio (0-20)")
	records := [][]string{header}
	for _, row := range l.Rows {
		record := []string{csvCell(row.Username), csvCell(row.DisplayName)}
		for _, score := range row.Scores {
			record = append(record, formatScore(score))
		}
		records = append(records, append(record, formatScore(row.Average)))
	}
	return records
}

func (a *App) apiLibretaCSV(w http.ResponseWriter, r *http.Request, c *callContext) {
	var libreta Libreta
	var name string
	err := a.store.view(func(d *database) error {
		section := d.section(c.tenant.Name, r.PathValue("id"))
		if section == nil || !d.canManageSection(c.identity, section) {
			return ErrNotFound
		}
		libreta = d.libreta(section)
		name = d.course(c.tenant.Name, section.CourseID).Name + "-" + section.Name
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	writeCSV(w, "libreta-"+name+".csv", libretaRecords(libreta))
}

type myGrade struct {
	SectionID string        `json:"sectionId"`
	Course    string        `json:"course"`
	Section   string        `json:"section"`
	Items     []myGradeItem `json:"items"`
	Average   *float64      `json:"average,omitempty"`
}

type myGradeItem struct {
	Title    string   `json:"title"`
	MaxScore float64  `json:"maxScore"`
	Score    *float64 `json:"score,omitempty"`
	Feedback string   `json:"feedback,omitempty"`
}

// gradesOf arma la libreta personal de un alumno: es la misma que ve un
// apoderado para su hijo.
func (d *database) gradesOf(tenant, username string) []myGrade {
	result := []myGrade{}
	for _, section := range d.sectionsOfStudent(tenant, username) {
		item := myGrade{SectionID: section.ID, Course: d.course(tenant, section.CourseID).Name, Section: section.Name}
		for _, row := range d.libreta(section).Rows {
			if row.Username == username {
				item.Average = row.Average
			}
		}
		for _, assignment := range d.assignmentsOf(section.ID) {
			entry := myGradeItem{Title: assignment.Title, MaxScore: assignment.MaxScore}
			if sub := d.submission(assignment.ID, username); sub != nil {
				entry.Score, entry.Feedback = sub.Score, sub.Feedback
			}
			item.Items = append(item.Items, entry)
		}
		result = append(result, item)
	}
	return result
}

func (a *App) apiMyGrades(w http.ResponseWriter, r *http.Request, c *callContext) {
	var grades []myGrade
	_ = a.store.view(func(d *database) error {
		grades = d.gradesOf(c.tenant.Name, c.identity.Username)
		return nil
	})
	writeJSON(w, http.StatusOK, map[string]any{"grades": grades, "scale": gradeScale})
}

func (a *App) apiMyLibretaCSV(w http.ResponseWriter, r *http.Request, c *callContext) {
	var grades []myGrade
	_ = a.store.view(func(d *database) error {
		grades = d.gradesOf(c.tenant.Name, c.identity.Username)
		return nil
	})
	records := [][]string{{"curso", "sección", "evaluación", "nota", "máximo", "comentario"}}
	for _, grade := range grades {
		for _, item := range grade.Items {
			records = append(records, []string{csvCell(grade.Course), csvCell(grade.Section), csvCell(item.Title),
				formatScore(item.Score), strconv.FormatFloat(item.MaxScore, 'f', -1, 64), csvCell(item.Feedback)})
		}
		records = append(records, []string{csvCell(grade.Course), csvCell(grade.Section), "PROMEDIO (0-20)",
			formatScore(grade.Average), "", ""})
	}
	writeCSV(w, "mi-libreta.csv", records)
}

// ---- asistencia por clase ----

func (a *App) apiClasses(w http.ResponseWriter, r *http.Request, c *callContext) {
	classes := []*ClassSession{}
	err := a.store.view(func(d *database) error {
		section := d.section(c.tenant.Name, r.PathValue("id"))
		if section == nil || !d.canManageSection(c.identity, section) {
			return ErrNotFound
		}
		classes = append(classes, d.classesOf(section.ID)...)
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"classes": classes, "statuses": attendanceStatuses})
}

func (a *App) apiCreateClass(w http.ResponseWriter, r *http.Request, c *callContext) {
	var body struct{ Date, Topic string }
	if !readJSON(w, r, &body) {
		return
	}
	date := strings.TrimSpace(body.Date)
	if date == "" {
		date = a.now().In(a.config.Location).Format("2006-01-02")
	}
	if _, err := time.Parse("2006-01-02", date); err != nil {
		fail(w, inputError("La fecha de la clase no es válida."))
		return
	}
	id, err := newID()
	if err != nil {
		fail(w, err)
		return
	}
	err = a.store.update(func(d *database) error {
		section := d.section(c.tenant.Name, r.PathValue("id"))
		if section == nil || !d.canManageSection(c.identity, section) {
			return ErrNotFound
		}
		d.Classes = append(d.Classes, &ClassSession{ID: id, Tenant: c.tenant.Name, SectionID: section.ID,
			Date: date, Topic: cleanText(body.Topic, 150), Marks: map[string]string{}})
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (a *App) apiMarks(w http.ResponseWriter, r *http.Request, c *callContext) {
	var body struct{ Marks map[string]string }
	if !readJSON(w, r, &body) {
		return
	}
	err := a.store.update(func(d *database) error {
		class := d.class(c.tenant.Name, r.PathValue("id"))
		if class == nil {
			return ErrNotFound
		}
		section := d.section(c.tenant.Name, class.SectionID)
		if section == nil || !d.canManageSection(c.identity, section) {
			return ErrNotFound
		}
		marks := map[string]string{}
		for username, status := range body.Marks {
			marks[qualify(c.tenant.Name, username)] = status
		}
		for username, status := range marks {
			if section.student(username) == nil {
				return inputError("«" + username + "» no está matriculado en la sección.")
			}
			if !slices.Contains(attendanceStatuses, status) {
				return inputError("Estado de asistencia no válido: " + status)
			}
		}
		for username, status := range marks {
			class.Marks[username] = status
		}
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) apiAttendance(w http.ResponseWriter, r *http.Request, c *callContext) {
	var rows []AttendanceRow
	err := a.store.view(func(d *database) error {
		section := d.section(c.tenant.Name, r.PathValue("id"))
		if section == nil || !d.canManageSection(c.identity, section) {
			return ErrNotFound
		}
		rows = d.attendanceSummary(section)
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rows": rows})
}

func (a *App) apiAttendanceCSV(w http.ResponseWriter, r *http.Request, c *callContext) {
	var records [][]string
	var name string
	err := a.store.view(func(d *database) error {
		section := d.section(c.tenant.Name, r.PathValue("id"))
		if section == nil || !d.canManageSection(c.identity, section) {
			return ErrNotFound
		}
		name = d.course(c.tenant.Name, section.CourseID).Name + "-" + section.Name
		classes := d.classesOf(section.ID)
		header := []string{"usuario", "nombre"}
		for _, class := range classes {
			header = append(header, class.Date+" "+csvCell(class.Topic))
		}
		records = [][]string{append(header, "presentes", "tardanzas", "ausencias", "justificadas", "asistencia %")}
		for _, student := range section.Students {
			record := []string{csvCell(student.Username), csvCell(student.DisplayName)}
			counts := map[string]int{}
			for _, class := range classes {
				status := class.Marks[student.Username]
				record = append(record, status)
				if status != "" {
					counts[status]++
				}
			}
			percent := ""
			if considered := counts["presente"] + counts["tarde"] + counts["ausente"]; considered > 0 {
				percent = strconv.FormatFloat(round2(float64(counts["presente"]+counts["tarde"])/float64(considered)*100), 'f', -1, 64)
			}
			records = append(records, append(record, strconv.Itoa(counts["presente"]), strconv.Itoa(counts["tarde"]),
				strconv.Itoa(counts["ausente"]), strconv.Itoa(counts["justificado"]), percent))
		}
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	writeCSV(w, "asistencia-"+name+".csv", records)
}

type myAttendance struct {
	SectionID string         `json:"sectionId"`
	Course    string         `json:"course"`
	Section   string         `json:"section"`
	Classes   []myClass      `json:"classes"`
	Counts    map[string]int `json:"counts"`
	Percent   *float64       `json:"percent,omitempty"`
}

type myClass struct {
	Date   string `json:"date"`
	Topic  string `json:"topic,omitempty"`
	Status string `json:"status,omitempty"`
}

func (d *database) attendanceOf(tenant, username string) []myAttendance {
	result := []myAttendance{}
	for _, section := range d.sectionsOfStudent(tenant, username) {
		item := myAttendance{SectionID: section.ID, Course: d.course(tenant, section.CourseID).Name,
			Section: section.Name, Counts: map[string]int{}}
		for _, class := range d.classesOf(section.ID) {
			status := class.Marks[username]
			item.Classes = append(item.Classes, myClass{Date: class.Date, Topic: class.Topic, Status: status})
			if status != "" {
				item.Counts[status]++
			}
		}
		for _, row := range d.attendanceSummary(section) {
			if row.Username == username {
				item.Percent = row.Percent
			}
		}
		result = append(result, item)
	}
	return result
}

func (a *App) apiMyAttendance(w http.ResponseWriter, r *http.Request, c *callContext) {
	var items []myAttendance
	_ = a.store.view(func(d *database) error {
		items = d.attendanceOf(c.tenant.Name, c.identity.Username)
		return nil
	})
	writeJSON(w, http.StatusOK, map[string]any{"attendance": items})
}
