package dump_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/dump"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/parse"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
)

const dumpGoldenSource = `@must_use
pub type Wrapper<T: Show, const N: usize> struct {
    pub mut value: T,
}
type Pair<A, B> struct { a: A, b: B }
type Choice enum { None, Some: i32, Marked = 3 }
type Alias = Pair::<i32, i64>
type Nominal i32
type ConstAlias = const make_type()
use pkg::thing as alias
use pkg::other as .
@import(c_value)
pub let mut GLOBAL: i32
pub const LIMIT: usize = 4
pub fn generic<T: Show & Copy>(mut x: &T) -> Option::<i32> where T: Copy {
    let n: i32 = 1
    n += 2
    if n > 0 {
        return Option::Some(n)
    } else {
        for mut x in [1, 2] { break }
        for cond { continue }
        let m = match n {
            _ => 0,
            x => x,
            -1 => 1,
            (a, b) => a,
            Choice::Some(v) => v,
        }
        let p: Pair::<i32, i64> = Pair::<i32, i64> { a: 1, b: 2 }
        let t: (i32, bool) = (1, true)
        let f: (i32) -> i32 = fn(x: i32) -> i32 { return x }
        let c = const (1 + 2)
        let u = &mut n
        let d = *u
        let e = p?.a
        let g = (n) as i32
        let arr = [1, 2]
        let idx = arr[0]
        m; p; t; f; c; u; d; e; g; idx;
        {}
    }
}
trait Parent: Show {
    type Item: Show & Copy
    const LIMIT: i32 = 4
    fn method<T: Copy>(self: &Self, x: T) -> i32 where T: Show
    fn defaulted(self: &Self) -> i32 { return 0 }
}
impl<T: Copy> Convert::<T> for Wrapper::<T, 1> where T: Show {
    type Item = T
    const LIMIT: i32 = 5
    fn convert(self: &Self) -> T { return self.value }
}
impl Wrapper::<i32, 2> {
    fn len(self: &Self) -> usize { return 2 }
}
`

const dumpGoldenWant = `@must_use pub type Wrapper<T: Show, const N: usize> struct { pub mut value: T }
type Pair<A, B> struct { a: A, b: B }
type Choice enum { None, Some: i32, Marked = 3 }
type Alias = Pair::<i32, i64>
type Nominal i32
type ConstAlias = const make_type()
use pkg::thing as alias
use pkg::other as .
@import(c_value) pub let mut GLOBAL: i32
pub const LIMIT: usize = 4
pub fn generic<T: Show & Copy>(mut x: &T) -> Option::<i32> where T: Copy {
    let n: i32 = 1
    n += 2
    if (n > 0) {
        return Option::Some(n)
    } else {
    for mut x in [1, 2] {
        break
    }
    for cond {
        continue
    }
    let m = match n { _ => 0, x => x, -1 => 1, (a, b) => a, Choice::Some(v) => v }
    let p: Pair::<i32, i64> = Pair::<i32, i64> { a: 1, b: 2 }
    let t: (i32, bool) = (1, true)
    let f: (i32) -> i32 = fn(x: i32) -> i32 {
    return x
}
    let c = const ((1 + 2))
    let u = &mut n
    let d = *u
    let e = p?.a
    let g = ((n) as i32)
    let arr = [1, 2]
    let idx = arr[0]
    m
    p
    t
    f
    c
    u
    d
    e
    g
    idx
    {
    }
}
}
trait Parent: Show { type Item: Show & Copy; const LIMIT: i32 = 4; fn method<T: Copy>(self: &Self, x: T) -> i32 where T: Show; fn defaulted(self: &Self) -> i32 {
    return 0
} }
impl<T: Copy> Convert::<T> for Wrapper::<T, 1> where T: Show { type Item = T; const LIMIT: i32 = 5; fn convert(self: &Self) -> T {
    return self.value
} }
impl Wrapper::<i32, 2> { fn len(self: &Self) -> usize {
    return 2
} }`

func TestDumpASTGolden(t *testing.T) {
	src := reader.New("golden.sim", []byte(dumpGoldenSource))
	reporter := report.NewReporter()
	file := parse.New(lex.New(src, reporter), reporter).Parse()
	if reporter.HasErrors() {
		t.Fatalf("parse diagnostics: %+v", reporter.Diagnostics())
	}
	var got bytes.Buffer
	if err := dump.AST(&got, file); err != nil {
		t.Fatalf("dump.AST: %v", err)
	}
	if got.String() != dumpGoldenWant {
		t.Fatalf("dump mismatch\n--- got ---\n%s\n--- want ---\n%s", got.String(), dumpGoldenWant)
	}
	for _, want := range []string{
		"@must_use pub type", "pub mut value: T", "const N: usize",
		"n += 2", "where T: Copy", "let e = p?.a",
		"trait Parent: Show", "impl<T: Copy> Convert::<T> for Wrapper::<T, 1> where T: Show",
		"fn defaulted(self: &Self) -> i32", "fn len(self: &Self) -> usize",
	} {
		if !strings.Contains(got.String(), want) {
			t.Errorf("dump output missing %q", want)
		}
	}
}

func TestDumpASTNilFile(t *testing.T) {
	var got bytes.Buffer
	if err := dump.AST(&got, nil); err != nil {
		t.Fatalf("dump.AST(nil): %v", err)
	}
	if got.Len() != 0 {
		t.Fatalf("nil file dump = %q, want empty", got.String())
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

func TestDumpASTReturnsWriterError(t *testing.T) {
	src := reader.New("golden.sim", []byte("fn main() {}\n"))
	reporter := report.NewReporter()
	file := parse.New(lex.New(src, reporter), reporter).Parse()
	if reporter.HasErrors() {
		t.Fatalf("parse diagnostics: %+v", reporter.Diagnostics())
	}
	if err := dump.AST(failingWriter{}, file); err == nil {
		t.Fatal("dump.AST should return writer errors")
	}
	if err := dump.AST(failingWriter{}, nil); err != nil {
		t.Fatalf("dump.AST(nil) should not write or fail: %v", err)
	}
}
