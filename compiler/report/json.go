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
	out := jsonDiagnostic{
		Severity: d.Severity,
		Code:     d.Code,
		Category: d.Category,
		Message:  d.Message,
		Path:     sourcePath(d.Position.Source),
		Range:    makeJSONRange(d.Position),
		Labels:   make([]jsonLabel, 0, len(d.Labels)),
		Notes:    append([]string{}, d.Notes...),
		Helps:    append([]string{}, d.Helps...),
		Fixes:    make([]jsonFix, 0, len(d.Fixes)),
	}
	if out.Severity == "" {
		out.Severity = SeverityError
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
	startLine, startCol := pos.LineCol()
	endLine, endCol := 1, 1
	if pos.Source != nil {
		endLine, endCol = pos.Source.Position(pos.End, pos.End).LineCol()
	} else {
		startLine, startCol = pos.LineCol()
	}
	return jsonRange{
		Start: jsonPoint{Offset: pos.Begin, Line: startLine, Column: startCol},
		End:   jsonPoint{Offset: pos.End, Line: endLine, Column: endCol},
	}
}
