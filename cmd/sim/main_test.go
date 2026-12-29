package main

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/config"
)

func TestParseArgsOptions(t *testing.T) {
	tests := []struct {
		raw    []string
		stage  string
		format errorFormat
		output string
		target config.Target
		args   []string
	}{
		{
			raw:    []string{"analyze", "main.sim"},
			stage:  "analyze",
			format: formatText,
			args:   []string{"main.sim"},
		},
		{
			raw:    []string{"--error-format=json", "analyze", "main.sim"},
			stage:  "analyze",
			format: formatJSON,
			args:   []string{"main.sim"},
		},
		{
			raw:    []string{"compile", "--error-format", "json", "main.sim"},
			stage:  "compile",
			format: formatJSON,
			args:   []string{"main.sim"},
		},
		{
			raw:    []string{"-o", "out/app", "--opt=0", "compile", "main.sim"},
			stage:  "compile",
			format: formatText,
			output: "out/app",
			target: config.Target{OptLevel: config.OptNone},
			args:   []string{"main.sim"},
		},
		{
			raw:    []string{"compile", "--output=bin/a", "--opt", "3", "--target=x86_64-unknown-linux-gnu", "--cpu=native", "--features=+sse2", "main.sim"},
			stage:  "compile",
			format: formatText,
			output: "bin/a",
			target: config.Target{
				Triple: "x86_64-unknown-linux-gnu", CPU: "native", Features: "+sse2",
				OptLevel: config.OptAggressive,
			},
			args: []string{"main.sim"},
		},
		{
			raw:    []string{"debug", "--error-format=text"},
			stage:  "debug",
			format: formatText,
			args:   nil,
		},
	}
	for _, tt := range tests {
		stage, opts, args := parseArgs(tt.raw)
		if stage != tt.stage || opts.format != tt.format || opts.output != tt.output || opts.target != tt.target {
			t.Errorf("parseArgs(%v) = (%q, %+v), want (%q, %+v)", tt.raw, stage, opts, tt.stage, struct {
				format errorFormat
				output string
				target config.Target
			}{tt.format, tt.output, tt.target})
		}
		if len(args) != len(tt.args) {
			t.Errorf("parseArgs(%v) args = %v, want %v", tt.raw, args, tt.args)
			continue
		}
		for i := range args {
			if args[i] != tt.args[i] {
				t.Errorf("parseArgs(%v) args = %v, want %v", tt.raw, args, tt.args)
				break
			}
		}
	}
}
