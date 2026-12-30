package compile

import (
	"strings"
	"testing"

	"github.com/kkkunny/go-llvm/target"
)

func TestBuildLinkerCommandPassesCrossTargetToClang(t *testing.T) {
	native := target.NormalizeTriple(target.DefaultTriple())
	if native == "" {
		t.Skip("host default triple unavailable")
	}
	args, err := buildLinkerCommand("clang", true, native, []string{"a.o"}, "out")
	if err != nil {
		t.Fatalf("native link args: %v", err)
	}
	for _, arg := range args {
		if strings.HasPrefix(arg, "--target=") {
			t.Fatalf("native link should not pass target flag: %v", args)
		}
	}
	cross := "x86_64-unknown-freebsd"
	if target.NormalizeTriple(cross) == native {
		cross = "x86_64-unknown-openbsd"
	}
	args, err = buildLinkerCommand("clang", true, cross, []string{"a.o"}, "out")
	if err != nil {
		t.Fatalf("cross clang link args: %v", err)
	}
	want := "--target=" + target.NormalizeTriple(cross)
	found := false
	for _, arg := range args {
		if arg == want {
			found = true
		}
	}
	if !found {
		t.Fatalf("cross clang args %v missing %q", args, want)
	}
	if _, err := buildLinkerCommand("gcc", false, cross, []string{"a.o"}, "out"); err == nil || !strings.Contains(err.Error(), "cross-target") {
		t.Fatalf("cross gcc link error = %v, want cross-target rejection", err)
	}
}
