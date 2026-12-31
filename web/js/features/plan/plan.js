import { h } from '../../core/dom.js';
import { t } from '../../i18n/en.js';

// Graphical execution plans from SQL Server showplan XML, laid out the way
// SSMS draws them: the statement on the left, the operators that feed it to
// the right, arrows that get thicker with more rows. The XML is parsed with
// DOMParser and only ever shown through textContent.

const NS = 'http://schemas.microsoft.com/sqlserver/2004/07/showplan';
const SVG = 'http://www.w3.org/2000/svg';
const NODE_W = 150;
const GAP_X = 56;
const GAP_Y = 22;

const kids = (el, name) => [...el.children].filter((c) => !name || c.localName === name);
const kid = (el, name) => el && [...el.children].find((c) => c.localName === name);
const attr = (el, name) => el?.getAttribute(name) ?? null;
const num = (v) => (v === null || v === undefined || v === '' ? null : Number(v));

// Icons are drawn by GODBManager (no SSMS artwork): a glyph per family.
function glyph(op) {
  const p = op.toLowerCase();
  if (p.includes('seek')) return '⇥';
  if (p.includes('scan')) return '▤';
  if (p.includes('lookup')) return '⤷';
  if (p.includes('nested loops') || p.includes('merge join') || p.includes('hash match') || p.includes('adaptive join')) return '⋈';
  if (p.includes('sort')) return '⇅';
  if (p.includes('aggregate') || p.includes('stream')) return 'Σ';
  if (p.includes('compute')) return 'ƒ';
  if (p.includes('filter')) return '▽';
  if (p.includes('parallelism')) return '⇶';
  if (p.includes('spool')) return '⟲';
  if (p.includes('top')) return '⤒';
  if (p.includes('concatenation')) return '⊕';
  if (p.includes('insert') || p.includes('update') || p.includes('delete') || p.includes('merge')) return '✎';
  if (p.includes('constant')) return '≡';
  return '◇';
}

// Text for the warning elements SQL Server writes; others by their name.
function warningTexts(w) {
  if (!w) return [];
  const out = [];
  if (attr(w, 'NoJoinPredicate') === 'true') out.push('No Join Predicate');
  if (attr(w, 'UnmatchedIndexes') === 'true') out.push('Unmatched indexes');
  for (const c of kids(w)) {
    switch (c.localName) {
      case 'PlanAffectingConvert':
        out.push(`Type conversion in expression (${attr(c, 'Expression')}) may affect "${attr(c, 'ConvertIssue')}" in query plan choice`);
        break;
      case 'SpillToTempDb':
        out.push(`Operator used tempdb to spill data during execution with spill level ${attr(c, 'SpillLevel')}` +
          (attr(c, 'SpilledThreadCount') ? ` and ${attr(c, 'SpilledThreadCount')} spilled thread(s)` : ''));
        break;
      case 'ColumnsWithNoStatistics':
        out.push('Columns With No Statistics: ' + [...c.getElementsByTagNameNS(NS, 'ColumnReference')].map(colName).join(', '));
        break;
      case 'MemoryGrantWarning':
        out.push(`${attr(c, 'GrantWarningKind')}: requested ${attr(c, 'RequestedMemory')} KB, granted ${attr(c, 'GrantedMemory')} KB, used ${attr(c, 'MaxUsedMemory')} KB`);
        break;
      case 'Wait':
        out.push(`The query had to wait ${attr(c, 'WaitTime')} ms for ${attr(c, 'WaitType')}`);
        break;
      default:
        out.push(c.localName.replace(/([a-z])([A-Z])/g, '$1 $2'));
    }
  }
  return out;
}

function colName(c) {
  return [attr(c, 'Database'), attr(c, 'Schema'), attr(c, 'Table'), attr(c, 'Column')].filter(Boolean).join('.');
}

// operator is the element under RelOp that names the operator (IndexScan,
// Hash, NestedLoops, ...).
function operatorOf(relop) {
  const skip = new Set(['OutputList', 'Warnings', 'MemoryFractions', 'RunTimeInformation', 'RunTimePartitionSummary', 'InternalInfo']);
  return kids(relop).find((c) => !skip.has(c.localName));
}

function childRelOps(relop) {
  const out = [];
  const walk = (el) => { for (const c of el.children) { if (c.localName === 'RelOp') out.push(c); else walk(c); } };
  for (const c of relop.children) if (c.localName !== 'RelOp') walk(c);
  return out;
}

function parseRelOp(el) {
  const op = operatorOf(el);
  const n = {
    el, op,
    physical: attr(el, 'PhysicalOp'), logical: attr(el, 'LogicalOp'),
    subtree: num(attr(el, 'EstimatedTotalSubtreeCost')) || 0,
    estRows: num(attr(el, 'EstimateRows')),
    estExec: 1 + (num(attr(el, 'EstimateRebinds')) || 0) + (num(attr(el, 'EstimateRewinds')) || 0),
    children: childRelOps(el).map(parseRelOp),
  };
  n.cost = Math.max(0, n.subtree - n.children.reduce((s, c) => s + c.subtree, 0));
  const obj = op && kid(op, 'Object');
  if (obj) {
    n.object = [attr(obj, 'Table'), attr(obj, 'Index')].filter(Boolean).join('.') + (attr(obj, 'Alias') ? ' ' + attr(obj, 'Alias') : '');
    n.objectFull = [attr(obj, 'Database'), attr(obj, 'Schema'), attr(obj, 'Table'), attr(obj, 'Index')].filter(Boolean).join('.');
  }
  const rt = kid(el, 'RunTimeInformation');
  if (rt) {
    const threads = kids(rt, 'RunTimeCountersPerThread');
    n.actRows = threads.reduce((s, c) => s + (num(attr(c, 'ActualRows')) || 0), 0);
    n.actExec = threads.reduce((s, c) => s + (num(attr(c, 'ActualExecutions')) || 0), 0);
    const el2 = threads.map((c) => num(attr(c, 'ActualElapsedms'))).filter((v) => v !== null);
    n.elapsed = el2.length ? Math.max(...el2) : null;
    const reads = threads.map((c) => num(attr(c, 'ActualRowsRead'))).filter((v) => v !== null);
    n.rowsRead = reads.length ? reads.reduce((a, b) => a + b, 0) : null;
  }
  n.warnings = [...warningTexts(kid(el, 'Warnings')), ...warningTexts(op && kid(op, 'Warnings'))];
  return n;
}

// parse returns the statements of one showplan document that have a plan.
export function parse(xml) {
  const doc = new DOMParser().parseFromString(xml, 'application/xml');
  if (doc.getElementsByTagName('parsererror').length) throw new Error('The execution plan is not valid XML.');
  const out = [];
  for (const qp of doc.getElementsByTagNameNS(NS, 'QueryPlan')) {
    const stmt = qp.parentElement;
    if (!stmt.localName.startsWith('Stmt')) continue; // e.g. the condition of an IF
    const root = kid(qp, 'RelOp');
    out.push({
      stmt, qp, xml,
      text: (attr(stmt, 'StatementText') || '').trim(),
      type: attr(stmt, 'StatementType') || 'Statement',
      cost: num(attr(stmt, 'StatementSubTreeCost')) || (root ? num(attr(root, 'EstimatedTotalSubtreeCost')) : 0) || 0,
      root: root ? parseRelOp(root) : null,
      warnings: warningTexts(kid(qp, 'Warnings')),
      missing: missingIndexes(qp),
    });
  }
  return out;
}

// missingIndexes reads the optimizer's index suggestions, as SSMS shows
// them: key columns are the equality ones, then the inequality ones.
function missingIndexes(qp) {
  const out = [];
  for (const g of qp.getElementsByTagNameNS(NS, 'MissingIndexGroup')) {
    for (const mi of kids(g, 'MissingIndex')) {
      const cols = { EQUALITY: [], INEQUALITY: [], INCLUDE: [] };
      for (const cg of kids(mi, 'ColumnGroup')) cols[attr(cg, 'Usage')]?.push(...kids(cg, 'Column').map((c) => attr(c, 'Name')));
      out.push({
        impact: attr(g, 'Impact'),
        db: attr(mi, 'Database'), schema: attr(mi, 'Schema'), table: attr(mi, 'Table'),
        keys: [...cols.EQUALITY, ...cols.INEQUALITY], include: cols.INCLUDE,
      });
    }
  }
  return out;
}

export function missingIndexStatement(m) {
  return `CREATE NONCLUSTERED INDEX [<Name of Missing Index, sysname,>]\nON ${m.schema}.${m.table} (${m.keys.join(',')})` +
    (m.include.length ? `\nINCLUDE (${m.include.join(',')})` : '');
}

// missingIndexScript is the "Missing Index Details..." script of SSMS.
export function missingIndexScript(m, source) {
  // A name must not end the comment, nor open another in it.
  const safe = (x) => String(x).replaceAll('*/', '* /').replaceAll('/*', '/ *');
  return `/*\nMissing Index Details from ${safe(source)}\nThe Query Processor estimates that implementing the following index could improve the query cost by ${safe(m.impact)}%.\n*/\n\n` +
    `/*\nUSE ${safe(m.db)}\nGO\n${safe(missingIndexStatement(m))}\n\nGO\n*/\n`;
}

const fmtCost = (v) => (v === null || v === undefined ? '' : String(+v.toPrecision(7)));
const fmtInt = (v) => (v === null || v === undefined ? '' : Math.round(v).toLocaleString('en-US'));
const pct = (part, whole) => (whole > 0 ? Math.round((part / whole) * 100) : 0);

// PlanView shows the plans of one execution in the Execution plan tab.
export class PlanView {
  // opts: onMissingIndex(m), onShowXml(xml, n), source() → "SQLQuery1.sql - server.db (login (spid))"
  constructor(el, opts) {
    Object.assign(this, opts);
    this.el = el;
    this.zoom = 1;
    this.tip = h('div', { class: 'plan-tip', role: 'tooltip', hidden: true });
    this.bar = h('div', { class: 'plan-bar' },
      h('button', { text: '−', title: t.zoomOut, 'aria-label': t.zoomOut, onclick: () => this.setZoom(this.zoom / 1.25) }),
      this.zoomBtn = h('button', { text: '100%', title: t.zoomReset, onclick: () => this.setZoom(1) }),
      h('button', { text: '+', title: t.zoomIn, 'aria-label': t.zoomIn, onclick: () => this.setZoom(this.zoom * 1.25) }));
    this.list = h('div', { class: 'plan-list', tabindex: '-1' });
    el.append(this.bar, this.list);
    document.body.append(this.tip);
    this.list.addEventListener('wheel', (e) => {
      if (!e.ctrlKey) return;
      e.preventDefault();
      this.setZoom(this.zoom * (e.deltaY < 0 ? 1.1 : 1 / 1.1));
    }, { passive: false });
    this.clear();
  }

  get count() { return this.stmts.length; }

  clear() {
    this.stmts = [];
    this.pending = []; // layouts waiting until the tab is visible (sizes are 0 before)
    this.batches = new Map(); // batch number → statements, for the relative cost
    this.list.replaceChildren();
    this.hideTip();
  }

  dispose() { this.tip.remove(); }

  setZoom(z) {
    this.zoom = Math.min(2, Math.max(0.25, z));
    this.zoomBtn.textContent = Math.round(this.zoom * 100) + '%';
    for (const c of this.list.querySelectorAll('.plan-canvas')) c.style.zoom = this.zoom;
  }

  // add shows one showplan document; batch is the batch it belongs to.
  add(xml, batch) {
    let stmts;
    try { stmts = parse(xml); } catch (e) {
      this.list.append(h('div', { class: 'plan-error', text: e.message }));
      return;
    }
    const group = this.batches.get(batch) || [];
    this.batches.set(batch, group);
    for (const s of stmts) {
      s.n = this.stmts.length + 1;
      this.stmts.push(s);
      group.push(s);
      this.list.append(this.renderStatement(s));
    }
    const total = group.reduce((a, s) => a + s.cost, 0);
    for (const s of group) s.head.textContent = t.planQueryHeader(s.n, pct(s.cost, total));
    this.flush();
  }

  // flush lays out the plans added while the tab was hidden; the owner
  // calls it when the tab is shown.
  flush() {
    if (!this.el.offsetParent || !this.pending.length) return;
    const p = this.pending;
    this.pending = [];
    p.forEach((f) => f());
  }

  renderStatement(s) {
    s.head = h('div', { class: 'plan-head' });
    const sec = h('section', { class: 'plan-stmt' }, s.head, h('div', { class: 'plan-text', text: s.text, title: s.text }));
    for (const m of s.missing) {
      sec.append(h('button', {
        class: 'plan-missing', title: t.missingIndexDetails,
        text: `Missing Index (Impact ${m.impact}): ${missingIndexStatement(m).replace(/\n/g, ' ')}`,
        onclick: () => this.onMissingIndex(m),
      }));
    }
    if (!s.root) return sec;
    const canvas = h('div', { class: 'plan-canvas', style: { zoom: this.zoom } });
    sec.append(h('div', { class: 'plan-scroll' }, canvas));
    sec.addEventListener('contextmenu', (e) => { e.preventDefault(); this.menu(s, e.clientX, e.clientY); });
    // The statement itself is the first node, as in SSMS.
    const top = { statement: s, physical: s.type, cost: 0, subtree: s.cost, children: [s.root], warnings: s.warnings };
    this.pending.push(() => this.layout(canvas, top, s));
    return sec;
  }

  layout(canvas, top, s) {
    const total = s.root.subtree || s.cost;
    const nodes = [];
    const make = (n, depth) => {
      n.depth = depth;
      n.div = this.renderNode(n, total);
      canvas.append(n.div);
      nodes.push(n);
      n.children.forEach((c) => make(c, depth + 1));
    };
    make(top, 0);
    for (const n of nodes) n.h = n.div.offsetHeight;
    const place = (n, y) => {
      n.x = 8 + n.depth * (NODE_W + GAP_X);
      n.y = y;
      let next = y;
      for (const c of n.children) next = place(c, next);
      return Math.max(next, y + n.h + GAP_Y);
    };
    const height = place(top, 8);
    let width = 0;
    for (const n of nodes) {
      n.div.style.left = n.x + 'px';
      n.div.style.top = n.y + 'px';
      width = Math.max(width, n.x + NODE_W + 8);
    }
    const svg = document.createElementNS(SVG, 'svg');
    svg.setAttribute('class', 'plan-arrows');
    svg.setAttribute('width', width);
    svg.setAttribute('height', height);
    for (const n of nodes) for (const c of n.children) svg.append(this.arrow(n, c));
    canvas.prepend(svg);
    canvas.style.width = width + 'px';
    canvas.style.height = height + 'px';
  }

  // arrow goes from a child to its parent, thicker for more rows.
  arrow(parent, c) {
    const rows = c.actRows ?? (c.estRows ?? 0) * (c.estExec || 1);
    const w = Math.min(12, 1 + Math.log10(1 + rows) * 1.6);
    const y1 = c.y + 18, y2 = parent.y + 18;
    const x1 = c.x + NODE_W / 2 - 20, x2 = parent.x + NODE_W / 2 + 20;
    const mid = x1 - GAP_X / 2 - 10;
    const g = document.createElementNS(SVG, 'g');
    const d = `M${x1},${y1} H${mid} V${y2} H${x2 + 7}`;
    const line = document.createElementNS(SVG, 'path');
    line.setAttribute('d', d);
    line.setAttribute('class', 'plan-line');
    line.setAttribute('stroke-width', w.toFixed(1));
    const head = document.createElementNS(SVG, 'path');
    head.setAttribute('d', `M${x2},${y2} l9,-${4 + w / 2} v${8 + w} z`);
    head.setAttribute('class', 'plan-head-arrow');
    const hit = document.createElementNS(SVG, 'path');
    hit.setAttribute('d', d);
    hit.setAttribute('class', 'plan-hit');
    hit.addEventListener('mouseenter', (e) => this.showTip(this.arrowProps(c), e));
    hit.addEventListener('mousemove', (e) => this.moveTip(e));
    hit.addEventListener('mouseleave', () => this.hideTip());
    g.append(line, head, hit);
    return g;
  }

  renderNode(n, total) {
    const lines = [h('div', { class: 'plan-op', text: n.physical })];
    if (n.logical && n.logical !== n.physical && !n.statement) lines.push(h('div', { text: `(${n.logical})` }));
    if (n.object) lines.push(h('div', { class: 'plan-obj', text: n.object }));
    lines.push(h('div', { text: `Cost: ${pct(n.cost, total)} %` }));
    if (n.elapsed !== null && n.elapsed !== undefined) lines.push(h('div', { text: (n.elapsed / 1000).toFixed(3) + 's' }));
    if (n.actRows !== undefined && n.estRows !== null && !n.statement) {
      const est = n.estRows * (n.estExec || 1);
      lines.push(h('div', { class: 'plan-rows', text: `${fmtInt(n.actRows)} of ${fmtInt(est)} (${pct(n.actRows, est)}%)` }));
    }
    const icon = h('div', { class: 'plan-icon' + (n.statement ? ' stmt' : ''), text: n.statement ? '▶' : glyph(n.physical || '') },
      n.warnings.length ? h('span', { class: 'plan-warn', text: '⚠', 'aria-label': t.warnings }) : null);
    const div = h('div', { class: 'plan-node', tabindex: '0' }, icon, ...lines);
    div.addEventListener('mouseenter', (e) => this.showTip(n.statement ? this.stmtProps(n.statement) : this.nodeProps(n), e));
    div.addEventListener('mousemove', (e) => this.moveTip(e));
    div.addEventListener('mouseleave', () => this.hideTip());
    div.addEventListener('focus', () => {
      const r = div.getBoundingClientRect();
      this.showTip(n.statement ? this.stmtProps(n.statement) : this.nodeProps(n), { clientX: r.right, clientY: r.top });
    });
    div.addEventListener('blur', () => this.hideTip());
    return div;
  }

  // ---- tooltips (the SSMS operator tooltip) ----
  nodeProps(n) {
    const a = (k) => attr(n.el, k);
    const rows = [
      ['Physical Operation', n.physical], ['Logical Operation', n.logical],
      ['Estimated Execution Mode', a('EstimatedExecutionMode')],
      ['Actual Execution Mode', kid(n.el, 'RunTimeInformation') ? kid(kid(n.el, 'RunTimeInformation'), 'RunTimeCountersPerThread')?.getAttribute('ActualExecutionMode') : null],
      ['Actual Number of Rows', n.actRows !== undefined ? fmtInt(n.actRows) : null],
      ['Number of Rows Read', n.rowsRead !== null && n.rowsRead !== undefined ? fmtInt(n.rowsRead) : null],
      ['Actual Number of Executions', n.actExec !== undefined ? fmtInt(n.actExec) : null],
      ['Actual Elapsed Time (ms)', n.elapsed !== null && n.elapsed !== undefined ? String(n.elapsed) : null],
      ['Estimated I/O Cost', fmtCost(num(a('EstimateIO')))], ['Estimated CPU Cost', fmtCost(num(a('EstimateCPU')))],
      ['Estimated Operator Cost', `${fmtCost(n.cost)} (${pct(n.cost, this.totalFor(n))}%)`],
      ['Estimated Subtree Cost', fmtCost(n.subtree)],
      ['Estimated Number of Executions', fmtCost(n.estExec)],
      ['Estimated Number of Rows', fmtCost(n.estRows)],
      ['Estimated Number of Rows to be Read', a('EstimatedRowsRead')],
      ['Estimated Row Size', a('AvgRowSize') ? a('AvgRowSize') + ' B' : null],
      ['Ordered', n.op?.getAttribute('Ordered')], ['Parallel', a('Parallel') === 'true' ? 'True' : 'False'],
      ['Node ID', a('NodeId')],
    ];
    const blocks = [];
    if (n.objectFull) blocks.push(['Object', n.objectFull]);
    const out = kid(n.el, 'OutputList');
    if (out && out.children.length) blocks.push(['Output List', kids(out, 'ColumnReference').map(colName).join('\n')]);
    const pred = n.op && kid(n.op, 'Predicate');
    if (pred) blocks.push(['Predicate', attr(kid(pred, 'ScalarOperator'), 'ScalarString') || '']);
    const seek = n.op && (kid(n.op, 'SeekPredicates'));
    if (seek) blocks.push(['Seek Predicates', [...seek.getElementsByTagNameNS(NS, 'ScalarOperator')].map((s) => attr(s, 'ScalarString')).filter(Boolean).join(', ')]);
    if (n.warnings.length) blocks.push(['Warnings', n.warnings.join('\n')]);
    return { title: n.physical, rows, blocks };
  }

  stmtProps(s) {
    const qp = s.qp;
    const a = (k) => attr(qp, k);
    const mg = kid(qp, 'MemoryGrantInfo');
    const rows = [
      ['Cached plan size', a('CachedPlanSize') ? a('CachedPlanSize') + ' KB' : null],
      ['Compile Time (ms)', a('CompileTime')], ['Compile CPU (ms)', a('CompileCPU')], ['Compile Memory (KB)', a('CompileMemory')],
      ['Degree of Parallelism', a('DegreeOfParallelism')],
      ['Memory Grant (KB)', a('MemoryGrant') || attr(mg, 'GrantedMemory')],
      ['Estimated Subtree Cost', fmtCost(s.cost)],
      ['Estimated Number of Rows', attr(s.stmt, 'StatementEstRows')],
      ['Optimization Level', attr(s.stmt, 'StatementOptmLevel')],
      ['Reason For Early Termination', attr(s.stmt, 'StatementOptmEarlyAbortReason')],
      ['Non-Parallel Plan Reason', a('NonParallelPlanReason')],
      ['Cardinality Estimation Model', attr(s.stmt, 'CardinalityEstimationModelVersion')],
      ['Query Hash', attr(s.stmt, 'QueryHash')], ['Query Plan Hash', attr(s.stmt, 'QueryPlanHash')],
    ];
    const blocks = [['Statement', s.text.length > 600 ? s.text.slice(0, 600) + '…' : s.text]];
    if (s.warnings.length) blocks.push(['Warnings', s.warnings.join('\n')]);
    return { title: s.type, rows, blocks };
  }

  arrowProps(c) {
    const a = (k) => attr(c.el, k);
    const est = c.estRows;
    const size = num(a('AvgRowSize'));
    return {
      title: '', blocks: [],
      rows: [
        ['Actual Number of Rows', c.actRows !== undefined ? fmtInt(c.actRows) : null],
        ['Estimated Number of Rows', fmtCost(est)],
        ['Estimated Number of Rows for All Executions', fmtCost(est * (c.estExec || 1))],
        ['Estimated Row Size', size ? size + ' B' : null],
        ['Estimated Data Size', size && est !== null ? dataSize(size * est * (c.estExec || 1)) : null],
      ],
    };
  }

  totalFor(n) {
    for (const s of this.stmts) if (s.root && s.qp.contains(n.el)) return s.root.subtree || s.cost;
    return 0;
  }

  showTip(p, e) {
    const body = [];
    if (p.title) body.push(h('div', { class: 'plan-tip-title', text: p.title }));
    const tbl = h('table', {}, p.rows.filter(([, v]) => v !== null && v !== undefined && v !== '')
      .map(([k, v]) => h('tr', {}, h('th', { text: k }), h('td', { text: v }))));
    body.push(tbl);
    for (const [k, v] of p.blocks) body.push(h('div', { class: 'plan-tip-block' }, h('b', { text: k }), h('div', { text: v })));
    this.tip.replaceChildren(...body);
    this.tip.hidden = false;
    this.moveTip(e);
  }

  moveTip(e) {
    const r = this.tip.getBoundingClientRect();
    let x = e.clientX + 14, y = e.clientY + 14;
    if (x + r.width > innerWidth - 4) x = Math.max(4, e.clientX - r.width - 14);
    if (y + r.height > innerHeight - 4) y = Math.max(4, innerHeight - r.height - 4);
    this.tip.style.left = x + 'px';
    this.tip.style.top = y + 'px';
  }

  hideTip() { this.tip.hidden = true; }

  // ---- context menu ----
  menu(s, x, y) {
    document.querySelector('.menu')?.remove();
    const items = [[t.savePlan, () => this.save(s)], [t.showPlanXml, () => this.onShowXml(s.xml, s.n)]];
    for (const m of s.missing) items.push([t.missingIndexDetails, () => this.onMissingIndex(m)]);
    const menu = h('div', { class: 'menu', role: 'menu', style: { left: x + 'px', top: y + 'px' } },
      items.map(([label, fn]) => h('button', { role: 'menuitem', text: label, onclick: () => { menu.remove(); fn(); } })));
    const close = (e) => { if (!menu.contains(e.target)) { menu.remove(); document.removeEventListener('pointerdown', close); } };
    document.addEventListener('pointerdown', close);
    menu.addEventListener('keydown', (e) => { if (e.key === 'Escape') menu.remove(); });
    document.body.append(menu);
    menu.querySelector('button').focus();
  }

  save(s) {
    const a = h('a', { href: URL.createObjectURL(new Blob([s.xml], { type: 'application/xml' })), download: `ExecutionPlan${s.n}.sqlplan` });
    document.body.append(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(a.href), 10000);
  }
}

function dataSize(b) {
  if (b < 1024) return Math.round(b) + ' B';
  if (b < 1024 * 1024) return (b / 1024).toFixed(0) + ' KB';
  return (b / 1024 / 1024).toFixed(1) + ' MB';
}
