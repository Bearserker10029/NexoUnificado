package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// Course es una capacitación publicada en una empresa. Tiene un archivo o un
// enlace. Areas vacío significa toda la empresa.
type Course struct {
	ID          string    `json:"id"`
	Tenant      string    `json:"tenant"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Link        string    `json:"link,omitempty"`
	FileName    string    `json:"fileName,omitempty"`
	Areas       []string  `json:"areas"`
	DueDate     string    `json:"dueDate,omitempty"`
	CreatedBy   string    `json:"createdBy"`
	CreatedAt   time.Time `json:"createdAt"`
	Lessons     []Lesson  `json:"lessons,omitempty"`
	Exam        *Exam     `json:"exam,omitempty"`
	ExamVersion int       `json:"examVersion,omitempty"`
}

// assignedTo indica si la capacitación le corresponde a quien esté en esas áreas.
func (c Course) assignedTo(areas []string) bool {
	return len(c.Areas) == 0 || slices.ContainsFunc(areas, func(a string) bool { return slices.Contains(c.Areas, a) })
}

type Person struct {
	DisplayName string   `json:"displayName"`
	Areas       []string `json:"areas"`
}

type Progress struct {
	OpenedAt    time.Time  `json:"openedAt"`
	CompletedAt *time.Time `json:"completedAt,omitempty"`
	Attempts    int        `json:"attempts,omitempty"`
	Score       int        `json:"score,omitempty"` // mejor nota
	LastScore   int        `json:"-"`
	Viewed      []string   `json:"viewed,omitempty"` // lecciones abiertas
	Done        []string   `json:"done,omitempty"`   // lecciones terminadas
	ExamStarted *time.Time `json:"examStarted,omitempty"`
}

type database struct {
	Courses []Course `json:"courses"`
	// empresa -> usuario
	People map[string]map[string]Person `json:"people"`
	// id de capacitación -> usuario
	Progress map[string]map[string]Progress `json:"progress"`
}

var (
	ErrNotFound  = errors.New("la capacitación no existe")
	ErrNotOpened = errors.New("abre el material antes de marcarlo como terminado")
)

// Store guarda todo en un JSON del volumen, con escritura atómica. Basta para
// el tamaño de una MYPE y evita otra base de datos y otra clave en .env. Solo
// admite una réplica del servicio.
type Store struct {
	mu   sync.Mutex
	dir  string
	data database
}

func newStore(dir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(dir, "files"), 0o700); err != nil {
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
	store.data.init()
	return store, nil
}

func (d *database) init() {
	if d.People == nil {
		d.People = map[string]map[string]Person{}
	}
	if d.Progress == nil {
		d.Progress = map[string]map[string]Progress{}
	}
}

func (s *Store) path() string              { return filepath.Join(s.dir, "capacitacion.json") }
func (s *Store) filePath(id string) string { return filepath.Join(s.dir, "files", id) }

// save se llama con el candado tomado.
func (s *Store) save() error {
	raw, err := json.Marshal(s.data)
	if err != nil {
		return err
	}
	temporary, err := os.CreateTemp(s.dir, ".capacitacion-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temporary.Name()) }()
	_, err = temporary.Write(raw)
	if err == nil {
		err = temporary.Sync()
	}
	if err = errors.Join(err, temporary.Close()); err != nil {
		return err
	}
	return os.Rename(temporary.Name(), s.path())
}

// update aplica un cambio y, si no se puede guardar, lo deshace en memoria.
func (s *Store) update(change func(*database) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	before, err := json.Marshal(s.data)
	if err != nil {
		return err
	}
	err = change(&s.data)
	if err == nil {
		err = s.save()
	}
	if err != nil {
		var previous database
		if json.Unmarshal(before, &previous) == nil {
			previous.init()
			s.data = previous
		}
	}
	return err
}

// Courses devuelve las capacitaciones de una empresa, la más reciente primero.
func (s *Store) Courses(tenant string) []Course {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := []Course{}
	for _, course := range slices.Backward(s.data.Courses) {
		if course.Tenant == tenant {
			result = append(result, course)
		}
	}
	return result
}

// Course nunca devuelve una capacitación de otra empresa.
func (s *Store) Course(tenant, id string) (Course, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, course := range s.data.Courses {
		if course.ID == id && course.Tenant == tenant {
			return course, nil
		}
	}
	return Course{}, ErrNotFound
}

func (s *Store) Add(course Course) error {
	return s.update(func(d *database) error {
		d.Courses = append(d.Courses, course)
		return nil
	})
}

func (s *Store) Delete(tenant, id string) error {
	course, err := s.Course(tenant, id)
	if err != nil {
		return err
	}
	if err := s.update(func(d *database) error {
		d.Courses = slices.DeleteFunc(d.Courses, func(c Course) bool { return c.ID == id })
		delete(d.Progress, id)
		return nil
	}); err != nil {
		return err
	}
	for _, step := range course.steps() {
		if step.FileName == "" {
			continue
		}
		fileID := step.ID
		if fileID == mainStep {
			fileID = id
		}
		if err := os.Remove(s.filePath(fileID)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// Remember anota quién ha entrado: es la base de la lista de pendientes.
func (s *Store) Remember(identity *Identity) error {
	person := Person{DisplayName: identity.DisplayName, Areas: identity.areas()}
	s.mu.Lock()
	known, ok := s.data.People[identity.Tenant][identity.Username]
	s.mu.Unlock()
	if ok && known.DisplayName == person.DisplayName && slices.Equal(known.Areas, person.Areas) {
		return nil
	}
	return s.update(func(d *database) error {
		if d.People[identity.Tenant] == nil {
			d.People[identity.Tenant] = map[string]Person{}
		}
		d.People[identity.Tenant][identity.Username] = person
		return nil
	})
}

func (s *Store) People(tenant string) map[string]Person {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.data.People[tenant])
}

func (s *Store) Progress(id string) map[string]Progress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.data.Progress[id])
}
