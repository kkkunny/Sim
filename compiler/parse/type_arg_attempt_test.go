package parse_test

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/report"
)

func TestParseTypeArgAttemptLimitDiagnostic(t *testing.T) {
	const argCount = 12000
	var b strings.Builder
	b.WriteString("type T = A::<")
	for i := 0; i < argCount; i++ {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString("i32")
	}
	b.WriteString(">\nfn main() {}")

	_, diags := parseSource(b.String())
	if len(diags) != 1 {
		t.Fatalf("diagnostic count = %d, want 1 attempt-limit diagnostic", len(diags))
	}
	if diags[0].Code != report.InvalidTypeArguments {
		t.Fatalf("diagnostic code = %s, want %s", diags[0].Code, report.InvalidTypeArguments)
	}
	if !strings.Contains(diags[0].Message, "attempt limit") {
		t.Fatalf("diagnostic message = %q, want attempt limit", diags[0].Message)
	}
}
