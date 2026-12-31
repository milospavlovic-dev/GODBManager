# web/wasm

Build output, not committed: `make wasm` writes

- `tsql.wasm.gz` — the T-SQL lexer (`cmd/tsqlwasm`, from `internal/lang/tsql`), gzip-compressed;
  the server sends it as `tsql.wasm` (`internal/server/static.go`);
- `wasm_exec.js` — the Go runtime glue, copied from the same Go toolchain.

Without them the editor works, only without syntax colors.
