# Sim

Sim is a statically typed compiled language. The compiler is written in Go and
lowers Sim through `reader → lex → parse → analyze → codegen` to LLVM IR using
[`github.com/kkkunny/go-llvm`](https://github.com/kkkunny/go-llvm), then emits a
native object and links an executable.

The current implementation covers **TODO 1.2 and items 18–21**: UTF-8 `.sim`
files, ASCII identifiers, functions and blocks, separators, comments, `bool`
and fixed-width integers, integer literals, `let`/`let mut` bindings,
shadowing, assignments, integer arithmetic `+ - * / %` with precedence and
deterministic overflow/divide/remainder traps, unary `! - +`, expression
grouping `(Expr)`, zero initialization, and unused/same-scope/type diagnostics.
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
go run -tags compile . examples/main.sim
./main.out
```

Inspect a compiler stage:

```shell
go run -tags lex     . examples/main.sim   # tokens
go run -tags parse   . examples/main.sim   # AST
go run -tags analyze . examples/main.sim   # HIR
go run -tags codegen . examples/main.sim   # LLVM IR
go run -tags debug   . examples/main.sim   # compile and run
```

`compile` writes `main.out` in the current working directory. The compiler
does not generate C; LLVM emits the object directly and the system linker
driver links it into an executable.

Run tests with `go test ./...`.
