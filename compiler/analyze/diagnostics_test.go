package analyze_test

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/report"
)

func firstDiagnosticOf(t *testing.T, source string, code report.Code) report.Diagnostic {
	t.Helper()
	_, diags := analyzeSource(source)
	for _, diag := range diags {
		if diag.Code == code {
			return diag
		}
	}
	t.Fatalf("no %s diagnostic in %+v", code, diags)
	return report.Diagnostic{}
}

func labelStartsAt(source, needle string) int {
	return strings.Index(source, needle)
}

func TestDiagnosticDuplicateFunctionHasPreviousLabel(t *testing.T) {
	source := "fn main() {}\nfn helper() {}\nfn helper() {}\n"
	diag := firstDiagnosticOf(t, source, report.DuplicateFunction)
	if len(diag.Labels) != 1 || diag.Labels[0].Message != "previous definition is here" {
		t.Fatalf("labels = %+v", diag.Labels)
	}
	first := strings.Index(source, "helper")
	if diag.Labels[0].Position.Begin != first {
		t.Fatalf("label begin = %d, want %d", diag.Labels[0].Position.Begin, first)
	}
}

func TestDiagnosticDuplicateLocalHasPreviousLabel(t *testing.T) {
	source := "fn main() { let x = 1; let x = 2; {} }\n"
	diag := firstDiagnosticOf(t, source, report.DuplicateLocal)
	if len(diag.Labels) != 1 || diag.Labels[0].Message != "first declaration is here" {
		t.Fatalf("labels = %+v", diag.Labels)
	}
	if diag.Labels[0].Position.Begin != labelStartsAt(source, "x") {
		t.Fatalf("label position = %+v", diag.Labels[0].Position)
	}
}

func TestDiagnosticImmutableAssignmentHasHelpLabelAndFix(t *testing.T) {
	source := "fn main() { let x = 1; x = 2; {} }\n"
	diag := firstDiagnosticOf(t, source, report.ImmutableAssignment)
	if len(diag.Labels) != 1 || !strings.Contains(diag.Labels[0].Message, "declared immutable here") {
		t.Fatalf("labels = %+v", diag.Labels)
	}
	if len(diag.Fixes) != 1 || diag.Fixes[0].Replacement != "mut " ||
		diag.Fixes[0].Position.Begin != diag.Fixes[0].Position.End {
		t.Fatalf("fixes = %+v", diag.Fixes)
	}
	if !strings.Contains(diag.Fixes[0].Message, "declare `x` as mutable") {
		t.Fatalf("fix message = %q", diag.Fixes[0].Message)
	}
}

func TestDiagnosticUnknownIdentifierDidYouMean(t *testing.T) {
	source := "fn main() { let counter = 1; let y = countr; counter; {} }\n"
	diag := firstDiagnosticOf(t, source, report.UnknownIdentifier)
	if len(diag.Helps) == 0 || !strings.Contains(diag.Helps[0], "did you mean `counter`?") {
		t.Fatalf("helps = %+v", diag.Helps)
	}
}

func TestDiagnosticUnknownTypeDidYouMean(t *testing.T) {
	source := "type Point struct { x: i32 }\nfn main() { let p: Piont; {} }\n"
	diag := firstDiagnosticOf(t, source, report.UnknownType)
	if len(diag.Helps) == 0 || !strings.Contains(diag.Helps[0], "did you mean `Point`?") {
		t.Fatalf("helps = %+v", diag.Helps)
	}
}

func TestDiagnosticUnknownFieldListsAvailableFields(t *testing.T) {
	source := "type Point struct { x: i32, y: i32 }\nfn main() { let p = Point { x: 1, y: 2, z: 3 }; p; {} }\n"
	diag := firstDiagnosticOf(t, source, report.UnknownField)
	if len(diag.Notes) == 0 || !strings.Contains(diag.Notes[0], "`x`, `y`") {
		t.Fatalf("notes = %+v", diag.Notes)
	}
	if len(diag.Helps) == 0 || !strings.Contains(diag.Helps[0], "did you mean") {
		t.Fatalf("helps = %+v", diag.Helps)
	}
}

func TestDiagnosticMissingFieldsAreAggregated(t *testing.T) {
	source := "type Point struct { x: i32, y: i32 }\nfn main() { let p = Point {}; {} }\n"
	_, diags := analyzeSource(source)
	if len(diags) != 1 || diags[0].Code != report.MissingField {
		t.Fatalf("diagnostics = %+v", diags)
	}
	if !strings.Contains(diags[0].Message, "`x`") || !strings.Contains(diags[0].Message, "`y`") {
		t.Fatalf("message = %q", diags[0].Message)
	}
	if len(diags[0].Helps) == 0 {
		t.Fatalf("missing fields diagnostic has no help: %+v", diags[0])
	}
}

func TestDiagnosticArgumentCountShowsSignature(t *testing.T) {
	source := "fn helper(x: i32) -> i32 { return x }\nfn main() { helper(); {} }\n"
	diag := firstDiagnosticOf(t, source, report.ArgumentCount)
	if len(diag.Helps) == 0 || !strings.Contains(diag.Helps[0], "fn helper(x: i32) -> i32") {
		t.Fatalf("helps = %+v", diag.Helps)
	}
}

func TestDiagnosticArgumentTypeMismatchPointsToParameter(t *testing.T) {
	source := "fn helper(x: i32) { x; }\nfn main() { helper(true); {} }\n"
	diag := firstDiagnosticOf(t, source, report.ArgumentTypeMismatch)
	if len(diag.Labels) != 1 || !strings.Contains(diag.Labels[0].Message, "parameter `x` of `helper`") {
		t.Fatalf("labels = %+v", diag.Labels)
	}
	if diag.Labels[0].Position.Begin != labelStartsAt(source, "x: i32") {
		t.Fatalf("label position = %+v", diag.Labels[0].Position)
	}
}

func TestDiagnosticTypeMismatchPointsToAnnotation(t *testing.T) {
	source := "fn main() { let x: i32 = true; x; {} }\n"
	diag := firstDiagnosticOf(t, source, report.TypeMismatch)
	if len(diag.Labels) != 1 || !strings.Contains(diag.Labels[0].Message, "`x` is declared with type `i32` here") {
		t.Fatalf("labels = %+v", diag.Labels)
	}
	if diag.Labels[0].Position.Begin != labelStartsAt(source, "i32") {
		t.Fatalf("label position = %+v", diag.Labels[0].Position)
	}
}

func TestDiagnosticReturnTypeMismatchPointsToFunction(t *testing.T) {
	source := "fn value() -> i32 { return true }\nfn main() {}\n"
	diag := firstDiagnosticOf(t, source, report.ReturnTypeMismatch)
	if len(diag.Labels) != 1 || !strings.Contains(diag.Labels[0].Message, "function `value` is declared to return `i32` here") {
		t.Fatalf("labels = %+v", diag.Labels)
	}
	if diag.Labels[0].Position.Begin != labelStartsAt(source, "value") {
		t.Fatalf("label position = %+v", diag.Labels[0].Position)
	}
}

func TestDiagnosticMissingReturnHasLabelAndHelp(t *testing.T) {
	source := "fn value() -> i32 { 1 }\nfn main() {}\n"
	diag := firstDiagnosticOf(t, source, report.MissingReturn)
	if len(diag.Labels) != 1 || !strings.Contains(diag.Labels[0].Message, "function declared to return `i32` here") {
		t.Fatalf("labels = %+v", diag.Labels)
	}
	if len(diag.Helps) == 0 || !strings.Contains(diag.Helps[0], "explicit `return`") {
		t.Fatalf("helps = %+v", diag.Helps)
	}
}

func TestDiagnosticUnusedLocalHasHelp(t *testing.T) {
	source := "fn main() { let x = 1; {} }\n"
	diag := firstDiagnosticOf(t, source, report.UnusedLocal)
	if len(diag.Helps) == 0 {
		t.Fatalf("unused local diagnostic has no help: %+v", diag)
	}
}

func TestDiagnosticSuppressesCascadeAfterFailedInitializer(t *testing.T) {
	source := "type Point struct { x: i32 }\nfn main() { let p = Point { x: 1, z: 2 }; p.x = 2; {} }\n"
	_, diags := analyzeSource(source)
	if len(diags) != 1 || diags[0].Code != report.UnknownField {
		t.Fatalf("diagnostics = %+v, want only unknown-field", diags)
	}
}

func TestDiagnosticLoopBodyMismatchHasContext(t *testing.T) {
	source := "fn main() { for { true }; {} }\n"
	diag := firstDiagnosticOf(t, source, report.TypeMismatch)
	if len(diag.Labels) != 1 || !strings.Contains(diag.Labels[0].Message, "loop body must evaluate to `unit` here") {
		t.Fatalf("labels = %+v", diag.Labels)
	}
	if len(diag.Helps) == 0 || !strings.Contains(diag.Helps[0], "expects no value") {
		t.Fatalf("helps = %+v", diag.Helps)
	}
}
