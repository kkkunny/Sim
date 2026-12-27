# Sim

Sim is a statically typed compiled language. The compiler is written in Go and
lowers Sim through `reader → lex → parse → analyze → codegen` to LLVM IR using
[`github.com/kkkunny/go-llvm`](https://github.com/kkkunny/go-llvm), then emits a
native object and links an executable.

The current implementation covers every item checked off in `todo.md` (through
item 72: scalars and composite types, compile-time constants, control flow,
packages, imports, and visibility). Language design lives in `docs/`; the
incremental implementation plan is `todo.md`.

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
go run ./cmd/sim debug   examples/main.sim   # compile and run
```

`compile` writes `main.out` in the current working directory. The compiler
does not generate C; LLVM emits the object directly and the system linker
driver links it into an executable.

Run tests with `go test ./...`.
