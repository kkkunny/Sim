package abi_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/abi"
)

func TestForTripleSelectsSysVAMD64(t *testing.T) {
	for _, triple := range []string{
		"x86_64-unknown-linux-gnu",
		"x86_64-pc-linux-gnu",
		"x86_64-unknown-linux-musl",
		"x86_64-linux-gnu",
		"amd64-unknown-freebsd",
		"x86_64-unknown-openbsd",
		"x86_64-unknown-netbsd",
		"x86_64-unknown-dragonfly",
		"x86_64-unknown-freebsd14.0",
	} {
		kind, err := abi.ForTriple(triple)
		if err != nil {
			t.Fatalf("ForTriple(%q): %v", triple, err)
		}
		if kind != abi.SysVAMD64 {
			t.Fatalf("ForTriple(%q) = %q, want %q", triple, kind, abi.SysVAMD64)
		}
	}
}

func TestForTripleRejectsUnsupportedAndMalformed(t *testing.T) {
	for _, triple := range []string{
		"",
		"x86_64",
		"x86_64foo",
		"x86_64foo-unknown-linux-gnu",
		"amd64foo-unknown-freebsd",
		"aarch64-unknown-linux-gnu",
		"x86_64-pc-windows-msvc",
		"x86_64-apple-darwin",
		"x86_64-unknown-darwin",
		"x86_64-unknown-linux-unknown",
		"x86_64-unknown-freebsd-gnu",
		"x86_64--linux-gnu",
	} {
		if _, err := abi.ForTriple(triple); err == nil {
			t.Fatalf("ForTriple(%q) should report unsupported ABI", triple)
		}
	}
}
