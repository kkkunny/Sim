package intrinsic_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/intrinsic"
)

func TestLookupFixedSignatures(t *testing.T) {
	cases := []struct {
		name   string
		params int
		result intrinsic.TypeKind
	}{
		{intrinsic.StrLen, 1, intrinsic.Usize},
		{intrinsic.StrClone, 1, intrinsic.Str},
		{intrinsic.StrConcat, 2, intrinsic.Str},
		{intrinsic.StrCmp, 2, intrinsic.I32},
		{intrinsic.StrByte, 2, intrinsic.U8},
		{intrinsic.ByteToStr, 1, intrinsic.Str},
		{intrinsic.I64ToStr, 1, intrinsic.Str},
		{intrinsic.U64ToStr, 1, intrinsic.Str},
		{intrinsic.F64ToStr, 1, intrinsic.Str},
	}
	for _, tc := range cases {
		sig, ok := intrinsic.Lookup(tc.name)
		if !ok {
			t.Fatalf("Lookup(%q) failed", tc.name)
		}
		if len(sig.Params) != tc.params || sig.Result != tc.result {
			t.Fatalf("Lookup(%q) = %+v, want %d params result %v", tc.name, sig, tc.params, tc.result)
		}
	}
	if _, ok := intrinsic.Lookup(intrinsic.ArrayClone); ok {
		t.Fatal("dynamic intrinsic must not have a fixed signature entry")
	}
	if _, ok := intrinsic.Lookup("missing"); ok {
		t.Fatal("unknown intrinsic must not resolve")
	}
}
