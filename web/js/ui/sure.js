import { t } from '../i18n/en.js';
import { askDialog } from './ask-dialog.js';

// sure asks before something is done, in a window of ours: a browser's own
// box does not show the environment, and the browser offers to turn such
// boxes off. what is a key of t.sure, the word on the button. What destroys
// something is red and leaves the focus on Cancel. Resolves with true or
// false.
const careful = new Set(['delete', 'clear', 'discard', 'overwrite', 'stop', 'closeAnyway', 'reload', 'rollBack', 'logOut', 'remove']);

export async function sure(what, text, env = '') {
  const label = t.sure[what];
  return await askDialog({ title: label, env, text, buttons: [['yes', label, careful.has(what) ? 'danger' : 'primary']] }) === 'yes';
}

// tell shows a message with nothing to choose.
export function tell(title, text) { return askDialog({ title, text, buttons: [], cancelText: t.close }); }
