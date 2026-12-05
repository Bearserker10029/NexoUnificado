'use strict';

const $ = (id) => document.getElementById(id);

function element(tag, text, className) {
  const node = document.createElement(tag);
  if (text) node.textContent = text;
  if (className) node.className = className;
  return node;
}

function say(text) {
  $('message').textContent = text;
  $('message').hidden = !text;
  if (text) $('message').scrollIntoView({ block: 'nearest' });
}

async function api(path, options = {}) {
  options.headers = { 'X-Nexo-Training': '1' };
  if (options.json) {
    options.headers['Content-Type'] = 'application/json';
    options.body = JSON.stringify(options.json);
  }
  options.credentials = 'same-origin';
  const response = await fetch(path, options);
  const body = await response.json().catch(() => null);
  if (!response.ok || !body) {
    if (response.status === 413) throw new Error('El archivo supera el tamaño máximo.');
    throw new Error((body && body.error) || 'No se pudo completar la operación. Recarga la página.');
  }
  return body;
}

function button(label, action) {
  const node = element('button', label, 'btn');
  node.type = 'button';
  node.addEventListener('click', async () => {
    node.disabled = true;
    try { await action(); } catch (error) { say(error.message); }
    node.disabled = false;
  });
  return node;
}

async function toggleReport(course, list) {
  if (!list.hidden) { list.hidden = true; return; }
  const { rows, hasExam } = await api(`api/courses/${course.id}/report`);
  list.replaceChildren(...rows.map((row) => {
    const when = row.completedAt ? ` el ${new Date(row.completedAt).toLocaleDateString('es-PE')}` : '';
    const exam = hasExam && row.attempts ? ` · nota ${row.score} · intentos ${row.attempts}` : '';
    const lessons = row.lessonsTotal > 1 ? ` · lecciones ${row.lessonsDone} de ${row.lessonsTotal}` : '';
    const item = element('li', `${row.displayName} (${row.username}): ${row.status}${when}${lessons}${exam} `);
    if (hasExam && row.attempts && !row.completedAt) {
      item.append(button('Reiniciar intentos', async () => {
        await api(`api/courses/${course.id}/attempts/${encodeURIComponent(row.username)}`, { method: 'DELETE' });
        list.hidden = true;
        await toggleReport(course, list);
      }));
    }
    return item;
  }));
  if (!rows.length) list.append(element('li', 'Todavía no hay personas registradas para esta capacitación.'));
  list.hidden = false;
}

function courseView(course, canManage) {
  const node = element('article', '', 'course');
  node.append(element('h3', course.title));
  const audience = course.areas.length ? `Áreas: ${course.areas.join(', ')}` : 'Toda la empresa';
  const due = course.dueDate ? ` · Fecha límite: ${course.dueDate.split('-').reverse().join('/')}` : '';
  node.append(element('p', audience + due, 'muted'));
  if (course.description) node.append(element('p', course.description));
  node.append(element('span', course.completed ? 'Completada' : course.opened ? 'En curso' : 'Pendiente',
    `chip ${course.completed ? 'ok' : 'warn'}`));
  if (course.hasExam && course.attempts) node.append(' ', element('span', `Mejor nota: ${course.score}`, 'chip'));
  if (canManage) node.append(' ', element('span', `${course.done} de ${course.people} completaron`, 'chip'));

  const lessons = element('ol', '', 'lessons');
  if (course.lessons.length === 1) lessons.classList.add('single');
  lessons.append(...course.lessons.map((lesson, index) => lessonView(course, lesson, index, canManage)));
  node.append(lessons);

  const actions = element('div', '', 'actions');
  const panel = element('div', '', 'panel');
  if (course.hasExam && !course.completed) {
    if (course.examReady) actions.append(button('Rendir examen', () => takeExam(course, panel)));
    else node.append(element('p', 'El examen se habilita al terminar las lecciones.', 'muted'));
  }
  node.append(actions, panel);

  if (canManage) {
    actions.append(button('Añadir lección', () => addLesson(course, panel)));
    actions.append(button(course.hasExam ? 'Editar examen' : 'Añadir examen', () => editExam(course, panel)));
    const report = element('ul', '', 'report');
    report.hidden = true;
    const download = element('a', 'Descargar CSV', 'btn');
    download.href = `api/report.csv?course=${course.id}`;
    download.download = '';
    actions.append(
      button('Ver avance', () => toggleReport(course, report)),
      download,
      button('Eliminar', async () => {
        if (!window.confirm(`¿Eliminar "${course.title}" y su registro de avance? No se puede deshacer.`)) return;
        await api(`api/courses/${course.id}`, { method: 'DELETE' });
        await load();
      }),
    );
    node.append(report);
  }
  return node;
}

function field(label, control) {
  const node = element('label', label, 'field');
  node.append(control);
  return node;
}

function input(type, value) {
  const node = document.createElement(type === 'textarea' ? 'textarea' : 'input');
  if (type === 'textarea') node.rows = 4;
  else node.type = type;
  node.value = value;
  return node;
}

// No redibuja mientras hay un formulario abierto: se perderían las respuestas.
function refresh() {
  if (!document.querySelector('.panel form')) load();
}

function lessonView(course, lesson, index, canManage) {
  const single = course.lessons.length === 1;
  const item = element('li', '', 'lesson');
  if (!single) {
    const state = lesson.done ? ' ✓' : lesson.locked ? ' 🔒' : '';
    item.append(element('strong', `${index + 1}. ${lesson.title}${state}`));
  }
  const actions = element('div', '', 'actions');
  if (!lesson.locked || canManage) {
    if (lesson.text) item.append(element('p', lesson.text));
    if (lesson.hasMaterial) {
      const open = element('a', lesson.isLink ? 'Abrir enlace' : `Abrir ${lesson.fileName}`, 'btn primary');
      open.href = `material/${course.id}/${lesson.id}`;
      open.target = '_blank';
      open.rel = 'noopener';
      // Al volver de la pestaña del material se actualiza el estado.
      open.addEventListener('click', () => window.addEventListener('focus', refresh, { once: true }));
      actions.append(open);
    }
  }
  // Con una sola lección y examen, aprobarlo es lo que completa.
  if (!lesson.locked && !lesson.done && !(single && course.hasExam)) {
    actions.append(button(single ? 'Marcar como completada' : 'Marcar lección como terminada', async () => {
      await api(`api/courses/${course.id}/lessons/${lesson.id}/done`, { method: 'POST' });
      say('');
      await load();
    }));
  }
  if (canManage && lesson.id !== 'main') {
    const path = `api/courses/${course.id}/lessons/${lesson.id}`;
    if (index > 1) {
      actions.append(button('Subir', async () => {
        await api(`${path}/up`, { method: 'POST' });
        await load();
      }));
    }
    actions.append(button('Eliminar lección', async () => {
      if (!window.confirm(`¿Eliminar la lección "${lesson.title}"? No se puede deshacer.`)) return;
      await api(path, { method: 'DELETE' });
      await load();
    }));
  }
  item.append(actions);
  return item;
}

function addLesson(course, panel) {
  if (panel.childElementCount) { panel.replaceChildren(); return; }
  const form = element('form', '', 'exam');
  const title = input('text', '');
  title.name = 'title';
  title.maxLength = 150;
  title.required = true;
  const text = input('textarea', '');
  text.name = 'text';
  text.maxLength = 3000;
  const file = document.createElement('input');
  file.type = 'file';
  file.name = 'file';
  file.accept = $('create-form').elements.file.accept;
  const link = input('url', '');
  link.name = 'link';
  link.placeholder = 'https://…';
  const grid = element('div', '', 'form-grid');
  grid.append(field('Archivo (opcional)', file), field('o enlace (opcional)', link));
  const save = element('button', 'Añadir al final', 'btn primary');
  save.type = 'submit';
  form.append(field('Título de la lección', title), field('Texto', text), grid, save);
  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    save.disabled = true;
    say('Guardando…');
    try {
      await api(`api/courses/${course.id}/lessons`, { method: 'POST', body: new FormData(form) });
      await load();
      say('Lección añadida.');
    } catch (error) {
      say(error.message);
      save.disabled = false;
    }
  });
  panel.replaceChildren(form);
}

function clock(seconds) {
  return `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, '0')}`;
}

async function takeExam(course, panel) {
  if (panel.childElementCount) { panel.replaceChildren(); return; }
  showExam(course, panel, await api(`api/courses/${course.id}/exam`));
}

function showExam(course, panel, exam) {
  say('');
  const exhausted = exam.maxAttempts && exam.attempts >= exam.maxAttempts;
  if (exhausted && !exam.running) {
    say('No te quedan intentos; pide a tu administrador que los reinicie.');
    return;
  }
  const attempt = exam.attempts + (exam.running ? 0 : 1);
  const limit = exam.maxAttempts ? ` · Intento ${attempt} de ${exam.maxAttempts}` : '';
  const rules = element('p', `Apruebas con ${exam.passScore} de 100${limit}`, 'muted');
  if (!exam.questions) {
    const intro = element('div', '', 'exam');
    intro.append(rules, element('p', `${exam.count} preguntas · ${exam.timeLimit} minutos. El intento se descuenta al comenzar y el tiempo sigue corriendo aunque cierres la página.`),
      button('Comenzar examen', async () => {
        showExam(course, panel, await api(`api/courses/${course.id}/exam/start`, { method: 'POST' }));
      }));
    panel.replaceChildren(intro);
    return;
  }
  const form = element('form', '', 'exam');
  const timer = element('div', '', 'timer');
  timer.setAttribute('role', 'timer');
  timer.hidden = !exam.running;
  form.append(timer, rules);
  exam.questions.forEach((question, number) => {
    const group = element('fieldset');
    group.append(element('legend', `${number + 1}. ${question.text}`));
    if (question.multiple) group.append(element('p', 'Marca todas las correctas.', 'muted'));
    question.options.forEach((option, index) => {
      const choice = input(question.multiple ? 'checkbox' : 'radio', String(index));
      choice.name = `${course.id}-${number}`;
      const label = element('label', '', 'choice');
      label.append(choice, ` ${option}`);
      group.append(label);
    });
    form.append(group);
  });
  const send = element('button', 'Enviar respuestas', 'btn primary');
  send.type = 'submit';
  form.append(send);

  let ticking = null;
  let sending = false;
  const submit = async (timeUp) => {
    const answers = [...form.querySelectorAll('fieldset')]
      .map((group) => [...group.querySelectorAll('input:checked')].map((choice) => Number(choice.value)));
    if (!timeUp && answers.some((answer) => !answer.length)) { say('Responde todas las preguntas.'); return; }
    if (sending) return;
    sending = true;
    send.disabled = true;
    try {
      const result = await api(`api/courses/${course.id}/exam`, { method: 'POST', json: { version: exam.version, answers } });
      clearInterval(ticking);
      const left = result.attemptsLeft < 0 ? '' : ` Te quedan ${result.attemptsLeft} intentos.`;
      const prefix = timeUp ? 'Se acabó el tiempo. ' : '';
      await load();
      say(prefix + (result.passed ? `¡Aprobaste "${course.title}" con ${result.score} de 100!`
        : `Obtuviste ${result.score} de 100; se aprueba con ${result.passScore}.${left}`));
    } catch (error) {
      if (timeUp) { clearInterval(ticking); await load(); }
      say(error.message);
      sending = false;
      send.disabled = false;
    }
  };
  form.addEventListener('submit', (event) => { event.preventDefault(); submit(false); });
  panel.replaceChildren(form);

  if (exam.running) {
    // El servidor manda: este reloj solo muestra lo que queda y envía al llegar a cero.
    const end = Date.now() + exam.secondsLeft * 1000;
    const tick = () => {
      if (!form.isConnected) { clearInterval(ticking); return; }
      const seconds = Math.max(0, Math.ceil((end - Date.now()) / 1000));
      timer.textContent = `Tiempo restante: ${clock(seconds)}`;
      timer.classList.toggle('low', seconds <= 60);
      if (!seconds) { clearInterval(ticking); submit(true); }
    };
    ticking = setInterval(tick, 500);
    tick();
  }
}

// Cada opción va en una línea; las correctas empiezan con "*".
function questionEditor(question) {
  const group = element('fieldset');
  const text = input('text', question ? question.text : '');
  text.maxLength = 500;
  const options = input('textarea', question
    ? question.options.map((option, i) => (question.correct.includes(i) ? `*${option}` : option)).join('\n') : '');
  options.placeholder = '*Respuesta correcta\nOtra opción\nOtra opción';
  group.append(field('Pregunta', text), field('Opciones, una por línea (pon * delante de las correctas)', options),
    button('Quitar pregunta', () => group.remove()));
  group.read = () => {
    const lines = options.value.split('\n').map((line) => line.trim()).filter(Boolean);
    return {
      text: text.value,
      options: lines.map((line) => line.replace(/^\*\s*/, '')),
      correct: lines.flatMap((line, i) => (line.startsWith('*') ? [i] : [])),
    };
  };
  return group;
}

async function editExam(course, panel) {
  if (panel.childElementCount) { panel.replaceChildren(); return; }
  const { exam } = await api(`api/courses/${course.id}/exam/editor`);
  say('');
  const form = element('form', '', 'exam');
  const passScore = input('number', exam ? exam.passScore : 70);
  const maxAttempts = input('number', exam ? exam.maxAttempts : 3);
  const timeLimit = input('number', exam ? exam.timeLimit : 0);
  const grid = element('div', '', 'form-grid');
  grid.append(field('Nota mínima (1 a 100)', passScore), field('Intentos (0 = sin límite)', maxAttempts),
    field('Temporizador en minutos (0 = sin límite)', timeLimit));
  const questions = element('div', '', 'stack');
  questions.append(...(exam ? exam.questions : [null]).map(questionEditor));
  const actions = element('div', '', 'actions');
  const save = element('button', 'Guardar examen', 'btn primary');
  save.type = 'submit';
  actions.append(save, button('Añadir pregunta', () => questions.append(questionEditor(null))));
  if (exam) {
    actions.append(button('Quitar examen', async () => {
      if (!window.confirm('¿Quitar el examen? Se borran las notas e intentos. No se puede deshacer.')) return;
      await api(`api/courses/${course.id}/exam`, { method: 'DELETE' });
      await load();
    }));
  }
  const warning = exam
    ? 'Al guardar cambios se borran notas, intentos y completadas: todos deben rendirlo de nuevo.'
    : 'Quien ya completó esta capacitación tendrá que aprobar el examen.';
  form.append(grid, questions, element('p', warning, 'muted'), actions);
  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    if (!window.confirm(`${warning} ¿Guardar?`)) return;
    save.disabled = true;
    try {
      await api(`api/courses/${course.id}/exam`, {
        method: 'PUT',
        json: {
          passScore: Number(passScore.value),
          maxAttempts: Number(maxAttempts.value),
          timeLimit: Number(timeLimit.value),
          questions: [...questions.children].map((group) => group.read()),
        },
      });
      await load();
      say('Examen guardado.');
    } catch (error) {
      say(error.message);
      save.disabled = false;
    }
  });
  panel.replaceChildren(form);
}

async function load() {
  try {
    const data = await api('api/courses');
    const { canManage } = data.user;
    $('user-name').textContent = data.user.displayName;
    $('tenant-chip').textContent = data.user.tenant.toUpperCase();
    $('user-box').hidden = false;
    $('create-card').hidden = !canManage;
    $('manager-note').hidden = !canManage;
    $('report-all').hidden = !canManage;
    $('list-card').hidden = false;
    if (canManage) {
      $('max-size').textContent = `Máximo ${data.maxUploadMB} MB.`;
      $('area-hint').textContent = data.areas.length ? `Áreas conocidas: ${data.areas.join(', ')}` : '';
    }
    $('courses').replaceChildren(...data.courses.map((course) => courseView(course, canManage)));
    if (!data.courses.length) $('courses').append(element('p', 'No hay capacitaciones publicadas.', 'muted'));
  } catch (error) {
    say(error.message);
  }
}

$('create-form').addEventListener('submit', async (event) => {
  event.preventDefault();
  const form = event.target;
  const submit = form.querySelector('button[type=submit]');
  submit.disabled = true;
  say('Publicando…');
  try {
    await api('api/courses', { method: 'POST', body: new FormData(form) });
    form.reset();
    say('Capacitación publicada.');
    await load();
  } catch (error) {
    say(error.message);
  }
  submit.disabled = false;
});

load();
