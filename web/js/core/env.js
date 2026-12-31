import { h } from './dom.js';
import { t } from '../i18n/en.js';

// The environment of each connection (ADR-0007): dev, test, prod or none.
export const ENVS = ['dev', 'test', 'prod'];

const envs = new Map(); // profile id -> environment
const watchers = new Set();

export function envOf(profile) { return envs.get(profile) || ''; }

export function setEnv(profile, env) {
  if (envOf(profile) === (env || '')) return;
  envs.set(profile, env || '');
  for (const fn of watchers) fn();
}

// onEnv calls fn when a connection gets another environment.
export function onEnv(fn) { watchers.add(fn); }

// envBadge is a small label with the environment, or null without one. The
// color alone would not be enough for everyone.
export function envBadge(env, isProfile = false) {
  const e = isProfile ? envOf(env) : env;
  return e ? h('span', { class: `env-badge env-${e}`, title: t.envNames[e], text: t.envShort[e] }) : null;
}
