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

func TestOptLevelString(t *testing.T) {
	cases := map[config.OptLevel]string{
		config.OptDefault:    "2",
		config.OptNone:       "0",
		config.OptLess:       "1",
		config.OptAggressive: "3",
		config.OptLevel(99):  "2",
	}
	for level, want := range cases {
		if got := level.String(); got != want {
			t.Errorf("OptLevel(%d).String() = %q, want %q", level, got, want)
		}
	}
}

func TestParseOptLevelInvalid(t *testing.T) {
	for _, input := range []string{"", "4", "-1", "fast", "02"} {
		got, err := config.ParseOptLevel(input)
		if err == nil {
			t.Errorf("ParseOptLevel(%q) succeeded with %v", input, got)
			continue
		}
		if got != config.OptDefault {
			t.Errorf("ParseOptLevel(%q) error value = %v, want default", input, got)
		}
	}
}

func TestOptionsEffectivePreludePaths(t *testing.T) {
	if got := (config.Options{}).EffectivePreludePaths(); len(got) != 1 || got[0] != "std/prelude" {
		t.Fatalf("default prelude = %v", got)
	}
	custom := config.Options{Prelude: []string{"std/custom", "std/other"}}
	got := custom.EffectivePreludePaths()
	if len(got) != 2 || got[0] != "std/custom" || got[1] != "std/other" {
		t.Fatalf("custom prelude = %v", got)
	}
	got[0] = "mutated"
	if custom.Prelude[0] != "std/custom" {
		t.Fatalf("EffectivePreludePaths must return a copy, mutated %v", custom.Prelude)
	}
	first := config.DefaultPreludePaths()
	first[0] = "mutated"
	if second := config.DefaultPreludePaths(); second[0] != "std/prelude" {
		t.Fatalf("DefaultPreludePaths must not share backing storage: %v", second)
	}
}

func TestOptionsFields(t *testing.T) {
	opts := config.Options{
		ProjectRoot: "/project",
		StdRoot:     "/std",
		Prelude:     []string{"std/prelude"},
		Target: config.Target{
			Triple:   "x86_64-unknown-linux-gnu",
			CPU:      "native",
			Features: "+sse2",
			OptLevel: config.OptAggressive,
		},
	}
	if opts.ProjectRoot != "/project" || opts.StdRoot != "/std" || len(opts.Prelude) != 1 ||
		opts.Target.Triple != "x86_64-unknown-linux-gnu" || opts.Target.CPU != "native" ||
		opts.Target.Features != "+sse2" || opts.Target.OptLevel != config.OptAggressive {
		t.Fatalf("unexpected options: %+v", opts)
	}
}
