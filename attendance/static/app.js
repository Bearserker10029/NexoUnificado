'use strict';

const state = {
  me: null,
  today: null,
  history: [],
  report: [],
  timeZone: undefined,
  timer: null,
  toastTimer: null,
};

const STATUS = {
  'sin-registro': { label: 'Sin registro', className: '' },
  'incompleto': { label: 'Incompleto', className: 'warn' },
  'trabajando': { label: 'Trabajando', className: 'ok' },
  'descanso': { label: 'En descanso', className: 'warn' },
  'finalizado': { label: 'Finalizado', className: 'brand' },
};

const $ = (id) => document.getElementById(id);

function pad(value) {
  return String(value).padStart(2, '0');
}

function localISO(date = new Date()) {
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}`;
}

function shiftDays(days) {
  const date = new Date();
  date.setDate(date.getDate() + days);
  return localISO(date);
}

function firstOfMonth() {
  const date = new Date();
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-01`;
}

function formatClock(seconds) {
  const total = Math.max(0, Math.floor(seconds));
  return `${pad(Math.floor(total / 3600))}:${pad(Math.floor((total % 3600) / 60))}:${pad(total % 60)}`;
}

function formatShort(seconds) {
  const total = Math.max(0, Math.floor(seconds));
  return `${Math.floor(total / 3600)}h ${Math.floor((total % 3600) / 60)}m`;
}

function formatTime(value) {
  if (!value) return '—';
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return '—';
  const options = { hour: '2-digit', minute: '2-digit' };
  if (state.timeZone) options.timeZone = state.timeZone;
  return date.toLocaleTimeString('es-PE', options);
}

function formatDate(value) {
  if (!value) return '—';
  const date = new Date(`${value}T12:00:00Z`);
  if (Number.isNaN(date.getTime())) return value;
  const text = date.toLocaleDateString('es-PE', {
    weekday: 'long',
    day: 'numeric',
    month: 'long',
    timeZone: 'UTC',
  });
  return text.charAt(0).toUpperCase() + text.slice(1);
}

function breakSeconds(record) {
  if (!record || !Array.isArray(record.breaks)) return 0;
  let total = 0;
  for (const item of record.breaks) {
    const start = new Date(item.startedAt).getTime();
    const end = item.endedAt ? new Date(item.endedAt).getTime() : Date.now();
    if (Number.isFinite(start) && Number.isFinite(end) && end > start) {
      total += (end - start) / 1000;
    }
  }
  return total;
}

function workedSeconds(record) {
  if (!record || !record.checkIn) return 0;
  const start = new Date(record.checkIn).getTime();
  const end = record.checkOut ? new Date(record.checkOut).getTime() : Date.now();
  if (!Number.isFinite(start) || !Number.isFinite(end)) return 0;
  return Math.max(0, (end - start) / 1000 - breakSeconds(record));
}

async function api(path, options = {}) {
  const headers = new Headers(options.headers || {});
  headers.set('Accept', 'application/json');
  if ((options.method || 'GET').toUpperCase() !== 'GET') {
    headers.set('X-Nexo-Attendance', '1');
  }
  const response = await fetch(path, {
    credentials: 'same-origin',
    ...options,
    headers,
  });
  let payload = null;
  try {
    payload = await response.json();
  } catch (_) {
    payload = null;
  }
  if (!response.ok) {
    const error = new Error((payload && payload.error) || 'No se pudo completar la operación.');
    error.status = response.status;
    throw error;
  }
  return payload;
}

function toast(message, isError = false) {
  const element = $('toast');
  element.textContent = message;
  element.classList.toggle('error', isError);
  element.hidden = false;
  window.clearTimeout(state.toastTimer);
  state.toastTimer = window.setTimeout(() => {
    element.hidden = true;
  }, 4200);
}

function showLogin() {
  $('login-view').hidden = false;
  $('app-view').hidden = true;
  $('user-box').hidden = true;
}

function showApp() {
  $('login-view').hidden = true;
  $('app-view').hidden = false;
  $('user-box').hidden = false;
  $('user-name').textContent = state.me.displayName || state.me.username;
  $('tenant-chip').textContent = state.me.tenant ? state.me.tenant.toUpperCase() : 'EMPRESA';
}

function actionButton(action, label, className) {
  const button = document.createElement('button');
  button.type = 'button';
  button.className = `btn ${className}`;
  button.dataset.action = action;
  button.textContent = label;
  return button;
}

function renderToday() {
  const record = state.today || {};
  const meta = STATUS[record.status] || STATUS['sin-registro'];
  $('today-date').textContent = formatDate(record.date);
  $('status-chip').textContent = meta.label;
  $('status-chip').className = `chip ${meta.className}`.trim();
  $('check-in').textContent = formatTime(record.checkIn);
  $('check-out').textContent = formatTime(record.checkOut);
  $('break-total').textContent = record.checkIn ? formatShort(breakSeconds(record)) : '—';
  $('worked-clock').textContent = formatClock(workedSeconds(record));

  const actions = $('actions');
  actions.replaceChildren();
  if (record.status === 'sin-registro' || record.status === 'incompleto') {
    actions.append(actionButton('check-in', 'Registrar entrada', 'primary'));
    $('today-hint').textContent = 'Registra tu entrada para comenzar la jornada.';
  } else if (record.status === 'trabajando') {
    actions.append(actionButton('break/start', 'Iniciar descanso', 'warn'));
    actions.append(actionButton('check-out', 'Registrar salida', 'danger'));
    $('today-hint').textContent = 'Puedes iniciar un descanso cuando lo necesites.';
  } else if (record.status === 'descanso') {
    actions.append(actionButton('break/end', 'Terminar descanso', 'ok'));
    actions.append(actionButton('check-out', 'Registrar salida', 'danger'));
    $('today-hint').textContent = 'El tiempo de descanso no se cuenta como trabajado.';
  } else if (record.status === 'finalizado') {
    $('today-hint').textContent = 'Jornada finalizada. Nos vemos mañana.';
  }
}

function cell(text, className = '') {
  const element = document.createElement('td');
  element.textContent = text;
  if (className) element.className = className;
  return element;
}

function personCell(displayName, username) {
  const element = document.createElement('td');
  element.className = 'person';
  const strong = document.createElement('strong');
  strong.textContent = displayName || username;
  const small = document.createElement('small');
  small.textContent = username;
  element.append(strong, small);
  return element;
}

function renderHistory() {
  const body = $('history-body');
  body.replaceChildren();
  let worked = 0;
  let breaks = 0;
  for (const row of state.history) {
    const tr = document.createElement('tr');
    const record = {
      checkIn: row.checkIn,
      checkOut: row.checkOut,
      breaks: row.breaks,
    };
    const rowWorked = workedSeconds(record);
    const rowBreaks = breakSeconds(record);
    worked += rowWorked;
    breaks += rowBreaks;
    tr.append(
      cell(row.date),
      cell(formatTime(row.checkIn), 'num'),
      cell(formatTime(row.checkOut), 'num'),
      cell(formatShort(rowBreaks), 'num'),
      cell(formatShort(rowWorked), 'num'),
      cell((STATUS[row.status] || STATUS['sin-registro']).label),
    );
    body.append(tr);
  }
  $('history-empty').hidden = state.history.length !== 0;
  $('sum-days').textContent = String(state.history.length);
  $('sum-hours').textContent = formatShort(worked);
  $('sum-breaks').textContent = formatShort(breaks);
}

function renderReport(data) {
  const body = $('report-body');
  body.replaceChildren();
  for (const row of state.report) {
    const tr = document.createElement('tr');
    tr.append(
      cell(row.date),
      personCell(row.displayName, row.username),
      cell(formatTime(row.checkIn), 'num'),
      cell(formatTime(row.checkOut), 'num'),
      cell(formatShort(breakSeconds(row)), 'num'),
      cell(formatShort(workedSeconds(row)), 'num'),
      cell((STATUS[row.status] || STATUS['sin-registro']).label),
    );
    body.append(tr);
  }
  $('report-empty').hidden = state.report.length !== 0;

  const totals = data.totals || { days: 0, workedSeconds: 0, breakSeconds: 0 };
  const summary = $('report-summary');
  summary.replaceChildren();
  for (const [label, value] of [
    ['Días con marcación', String(totals.days || 0)],
    ['Horas trabajadas', formatShort(totals.workedSeconds || 0)],
    ['Horas de descanso', formatShort(totals.breakSeconds || 0)],
  ]) {
    const box = document.createElement('div');
    const small = document.createElement('small');
    small.textContent = label;
    const strong = document.createElement('strong');
    strong.textContent = value;
    box.append(small, strong);
    summary.append(box);
  }
}

async function loadMe() {
  try {
    const data = await api('api/me');
    state.me = data.user;
    state.today = data.today;
    state.timeZone = data.timeZone || undefined;
    showApp();
    renderToday();
    await loadHistory();
    if (state.me.canReport) {
      $('report-card').hidden = false;
      await loadUsers();
      await loadReport();
    }
  } catch (error) {
    showLogin();
    if (error.status !== 401) toast(error.message, true);
  }
}

async function loadHistory() {
  const from = $('history-from').value;
  const to = $('history-to').value;
  const data = await api(`api/history?from=${encodeURIComponent(from)}&to=${encodeURIComponent(to)}`);
  state.history = data.rows || [];
  renderHistory();
}

async function loadUsers() {
  const select = $('report-user');
  const current = select.value;
  const data = await api('api/users');
  select.replaceChildren();
  const all = document.createElement('option');
  all.value = '';
  all.textContent = 'Todas';
  select.append(all);
  for (const user of data.users || []) {
    const option = document.createElement('option');
    option.value = user.username;
    option.textContent = `${user.displayName || user.username} (${user.username})`;
    select.append(option);
  }
  select.value = current;
}

async function loadReport() {
  const params = new URLSearchParams({
    from: $('report-from').value,
    to: $('report-to').value,
  });
  if ($('report-user').value) params.set('username', $('report-user').value);
  const data = await api(`api/report?${params.toString()}`);
  state.report = data.rows || [];
  renderReport(data);
  $('report-csv').href = `api/report.csv?${params.toString()}`;
}

async function mutate(action) {
  try {
    const data = await api(`api/${action}`, { method: 'POST' });
    state.today = data.today;
    renderToday();
    await loadHistory();
    if (state.me && state.me.canReport) await loadReport();
    const messages = {
      'check-in': 'Entrada registrada.',
      'check-out': 'Salida registrada.',
      'break/start': 'Descanso iniciado.',
      'break/end': 'Descanso terminado.',
    };
    toast(messages[action] || 'Marcación registrada.');
  } catch (error) {
    toast(error.message, true);
  }
}

function bindEvents() {
  $('actions').addEventListener('click', (event) => {
    const button = event.target.closest('button[data-action]');
    if (!button) return;
    button.disabled = true;
    mutate(button.dataset.action).finally(() => {
      button.disabled = false;
    });
  });

  $('history-form').addEventListener('submit', (event) => {
    event.preventDefault();
    loadHistory().catch((error) => toast(error.message, true));
  });

  $('report-form').addEventListener('submit', (event) => {
    event.preventDefault();
    loadReport().catch((error) => toast(error.message, true));
  });

  $('report-user').addEventListener('change', () => {
    loadReport().catch((error) => toast(error.message, true));
  });
}

function tick() {
  if (!state.today) return;
  $('worked-clock').textContent = formatClock(workedSeconds(state.today));
  if (state.today.checkIn) {
    $('break-total').textContent = formatShort(breakSeconds(state.today));
  }
}

function init() {
  $('history-from').value = shiftDays(-13);
  $('history-to').value = localISO();
  $('report-from').value = firstOfMonth();
  $('report-to').value = localISO();
  bindEvents();
  state.timer = window.setInterval(tick, 1000);
  loadMe();
}

init();
