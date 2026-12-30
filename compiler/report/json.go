package report

import (
	"encoding/json"
	"io"

	"github.com/kkkunny/Sim/compiler/reader"
)

type jsonPoint struct {
	Offset int `json:"offset"`
	Line   int `json:"line"`
	Column int `json:"column"`
}

type jsonRange struct {
	Start jsonPoint `json:"start"`
	End   jsonPoint `json:"end"`
}

type jsonLabel struct {
	Message string    `json:"message"`
	Path    string    `json:"path"`
	Range   jsonRange `json:"range"`
}

type jsonFix struct {
	Message     string    `json:"message"`
	Path        string    `json:"path"`
	Range       jsonRange `json:"range"`
	Replacement string    `json:"replacement"`
}

type jsonDiagnostic struct {
	Severity Severity    `json:"severity"`
	Code     Code        `json:"code"`
	Category Category    `json:"category"`
	Message  string      `json:"message"`
	Path     string      `json:"path"`
	Range    jsonRange   `json:"range"`
	Labels   []jsonLabel `json:"labels"`
	Notes    []string    `json:"notes"`
	Helps    []string    `json:"helps"`
	Fixes    []jsonFix   `json:"fixes"`
}

func printJSONDiagnostic(w io.Writer, d Diagnostic) error {
	severity := d.Severity
	if severity == "" {
		severity = SeverityError
	}
	category := d.Category
	if category == "" {
		category = CategoryFor(d.Code)
	}
	out := jsonDiagnostic{
		Severity: severity,
		Code:     d.Code,
		Category: category,
		Message:  d.Message,
		Path:     sourcePath(d.Position.Source),
		Range:    makeJSONRange(d.Position),
		Labels:   make([]jsonLabel, 0, len(d.Labels)),
		Notes:    append([]string{}, d.Notes...),
		Helps:    append([]string{}, d.Helps...),
		Fixes:    make([]jsonFix, 0, len(d.Fixes)),
	}
	for _, label := range d.Labels {
		out.Labels = append(out.Labels, jsonLabel{
			Message: label.Message,
			Path:    sourcePath(label.Position.Source),
			Range:   makeJSONRange(label.Position),
		})
	}
	for _, fix := range d.Fixes {
		out.Fixes = append(out.Fixes, jsonFix{
			Message:     fix.Message,
			Path:        sourcePath(fix.Position.Source),
			Range:       makeJSONRange(fix.Position),
			Replacement: fix.Replacement,
		})
	}
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	return encoder.Encode(out)
}

func makeJSONRange(pos reader.Position) jsonRange {
	startOffset, endOffset := pos.Begin, pos.End
	startLine, startCol := 1, 1
	endLine, endCol := 1, 1
	if pos.Source != nil {
		normalized := pos.Source.Position(pos.Begin, pos.End)
		startOffset, endOffset = normalized.Begin, normalized.End
		startLine, startCol = pos.Source.LineCol(startOffset)
		endLine, endCol = pos.Source.LineCol(endOffset)
	}
	return jsonRange{
		Start: jsonPoint{Offset: startOffset, Line: startLine, Column: startCol},
		End:   jsonPoint{Offset: endOffset, Line: endLine, Column: endCol},
	}
}
