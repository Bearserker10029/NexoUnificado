'use strict';

// ---- utilidades ----
function h(tag, props, ...kids) {
  const el = document.createElement(tag);
  for (const [key, value] of Object.entries(props || {})) {
    if (value === undefined || value === null || value === false) continue;
    if (key.startsWith('on')) el.addEventListener(key.slice(2), value);
    else if (key === 'class') el.className = value;
    else if (key === 'value') el.value = value;
    else el.setAttribute(key, value === true ? '' : value);
  }
  for (const kid of kids.flat()) {
    if (kid === null || kid === undefined || kid === false) continue;
    el.append(kid.nodeType ? kid : document.createTextNode(String(kid)));
  }
  return el;
}

async function api(method, path, body, raw) {
  const headers = { 'X-Nexo-Education': '1' };
  let payload;
  if (raw !== undefined) { headers['Content-Type'] = 'text/csv'; payload = raw; }
  else if (body !== undefined) { headers['Content-Type'] = 'application/json'; payload = JSON.stringify(body); }
  const response = await fetch(path, { method, headers, body: payload, credentials: 'same-origin' });
  if (response.status === 204) return null;
  const data = await response.json().catch(() => ({}));
  if (!response.ok) {
    const error = new Error(data.error || 'No se pudo completar la operación.');
    error.status = response.status;
    error.code = data.code;
    throw error;
  }
  return data;
}

const state = { me: null, tab: 'cursos', section: null, sectionTab: 'alumnos' };
const view = document.getElementById('view');
const message = document.getElementById('message');
let messageTimer;

function say(text, isError) {
  message.textContent = text;
  message.className = 'card' + (isError ? ' notice' : '');
  message.hidden = false;
  clearTimeout(messageTimer);
  messageTimer = setTimeout(() => { message.hidden = true; }, 7000);
}

async function run(action) {
  try { await action(); }
  catch (error) {
    if (error.code === 'consent') { renderConsent(); return; }
    say(error.message, true);
  }
}

const when = (iso) => (iso && !iso.startsWith('0001') ? new Date(iso).toLocaleString('es-PE', { dateStyle: 'medium', timeStyle: 'short' }) : '');
const num = (value) => (value === null || value === undefined ? '—' : String(value));
const field = (label, input, wide) => h('label', { class: 'field' + (wide ? ' wide' : '') }, label, input);

function form(fields, submitLabel, onSubmit) {
  const element = h('form', { class: 'form-grid' }, fields,
    h('div', { class: 'wide' }, h('button', { class: 'btn primary', type: 'submit' }, submitLabel)));
  element.addEventListener('submit', (event) => {
    event.preventDefault();
    run(async () => { await onSubmit(new FormData(element)); element.reset(); });
  });
  return element;
}

function csvLink(path, label) { return h('a', { class: 'btn', href: path, download: '' }, label); }

// ---- arranque ----
async function start() {
  try { state.me = await api('GET', 'api/me'); }
  catch (error) {
    view.replaceChildren(h('section', { class: 'card login' }, h('h2', null, 'Inicia sesión'),
      h('p', null, error.message)));
    return;
  }
  document.getElementById('institution').textContent = state.me.institution;
  document.getElementById('user-name').textContent = state.me.displayName;
  const roles = state.me.roles;
  document.getElementById('role-chip').textContent =
    roles.admin ? 'Administración' : roles.teacher ? 'Docente' : roles.guardian ? 'Apoderado' : 'Alumno';
  document.getElementById('user-box').hidden = false;
  if (state.me.consentPending) { renderConsent(); return; }
  render();
}

function renderConsent() {
  document.getElementById('nav').hidden = true;
  view.replaceChildren(h('section', { class: 'card notice' }, h('h2', null, 'Falta el consentimiento de tu apoderado'),
    h('p', null, 'Por ser menor de edad, tu apoderado debe autorizar el uso del aula desde su propia cuenta. ' +
      'Pídele que entre a esta página y confirme. Cuando lo haga, podrás ver tus cursos.')));
}

function tabs() {
  const roles = state.me.roles, items = [['cursos', 'Cursos']];
  if (roles.student && !roles.teacher && !roles.admin) items.push(['notas', 'Mis notas'], ['asistencia', 'Mi asistencia']);
  if (roles.guardian) items.push(['hijos', 'Mis hijos']);
  if (roles.admin && state.me.kind === 'colegio') items.push(['contactos', 'Contactos de menores']);
  const nav = document.getElementById('nav');
  nav.replaceChildren(...items.map(([id, label]) => h('button', {
    class: 'btn', type: 'button', 'aria-current': state.tab === id && !state.section ? 'page' : null,
    onclick: () => { state.tab = id; state.section = null; render(); },
  }, label)));
  nav.hidden = items.length < 2;
}

function render() {
  tabs();
  run(async () => {
    if (state.section) return renderSection();
    const screens = { cursos: renderCourses, notas: renderMyGrades, asistencia: renderMyAttendance,
      hijos: renderChildren, contactos: renderContacts };
    return screens[state.tab]();
  });
}

// ---- cursos ----
async function renderCourses() {
  const { courses } = await api('GET', 'api/courses');
  const canTeach = state.me.roles.admin || state.me.roles.teacher;
  const nodes = [];
  if (canTeach) {
    nodes.push(h('section', { class: 'card' }, h('h2', null, 'Nuevo curso'),
      form([field('Nombre', h('input', { name: 'name', maxlength: 120, required: true })),
        field('Código (opcional)', h('input', { name: 'code', maxlength: 30 })),
        field('Descripción', h('textarea', { name: 'description', maxlength: 2000, rows: 2 }), true)],
      'Crear curso', async (data) => {
        await api('POST', 'api/courses', Object.fromEntries(data));
        say('Curso creado.'); render();
      })));
  }
  if (!courses.length) nodes.push(h('p', { class: 'card empty' }, canTeach ? 'Todavía no hay cursos.' : 'Aún no estás matriculado en ningún curso.'));
  for (const course of courses) nodes.push(courseCard(course));
  view.replaceChildren(...nodes);
}

function courseCard(course) {
  const roles = state.me.roles, staff = course.canManage;
  const lessons = course.lessons.map((lesson) => h('li', { class: 'lesson' },
    h('strong', null, lesson.title), lesson.link ? h('span', null, ' · ', h('a', { href: lesson.link, target: '_blank', rel: 'noopener noreferrer' }, 'Abrir enlace')) : null,
    lesson.body ? h('p', null, lesson.body) : null,
    h('div', { class: 'actions' },
      staff ? h('span', { class: 'chip' }, lesson.doneCount + ' terminaron') : null,
      !staff ? h('button', { class: 'btn' + (lesson.done ? ' ok' : ''), type: 'button',
        onclick: () => run(async () => { await api('POST', `api/courses/${course.id}/lessons/${lesson.id}/done`); render(); }) },
      lesson.done ? 'Terminada ✓' : 'Marcar como terminada') : null,
      staff ? h('button', { class: 'btn ghost', type: 'button', onclick: () => run(async () => {
        await api('DELETE', `api/courses/${course.id}/lessons/${lesson.id}`); render(); }) }, 'Quitar') : null)));
  const sections = course.sections.map((section) => h('button', { class: 'btn', type: 'button',
    onclick: () => { state.section = section; state.sectionTab = roles.student && !section.canManage ? 'tareas' : 'alumnos'; render(); } },
  `${section.name} · ${section.studentCount} alumnos`));
  const extra = [];
  if (staff) {
    extra.push(h('details', { class: 'mt' }, h('summary', null, 'Agregar sección'),
      form([field('Nombre de la sección', h('input', { name: 'name', maxlength: 60, required: true })),
        roles.admin ? field('Docentes (usuarios separados por coma)', h('input', { name: 'teachers' })) : null],
      'Crear sección', async (data) => {
        const teachers = String(data.get('teachers') || '').split(',').map((s) => s.trim()).filter(Boolean);
        await api('POST', `api/courses/${course.id}/sections`, { name: data.get('name'), teachers });
        say('Sección creada.'); render();
      })));
    extra.push(h('details', null, h('summary', null, 'Agregar lección a la capacitación del curso'),
      form([field('Título', h('input', { name: 'title', maxlength: 150, required: true })),
        field('Enlace (opcional)', h('input', { name: 'link', type: 'url', maxlength: 500 })),
        field('Contenido', h('textarea', { name: 'body', maxlength: 8000, rows: 3 }), true)],
      'Publicar lección', async (data) => {
        await api('POST', `api/courses/${course.id}/lessons`, Object.fromEntries(data));
        say('Lección publicada.'); render();
      })));
    extra.push(h('div', { class: 'actions' }, h('button', { class: 'btn danger', type: 'button', onclick: () => {
      if (confirm(`¿Eliminar «${course.name}» con sus secciones, tareas, notas y asistencia? No se puede deshacer.`)) {
        run(async () => { await api('DELETE', `api/courses/${course.id}`); render(); });
      }
    } }, 'Eliminar curso')));
  }
  return h('section', { class: 'card' },
    h('h2', null, course.name, course.code ? h('span', { class: 'muted' }, ' · ' + course.code) : null),
    course.description ? h('p', null, course.description) : null,
    h('div', { class: 'actions' }, sections.length ? sections : h('span', { class: 'muted' }, 'Sin secciones')),
    course.lessons.length ? h('div', { class: 'item' }, h('h3', null, 'Capacitación del curso'), h('ul', { class: 'lessons' }, lessons)) : null,
    extra);
}

// ---- sección ----
async function renderSection() {
  const section = state.section;
  const detail = await api('GET', `api/sections/${section.id}`);
  const staff = section.canManage;
  const names = staff ? [['alumnos', 'Alumnos'], ['tareas', 'Tareas'], ['notas', 'Notas'], ['asistencia', 'Asistencia']] : [['tareas', 'Tareas']];
  const bar = h('div', { class: 'tabs' }, h('button', { class: 'btn ghost', type: 'button',
    onclick: () => { state.section = null; render(); } }, '← Cursos'),
  names.map(([id, label]) => h('button', { class: 'btn', type: 'button', 'aria-current': state.sectionTab === id ? 'page' : null,
    onclick: () => { state.sectionTab = id; render(); } }, label)));
  const body = h('div', { class: 'stack' });
  view.replaceChildren(h('section', { class: 'card' }, h('h2', null, `${detail.course} · Sección ${section.name}`),
    h('p', { class: 'muted' }, 'Docentes: ' + (section.teachers.join(', ') || 'sin asignar')), bar), body);
  const tab = { alumnos: sectionStudents, tareas: sectionAssignments, notas: sectionGrades, asistencia: sectionAttendance }[state.sectionTab];
  await tab(body, detail);
}

async function sectionStudents(body, detail) {
  const school = state.me.kind === 'colegio', id = state.section.id;
  const issuesBox = h('ul', { class: 'issues', hidden: true });
  const file = h('input', { type: 'file', accept: '.csv,text/csv' });
  file.addEventListener('change', () => run(async () => {
    if (!file.files[0]) return;
    const result = await api('POST', `api/sections/${id}/students/csv`, undefined, await file.files[0].text());
    say(`${result.added} alumnos agregados, ${result.updated} actualizados` + (result.issues.length ? `; ${result.issues.length} filas con observaciones.` : '.'));
    if (result.issues.length) {
      issuesBox.replaceChildren(...result.issues.map((i) => h('li', null, `Línea ${i.line}: ${i.message}`)));
      issuesBox.hidden = false;
    }
    const fresh = await api('GET', `api/sections/${id}`);
    fillTable(fresh.students);
  }));
  const table = h('tbody');
  const title = h('h2', null, `Alumnos (${detail.students.length})`);
  const fillTable = (students) => { title.textContent = `Alumnos (${students.length})`; table.replaceChildren(...students.map((s) => h('tr', null,
    h('td', { class: 'person' }, h('strong', null, s.displayName), h('small', null, s.username)),
    school ? h('td', null, s.minor ? 'Menor' : 'Mayor') : null,
    school ? h('td', null, s.guardians && s.guardians.length ? s.guardians.join(', ') : '—') : null,
    school ? h('td', null, s.minor ? h('span', { class: 'chip ' + (s.consent ? 'ok' : 'warn') }, s.consent ? 'Con consentimiento' : 'Pendiente') : '—') : null,
    h('td', null, h('button', { class: 'btn ghost', type: 'button', onclick: () => { if (confirm(`¿Retirar a ${s.displayName}? Se borran sus entregas y su asistencia.`)) {
      run(async () => { await api('DELETE', `api/sections/${id}/students/${s.username}`); const f = await api('GET', `api/sections/${id}`); fillTable(f.students); }); } } }, 'Retirar'))))); };
  fillTable(detail.students);
  const columns = ['Alumno', school ? 'Edad' : null, school ? 'Apoderados' : null, school ? 'Consentimiento' : null, ''].filter((c) => c !== null);
  body.replaceChildren(
    h('section', { class: 'card' }, h('h2', null, 'Cargar alumnos'),
      h('p', { class: 'hint' }, 'CSV con las columnas usuario y nombre (el usuario puede llevar o no el prefijo de la institución: ana o ' + state.me.tenant + '.ana)' + (school ? ', y opcionalmente menor (sí/no) y apoderado (usuarios separados por |)' : ', y opcionalmente menor (sí/no)') + '. Se acepta coma o punto y coma.'),
      field('Archivo CSV', file), issuesBox,
      h('details', { class: 'mt' }, h('summary', null, 'Agregar un alumno'),
        form([field('Usuario', h('input', { name: 'username', required: true })), field('Nombre', h('input', { name: 'displayName', required: true })),
          school ? field('Usuario del apoderado', h('input', { name: 'guardian' })) : null],
        'Agregar', async (data) => {
          const payload = Object.fromEntries(data);
          if (!payload.guardian) delete payload.guardian;
          await api('POST', `api/sections/${id}/students`, payload);
          const f = await api('GET', `api/sections/${id}`); fillTable(f.students); say('Alumno agregado.');
        }))),
    h('section', { class: 'card' }, title,
      h('div', { class: 'table-wrap' }, h('table', null, h('thead', null, h('tr', null, columns.map((c) => h('th', null, c)))), table))));
}

async function sectionAssignments(body) {
  const section = state.section, staff = section.canManage;
  const { assignments } = await api('GET', `api/sections/${section.id}/assignments`);
  const nodes = [];
  if (staff) {
    nodes.push(h('section', { class: 'card' }, h('h2', null, 'Nueva tarea'),
      form([field('Título', h('input', { name: 'title', maxlength: 150, required: true })),
        field('Fecha límite', h('input', { name: 'dueAt', type: 'datetime-local' })),
        field('Puntaje máximo', h('input', { name: 'maxScore', type: 'number', min: 1, step: 'any', value: 20 })),
        field('Peso en el promedio', h('input', { name: 'weight', type: 'number', min: 0.1, step: 'any', value: 1 })),
        field('Indicaciones', h('textarea', { name: 'description', maxlength: 4000, rows: 3 }), true)],
      'Publicar tarea', async (data) => {
        const payload = Object.fromEntries(data);
        payload.maxScore = Number(payload.maxScore); payload.weight = Number(payload.weight);
        await api('POST', `api/sections/${section.id}/assignments`, payload); say('Tarea publicada.'); render();
      })));
  }
  if (!assignments.length) nodes.push(h('p', { class: 'card empty' }, 'No hay tareas todavía.'));
  for (const a of assignments) nodes.push(staff ? staffAssignment(a) : studentAssignment(a));
  body.replaceChildren(...nodes);
}

function assignmentHeader(a) {
  return [h('h3', null, a.title), h('p', { class: 'muted' }, `Máximo ${a.maxScore} · peso ${a.weight}` + (a.dueAt && !a.dueAt.startsWith('0001') ? ` · vence ${when(a.dueAt)}` : '')),
    a.description ? h('p', null, a.description) : null];
}

function staffAssignment(a) {
  const holder = h('div');
  return h('section', { class: 'card' }, assignmentHeader(a),
    h('div', { class: 'actions' }, h('span', { class: 'chip' }, `${a.submitted} de ${a.total} entregaron`), h('span', { class: 'chip' }, `${a.graded} calificadas`),
      h('button', { class: 'btn', type: 'button', onclick: () => run(async () => {
        const data = await api('GET', `api/assignments/${a.id}/submissions`);
        holder.replaceChildren(gradingTable(a, data.rows));
      }) }, 'Ver entregas'),
      h('button', { class: 'btn ghost', type: 'button', onclick: () => { if (confirm('¿Eliminar la tarea y sus entregas?')) run(async () => { await api('DELETE', `api/assignments/${a.id}`); render(); }); } }, 'Eliminar')),
    holder);
}

function gradingTable(a, rows) {
  const body = rows.map(({ student, submission }) => {
    const score = h('input', { class: 'score', type: 'number', min: 0, max: a.maxScore, step: 'any', value: submission && submission.score !== undefined ? submission.score : '' });
    const feedback = h('input', { maxlength: 2000, placeholder: 'Comentario', value: submission ? submission.feedback || '' : '' });
    return h('tr', null,
      h('td', { class: 'person' }, h('strong', null, student.displayName), h('small', null, student.username)),
      h('td', null, submission && submission.submittedAt && !submission.submittedAt.startsWith('0001') ? [when(submission.submittedAt), submission.late ? h('span', { class: 'chip warn' }, 'Tardía') : null] : h('span', { class: 'muted' }, 'Sin entrega')),
      h('td', null, submission && submission.text ? submission.text : '', submission && submission.link ? h('div', null, h('a', { href: submission.link, target: '_blank', rel: 'noopener noreferrer' }, 'Enlace')) : null),
      h('td', null, score), h('td', null, feedback),
      h('td', null, h('button', { class: 'btn primary', type: 'button', onclick: () => run(async () => {
        await api('PUT', `api/assignments/${a.id}/submissions/${student.username}/grade`, { score: Number(score.value), feedback: feedback.value });
        say('Nota guardada.');
      }) }, 'Guardar')));
  });
  return h('div', { class: 'table-wrap mt' }, h('table', null, h('thead', null, h('tr', null, ['Alumno', 'Entrega', 'Respuesta', `Nota /${a.maxScore}`, 'Comentario', ''].map((c) => h('th', null, c)))), h('tbody', null, body)));
}

function studentAssignment(a) {
  const sub = a.submission, graded = sub && sub.score !== undefined && sub.score !== null;
  const text = h('textarea', { rows: 3, maxlength: 8000, placeholder: 'Tu respuesta', disabled: graded }, sub ? sub.text || '' : '');
  const link = h('input', { type: 'url', maxlength: 500, placeholder: 'Enlace a tu trabajo (opcional)', value: sub ? sub.link || '' : '', disabled: graded });
  return h('section', { class: 'card' }, assignmentHeader(a),
    a.overdue ? h('p', null, h('span', { class: 'chip warn' }, 'Vencida sin entrega')) : null,
    graded ? h('p', null, h('span', { class: 'chip ok' }, `Nota: ${sub.score} / ${a.maxScore}`), sub.feedback ? ' ' + sub.feedback : '') : null,
    sub && sub.submittedAt && !sub.submittedAt.startsWith('0001') ? h('p', { class: 'muted' }, 'Entregada ' + when(sub.submittedAt) + (sub.late ? ' (fuera de plazo)' : '')) : null,
    text, link,
    graded ? null : h('div', { class: 'actions' }, h('button', { class: 'btn primary', type: 'button', onclick: () => run(async () => {
      await api('PUT', `api/assignments/${a.id}/submission`, { text: text.value, link: link.value }); say('Entrega guardada.'); render();
    }) }, sub ? 'Actualizar entrega' : 'Entregar')));
}

async function sectionGrades(body) {
  const id = state.section.id, data = await api('GET', `api/sections/${id}/grades`);
  const head = ['Alumno', ...data.assignments.map((a) => `${a.title} (/${a.maxScore})`), 'Promedio (0–20)'];
  body.replaceChildren(h('section', { class: 'card' }, h('div', { class: 'card-head' }, h('h2', null, 'Libreta de notas'),
    csvLink(`api/sections/${id}/libreta.csv`, 'Descargar CSV')),
  h('p', { class: 'hint' }, 'El promedio es ponderado y se lleva a escala 0–20; solo cuenta las tareas ya calificadas.'),
  h('div', { class: 'table-wrap' }, h('table', null, h('thead', null, h('tr', null, head.map((c) => h('th', null, c)))),
    h('tbody', null, data.rows.map((row) => h('tr', null, h('td', { class: 'person' }, h('strong', null, row.displayName), h('small', null, row.username)),
      row.scores.map((s) => h('td', { class: 'num' }, num(s))), h('td', { class: 'num' }, h('strong', null, num(row.average))))))))));
}

async function sectionAttendance(body) {
  const id = state.section.id;
  const [classesData, summary, detail] = await Promise.all([api('GET', `api/sections/${id}/classes`), api('GET', `api/sections/${id}/attendance`), api('GET', `api/sections/${id}`)]);
  const students = detail.students, statuses = classesData.statuses;
  const classes = classesData.classes.map((c) => {
    const selects = students.map((s) => ({ s, select: h('select', null, h('option', { value: '' }, '—'), statuses.map((st) => h('option', { value: st, selected: c.marks[s.username] === st ? true : null }, st))) }));
    return h('details', { class: 'item' }, h('summary', null, `${c.date}${c.topic ? ' · ' + c.topic : ''}`),
      h('div', { class: 'table-wrap mt' }, h('table', null, h('tbody', null, selects.map(({ s, select }) => h('tr', null, h('td', null, s.displayName), h('td', null, select)))))),
      h('div', { class: 'actions' }, h('button', { class: 'btn ok', type: 'button', onclick: () => run(async () => {
        const marks = {};
        for (const { s, select } of selects) if (select.value) marks[s.username] = select.value;
        await api('PUT', `api/classes/${c.id}/marks`, { marks }); say('Asistencia guardada.');
      }) }, 'Guardar asistencia'), h('button', { class: 'btn ghost', type: 'button', onclick: () => run(async () => {
        const all = Object.fromEntries(students.map((s) => [s.username, 'presente']));
        await api('PUT', `api/classes/${c.id}/marks`, { marks: all }); render();
      }) }, 'Marcar todos presentes')));
  });
  body.replaceChildren(
    h('section', { class: 'card' }, h('h2', null, 'Nueva clase'),
      form([field('Fecha', h('input', { name: 'date', type: 'date' })), field('Tema', h('input', { name: 'topic', maxlength: 150 }))], 'Registrar clase', async (data) => {
        await api('POST', `api/sections/${id}/classes`, Object.fromEntries(data)); say('Clase registrada.'); render();
      }), classes.length ? h('div', { class: 'mt' }, classes) : h('p', { class: 'empty' }, 'Aún no hay clases registradas.')),
    h('section', { class: 'card' }, h('div', { class: 'card-head' }, h('h2', null, 'Resumen de asistencia'), csvLink(`api/sections/${id}/attendance.csv`, 'Descargar CSV')),
      h('div', { class: 'table-wrap' }, h('table', null, h('thead', null, h('tr', null, ['Alumno', 'Presente', 'Tarde', 'Ausente', 'Justificado', 'Asistencia %'].map((c) => h('th', null, c)))),
        h('tbody', null, summary.rows.map((r) => h('tr', null, h('td', null, r.displayName), ['presente', 'tarde', 'ausente', 'justificado'].map((k) => h('td', { class: 'num' }, r.counts[k] || 0)), h('td', { class: 'num' }, h('strong', null, num(r.percent))))))))));
}

// ---- alumno ----
async function renderMyGrades() {
  const data = await api('GET', 'api/me/grades');
  view.replaceChildren(h('section', { class: 'card' }, h('div', { class: 'card-head' }, h('h2', null, 'Mis notas'), csvLink('api/me/libreta.csv', 'Descargar libreta')),
    data.grades.length ? data.grades.map(gradeBlock) : h('p', { class: 'empty' }, 'Todavía no tienes notas.')));
}

function gradeBlock(grade) {
  return h('div', { class: 'item' }, h('h3', null, `${grade.course} · ${grade.section}`),
    h('p', null, h('span', { class: 'chip brand' }, 'Promedio (0–20): ' + num(grade.average))),
    h('div', { class: 'table-wrap' }, h('table', null, h('thead', null, h('tr', null, ['Evaluación', 'Nota', 'Comentario'].map((c) => h('th', null, c)))),
      h('tbody', null, (grade.items || []).map((i) => h('tr', null, h('td', null, i.title), h('td', { class: 'num' }, `${num(i.score)} / ${i.maxScore}`), h('td', null, i.feedback || '')))))));
}

function attendanceBlock(item) {
  return h('div', { class: 'item' }, h('h3', null, `${item.course} · ${item.section}`),
    h('p', null, h('span', { class: 'chip brand' }, 'Asistencia: ' + (item.percent === null || item.percent === undefined ? '—' : item.percent + ' %'))),
    h('div', { class: 'table-wrap' }, h('table', null, h('thead', null, h('tr', null, ['Fecha', 'Tema', 'Estado'].map((c) => h('th', null, c)))),
      h('tbody', null, (item.classes || []).map((c) => h('tr', null, h('td', null, c.date), h('td', null, c.topic || ''), h('td', null, c.status || 'sin registrar')))))));
}

async function renderMyAttendance() {
  const data = await api('GET', 'api/me/attendance');
  view.replaceChildren(h('section', { class: 'card' }, h('h2', null, 'Mi asistencia'),
    data.attendance.length ? data.attendance.map(attendanceBlock) : h('p', { class: 'empty' }, 'Aún no hay clases registradas.')));
}

// ---- apoderado ----
async function renderChildren() {
  const { children } = await api('GET', 'api/guardian/children');
  const nodes = [h('section', { class: 'card' }, h('h2', null, 'Mis hijos'),
    h('p', { class: 'hint' }, 'Mientras no autorices, tu hijo o hija no puede usar el aula, el chat ni las llamadas. Puedes retirar tu consentimiento cuando quieras.'),
    children.length ? null : h('p', { class: 'empty' }, 'La institución aún no vinculó a tus hijos con tu cuenta.'))];
  for (const child of children) {
    const detail = h('div');
    nodes.push(h('section', { class: 'card' }, h('h3', null, child.displayName), h('p', { class: 'muted' }, child.username),
      h('div', { class: 'actions' }, h('span', { class: 'chip ' + (child.consent ? 'ok' : 'warn') }, child.consent ? 'Consentimiento otorgado' : 'Sin consentimiento'),
        h('button', { class: 'btn ' + (child.consent ? 'ghost' : 'primary'), type: 'button', onclick: () => run(async () => {
          await api('POST', 'api/guardian/consent', { student: child.username, granted: !child.consent }); render();
        }) }, child.consent ? 'Retirar consentimiento' : 'Autorizar'),
        h('button', { class: 'btn', type: 'button', onclick: () => run(async () => {
          const data = await api('GET', `api/guardian/children/${encodeURIComponent(child.username)}`);
          detail.replaceChildren(...data.grades.map(gradeBlock), ...data.attendance.map(attendanceBlock));
        }) }, 'Ver notas y asistencia')), detail));
  }
  view.replaceChildren(...nodes);
}

// ---- contactos de menores (administración de un colegio) ----
async function renderContacts() {
  const data = await api('GET', 'api/policy/contacts');
  view.replaceChildren(h('section', { class: 'card' }, h('h2', null, 'Con quién puede hablar cada menor'),
    h('p', { class: 'hint' }, 'Un menor solo puede chatear y llamar a sus docentes y apoderados' + (data.peerChat ? ' y a sus compañeros de sección' : '') + '. Sin consentimiento no puede contactar a nadie.'),
    data.minors.length ? h('div', { class: 'table-wrap' }, h('table', null, h('thead', null, h('tr', null, ['Menor', 'Consentimiento', 'Contactos permitidos'].map((c) => h('th', null, c)))),
      h('tbody', null, data.minors.map((m) => h('tr', null, h('td', { class: 'person' }, h('strong', null, m.displayName), h('small', null, m.username)),
        h('td', null, h('span', { class: 'chip ' + (m.consent ? 'ok' : 'warn') }, m.consent ? 'Sí' : 'Pendiente')), h('td', null, m.allowed.join(', ') || '—')))))) : h('p', { class: 'empty' }, 'No hay alumnos menores registrados.')));
}

start();
