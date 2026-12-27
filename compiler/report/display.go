package report

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	tabWidth         = 4
	maxSnippetWidth  = 120
	ellipsisText     = "..."
	ellipsisWidth    = 3
	noMarkerSuffix   = ""
	primaryMarker    = '^'
	secondaryMarker  = '-'
	lineNumberFormat = "%5d | %s\n"
	markerLineFormat = "      | %s%s%s\n"
)

type displayCell struct {
	text      string
	width     int
	byteStart int
	byteEnd   int
}

func buildDisplayCells(line string) []displayCell {
	cells := make([]displayCell, 0, len(line))
	col := 0
	for i := 0; i < len(line); {
		if line[i] == '\t' {
			width := tabWidth - col%tabWidth
			cells = append(cells, displayCell{
				text:      strings.Repeat(" ", width),
				width:     width,
				byteStart: i,
				byteEnd:   i + 1,
			})
			col += width
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(line[i:])
		if size <= 0 {
			size = 1
		}
		width := runeDisplayWidth(r)
		cells = append(cells, displayCell{
			text:      line[i : i+size],
			width:     width,
			byteStart: i,
			byteEnd:   i + size,
		})
		col += width
		i += size
	}
	return cells
}

func cellsWidth(cells []displayCell) int {
	width := 0
	for _, cell := range cells {
		width += cell.width
	}
	return width
}

func byteOffsetToDisplayCol(cells []displayCell, offset int) int {
	col := 0
	for _, cell := range cells {
		if cell.byteStart >= offset {
			break
		}
		col += cell.width
	}
	return col
}

func runeDisplayWidth(r rune) int {
	if r == 0 || r == '\u200b' || r == '\ufeff' || unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) {
		return 0
	}
	if isWideRune(r) {
		return 2
	}
	return 1
}

func isWideRune(r rune) bool {
	return r >= 0x1100 && (r <= 0x115f ||
		r == 0x2329 || r == 0x232a ||
		(r >= 0x2e80 && r <= 0xa4cf && r != 0x303f) ||
		(r >= 0xac00 && r <= 0xd7a3) ||
		(r >= 0xf900 && r <= 0xfaff) ||
		(r >= 0xfe10 && r <= 0xfe19) ||
		(r >= 0xfe30 && r <= 0xfe6f) ||
		(r >= 0xff00 && r <= 0xff60) ||
		(r >= 0xffe0 && r <= 0xffe6) ||
		(r >= 0x1f300 && r <= 0x1faff) ||
		(r >= 0x20000 && r <= 0x3fffd))
}
