package abi_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/abi"
)

func TestForTripleSelectsSysVAMD64(t *testing.T) {
	for _, triple := range []string{
		"x86_64-unknown-linux-gnu",
		"x86_64-pc-windows-msvc",
		"amd64-unknown-freebsd",
	} {
		kind, err := abi.ForTriple(triple)
		if err != nil {
			t.Fatalf("ForTriple(%q): %v", triple, err)
		}
		if kind != abi.SysVAMD64 {
			t.Fatalf("ForTriple(%q) = %q, want %q", triple, kind, abi.SysVAMD64)
		}
	}
	if _, err := abi.ForTriple("aarch64-unknown-linux-gnu"); err == nil {
		t.Fatal("ForTriple(aarch64) should report unsupported ABI")
	}
}
