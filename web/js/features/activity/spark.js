import { h } from '../../core/dom.js';

const NS = 'http://www.w3.org/2000/svg';
const W = 300, H = 64;
const svg = (tag, props) => { const el = document.createElementNS(NS, tag); for (const [k, v] of Object.entries(props)) el.setAttribute(k, v); return el; };

// Spark is one number of the overview with its last minutes: the value now
// in words, a small area below it, and the value under the mouse. Every
// number has its own box and scale.
export class Spark {
  // max fixes the top of the scale (100 for percent); fmt writes a value.
  constructor({ name, title, fmt, max = 0, floor = 1 }) {
    Object.assign(this, { name, fmt, max, floor });
    this.points = []; // { at, v }
    this.value = h('span', { class: 'am-value', text: '–' });
    this.when = h('span', { class: 'am-when muted' });
    this.top = h('span', { class: 'am-top muted' });
    this.area = svg('path', { class: 'am-area' });
    this.line = svg('path', { class: 'am-line', 'vector-effect': 'non-scaling-stroke' });
    this.cross = svg('line', { class: 'am-cross', y1: 0, y2: H, visibility: 'hidden', 'vector-effect': 'non-scaling-stroke' });
    this.svg = svg('svg', { viewBox: `0 0 ${W} ${H}`, preserveAspectRatio: 'none', 'aria-hidden': 'true' });
    this.svg.append(this.area, this.line, this.cross);
    const plot = h('div', { class: 'am-plot' }, this.svg, this.top);
    this.el = h('div', { class: 'am-spark', title }, h('div', { class: 'am-name' }, h('span', { text: name }), this.when), this.value, plot);
    plot.addEventListener('pointermove', (e) => { const r = plot.getBoundingClientRect(); this.hover = (e.clientX - r.left) / r.width; this.label(); });
    plot.addEventListener('pointerleave', () => { this.hover = null; this.label(); });
  }

  // draw shows the points of the last span ms; a pause longer than gap ms
  // leaves the line open.
  draw(points, span, gap) {
    const end = points.length ? points[points.length - 1].at : 0;
    this.points = points.map((p) => ({ ...p, x: W * (1 - (end - p.at) / span) }));
    const top = this.max || Math.max(this.floor, ...points.map((p) => p.v)) * 1.1;
    const y = (v) => (H - 2 - (H - 4) * Math.min(1, v / top)).toFixed(1);
    let line = '', area = '', run = [];
    const flush = () => {
      if (!run.length) return;
      const d = run.map((p, i) => `${i ? 'L' : 'M'}${p.x.toFixed(1)} ${y(p.v)}`).join('');
      line += run.length > 1 ? d : `${d}h0.1`;
      area += `${d}L${run[run.length - 1].x.toFixed(1)} ${H}L${run[0].x.toFixed(1)} ${H}Z`;
      run = [];
    };
    this.points.forEach((p, i) => { if (i && p.at - this.points[i - 1].at > gap) flush(); run.push(p); });
    flush();
    this.line.setAttribute('d', line);
    this.area.setAttribute('d', area);
    this.top.textContent = points.length ? this.fmt(top) : '';
    this.label();
  }

  label() {
    let p = this.points[this.points.length - 1];
    const on = this.hover !== null && this.hover !== undefined && p;
    if (on) p = this.points.reduce((a, b) => (Math.abs(b.x - this.hover * W) < Math.abs(a.x - this.hover * W) ? b : a));
    this.cross.setAttribute('visibility', on ? 'visible' : 'hidden');
    if (on) { this.cross.setAttribute('x1', p.x); this.cross.setAttribute('x2', p.x); }
    this.value.textContent = p ? this.fmt(p.v) : '–';
    this.when.textContent = on ? new Date(p.at).toLocaleTimeString('en-GB') : '';
  }
}
