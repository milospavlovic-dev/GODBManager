import { h } from '../../core/dom.js';
import { t } from '../../i18n/en.js';
import { onEscape } from '../../ui/escape.js';

// Query options (ADR-0010 §2) of a tab: set has the SET options that are not
// at their default, by the ids the engine gives; the others belong to the
// application.
const KEY = 'godbm.queryOptions';
export const DEFAULTS = Object.freeze({ set: {}, timeout: 0, text: false, maxChars: 256 });

const whole = (v, min, max, def) => (Number.isInteger(v) && v >= min && v <= max ? v : def);

// clean takes what was saved, perhaps by an older version.
export function cleanOptions(o) {
  const set = {};
  for (const [k, v] of Object.entries(o?.set || {})) if (typeof v === 'string') set[k] = v;
  return { set, timeout: whole(o?.timeout, 0, 86400, 0), text: o?.text === true, maxChars: whole(o?.maxChars, 30, 65535, 256) };
}

// ownDefaults are the options that new tabs get.
export function ownDefaults() {
  try { return cleanOptions(JSON.parse(localStorage.getItem(KEY))); } catch { return cleanOptions(null); }
}

const labelOf = (o, v) => o.choices?.find((c) => c.value === v)?.label ?? v;

// changedOptions names the options that make a tab behave unlike SSMS.
export function changedOptions(options, list = []) {
  const out = list.filter((o) => o.id in options.set).map((o) => `${o.label.replace(/^SET /, '')} ${labelOf(o, options.set[o.id])}`);
  if (options.timeout) out.push(t.qoTimeoutMark(options.timeout));
  return out;
}

// optionsDialog edits them. list and presets come from the engine. Resolves
// with the new options or null.
export function optionsDialog({ options, list = [], presets = [] }) {
  return new Promise((resolve) => {
    const done = (v) => { dlg.close(); dlg.remove(); resolve(v); };
    const fields = new Map();
    const num = (id, min, max, value) => h('input', { id: 'qo-' + id, type: 'number', min: String(min), max: String(max), step: '1', required: true, value: String(value) });
    const row = (label, el, hint) => h('label', { class: 'qo-row', for: el.id, title: hint || null }, h('span', { text: label }), el);
    const field = (o) => {
      const el = o.choices ? h('select', { id: 'qo-' + o.id }, o.choices.map((c) => h('option', { value: c.value, text: c.label }))) : num(o.id, o.min, o.max, o.default);
      fields.set(o.id, { o, el });
      el.addEventListener('input', mark);
      return row(o.label, el, o.hint);
    };
    const timeout = num('timeout', 0, 86400, options.timeout);
    const maxChars = num('maxchars', 30, 65535, options.maxChars);
    const to = h('select', { id: 'qo-to' }, h('option', { value: '', text: t.qoGrid }), h('option', { value: 'text', text: t.qoText }));
    const mine = h('input', { type: 'checkbox', id: 'qo-mine' });
    const groups = [...new Set(list.map((o) => o.group))];
    const group = (name, rows) => h('fieldset', { class: 'qo-group' }, h('legend', { text: name }), rows);
    const body = h('div', { class: 'qo-groups' },
      group(t.qoResults, [row(t.qoTo, to), row(t.qoMaxChars, maxChars, t.qoMaxCharsHint), row(t.qoTimeout, timeout, t.qoTimeoutHint)]),
      groups.map((g) => group(g, list.filter((o) => o.group === g).map(field))));

    function fill(set) {
      for (const [id, { o, el }] of fields) el.value = set[id] ?? o.default;
      mark();
    }
    // mark makes the ones that are not at their default stand out.
    function mark() { for (const { o, el } of fields.values()) el.closest('.qo-row').classList.toggle('changed', el.value !== o.default); }

    to.value = options.text ? 'text' : '';
    fill(options.set);
    const form = h('form', { onsubmit: (e) => {
      e.preventDefault();
      const set = {};
      for (const [id, { o, el }] of fields) { const v = o.choices ? el.value : String(+el.value); if (v !== o.default) set[id] = v; }
      const out = cleanOptions({ set, timeout: +timeout.value, text: to.value === 'text', maxChars: +maxChars.value });
      if (mine.checked) localStorage.setItem(KEY, JSON.stringify(out));
      done(out);
    } },
    h('div', { class: 'dg-dialog-body' }, body,
      h('div', { class: 'qo-presets' },
        h('button', { type: 'button', text: t.qoReset, title: t.qoResetHint, onclick: () => { fill({}); timeout.value = '0'; maxChars.value = '256'; to.value = ''; } }),
        presets.map((p) => h('button', { type: 'button', text: p.label, title: p.hint, onclick: () => fill(p.values) })),
        h('span', { class: 'spacer' }), h('label', { class: 'gs-check', for: 'qo-mine' }, mine, t.qoMine))),
    h('div', { class: 'dialog-buttons' }, h('span', { class: 'spacer' }), h('button', { class: 'primary', text: t.ok }), h('button', { type: 'button', text: t.cancel, onclick: () => done(null) })));
    const dlg = h('dialog', { class: 'connect-dialog dg-dialog qo-dialog', 'aria-label': t.queryOptions }, h('div', { class: 'dialog-title', text: t.queryOptions }), form);
    onEscape(dlg, () => { done(null); });
    document.body.append(dlg);
    dlg.showModal();
    to.focus();
  });
}
