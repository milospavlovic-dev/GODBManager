import { pageKey } from './api.js';

// QuerySocket: one WebSocket per browser window, multiplexed by tab id.
// Reconnects with backoff; listeners learn about it through onReconnect.
export class QuerySocket {
  constructor(url) {
    this.url = url;
    this.handlers = new Map();   // tab id -> function(msg)
    this.queue = [];
    this.delay = 500;
    this.onState = () => {};
    this.onReconnect = () => {};
    this.everOpen = false;
    this.connect();
  }

  connect() {
    this.onState('connecting');
    const ws = new WebSocket(this.url, ['godbm', 'key.' + pageKey()]);
    this.ws = ws;
    ws.onopen = () => {
      this.delay = 500;
      const again = this.everOpen;
      this.everOpen = true;
      this.onState('open');
      for (const m of this.queue.splice(0)) ws.send(m);
      if (again) this.onReconnect();
    };
    ws.onmessage = (e) => {
      let msg;
      try { msg = JSON.parse(e.data); } catch { return; }
      const fn = this.handlers.get(msg.tab) || this.handlers.get('*');
      if (fn) fn(msg);
    };
    ws.onclose = () => {
      this.onState('closed');
      setTimeout(() => this.connect(), this.delay);
      this.delay = Math.min(this.delay * 2, 10000);
    };
  }

  send(obj) {
    const m = JSON.stringify(obj);
    if (this.ws.readyState === WebSocket.OPEN) this.ws.send(m);
    else this.queue.push(m);
  }

  on(tab, fn) { this.handlers.set(tab, fn); }
  off(tab) { this.handlers.delete(tab); }
}
