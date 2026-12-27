package report

import (
	"fmt"
	"io"
	"strings"

	"github.com/kkkunny/Sim/compiler/reader"
)

type Diagnostic struct {
	Code     Code
	Message  string
	Position reader.Position
}

type Reporter struct {
	diagnostics []Diagnostic
}

func NewReporter() *Reporter {
	return &Reporter{}
}

func (r *Reporter) Error(pos reader.Position, code Code, format string, args ...any) {
	r.diagnostics = append(r.diagnostics, Diagnostic{
		Code:     code,
		Message:  fmt.Sprintf(format, args...),
		Position: pos,
	})
}

func (r *Reporter) Diagnostics() []Diagnostic { return r.diagnostics }

func (r *Reporter) HasErrors() bool { return len(r.diagnostics) > 0 }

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

// Print 将全部诊断按源码范围格式化写入 w。
func (r *Reporter) Print(w io.Writer) {
	for _, d := range r.diagnostics {
		printDiagnostic(w, d)
	}
}

func printDiagnostic(w io.Writer, d Diagnostic) {
	pos := d.Position
	line, col := pos.LineCol()
	fmt.Fprintf(w, "%s:%d:%d: error[%s]: %s\n", pos.Source.Path(), line, col, d.Code, d.Message)

	text, lineStart := pos.Source.Line(line)
	fmt.Fprintf(w, "%5d | %s\n", line, text)
	begin := pos.Begin - lineStart
	end := pos.End - lineStart
	if begin < 0 {
		begin = 0
	}
	if begin > len(text) {
		begin = len(text)
	}
	if end <= begin {
		end = begin + 1
	}
	if end > len(text) {
		end = len(text)
	}
	if begin > len(text) {
		begin = len(text)
	}
	fmt.Fprintf(w, "      | %s%s\n", strings.Repeat(" ", begin), strings.Repeat("^", max(1, end-begin)))
}
