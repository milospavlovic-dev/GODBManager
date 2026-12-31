// The shared T-SQL worker (tsql.worker.js): one for all editors.

const shared = { worker: null, off: false, clients: new Map(), next: 0 };

// startWorker returns the worker, or null when it cannot run: then the
// editor is plain text without suggestions.
export function startWorker() {
  if (shared.off) return null;
  if (shared.worker) return shared.worker;
  try {
    shared.worker = new Worker(new URL('./tsql.worker.js', import.meta.url));
  } catch {
    shared.off = true;
    return null;
  }
  const fail = () => {
    shared.off = true;
    shared.worker?.terminate();
    shared.worker = null;
    for (const c of shared.clients.values()) c.onFail?.();
  };
  shared.worker.onmessage = (e) => {
    if (e.data.unavailable) return fail();
    shared.clients.get(e.data.key)?.onAnswer?.(e.data);
  };
  shared.worker.onerror = fail;
  return shared.worker;
}

// client registers for answers and returns its key.
export function addClient(client) {
  const key = ++shared.next;
  shared.clients.set(key, client);
  return key;
}

export function removeClient(key) { shared.clients.delete(key); }
export function workerFailed() { return shared.off; }
