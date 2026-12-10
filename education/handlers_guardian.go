package main

import (
	"net/http"
	"slices"
	"strings"
)

// Las rutas de apoderados y de contactos solo existen en colegios: una
// institución superior no tiene menores a su cargo.
func requireSchool(w http.ResponseWriter, c *callContext) bool {
	if !c.tenant.isSchool() {
		writeError(w, http.StatusNotFound, "Esta institución no maneja apoderados.")
		return false
	}
	return true
}

func requireGuardian(w http.ResponseWriter, c *callContext) bool {
	if !requireSchool(w, c) {
		return false
	}
	if !c.identity.isGuardian() {
		fail(w, ErrForbidden)
		return false
	}
	return true
}

// studentName busca el nombre con el que está matriculado un alumno.
func (d *database) studentName(tenant, username string) string {
	for _, s := range d.sectionsOfStudent(tenant, username) {
		if student := s.student(username); student != nil {
			return student.DisplayName
		}
	}
	return username
}

// apiLinkGuardian vincula a un apoderado con un alumno. Lo hacen la
// administración o un docente del alumno; el consentimiento lo da después el
// propio apoderado.
func (a *App) apiLinkGuardian(w http.ResponseWriter, r *http.Request, c *callContext) {
	if !requireSchool(w, c) {
		return
	}
	var body struct{ Guardian, Student string }
	if !readJSON(w, r, &body) {
		return
	}
	guardian, student := qualify(c.tenant.Name, body.Guardian), qualify(c.tenant.Name, body.Student)
	if !usernamePattern.MatchString(guardian) || !usernamePattern.MatchString(student) || guardian == student {
		fail(w, inputError("Indica el usuario del apoderado y el del alumno."))
		return
	}
	err := a.store.update(func(d *database) error {
		allowed := false
		for _, s := range d.sectionsOfStudent(c.tenant.Name, student) {
			allowed = allowed || d.canManageSection(c.identity, s)
		}
		if !allowed {
			return ErrNotFound
		}
		d.link(c.tenant.Name, guardian, student)
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type childView struct {
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Minor       bool   `json:"minor"`
	Consent     bool   `json:"consent"`
}

func (a *App) apiGuardianChildren(w http.ResponseWriter, r *http.Request, c *callContext) {
	if !requireGuardian(w, c) {
		return
	}
	children := []childView{}
	_ = a.store.view(func(d *database) error {
		for _, g := range d.Guardians {
			if g.Tenant == c.tenant.Name && g.Guardian == c.identity.Username {
				children = append(children, childView{Username: g.Student, DisplayName: d.studentName(c.tenant.Name, g.Student),
					Minor: d.isMinor(c.tenant.Name, g.Student), Consent: g.ConsentAt != nil})
			}
		}
		return nil
	})
	writeJSON(w, http.StatusOK, map[string]any{"children": children})
}

func (a *App) apiGuardianConsent(w http.ResponseWriter, r *http.Request, c *callContext) {
	if !requireGuardian(w, c) {
		return
	}
	var body struct {
		Student string
		Granted bool
	}
	if !readJSON(w, r, &body) {
		return
	}
	err := a.store.update(func(d *database) error {
		for _, g := range d.Guardians {
			if g.Tenant == c.tenant.Name && g.Guardian == c.identity.Username && g.Student == qualify(c.tenant.Name, body.Student) {
				if body.Granted {
					now := a.now().UTC()
					g.ConsentAt = &now
				} else {
					g.ConsentAt = nil
				}
				return nil
			}
		}
		return ErrNotFound
	})
	if err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// apiGuardianChild: libreta y asistencia de un hijo, de solo lectura.
func (a *App) apiGuardianChild(w http.ResponseWriter, r *http.Request, c *callContext) {
	if !requireGuardian(w, c) {
		return
	}
	student := qualify(c.tenant.Name, r.PathValue("username"))
	var payload map[string]any
	err := a.store.view(func(d *database) error {
		if !slices.Contains(d.childrenOf(c.tenant.Name, c.identity.Username), student) {
			return ErrNotFound
		}
		payload = map[string]any{"username": student, "displayName": d.studentName(c.tenant.Name, student),
			"grades": d.gradesOf(c.tenant.Name, student), "attendance": d.attendanceOf(c.tenant.Name, student),
			"scale": gradeScale}
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

// ---- política de contactos ----

type contactPolicy struct {
	Username    string   `json:"username"`
	DisplayName string   `json:"displayName"`
	Consent     bool     `json:"consent"`
	Allowed     []string `json:"allowed"`
}

// apiPolicyContacts publica, para cada menor, con quién puede chatear o llamar.
// Sirve de fuente para que el chat y la telefonía apliquen la restricción.
func (a *App) apiPolicyContacts(w http.ResponseWriter, r *http.Request, c *callContext) {
	if !requireSchool(w, c) {
		return
	}
	if !c.identity.isAdmin() {
		fail(w, ErrForbidden)
		return
	}
	minors := []contactPolicy{}
	seen := map[string]bool{}
	_ = a.store.view(func(d *database) error {
		for _, section := range d.Sections {
			if section.Tenant != c.tenant.Name {
				continue
			}
			for _, s := range section.Students {
				if seen[s.Username] || !d.isMinor(c.tenant.Name, s.Username) {
					continue
				}
				seen[s.Username] = true
				allowed := d.allowedContacts(c.tenant, s.Username)
				if allowed == nil {
					allowed = []string{}
				}
				minors = append(minors, contactPolicy{Username: s.Username, DisplayName: s.DisplayName,
					Consent: d.hasConsent(c.tenant.Name, s.Username), Allowed: allowed})
			}
		}
		return nil
	})
	slices.SortFunc(minors, func(x, y contactPolicy) int { return strings.Compare(x.Username, y.Username) })
	writeJSON(w, http.StatusOK, map[string]any{"minors": minors, "peerChat": c.tenant.MinorsPeerChat})
}

func (a *App) apiPolicyCanContact(w http.ResponseWriter, r *http.Request, c *callContext) {
	if !requireSchool(w, c) {
		return
	}
	if !c.identity.isAdmin() {
		fail(w, ErrForbidden)
		return
	}
	from, to := qualify(c.tenant.Name, r.URL.Query().Get("from")), qualify(c.tenant.Name, r.URL.Query().Get("to"))
	if !usernamePattern.MatchString(from) || !usernamePattern.MatchString(to) {
		fail(w, inputError("Indica los usuarios «from» y «to»."))
		return
	}
	var allowed bool
	var reason string
	_ = a.store.view(func(d *database) error {
		allowed, reason = d.canContact(c.tenant, from, to)
		return nil
	})
	writeJSON(w, http.StatusOK, map[string]any{"allowed": allowed, "reason": reason})
}
