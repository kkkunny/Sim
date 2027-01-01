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

The entrypoint is `cmd/sim`, a single `main` with stage subcommands. Run a
stage with:

```
go run ./cmd/sim <stage> <file.sim>
```

- `lex` / `parse` — print tokens / AST; the input must be an existing regular
  `.sim` file.
- `analyze` / `codegen` — print HIR / LLVM IR; accept either an existing regular
  `.sim` file (its parent directory is the project root) or a project directory.
- `compile` — lower to LLVM, emit an object file, link `main.out` (or `--output`)
  in the current working directory (not next to the source).
- `debug` — compile and run `examples/main.sim` (or the given file/directory)
  from a temporary directory used as the child's working directory; the temp
  directory (and output path) are resolved to absolute paths before execution
  so relative `TMPDIR` values still run and clean up correctly.

CLI path validation runs before creating a session: a missing path, a directory
passed to `lex`/`parse`, or a file without the `.sim` extension is a usage error
(exit 2) and never falls back to loading a sibling package. Resolved file inputs
and project roots are absolute, so diagnostics for the same file use the same
path in every stage and in both text and JSON output. Warning-only
diagnostics are still rendered (text or `--error-format=json`) and exit 0; errors
exit 1. `debug` propagates the child's exit status and maps signal termination
to `128+signal` instead of `-1`/255.

After `compile`, run the result with `./main.out`.

The implemented language subset is tracked by the checked feature items in
`todo.md`; each feature lists its positive and negative rules as indented
sub-bullets, and a feature is only checked after its acceptance tests pass.

## Specs & TODO

- `docs/` — the final Sim language specification (start at `docs/README.md`).
  Treat these docs as the source of truth for language design.
- `todo.md` — feature TODO ordered by dependency. Every new `- [ ]` item must
  be an independently verifiable **complete vertical feature**, covering lexer/
  parser, name/type/semantic analysis, HIR lowering, LLVM codegen, and
  positive/negative/boundary tests. Its positive and negative rules are indented
  sub-bullets, not separate todos. Do not add syntax-only, declaration-only, or
  half-implemented feature items; keep all parts of a feature under that one
  item and check it only after the whole pipeline and acceptance tests pass.
  Cross-cutting guarantees belong in the header acceptance criteria or in each
  owning feature's rules, never as standalone "later" todos.

## Feature design principles

Model new features and compiler extensions on Go's approach: prefer a small,
clear, orthogonal language and avoid special cases in the compiler.

- **No ambiguity**: syntax must have a single accepted parse; precedence/
  associativity, line continuation, scoping, name resolution, inference and
  diagnostics must be deterministic. Any local ambiguity resolution (such as
  `TypeArg = Type | Expr` in generic argument lists) must be documented,
  bounded, context-free where possible, and must never cause exponential work.
- **Match user expectations**: reuse existing Sim concepts, keywords and
  semantics; prefer explicit behavior over magic, implicit conversions or
  hidden control flow; diagnostics should explain the concrete missing or
  conflicting item.
- **Keep syntax simple**: do not add redundant keywords, punctuation or sugar
  when existing constructs suffice; avoid making the grammar context-dependent
  or introducing a second meta-language.
- **Require necessity**: reject a feature when a concise equivalent exists.
  Do not add syntax, declarations or extension points speculatively "for later".
  Every accepted feature must be complete across the pipeline and tests.
- **Minimize compiler special-casing**: implement as much as possible with
  ordinary syntax, the type system, traits and standard-library abstractions.
  Compiler special recognition is reserved for semantics that cannot be
  expressed otherwise; keep those boundaries small, documented and centralized,
  and do not scatter name/shape/string-based checks through later phases.
- **Stay orthogonal and predictable**: define interactions with existing
  features, avoid surprising compile-time/code-size costs, and guarantee either
  defined behavior or a deterministic trap.
- **Review questions**: Can this be expressed with existing syntax + library
  traits? Is parsing/inference unambiguous? Would a user predict it without
  reading the implementation? How many compiler special cases are needed and
  can they be collapsed into one mechanism? Are positive, negative and boundary
  tests included?

## Explaining feature designs

When asked to explain an implementation plan or design for a feature, default
to explaining:

1. **Frontend design** — the feature's behavior and its boundary cases.
2. **Lowering to LIR** — how it maps to C-level LIR, or to LLVM-IR-level LIR
   when C is a poor fit (prefer C; use LLVM IR only when C would misrepresent
   the semantics).

Do not describe detailed file-change plans unless explicitly requested. Make
the explanation readable: use plenty of code snippets and examples, and assume
the reader knows C/LLVM IR but not much compiler theory.

## Architecture

`reader` → `lex`/`token` → `parse`/`ast` → `analyze`/`hir` → `lower`/`lir` →
`codegen` → `compile`, orchestrated by `driver` and invoked from `cmd/sim`.

- `compiler/reader` owns source bytes, UTF-8 offsets, and line/column lookup.
- `compiler/report` collects source-spanned diagnostics with severity, G1–G15
  category, secondary labels, notes, help, and structured fixes; compiler
  library layers return errors/diagnostics instead of exiting. `Reporter.Mark`
  records a diagnostic position so analysis phases can detect whether a nested
  operation added diagnostics. Positions are normalized before deduplication
  and storage (nil sources to `<unknown>` with zero offsets, source offsets
  clamped to the source length); diagnostics are deduplicated by normalized
  path, range, and rendered fields, then sorted by source position; `Print`
  renders text with Unicode/tab-aware snippets and returns writer errors, and
  `PrintJSON` emits one JSON object per diagnostic (`--error-format=json`).
  `Report` and `Diagnostics` deep-copy all label/note/help/fix slices so
  callers cannot mutate stored diagnostics. Every `Code` maps explicitly to a
  `CategoryFor` category; unknown codes fall back to the documented
  `FallbackCategory` (`G1`, defined in `docs/guarantees.md`). Diagnostics
  without a source position normalize to `<unknown>:1:1` (JSON path
  `<unknown>`, zero offsets); nil-source labels are rendered in text at
  `<unknown>:1:1` with their message and kept in JSON with the same path and
  range.
- `compiler/config` holds compiler constants and `Options`: project root,
  embedded/overridable standard-library root (`StdRoot`), automatic prelude
  package paths (`Prelude`), and target/optimization configuration
  (`Target{Triple, CPU, Features, OptLevel}`) passed from the CLI through
  `driver.Session` to compilation.
- `compiler/lex` recognizes the language keyword set (including `in`, `where`,
  `self`/`Self`) and reserves `true`/`false`. It emits newline/integer tokens,
  skips nested block comments, and decodes literal tokens (integer/float
  values, char/string escapes) into `token.Literal`; invalid escapes and char
  contents are reported during lexing.
- `compiler/token` defines token kinds and the decoded `Literal` payload.
- `compiler/parse` separates statements/declarations with newline or `;`;
  newlines in grouping parentheses are ignored by the parser context, not by a
  global lexer filter. Unary prefix operators bind tighter than `* / %`,
  which bind tighter than `+ -`, which bind tighter than right-associative
  assignment. Generic `TypeArg` type-vs-const-expression ambiguity uses a
  memoized per-argument greedy-first candidate parse with explicit depth/attempt
  limits (`type_args.go`) rather than unlimited backtracking; in trait-bound
  argument lists only `&` after `>` is treated as a bound separator (`&&` is
  logical-and, not a bound separator: it terminates the candidate and the
  following bound list is rejected as a syntax error). The package splits top-level declarations, signatures, types,
  type arguments, values, traits/impls, expressions, postfix/control flow,
  patterns, and statements across `parser.go`, `params.go`, `types.go`,
  `type_args.go`, `values.go`, `traits.go`, `impl.go`, `expr.go`, `postfix.go`,
  `control.go`, `pattern.go`, and `stmt.go`.
- `compiler/ast` provides the `ast.Walk` visitor over declarations, statements,
  expressions, type expressions, patterns, trait refs, and attributes; package
  discovery and other tooling should use it instead of hand-written traversals.
  `walk_exhaustive_test.go` checks that every AST child field is visited, and
  new AST node kinds must be added to `Walk`.
- `compiler/analyze` checks the function table, requires exactly one `main`,
  resolves local scopes, enforces mutability/type/zero-value rules, and reports
  duplicate or unused locals. Shadows are allowed only in nested scopes.
  `AnalyzePackages` builds per-package exports and returns a `hir.Program`.
  Per-package mutable state lives in a resettable state block; closure/move/
  borrow final passes are consistently gated on error-free analysis and run at
  most once per package after generic instantiations. Files are split by domain (`bindings.go`, `expr.go`, `operators.go`,
  `array.go`, `controlflow.go`, `flow.go`, `type_decls.go`, `const.go`, plus
  `generics.go`, `generic_impl.go`, `generic_env.go`, `generic_validate.go`,
  `generic_impl_validate.go` (generic impl template signature, associated
  bound, and Copy validation), `assoc_bounds.go`, `prelude_exports.go`,
  `validation_assumptions.go` (shared per-type trait assumption context across
  default methods, generic helpers, and ownership passes), `hir_reflect.go`
  (reflection-based traversal of exported HIR function fields), traits/impls,
  copy/move/borrow, stdlib, and ABI files).
- `compiler/consteval` is an independent compile-time evaluator over HIR
  expressions: explicit `Evaluator` with step/depth limits, structured
  position-carrying `Error`, local scopes/block/if/cast support, checked
  arithmetic, comparisons, short-circuit logic and bitwise ops. Analyzer-facing
  constant-expression restrictions remain in the analyzer; branch/check errors
  are deterministic and do not depend on analyzer state.
- `compiler/dataflow` is the shared generic dataflow layer: lattice interface
  (`Clone`/`Equal`/`Join`/`Alive`), structured loop fixpoint solver and a
  deterministic worklist CFG solver. Move and borrow checking share its loop
  convergence and branch joins; future `?`/arena passes can reuse the CFG
  solver directly.
- `compiler/hir` is the checked language IR: `Program` (packages + `Main` +
  `types.Context` + `SymbolTable`) and `Package` (path + declarations). It keeps
  language constructs, resolved stable symbol keys (`compiler/symbol`) and
  semantic annotations; execution planning such as `DropStmt`/cleanup lists,
  closure environment layout, pattern/control-flow desugaring does not belong
  here. `hir.Walk`/`WalkProgram` provides the shared read-only HIR visitor used
  by structural analyses; `compiler/types` defines types and `types.Context`
  (interning, nominal key identity, derived properties, canonical key caching
  with placeholder invalidation, plus cycle-safe `Walk`/`ContainsType` and
  context-interning `Substitute` shared by semantic traversals) without
  depending on LLVM.
- `compiler/lir` is the target-independent execution IR: concrete functions,
  typed locals, basic blocks with explicit terminators, place-based operands,
  explicit calls, heap/env operations, string operations and explicit
  drop/glue calls (including `StringDrop` for owned `str` storage). It must
  not import `hir`. Its verifier checks operand/place/instruction/terminator
  type contracts before codegen.
- `compiler/lower` is the only layer that imports both `hir` and `lir`. It
  performs compile-time lowering: control-flow CFG construction, pattern
  desugaring, closure conversion, explicit drop insertion/glue generation
  (uniform per-element array flags and temporary owners), owned-`str` release
  and environment allocation/drop. It emits no user diagnostics (all
  user-visible errors must already be reported by analysis) and verifies the
  LIR before handing it to codegen.
- `compiler/prelude` provides the compiler-built prelude declarations
  (`Option`/`Result`/`Ordering` and built-in traits such as `Copy`, `Drop`,
  operator traits, and `Try`) that bridge compiler builtins to the standard
  library boundary. Builtin enum/trait descriptors and standard-library path
  helpers are centralized in `compiler/prelude/descriptor.go`.
- `compiler/stdlib` embeds the standard library source tree under `std/`
  (`prelude`, `io`, `meta`) and exposes it through `stdlib.FS()`; `compiler/load`
  uses it when `Options.StdRoot` is empty. `std/prelude` exports the builtin
  `Option`/`Result`/`Ordering` types and builtin traits for qualified, alias,
  and glob imports.
- `compiler/dump` renders AST and HIR for the `parse`/`analyze` CLI stages;
  the HIR dump prints type/trait/impl/inherent declarations with trait and
  method bodies plus package functions, then deterministically emits remaining
  `HiddenFunctions` (closures, generic instantiations, synthetic runtime
  helpers) after filtering method functions already rendered inline. `AST`/`HIR`
  return writer errors (and treat a nil AST/program as empty) so the CLI
  reports output failures with exit 1.
- `compiler/load` discovers packages under the project root, detects dependency
  cycles, merges per-directory `.sim` files, and returns parsed package inputs
  in dependency order; dependency collection uses `ast.Walk`. `Options` keeps
  `ProjectRoot`, `StdRoot`, and `Prelude` independent.
- `compiler/driver` owns a `Session` (options + reporter) and is the single
  pipeline used by `cmd/sim` and tests: `ParseSource`, `AnalyzeSource` (single
  in-memory file), `LoadProgram` (project), `Lower`, `GenerateModules` (returns
  a `Codegen` owning the LLVM context/modules), and `Compile`. `Session.Options()`
  carries `StdRoot`/`Prelude`/`Target` through to loading, analysis, and codegen.
- `compiler/intrinsic` declares the names and fixed signatures shared by the
  analyzer and lowering for `__sim_*` standard-library intrinsics.
- `compiler/mangle` maps LIR symbol keys to internal LLVM symbol names.
- `compiler/codegen` consumes only `lir.Program` (never imports `hir`), lowers
  basic blocks/instructions into a caller-owned go-llvm context/module and
  verifies the module. Files are split by domain (`types.go`, `function.go`,
  `expr.go`, `operators.go`, `abi.go`, `abi_call.go`, `abi_thunk.go`,
  `constant.go`, `string_intrinsics.go`, `arithmetic.go`). Target-specific
  concerns (C ABI classification, sret/byval attributes, function-value
  adapters/thunks, LLVM types/intrinsics) live here; language-semantic lowering
  must stay in `lower`. Sim functions receive internal hex-encoded symbols
  (`compiler/mangle`); a native `main(i32, ptr, ptr) -> i32` wrapper returns 0.
  Scalars use LLVM iN (bool is i1); locals are stack slots with loads/stores.
  Checked integer arithmetic branches to an `llvm.trap` block on overflow or
  invalid division/remainder; unary `-` on the signed minimum or a nonzero
  unsigned also traps.
- `compiler/abi` selects and validates the target ABI policy (currently only
  x86-64 System V; full triple validation and shared ABI type predicates);
  unsupported targets fail before backend generation.
- `compiler/runtime` centralizes external runtime support declarations
  (currently allocation/free symbols; lazily declared per module).
- `compiler/compile` owns backend setup and linking, consuming only
  `*lir.Program` (lowering is driven by `driver.Session`), so it does not import
  `hir` or `lower`. `Backend` resolves the configured target machine, emits one LLVM module per non-empty LIR package
  (cross-package references become external declarations), and emits an object
  file per module after a bitcode round-trip canonicalizes each builder module.
  `link.go` caches linker/clang detection and links all package objects with the system linker driver and
  atomically replaces the output executable. `TargetMachine.ApplyTo` must run
  before IR generation for every module, and final linking invokes only the
  system linker driver on the emitted objects.
- `examples/main.sim` — minimal smoke-test program exercising integer
  arithmetic bindings (`1 + 2 * 3`, `20 / 3 % 4`) in `main`; it self-checks the
  expected values `7` and `2` and traps on mismatch so the example contract is
  verified by execution.

## Testing

Run the full suite with `go test ./...`, and run concurrent compiler/runner
tests under the race detector with `go test -race ./...`. Formatting/vet
helpers are available through `make fmt`, `make fmt-check`, and `make vet`; CI
runs formatting, vet, the full test suite, and `go test -race ./...` with LLVM
23 installed.

- Go unit tests beside compiler packages (`compiler/*/*_test.go`) cover internal
  algorithms and invariants.
- Language feature acceptance tests live under `tests/` in subdirectories named
  by language feature, never by TODO number.
- Every feature directory must contain a positive `ok_*.sim`, a negative
  `err_*.sim`, and a boundary `ok_edge_*.sim` or `err_edge_*.sim`. File names
  must distinguish the exact rule or case being tested.
- Every standalone `.sim` test file (not the raw fixture files under
  `testdata/`) starts with `// 测试内容：...` and `// 期望：...` comments
  explaining what it checks, followed by `//@` directives:
  - `//@ run` — compilation must succeed and the executable must exit 0.
  - `//@ output <Go string literal>` — with `//@ run` (including project
    fixtures), require the executable's complete stdout to equal the decoded
    string literal exactly; both double-quoted interpreted and backtick raw
    Go string literals are accepted (for example `//@ output "hello\n"`), and
    raw backtick literals may span multiple lines.
  - `//@ trap [<Go string literal>]` — compilation must succeed and the
    executable must terminate via a deliberate trap signal: `SIGILL` from
    `llvm.trap` or `SIGABRT` from the standard library `panic`; crashes such as
    `SIGSEGV` are rejected. Because any process can abort with forged stderr,
    every `SIGABRT`/panic test must provide an explicit Go string literal
    (double-quoted interpreted or backtick raw, raw may span lines) whose
    decoded bytes equal stderr exactly; the runner rejects a bare `//@ trap`
    on `SIGABRT` and also requires stderr to have the standard library panic
    format `panic: <msg>\n`. A bare `//@ trap` is accepted only for `SIGILL`,
    and an optional literal on `SIGILL` likewise requires exact stderr
    equality.
  - `//@ error <code>` — compilation must fail with exactly the listed
    diagnostics in order. Use one directive per expected diagnostic.
  - `//@ project <dir>` — compile the project fixture directory `<dir>`
    (relative to the test file, usually `testdata/...`); all `.sim` files in
    the fixture root form the main package and subdirectories are packages.
    Expected diagnostic markers `⟦...⟧` go in the fixture `.sim` files, one
    marker per expected diagnostic. The manifest itself contains only header
    comments and directives and must not contain markers after its header.
  - `⟦...⟧` span markers are stripped before compilation and checked against
    the exact expected diagnostic ranges; use `⟦⟧` for a zero-width position
    such as EOF. In standalone `.sim` test files, only markers after the test
    header are recognized: markers inside header comments (`// 测试内容：...`,
    `// 期望：...`) or `//@` directives are literal and neither stripped nor
    counted. `ok_*`/`//@ run`/`//@ trap` tests must contain no recognized
    markers, and `err_*` tests need exactly one marker per `//@ error`
    directive. Project fixture `.sim` files are plain source without test
    headers, so the runner recognizes and strips markers anywhere in each
    fixture file (including comment lines); `ok_*`/run/trap project fixtures
    must contain no markers at all. Keep literal `⟦`/`⟧` out of fixture source.
  - Executed tests run in their own process group and are killed as a group
    after a 10 second timeout, with `WaitDelay` bounding pipe close so
    descendants cannot keep the runner blocked.
- The `tests/` package auto-discovers `.sim` files and enforces headers,
  filename prefixes, directive/prefix agreement, and per-directory positive,
  negative, and boundary coverage. Its runner harness spans `runner_test.go`
  (discovery and test execution), `harness_test.go` (compile/run helpers and
  timeout process-group/`WaitDelay` execution), `runner_unit_test.go` (parser,
  runner, documentation-contract, example, and CI-workflow unit tests),
  `process_test.go` (process-group timeout, `WaitDelay`, late PID-file reload
  cleanup and `cleanupRunProcesses*`, watchdog/`processKiller` identity
  snapshots, runtime.GOOS-guarded `/proc/<pid>/stat` parsing and identity
  helpers `parseLinuxProcStat`/`linuxProcStartTime`/`killVerifiedProcess`/
  `processTerminatedWithIdentity`/`linuxOrphanZombie`, zombie decision and
  identity-kill unit tests, and trap validation tests),
  `process_linux_test.go` (Linux `prctl` subreaper helpers, `reapAdoptedZombie`,
  pidfd/verified-kill and reap-branch helpers/tests, and the Linux-adopted
  orphan-zombie/subreaper ownership tests), and `process_other_test.go`
  (non-Linux stubs for the platform process helpers, including a `ps`-based
  zombie-state fallback). Tests that observe orphan zombies or require Linux
  `/proc` semantics gate through `requireLinuxProcZombieSupport` (checking
  `/proc/self/stat`); process-group and `WaitDelay` tests gate on
  `sh`/`setsid`/`sleep` availability via `requireCommandTools`, and off Linux
  `platformProcStat` uses `ps` when available so cleanup does not depend on
  prompt init reaping.
  `docs_test.go` checks `docs/examples.md`: positive snippets must analyze,
  lower, generate LLVM modules, and link (with a synthetic `main` when absent);
  implemented negative examples must match every `// ERROR Gx` annotation
  one-for-one in count, line, compiled snippet source bytes, non-empty
  line-bounded span, and category against the report mapping; and the exact set
  of unimplemented skipped sections is asserted. Extend the runner
  when a new runtime behavior (e.g. traps or compile flags) needs a new
  directive; do not add undocumented directives.
- A feature is not complete (do not tick its TODO item) until its positive,
  negative, and boundary tests are committed and passing. Fixing a bug starts
  with a minimal `.sim` regression test.

## Conventions / gotchas

- Diagnostics are deterministic and must carry a source range; do not add
  unimplemented keywords or punctuation ahead of the TODO item that needs them.
- LLVM API misuse may panic inside go-llvm; expected user errors must be caught
  before backend generation. Always close module before context.
