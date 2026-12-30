package stdlib_test

import (
	"io/fs"
	"testing"

	"github.com/kkkunny/Sim/compiler/stdlib"
)

func TestFSContainsEmbeddedStandardLibrary(t *testing.T) {
	root := stdlib.FS()
	for _, name := range []string{
		"prelude/lib.sim",
		"io/io.sim",
		"meta/meta.sim",
	} {
		data, err := fs.ReadFile(root, name)
		if err != nil {
			t.Fatalf("read embedded stdlib %s: %v", name, err)
		}
		if len(data) == 0 {
			t.Fatalf("embedded stdlib %s is empty", name)
		}
		if !fs.ValidPath(name) {
			t.Fatalf("invalid test path %q", name)
		}
	}
}

func TestFSIsRootedAtStd(t *testing.T) {
	root := stdlib.FS()
	entries, err := fs.ReadDir(root, ".")
	if err != nil {
		t.Fatalf("ReadDir std root: %v", err)
	}
	seen := make(map[string]bool)
	for _, entry := range entries {
		seen[entry.Name()] = true
	}
	for _, want := range []string{"prelude", "io", "meta"} {
		if !seen[want] {
			t.Errorf("embedded stdlib missing directory %q (got %v)", want, seen)
		}
	}
	if _, err := fs.Stat(root, "std/prelude/lib.sim"); err == nil {
		t.Fatal("FS root must not include the leading std/ directory")
	}
}
