// @ts-nocheck -- plain browser JS served as-is by the core
// gcal-page: the Google accounts of this system (status, access, remove) and,
// inside the "Gerät hinzufügen" dialog, the login (gcal-add-page). Both use
// gcal-login: "Mit Google anmelden" (the platform's OAuth redirect brings the
// answer back; web flow) or, under "Weitere Optionen", the loopback fallback
// where the user pastes the address the browser ends on. The plugin
// (actions.go) stays authoritative. DOM is built with createElement/textContent only.
const PLUGIN_ID = 'googlecalendar';
const REFRESH_MS = 5000;
const POLL_MS = 2000; // login_status while Google's answer is awaited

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

function codeText(code) {
  const known = code ? lookup(`googlecalendar.err.${code}`) : undefined;
  return known;
}

function errorText(e) {
  const known = codeText(errorCode(e));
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
  label.check { display: flex; gap: .5rem; align-items: center; margin-block: .6rem; }
  /* Same look as the app's controls: the theme tokens reach into the shadow DOM. */
  input, select {
    font: inherit; padding: var(--space-2, .5rem) var(--space-3, .75rem); min-height: var(--control-height, 2.5rem); box-sizing: border-box;
    border-radius: var(--radius-m, .625rem); border: 1px solid var(--color-border, #8884);
    background: var(--color-surface-raised, #fff); color: var(--color-text, inherit); max-width: 100%;
  }
  input[type="checkbox"] { min-height: 0; }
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

/** The text for an error code of a failed poll (account status). */
function errorTextFor(code) {
  const known = codeText(code);
  return known !== undefined ? known : tr('googlecalendar.ui.status.error');
}

/** What the platform says about the redirect address (hint codes of oauth_redirect_uri). */
const HINTS = {
  no_public_url: 'googlecalendar.add.hint.no_public_url',
  insecure_http: 'googlecalendar.add.hint.insecure_http',
  ip_address: 'googlecalendar.add.hint.ip_address',
  invalid_host: 'googlecalendar.add.hint.invalid_host'
};

/** Selects and copies the text of an input; the message says whether it worked. */
function copyInput(input) {
  input.select();
  let ok = false;
  try {
    ok = document.execCommand('copy');
  } catch {
    ok = false;
  }
  return ok;
}

// --- overview ------------------------------------------------------------------

class GcalPage extends HTMLElement {
  data = null; // {accounts, client_saved}
  message = null; // {kind: 'error' | 'ok', text}
  confirmEmail = null; // account waiting for the removal confirmation
  upgradeEmail = null; // account that gets the write access (inline login)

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
    // The inline login keeps its own state: no redraw while it is open.
    if (!this.upgradeEmail) this.render();
  }

  render() {
    const parts = [el('style', { textContent: style }), ...messageNodes(this.message)];
    const d = this.data;
    if (this.upgradeEmail) {
      const login = document.createElement('gcal-login');
      login.upgradeEmail = this.upgradeEmail;
      login.addEventListener('gcal-login-done', (ev) => {
        this.upgradeEmail = null;
        this.message = ev.detail && ev.detail.message ? ev.detail.message : null;
        this.refresh(true);
      });
      parts.push(el('h3', { textContent: tr('googlecalendar.ui.upgrade_title', { email: this.upgradeEmail }) }), login);
    } else if (d) {
      parts.push(this.table(sortedByEmail(d.accounts)));
      parts.push(el('p', {}, button(tr('googlecalendar.ui.refresh'), () => this.refresh())));
    }
    this.shadowRoot.replaceChildren(...parts);
  }

  table(list) {
    if (list.length === 0) return el('p', { className: 'meta', textContent: tr('googlecalendar.ui.empty') });
    const th = (k) => el('th', { textContent: tr(k) });
    const rows = list.map((a) => el('tr', {}, el('td', { textContent: a.email }), el('td', {}, this.statusOf(a)),
      el('td', { textContent: tr(a.writable ? 'googlecalendar.ui.access.write' : 'googlecalendar.ui.access.read') }),
      el('td', { textContent: String(a.calendars) }), el('td', { className: 'actions' }, ...this.actionsOf(a))));
    return el('div', { className: 'table-wrap' }, el('table', {},
      el('thead', {}, el('tr', {}, th('googlecalendar.ui.col.account'), th('googlecalendar.ui.col.status'), th('googlecalendar.ui.col.access'),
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
    const out = [];
    if (!a.writable) {
      out.push(button(tr('googlecalendar.ui.upgrade'), () => { this.upgradeEmail = a.email; this.message = null; this.render(); }));
    }
    out.push(button(tr('googlecalendar.ui.remove'), () => { this.confirmEmail = a.email; this.render(); }));
    return out;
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

// --- login ---------------------------------------------------------------------

/**
 * The login, for a new account (the "Gerät hinzufügen" dialog) or, with
 * upgradeEmail, for the write access of an account. No <form>: the sandbox
 * frame does not allow submitting, so buttons and Enter call the handlers
 * directly. Steps: form -> waiting (web flow: Google's answer comes through
 * the platform; the plugin tells with login_status) or paste (loopback flow).
 */
class GcalLogin extends HTMLElement {
  upgradeEmail = '';
  values = { client_id: '', client_secret: '' };
  readOnly = false;
  info = null; // {redirect_uri, usable, hint} of the platform, for the display
  saved = { web: false, loopback: false };
  step = 'form';
  session = null; // {session, auth_url, flow}
  pasted = '';
  busy = false;
  message = null;
  inputs = {};

  async connectedCallback() {
    this.attachShadow({ mode: 'open' });
    await loadTexts();
    try {
      const list = await call('list');
      this.saved = { web: Boolean(list.client_saved_web), loopback: Boolean(list.client_saved_loopback) };
    } catch {
      this.saved = { web: false, loopback: false };
    }
    await this.loadInfo();
    this.render();
  }

  disconnectedCallback() {
    this.stopPolling();
  }

  /** The platform's redirect address (and a state we do not use here: start asks again). */
  async loadInfo() {
    try {
      this.info = await call('oauth_redirect_uri');
    } catch {
      this.info = null;
    }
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
      if (ev.key === 'Enter') {
        ev.preventDefault();
        if (this.step === 'paste') this.finish();
        else if (this.step === 'form') this.start('web');
      }
    });
    return el('label', { className: 'field', htmlFor: id }, el('span', { className: 'meta', textContent: tr(labelKey) }), input);
  }

  render() {
    const parts = [el('style', { textContent: style }), ...messageNodes(this.message)];
    parts.push(this.step === 'form' ? this.form() : this.step === 'waiting' ? this.waiting() : this.paste());
    this.shadowRoot.replaceChildren(...parts);
  }

  /** The client fields of one flow; none for an upgrade (the account's own client is used). */
  clientFields(flow, helpKey) {
    if (this.upgradeEmail) return [];
    const fields = [this.field('client_id', 'googlecalendar.add.client_id', { placeholder: '123456789-abc.apps.googleusercontent.com' }),
      this.field('client_secret', 'googlecalendar.add.client_secret', { placeholder: 'GOCSPX-…' })];
    if (this.saved[flow]) {
      return [el('p', { textContent: tr('googlecalendar.add.client_saved') }),
        el('details', {}, el('summary', { textContent: tr('googlecalendar.add.other_client') }), ...fields)];
    }
    return [el('p', { className: 'meta', textContent: tr(helpKey) }), ...fields];
  }

  redirectBox() {
    const info = this.info;
    const parts = [];
    if (info && info.redirect_uri) {
      const input = el('input', { type: 'text', readOnly: true, className: 'wide', value: info.redirect_uri });
      input.addEventListener('focus', () => input.select());
      const copy = button(tr('googlecalendar.add.copy'), () => {
        const ok = copyInput(input);
        this.message = { kind: ok ? 'ok' : 'error', text: tr(ok ? 'googlecalendar.add.copied' : 'googlecalendar.add.copy_manual') };
        this.render();
      });
      parts.push(el('p', { className: 'meta', textContent: tr('googlecalendar.add.redirect_help') }), el('div', { className: 'row' }, input, copy));
    }
    const hint = info && HINTS[info.hint];
    if (hint) {
      parts.push(el('p', { className: info.usable ? 'meta' : 'notice', role: 'status', textContent: tr(hint) }));
    } else if (!info) {
      parts.push(el('p', { className: 'notice', role: 'status', textContent: tr(HINTS.invalid_host) }));
    }
    return parts;
  }

  form() {
    const webOK = Boolean(this.info && this.info.usable);
    const go = button(tr(this.busy ? 'googlecalendar.add.busy' : 'googlecalendar.add.signin'), () => this.start('web'), 'primary');
    go.disabled = this.busy || !webOK;
    if (this.upgradeEmail) {
      return el('div', {}, el('p', { className: 'meta', textContent: tr('googlecalendar.ui.upgrade_intro') }),
        el('div', { className: 'row' }, go, button(tr('googlecalendar.add.back'), () => this.close(null))),
        el('details', {}, el('summary', { textContent: tr('googlecalendar.add.more') }),
          el('p', { className: 'meta', textContent: tr('googlecalendar.add.more_help') }),
          el('div', { className: 'row' }, button(tr('googlecalendar.add.loopback_start'), () => this.start('loopback')))));
    }
    const readOnly = el('input', { id: 'f-readonly', type: 'checkbox', checked: this.readOnly });
    readOnly.addEventListener('change', () => { this.readOnly = readOnly.checked; });
    const loopback = button(tr('googlecalendar.add.loopback_start'), () => this.start('loopback'));
    loopback.disabled = this.busy;
    return el('div', {},
      el('p', { className: 'meta', textContent: tr('googlecalendar.add.intro') }),
      ...this.redirectBox(),
      ...this.clientFields('web', 'googlecalendar.add.client_help'),
      el('label', { className: 'check', htmlFor: 'f-readonly' }, readOnly, el('span', { textContent: tr('googlecalendar.add.read_only') })),
      el('div', { className: 'row' }, go),
      el('details', {}, el('summary', { textContent: tr('googlecalendar.add.more') }),
        el('p', { className: 'meta', textContent: tr('googlecalendar.add.more_help') }),
        // The loopback flow needs a Desktop app client: its own fields would be a second set; the same
        // fields serve, the help text says which client type belongs where.
        el('p', { className: 'meta', textContent: tr('googlecalendar.add.client_help_desktop') }),
        el('div', { className: 'row' }, loopback)));
  }

  waiting() {
    const url = el('input', { type: 'text', readOnly: true, className: 'wide', value: this.session.auth_url });
    url.addEventListener('focus', () => url.select());
    const copy = button(tr('googlecalendar.add.copy'), () => {
      const ok = copyInput(url);
      this.message = { kind: ok ? 'ok' : 'error', text: tr(ok ? 'googlecalendar.add.copied' : 'googlecalendar.add.copy_manual') };
      this.render();
    });
    return el('div', {},
      el('p', { role: 'status', textContent: tr('googlecalendar.add.waiting') }),
      el('p', { className: 'meta', textContent: tr(this.opened ? 'googlecalendar.add.waiting_opened' : 'googlecalendar.add.waiting_link') }),
      el('div', { className: 'row' }, url, copy),
      el('div', { className: 'row' }, button(tr('googlecalendar.add.cancel'), () => this.cancel())));
  }

  paste() {
    const url = el('input', { type: 'text', readOnly: true, className: 'wide', value: this.session.auth_url });
    url.addEventListener('focus', () => url.select());
    const copy = button(tr('googlecalendar.add.copy'), () => {
      const ok = copyInput(url);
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
      el('div', { className: 'row' }, go, button(tr('googlecalendar.add.back'), () => this.cancel())));
  }

  /** Ends the login: the dialog (or the overview) is told, with a message to show. */
  close(message) {
    this.stopPolling();
    this.dispatchEvent(new CustomEvent('gcal-login-done', { detail: { message }, bubbles: true, composed: true }));
  }

  cancel() {
    this.stopPolling();
    this.step = 'form';
    this.session = null;
    this.message = null;
    this.render();
  }

  stopPolling() {
    clearInterval(this.pollTimer);
    this.pollTimer = null;
  }

  successText(done) {
    return tr(done.writable ? 'googlecalendar.add.success_write' : 'googlecalendar.add.success_read', { email: done.email, count: done.calendars });
  }

  async start(flow) {
    if (this.busy) return;
    this.message = null;
    const id = this.values.client_id.trim();
    const secret = this.values.client_secret.trim();
    if (!this.upgradeEmail && (!this.saved[flow] || id !== '' || secret !== '')) {
      if (id === '' || secret === '') {
        this.message = { kind: 'error', text: tr('googlecalendar.val.client') };
        this.render();
        return;
      }
    }
    this.busy = true;
    this.render();
    try {
      const payload = { client_id: id, client_secret: secret, flow, read_only: this.readOnly };
      if (this.upgradeEmail) payload.email = this.upgradeEmail;
      if (flow === 'web') {
        // The platform issues the state of this login together with the address.
        const platform = await call('oauth_redirect_uri');
        this.info = platform;
        if (!platform.usable) throw { code: 'plugin_bad_redirect_uri' };
        payload.redirect_uri = platform.redirect_uri;
        payload.state = platform.state;
      }
      this.session = await call('start', payload);
      this.pasted = '';
      if (this.session.flow === 'web') {
        this.step = 'waiting';
        this.opened = false;
        try {
          const res = await window.smarthome.openExternal(this.session.auth_url);
          this.opened = Boolean(res && res.opened);
        } catch {
          this.opened = false; // no user activation left or blocked: the link below does it
        }
        this.pollTimer = setInterval(() => this.poll(), POLL_MS);
      } else {
        this.step = 'paste';
      }
    } catch (e) {
      this.message = { kind: 'error', text: errorText(e) };
    }
    this.busy = false;
    this.render();
  }

  async poll() {
    if (!this.session) return;
    let st;
    try {
      st = await call('login_status', { session: this.session.session });
    } catch {
      return; // try again at the next tick
    }
    if (st.state === 'pending') return;
    this.stopPolling();
    if (st.state === 'ok') {
      this.close({ kind: 'ok', text: this.successText(st) });
      return;
    }
    this.step = 'form';
    this.session = null;
    const known = st.state === 'error' ? codeText(st.error) : codeText('session_expired');
    this.message = { kind: 'error', text: known !== undefined ? known : tr('googlecalendar.err.auth_failed') };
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
      this.busy = false;
      this.close({ kind: 'ok', text: this.successText(done) });
      return;
    } catch (e) {
      this.message = { kind: 'error', text: errorText(e) };
      const code = errorCode(e);
      if (code !== 'bad_redirect' && code !== 'state_mismatch' && code !== 'busy') {
        // The login cannot continue (code used, expired, denied): start again.
        this.step = 'form';
        this.session = null;
      }
    }
    this.busy = false;
    this.render();
  }
}

if (!customElements.get('gcal-login')) customElements.define('gcal-login', GcalLogin);

/** The "Gerät hinzufügen" dialog: the login, then a note that the account is connected. */
class GcalAddPage extends HTMLElement {
  message = null;

  connectedCallback() {
    this.attachShadow({ mode: 'open' });
    this.render();
  }

  render() {
    const parts = [el('style', { textContent: style }), ...messageNodes(this.message)];
    const login = document.createElement('gcal-login');
    login.addEventListener('gcal-login-done', (ev) => {
      this.message = ev.detail && ev.detail.message ? ev.detail.message : null;
      this.render(); // a fresh login form below the success note: another account may follow
    });
    parts.push(login);
    this.shadowRoot.replaceChildren(...parts);
  }
}

if (!customElements.get('gcal-add-page')) customElements.define('gcal-add-page', GcalAddPage);
