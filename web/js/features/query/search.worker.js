// Runs regular expressions of Find off the main thread, because one that
// backtracks badly could run for hours: find.js then stops the worker.
//
// in: { id, text, q }   out: { id, pairs } or { id, error }
import { findAll } from './search.js';

onmessage = ({ data: { id, text, q } }) => {
  try {
    const pairs = findAll(text, q);
    postMessage({ id, pairs }, [pairs.buffer]);
  } catch (err) {
    postMessage({ id, error: err.message });
  }
};
