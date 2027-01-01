package compile

import (
	"strings"
	"sync"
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

func TestLookupLinkerAndClangDetectionAreCachedThreadSafe(t *testing.T) {
	const workers = 8
	var wg sync.WaitGroup
	paths := make([]string, workers)
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			paths[i], errs[i] = LookupLinker()
		}(i)
	}
	wg.Wait()
	for i := 1; i < workers; i++ {
		if paths[i] != paths[0] || (errs[i] == nil) != (errs[0] == nil) {
			t.Fatalf("concurrent LookupLinker mismatch: (%q, %v) vs (%q, %v)", paths[i], errs[i], paths[0], errs[0])
		}
	}
	if paths[0] == "" {
		t.Skip("no linker available")
	}

	results := make([]bool, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = linkerIsClang(paths[0])
		}(i)
	}
	wg.Wait()
	for i := 1; i < workers; i++ {
		if results[i] != results[0] {
			t.Fatalf("concurrent linkerIsClang mismatch: %v vs %v", results[i], results[0])
		}
	}
	if again := linkerIsClang(paths[0]); again != results[0] {
		t.Fatalf("cached linkerIsClang changed: %v vs %v", again, results[0])
	}
}
