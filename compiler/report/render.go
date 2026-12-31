package report

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/kkkunny/Sim/compiler/reader"
)

type renderSpan struct {
	pos     reader.Position
	message string
	primary bool
}

type renderGroup struct {
	src   *reader.Source
	spans []renderSpan
}

type lineMarker struct {
	startCol  int
	endCol    int
	message   string
	primary   bool
	multiline bool
}

func printDiagnostic(w io.Writer, d Diagnostic) error {
	var b strings.Builder
	severity := d.Severity
	if severity == "" {
		severity = SeverityError
	}
	path := sourcePath(d.Position.Source)
	line, col := d.Position.LineCol()
	fmt.Fprintf(&b, "%s:%d:%d: %s[%s]: %s\n", path, line, col, severity, d.Code, d.Message)

	groups := collectRenderGroups(d)
	for i, group := range groups {
		if group.src != nil && (i > 0 || group.src != d.Position.Source) {
			line, col := group.spans[0].pos.LineCol()
			fmt.Fprintf(&b, "  --> %s:%d:%d\n", sourcePath(group.src), line, col)
		}
		printRenderGroup(&b, group)
	}
	for _, note := range d.Notes {
		fmt.Fprintf(&b, "  = note: %s\n", note)
	}
	for _, help := range d.Helps {
		fmt.Fprintf(&b, "  = help: %s\n", help)
	}
	for _, fix := range d.Fixes {
		line, col := fix.Position.LineCol()
		verb := "replace with"
		if fix.Position.Begin == fix.Position.End {
			verb = "insert"
		}
		if fix.Message != "" {
			fmt.Fprintf(&b, "  = help: %s\n", fix.Message)
		}
		fmt.Fprintf(&b, "  = fix: at %s:%d:%d %s %q\n", sourcePath(fix.Position.Source), line, col, verb, fix.Replacement)
	}
	if d.Category != "" {
		fmt.Fprintf(&b, "  = category: %s\n", d.Category)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func collectRenderGroups(d Diagnostic) []*renderGroup {
	spans := make([]renderSpan, 0, len(d.Labels)+1)
	if d.Position.Source != nil {
		spans = append(spans, renderSpan{pos: d.Position, primary: true})
	}
	for _, label := range d.Labels {
		spans = append(spans, renderSpan{pos: label.Position, message: label.Message})
	}
	if len(spans) == 0 {
		return nil
	}
	groups := make([]*renderGroup, 0, 2)
	bySource := make(map[*reader.Source]*renderGroup)
	for _, span := range spans {
		group, ok := bySource[span.pos.Source]
		if !ok {
			group = &renderGroup{src: span.pos.Source}
			bySource[span.pos.Source] = group
			groups = append(groups, group)
		}
		group.spans = append(group.spans, span)
	}
	primary := d.Position.Source
	sort.SliceStable(groups, func(i, j int) bool {
		if groups[i].src == groups[j].src {
			return false
		}
		if groups[i].src == primary {
			return true
		}
		if groups[j].src == primary {
			return false
		}
		return sourcePath(groups[i].src) < sourcePath(groups[j].src)
	})
	return groups
}

func printRenderGroup(w io.Writer, group *renderGroup) {
	src := group.src
	if src == nil {
		for _, span := range group.spans {
			if span.message == "" {
				fmt.Fprintf(w, "  = label: %s:1:1\n", unknownSourcePath)
				continue
			}
			fmt.Fprintf(w, "  = label: %s:1:1: %s\n", unknownSourcePath, span.message)
		}
		return
	}
	markersByLine := make(map[int][]lineMarker)
	var multiRanges [][2]int

	for _, span := range group.spans {
		begin := span.pos.Begin
		end := span.pos.End
		if begin < 0 {
			begin = 0
		}
		if end < begin {
			end = begin
		}
		if begin > src.Len() {
			begin = src.Len()
		}
		if end > src.Len() {
			end = src.Len()
		}
		startLine, _ := src.LineCol(begin)
		startText, startOffset := src.Line(startLine)
		startRel := clampInt(begin-startOffset, 0, len(startText))

		if end == begin {
			markersByLine[startLine] = append(markersByLine[startLine], lineMarker{
				startCol: startRel,
				endCol:   startRel,
				message:  span.message,
				primary:  span.primary,
			})
			continue
		}
		endLine, _ := src.LineCol(end)
		endText, endOffset := src.Line(endLine)
		if endLine == startLine {
			endRel := clampInt(end-startOffset, startRel, len(endText))
			markersByLine[startLine] = append(markersByLine[startLine], lineMarker{
				startCol: startRel,
				endCol:   endRel,
				message:  span.message,
				primary:  span.primary,
			})
			continue
		}
		markersByLine[startLine] = append(markersByLine[startLine], lineMarker{
			startCol:  startRel,
			endCol:    len(startText),
			message:   span.message,
			primary:   span.primary,
			multiline: true,
		})
		lastLine := endLine
		lastRel := clampInt(end-endOffset, 0, len(endText))
		if end == endOffset && endLine > startLine {
			lastLine = endLine - 1
			lastText, _ := src.Line(lastLine)
			lastRel = len(lastText)
		}
		// 跨一行且终止于下一行行首时，最后一行回退到起始行；起始行标记已覆盖到行尾，
		// 不能再追加第二条标记，否则同一行会渲染出重复的标记行。
		if lastLine > startLine {
			markersByLine[lastLine] = append(markersByLine[lastLine], lineMarker{
				startCol:  0,
				endCol:    lastRel,
				message:   span.message,
				primary:   span.primary,
				multiline: true,
			})
			if lastLine > startLine+1 {
				multiRanges = append(multiRanges, [2]int{startLine, lastLine})
			}
		}
	}

	showLines := make(map[int]bool)
	for line := range markersByLine {
		showLines[line] = true
	}
	for line, markers := range markersByLine {
		for _, marker := range markers {
			if marker.multiline {
				continue
			}
			for _, contextLine := range []int{line - 1, line + 1} {
				if contextLine < 1 || contextLine > src.LineCount() || showLines[contextLine] {
					continue
				}
				if insideMultiRange(contextLine, multiRanges) {
					continue
				}
				text, _ := src.Line(contextLine)
				if strings.TrimSpace(text) == "" {
					continue
				}
				showLines[contextLine] = true
			}
		}
	}

	lines := make([]int, 0, len(showLines))
	for line := range showLines {
		if line >= 1 && line <= src.LineCount() {
			lines = append(lines, line)
		}
	}
	sort.Ints(lines)

	previousLine := 0
	for _, line := range lines {
		if previousLine != 0 && line > previousLine+1 {
			fmt.Fprint(w, "      | ...\n")
		}
		previousLine = line
		printSourceLine(w, src, line, markersByLine[line])
	}
}

func insideMultiRange(line int, ranges [][2]int) bool {
	for _, r := range ranges {
		if line > r[0] && line < r[1] {
			return true
		}
	}
	return false
}

func printSourceLine(w io.Writer, src *reader.Source, line int, markers []lineMarker) {
	text, _ := src.Line(line)
	cells := buildDisplayCells(text)
	totalWidth := cellsWidth(cells)
	if len(markers) == 0 {
		rendered := renderWindow(cells, 0, maxSnippetWidth, true)
		fmt.Fprintf(w, lineNumberFormat, line, rendered.text)
		return
	}
	sort.SliceStable(markers, func(i, j int) bool {
		if markers[i].startCol != markers[j].startCol {
			return markers[i].startCol < markers[j].startCol
		}
		if markers[i].primary != markers[j].primary {
			return markers[i].primary
		}
		return markers[i].endCol < markers[j].endCol
	})
	focusCol := byteOffsetToDisplayCol(cells, markers[0].startCol)
	startCol := 0
	endCol := totalWidth
	if totalWidth > maxSnippetWidth {
		startCol = max(0, focusCol-maxSnippetWidth/3)
		endCol = min(totalWidth, startCol+maxSnippetWidth)
		if endCol == totalWidth && endCol-startCol < maxSnippetWidth {
			startCol = max(0, endCol-maxSnippetWidth)
		}
	}
	rendered := renderWindow(cells, startCol, endCol, true)
	fmt.Fprintf(w, lineNumberFormat, line, rendered.text)

	lineWidth := cellsWidth(buildDisplayCells(rendered.text))
	for _, marker := range markers {
		markerStart := byteOffsetToDisplayCol(cells, marker.startCol)
		markerEnd := byteOffsetToDisplayCol(cells, marker.endCol)
		relStart := rendered.prefixWidth + markerStart - rendered.startCol
		relEnd := rendered.prefixWidth + markerEnd - rendered.startCol
		if relStart < 0 {
			relStart = 0
		}
		if relStart > lineWidth {
			relStart = lineWidth
		}
		if relEnd <= relStart {
			relEnd = relStart + 1
		}
		if relEnd > lineWidth {
			relEnd = lineWidth
		}
		if relEnd <= relStart {
			relEnd = relStart + 1
		}
		markerChar := primaryMarker
		if !marker.primary {
			markerChar = secondaryMarker
		}
		message := noMarkerSuffix
		if marker.message != "" {
			message = " " + marker.message
		}
		fmt.Fprintf(
			w,
			markerLineFormat,
			strings.Repeat(" ", relStart),
			strings.Repeat(string(markerChar), relEnd-relStart),
			message,
		)
	}
}

type renderedWindow struct {
	text        string
	startCol    int
	prefixWidth int
}

func renderWindow(cells []displayCell, wantStart, wantEnd int, withEllipsis bool) renderedWindow {
	totalWidth := cellsWidth(cells)
	startIdx := len(cells)
	startCol := totalWidth
	col := 0
	for i, cell := range cells {
		if col+cell.width > wantStart {
			startIdx = i
			startCol = col
			break
		}
		col += cell.width
	}
	if startIdx == len(cells) {
		startCol = totalWidth
	}
	endIdx := startIdx
	col = startCol
	for endIdx < len(cells) && col < wantEnd {
		col += cells[endIdx].width
		endIdx++
	}
	var b strings.Builder
	prefixWidth := 0
	if withEllipsis && startIdx > 0 {
		b.WriteString(ellipsisText)
		prefixWidth = ellipsisWidth
	}
	for _, cell := range cells[startIdx:endIdx] {
		b.WriteString(cell.text)
	}
	if withEllipsis && endIdx < len(cells) {
		b.WriteString(ellipsisText)
	}
	return renderedWindow{text: b.String(), startCol: startCol, prefixWidth: prefixWidth}
}

func clampInt(v, low, high int) int {
	if v < low {
		return low
	}
	if v > high {
		return high
	}
	return v
}
