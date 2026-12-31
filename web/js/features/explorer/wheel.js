// rowsOf says how many rows a turn of the wheel is: three for a notch, as in
// SSMS. A touchpad sends many small steps; rest is what they have left over.
export function rowsOf(deltaY, deltaMode, rowHeight, rest = 0) {
  if (deltaMode === 1) return { rows: Math.trunc(deltaY) || Math.sign(deltaY), rest: 0 };
  if (deltaMode === 2) return { rows: Math.sign(deltaY) * 10, rest: 0 };
  if (Math.abs(deltaY) >= 50) return { rows: Math.sign(deltaY) * 3 * Math.max(1, Math.round(Math.abs(deltaY) / 120)), rest: 0 };
  if (rest && Math.sign(rest) !== Math.sign(deltaY)) rest = 0;
  const sum = rest + deltaY, rows = Math.trunc(sum / rowHeight) || 0; // not -0
  return { rows, rest: sum - rows * rowHeight };
}

// nextTop is where a list goes from top: always to the edge of a row, so
// that the rows under the mouse are at the same place after every turn.
export function nextTop(top, rows, rowHeight) {
  const at = top / rowHeight;
  const from = rows > 0 ? Math.floor(at + 0.01) : Math.ceil(at - 0.01);
  return Math.max(0, (from + rows) * rowHeight);
}

// wheelRows scrolls a list by whole rows and at once: with the smooth
// scrolling of the browser the rows still move when the user clicks.
export function wheelRows(list, onWheel) {
  let rest = 0;
  list.addEventListener('wheel', (e) => {
    if (e.ctrlKey || e.shiftKey || Math.abs(e.deltaX) > Math.abs(e.deltaY) || !e.deltaY) return;
    e.preventDefault();
    onWheel?.();
    const height = list.querySelector('.row')?.offsetHeight || 22;
    const r = rowsOf(e.deltaY, e.deltaMode, height, rest);
    rest = r.rest;
    if (r.rows) list.scrollTop = nextTop(list.scrollTop, r.rows, height);
  }, { passive: false });
}
