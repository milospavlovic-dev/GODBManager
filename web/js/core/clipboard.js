// copyText puts text on the clipboard. Browsers give navigator.clipboard only
// over HTTPS and on this computer; elsewhere the copy command does it, which
// must run while a click or a key is being handled. Throws when both fail.
export async function copyText(text) {
  if (navigator.clipboard) {
    try { await navigator.clipboard.writeText(text); return; } catch { /* try the old way */ }
  }
  let done = false;
  const onCopy = (e) => {
    e.preventDefault();
    e.stopImmediatePropagation();
    e.clipboardData.setData('text/plain', text);
    done = true;
  };
  document.addEventListener('copy', onCopy, true);
  try { document.execCommand('copy'); } finally { document.removeEventListener('copy', onCopy, true); }
  if (!done) throw new Error('clipboard');
}
