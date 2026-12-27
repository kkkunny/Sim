package main

import "testing"

func TestParseArgsErrorFormat(t *testing.T) {
	tests := []struct {
		raw    []string
		stage  string
		format errorFormat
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
			raw:    []string{"debug", "--error-format=text"},
			stage:  "debug",
			format: formatText,
			args:   nil,
		},
	}
	for _, tt := range tests {
		stage, format, args := parseArgs(tt.raw)
		if stage != tt.stage || format != tt.format {
			t.Errorf("parseArgs(%v) = (%q, %q), want (%q, %q)", tt.raw, stage, format, tt.stage, tt.format)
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
