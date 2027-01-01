# Sim

Sim is a statically typed compiled language. The compiler is written in Go and
lowers Sim through `reader → lex → parse → analyze (HIR) → lower (LIR) → codegen` to LLVM IR using
[`github.com/kkkunny/go-llvm`](https://github.com/kkkunny/go-llvm), then emits a
native object and links an executable.

The current implementation covers every feature checked off in `todo.md`.
Language design lives in `docs/`; the incremental implementation plan is
`todo.md`.

## Requirements

- Go 1.27+
- LLVM 23 and its development headers (cgo)
- `clang`, `cc`, or `gcc` on `PATH` (used only as the linker driver)

## Usage

```sim
fn main() {
    let answer: i32 = 42
    let mut enabled: bool
    enabled = true
    answer; enabled;
}
```

```shell
go run ./cmd/sim compile examples/main.sim
./main.out
```

Inspect a compiler stage:

```shell
go run ./cmd/sim lex     examples/main.sim   # tokens
go run ./cmd/sim parse   examples/main.sim   # AST
go run ./cmd/sim analyze examples/main.sim   # HIR
go run ./cmd/sim codegen examples/main.sim   # LLVM IR
go run ./cmd/sim debug   examples/main.sim   # compile and run in a temp directory
```

An existing `.sim` file must be a regular file; its parent directory is used as
the project root, so sibling files in the same package are loaded as usual.
For `analyze`, `codegen`, `compile`, and `debug` you can also pass a project
directory directly. `lex` and `parse` require a single file. Missing paths are
reported as errors instead of loading a sibling package.

Useful options include `--error-format=json` for one JSON diagnostic per line,
`-o`/`--output <path>` to choose the compile output, and `--opt`, `--target`,
`--cpu`, `--features` for backend configuration. Warning-only diagnostics are
printed without failing the stage; any error exits with status 1, and usage or
path errors exit with status 2.

`compile` writes `main.out` in the current working directory by default. The
compiler does not generate C; LLVM emits the object directly and the system
linker driver links it into an executable.

Run tests with `go test ./...`. CI also runs `go test -race ./...` so
concurrent compiler and runner tests are covered by the race detector.
`tests/docs_test.go` analyzes, lowers, generates LLVM modules, and links every
positive snippet in `docs/examples.md` (adding a synthetic `main` when absent),
verifies implemented negative examples match each `// ERROR Gx` annotation's
count, line, compiled snippet source bytes, non-empty line-bounded span, and
category, and asserts the exact set of unimplemented skipped sections. Use
`make fmt`, `make fmt-check`, and `make vet` for formatting and static checks.
