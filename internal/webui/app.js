'use strict';
const $ = (id) => document.getElementById(id);
// 用等距投影绘制引擎插画，随容器缩放。
function draw() {
  const canvas = $('engineArt'),
    { width: w, height: h } = canvas.getBoundingClientRect();
  if (!w || !h) return;
  const ratio = Math.min(window.devicePixelRatio || 1, 2);
  canvas.width = w * ratio;
  canvas.height = h * ratio;
  const c = canvas.getContext('2d');
  if (!c) return;
  const scale = Math.min(w / 500, h / 480);
  c.setTransform(ratio * scale, 0, 0, ratio * scale, ratio * w * 0.5, ratio * h * 0.56);
  const project = (x, y, z) => [(x - y) * 0.88, (x + y) * 0.45 - z];
  function line(points, color, width = 1, fill) {
    c.beginPath();
    points.forEach(([x, y], i) => (i ? c.lineTo(x, y) : c.moveTo(x, y)));
    c.lineJoin = 'round';
    c.lineCap = 'round';
    if (fill) {
      c.closePath();
      c.fillStyle = fill;
      c.fill();
    }
    if (color) {
      c.strokeStyle = color;
      c.lineWidth = width;
      c.stroke();
    }
  }
  function plane(points, z, color, width, fill) {
    line(
      points.map(([x, y]) => project(x, y, z)),
      color,
      width,
      fill,
    );
  }
  for (let i = -168; i <= 168; i += 28) {
    plane(
      [
        [i, -166],
        [i, 166],
      ],
      -48,
      '#416461',
      0.65,
    );
    plane(
      [
        [-166, i],
        [166, i],
      ],
      -48,
      '#416461',
      0.65,
    );
  }
  const wires = [
    [
      [-50, 82],
      [-50, 122],
      [-15, 122],
      [-15, 157],
    ],
    [
      [76, 26],
      [115, 26],
      [115, 63],
      [150, 63],
    ],
    [
      [78, -29],
      [121, -29],
      [121, -60],
      [159, -60],
    ],
    [
      [-76, -24],
      [-123, -24],
      [-123, -61],
      [-150, -61],
    ],
  ];
  wires.forEach((points) => {
    plane(points, -39, '#7aaf9d', 1.6);
    const last = points[points.length - 1],
      [x, y] = project(...last, -39);
    c.beginPath();
    c.ellipse(x, y, 4, 2.1, 0, 0, 2 * Math.PI);
    c.fillStyle = '#86c7ab';
    c.fill();
  });
  function plate(r, z, thick, top, front, right, edge) {
    const corners = [
      [-r, -r],
      [r, -r],
      [r, r],
      [-r, r],
    ];
    for (const [a, b, color] of [
      [1, 2, right],
      [2, 3, front],
    ]) {
      const p = corners[a],
        q = corners[b];
      line(
        [project(...p, z), project(...q, z), project(...q, z - thick), project(...p, z - thick)],
        edge,
        0.9,
        color,
      );
    }
    plane(corners, z, edge, 1.4, top);
    plane(
      [
        [-r + 7, -r + 7],
        [r - 7, -r + 7],
        [r - 7, r - 7],
        [-r + 7, r - 7],
        [-r + 7, -r + 7],
      ],
      z + 0.1,
      edge,
      0.7,
    );
  }
  plate(86, -17, 15, '#345652', '#274843', '#163e3d', '#719789');
  plate(82, 14, 12, '#36746b', '#1e514b', '#205953', '#87bda4');
  for (let i = -47; i <= 47; i += 11)
    plane(
      [
        [i, 69],
        [i, 76],
      ],
      14,
      '#a6cdb1',
      2,
    );
  plate(79, 64, 20, '#8bddb7', '#427f69', '#306b5a', '#b4f4ce');
  plane(
    [
      [-47, -42],
      [46, -42],
      [46, 41],
      [-47, 41],
    ],
    65,
    '#326453',
    1,
    '#193f3d',
  );
  plane(
    [
      [-25, -15],
      [-4, 0],
      [-25, 18],
    ],
    66,
    '#ceffe3',
    6,
  );
  plane(
    [
      [3, 18],
      [24, 18],
    ],
    66,
    '#ffb56d',
    6,
  );
  for (const [x, y] of [
    [-63, -62],
    [62, -62],
    [62, 62],
    [-63, 62],
  ]) {
    const [px, py] = project(x, y, 65);
    c.beginPath();
    c.ellipse(px, py, 3.4, 1.8, 0, 0, 2 * Math.PI);
    c.fillStyle = '#3a6c5d';
    c.fill();
  }
}
new ResizeObserver(draw).observe($('engineArt'));
draw();

let messages = {}, lang = document.documentElement.lang;
const sharedKeys = {
  settings: 'settings.title',
  save: 'common.save',
  ruleDirectory: 'settings.local_rules',
  repository: 'settings.github_repo',
  repositoryHint: 'github.repository_hint',
  token: 'settings.github_token',
  proxy: 'settings.github_proxy',
  proxyOff: 'settings.proxy_off',
  privateProxy: 'settings.proxy_private',
  language: 'settings.ui_language',
  systemLanguage: 'settings.follow_system',
  logLevel: 'settings.log_level',
  local: 'main.local_source',
  github: 'main.github_source',
  pickSource: 'main.choose_configured_source',
  noRules: 'main.no_tools',
  back: 'common.back',
  submit: 'form.submit',
  cancel: 'common.cancel',
  browse: 'common.browse',
  file: 'picker.select_file',
  select: 'form.select',
  currentDir: 'picker.select_folder',
  addDir: 'picker.add_folder',
  empty: 'picker.no_matches',
  retry: 'common.retry',
  cancelling: 'main.cancelling',
};
const t = (key) => messages[sharedKeys[key] || 'web.' + key] ?? messages[key] ?? '';
function translate(data) {
  lang = data.locale;
  messages = data.messages;
  document.documentElement.lang = lang;
  document.querySelectorAll('[data-text]').forEach((el) => (el.textContent = t(el.dataset.text)));
  $('up').setAttribute('aria-label', t('parent'));
  $('location').setAttribute('aria-label', t('location'));
}
function element(tag, text, cls) {
  const el = document.createElement(tag);
  if (text != null) el.textContent = text;
  if (cls) el.className = cls;
  return el;
}
function button(text, cls, action) {
  const b = element('button', text, cls);
  b.type = 'button';
  b.onclick = action;
  return b;
}
function notice(message, target = 'notice') {
  const el = $(target);
  el.textContent = message || '';
  el.hidden = !message;
}
let signedIn = false;
async function api(path, data) {
  const options =
    data === undefined
      ? {}
      : {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(data),
        };
  let response;
  try {
    response = await fetch('/api/' + path, { ...options, cache: 'no-store' });
  } catch {
    throw new Error(t('network') || document.body.dataset.network);
  }
  const result = await response.json().catch(() => ({}));
  if (!response.ok) {
    if (response.status === 401 && signedIn) loginPage(t('expired'));
    throw new Error(result.error || response.statusText || t('network'));
  }
  return result;
}
let sources = [],
  source = null,
  rules = [],
  rule = null,
  task = null;
let generation = 0,
  pollTimer,
  formKey = '',
  cancelling = false;
function navigate() {
  clearTimeout(pollTimer);
  delete $('workspace').dataset.catalog;
  $('workspace').classList.remove('executing');
  $('ruleList').hidden = true;
  $('ruleList').replaceChildren();
  if ($('picker').open) $('picker').close();
  notice('');
  formKey = '';
  return ++generation;
}
function screen(title, description, back) {
  const content = $('content');
  content.replaceChildren();
  if (back) {
    const bar = element('div', null, 'breadcrumb');
    bar.append(button('← ' + t('back'), 'quiet', back));
    content.append(bar);
  }
  const heading = element('h1', title);
  heading.tabIndex = -1;
  content.append(heading);
  if (description) content.append(element('p', description, 'sub'));
  heading.focus({ preventScroll: true });
  return content;
}
function reveal(show) {
  $('pass').type = show ? 'text' : 'password';
  const label = show ? 'hide' : 'show';
  $('show').textContent = t(label) || $('show').dataset[label];
  $('show').setAttribute('aria-pressed', String(show));
}
function loginPage(message = '') {
  navigate();
  signedIn = false;
  task = null;
  source = null;
  rule = null;
  rules = [];
  sources = [];
  $('content').replaceChildren();
  $('sources').replaceChildren();
  $('workspace').hidden = true;
  $('settings').hidden = true;
  $('privilege').hidden = true;
  $('logout').hidden = true;
  $('login').hidden = false;
  $('pass').value = '';
  reveal(false);
  notice(message, 'authError');
  draw();
}
$('show').onclick = () => reveal($('pass').type === 'password');
$('authForm').onsubmit = async (event) => {
  event.preventDefault();
  const submit = event.submitter || $('authForm').querySelector('[type=submit]');
  submit.disabled = true;
  notice('', 'authError');
  try {
    translate(await api('login', { username: $('account').value, password: $('pass').value }));
    $('pass').value = '';
    await enterWorkspace();
  } catch (e) {
    notice(e.message, signedIn ? 'notice' : 'authError');
  } finally {
    submit.disabled = false;
  }
};
$('logout').onclick = async () => {
  try {
    await api('logout', {});
    loginPage();
    $('account').focus();
  } catch (e) {
    notice(e.message);
  }
};
function sourceButtons(disabled = false) {
  const menu = $('sources');
  $('settings').disabled = disabled;
  if (
    menu.children.length === sources.length &&
    sources.every(
      (s, i) =>
        menu.children[i].dataset.source === s.id &&
        menu.children[i].dataset.label === s.label &&
        menu.children[i].lang === lang,
    )
  ) {
    [...menu.children].forEach((b) => {
      b.disabled = disabled;
      b.setAttribute('aria-pressed', String(source?.id === b.dataset.source));
    });
    return;
  }
  menu.replaceChildren();
  for (const item of sources) {
    const b = button('', 'nav', () => loadSource(item));
    b.append(element('span', t(item.kind === 'github' ? 'github' : 'local')), element('small', item.label));
    b.setAttribute('aria-pressed', String(source?.id === item.id));
    b.dataset.source = item.id;
    b.dataset.label = item.label;
    b.lang = lang;
    b.disabled = disabled;
    menu.append(b);
  }
}
async function enterWorkspace() {
  const page = navigate();
  signedIn = true;
  $('login').hidden = true;
  $('workspace').hidden = false;
  $('settings').hidden = false;
  $('logout').hidden = false;
  screen(t('home'), t('loading'));
  try {
    const [catalog, snapshot] = await Promise.all([api('sources'), api('run')]);
    if (page !== generation) return;
    sources = catalog.sources || [];
    $('privilege').textContent = catalog.privilege;
    $('privilege').hidden = false;
    sourceButtons();
    if (snapshot.id && ['running', 'waiting'].includes(snapshot.status)) {
      source = sources.find((s) => s.id === snapshot.source);
      track(snapshot);
      return;
    }
    const auto = sources.find((s) => s.id === catalog.autoSource);
    if (auto) await loadSource(auto);
    else screen(t('home'), t(sources.length ? 'pickSource' : 'noSources'));
  } catch (e) {
    if (page === generation) {
      const area = screen(t('home'), e.message);
      area.append(button(t('retry'), 'secondary', enterWorkspace));
    }
  }
}
async function loadSource(item) {
  const page = navigate();
  task = null;
  source = item;
  rules = [];
  rule = null;
  sourceButtons();
  screen(t(item.kind === 'github' ? 'github' : 'local'), t('loading'));
  try {
    const data = await api('load', { source: item.id });
    if (page !== generation) return;
    rules = data.rules || [];
    listRules();
  } catch (e) {
    if (page === generation) {
      const area = screen(item.label, e.message);
      area.append(button(t('retry'), 'secondary', () => loadSource(item)));
    }
  }
}
const wideCatalog = matchMedia('(min-width: 761px)');
wideCatalog.addEventListener('change', () => {
  if ($('workspace').dataset.catalog) rule ? details(rule) : listRules();
});
function listRules() {
  if (wideCatalog.matches && rules.length) {
    details(rules[0]);
    return;
  }
  navigate();
  task = null;
  rule = null;
  sourceButtons();
  const area = screen(t(source.kind === 'github' ? 'github' : 'local'), source.label);
  $('workspace').dataset.catalog = 'list';
  if (!rules.length) area.append(element('p', t('noRules'), 'hint'));
  ruleButtons(area);
}
function ruleButtons(area) {
  for (const item of rules) {
    const b = button('', 'rule', () => details(item));
    b.setAttribute('aria-pressed', String(rule?.id === item.id));
    const copy = element('span', null, 'entry');
    copy.append(element('strong', item.title), element('small', item.id));
    let glyph;
    if (item.icon?.trimStart().startsWith('<svg')) {
      glyph = element('img');
      glyph.alt = '';
      glyph.src = 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(item.icon);
    } else {
      glyph = element('span', Array.from(item.title || item.id)[0], 'glyph');
      glyph.setAttribute('aria-hidden', 'true');
    }
    b.append(glyph, copy, element('span', '→', 'arrow'));
    area.append(b);
  }
}
function details(item) {
  navigate();
  task = null;
  rule = item;
  sourceButtons();
  $('workspace').dataset.catalog = 'details';
  if (wideCatalog.matches) {
    const list = $('ruleList');
    list.hidden = false;
    list.append(element('h2', t('main.rules')));
    ruleButtons(list);
  }
  const area = screen(item.title, item.description, wideCatalog.matches ? null : listRules);
  const groups = new Map();
  for (const fn of item.functions || []) {
    if (!groups.has(fn.group)) groups.set(fn.group, []);
    groups.get(fn.group).push(fn);
  }
  for (const [group, actions] of groups) {
    if (group) area.append(element('h2', group, 'group'));
    for (const action of actions) {
      const b = button(action.title, 'action', () => start(action));
      b.append(element('span', '→', 'arrow'));
      area.append(b);
    }
  }
}
async function start(action) {
  const page = navigate();
  $('workspace').classList.add('executing');
  sourceButtons(true);
  screen(action.title, t('opening'));
  try {
    const snapshot = await api('run', { source: source.id, rule: rule.id, function: action.id });
    if (page === generation) track(snapshot);
  } catch (e) {
    if (page !== generation) return;
    let current;
    try {
      current = await api('run');
    } catch {}
    if (page !== generation) return;
    if (
      current?.id &&
      current.source === source.id &&
      current.rule === rule.id &&
      current.function === action.id &&
      ['waiting', 'running'].includes(current.status)
    ) {
      track(current);
      return;
    }
    details(rule);
    notice(e.message);
  }
}
function runTitle(s) {
  return rule?.functions?.find((f) => f.id === s.function)?.title || s.function;
}
function track(snapshot) {
  navigate();
  $('workspace').classList.add('executing');
  cancelling = false;
  renderRun(snapshot);
}
function schedulePoll(page) {
  clearTimeout(pollTimer);
  pollTimer = setTimeout(() => poll(page), 650);
}
async function poll(page) {
  if (page !== generation) return;
  try {
    const s = await api('run');
    if (page !== generation) return;
    // 刷新页面后仍跟随服务端当前运行，避免重新执行功能。
    if (task?.id !== s.id) {
      enterWorkspace();
      return;
    }
    renderRun(s);
  } catch (e) {
    if (page === generation) {
      notice(e.message);
      schedulePoll(page);
    }
  }
}
async function cancelTask() {
  if (cancelling || !task) return;
  cancelling = true;
  const page = generation;
  const b = $('cancelRun');
  if (b) {
    b.disabled = true;
    b.textContent = t('cancelling');
  }
  try {
    await api('cancel', { id: task.id });
  } catch (e) {
    if (page === generation) {
      cancelling = false;
      notice(e.message);
      if (b) {
        b.disabled = false;
        b.textContent = t('cancel');
      }
    }
  }
}
function cancelButton() {
  const b = button(t(cancelling ? 'cancelling' : 'cancel'), 'secondary', cancelTask);
  b.disabled = cancelling;
  b.id = 'cancelRun';
  return b;
}
function renderRun(s) {
  task = s;
  const page = generation;
  const active = s.status === 'waiting' || s.status === 'running';
  sourceButtons(active);
  if (!active) {
    if ($('picker').open) $('picker').close();
    clearTimeout(pollTimer);
    const back = () => (rule ? details(rule) : source ? loadSource(source) : enterWorkspace());
    const area = screen(runTitle(s), t(s.status), back);
    if (s.message) area.append(element('pre', s.message));
    return;
  }
  const key = JSON.stringify([s.id, s.form?.step || null]);
  if (key !== formKey) {
    if ($('picker').open) $('picker').close();
    formKey = key;
    notice('');
    if (s.form) renderForm(s);
    else {
      const area = screen(runTitle(s), null);
      const status = element('p', null, 'running-status');
      status.id = 'runningStatus';
      status.setAttribute('role', 'status');
      const meter = element('progress');
      meter.id = 'download';
      meter.hidden = true;
      meter.setAttribute('aria-label', t('download'));
      area.append(status, meter, cancelButton());
    }
  }
  if (!s.form && $('runningStatus')) {
    const last = (s.steps || []).filter((x) => x.status === 'running' || x.status === 'rollback').at(-1);
    const text = last?.title || last?.id || t('running');
    if ($('runningStatus').textContent !== text) $('runningStatus').textContent = text;
    const meter = $('download');
    meter.hidden = !s.download;
    if (s.download?.total > 0) {
      meter.max = s.download.total;
      meter.value = s.download.done;
    } else meter.removeAttribute('value');
  }
  schedulePoll(page);
}
function sameValue(a, b) {
  return JSON.stringify(a) === JSON.stringify(b);
}
function editor(f, index) {
  const holder = element('div');
  const id = 'field-' + index;
  const title = f.title + (f.required ? ' *' : '');
  function labeled(input) {
    const label = element('label', title);
    label.htmlFor = id;
    input.id = id;
    holder.append(label, input);
  }
  if (f.kind === 'bool') {
    const check = element('input');
    check.type = 'checkbox';
    check.checked = f.value === true;
    const label = element('label', null, 'choice');
    label.append(check, document.createTextNode(title));
    holder.append(label);
    return [holder, () => check.checked];
  }
  if (f.kind === 'multiSelect') {
    const group = element('fieldset');
    group.append(element('legend', title));
    const checks = (f.options || []).map((opt) => {
      const box = element('input');
      box.type = 'checkbox';
      box.checked = (f.value || []).some((val) => sameValue(val, opt.value));
      const row = element('label', null, 'choice');
      row.append(box, document.createTextNode(opt.label));
      group.append(row);
      return [box, opt.value];
    });
    holder.append(group);
    return [holder, () => checks.filter(([el]) => el.checked).map(([, value]) => value)];
  }
  if (f.kind === 'select') {
    const select = element('select');
    select.required = f.required;
    select.append(new Option(t('selectOption'), ''));
    (f.options || []).forEach((opt, i) =>
      select.add(new Option(opt.label, String(i), false, sameValue(opt.value, f.value))),
    );
    labeled(select);
    return [holder, () => (select.value === '' ? null : f.options[Number(select.value)].value)];
  }
  if (f.kind === 'file') {
    const input = element(f.multiple ? 'textarea' : 'input');
    input.value = f.multiple ? (f.value || []).join('\n') : f.value || '';
    if (f.multiple) {
      input.rows = 3;
      input.placeholder = t('pathsHint');
    }
    input.required = f.required;
    input.spellcheck = false;
    labeled(input);
    const get = () => (f.multiple ? input.value.split(/\r?\n/).filter(Boolean) : input.value || null);
    const row = element('div', null, 'path-line');
    holder.append(row);
    row.append(
      input,
      button(t('browse'), 'secondary', () =>
        openPicker(f, get(), (paths) => {
          input.value = f.multiple ? paths.join('\n') : paths[0];
        }),
      ),
    );
    return [holder, get];
  }
  const input = element(f.kind === 'textarea' ? 'textarea' : 'input');
  if (f.kind === 'textarea') input.rows = 10;
  else if (f.kind === 'number') {
    input.type = 'number';
    input.step = 'any';
  } else if (f.kind === 'date') input.type = 'date';
  input.value = f.value ?? '';
  input.required = f.required;
  labeled(input);
  return [holder, () => (f.kind === 'number' ? (input.value === '' ? null : input.valueAsNumber) : input.value)];
}
function renderForm(s) {
  const area = screen(s.form.title || runTitle(s), s.form.title ? runTitle(s) : '');
  const form = element('form'),
    readers = [];
  for (const [i, f] of s.form.fields.entries()) {
    const [group, get] = editor(f, i);
    form.append(group);
    readers.push([f.key, get]);
  }
  const controls = element('div', null, 'controls');
  const submit = element('button', t('submit'), 'primary');
  submit.type = 'submit';
  controls.append(submit, cancelButton());
  form.append(controls);
  area.append(form);
  form.onsubmit = async (ev) => {
    ev.preventDefault();
    notice('');
    const values = Object.fromEntries(readers.map(([key, get]) => [key, get()]));
    const page = generation;
    submit.disabled = true;
    try {
      await api('answer', { id: s.id, step: s.form.step, values });
      if (page === generation) schedulePoll(page);
    } catch (e) {
      if (page === generation) {
        notice(e.message);
        submit.disabled = false;
      }
    }
  };
}

// 浏览的是服务端文件系统；多选时跨目录保留已选路径。
function openPicker(field, initial, accept) {
  const dialog = $('picker');
  if (dialog.open) return;
  const directories = field.mode === 'directory';
  const chosen = new Set((Array.isArray(initial) ? initial : [initial]).filter(Boolean));
  const extensions = (field.extensions || []).map((e) => e.toLowerCase());
  let location = null,
    request = 0;
  $('pickerTitle').textContent = t(directories ? 'folder' : 'file');
  $('fileList').replaceChildren();
  $('roots').replaceChildren();
  $('location').value = '';
  notice('', 'fileError');
  dialog.showModal();
  function updateSelection() {
    $('selectionCount').textContent = field.multiple ? t('selected') + ' · ' + chosen.size : [...chosen][0] || '';
    $('choosePath').textContent = t(directories && !field.multiple ? 'currentDir' : 'select');
    $('choosePath').disabled = !location || ((!directories || field.multiple) && chosen.size === 0);
  }
  async function browse(path) {
    const seq = ++request;
    $('fileList').replaceChildren(element('p', t('loading'), 'hint'));
    notice('', 'fileError');
    location = null;
    updateSelection();
    try {
      const data = await api('files?' + new URLSearchParams({ path }));
      if (seq !== request || !dialog.open) return;
      location = data;
      $('location').value = data.path;
      $('up').disabled = !data.parent || data.parent === data.path;
      $('roots').replaceChildren();
      for (const root of data.roots || []) $('roots').append(button(root.name, 'quiet', () => browse(root.path)));
      $('fileList').replaceChildren();
      if (field.multiple && directories) {
        $('fileList').append(
          button(t('addDir'), 'quiet', () => {
            chosen.add(data.path);
            updateSelection();
          }),
        );
      }
      const entries = (data.entries || []).filter(
        (e) =>
          e.directory ||
          (!directories && (!extensions.length || extensions.some((ext) => e.name.toLowerCase().endsWith(ext)))),
      );
      if (!entries.length) $('fileList').append(element('p', t('empty'), 'hint'));
      for (const e of entries) {
        const row = element('div', null, 'file-row');
        if (field.multiple && e.directory === directories) {
          const box = element('input');
          box.type = 'checkbox';
          box.checked = chosen.has(e.path);
          box.setAttribute('aria-label', t('select') + ' ' + e.name);
          box.onchange = () => {
            if (box.checked) chosen.add(e.path);
            else chosen.delete(e.path);
            updateSelection();
          };
          row.append(box);
        }
        const b = button(e.name + (e.directory ? ' /' : ''), '', () => {
          if (e.directory) {
            browse(e.path);
            return;
          }
          if (field.multiple) {
            row.querySelector('input').click();
            return;
          }
          chosen.clear();
          chosen.add(e.path);
          $('fileList')
            .querySelectorAll('[aria-pressed]')
            .forEach((item) => item.setAttribute('aria-pressed', 'false'));
          b.setAttribute('aria-pressed', 'true');
          updateSelection();
        });
        if (!e.directory && !field.multiple) b.setAttribute('aria-pressed', String(chosen.has(e.path)));
        row.append(b);
        $('fileList').append(row);
      }
      updateSelection();
    } catch (e) {
      if (seq === request && dialog.open) {
        $('fileList').replaceChildren();
        notice(e.message, 'fileError');
      }
    }
  }
  $('up').onclick = () => {
    if (location?.parent) browse(location.parent);
  };
  $('browseLocation').onsubmit = (ev) => {
    ev.preventDefault();
    browse($('location').value);
  };
  $('closePicker').onclick = () => dialog.close();
  $('choosePath').onclick = () => {
    const paths = directories && !field.multiple ? [location.path] : [...chosen];
    accept(paths);
    dialog.close();
  };
  dialog.onclose = () => {
    request++;
  };
  browse(directories && !field.multiple && initial ? initial : '');
}
async function settingsPage() {
  const page = navigate();
  const back = () => (rule ? details(rule) : source ? listRules() : enterWorkspace());
  screen(t('settings'), t('loading'), back);
  let prefs;
  try {
    prefs = await api('settings');
  } catch (e) {
    if (page === generation) notice(e.message);
    return;
  }
  if (page !== generation) return;
  translate(prefs);
  const area = screen(t('settings'), '', back);
  const form = element('form');
  form.className = 'preferences';
  area.append(form);
  function labeled(key, input) {
    input.id = 'pref-' + key;
    const label = element('label', t(key));
    label.htmlFor = input.id;
    form.append(label, input);
    return input;
  }
  function select(key, value, choices) {
    const input = element('select');
    for (const [id, label] of choices) input.add(new Option(label, id));
    input.value = value || '';
    return labeled(key, input);
  }
  function checkbox(key, value) {
    const label = element('label', null, 'choice'),
      input = element('input');
    input.type = 'checkbox';
    input.checked = value;
    label.append(input, document.createTextNode(t(key)));
    form.append(label);
    return input;
  }
  const directory = labeled('ruleDirectory', element('input'));
  directory.value = prefs.ruleDirectory || '';
  const row = element('div', null, 'path-line');
  form.append(row);
  row.append(
    directory,
    button(t('browse'), 'secondary', () =>
      openPicker({ mode: 'directory' }, directory.value, (paths) => (directory.value = paths[0])),
    ),
  );
  const repo = labeled('repository', element('input'));
  repo.value = prefs.githubRepository || '';
  repo.placeholder = t('repositoryHint');
  repo.spellcheck = false;
  const token = labeled('token', element('input'));
  token.type = 'password';
  token.autocomplete = 'new-password';
  token.placeholder = t(prefs.tokenConfigured ? 'tokenSet' : 'tokenOptional');
  const removeToken = prefs.tokenConfigured ? checkbox('removeToken', false) : null;
  if (removeToken)
    removeToken.onchange = () => {
      token.disabled = removeToken.checked;
      if (removeToken.checked) token.value = '';
    };
  const proxy = select('proxy', prefs.githubProxy, [
    ['', t('proxyOff')],
    ...(prefs.proxyHosts || []).map((h) => [h, h]),
  ]);
  const priv = checkbox('privateProxy', prefs.githubProxyPrivate);
  const proxyNotice = element('p', t('settings.proxy_token_notice'), 'sub');
  proxyNotice.id = 'privateProxyNotice';
  priv.setAttribute('aria-describedby', proxyNotice.id);
  form.append(proxyNotice);
  function updateProxy() {
    priv.disabled = !proxy.value;
    if (priv.disabled) priv.checked = false;
  }
  proxy.onchange = updateProxy;
  updateProxy();
  const uiLang = select('language', prefs.resolvedUILanguage, [
    ['', t('systemLanguage')],
    ...(prefs.languages || []).filter((l) => l.locale).map((l) => [l.locale, l.name]),
  ]);
  const level = select(
    'logLevel',
    prefs.logLevel,
    prefs.logLevels.map((l) => [l, l]),
  );
  const values = () => ({
    ruleDirectory: directory.value,
    githubRepository: repo.value,
    githubProxy: proxy.value,
    githubProxyPrivate: priv.checked,
    logLevel: level.value,
    uiLanguage: uiLang.value,
  });
  const initial = values();
  const controls = element('div', null, 'controls'),
    save = element('button', t('save'), 'primary');
  save.type = 'submit';
  controls.append(save, button(t('cancel'), 'secondary', back));
  form.append(controls);
  form.onsubmit = async (e) => {
    e.preventDefault();
    save.disabled = true;
    notice('');
    try {
      const edits = Object.fromEntries(Object.entries(values()).filter(([key, value]) => value !== initial[key]));
      if (removeToken?.checked) edits.clearGitHubToken = true;
      else if (token.value) edits.githubToken = token.value;
      const res = await api('settings', edits);
      if (page !== generation) return;
      translate(res);
      token.value = '';
      source = null;
      rule = null;
      rules = [];
      await enterWorkspace();
      if (signedIn) {
        const msg = element('p', t('saved'), 'status');
        msg.setAttribute('role', 'status');
        $('content').append(msg);
      }
    } catch (err) {
      if (page === generation) {
        notice(err.message);
        save.disabled = false;
      }
    }
  };
}
$('settings').onclick = settingsPage;
async function boot() {
  try {
    const session = await api('session');
    translate(session);
    if (session.authenticated) await enterWorkspace();
    else loginPage();
  } catch (e) {
    loginPage(e.message);
  }
}
boot();
