package reader

import (
	"os"
	"sort"
	"unicode/utf8"
)

// Source 是一份已经读入内存的源文件。Position 使用字节偏移定位，行号从 1 开始。
type Source struct {
	path       string
	data       []byte
	lineStarts []int
}

// New 创建内存源文件，不验证 UTF-8；词法阶段负责报告编码错误。
func New(path string, data []byte) *Source {
	lineStarts := []int{0}
	for i, b := range data {
		if b == '\n' {
			lineStarts = append(lineStarts, i+1)
		}
	}
	return &Source{path: path, data: data, lineStarts: lineStarts}
}

func Load(path string) (*Source, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return New(path, data), nil
}

func (s *Source) Path() string  { return s.path }
func (s *Source) Bytes() []byte { return s.data }
func (s *Source) Len() int      { return len(s.data) }

func (s *Source) LineCount() int { return len(s.lineStarts) }

func (s *Source) Position(begin, end int) Position {
	if begin < 0 {
		begin = 0
	}
	if end < begin {
		end = begin
	}
	if begin > len(s.data) {
		begin = len(s.data)
	}
	if end > len(s.data) {
		end = len(s.data)
	}
	return Position{Source: s, Begin: begin, End: end}
}

// LineCol 返回字节偏移对应的 1 起始行列；列按 UTF-8 字符（码点）计。
func (s *Source) LineCol(offset int) (line, col int) {
	if offset < 0 {
		offset = 0
	}
	if offset > len(s.data) {
		offset = len(s.data)
	}
	line = sort.Search(len(s.lineStarts), func(i int) bool {
		return s.lineStarts[i] > offset
	})
	if line == 0 {
		line = 1
	}
	start := s.lineStarts[line-1]
	col = 1
	for i := start; i < offset; {
		_, size := utf8.DecodeRune(s.data[i:offset])
		if size <= 0 {
			size = 1
		}
		i += size
		col++
	}
	return line, col
}

// Line 返回 1 起始行号的文本（不含换行）及该行起始字节偏移。
func (s *Source) Line(line int) (text string, start int) {
	if line < 1 {
		line = 1
	}
	if line > len(s.lineStarts) {
		line = len(s.lineStarts)
	}
	start = s.lineStarts[line-1]
	end := len(s.data)
	if line < len(s.lineStarts) {
		end = s.lineStarts[line] - 1
	}
	if end > start && s.data[end-1] == '\r' {
		end--
	}
	return string(s.data[start:end]), start
}

// FirstInvalidUTF8 返回首个非法 UTF-8 字节的偏移，合法时返回 -1。
func (s *Source) FirstInvalidUTF8() int {
	for i := 0; i < len(s.data); {
		r, size := utf8.DecodeRune(s.data[i:])
		if r == utf8.RuneError && size == 1 {
			return i
		}
		i += size
	}
	return -1
}
