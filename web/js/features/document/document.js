import { h } from '../../core/dom.js';
import { t } from '../../i18n/en.js';
import { copyText } from '../../core/clipboard.js';
import { saveBlob } from '../../core/save.js';
import { Editor } from '../query/editor.js';
import { Find } from '../query/find.js';
import { colorJson, colorXml, format, kindOf } from './format.js';

const CUT = 65535; // characters the grid keeps of a value that is not XML
const COLOR = { json: colorJson, xml: colorXml };

// DocumentTab shows one value of a result, or the XML of a plan, to read:
// laid out and colored, with Find.
export class DocumentTab {
  // kind is 'xml', 'json' or 'text'; without it the text decides.
  constructor({ id, profile, db, name, text, kind, whole = false, onChange }) {
    Object.assign(this, { id, profile, db, name, text, onChange });
    this.kind = 'document';
    this.session = null;
    this.running = false;
    this.totalRows = 0;
    this.caps = null;
    this.what = kind || kindOf(text);
    this.status = { text: t.docLength(text.length), kind: '' };

    const b = (label, title, fn, cls = null) => h('button', { class: cls, text: label, title, onclick: fn });
    this.btnFormat = b(t.docFormatted, t.docFormattedTitle, () => this.show(!this.formatted), 'toggle');
    this.btnFormat.hidden = this.what === 'text';
    this.el = h('div', { class: 'workspace document-ws' }, h('div', { class: 'dg-bar' },
      h('b', { text: t.docKinds[this.what] }), h('span', { class: 'sep' }), this.btnFormat,
      b(t.docCopy, t.docCopyTitle, () => this.copy()), b(t.docSave, t.docSaveTitle, () => this.save())));
    if (!whole && this.what !== 'xml' && text.length >= CUT) this.el.append(h('div', { class: 'dg-notice', text: t.docCut }));
    this.pane = h('section', { class: 'editor-pane' });
    this.el.append(this.pane);
    this.editor = new Editor(this.pane, '', { readOnly: true, color: COLOR[this.what] || null });
    this.find = new Find(this.editor);
    this.show(true);
  }

  get title() { return this.name; }
  get label() { return t.docReadOnly; }
  get canPlan() { return false; }
  elapsedMs() { return 0; }
  focus() { this.editor.focus(); }
  execute() {}
  cancel() {}
  toggleResults() {}
  toggleActualPlan() {}
  lost() {}
  close() { this.find.dispose(); this.editor.dispose(); }

  show(formatted) {
    this.formatted = formatted;
    this.btnFormat.setAttribute('aria-pressed', String(formatted));
    this.editor.setValue(formatted ? format(this.what, this.text) : this.text);
    this.editor.ta.setSelectionRange(0, 0);
    this.editor.ta.scrollTop = 0;
    if (this.find.isOpen) this.find.refresh();
  }

  setStatus(text, kind = '') { this.status = { text, kind }; this.onChange(this, 'status'); }

  // copy and save take what is shown.
  async copy() {
    try { await copyText(this.editor.getValue()); this.setStatus(t.docCopied); } catch { this.setStatus(t.noClipboard, 'error'); }
  }

  save() {
    const ext = { xml: 'xml', json: 'json', text: 'txt' }[this.what];
    const name = `${this.name.replace(/[\\/:*?"<>|\s]+/g, '_').replace(/\.\w{2,7}$/, '')}.${ext}`;
    // JSON has no byte order mark (RFC 8259).
    saveBlob(name, new Blob([this.editor.getValue()], { type: 'text/plain;charset=utf-8' }));
    this.setStatus(t.fileSaved(name));
  }
}
