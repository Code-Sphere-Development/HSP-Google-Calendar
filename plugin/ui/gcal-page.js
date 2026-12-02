// @ts-nocheck -- plain browser JS served as-is by the core
// gcal-page: the Google accounts of this system (status, remove) and, inside
// the "Gerät hinzufügen" dialog, the two-step login (gcal-add-page). The plugin
// (actions.go) stays authoritative. DOM is built with createElement/textContent only.
const PLUGIN_ID = 'googlecalendar';
const REFRESH_MS = 5000;

// --- texts ---------------------------------------------------------------------
// Inside the sandbox frame of market plugins the page has an opaque origin: it
// cannot fetch /api and cannot submit forms. Texts therefore come from
// window.smarthome.t (the bridge knows the plugin's translations); only
// outside the sandbox the config-schema endpoint is the fallback.

let texts = {};

async function loadTexts() {
  if (window.origin === 'null') return; // sandboxed: no fetch of /api possible
  try {
    const res = await fetch(`/api/v1/admin/plugins/${PLUGIN_ID}/config-schema`, { credentials: 'same-origin' });
    if (!res.ok) return;
    const tr = (await res.json()).translations || {};
    const lang = (document.documentElement.lang || 'de').slice(0, 2);
    texts = { ...(tr.de || {}), ...(tr[lang] || {}) };
  } catch {
    texts = {};
  }
}

/** The text for key, or undefined if neither the bridge nor the fallback knows it. */
function lookup(key) {
  const t = window.smarthome && window.smarthome.t;
  if (typeof t === 'function') {
    const v = t(key);
    if (typeof v === 'string' && v !== '' && v !== key) return v;
  }
  return texts[key];
}

function tr(key, params) {
  let msg = lookup(key);
  if (msg === undefined) msg = key;
  if (params) msg = msg.replace(/\{(\w+)\}/g, (whole, name) => (name in params ? String(params[name]) : whole));
  return msg;
}

const call = (action, payload) => window.smarthome.pluginAction(PLUGIN_ID, action, payload || {});

/** The plugin's own error code ("plugin_duplicate" -> "duplicate"). */
function errorCode(e) {
  const code = e && e.code ? String(e.code) : '';
  return code.startsWith('plugin_') ? code.slice('plugin_'.length) : code;
}

function errorText(e) {
  const code = errorCode(e);
  const known = code ? lookup(`googlecalendar.err.${code}`) : undefined;
  if (known !== undefined) return known;
  return e && e.message ? e.message : String(e);
}

// --- DOM -----------------------------------------------------------------------

function el(tag, props = {}, ...children) {
  const node = document.createElement(tag);
  Object.assign(node, props);
  node.append(...children);
  return node;
}

function button(label, onClick, className = '') {
  const b = el('button', { type: 'button', textContent: label, className });
  b.addEventListener('click', onClick);
  return b;
}

const style = `
  :host { display: block; padding: 1rem; font-family: inherit; }
  h2 { margin: 0 0 .75rem; font-size: 1.25rem; }
  h3 { margin: 1rem 0 .5rem; font-size: 1rem; }

  section { border: 1px solid var(--color-border, #8884); border-radius: .5rem; padding: .75rem; margin-block: .75rem; }
  .row { display: flex; flex-wrap: wrap; gap: .5rem; align-items: center; }
  .meta { color: var(--color-text-muted, #888); font-size: .85rem; }
  .error { color: var(--color-problem, #c00); }
  .ok { color: var(--color-accent, #080); }
  .notice { border: 1px solid var(--color-warn, #b80); border-radius: .5rem; padding: .6rem .75rem; background: color-mix(in srgb, var(--color-warn, #b80) 15%, transparent); }
  .table-wrap { overflow-x: auto; }
  table { border-collapse: collapse; width: 100%; }
  th, td { text-align: left; padding: .35rem .6rem; border-bottom: 1px solid var(--color-border, #8883); white-space: nowrap; }
  td.actions { display: flex; gap: .5rem; align-items: center; }
  details { margin-block: .75rem; }
  ol { padding-left: 1.25rem; }
  input.wide { width: 100%; }
  summary { cursor: pointer; font-weight: 600; margin-bottom: .5rem; }
  label.field { display: grid; gap: .35rem; margin-block: .6rem; max-width: 28rem; }
  /* Same look as the app's controls: the theme tokens reach into the shadow DOM. */
  input, select {
    font: inherit; padding: var(--space-2, .5rem) var(--space-3, .75rem); min-height: var(--control-height, 2.5rem); box-sizing: border-box;
    border-radius: var(--radius-m, .625rem); border: 1px solid var(--color-border, #8884);
    background: var(--color-surface-raised, #fff); color: var(--color-text, inherit); max-width: 100%;
  }
  input[aria-invalid="true"] { border-color: var(--color-problem, #c00); }
  input:focus-visible, select:focus-visible { outline: 2px solid var(--color-accent, #0c625c); outline-offset: 1px; }
  button {
    font: inherit; font-weight: 600; cursor: pointer; padding: var(--space-1, .25rem) var(--space-3, .75rem); min-height: 2rem;
    border-radius: var(--radius-m, .625rem); border: 1px solid var(--color-border, #8884);
    background: var(--color-surface-raised, #fff); color: var(--color-text, inherit);
  }
  button:hover:not(:disabled) { border-color: color-mix(in srgb, var(--color-text, #000) 30%, var(--color-border, #8884)); }
  button:focus-visible { outline: 2px solid var(--color-accent, #0c625c); outline-offset: 2px; }
  button:disabled { opacity: .55; cursor: default; }
  button.primary, button.danger { min-height: var(--control-height, 2.5rem); padding-inline: var(--space-4, 1rem); border-color: transparent; }
  button.primary { background: var(--color-accent, #0c625c); color: var(--color-accent-text, #fff); }
  button.danger { background: var(--color-problem, #c0392b); color: #fff; }
`;


/** Accounts sorted by email (case-insensitive). */
function sortedByEmail(list) {
  const collator = new Intl.Collator(undefined, { sensitivity: 'base', numeric: true });
  return [...list].sort((a, b) => collator.compare(a.email, b.email));
}

function messageNodes(message) {
  if (!message) return [];
  return [el('p', { className: message.kind, role: message.kind === 'error' ? 'alert' : 'status', textContent: message.text })];
}

class GcalPage extends HTMLElement {
  data = null; // {accounts, client_saved}
  message = null; // {kind: 'error' | 'ok', text}
  confirmEmail = null; // account waiting for the removal confirmation

  async connectedCallback() {
    this.attachShadow({ mode: 'open' });
    await loadTexts();
    await this.refresh();
    this.timer = setInterval(() => this.refresh(true), REFRESH_MS);
  }

  disconnectedCallback() {
    clearInterval(this.timer);
  }

  async refresh(quiet = false) {
    try {
      this.data = await call('list');
      if (!quiet) this.message = this.message && this.message.kind === 'ok' ? this.message : null;
    } catch (e) {
      if (!quiet) this.message = { kind: 'error', text: `${tr('googlecalendar.ui.error')}: ${errorText(e)}` };
    }
    this.render();
  }

  render() {
    const parts = [el('style', { textContent: style }), ...messageNodes(this.message)];
    const d = this.data;
    if (d) parts.push(this.table(sortedByEmail(d.accounts)));
    parts.push(el('p', {}, button(tr('googlecalendar.ui.refresh'), () => this.refresh())));
    this.shadowRoot.replaceChildren(...parts);
  }

  table(list) {
    if (list.length === 0) return el('p', { className: 'meta', textContent: tr('googlecalendar.ui.empty') });
    const th = (k) => el('th', { textContent: tr(k) });
    const rows = list.map((a) => el('tr', {}, el('td', { textContent: a.email }), el('td', {}, this.statusOf(a)),
      el('td', { textContent: String(a.calendars) }), el('td', { className: 'actions' }, ...this.actionsOf(a))));
    return el('div', { className: 'table-wrap' }, el('table', {},
      el('thead', {}, el('tr', {}, th('googlecalendar.ui.col.account'), th('googlecalendar.ui.col.status'),
        th('googlecalendar.ui.col.calendars'), el('th'))),
      el('tbody', {}, ...rows)));
  }

  statusOf(a) {
    if (a.connected === null) return el('span', { className: 'meta', textContent: tr('googlecalendar.ui.status.unknown') });
    if (a.connected) return el('span', { className: 'ok', textContent: tr('googlecalendar.ui.status.ok') });
    return el('span', { className: 'error', textContent: errorTextFor(a.error) });
  }

  actionsOf(a) {
    if (this.confirmEmail === a.email) {
      return [el('span', { textContent: tr('googlecalendar.ui.remove_confirm', { email: a.email }) }),
        button(tr('googlecalendar.ui.remove_yes'), () => this.remove(a), 'danger'),
        button(tr('googlecalendar.ui.remove_no'), () => { this.confirmEmail = null; this.render(); })];
    }
    return [button(tr('googlecalendar.ui.remove'), () => { this.confirmEmail = a.email; this.render(); })];
  }

  async remove(a) {
    this.confirmEmail = null;
    this.message = null;
    try {
      await call('remove', { email: a.email });
      this.message = { kind: 'ok', text: tr('googlecalendar.ui.removed', { email: a.email }) };
    } catch (e) {
      this.message = { kind: 'error', text: errorText(e) };
    }
    await this.refresh(true);
  }
}

if (!customElements.get('gcal-page')) customElements.define('gcal-page', GcalPage);

/** The text for an error code of a failed poll (account status). */
function errorTextFor(code) {
  const known = code ? lookup(`googlecalendar.err.${code}`) : undefined;
  return known !== undefined ? known : tr('googlecalendar.ui.status.error');
}

/**
 * The "Gerät hinzufügen" dialog. Step 1: the OAuth client of the user (only
 * asked while none is saved), step 2: open the consent URL, paste the address
 * the browser ends on. No <form>: the sandbox frame does not allow submitting,
 * so buttons and Enter call the handlers directly.
 */
class GcalAddPage extends HTMLElement {
  values = { client_id: '', client_secret: '' };
  clientSaved = false;
  step = 1;
  session = null; // {session, auth_url}
  pasted = '';
  busy = false;
  message = null;
  inputs = {};

  async connectedCallback() {
    this.attachShadow({ mode: 'open' });
    await loadTexts();
    try {
      this.clientSaved = Boolean((await call('list')).client_saved);
    } catch {
      this.clientSaved = false;
    }
    this.render();
  }

  field(name, labelKey, props = {}) {
    const id = `f-${name}`;
    const input = el('input', { id, type: 'text', autocomplete: 'off', spellcheck: false, className: 'wide', ...props });
    input.value = props.value !== undefined ? props.value : this.values[name] || '';
    input.disabled = this.busy;
    this.inputs[name] = input;
    input.addEventListener('input', () => {
      if (name === 'pasted') this.pasted = input.value;
      else this.values[name] = input.value;
    });
    input.addEventListener('keydown', (ev) => {
      if (ev.key === 'Enter') { ev.preventDefault(); this.step === 1 ? this.start() : this.finish(); }
    });
    return el('label', { className: 'field', htmlFor: id }, el('span', { className: 'meta', textContent: tr(labelKey) }), input);
  }

  render() {
    const parts = [el('style', { textContent: style }), ...messageNodes(this.message)];
    parts.push(this.step === 1 ? this.stepOne() : this.stepTwo());
    this.shadowRoot.replaceChildren(...parts);
  }

  stepOne() {
    const fields = [this.field('client_id', 'googlecalendar.add.client_id', { placeholder: '123456789-abc.apps.googleusercontent.com' }),
      this.field('client_secret', 'googlecalendar.add.client_secret', { placeholder: 'GOCSPX-…' })];
    const parts = [el('p', { className: 'meta', textContent: tr('googlecalendar.add.intro') })];
    if (this.clientSaved) {
      parts.push(el('p', { textContent: tr('googlecalendar.add.client_saved') }),
        el('details', {}, el('summary', { textContent: tr('googlecalendar.add.other_client') }), ...fields));
    } else {
      parts.push(el('p', { className: 'meta', textContent: tr('googlecalendar.add.client_help') }), ...fields);
    }
    const go = button(tr(this.busy ? 'googlecalendar.add.busy' : 'googlecalendar.add.start'), () => this.start(), 'primary');
    go.disabled = this.busy;
    parts.push(el('div', { className: 'row' }, go));
    return el('div', {}, ...parts);
  }

  stepTwo() {
    const url = el('input', { type: 'text', readOnly: true, className: 'wide', value: this.session.auth_url });
    url.addEventListener('focus', () => url.select());
    const copy = button(tr('googlecalendar.add.copy'), () => {
      url.select();
      let ok = false;
      try { ok = document.execCommand('copy'); } catch { ok = false; }
      this.message = { kind: ok ? 'ok' : 'error', text: tr(ok ? 'googlecalendar.add.copied' : 'googlecalendar.add.copy_manual') };
      this.render();
    });
    const go = button(tr(this.busy ? 'googlecalendar.add.busy' : 'googlecalendar.add.finish'), () => this.finish(), 'primary');
    go.disabled = this.busy;
    return el('div', {},
      el('ol', {}, el('li', { textContent: tr('googlecalendar.add.step_open') }), el('li', { textContent: tr('googlecalendar.add.step_allow') }),
        el('li', { textContent: tr('googlecalendar.add.step_paste') })),
      el('div', { className: 'row' }, url, copy),
      this.field('pasted', 'googlecalendar.add.pasted', { placeholder: 'http://127.0.0.1:38519/?state=…&code=…', value: this.pasted }),
      el('div', { className: 'row' }, go, button(tr('googlecalendar.add.back'), () => { this.step = 1; this.session = null; this.message = null; this.render(); })));
  }

  async start() {
    if (this.busy) return;
    this.message = null;
    const id = this.values.client_id.trim();
    const secret = this.values.client_secret.trim();
    if (!this.clientSaved || id !== '' || secret !== '') {
      if (id === '' || secret === '') {
        this.message = { kind: 'error', text: tr('googlecalendar.val.client') };
        this.render();
        return;
      }
    }
    this.busy = true;
    this.render();
    try {
      this.session = await call('start', { client_id: id, client_secret: secret });
      this.step = 2;
      this.pasted = '';
    } catch (e) {
      this.message = { kind: 'error', text: errorText(e) };
    }
    this.busy = false;
    this.render();
  }

  async finish() {
    if (this.busy) return;
    this.message = null;
    if (this.pasted.trim() === '') {
      this.message = { kind: 'error', text: tr('googlecalendar.val.pasted') };
      this.render();
      return;
    }
    this.busy = true;
    this.render();
    try {
      const done = await call('finish', { session: this.session.session, redirected: this.pasted.trim() });
      this.message = { kind: 'ok', text: tr('googlecalendar.add.success', { email: done.email, count: done.calendars }) };
      this.step = 1;
      this.session = null;
      this.clientSaved = true;
      this.values = { client_id: '', client_secret: '' };
    } catch (e) {
      this.message = { kind: 'error', text: errorText(e) };
      const code = errorCode(e);
      if (code !== 'bad_redirect' && code !== 'state_mismatch' && code !== 'busy') {
        // The login cannot continue (code used, expired, denied): start again.
        this.step = 1;
        this.session = null;
      }
    }
    this.busy = false;
    this.render();
  }
}

if (!customElements.get('gcal-add-page')) customElements.define('gcal-add-page', GcalAddPage);
