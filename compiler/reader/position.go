package reader

import "fmt"

// Position 是源文件中的半开字节区间 [Begin, End)。
type Position struct {
	Source     *Source
	Begin, End int
}

func (p Position) String() string {
	line, col := p.LineCol()
	path := "<unknown>"
	if p.Source != nil {
		path = p.Source.Path()
	}
	return fmt.Sprintf("%s:%d:%d", path, line, col)
}

func (p Position) LineCol() (line, col int) {
	if p.Source == nil {
		return 1, 1
	}
	return p.Source.LineCol(p.Begin)
}

func Mix(begin, end Position) Position {
	return Position{Source: begin.Source, Begin: begin.Begin, End: end.End}
}
