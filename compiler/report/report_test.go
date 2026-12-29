package report

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/reader"
)

func sourceRange(t *testing.T, src *reader.Source, needle string) reader.Position {
	t.Helper()
	offset := strings.Index(string(src.Bytes()), needle)
	if offset < 0 {
		t.Fatalf("source does not contain %q", needle)
	}
	return src.Position(offset, offset+len(needle))
}

func TestPrintDiagnosticWithLabelsNotesHelpAndFix(t *testing.T) {
	src := reader.New("test.sim", []byte("fn main() {\n    let x: i32 = 1 + true\n}\n"))
	diag := NewError(sourceRange(t, src, "true"), TypeMismatch, "expected type `i32`, found `bool`").
		WithLabel(sourceRange(t, src, "i32"), "expected because of this annotation").
		WithNote("operands must have the same type").
		WithHelp("convert the operand with an explicit `as` cast").
		WithFix(src.Position(0, 0), "mut ", "declare the binding as mutable")
	reporter := NewReporter()
	reporter.Report(diag)

	var out bytes.Buffer
	reporter.Print(&out)
	want := "test.sim:2:22: error[type-mismatch]: expected type `i32`, found `bool`\n" +
		"    1 | fn main() {\n" +
		"    2 |     let x: i32 = 1 + true\n" +
		"      |            --- expected because of this annotation\n" +
		"      |                      ^^^^\n" +
		"    3 | }\n" +
		"  = note: operands must have the same type\n" +
		"  = help: convert the operand with an explicit `as` cast\n" +
		"  = help: declare the binding as mutable\n" +
		"  = fix: at test.sim:1:1 insert \"mut \"\n" +
		"  = category: G2\n"
	if got := out.String(); got != want {
		t.Fatalf("diagnostic output mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestPrintUnicodeAndTabAlignment(t *testing.T) {
	src := reader.New("test.sim", []byte("/* 中文 */\tlet x: i32 = true\n"))
	diag := NewError(sourceRange(t, src, "true"), TypeMismatch, "expected type `i32`, found `bool`")
	reporter := NewReporter()
	reporter.Report(diag)

	var out bytes.Buffer
	reporter.Print(&out)
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) < 3 {
		t.Fatalf("unexpected output:\n%s", out.String())
	}
	lineNo, col := sourceRange(t, src, "true").LineCol()
	if lineNo != 1 || col != 23 {
		t.Fatalf("LineCol = %d:%d, want 1:23", lineNo, col)
	}
	if !strings.HasPrefix(lines[0], "test.sim:1:23: error[type-mismatch]: ") {
		t.Fatalf("first line = %q", lines[0])
	}
	// “中文” 按 2 列宽显示，tab 在显示列 10 处扩展到 12 列。
	wantSource := "    1 | /* 中文 */  let x: i32 = true"
	if lines[1] != wantSource {
		t.Fatalf("source line = %q, want %q", lines[1], wantSource)
	}
	caret := lines[2]
	wantPrefix := "      | " + strings.Repeat(" ", 25) + "^^^^"
	if caret != wantPrefix {
		t.Fatalf("caret line = %q, want %q", caret, wantPrefix)
	}
}

func TestPrintMultiLineSpan(t *testing.T) {
	src := reader.New("test.sim", []byte("fn main() {\n    let x = 1\n    let y = 2\n}\n"))
	begin := strings.Index(string(src.Bytes()), "fn main")
	end := strings.LastIndex(string(src.Bytes()), "}") + 1
	diag := NewError(src.Position(begin, end), UnclosedBlock, "multi-line span")
	reporter := NewReporter()
	reporter.Report(diag)

	var out bytes.Buffer
	reporter.Print(&out)
	got := out.String()
	if !strings.Contains(got, "    1 | fn main() {") ||
		!strings.Contains(got, "    4 | }") ||
		!strings.Contains(got, "      | ...") {
		t.Fatalf("expected multi-line rendering with ellipsis:\n%s", got)
	}
	if strings.Count(got, "^^^^^") < 2 {
		t.Fatalf("expected carets on first and last line:\n%s", got)
	}
}

func TestPrintLongLineTruncation(t *testing.T) {
	prefix := strings.Repeat("a", 80)
	src := reader.New("test.sim", []byte("fn main() { let x = "+prefix+" + true + "+strings.Repeat("b", 80)+" }\n"))
	pos := sourceRange(t, src, "true")
	diag := NewError(pos, TypeMismatch, "expected type `i32`, found `bool`")
	reporter := NewReporter()
	reporter.Report(diag)

	var out bytes.Buffer
	reporter.Print(&out)
	got := out.String()
	if !strings.Contains(got, "...") {
		t.Fatalf("expected truncated line with ellipsis:\n%s", got)
	}
	foundCaret := false
	for _, line := range strings.Split(got, "\n") {
		if strings.HasPrefix(line, "      | ") && strings.HasSuffix(line, "^^^^") {
			foundCaret = true
		}
	}
	if !foundCaret {
		t.Fatalf("expected caret line for truncated snippet:\n%s", got)
	}
}

func TestDiagnosticOrderAndDeduplication(t *testing.T) {
	src := reader.New("test.sim", []byte("let a = 1\nlet b = 2\n"))
	reporter := NewReporter()
	reporter.Error(sourceRange(t, src, "b"), TypeMismatch, "second")
	reporter.Error(sourceRange(t, src, "a"), TypeMismatch, "first")
	reporter.Error(sourceRange(t, src, "a"), TypeMismatch, "first")
	diags := reporter.Diagnostics()
	if len(diags) != 2 {
		t.Fatalf("diagnostic count = %d, want 2", len(diags))
	}
	if diags[0].Message != "first" || diags[1].Message != "second" {
		t.Fatalf("diagnostics not sorted by source position: %+v", diags)
	}
}

func TestWarningDoesNotCountAsError(t *testing.T) {
	src := reader.New("test.sim", []byte("let a = 1\n"))
	reporter := NewReporter()
	reporter.Warning(sourceRange(t, src, "a"), UnusedLocal, "unused")
	if reporter.HasErrors() {
		t.Fatal("warning should not mark reporter as having errors")
	}
	if len(reporter.Diagnostics()) != 1 || reporter.Diagnostics()[0].Severity != SeverityWarning {
		t.Fatalf("diagnostics = %+v", reporter.Diagnostics())
	}
}

func TestCategoryForAllCodes(t *testing.T) {
	codes := []Code{
		InvalidUTF8, InvalidCharacter, UnterminatedBlockComment, UnexpectedToken,
		ExpectedToken, ExpectedSeparator, UnclosedBlock, DuplicateFunction,
		DuplicateDeclaration, MissingConstInitializer, InvalidGlobalType, InvalidABIType, ConflictingAttributes, ConstEvalError, RecursiveType,
		InvalidCast, InvalidIndex, InvalidArrayLength, UnknownPath,
		DependencyCycle, PrivateItem, ImportConflict, DuplicateParameter,
		MissingMain, InvalidMainSignature, UnknownType, TypeMismatch,
		ConditionTypeMismatch, OperatorTypeMismatch, AssignmentTypeMismatch,
		ArgumentTypeMismatch, BreakTypeMismatch, IndexTypeMismatch,
		IntegerLiteralOutOfRange, InvalidIntegerLiteral, InvalidFloatLiteral,
		FloatLiteralOutOfRange, InvalidCharLiteral, UnterminatedChar,
		UnterminatedString, InvalidEscape, UnknownIdentifier, NotCallable,
		ArgumentCount, ReturnTypeMismatch, TryMismatch, MissingReturn, UnitNotReturnType,
		ChainedComparison, BreakOutsideLoop, InvalidBreakValue, ContinueOutsideLoop,
		UnsupportedForIn, DuplicateLocal, UnusedLocal, InvalidAssignmentTarget,
		ImmutableAssignment, UnitNotStorable, MissingLetTypeOrValue, MissingZeroValue,
		DuplicateField, MissingField, UnknownField, PrivateField,
		InvalidFieldAccess, NotStruct,
	}
	for _, code := range codes {
		if got := CategoryFor(code); got == "" {
			t.Errorf("code %s has empty category", code)
		}
	}
}

func TestPrintJSON(t *testing.T) {
	src := reader.New("test.sim", []byte("let x: i32 = true\n"))
	diag := NewError(sourceRange(t, src, "true"), TypeMismatch, "expected type `i32`, found `bool`").
		WithLabel(sourceRange(t, src, "i32"), "expected because of this annotation").
		WithNote("note text").
		WithHelp("help text").
		WithFix(sourceRange(t, src, "x"), "mut ", "declare as mutable")
	reporter := NewReporter()
	reporter.Report(diag)

	var out bytes.Buffer
	if err := reporter.PrintJSON(&out); err != nil {
		t.Fatalf("PrintJSON: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected one JSON line, got %d:\n%s", len(lines), out.String())
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &decoded); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, lines[0])
	}
	if decoded["severity"] != "error" || decoded["code"] != "type-mismatch" ||
		decoded["category"] != "G2" || decoded["path"] != "test.sim" {
		t.Fatalf("unexpected JSON metadata: %+v", decoded)
	}
	labels, ok := decoded["labels"].([]any)
	if !ok || len(labels) != 1 {
		t.Fatalf("labels = %#v", decoded["labels"])
	}
	fixes, ok := decoded["fixes"].([]any)
	if !ok || len(fixes) != 1 {
		t.Fatalf("fixes = %#v", decoded["fixes"])
	}
	location := decoded["range"].(map[string]any)
	start := location["start"].(map[string]any)
	end := location["end"].(map[string]any)
	if start["line"] != float64(1) || start["column"] != float64(14) || start["offset"] != float64(13) ||
		end["column"] != float64(18) || end["offset"] != float64(17) {
		t.Fatalf("unexpected range: %+v", location)
	}
}
