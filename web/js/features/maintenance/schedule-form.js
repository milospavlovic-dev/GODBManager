import { h } from '../../core/dom.js';
import { t } from '../../i18n/en.js';
import { checkBox } from './dialog.js';
import { repeats, withKind } from './plan-model.js';

// scheduleForm edits a schedule in place, inside box. custom: the kind
// "made elsewhere" can be chosen, as it is what the server has.
// onChange(schedule) is called after every change; another kind is another
// object.
export function scheduleForm(box, s, custom, onChange) {
  const M = t.mp;
  const set = (key, get) => (e) => { s[key] = get(e.target); onChange(s); };
  const row = (id, text, control) => { control.id = id; return [h('label', { for: id, text }), control]; };
  const select = (options, value, onchange) => { const e = h('select', { onchange }, options.map(([v, text]) => h('option', { value: v, text }))); e.value = String(value); return e; };
  const time = (value, key) => { const e = h('input', { type: 'time', oninput: set(key, (x) => x.value) }); e.value = value || ''; return e; };
  const kinds = Object.entries(M.kinds).filter(([k]) => k !== 'custom' || custom);
  const out = row('mp-kind', M.schedule, select(kinds, s.kind, (e) => {
    const next = withKind(s, e.target.value);
    onChange(next);
    scheduleForm(box, next, custom, onChange);
    box.querySelector('#mp-kind').focus();
  }));
  if (M.every[s.kind]) {
    const every = h('input', { type: 'number', min: '1', max: '100', oninput: set('every', (x) => Number(x.value) || 0) });
    every.value = s.every;
    out.push(...row('mp-every', M.every[s.kind], every));
    if (s.kind === 'weekly') {
      out.push(h('span', { text: M.onDays }), h('div', { class: 'mp-days' }, [1, 2, 3, 4, 5, 6, 0].map((d) => {
        const c = checkBox(M.days[d], null, !!s.days?.includes(d));
        c.box.addEventListener('change', () => { s.days = [0, 1, 2, 3, 4, 5, 6].filter((x) => (x === d ? c.box.checked : s.days?.includes(x))); onChange(s); });
        return c.label;
      })));
    }
    const repeat = [...new Set([...repeats, s.repeat || 0])].sort((a, b) => a - b).map((n) => [n, n ? M.everyMinutes(n) : M.once]);
    if (s.kind === 'monthly') out.push(...row('mp-day', M.dayOfMonth, select([...Array.from({ length: 28 }, (_, d) => [d + 1, d + 1]), [0, M.lastDay]], s.day || 0, set('day', (x) => Number(x.value)))), h('span'), h('span'));
    out.push(...row('mp-time', M.time, time(s.time, 'time')), h('span'), h('span'),
      ...row('mp-repeat', M.repeat, select(repeat, s.repeat || 0, (e) => { s.repeat = Number(e.target.value); until.disabled = !s.repeat; onChange(s); })));
    const until = time(s.until, 'until');
    until.disabled = !s.repeat;
    out.push(...row('mp-until', M.until, until));
  }
  box.replaceChildren(...out);
}
