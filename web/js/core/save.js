// saveText downloads text as a file. The byte order mark tells SSMS and
// sqlcmd that it is UTF-8.
export function saveText(name, text) {
  saveBlob(name, new Blob(['\ufeff', text], { type: 'application/sql' }));
}

// saveBlob downloads a Blob as a file.
export function saveBlob(name, blob) {
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 10000);
}
