import { h } from '../../core/dom.js';
import { api } from '../../core/api.js';
import { copyText } from '../../core/clipboard.js';
import { envBadge } from '../../core/env.js';
import { t } from '../../i18n/en.js';
import { sure } from '../../ui/sure.js';
import { onEscape } from '../../ui/escape.js';

// keepClosed keeps the text of a closed tab. The answer is not waited for:
// closing a tab must not depend on it.
export function keepClosed(entry) {
  api('POST', '/api/history', entry).catch((e) => console.warn('the closed tab was not kept in the history', e));
}

const p = (n) => String(n).padStart(2, '0');
const clock = (d) => `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
const day = (d) => `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`;
const took = (ms = 0) => (ms < 1000 ? `${ms} ms` : ms < 60000 ? `${(ms / 1000).toFixed(1)} s` : `${Math.floor(ms / 60000)} min ${Math.round(ms % 60000 / 1000)} s`);

// historyDialog shows what was run, newest first, with a search. Resolves
// with the entry to open in a new query window, or null.
export function historyDialog() {
  return new Promise((resolve) => {
    let entries = [], selected = -1, asked = 0, full = null, timer = 0;
    const done = (v) => { clearTimeout(timer); asked = -1; dlg.close(); dlg.remove(); resolve(v); };
    const input = h('input', { type: 'search', placeholder: t.historySearch, 'aria-label': t.historySearch, spellcheck: 'false', autocomplete: 'off' });
    const list = h('ul', { class: 'hist-list', role: 'listbox', tabindex: '0', 'aria-label': t.history });
    const text = h('pre', { class: 'dg-script hist-text', tabindex: '0' });
    const note = h('span', { class: 'muted', role: 'status' });
    const btnOpen = h('button', { class: 'primary', text: t.historyOpen, onclick: () => open() });
    const btnCopy = h('button', { text: t.copyScript, onclick: () => { if (full) copyText(full.sql); } });
    const btnClear = h('button', { text: t.historyClear, onclick: async () => {
      if (!await sure('clear', t.historyConfirmClear)) return;
      try { await api('DELETE', '/api/history'); await load(); } catch (e) { note.textContent = e.message; }
    } });

    async function load() {
      const n = ++asked;
      try {
        const r = await api('GET', '/api/history?q=' + encodeURIComponent(input.value.trim()));
        if (n !== asked) return;
        entries = r.entries;
        note.textContent = t.historyCount(entries.length, r.more);
        let last = '';
        list.replaceChildren(...entries.flatMap((e, i) => {
          const d = new Date(e.time), today = day(d);
          const state = e.state || 'unfinished';
          const li = h('li', { role: 'option', id: 'hist-' + i, class: 'st-' + state, onclick: () => select(i), ondblclick: () => { select(i); open(); } },
            h('div', { class: 'hist-sql', text: e.sql }),
            h('div', { class: 'hist-info' }, envBadge(e.profile, true),
              h('span', { class: 'hist-state', text: t.historyStates[state] }), ' · ',
              [clock(d), [e.server, e.database].filter(Boolean).join('.'), e.state && e.state !== 'closed' && took(e.ms), e.rows && t.historyRows(e.rows)].filter(Boolean).join(' · ')));
          const head = today === last ? [] : [h('li', { class: 'hist-day', role: 'presentation', text: today })];
          last = today;
          return [...head, li];
        }));
        list.scrollTop = 0;
        selected = -1;
        select(entries.length ? 0 : -1);
      } catch (e) { if (n === asked) note.textContent = e.message; }
    }

    async function select(i) {
      if (i === selected && i >= 0) return;
      selected = i;
      full = null;
      list.querySelector('[aria-selected]')?.removeAttribute('aria-selected');
      btnOpen.disabled = btnCopy.disabled = true;
      list.setAttribute('aria-activedescendant', i < 0 ? '' : 'hist-' + i);
      if (i < 0) { text.textContent = ''; return; }
      const li = list.querySelector('#hist-' + i);
      li.setAttribute('aria-selected', 'true');
      li.scrollIntoView({ block: 'nearest' });
      const { id } = entries[i];
      try {
        const e = await api('GET', '/api/history/' + id);
        if (entries[selected]?.id !== id) return;
        full = e;
        text.textContent = (e.cut ? t.historyCut + '\n\n' : '') + e.sql;
        text.scrollTop = 0;
        btnOpen.disabled = btnCopy.disabled = !!e.cut;
      } catch (e) { if (entries[selected]?.id === id) text.textContent = e.message; }
    }

    // open waits for the text of an entry that was just selected.
    async function open() {
      const e = entries[selected];
      if (!e) return;
      for (let i = 0; !full && i < 100 && entries[selected] === e; i++) await new Promise((r) => setTimeout(r, 20));
      if (full && !full.cut && full.id === e.id && dlg.isConnected) done(full);
    }

    const move = (e) => {
      const to = { ArrowDown: selected + 1, ArrowUp: selected - 1, PageDown: selected + 8, PageUp: selected - 8 }[e.key];
      if (to !== undefined) { e.preventDefault(); if (entries.length) select(Math.min(Math.max(to, 0), entries.length - 1)); }
      else if (e.key === 'Enter') { e.preventDefault(); open(); }
    };
    input.addEventListener('keydown', move);
    list.addEventListener('keydown', move);
    input.addEventListener('input', () => { clearTimeout(timer); timer = setTimeout(load, 200); });

    const dlg = h('dialog', { class: 'connect-dialog dg-dialog hist-dialog', 'aria-label': t.history },
      h('div', { class: 'dialog-title', text: t.history }),
      h('div', { class: 'dg-dialog-body' }, input, h('div', { class: 'hist-main' }, list, text)),
      h('div', { class: 'dialog-buttons' }, btnClear, note, h('span', { class: 'spacer' }), btnCopy, btnOpen, h('button', { text: t.close, onclick: () => done(null) })));
    onEscape(dlg, () => { done(null); });
    document.body.append(dlg);
    dlg.showModal();
    input.focus();
    load();
  });
}
