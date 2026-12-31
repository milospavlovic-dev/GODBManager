// onEscape calls leave when the user wants out of a dialog with Escape. leave
// closes and removes the dialog, or leaves it as it is while it has work.
export function onEscape(dlg, leave) {
  dlg.addEventListener('cancel', (e) => {
    if (e.target !== dlg) return;
    e.preventDefault();
    leave();
  });
  // Chrome closes a dialog on a second Escape without asking.
  dlg.addEventListener('close', (e) => {
    if (e.target !== dlg || !dlg.isConnected) return;
    dlg.showModal();
    leave();
  });
}
