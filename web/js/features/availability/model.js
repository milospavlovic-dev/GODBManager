// kb writes a size given in KB.
export function kb(n) {
  if (n < 1024) return `${n} KB`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} MB`;
  return `${(n / 1024 / 1024).toFixed(1)} GB`;
}

// aboutTime writes a time in ms with the precision that is of use.
export function aboutTime(ms) {
  if (ms < 1000) return '< 1 s';
  const s = Math.round(ms / 1000);
  if (s < 60) return `${s} s`;
  if (s < 3600) return `${Math.floor(s / 60)} min ${s % 60} s`;
  if (s < 86400) return `${Math.floor(s / 3600)} h ${Math.floor(s % 3600 / 60)} min`;
  return `${Math.floor(s / 86400)} d ${Math.floor(s % 86400 / 3600)} h`;
}

// notRead gives the servers of the group whose error log was not read.
export function notRead(replicas, read) {
  const have = new Set(read.map((n) => n.toLowerCase()));
  return replicas.map((r) => r.name).filter((n) => !have.has(n.toLowerCase()));
}

// STUCK_AFTER: a secondary may be without changes for a moment after each
// change of roles; only after this many ms something is wrong.
export const STUCK_AFTER = 30000;

// stuckOnes keeps in since when each server was first seen stuck, and gives
// the ones that have been so for too long.
export function stuckOnes(since, replicas, now) {
  const stuck = replicas.filter((r) => r.stuck).map((r) => r.name);
  for (const name of [...since.keys()]) if (!stuck.includes(name)) since.delete(name);
  for (const name of stuck) if (!since.has(name)) since.set(name, now);
  return stuck.filter((name) => now - since.get(name) >= STUCK_AFTER);
}
