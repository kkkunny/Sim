package report

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/kkkunny/Sim/compiler/reader"
)

// Severity 是诊断的严重级别
type Severity string

const (
	SeverityError   Severity = "error"
	SeverityWarning Severity = "warning"
)

// Label 是指向源码范围的附加标签
type Label struct {
	Position reader.Position
	Message  string
}

// Fix 是结构化的修复建议；Position 为零宽区间时表示插入
type Fix struct {
	Message     string
	Position    reader.Position
	Replacement string
}

// Diagnostic 是一条带源码范围的编译诊断
type Diagnostic struct {
	Severity Severity
	Code     Code
	Category Category
	Message  string
	Position reader.Position
	Labels   []Label
	Notes    []string
	Helps    []string
	Fixes    []Fix
}

// NewError 创建一条错误诊断，可继续链式添加标签、说明与修复建议
func NewError(pos reader.Position, code Code, format string, args ...any) *Diagnostic {
	return &Diagnostic{
		Severity: SeverityError,
		Code:     code,
		Category: CategoryFor(code),
		Message:  fmt.Sprintf(format, args...),
		Position: pos,
	}
}

// WithLabel 添加一个次级源码标签
func (d *Diagnostic) WithLabel(pos reader.Position, format string, args ...any) *Diagnostic {
	d.Labels = append(d.Labels, Label{Position: pos, Message: fmt.Sprintf(format, args...)})
	return d
}

// WithNote 添加一条补充说明
func (d *Diagnostic) WithNote(format string, args ...any) *Diagnostic {
	d.Notes = append(d.Notes, fmt.Sprintf(format, args...))
	return d
}

// WithHelp 添加一条修复提示
func (d *Diagnostic) WithHelp(format string, args ...any) *Diagnostic {
	d.Helps = append(d.Helps, fmt.Sprintf(format, args...))
	return d
}

// WithFix 添加一条结构化修复建议
func (d *Diagnostic) WithFix(pos reader.Position, replacement, format string, args ...any) *Diagnostic {
	d.Fixes = append(d.Fixes, Fix{
		Message:     fmt.Sprintf(format, args...),
		Position:    pos,
		Replacement: replacement,
	})
	return d
}

type diagnosticKey struct {
	path     string
	begin    int
	end      int
	code     Code
	category Category
	message  string
	severity Severity
	details  string
}

func normalizePosition(pos reader.Position) reader.Position {
	if pos.Source == nil {
		return reader.Position{}
	}
	return pos.Source.Position(pos.Begin, pos.End)
}

func cloneDiagnostic(d Diagnostic) Diagnostic {
	out := d
	out.Position = normalizePosition(d.Position)
	if d.Labels != nil {
		out.Labels = make([]Label, len(d.Labels))
		for i, label := range d.Labels {
			out.Labels[i] = Label{
				Position: normalizePosition(label.Position),
				Message:  label.Message,
			}
		}
	}
	if d.Notes != nil {
		out.Notes = make([]string, len(d.Notes))
		copy(out.Notes, d.Notes)
	}
	if d.Helps != nil {
		out.Helps = make([]string, len(d.Helps))
		copy(out.Helps, d.Helps)
	}
	if d.Fixes != nil {
		out.Fixes = make([]Fix, len(d.Fixes))
		for i, fix := range d.Fixes {
			out.Fixes[i] = Fix{
				Message:     fix.Message,
				Position:    normalizePosition(fix.Position),
				Replacement: fix.Replacement,
			}
		}
	}
	return out
}

// diagnosticDetails encodes every secondary rendered field so deduplication
// never drops labels, notes, help text, or fixes from an otherwise identical
// primary diagnostic.
func diagnosticDetails(d *Diagnostic) string {
	if len(d.Labels) == 0 && len(d.Notes) == 0 && len(d.Helps) == 0 && len(d.Fixes) == 0 {
		return ""
	}
	var b strings.Builder
	for _, label := range d.Labels {
		fmt.Fprintf(&b, "label\x00%q\x00%d\x00%d\x00%q\x00", sourcePath(label.Position.Source), label.Position.Begin, label.Position.End, label.Message)
	}
	for _, note := range d.Notes {
		fmt.Fprintf(&b, "note\x00%q\x00", note)
	}
	for _, help := range d.Helps {
		fmt.Fprintf(&b, "help\x00%q\x00", help)
	}
	for _, fix := range d.Fixes {
		fmt.Fprintf(&b, "fix\x00%q\x00%d\x00%d\x00%q\x00%q\x00", sourcePath(fix.Position.Source), fix.Position.Begin, fix.Position.End, fix.Message, fix.Replacement)
	}
	return b.String()
}

// Reporter 收集一次编译会话中的全部诊断
type Reporter struct {
	diagnostics []Diagnostic
	seen        map[diagnosticKey]bool
}

func NewReporter() *Reporter {
	return &Reporter{}
}

// Report 记录一条诊断，完全相同的诊断会被去重
func (r *Reporter) Report(d *Diagnostic) {
	if d == nil {
		return
	}
	stored := cloneDiagnostic(*d)
	if stored.Severity == "" {
		stored.Severity = SeverityError
	}
	if stored.Category == "" {
		stored.Category = CategoryFor(stored.Code)
	}
	key := diagnosticKey{
		path:     sourcePath(stored.Position.Source),
		begin:    stored.Position.Begin,
		end:      stored.Position.End,
		code:     stored.Code,
		category: stored.Category,
		message:  stored.Message,
		severity: stored.Severity,
		details:  diagnosticDetails(&stored),
	}
	if r.seen == nil {
		r.seen = make(map[diagnosticKey]bool)
	}
	if r.seen[key] {
		return
	}
	r.seen[key] = true
	r.diagnostics = append(r.diagnostics, stored)
}

func (r *Reporter) Error(pos reader.Position, code Code, format string, args ...any) {
	r.Report(NewError(pos, code, format, args...))
}

func (r *Reporter) Warning(pos reader.Position, code Code, format string, args ...any) {
	r.Report(&Diagnostic{
		Severity: SeverityWarning,
		Code:     code,
		Category: CategoryFor(code),
		Message:  fmt.Sprintf(format, args...),
		Position: pos,
	})
}

// Diagnostics 返回按源码位置稳定排序后的诊断副本
func (r *Reporter) Diagnostics() []Diagnostic {
	return sortedDiagnostics(r.diagnostics)
}

func (r *Reporter) HasErrors() bool {
	for _, d := range r.diagnostics {
		if d.Severity == SeverityError || d.Severity == "" {
			return true
		}
	}
	return false
}

// Mark 记录当前诊断位置，用于判断之后的分析是否新增诊断
type Mark struct {
	reporter *Reporter
	count    int
}

func (r *Reporter) Mark() Mark {
	return Mark{reporter: r, count: len(r.diagnostics)}
}

// Changed 报告自 Mark 创建后是否新增了诊断
func (m Mark) Changed() bool {
	return len(m.reporter.diagnostics) > m.count
}

// Print 将全部诊断按源码范围格式化写入 w
func (r *Reporter) Print(w io.Writer) error {
	for _, d := range sortedDiagnostics(r.diagnostics) {
		if err := printDiagnostic(w, d); err != nil {
			return err
		}
	}
	return nil
}

// PrintJSON 以每行一个 JSON 对象的形式输出诊断
func (r *Reporter) PrintJSON(w io.Writer) error {
	for _, d := range sortedDiagnostics(r.diagnostics) {
		if err := printJSONDiagnostic(w, d); err != nil {
			return err
		}
	}
	return nil
}

func sortedDiagnostics(diags []Diagnostic) []Diagnostic {
	result := make([]Diagnostic, len(diags))
	for i, diag := range diags {
		result[i] = cloneDiagnostic(diag)
	}
	sort.SliceStable(result, func(i, j int) bool {
		a, b := result[i], result[j]
		pa, pb := sourcePath(a.Position.Source), sourcePath(b.Position.Source)
		if pa != pb {
			return pa < pb
		}
		if a.Position.Begin != b.Position.Begin {
			return a.Position.Begin < b.Position.Begin
		}
		if a.Position.End != b.Position.End {
			return a.Position.End < b.Position.End
		}
		return a.Code < b.Code
	})
	return result
}

const unknownSourcePath = "<unknown>"

func sourcePath(src *reader.Source) string {
	if src == nil {
		return unknownSourcePath
	}
	return src.Path()
}
