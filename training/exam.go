package main

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"
	"time"
	"unicode/utf8"
)

// Question es de opción única o, si tiene varias respuestas correctas,
// múltiple. Correct son índices de Options.
type Question struct {
	Text    string   `json:"text"`
	Options []string `json:"options"`
	Correct []int    `json:"correct"`
}

// Exam condiciona la capacitación: solo queda completada al aprobarlo.
type Exam struct {
	// Version cambia al editar: evita calificar respuestas de un examen anterior.
	Version     int        `json:"version"`
	PassScore   int        `json:"passScore"`
	MaxAttempts int        `json:"maxAttempts"` // 0 = sin límite
	TimeLimit   int        `json:"timeLimit"`   // minutos; 0 = sin límite
	Questions   []Question `json:"questions"`
}

var (
	ErrNoExam       = errors.New("esta capacitación no tiene examen")
	ErrHasExam      = errors.New("esta capacitación se completa aprobando su examen")
	ErrExamChanged  = errors.New("el examen cambió; vuelve a abrirlo")
	ErrPassed       = errors.New("ya aprobaste este examen")
	ErrNoAttempts   = errors.New("no te quedan intentos; pide a tu administrador que los reinicie")
	ErrNotYetOpened = errors.New("termina las lecciones antes de rendir el examen")
	ErrNotStarted   = errors.New("pulsa Comenzar antes de enviar el examen")
	ErrTimeUp       = errors.New("se acabó el tiempo; ese intento no cuenta como aprobado")
)

func (e *Exam) validate() error {
	if e.PassScore < 1 || e.PassScore > 100 {
		return inputError("La nota mínima debe estar entre 1 y 100.")
	}
	if e.MaxAttempts < 0 || e.MaxAttempts > 20 {
		return inputError("Los intentos deben estar entre 0 (sin límite) y 20.")
	}
	if e.TimeLimit < 0 || e.TimeLimit > 240 {
		return inputError("El temporizador debe estar entre 0 (sin límite) y 240 minutos.")
	}
	if len(e.Questions) < 1 || len(e.Questions) > 50 {
		return inputError("El examen necesita entre 1 y 50 preguntas.")
	}
	for i := range e.Questions {
		q := &e.Questions[i]
		q.Text = cleanText(q.Text)
		if q.Text == "" || utf8.RuneCountInString(q.Text) > 500 {
			return inputError("Cada pregunta necesita un texto de hasta 500 caracteres.")
		}
		if len(q.Options) < 2 || len(q.Options) > 8 {
			return inputError("Cada pregunta necesita entre 2 y 8 opciones.")
		}
		for j := range q.Options {
			q.Options[j] = cleanText(q.Options[j])
			if q.Options[j] == "" || utf8.RuneCountInString(q.Options[j]) > 300 {
				return inputError("Cada opción necesita un texto de hasta 300 caracteres.")
			}
		}
		slices.Sort(q.Correct)
		q.Correct = slices.Compact(q.Correct)
		if len(q.Correct) == 0 || q.Correct[0] < 0 || q.Correct[len(q.Correct)-1] >= len(q.Options) {
			return inputError("Marca al menos una respuesta correcta en cada pregunta.")
		}
	}
	return nil
}

// grade devuelve el porcentaje de preguntas acertadas. Una pregunta múltiple
// exige marcar exactamente las correctas.
func (e *Exam) grade(answers [][]int) int {
	right := 0
	for i, question := range e.Questions {
		if i >= len(answers) {
			break
		}
		given := slices.Clone(answers[i])
		slices.Sort(given)
		if slices.Equal(slices.Compact(given), question.Correct) {
			right++
		}
	}
	return right * 100 / len(e.Questions)
}

// grace cubre lo que tarda en llegar el envío automático al acabar el tiempo.
const grace = 15 * time.Second

// remaining es el tiempo que queda de un intento cronometrado en curso.
func (e *Exam) remaining(p Progress, now time.Time) (time.Duration, bool) {
	if e.TimeLimit == 0 || p.ExamStarted == nil {
		return 0, false
	}
	left := p.ExamStarted.Add(time.Duration(e.TimeLimit) * time.Minute).Sub(now)
	return max(left, 0), left > -grace
}

// SetExam pone, cambia o quita (nil) el examen. Los intentos anteriores dejan
// de valer. Un examen nuevo anula además las completadas, que no lo rindieron.
func (s *Store) SetExam(tenant, id string, exam *Exam, now time.Time) error {
	return s.update(func(d *database) error {
		i, err := d.find(tenant, id)
		if err != nil {
			return err
		}
		if exam != nil {
			d.Courses[i].ExamVersion++
			exam.Version = d.Courses[i].ExamVersion
		}
		d.Courses[i].Exam = exam
		course := d.Courses[i]
		for name, progress := range d.Progress[id] {
			progress.Attempts, progress.Score, progress.ExamStarted = 0, 0, nil
			// Las lecciones ya terminadas no se vuelven a pedir.
			if progress.CompletedAt != nil {
				progress.Done = nil
				for _, step := range course.steps() {
					progress.Done = append(progress.Done, step.ID)
				}
			}
			if exam != nil {
				progress.CompletedAt = nil
			} else if len(progress.Done) > 0 {
				progress = course.settle(progress, now)
			}
			d.Progress[id][name] = progress
		}
		return nil
	})
}

// StartExam pone en marcha el cronómetro. El intento se descuenta al empezar:
// así abrir las preguntas y salir no sale gratis. Si ya hay uno en curso, sigue.
func (s *Store) StartExam(tenant, id, username string, now time.Time) error {
	return s.update(func(d *database) error {
		i, err := d.find(tenant, id)
		if err != nil {
			return err
		}
		course := d.Courses[i]
		if course.Exam == nil {
			return ErrNoExam
		}
		progress, ok := d.Progress[id][username]
		switch {
		case !ok || !course.examReady(progress):
			return ErrNotYetOpened
		case progress.CompletedAt != nil:
			return ErrPassed
		case course.Exam.TimeLimit == 0:
			return nil
		}
		if _, active := course.Exam.remaining(progress, now); active {
			return nil
		}
		if course.Exam.MaxAttempts > 0 && progress.Attempts >= course.Exam.MaxAttempts {
			return ErrNoAttempts
		}
		at := now.UTC()
		progress.Attempts++
		progress.ExamStarted = &at
		d.Progress[id][username] = progress
		return nil
	})
}

// Attempt califica un intento. Las comprobaciones se hacen con el candado
// tomado para que dos envíos a la vez no superen el límite.
func (s *Store) Attempt(tenant, id, username string, version int, answers [][]int, now time.Time) (Progress, Exam, error) {
	var result Progress
	var used Exam
	late := false
	err := s.update(func(d *database) error {
		i, err := d.find(tenant, id)
		if err != nil || d.Courses[i].Exam == nil {
			return ErrNoExam
		}
		course := d.Courses[i]
		exam := course.Exam
		progress, ok := d.Progress[id][username]
		timed := exam.TimeLimit > 0
		switch {
		case !ok || !course.examReady(progress):
			return ErrNotYetOpened
		case exam.Version != version:
			return ErrExamChanged
		case progress.CompletedAt != nil:
			return ErrPassed
		case timed && progress.ExamStarted == nil:
			return ErrNotStarted
		case !timed && exam.MaxAttempts > 0 && progress.Attempts >= exam.MaxAttempts:
			return ErrNoAttempts
		}
		if timed {
			if _, active := exam.remaining(progress, now); !active {
				// Se guarda el cierre del intento; el error se devuelve después.
				late = true
				progress.ExamStarted = nil
				d.Progress[id][username] = progress
				return nil
			}
			progress.ExamStarted = nil
		} else {
			progress.Attempts++
		}
		score := exam.grade(answers)
		progress.Score = max(progress.Score, score)
		if score >= exam.PassScore {
			at := now.UTC()
			progress.CompletedAt = &at
			progress.Done = nil
			for _, step := range course.steps() {
				progress.Done = append(progress.Done, step.ID)
			}
		}
		d.Progress[id][username] = progress
		result, used = progress, *exam
		result.LastScore = score
		return nil
	})
	if err == nil && late {
		err = ErrTimeUp
	}
	return result, used, err
}

// ResetAttempts devuelve los intentos a una persona que todavía no aprobó.
func (s *Store) ResetAttempts(id, username string) error {
	return s.update(func(d *database) error {
		progress, ok := d.Progress[id][username]
		if !ok {
			return ErrNotFound
		}
		progress.Attempts, progress.Score, progress.ExamStarted = 0, 0, nil
		d.Progress[id][username] = progress
		return nil
	})
}

func readJSON(w http.ResponseWriter, r *http.Request, value any) error {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(value); err != nil {
		return inputError("Datos no válidos.")
	}
	return nil
}

// takeExam entrega el examen sin las respuestas correctas. Si es cronometrado,
// las preguntas solo salen mientras hay un intento en curso.
func (a *App) takeExam(w http.ResponseWriter, r *http.Request, identity *Identity) {
	course, ok := a.accessible(w, r, identity)
	if !ok {
		return
	}
	progress, started := a.store.Progress(course.ID)[identity.Username]
	switch {
	case course.Exam == nil:
		fail(w, ErrNoExam)
		return
	case !started || !course.examReady(progress):
		fail(w, ErrNotYetOpened)
		return
	}
	exam := course.Exam
	left, active := exam.remaining(progress, a.now())
	response := map[string]any{
		"version": exam.Version, "passScore": exam.PassScore, "maxAttempts": exam.MaxAttempts,
		"attempts": progress.Attempts, "timeLimit": exam.TimeLimit, "running": active,
		"count": len(exam.Questions),
	}
	if active {
		response["secondsLeft"] = int(left.Seconds())
	}
	if exam.TimeLimit == 0 || active {
		questions := []map[string]any{}
		for _, q := range exam.Questions {
			questions = append(questions, map[string]any{"text": q.Text, "options": q.Options, "multiple": len(q.Correct) > 1})
		}
		response["questions"] = questions
	}
	writeJSON(w, http.StatusOK, response)
}

func (a *App) startExam(w http.ResponseWriter, r *http.Request, identity *Identity) {
	course, ok := a.accessible(w, r, identity)
	if !ok {
		return
	}
	if err := a.store.StartExam(identity.Tenant, course.ID, identity.Username, a.now()); err != nil {
		fail(w, err)
		return
	}
	a.takeExam(w, r, identity)
}

func (a *App) submitExam(w http.ResponseWriter, r *http.Request, identity *Identity) {
	course, ok := a.accessible(w, r, identity)
	if !ok {
		return
	}
	var body struct {
		Version int     `json:"version"`
		Answers [][]int `json:"answers"`
	}
	if err := readJSON(w, r, &body); err != nil {
		fail(w, err)
		return
	}
	progress, exam, err := a.store.Attempt(identity.Tenant, course.ID, identity.Username, body.Version, body.Answers, a.now())
	if err != nil {
		fail(w, err)
		return
	}
	left := -1 // sin límite
	if exam.MaxAttempts > 0 {
		left = exam.MaxAttempts - progress.Attempts
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"score": progress.LastScore, "passed": progress.CompletedAt != nil,
		"passScore": exam.PassScore, "attemptsLeft": left,
	})
}

// editExam entrega el examen completo a quien puede publicarlo.
func (a *App) editExam(w http.ResponseWriter, r *http.Request, identity *Identity) {
	course, ok := a.accessible(w, r, identity)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"exam": course.Exam})
}

func (a *App) saveExam(w http.ResponseWriter, r *http.Request, identity *Identity) {
	var exam Exam
	err := readJSON(w, r, &exam)
	if err == nil {
		err = exam.validate()
	}
	if err == nil {
		err = a.store.SetExam(identity.Tenant, r.PathValue("id"), &exam, a.now())
	}
	if err != nil {
		fail(w, err)
		return
	}
	log.Printf("capacitación: %s guardó el examen de %s en %s", identity.Username, r.PathValue("id"), identity.Tenant)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *App) removeExam(w http.ResponseWriter, r *http.Request, identity *Identity) {
	if err := a.store.SetExam(identity.Tenant, r.PathValue("id"), nil, a.now()); err != nil {
		fail(w, err)
		return
	}
	log.Printf("capacitación: %s quitó el examen de %s en %s", identity.Username, r.PathValue("id"), identity.Tenant)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *App) resetAttempts(w http.ResponseWriter, r *http.Request, identity *Identity) {
	course, ok := a.accessible(w, r, identity)
	if !ok {
		return
	}
	if err := a.store.ResetAttempts(course.ID, r.PathValue("username")); err != nil {
		fail(w, err)
		return
	}
	log.Printf("capacitación: %s reinició intentos de %s en %s", identity.Username, r.PathValue("username"), course.ID)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
