package symbol_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/symbol"
)

func TestKeyString(t *testing.T) {
	tests := []struct {
		key  symbol.Key
		want string
	}{
		{symbol.Key{PackagePath: "std/io", Name: "print"}, "std/io::print"},
		{symbol.Key{PackagePath: "", Name: "main"}, "main"},
		{symbol.Key{PackagePath: "pkg", Name: ""}, "pkg::"},
		{symbol.Key{}, ""},
	}
	for _, tt := range tests {
		if got := tt.key.String(); got != tt.want {
			t.Errorf("%+v.String() = %q, want %q", tt.key, got, tt.want)
		}
	}
}

func TestKeyIsZero(t *testing.T) {
	if !(symbol.Key{}).IsZero() {
		t.Fatal("zero Key must report IsZero")
	}
	for _, key := range []symbol.Key{
		{PackagePath: "pkg"},
		{Name: "name"},
		{PackagePath: "pkg", Name: "name"},
	} {
		if key.IsZero() {
			t.Errorf("%+v.IsZero() = true, want false", key)
		}
	}
}
