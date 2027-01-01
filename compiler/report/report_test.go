package report

import (
	"bytes"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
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
	if err := reporter.Print(&out); err != nil {
		t.Fatalf("Print: %v", err)
	}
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
	if err := reporter.Print(&out); err != nil {
		t.Fatalf("Print: %v", err)
	}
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
	if err := reporter.Print(&out); err != nil {
		t.Fatalf("Print: %v", err)
	}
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
	if err := reporter.Print(&out); err != nil {
		t.Fatalf("Print: %v", err)
	}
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

func TestDiagnosticDeduplicationIncludesAllRenderedFields(t *testing.T) {
	src := reader.New("test.sim", []byte("let a = 1\nlet b = 2\n"))
	pos := sourceRange(t, src, "a")
	labelPos := sourceRange(t, src, "b")
	fixPos := src.Position(0, 0)
	base := func() *Diagnostic {
		return NewError(pos, TypeMismatch, "duplicate")
	}
	full := func() *Diagnostic {
		return base().
			WithLabel(labelPos, "secondary").
			WithNote("note text").
			WithHelp("help text").
			WithFix(fixPos, "mut ", "apply fix")
	}

	reporter := NewReporter()
	// Exact duplicates still deduplicate, including matching secondary fields.
	reporter.Report(base())
	reporter.Report(base())
	reporter.Report(full())
	reporter.Report(full())

	// Every rendered field contributes to identity, so differing details are kept.
	reporter.Report(base().WithLabel(labelPos, "secondary"))
	reporter.Report(base().WithLabel(pos, "secondary"))
	reporter.Report(base().WithNote("note text"))
	reporter.Report(base().WithHelp("help text"))
	reporter.Report(base().WithFix(fixPos, "mut ", "apply fix"))
	reporter.Report(base().WithFix(fixPos, "const ", "apply fix"))
	customCategory := base()
	customCategory.Category = CategoryG7
	reporter.Report(customCategory)
	customSeverity := base()
	customSeverity.Severity = SeverityWarning
	reporter.Report(customSeverity)

	diags := reporter.Diagnostics()
	// bare base (deduped) + distinct full + 2 labeled + note + help + 2 fixes +
	// custom category + custom severity = 10.
	if len(diags) != 10 {
		t.Fatalf("diagnostic count = %d, want 10:\n%s", len(diags), formatTestDiagnostics(reporter))
	}
	if diags[0].Message != "duplicate" {
		t.Fatalf("unexpected ordering: %+v", diags)
	}
	var text bytes.Buffer
	if err := reporter.Print(&text); err != nil {
		t.Fatalf("Print: %v", err)
	}
	wantRendered := []string{
		"secondary", "note text", "help text", `insert "mut "`, `insert "const "`,
		"= category: G7", "warning[type-mismatch]",
	}
	for _, want := range wantRendered {
		if !strings.Contains(text.String(), want) {
			t.Errorf("rendered diagnostics missing %q:\n%s", want, text.String())
		}
	}
}

func formatTestDiagnostics(reporter *Reporter) string {
	var out bytes.Buffer
	_ = reporter.Print(&out)
	return out.String()
}

func TestDiagnosticDeduplicationNormalizesPositionsAndPaths(t *testing.T) {
	src := reader.New("test.sim", []byte("let a = 1\n"))
	reporter := NewReporter()

	nilA := NewError(reader.Position{}, TypeMismatch, "same nil").
		WithLabel(reader.Position{}, "label").
		WithFix(reader.Position{}, "x", "fix")
	nilB := NewError(reader.Position{Begin: 5, End: 7}, TypeMismatch, "same nil").
		WithLabel(reader.Position{Begin: 9, End: 3}, "label").
		WithFix(reader.Position{Begin: -2, End: 100}, "x", "fix")
	reporter.Report(nilA)
	reporter.Report(nilB)

	srcA := NewError(reader.Position{Source: src, Begin: -4, End: 100}, TypeMismatch, "same src").
		WithLabel(reader.Position{Source: src, Begin: 99, End: -2}, "lbl").
		WithFix(reader.Position{Source: src, Begin: 100, End: 200}, "y", "fix")
	srcB := NewError(src.Position(0, src.Len()), TypeMismatch, "same src").
		WithLabel(src.Position(src.Len(), 0), "lbl").
		WithFix(src.Position(src.Len(), src.Len()), "y", "fix")
	reporter.Report(srcA)
	reporter.Report(srcB)
	// Distinct Source instances with the same path and normalized range render
	// identically and must deduplicate just like the same instance.
	other := reader.New("test.sim", []byte("let a = 1\n"))
	reporter.Report(NewError(other.Position(0, other.Len()), TypeMismatch, "same src").
		WithLabel(other.Position(other.Len(), 0), "lbl").
		WithFix(other.Position(other.Len(), other.Len()), "y", "fix"))

	diags := reporter.Diagnostics()
	if len(diags) != 2 {
		t.Fatalf("diagnostic count = %d, want 2:\n%s", len(diags), formatTestDiagnostics(reporter))
	}

	var text bytes.Buffer
	if err := reporter.Print(&text); err != nil {
		t.Fatalf("Print: %v", err)
	}
	if !strings.Contains(text.String(), "<unknown>:1:1: error[type-mismatch]: same nil") {
		t.Fatalf("nil-source text output missing normalized header:\n%s", text.String())
	}
	if !strings.Contains(text.String(), "test.sim:1:1: error[type-mismatch]: same src") {
		t.Fatalf("sourced text output missing normalized header:\n%s", text.String())
	}

	var jsonOut bytes.Buffer
	if err := reporter.PrintJSON(&jsonOut); err != nil {
		t.Fatalf("PrintJSON: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(jsonOut.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("JSON diagnostic count = %d, want 2:\n%s", len(lines), jsonOut.String())
	}
	for i, line := range lines {
		var decoded map[string]any
		if err := json.Unmarshal([]byte(line), &decoded); err != nil {
			t.Fatalf("invalid JSON diagnostic %d: %v\n%s", i, err, line)
		}
		location := decoded["range"].(map[string]any)
		start := location["start"].(map[string]any)
		end := location["end"].(map[string]any)
		switch i {
		case 0:
			if decoded["path"] != "<unknown>" || start["offset"] != float64(0) || end["offset"] != float64(0) ||
				start["line"] != float64(1) || start["column"] != float64(1) ||
				end["line"] != float64(1) || end["column"] != float64(1) {
				t.Fatalf("nil-source JSON not normalized: %+v", decoded)
			}
		case 1:
			if decoded["path"] != "test.sim" || start["offset"] != float64(0) ||
				end["offset"] != float64(src.Len()) || start["line"] != float64(1) ||
				start["column"] != float64(1) || end["line"] != float64(2) ||
				end["column"] != float64(1) {
				t.Fatalf("sourced JSON not normalized: %+v", decoded)
			}
		}
	}
}

func TestReporterCopiesDiagnosticsForIsolation(t *testing.T) {
	src := reader.New("iso.sim", []byte("let a = 1\n"))
	input := &Diagnostic{
		Code:     TypeMismatch,
		Message:  "original",
		Position: src.Position(0, 1),
	}
	input.WithLabel(src.Position(0, 1), "label").
		WithNote("note").
		WithHelp("help").
		WithFix(src.Position(0, 1), "x", "fix")
	reporter := NewReporter()
	reporter.Report(input)

	if input.Severity != "" || input.Category != "" {
		t.Fatalf("Report mutated caller diagnostic defaults: severity=%q category=%q", input.Severity, input.Category)
	}
	input.Message = "mutated"
	input.Labels[0].Message = "mutated label"
	input.Notes[0] = "mutated note"
	input.Helps[0] = "mutated help"
	input.Fixes[0].Message = "mutated fix"

	checkOriginal := func(label string, got []Diagnostic) {
		t.Helper()
		if len(got) != 1 {
			t.Fatalf("%s: diagnostic count = %d, want 1", label, len(got))
		}
		d := got[0]
		if d.Message != "original" || len(d.Labels) != 1 || d.Labels[0].Message != "label" ||
			len(d.Notes) != 1 || d.Notes[0] != "note" || len(d.Helps) != 1 || d.Helps[0] != "help" ||
			len(d.Fixes) != 1 || d.Fixes[0].Message != "fix" {
			t.Fatalf("%s: diagnostic changed after caller mutation: %+v", label, d)
		}
	}
	checkOriginal("after input mutation", reporter.Diagnostics())

	returned := reporter.Diagnostics()
	returned[0].Message = "changed"
	returned[0].Labels[0].Message = "changed label"
	returned[0].Notes[0] = "changed note"
	returned[0].Helps[0] = "changed help"
	returned[0].Fixes[0].Message = "changed fix"
	checkOriginal("after returned copy mutation", reporter.Diagnostics())

	var out bytes.Buffer
	if err := reporter.Print(&out); err != nil {
		t.Fatalf("Print: %v", err)
	}
	for _, want := range []string{"original", "label", "note", "help", "fix"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("Print output missing %q:\n%s", want, out.String())
		}
	}
	for _, unwanted := range []string{"mutated", "changed"} {
		if strings.Contains(out.String(), unwanted) {
			t.Errorf("Print output contains caller mutation %q:\n%s", unwanted, out.String())
		}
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
	expected := map[Code]Category{
		InvalidUTF8: CategoryG1, InvalidCharacter: CategoryG1, UnterminatedBlockComment: CategoryG1,
		UnexpectedToken: CategoryG1, ExpectedToken: CategoryG1, ExpectedSeparator: CategoryG1,
		UnclosedBlock: CategoryG1, ChainedComparison: CategoryG1, UnsupportedForIn: CategoryG1,
		InvalidIntegerLiteral: CategoryG1, InvalidFloatLiteral: CategoryG1, InvalidCharLiteral: CategoryG1,
		UnterminatedChar: CategoryG1, UnterminatedString: CategoryG1, InvalidEscape: CategoryG1,
		MissingLetTypeOrValue: CategoryG1, MissingFunctionBody: CategoryG1, MissingTypeBody: CategoryG1,
		NestingLimit: CategoryG1,

		TypeMismatch: CategoryG2, ConditionTypeMismatch: CategoryG2, OperatorTypeMismatch: CategoryG2,
		AssignmentTypeMismatch: CategoryG2, ArgumentTypeMismatch: CategoryG2,
		IndexTypeMismatch: CategoryG2, IntegerLiteralOutOfRange: CategoryG2, FloatLiteralOutOfRange: CategoryG2,
		InvalidCast: CategoryG2, InvalidArrayLength: CategoryG2, UnitNotReturnType: CategoryG2,
		UnitNotStorable: CategoryG2, InvalidIndex: CategoryG2, NotCallable: CategoryG2,
		ArgumentCount: CategoryG2, InvalidMainSignature: CategoryG2, InvalidVariantPayload: CategoryG2,
		InvalidDiscriminant: CategoryG2, DiscriminantOutOfRange: CategoryG2, NotEnum: CategoryG2,
		PatternTypeMismatch: CategoryG2, InvalidTypeArguments: CategoryG2, TypeArgumentInference: CategoryG2,
		NestedReference: CategoryG2, InvalidDeref: CategoryG2, InvalidSelfReceiver: CategoryG2,
		InvalidSelfContext: CategoryG2, InvalidGlobalType: CategoryG2, InvalidABIType: CategoryG2,

		DuplicateFunction: CategoryG3, DuplicateDeclaration: CategoryG3, DuplicateParameter: CategoryG3,
		DuplicateLocal: CategoryG3, DuplicateField: CategoryG3, DuplicateVariant: CategoryG3,
		DuplicateDiscriminant: CategoryG3, UnusedLocal: CategoryG3, UnusedMustUse: CategoryG3,

		ImmutableAssignment: CategoryG4, ImmutableFieldAssignment: CategoryG4, InvalidAssignmentTarget: CategoryG4,
		InvalidBorrowPlace: CategoryG4, ImmutableBorrow: CategoryG4, UseAfterMove: CategoryG4,
		InvalidMove: CategoryG4, BorrowConflict: CategoryG4, CopyDropConflict: CategoryG4,

		ReferenceEscape: CategoryG5,

		VariantArgCount: CategoryG6, PatternArgCount: CategoryG6, InvalidPatternBinding: CategoryG6,
		NonExhaustiveMatch: CategoryG6,

		ReturnTypeMismatch: CategoryG7, BreakTypeMismatch: CategoryG7, TryMismatch: CategoryG7,
		MissingReturn: CategoryG7, MissingMain: CategoryG7, BreakOutsideLoop: CategoryG7,
		InvalidBreakValue:   CategoryG7,
		ContinueOutsideLoop: CategoryG7,

		PrivateItem: CategoryG8, PrivateField: CategoryG8, MissingField: CategoryG8,
		UnknownField: CategoryG8, InvalidFieldAccess: CategoryG8, NotStruct: CategoryG8,

		MissingZeroValue: CategoryG9,

		MissingTraitItem: CategoryG10, UnknownTraitItem: CategoryG10, TraitSignatureMismatch: CategoryG10,
		InherentImplForeign: CategoryG10, InvalidInherentItem: CategoryG10, DuplicateInherentItem: CategoryG10,
		UnknownAssociatedFunction: CategoryG10, MissingTraitImpl: CategoryG10, AssociatedFunctionAsMethod: CategoryG10,
		InvalidReceiver: CategoryG10, MethodNotFound: CategoryG10, AmbiguousMethod: CategoryG10,
		UnknownAssociatedItem: CategoryG10, OrphanImpl: CategoryG10, TraitImplConflict: CategoryG10,
		MissingSupertraitImpl: CategoryG10, NotCopy: CategoryG10,

		RecursiveType: CategoryG11,

		ConstEvalError: CategoryG12, MissingConstInitializer: CategoryG12,

		UnknownPath: CategoryG15, DependencyCycle: CategoryG15, ImportConflict: CategoryG15,
		UnknownType: CategoryG15, UnknownTrait: CategoryG15, CyclicTrait: CategoryG15,
		UnknownIdentifier: CategoryG15, UnknownVariant: CategoryG15, UnknownAttribute: CategoryG15,
		InvalidAttributeArgument: CategoryG15, InvalidAttributeTarget: CategoryG15, ConflictingAttributes: CategoryG15,
	}

	declared := declaredCodes(t)
	if len(declared) != len(expected) {
		t.Fatalf("declared Code constants = %d, expected table has %d entries", len(declared), len(expected))
	}
	for _, code := range declared {
		want, ok := expected[code]
		if !ok {
			t.Errorf("Code constant %q is missing from the expected category table", code)
			continue
		}
		if got := CategoryFor(code); got != want {
			t.Errorf("CategoryFor(%q) = %q, want %q", code, got, want)
		}
		if got, ok := KnownCategoryFor(code); !ok || got != want {
			t.Errorf("KnownCategoryFor(%q) = (%q, %v), want (%q, true)", code, got, ok, want)
		}
	}
	declaredLookup := declaredSet(declared)
	for code := range expected {
		if !declaredLookup[code] {
			t.Errorf("expected table contains non-constant code %q", code)
		}
	}
	for code := range categoryByCode {
		if _, ok := expected[code]; !ok {
			t.Errorf("categoryByCode contains unexpected code %q", code)
		}
	}

	// 文档一致性：每个已使用的类别都必须在 docs/guarantees.md 的保证表中定义。
	doc, err := os.ReadFile("../../docs/guarantees.md")
	if err != nil {
		t.Fatalf("read docs/guarantees.md: %v", err)
	}
	documented := make(map[Category]bool)
	guaranteeRows := make(map[Category]string)
	for _, line := range strings.Split(string(doc), "\n") {
		fields := strings.Split(line, "|")
		if len(fields) >= 3 {
			category := Category(strings.TrimSpace(fields[1]))
			documented[category] = true
			guaranteeRows[category] = line
		}
	}
	for _, want := range expected {
		if !documented[want] {
			t.Errorf("category %q is not documented in docs/guarantees.md", want)
		}
	}
	if !strings.Contains(string(doc), "| G4 |") || !strings.Contains(string(doc), "`Drop` 类型实现 `Copy`") {
		t.Error("docs/guarantees.md G4 must describe the Drop/Copy conflict")
	}
	// G7 明确列出 `break Expr` 类型一致性，因此 break-type-mismatch 必须映射到 G7，
	// 不能因实现细节落到通用类型错误 G2。
	if row := guaranteeRows[CategoryG7]; !strings.Contains(row, "`break Expr`") || !strings.Contains(row, "类型一致") {
		t.Errorf("docs/guarantees.md G7 must describe break Expr type consistency, got %q", row)
	}
	if got := CategoryFor(BreakTypeMismatch); got != CategoryG7 {
		t.Errorf("CategoryFor(%q) = %q, want G7 from docs/guarantees.md", BreakTypeMismatch, got)
	}
	if !strings.Contains(string(doc), "FallbackCategory") || !strings.Contains(string(doc), "`G1`") {
		t.Error("docs/guarantees.md must document FallbackCategory fallback G1")
	}

	if _, ok := KnownCategoryFor(Code("not-a-real-code")); ok {
		t.Error("unknown code must not be reported as known")
	}
	if got := CategoryFor(Code("not-a-real-code")); got != FallbackCategory {
		t.Errorf("CategoryFor(unknown) = %q, want explicit fallback %q", got, FallbackCategory)
	}
}

func declaredCodes(t *testing.T) []Code {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "code.go", nil, 0)
	if err != nil {
		t.Fatalf("parse code.go: %v", err)
	}
	var codes []Code
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			valueSpec, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			ident, ok := valueSpec.Type.(*ast.Ident)
			if !ok || ident.Name != "Code" {
				continue
			}
			for i := range valueSpec.Names {
				valueIndex := i
				if valueIndex >= len(valueSpec.Values) {
					valueIndex = len(valueSpec.Values) - 1
				}
				if valueIndex < 0 {
					t.Fatalf("Code constant %s has no value literal", valueSpec.Names[i].Name)
				}
				literal, ok := valueSpec.Values[valueIndex].(*ast.BasicLit)
				if !ok || literal.Kind != token.STRING {
					t.Fatalf("Code constant %s value is not a string literal", valueSpec.Names[i].Name)
				}
				value, err := strconv.Unquote(literal.Value)
				if err != nil {
					t.Fatalf("unquote Code constant %s: %v", valueSpec.Names[i].Name, err)
				}
				codes = append(codes, Code(value))
			}
		}
	}
	if len(codes) == 0 {
		t.Fatal("found no Code constants in code.go")
	}
	return codes
}

func declaredSet(codes []Code) map[Code]bool {
	set := make(map[Code]bool, len(codes))
	for _, code := range codes {
		set[code] = true
	}
	return set
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, errors.New("write failed")
}

func TestPrintReturnsWriterError(t *testing.T) {
	src := reader.New("test.sim", []byte("let a = 1\n"))
	reporter := NewReporter()
	reporter.Error(sourceRange(t, src, "a"), TypeMismatch, "bad")
	if err := reporter.Print(failingWriter{}); err == nil {
		t.Fatal("Print should return writer errors")
	}
	if err := reporter.PrintJSON(failingWriter{}); err == nil {
		t.Fatal("PrintJSON should return writer errors")
	}
}

func TestRenderMultilineEndingAtNextLineStartDoesNotDuplicateMarker(t *testing.T) {
	src := reader.New("test.sim", []byte("let a = 1\nlet b = 2\n"))
	// [4,10) 覆盖 "a = 1\n"：起始于第 1 行，终止于第 2 行行首。
	diag := NewError(src.Position(4, 10), UnclosedBlock, "ends at next line start")
	reporter := NewReporter()
	reporter.Report(diag)

	var out bytes.Buffer
	if err := reporter.Print(&out); err != nil {
		t.Fatalf("Print: %v", err)
	}
	markerLines := 0
	for _, line := range strings.Split(out.String(), "\n") {
		if strings.HasPrefix(line, "      | ") {
			markerLines++
		}
	}
	if markerLines != 1 {
		t.Fatalf("expected exactly one marker line, got %d:\n%s", markerLines, out.String())
	}
	if !strings.Contains(out.String(), "error[unclosed-block]: ends at next line start") {
		t.Fatalf("missing diagnostic message:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "      |     ^^^^^") {
		t.Fatalf("expected one marker covering the first line:\n%s", out.String())
	}
}

func TestPrintWarningRendersAndReportsNoError(t *testing.T) {
	src := reader.New("test.sim", []byte("let a = 1\n"))
	reporter := NewReporter()
	reporter.Warning(sourceRange(t, src, "a"), UnusedLocal, "unused")
	var out bytes.Buffer
	if err := reporter.Print(&out); err != nil {
		t.Fatalf("Print: %v", err)
	}
	if !strings.Contains(out.String(), "warning[unused-local]: unused") ||
		!strings.Contains(out.String(), "= category: G3") {
		t.Fatalf("warning output missing severity/category:\n%s", out.String())
	}
	if reporter.HasErrors() {
		t.Fatal("warning-only reporter must not have errors")
	}
}

func TestPrintJSONNormalizesCategoryAndRange(t *testing.T) {
	src := reader.New("test.sim", []byte("let a = 1\n"))
	var out bytes.Buffer
	if err := printJSONDiagnostic(&out, Diagnostic{
		Code:     TypeMismatch,
		Message:  "bad",
		Position: reader.Position{Source: src, Begin: 4, End: 100},
	}); err != nil {
		t.Fatalf("printJSONDiagnostic: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out.String())
	}
	if decoded["severity"] != "error" || decoded["category"] != "G2" {
		t.Fatalf("unexpected normalized metadata: %+v", decoded)
	}
	location := decoded["range"].(map[string]any)
	end := location["end"].(map[string]any)
	if end["offset"] != float64(src.Len()) {
		t.Fatalf("end offset = %v, want clamped %d", end["offset"], src.Len())
	}
}

func TestNilSourceDiagnosticNormalizesLocation(t *testing.T) {
	diag := NewError(reader.Position{}, TypeMismatch, "no source").
		WithLabel(reader.Position{}, "synthetic label").
		WithFix(reader.Position{Begin: 5, End: 7}, "x", "synthetic fix")
	reporter := NewReporter()
	reporter.Report(diag)

	var text bytes.Buffer
	if err := reporter.Print(&text); err != nil {
		t.Fatalf("Print: %v", err)
	}
	got := text.String()
	if !strings.HasPrefix(got, "<unknown>:1:1: error[type-mismatch]: no source\n") {
		t.Fatalf("nil-source text header mismatch:\n%s", got)
	}
	if strings.Contains(got, "\n:1:1:") {
		t.Fatalf("nil-source text contains empty path location:\n%s", got)
	}
	if !strings.Contains(got, "  = fix: at <unknown>:1:1 insert \"x\"\n") {
		t.Fatalf("nil-source fix location missing:\n%s", got)
	}
	if !strings.Contains(got, "  = label: <unknown>:1:1: synthetic label\n") {
		t.Fatalf("nil-source label message missing:\n%s", got)
	}

	var jsonOut bytes.Buffer
	if err := reporter.PrintJSON(&jsonOut); err != nil {
		t.Fatalf("PrintJSON: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(jsonOut.Bytes(), &decoded); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, jsonOut.String())
	}
	if decoded["path"] != "<unknown>" {
		t.Fatalf("JSON path = %v, want <unknown>", decoded["path"])
	}
	location := decoded["range"].(map[string]any)
	start := location["start"].(map[string]any)
	end := location["end"].(map[string]any)
	if start["offset"] != float64(0) || start["line"] != float64(1) || start["column"] != float64(1) ||
		end["offset"] != float64(0) || end["line"] != float64(1) || end["column"] != float64(1) {
		t.Fatalf("unexpected nil-source range: %+v", location)
	}
	labels := decoded["labels"].([]any)
	label := labels[0].(map[string]any)
	if label["path"] != "<unknown>" {
		t.Fatalf("JSON label path = %v, want <unknown>", label["path"])
	}
	if label["message"] != "synthetic label" {
		t.Fatalf("JSON label message = %v, want synthetic label", label["message"])
	}
	fixes := decoded["fixes"].([]any)
	fix := fixes[0].(map[string]any)
	if fix["path"] != "<unknown>" {
		t.Fatalf("JSON fix path = %v, want <unknown>", fix["path"])
	}
}

func TestNilSourceLabelOnSourcedDiagnosticRenders(t *testing.T) {
	src := reader.New("test.sim", []byte("let a = 1\n"))
	diag := NewError(sourceRange(t, src, "a"), TypeMismatch, "bad").
		WithLabel(reader.Position{}, "synthetic label")
	reporter := NewReporter()
	reporter.Report(diag)

	var text bytes.Buffer
	if err := reporter.Print(&text); err != nil {
		t.Fatalf("Print: %v", err)
	}
	if !strings.Contains(text.String(), "  = label: <unknown>:1:1: synthetic label\n") {
		t.Fatalf("nil-source label message missing from text output:\n%s", text.String())
	}
	if strings.Contains(text.String(), "--> <unknown>") {
		t.Fatalf("synthetic label should not emit an empty snippet header:\n%s", text.String())
	}

	var jsonOut bytes.Buffer
	if err := reporter.PrintJSON(&jsonOut); err != nil {
		t.Fatalf("PrintJSON: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(jsonOut.Bytes(), &decoded); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, jsonOut.String())
	}
	labels := decoded["labels"].([]any)
	if len(labels) != 1 {
		t.Fatalf("labels = %#v, want one", decoded["labels"])
	}
	label := labels[0].(map[string]any)
	if label["path"] != "<unknown>" || label["message"] != "synthetic label" {
		t.Fatalf("unexpected JSON label: %+v", label)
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
