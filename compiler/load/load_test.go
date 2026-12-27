package load

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/parse"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
)

func TestCollectReferencedPackages(t *testing.T) {
	source := `use a::b
const N: x::T = y::v
fn f(p: z::P) -> w::R {
    let q: u::Q = v::make()
    v::make()
}
`
	src := reader.New("test.sim", []byte(source))
	reporter := report.NewReporter()
	file := parse.New(lex.New(src, reporter), reporter).Parse()
	if reporter.HasErrors() {
		t.Fatalf("parse diagnostics: %+v", reporter.Diagnostics())
	}
	refs := collectReferencedPackages(file)
	var got []string
	for _, ref := range refs {
		got = append(got, ref.pkgPath)
	}
	want := []string{"a/b", "x", "y", "z", "w", "u", "v", "v"}
	if len(got) != len(want) {
		t.Fatalf("referenced packages = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("referenced packages = %v, want %v", got, want)
		}
	}
}
