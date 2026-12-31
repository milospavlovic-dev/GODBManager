// The parts of the file browser that need no browser.

// sizeText is a size as people say it: 210 MB. Binary units, as in Windows.
export function sizeText(n) {
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let i = 0;
  while (n >= 1024 && i < units.length - 1) { n /= 1024; i++; }
  return `${i && n < 10 ? n.toFixed(1) : Math.round(n)} ${units[i]}`;
}

const backup = /\.(bak|trn|dif|diff|log)$/i;

// shown are the entries of a folder that are listed: folders always, files
// when they look like backups, or all.
export const shown = (entries, all) => entries.filter((e) => e.folder || all || backup.test(e.name));
