package config_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/config"
)

func TestParseOptLevel(t *testing.T) {
	cases := map[string]config.OptLevel{
		"0": config.OptNone,
		"1": config.OptLess,
		"2": config.OptDefault,
		"3": config.OptAggressive,
	}
	for input, want := range cases {
		got, err := config.ParseOptLevel(input)
		if err != nil {
			t.Fatalf("ParseOptLevel(%q): %v", input, err)
		}
		if got != want {
			t.Fatalf("ParseOptLevel(%q) = %v, want %v", input, got, want)
		}
	}
	if _, err := config.ParseOptLevel("4"); err == nil {
		t.Fatal("ParseOptLevel(4) should fail")
	}
}
