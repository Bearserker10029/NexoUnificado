package main

import (
	"io"
	"net/http"
	"slices"
	"strings"
)

type sectionView struct {
	ID           string   `json:"id"`
	CourseID     string   `json:"courseId"`
	Name         string   `json:"name"`
	Teachers     []string `json:"teachers"`
	StudentCount int      `json:"studentCount"`
	CanManage    bool     `json:"canManage"`
}

type lessonView struct {
	Lesson
	Done      bool `json:"done,omitempty"`
	DoneCount int  `json:"doneCount,omitempty"`
}

type courseView struct {
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	Code        string        `json:"code,omitempty"`
	Description string        `json:"description,omitempty"`
	CanManage   bool          `json:"canManage"`
	Sections    []sectionView `json:"sections"`
	Lessons     []lessonView  `json:"lessons"`
}

func viewSection(d *database, identity *Identity, s *Section) sectionView {
	return sectionView{ID: s.ID, CourseID: s.CourseID, Name: s.Name, Teachers: s.Teachers,
		StudentCount: len(s.Students), CanManage: d.canManageSection(identity, s)}
}

// viewCourse devuelve null si la persona no tiene nada que ver con el curso.
func viewCourse(d *database, identity *Identity, c *Course) *courseView {
	manage := d.canManageCourse(identity, c)
	view := &courseView{ID: c.ID, Name: c.Name, Code: c.Code, Description: c.Description, CanManage: manage,
		Sections: []sectionView{}, Lessons: []lessonView{}}
	for _, s := range d.sectionsOfCourse(c.Tenant, c.ID) {
		if manage || s.student(identity.Username) != nil {
			view.Sections = append(view.Sections, viewSection(d, identity, s))
		}
	}
	if !manage && len(view.Sections) == 0 {
		return nil
	}
	for _, lesson := range c.Lessons {
		item := lessonView{Lesson: lesson}
		done := d.Done[c.ID+"/"+lesson.ID]
		item.Done = slices.Contains(done, identity.Username)
		if manage {
			item.DoneCount = len(done)
		}
		view.Lessons = append(view.Lessons, item)
	}
	return view
}

func (a *App) apiMe(w http.ResponseWriter, r *http.Request, c *callContext) {
	identity := c.identity
	payload := map[string]any{
		"username": identity.Username, "displayName": identity.DisplayName,
		"tenant": c.tenant.Name, "institution": c.tenant.DisplayName, "kind": c.tenant.Kind,
		"roles": map[string]bool{"admin": identity.isAdmin(), "teacher": identity.isTeacher(),
			"student": identity.isStudent(), "guardian": identity.isGuardian() && c.tenant.isSchool()},
	}
	_ = a.store.view(func(d *database) error {
		payload["consentPending"] = !identity.canTeach() && d.needsConsent(c.tenant, identity.Username)
		return nil
	})
	writeJSON(w, http.StatusOK, payload)
}

func (a *App) apiCourses(w http.ResponseWriter, r *http.Request, c *callContext) {
	result := []*courseView{}
	_ = a.store.view(func(d *database) error {
		for _, course := range d.Courses {
			if course.Tenant != c.tenant.Name {
				continue
			}
			if view := viewCourse(d, c.identity, course); view != nil {
				result = append(result, view)
			}
		}
		return nil
	})
	slices.SortFunc(result, func(x, y *courseView) int { return strings.Compare(x.Name, y.Name) })
	writeJSON(w, http.StatusOK, map[string]any{"courses": result})
}

func (a *App) apiCreateCourse(w http.ResponseWriter, r *http.Request, c *callContext) {
	if !c.identity.canTeach() {
		fail(w, ErrForbidden)
		return
	}
	var body struct{ Name, Code, Description string }
	if !readJSON(w, r, &body) {
		return
	}
	name, err := requiredText(body.Name, "El nombre del curso", 120)
	if err != nil {
		fail(w, err)
		return
	}
	id, err := newID()
	if err != nil {
		fail(w, err)
		return
	}
	course := &Course{ID: id, Tenant: c.tenant.Name, Name: name, Code: cleanText(body.Code, 30),
		Description: cleanText(body.Description, 2000), CreatedBy: c.identity.Username, CreatedAt: a.now().UTC()}
	if err := a.store.update(func(d *database) error {
		d.Courses = append(d.Courses, course)
		return nil
	}); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (a *App) apiDeleteCourse(w http.ResponseWriter, r *http.Request, c *callContext) {
	err := a.store.update(func(d *database) error {
		course := d.course(c.tenant.Name, r.PathValue("id"))
		if course == nil || !d.canManageCourse(c.identity, course) {
			return ErrNotFound
		}
		// Borrar un curso arrastra notas y asistencia: solo administración o
		// quien lo creó.
		if !c.identity.isAdmin() && course.CreatedBy != c.identity.Username {
			return ErrForbidden
		}
		d.removeCourse(c.tenant.Name, course.ID)
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) apiCreateSection(w http.ResponseWriter, r *http.Request, c *callContext) {
	var body struct {
		Name     string
		Teachers []string
	}
	if !readJSON(w, r, &body) {
		return
	}
	name, err := requiredText(body.Name, "El nombre de la sección", 60)
	if err != nil {
		fail(w, err)
		return
	}
	id, err := newID()
	if err != nil {
		fail(w, err)
		return
	}
	err = a.store.update(func(d *database) error {
		course := d.course(c.tenant.Name, r.PathValue("id"))
		if course == nil || !d.canManageCourse(c.identity, course) {
			return ErrNotFound
		}
		teachers := []string{}
		if c.identity.isTeacher() {
			teachers = append(teachers, c.identity.Username)
		}
		if c.identity.isAdmin() {
			// La administración asigna a quien dictará la sección.
			for _, teacher := range body.Teachers {
				teacher = qualify(c.tenant.Name, teacher)
				if !usernamePattern.MatchString(teacher) {
					return inputError("Docente inválido: " + teacher)
				}
				teachers = append(teachers, teacher)
			}
		}
		slices.Sort(teachers)
		for _, s := range d.sectionsOfCourse(c.tenant.Name, course.ID) {
			if strings.EqualFold(s.Name, name) {
				return conflict("Ya existe una sección con ese nombre.")
			}
		}
		d.Sections = append(d.Sections, &Section{ID: id, Tenant: c.tenant.Name, CourseID: course.ID, Name: name,
			Teachers: slices.Compact(teachers), Students: []Student{}, CreatedAt: a.now().UTC()})
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (a *App) apiCreateLesson(w http.ResponseWriter, r *http.Request, c *callContext) {
	var body struct{ Title, Body, Link string }
	if !readJSON(w, r, &body) {
		return
	}
	title, err := requiredText(body.Title, "El título de la lección", 150)
	if err == nil {
		err = validLink(strings.TrimSpace(body.Link))
	}
	if err != nil {
		fail(w, err)
		return
	}
	id, err := newID()
	if err != nil {
		fail(w, err)
		return
	}
	err = a.store.update(func(d *database) error {
		course := d.course(c.tenant.Name, r.PathValue("id"))
		if course == nil || !d.canManageCourse(c.identity, course) {
			return ErrNotFound
		}
		course.Lessons = append(course.Lessons, Lesson{ID: id, Title: title, Body: cleanText(body.Body, 8000),
			Link: strings.TrimSpace(body.Link), CreatedAt: a.now().UTC()})
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (a *App) apiDeleteLesson(w http.ResponseWriter, r *http.Request, c *callContext) {
	err := a.store.update(func(d *database) error {
		course := d.course(c.tenant.Name, r.PathValue("id"))
		if course == nil || !d.canManageCourse(c.identity, course) {
			return ErrNotFound
		}
		before := len(course.Lessons)
		course.Lessons = slices.DeleteFunc(course.Lessons, func(l Lesson) bool { return l.ID == r.PathValue("lesson") })
		if len(course.Lessons) == before {
			return ErrNotFound
		}
		delete(d.Done, course.ID+"/"+r.PathValue("lesson"))
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// apiLessonDone alterna el avance de un alumno matriculado en el curso.
func (a *App) apiLessonDone(w http.ResponseWriter, r *http.Request, c *callContext) {
	var done bool
	err := a.store.update(func(d *database) error {
		course := d.course(c.tenant.Name, r.PathValue("id"))
		if course == nil || !slices.ContainsFunc(d.sectionsOfCourse(course.Tenant, course.ID),
			func(s *Section) bool { return s.student(c.identity.Username) != nil }) {
			return ErrNotFound
		}
		if !slices.ContainsFunc(course.Lessons, func(l Lesson) bool { return l.ID == r.PathValue("lesson") }) {
			return ErrNotFound
		}
		key := course.ID + "/" + r.PathValue("lesson")
		if slices.Contains(d.Done[key], c.identity.Username) {
			d.Done[key] = slices.DeleteFunc(d.Done[key], func(u string) bool { return u == c.identity.Username })
		} else {
			d.Done[key] = append(d.Done[key], c.identity.Username)
			done = true
		}
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"done": done})
}

// ---- secciones ----

type studentView struct {
	Student
	Consent   *bool    `json:"consent,omitempty"`
	Guardians []string `json:"guardians,omitempty"`
}

func (a *App) apiSection(w http.ResponseWriter, r *http.Request, c *callContext) {
	var payload map[string]any
	err := a.store.view(func(d *database) error {
		section := d.section(c.tenant.Name, r.PathValue("id"))
		if section == nil {
			return ErrNotFound
		}
		course := d.course(c.tenant.Name, section.CourseID)
		if d.canManageSection(c.identity, section) {
			students := []studentView{}
			for _, s := range section.Students {
				view := studentView{Student: s}
				if c.tenant.isSchool() {
					consent := d.hasConsent(c.tenant.Name, s.Username)
					view.Consent = &consent
					view.Guardians = d.guardiansOf(c.tenant.Name, s.Username)
				}
				students = append(students, view)
			}
			payload = map[string]any{"section": viewSection(d, c.identity, section), "course": course.Name,
				"students": students}
			return nil
		}
		if section.student(c.identity.Username) == nil {
			return ErrNotFound
		}
		// El alumno no ve a sus compañeros: puede ser menor de edad.
		payload = map[string]any{"section": viewSection(d, c.identity, section), "course": course.Name}
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

func (a *App) apiDeleteSection(w http.ResponseWriter, r *http.Request, c *callContext) {
	err := a.store.update(func(d *database) error {
		section := d.section(c.tenant.Name, r.PathValue("id"))
		if section == nil || !d.canManageSection(c.identity, section) {
			return ErrNotFound
		}
		d.removeSection(section.ID)
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) apiAddTeacher(w http.ResponseWriter, r *http.Request, c *callContext) {
	if !c.identity.isAdmin() {
		fail(w, ErrForbidden)
		return
	}
	var body struct{ Username string }
	if !readJSON(w, r, &body) {
		return
	}
	username := qualify(c.tenant.Name, body.Username)
	if !usernamePattern.MatchString(username) {
		fail(w, inputError("Usuario inválido."))
		return
	}
	err := a.store.update(func(d *database) error {
		section := d.section(c.tenant.Name, r.PathValue("id"))
		if section == nil {
			return ErrNotFound
		}
		if !slices.Contains(section.Teachers, username) {
			section.Teachers = append(section.Teachers, username)
			slices.Sort(section.Teachers)
		}
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) apiAddStudent(w http.ResponseWriter, r *http.Request, c *callContext) {
	var body struct {
		Username    string
		DisplayName string
		Minor       *bool
		Guardian    string
	}
	if !readJSON(w, r, &body) {
		return
	}
	row := csvRow{Username: qualify(c.tenant.Name, body.Username),
		Name: cleanText(body.DisplayName, 255), Minor: body.Minor}
	if guardian := qualify(c.tenant.Name, body.Guardian); guardian != "" {
		row.Guardians = []string{guardian}
	}
	if !usernamePattern.MatchString(row.Username) || row.Name == "" ||
		slices.ContainsFunc(row.Guardians, func(g string) bool { return !usernamePattern.MatchString(g) || g == row.Username }) {
		fail(w, inputError("Indica un usuario válido y el nombre del alumno."))
		return
	}
	err := a.store.update(func(d *database) error {
		section := d.section(c.tenant.Name, r.PathValue("id"))
		if section == nil || !d.canManageSection(c.identity, section) {
			return ErrNotFound
		}
		d.enroll(c.tenant, section, []csvRow{row})
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// apiImportStudents recibe el CSV como cuerpo (text/csv).
func (a *App) apiImportStudents(w http.ResponseWriter, r *http.Request, c *callContext) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxCSVBytes+1))
	if err != nil || len(raw) > maxCSVBytes {
		fail(w, inputError("El CSV supera los 2 MB permitidos."))
		return
	}
	rows, issues, err := parseStudentsCSV(string(raw), c.tenant.Name)
	if err != nil {
		fail(w, err)
		return
	}
	var added, updated int
	err = a.store.update(func(d *database) error {
		section := d.section(c.tenant.Name, r.PathValue("id"))
		if section == nil || !d.canManageSection(c.identity, section) {
			return ErrNotFound
		}
		added, updated = d.enroll(c.tenant, section, rows)
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	if issues == nil {
		issues = []csvIssue{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"added": added, "updated": updated, "issues": issues})
}

func (a *App) apiRemoveStudent(w http.ResponseWriter, r *http.Request, c *callContext) {
	err := a.store.update(func(d *database) error {
		section := d.section(c.tenant.Name, r.PathValue("id"))
		if section == nil || !d.canManageSection(c.identity, section) {
			return ErrNotFound
		}
		username := qualify(c.tenant.Name, r.PathValue("username"))
		before := len(section.Students)
		section.Students = slices.DeleteFunc(section.Students, func(s Student) bool { return s.Username == username })
		if len(section.Students) == before {
			return ErrNotFound
		}
		// Las notas y marcas de asistencia del alumno se conservan solo mientras
		// siga matriculado: se eliminan para no dejar datos personales huérfanos.
		ids := map[string]bool{}
		for _, assignment := range d.assignmentsOf(section.ID) {
			ids[assignment.ID] = true
		}
		d.Submissions = slices.DeleteFunc(d.Submissions, func(s *Submission) bool {
			return s.Username == username && ids[s.AssignmentID]
		})
		for _, class := range d.classesOf(section.ID) {
			delete(class.Marks, username)
		}
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
