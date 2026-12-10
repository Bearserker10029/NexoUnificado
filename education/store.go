package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// Course es una asignatura de la institución. Las lecciones son la
// capacitación del curso: las gestiona el docente y cada alumno marca las que
// terminó.
type Course struct {
	ID          string    `json:"id"`
	Tenant      string    `json:"tenant"`
	Name        string    `json:"name"`
	Code        string    `json:"code,omitempty"`
	Description string    `json:"description,omitempty"`
	CreatedBy   string    `json:"createdBy"`
	CreatedAt   time.Time `json:"createdAt"`
	Lessons     []Lesson  `json:"lessons,omitempty"`
}

type Lesson struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Body      string    `json:"body,omitempty"`
	Link      string    `json:"link,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// Student es la matrícula de una persona en una sección.
type Student struct {
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Minor       bool   `json:"minor,omitempty"`
}

// Section es un grupo de alumnos de un curso con sus docentes.
type Section struct {
	ID        string    `json:"id"`
	Tenant    string    `json:"tenant"`
	CourseID  string    `json:"courseId"`
	Name      string    `json:"name"`
	Teachers  []string  `json:"teachers"`
	Students  []Student `json:"students"`
	CreatedAt time.Time `json:"createdAt"`
}

func (s *Section) hasTeacher(username string) bool { return slices.Contains(s.Teachers, username) }

func (s *Section) student(username string) *Student {
	for i := range s.Students {
		if s.Students[i].Username == username {
			return &s.Students[i]
		}
	}
	return nil
}

type Assignment struct {
	ID          string    `json:"id"`
	Tenant      string    `json:"tenant"`
	SectionID   string    `json:"sectionId"`
	Title       string    `json:"title"`
	Description string    `json:"description,omitempty"`
	DueAt       time.Time `json:"dueAt,omitempty"`
	MaxScore    float64   `json:"maxScore"`
	Weight      float64   `json:"weight"`
	CreatedBy   string    `json:"createdBy"`
	CreatedAt   time.Time `json:"createdAt"`
}

type Submission struct {
	AssignmentID string     `json:"assignmentId"`
	Username     string     `json:"username"`
	Text         string     `json:"text,omitempty"`
	Link         string     `json:"link,omitempty"`
	SubmittedAt  time.Time  `json:"submittedAt"`
	Late         bool       `json:"late,omitempty"`
	Score        *float64   `json:"score,omitempty"`
	Feedback     string     `json:"feedback,omitempty"`
	GradedBy     string     `json:"gradedBy,omitempty"`
	GradedAt     *time.Time `json:"gradedAt,omitempty"`
}

// ClassSession es una clase dictada; Marks guarda la asistencia por alumno.
type ClassSession struct {
	ID        string            `json:"id"`
	Tenant    string            `json:"tenant"`
	SectionID string            `json:"sectionId"`
	Date      string            `json:"date"`
	Topic     string            `json:"topic,omitempty"`
	Marks     map[string]string `json:"marks"`
}

// Guardianship vincula a un apoderado con un alumno menor. Sin ConsentAt el
// apoderado todavía no autorizó el uso de la plataforma.
type Guardianship struct {
	Tenant    string     `json:"tenant"`
	Guardian  string     `json:"guardian"`
	Student   string     `json:"student"`
	ConsentAt *time.Time `json:"consentAt,omitempty"`
}

type database struct {
	Courses     []*Course       `json:"courses"`
	Sections    []*Section      `json:"sections"`
	Assignments []*Assignment   `json:"assignments"`
	Submissions []*Submission   `json:"submissions"`
	Classes     []*ClassSession `json:"classes"`
	Guardians   []*Guardianship `json:"guardians"`
	// "<curso>/<lección>" -> usuarios que la terminaron
	Done map[string][]string `json:"done"`
}

var (
	ErrNotFound  = errors.New("no existe o no tienes acceso")
	ErrForbidden = errors.New("no tienes permiso para hacer esto")
)

// Store guarda todo en un JSON del volumen con escritura atómica, como el
// servicio de capacitación. Sirve para una institución mediana; admite una sola
// réplica del servicio.
type Store struct {
	mu   sync.Mutex
	dir  string
	data database
}

func newStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("no se pudo preparar %s: %w", dir, err)
	}
	store := &Store{dir: dir}
	raw, err := os.ReadFile(store.path())
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		// Un archivo dañado detiene el arranque: seguir borraría los registros.
		if err := json.Unmarshal(raw, &store.data); err != nil {
			return nil, fmt.Errorf("%s está dañado: %w", store.path(), err)
		}
	}
	if store.data.Done == nil {
		store.data.Done = map[string][]string{}
	}
	return store, nil
}

func (s *Store) path() string { return filepath.Join(s.dir, "aula.json") }

func (s *Store) save() error {
	raw, err := json.Marshal(s.data)
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(s.dir, "aula-*.tmp")
	if err != nil {
		return err
	}
	name := temp.Name()
	if _, err := temp.Write(raw); err != nil {
		temp.Close()
		os.Remove(name)
		return err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		os.Remove(name)
		return err
	}
	if err := temp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Chmod(name, 0o600); err != nil {
		os.Remove(name)
		return err
	}
	return os.Rename(name, s.path())
}

// view ejecuta una lectura con el candado tomado.
func (s *Store) view(fn func(*database) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return fn(&s.data)
}

// update ejecuta un cambio y lo guarda solo si fn no devuelve error. fn debe
// validar antes de modificar: no hay reversión parcial.
func (s *Store) update(fn func(*database) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := fn(&s.data); err != nil {
		return err
	}
	return s.save()
}

func newID() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

// ---- búsquedas (siempre acotadas a la institución) ----

func (d *database) course(tenant, id string) *Course {
	for _, c := range d.Courses {
		if c.Tenant == tenant && c.ID == id {
			return c
		}
	}
	return nil
}

func (d *database) section(tenant, id string) *Section {
	for _, s := range d.Sections {
		if s.Tenant == tenant && s.ID == id {
			return s
		}
	}
	return nil
}

func (d *database) assignment(tenant, id string) *Assignment {
	for _, a := range d.Assignments {
		if a.Tenant == tenant && a.ID == id {
			return a
		}
	}
	return nil
}

func (d *database) class(tenant, id string) *ClassSession {
	for _, c := range d.Classes {
		if c.Tenant == tenant && c.ID == id {
			return c
		}
	}
	return nil
}

func (d *database) submission(assignmentID, username string) *Submission {
	for _, s := range d.Submissions {
		if s.AssignmentID == assignmentID && s.Username == username {
			return s
		}
	}
	return nil
}

func (d *database) sectionsOfCourse(tenant, courseID string) []*Section {
	var result []*Section
	for _, s := range d.Sections {
		if s.Tenant == tenant && s.CourseID == courseID {
			result = append(result, s)
		}
	}
	return result
}

// sectionsOfStudent: secciones donde la persona está matriculada.
func (d *database) sectionsOfStudent(tenant, username string) []*Section {
	var result []*Section
	for _, s := range d.Sections {
		if s.Tenant == tenant && s.student(username) != nil {
			result = append(result, s)
		}
	}
	return result
}

func (d *database) assignmentsOf(sectionID string) []*Assignment {
	var result []*Assignment
	for _, a := range d.Assignments {
		if a.SectionID == sectionID {
			result = append(result, a)
		}
	}
	slices.SortFunc(result, func(x, y *Assignment) int { return x.CreatedAt.Compare(y.CreatedAt) })
	return result
}

func (d *database) classesOf(sectionID string) []*ClassSession {
	var result []*ClassSession
	for _, c := range d.Classes {
		if c.SectionID == sectionID {
			result = append(result, c)
		}
	}
	slices.SortFunc(result, func(x, y *ClassSession) int {
		if x.Date != y.Date {
			if x.Date < y.Date {
				return -1
			}
			return 1
		}
		return 0
	})
	return result
}

// canManageCourse: administración, quien creó el curso o docentes de alguna de
// sus secciones.
func (d *database) canManageCourse(identity *Identity, course *Course) bool {
	if identity.isAdmin() {
		return true
	}
	if !identity.isTeacher() {
		return false
	}
	if course.CreatedBy == identity.Username {
		return true
	}
	for _, s := range d.sectionsOfCourse(course.Tenant, course.ID) {
		if s.hasTeacher(identity.Username) {
			return true
		}
	}
	return false
}

func (d *database) canManageSection(identity *Identity, section *Section) bool {
	return identity.isAdmin() || (identity.isTeacher() && section.hasTeacher(identity.Username))
}

func (d *database) removeSection(id string) {
	var assignmentIDs []string
	d.Assignments = slices.DeleteFunc(d.Assignments, func(a *Assignment) bool {
		if a.SectionID == id {
			assignmentIDs = append(assignmentIDs, a.ID)
			return true
		}
		return false
	})
	d.Submissions = slices.DeleteFunc(d.Submissions, func(s *Submission) bool {
		return slices.Contains(assignmentIDs, s.AssignmentID)
	})
	d.Classes = slices.DeleteFunc(d.Classes, func(c *ClassSession) bool { return c.SectionID == id })
	d.Sections = slices.DeleteFunc(d.Sections, func(s *Section) bool { return s.ID == id })
}

func (d *database) removeCourse(tenant, id string) {
	for _, s := range slices.Clone(d.sectionsOfCourse(tenant, id)) {
		d.removeSection(s.ID)
	}
	for key := range d.Done {
		if len(key) > len(id) && key[:len(id)+1] == id+"/" {
			delete(d.Done, key)
		}
	}
	d.Courses = slices.DeleteFunc(d.Courses, func(c *Course) bool { return c.Tenant == tenant && c.ID == id })
}
