package main

import (
	"encoding/csv"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

type reportRow struct {
	Username     string     `json:"username"`
	DisplayName  string     `json:"displayName"`
	Status       string     `json:"status"`
	CompletedAt  *time.Time `json:"completedAt"`
	Attempts     int        `json:"attempts"`
	Score        int        `json:"score"`
	LessonsDone  int        `json:"lessonsDone"`
	LessonsTotal int        `json:"lessonsTotal"`
}

// rows lista a quienes han entrado a Capacitación y tienen asignada esta.
func (a *App) rows(course Course) []reportRow {
	progress := a.store.Progress(course.ID)
	rows := []reportRow{}
	for name, person := range a.store.People(course.Tenant) {
		mine, started := progress[name]
		if !started && !course.assignedTo(person.Areas) {
			continue
		}
		status := "pendiente"
		if mine.CompletedAt != nil {
			status = "completada"
		} else if started {
			status = "en curso"
		}
		rows = append(rows, reportRow{name, person.DisplayName, status, mine.CompletedAt,
			mine.Attempts, mine.Score, course.lessonsDone(mine), len(course.steps())})
	}
	slices.SortFunc(rows, func(x, y reportRow) int { return strings.Compare(x.Username, y.Username) })
	return rows
}

func (a *App) report(w http.ResponseWriter, r *http.Request, identity *Identity) {
	course, ok := a.accessible(w, r, identity)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rows": a.rows(course), "hasExam": course.Exam != nil})
}

// csvText evita que una hoja de cálculo interprete un texto como fórmula.
func csvText(value string) string {
	if value != "" && strings.ContainsRune("=+-@\t\r", rune(value[0])) {
		return "'" + value
	}
	return value
}

// reportCSV descarga el avance de todas las capacitaciones de la empresa, o de
// una con ?course=<id>.
func (a *App) reportCSV(w http.ResponseWriter, r *http.Request, identity *Identity) {
	courses := a.store.Courses(identity.Tenant)
	if id := r.URL.Query().Get("course"); id != "" {
		course, err := a.store.Course(identity.Tenant, id)
		if err != nil {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		courses = []Course{course}
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="capacitacion-%s-%s.csv"`,
		identity.Tenant, a.now().Format("2006-01-02")))
	_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF}) // BOM: Excel abre UTF-8 correctamente.
	writer := csv.NewWriter(w)
	writer.UseCRLF = true
	_ = writer.Write([]string{"Capacitación", "Fecha límite", "Usuario", "Nombre", "Estado",
		"Lecciones", "Mejor nota", "Intentos", "Completada (UTC)"})
	for _, course := range courses {
		for _, row := range a.rows(course) {
			score, attempts, completed := "", "", ""
			if course.Exam != nil {
				score, attempts = strconv.Itoa(row.Score), strconv.Itoa(row.Attempts)
			}
			if row.CompletedAt != nil {
				completed = row.CompletedAt.UTC().Format("2006-01-02 15:04")
			}
			_ = writer.Write([]string{csvText(course.Title), course.DueDate, csvText(row.Username), csvText(row.DisplayName),
				row.Status, fmt.Sprintf("%d de %d", row.LessonsDone, row.LessonsTotal), score, attempts, completed})
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		log.Printf("capacitación: error al escribir CSV: %v", err)
	}
}
