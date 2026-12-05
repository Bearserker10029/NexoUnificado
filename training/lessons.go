package main

import (
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// mainStep identifica el material con el que se publicó la capacitación: es
// siempre la primera lección.
const mainStep = "main"

const maxLessons = 50

// Lesson es una lección adicional. Lleva texto, un archivo o un enlace; el
// texto puede acompañar a cualquiera de los otros dos.
type Lesson struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Text      string    `json:"text,omitempty"`
	Link      string    `json:"link,omitempty"`
	FileName  string    `json:"fileName,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

func (l Lesson) hasMaterial() bool { return l.Link != "" || l.FileName != "" }

var (
	ErrLocked   = errors.New("termina primero las lecciones anteriores")
	ErrNoLesson = errors.New("la lección no existe")
)

// steps son las lecciones en el orden en que se cursan.
func (c Course) steps() []Lesson {
	first := Lesson{ID: mainStep, Title: c.Title, Link: c.Link, FileName: c.FileName, CreatedAt: c.CreatedAt}
	return append([]Lesson{first}, c.Lessons...)
}

func (c Course) step(id string) (int, Lesson, bool) {
	steps := c.steps()
	i := slices.IndexFunc(steps, func(l Lesson) bool { return l.ID == id })
	if i < 0 {
		return 0, Lesson{}, false
	}
	return i, steps[i], true
}

func (p Progress) done(step string) bool {
	return p.CompletedAt != nil || slices.Contains(p.Done, step)
}

// viewed indica si abrió el material. Los registros anteriores a las lecciones
// no anotaban cuál: existir significaba haber abierto el principal.
func (p Progress) viewed(step string) bool {
	if step == mainStep && len(p.Viewed) == 0 && len(p.Done) == 0 && !p.OpenedAt.IsZero() {
		return true
	}
	return slices.Contains(p.Viewed, step)
}

// unlocked indica si ya terminó todas las lecciones anteriores a la i.
func (c Course) unlocked(i int, p Progress) bool {
	return !slices.ContainsFunc(c.steps()[:i], func(l Lesson) bool { return !p.done(l.ID) })
}

func (c Course) lessonsDone(p Progress) int {
	count := 0
	for _, step := range c.steps() {
		if p.done(step.ID) {
			count++
		}
	}
	return count
}

// examReady: con una sola lección basta haber abierto el material; con varias
// hay que haberlas terminado todas.
func (c Course) examReady(p Progress) bool {
	if p.CompletedAt != nil {
		return true
	}
	if len(c.Lessons) == 0 {
		return p.viewed(mainStep) || p.done(mainStep)
	}
	return c.lessonsDone(p) == len(c.steps())
}

// settle completa, en una capacitación sin examen, a quien ya terminó todo.
func (c Course) settle(p Progress, now time.Time) Progress {
	if c.Exam == nil && p.CompletedAt == nil && c.lessonsDone(p) == len(c.steps()) {
		at := now.UTC()
		p.CompletedAt = &at
	}
	return p
}

// find devuelve la posición de la capacitación de esa empresa.
func (d *database) find(tenant, id string) (int, error) {
	i := slices.IndexFunc(d.Courses, func(c Course) bool { return c.ID == id && c.Tenant == tenant })
	if i < 0 {
		return 0, ErrNotFound
	}
	return i, nil
}

// View anota que la persona abrió una lección.
func (s *Store) View(id, username, step string, now time.Time) error {
	if s.Progress(id)[username].viewed(step) {
		return nil
	}
	return s.update(func(d *database) error {
		if d.Progress[id] == nil {
			d.Progress[id] = map[string]Progress{}
		}
		progress, ok := d.Progress[id][username]
		if !ok {
			progress.OpenedAt = now.UTC()
		}
		progress.Viewed = append(slices.Clone(progress.Viewed), step)
		d.Progress[id][username] = progress
		return nil
	})
}

// FinishLesson marca una lección como terminada, respetando el orden.
func (s *Store) FinishLesson(tenant, id, username, step string, now time.Time) error {
	return s.update(func(d *database) error {
		i, err := d.find(tenant, id)
		if err != nil {
			return err
		}
		course := d.Courses[i]
		position, lesson, ok := course.step(step)
		if !ok {
			return ErrNoLesson
		}
		progress, exists := d.Progress[id][username]
		switch {
		case progress.done(step):
			return nil
		case !course.unlocked(position, progress):
			return ErrLocked
		case lesson.hasMaterial() && !progress.viewed(step):
			return ErrNotOpened
		}
		if !exists {
			progress.OpenedAt = now.UTC()
		}
		progress.Done = append(slices.Clone(progress.Done), step)
		if d.Progress[id] == nil {
			d.Progress[id] = map[string]Progress{}
		}
		d.Progress[id][username] = course.settle(progress, now)
		return nil
	})
}

func (s *Store) AddLesson(tenant, id string, lesson Lesson) error {
	return s.update(func(d *database) error {
		i, err := d.find(tenant, id)
		if err != nil {
			return err
		}
		if len(d.Courses[i].Lessons) >= maxLessons-1 {
			return inputError("La capacitación ya tiene el máximo de lecciones.")
		}
		// Quien tenía solo el material principal conserva lo que ya abrió.
		for name, progress := range d.Progress[id] {
			if len(d.Courses[i].Lessons) == 0 && progress.viewed(mainStep) && !slices.Contains(progress.Viewed, mainStep) {
				progress.Viewed = []string{mainStep}
				d.Progress[id][name] = progress
			}
		}
		d.Courses[i].Lessons = append(slices.Clone(d.Courses[i].Lessons), lesson)
		return nil
	})
}

func (s *Store) RemoveLesson(tenant, id, lessonID string, now time.Time) error {
	hadFile := false
	if err := s.update(func(d *database) error {
		i, err := d.find(tenant, id)
		if err != nil {
			return err
		}
		lessons := slices.Clone(d.Courses[i].Lessons)
		j := slices.IndexFunc(lessons, func(l Lesson) bool { return l.ID == lessonID })
		if j < 0 {
			return ErrNoLesson
		}
		hadFile = lessons[j].FileName != ""
		d.Courses[i].Lessons = slices.Delete(lessons, j, j+1)
		for name, progress := range d.Progress[id] {
			if len(progress.Done) > 0 {
				d.Progress[id][name] = d.Courses[i].settle(progress, now)
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if hadFile {
		if err := os.Remove(s.filePath(lessonID)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// RaiseLesson adelanta una lección un puesto. El material principal no se mueve.
func (s *Store) RaiseLesson(tenant, id, lessonID string) error {
	return s.update(func(d *database) error {
		i, err := d.find(tenant, id)
		if err != nil {
			return err
		}
		lessons := slices.Clone(d.Courses[i].Lessons)
		j := slices.IndexFunc(lessons, func(l Lesson) bool { return l.ID == lessonID })
		if j < 0 {
			return ErrNoLesson
		}
		if j > 0 {
			lessons[j-1], lessons[j] = lessons[j], lessons[j-1]
		}
		d.Courses[i].Lessons = lessons
		return nil
	})
}

func (a *App) newLesson(values url.Values, file *upload) (Lesson, error) {
	lesson := Lesson{
		Title: cleanText(values.Get("title")), Text: cleanText(values.Get("text")),
		Link: strings.TrimSpace(values.Get("link")), CreatedAt: a.now().UTC(),
	}
	if lesson.Title == "" || utf8.RuneCountInString(lesson.Title) > 150 {
		return lesson, inputError("Escribe un título de hasta 150 caracteres.")
	}
	if utf8.RuneCountInString(lesson.Text) > 3000 {
		return lesson, inputError("El texto admite hasta 3000 caracteres.")
	}
	if lesson.Link != "" && file != nil {
		return lesson, inputError("Adjunta un archivo o un enlace, no los dos.")
	}
	if lesson.Link != "" {
		if err := validLink(lesson.Link); err != nil {
			return lesson, err
		}
	}
	if file != nil {
		lesson.FileName = file.name
	}
	if lesson.Text == "" && !lesson.hasMaterial() {
		return lesson, inputError("La lección necesita texto, un archivo o un enlace.")
	}
	var err error
	lesson.ID, err = newID()
	return lesson, err
}

func (a *App) addLesson(w http.ResponseWriter, r *http.Request, identity *Identity) {
	r.Body = http.MaxBytesReader(w, r.Body, a.config.MaxUploadBytes+1<<20)
	values, file, err := a.readForm(r)
	if file != nil {
		defer func() { _ = os.Remove(file.path) }()
	}
	var lesson Lesson
	if err == nil {
		lesson, err = a.newLesson(values, file)
	}
	if err == nil && file != nil {
		err = os.Rename(file.path, a.store.filePath(lesson.ID))
	}
	if err == nil {
		if err = a.store.AddLesson(identity.Tenant, r.PathValue("id"), lesson); err != nil && file != nil {
			_ = os.Remove(a.store.filePath(lesson.ID))
		}
	}
	if err != nil {
		fail(w, err)
		return
	}
	log.Printf("capacitación: %s añadió la lección %s en %s", identity.Username, lesson.ID, identity.Tenant)
	writeJSON(w, http.StatusCreated, map[string]string{"id": lesson.ID})
}

func (a *App) removeLesson(w http.ResponseWriter, r *http.Request, identity *Identity) {
	if err := a.store.RemoveLesson(identity.Tenant, r.PathValue("id"), r.PathValue("lesson"), a.now()); err != nil {
		fail(w, err)
		return
	}
	log.Printf("capacitación: %s eliminó la lección %s en %s", identity.Username, r.PathValue("lesson"), identity.Tenant)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *App) raiseLesson(w http.ResponseWriter, r *http.Request, identity *Identity) {
	if err := a.store.RaiseLesson(identity.Tenant, r.PathValue("id"), r.PathValue("lesson")); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *App) finishLesson(w http.ResponseWriter, r *http.Request, identity *Identity) {
	course, ok := a.accessible(w, r, identity)
	if !ok {
		return
	}
	if err := a.store.FinishLesson(identity.Tenant, course.ID, identity.Username, r.PathValue("lesson"), a.now()); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// lessonViews prepara las lecciones para la pantalla. El contenido de una
// lección bloqueada no sale del servidor, salvo para quien publica.
func (c Course) lessonViews(p Progress, manage bool) []map[string]any {
	views := []map[string]any{}
	for i, step := range c.steps() {
		locked := !c.unlocked(i, p) && !p.done(step.ID)
		view := map[string]any{
			"id": step.ID, "title": step.Title, "locked": locked,
			"done": p.done(step.ID), "viewed": p.viewed(step.ID),
		}
		if !locked || manage {
			view["text"], view["fileName"], view["isLink"] = step.Text, step.FileName, step.Link != ""
			view["hasMaterial"] = step.hasMaterial()
		}
		views = append(views, view)
	}
	return views
}
