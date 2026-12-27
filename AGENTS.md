# AGENTS.md

Sim is a compiler (written in Go) for the "Sim" language. It lowers `.sim`
source through an HIR to LLVM IR with `github.com/kkkunny/go-llvm`, emits a
native object file, and links a native executable. It does not generate C.

## Toolchain

- Go 1.27+ (required by go-llvm).
- LLVM 23 with development headers (cgo bindings).
- `clang`, `cc`, or `gcc` on `PATH` is used only as the final linker driver for
  the emitted object file.

## Running / building

The entrypoint is the repo-root `package main`, split across build-tagged files
(`lex.go`, `parse.go`, `analyze.go`, `codegen.go`, `compile.go`, `debug.go`).
Run a stage with:

```
go run -tags <stage> . <file.sim>
```

- `lex` / `parse` / `analyze` / `codegen` — print tokens / AST / HIR / LLVM IR.
- `compile` — lower to LLVM, emit an object file, link `main.out` in the current
  working directory (not next to the source).
- `debug` — compile and run `examples/main.sim` (or the given file) from a
  temporary directory.

After `compile`, run the result with `./main.out`.

The implemented language subset is section 1.2 plus items 18–21 of `todo.md`.
Expressions cover literals, local identifiers, right-associative `=`
assignments, integer arithmetic `+ - * / %` with precedence and deterministic
overflow/divide/remainder traps, unary `! - +`, and grouping `(Expr)`.
There are no packages, imports, comparison operators, control flow, function
parameters, return values, or runtime library yet.

## Specs & TODO

- `docs/` — the final Sim language specification (start at `docs/README.md`).
  Treat these docs as the source of truth for language design.
- `todo.md` — feature TODO ordered by dependency; each `- [ ]` is an
  independently verifiable feature.

## Architecture

`reader` → `lex`/`token` → `parse`/`ast` → `analyze`/`hir` → `codegen` →
`compile`.

- `compiler/reader` owns source bytes, UTF-8 offsets, and line/column lookup.
- `compiler/report` collects source-spanned diagnostics; compiler library
  layers return errors/diagnostics instead of exiting.
- `compiler/lex` recognizes implemented keywords (`fn`, `let`, `mut`) and
  reserves `true`/`false`; unimplemented keywords remain identifiers. It emits
  newline/integer tokens and skips nested block comments.
- `compiler/parse` separates statements/declarations with newline or `;`;
  newlines in grouping parentheses are ignored by the parser context, not by a
  global lexer filter. Unary prefix operators bind tighter than `* / %`,
  which bind tighter than `+ -`, which bind tighter than right-associative
  assignment.
- `compiler/analyze` checks the function table, requires exactly one `main`,
  resolves local scopes, enforces mutability/type/zero-value rules, and reports
  duplicate or unused locals. Shadows are allowed only in nested scopes.
- `compiler/hir/types` defines HIR types without depending on LLVM.
- `compiler/codegen` lowers HIR into a caller-owned go-llvm context/module and
  verifies the module. Sim functions receive internal hex-encoded symbols; a
  native `main(i32, ptr, ptr) -> i32` wrapper returns 0. Scalars use LLVM iN
  (bool is i1); locals are stack slots with loads/stores. Checked integer
  arithmetic branches to an `llvm.trap` block on overflow or invalid
  division/remainder; unary `-` on the signed minimum or a nonzero unsigned
  also traps.
- `compiler/compile` owns target-machine, LLVM context/module, and object
  lifetime. `TargetMachine.ApplyTo` must run before IR generation, and final
  linking invokes only the system linker driver on the emitted object.
- `examples/main.sim` — minimal smoke-test program (`fn main() {}`).

## Testing

Run the full suite with `go test ./...`.

- Go unit tests beside compiler packages (`compiler/*/*_test.go`) cover internal
  algorithms and invariants.
- Language feature acceptance tests live under `tests/` in subdirectories named
  by language feature, never by TODO number.
- Every feature directory must contain a positive `ok_*.sim`, a negative
  `err_*.sim`, and a boundary `ok_edge_*.sim` or `err_edge_*.sim`. File names
  must distinguish the exact rule or case being tested.
- Every `.sim` test starts with `// 测试内容：...` and `// 期望：...` comments
  explaining what it checks, followed by `//@` directives:
  - `//@ run` — compilation must succeed and the executable must exit 0.
  - `//@ trap` — compilation must succeed and the executable must terminate
    via a trap signal.
  - `//@ error <code>` — compilation must fail with exactly the listed
    diagnostics in order. Use one directive per expected diagnostic.
  - `//@ project <dir>` — compile the project fixture directory `<dir>`
    (relative to the test file, usually `testdata/...`); all `.sim` files in
    the fixture root form the main package (subdirectories are packages once
    package imports exist). Expected diagnostic markers `⟦...⟧` go in the
    fixture `.sim` files. The manifest itself contains only header comments
    and directives.
  - Wrap every expected diagnostic range in `⟦...⟧` markers; the runner strips
    them before compilation and checks the exact source span. Use `⟦⟧` for a
    zero-width position such as EOF.
- `tests/runner_test.go` auto-discovers `.sim` files and enforces headers,
  filename prefixes, directive/prefix agreement, and per-directory positive,
  negative, and boundary coverage. Extend the runner when a new runtime
  behavior (e.g. traps or compile flags) needs a new directive; do not add
  undocumented directives.
- A feature is not complete (do not tick its TODO item) until its positive,
  negative, and boundary tests are committed and passing. Fixing a bug starts
  with a minimal `.sim` regression test.

## Conventions / gotchas

- Diagnostics are deterministic and must carry a source range; do not add
  unimplemented keywords or punctuation ahead of the TODO item that needs them.
- LLVM API misuse may panic inside go-llvm; expected user errors must be caught
  before backend generation. Always close module before context.
