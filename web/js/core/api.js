// api wraps fetch: JSON in and out, CSRF header on writes, readable errors.
let csrf = '';
export function setCSRF(token) { csrf = token || ''; }

// pageKey says to the server, together with the cookie, which browser this
// is. A cookie goes to every port of this computer; this stays here.
let memory = '';
export function pageKey() {
  const make = () => btoa(String.fromCharCode(...crypto.getRandomValues(new Uint8Array(32)))).replaceAll('+', '-').replaceAll('/', '_').replace(/=+$/, '');
  try {
    if (!localStorage.getItem('godbm.key')) localStorage.setItem('godbm.key', memory || make());
    return localStorage.getItem('godbm.key');
  } catch { return (memory ||= make()); } // no storage: good until a reload
}

// Called once when the session is gone (expired, logged out elsewhere, or
// the server restarted): the app goes back to the start page.
let unauthorized = () => {};
export function onUnauthorized(fn) { unauthorized = fn; }
const authPaths = new Set(['/api/open', '/api/state']);

export class ApiError extends Error {
  constructor(status, message) { super(message); this.status = status; }
}

export async function api(method, path, body) {
  const headers = { Accept: 'application/json', 'X-Page-Key': pageKey() };
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  if (method !== 'GET' && csrf) headers['X-CSRF-Token'] = csrf;
  const resp = await fetch(path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body), credentials: 'same-origin' });
  if (resp.status === 204) return null;
  let data = null;
  try { data = await resp.json(); } catch { /* not JSON */ }
  if (resp.status === 401 && !authPaths.has(path)) unauthorized();
  if (!resp.ok) throw new ApiError(resp.status, (data && data.error) || `${resp.status} ${resp.statusText}`);
  return data;
}
