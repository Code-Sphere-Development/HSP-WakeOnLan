// @ts-nocheck -- plain browser JS served as-is by the core
// wol-page: the computers of this system (list, wake, remove) and, inside the
// "Gerät hinzufügen" dialog, the form that adds one (wol-add-page). The
// validation of the form mirrors the plugin (config.go, mac.go), which stays
// authoritative. DOM is built with createElement/textContent only.
const PLUGIN_ID = 'wakeonlan';
const REFRESH_MS = 5000;

// --- texts: the plugin's own translations come with the config schema --------

let texts = {};

async function loadTexts() {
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

function tr(key, params) {
  let msg = texts[key];
  if (msg === undefined) {
    const t = window.smarthome && window.smarthome.t;
    msg = (typeof t === 'function' ? t(key) : key) || key;
  }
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
  if (code && texts[`wakeonlan.err.${code}`] !== undefined) return texts[`wakeonlan.err.${code}`];
  return e && e.message ? e.message : String(e);
}

// --- validation, the same rules as the Go parser ------------------------------

/** The normalised MAC (aa:bb:cc:dd:ee:ff) or null. */
export function normalizeMAC(input) {
  const s = String(input).trim();
  let digits;
  if (s.length === 12) digits = s;
  else if (s.length === 17) {
    const sep = s[2];
    if (sep !== ':' && sep !== '-') return null;
    const parts = s.split(sep);
    if (parts.length !== 6 || parts.some((p) => p.length !== 2)) return null;
    digits = parts.join('');
  } else return null;
  if (!/^[0-9a-fA-F]{12}$/.test(digits)) return null;
  digits = digits.toLowerCase();
  if (digits === '000000000000' || digits === 'ffffffffffff') return null;
  return digits.match(/../g).join(':');
}

const isIPv4 = (s) => /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.test(s) && s.split('.').every((p) => Number(p) <= 255 && !/^0\d/.test(p));

/** IPv4, IPv6 (no zone) or an RFC 1123 style hostname (underscores tolerated). */
export function validHost(h) {
  if (h.length === 0 || h.length > 253) return false;
  if (isIPv4(h)) return true;
  if (h.includes(':')) return /^[0-9a-fA-F:.]+$/.test(h) && (h.match(/:/g) || []).length >= 2 && h.length <= 45;
  return h.split('.').every((l) => l.length > 0 && l.length <= 63 && !l.startsWith('-') && !l.endsWith('-') && /^[A-Za-z0-9_-]+$/.test(l));
}

/** Error text per field name for the form values (empty object: valid). */
export function validate(v) {
  const errors = {};
  const name = v.name.trim();
  if (name === '') errors.name = tr('wakeonlan.val.name_required');
  else if ([...name].length > 64) errors.name = tr('wakeonlan.val.name_long');
  else if (/[\u0000-\u001f\u007f-\u009f]/.test(name)) errors.name = tr('wakeonlan.val.name_control');
  if (normalizeMAC(v.mac) === null) errors.mac = tr('wakeonlan.val.mac');
  const host = v.host.trim();
  if (host !== '' && !validHost(host)) errors.host = tr('wakeonlan.val.host');
  const bc = v.broadcast.trim();
  if (bc !== '' && !isIPv4(bc)) errors.broadcast = tr('wakeonlan.val.broadcast');
  if (v.port !== '7' && v.port !== '9') errors.port = tr('wakeonlan.val.port');
  const cp = v.check_port.trim();
  if (cp !== '') {
    if (!/^\d+$/.test(cp) || Number(cp) < 1 || Number(cp) > 65535) errors.check_port = tr('wakeonlan.val.check_port');
    else if (host === '') errors.check_port = tr('wakeonlan.val.check_port_host');
  }
  return errors;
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

/** Computers sorted by name (case-insensitive, natural numbers), then MAC. */
function sortedByName(list) {
  const collator = new Intl.Collator(undefined, { sensitivity: 'base', numeric: true });
  return [...list].sort((a, b) => collator.compare(a.name, b.name) || (a.mac < b.mac ? -1 : a.mac > b.mac ? 1 : 0));
}

function messageNodes(message) {
  if (!message) return [];
  return [el('p', { className: message.kind, role: message.kind === 'error' ? 'alert' : 'status', textContent: message.text })];
}

class WolPage extends HTMLElement {
  data = null; // {devices, shadowed}
  message = null; // {kind: 'error' | 'ok', text}
  confirmMAC = null; // MAC waiting for the removal confirmation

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
      if (!quiet) this.message = { kind: 'error', text: `${tr('wakeonlan.ui.error')}: ${errorText(e)}` };
    }
    this.render();
  }

  render() {
    const parts = [el('style', { textContent: style }), ...messageNodes(this.message)];
    const d = this.data;
    if (d && d.shadowed && d.shadowed.length) {
      parts.push(el('p', { className: 'notice', role: 'status', textContent: tr('wakeonlan.ui.shadowed', { macs: d.shadowed.join(', ') }) }));
    }
    if (d) parts.push(this.table(sortedByName(d.devices)));
    parts.push(el('p', {}, button(tr('wakeonlan.ui.refresh'), () => this.refresh())));
    this.shadowRoot.replaceChildren(...parts);
  }

  table(list) {
    if (list.length === 0) return el('p', { className: 'meta', textContent: tr('wakeonlan.ui.empty') });
    const th = (k) => el('th', { textContent: tr(k) });
    const rows = list.map((c) => {
      const online = c.host === '' ? '' : c.online === null ? tr('wakeonlan.ui.online.unknown') : tr(c.online ? 'wakeonlan.ui.online.yes' : 'wakeonlan.ui.online.no');
      return el('tr', {}, el('td', { textContent: c.name }), el('td', { textContent: c.mac }), el('td', { textContent: c.host }),
        el('td', { textContent: online }), el('td', { textContent: tr(`wakeonlan.ui.source.${c.source}`) }),
        el('td', { className: 'actions' }, ...this.actionsOf(c)));
    });
    return el('div', { className: 'table-wrap' }, el('table', {},
      el('thead', {}, el('tr', {}, th('wakeonlan.ui.col.name'), th('wakeonlan.ui.col.mac'), th('wakeonlan.ui.col.host'),
        th('wakeonlan.ui.col.online'), th('wakeonlan.ui.col.source'), el('th'))),
      el('tbody', {}, ...rows)));
  }

  actionsOf(c) {
    const wake = button(tr('wakeonlan.ui.wake'), () => this.wake(c), 'primary');
    if (c.source === 'config') {
      return [wake, el('span', { className: 'meta', textContent: tr('wakeonlan.ui.in_config') })];
    }
    if (this.confirmMAC === c.mac) {
      return [el('span', { textContent: tr('wakeonlan.ui.remove_confirm', { name: c.name }) }),
        button(tr('wakeonlan.ui.remove_yes'), () => this.remove(c), 'danger'),
        button(tr('wakeonlan.ui.remove_no'), () => { this.confirmMAC = null; this.render(); })];
    }
    return [wake, button(tr('wakeonlan.ui.remove'), () => { this.confirmMAC = c.mac; this.render(); })];
  }

  async wake(c) {
    this.message = null;
    try {
      await call('wake', { mac: c.mac });
      this.message = { kind: 'ok', text: tr('wakeonlan.ui.woken', { name: c.name }) };
    } catch (e) {
      this.message = { kind: 'error', text: errorText(e) };
    }
    await this.refresh(true);
  }

  async remove(c) {
    this.confirmMAC = null;
    this.message = null;
    try {
      await call('remove', { mac: c.mac });
      this.message = { kind: 'ok', text: tr('wakeonlan.ui.removed', { name: c.name }) };
    } catch (e) {
      this.message = { kind: 'error', text: errorText(e) };
    }
    await this.refresh(true);
  }
}

if (!customElements.get('wol-page')) customElements.define('wol-page', WolPage);

/** The form inside the "Gerät hinzufügen" dialog. */
class WolAddPage extends HTMLElement {
  values = { name: '', mac: '', host: '', broadcast: '', port: '9', check_port: '' };
  shown = {}; // errors shown (after the first change of a field or a submit)
  busy = false;
  message = null;

  async connectedCallback() {
    this.attachShadow({ mode: 'open' });
    await loadTexts();
    this.render();
  }

  field(name, labelKey, props = {}) {
    const id = `f-${name}`;
    const input = props.options
      ? el('select', { id }, ...props.options.map((o) => el('option', { value: o, textContent: o, selected: o === this.values[name] })))
      : el('input', { id, type: 'text', value: this.values[name], autocomplete: 'off', spellcheck: false, ...props });
    input.disabled = this.busy;
    const err = this.shown[name];
    if (err) input.setAttribute('aria-invalid', 'true');
    const kids = [el('span', { className: 'meta', textContent: tr(labelKey) }), input];
    if (err) kids.push(el('span', { className: 'error', role: 'alert', textContent: err }));
    input.addEventListener('input', () => {
      this.values[name] = input.value;
      // Live: update this field's message without rebuilding (keeps the focus).
      const msg = validate(this.values)[name];
      this.shown[name] = msg;
      input.toggleAttribute('aria-invalid', Boolean(msg));
      if (msg) input.setAttribute('aria-invalid', 'true');
      let note = input.parentNode.querySelector('.error');
      if (msg) {
        if (!note) { note = el('span', { className: 'error', role: 'alert' }); input.parentNode.append(note); }
        note.textContent = msg;
      } else if (note) note.remove();
    });
    return el('label', { className: 'field', htmlFor: id }, ...kids);
  }

  render() {
    const form = el('form', { noValidate: true },
      this.field('name', 'wakeonlan.add.name', { maxLength: 200, placeholder: 'Büro-PC' }),
      this.field('mac', 'wakeonlan.add.mac', { placeholder: 'aa:bb:cc:dd:ee:ff' }),
      this.field('host', 'wakeonlan.add.host', { placeholder: '192.168.1.20' }),
      this.field('broadcast', 'wakeonlan.add.broadcast', { placeholder: '255.255.255.255' }),
      this.field('port', 'wakeonlan.add.port', { options: ['9', '7'] }),
      this.field('check_port', 'wakeonlan.add.check_port', { inputMode: 'numeric' }),
      el('div', { className: 'row' }, el('button', { type: 'submit', className: 'primary', textContent: tr('wakeonlan.add.submit'), disabled: this.busy })));
    form.addEventListener('submit', (ev) => { ev.preventDefault(); this.submit(); });
    this.shadowRoot.replaceChildren(el('style', { textContent: style }), ...messageNodes(this.message), form);
  }

  async submit() {
    this.message = null;
    this.shown = validate(this.values);
    if (Object.keys(this.shown).length > 0) {
      this.message = { kind: 'error', text: tr('wakeonlan.add.fix') };
      this.render();
      return;
    }
    this.busy = true;
    this.render();
    const v = this.values;
    try {
      const added = await call('add', {
        name: v.name.trim(), mac: v.mac.trim(), host: v.host.trim(), broadcast: v.broadcast.trim(),
        port: Number(v.port), check_port: v.check_port.trim() === '' ? '' : Number(v.check_port)
      });
      this.message = { kind: 'ok', text: tr('wakeonlan.add.success', { name: added.name }) };
      this.values = { name: '', mac: '', host: '', broadcast: '', port: '9', check_port: '' };
      this.shown = {};
    } catch (e) {
      this.message = { kind: 'error', text: errorText(e) };
    }
    this.busy = false;
    this.render();
  }
}

if (!customElements.get('wol-add-page')) customElements.define('wol-add-page', WolAddPage);
