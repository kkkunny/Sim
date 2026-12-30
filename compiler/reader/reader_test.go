package reader_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kkkunny/Sim/compiler/reader"
)

func TestSourcePositionsLinesAndUTF8(t *testing.T) {
	src := reader.New("test.sim", []byte("a\nb\r\n中x\n"))
	if src.Path() != "test.sim" {
		t.Fatalf("Path = %q", src.Path())
	}
	if src.Len() != 10 {
		t.Fatalf("Len = %d, want 10", src.Len())
	}
	if src.LineCount() != 4 {
		t.Fatalf("LineCount = %d, want 4", src.LineCount())
	}
	lines := []struct {
		line  int
		text  string
		start int
	}{
		{1, "a", 0},
		{2, "b", 2},
		{3, "中x", 5},
		{4, "", 10},
	}
	for _, want := range lines {
		text, start := src.Line(want.line)
		if text != want.text || start != want.start {
			t.Errorf("Line(%d) = (%q, %d), want (%q, %d)", want.line, text, start, want.text, want.start)
		}
	}
	if text, start := src.Line(0); text != "a" || start != 0 {
		t.Errorf("Line(0) = (%q, %d), want (\"a\", 0)", text, start)
	}
	if text, start := src.Line(99); text != "" || start != 10 {
		t.Errorf("Line(99) = (%q, %d), want (\"\", 10)", text, start)
	}

	cols := []struct {
		offset int
		line   int
		col    int
	}{
		{0, 1, 1},
		{1, 1, 2},
		{2, 2, 1},
		{4, 2, 3}, // '\n' on CRLF line
		{5, 3, 1},
		{6, 3, 2}, // inside UTF-8 codepoint
		{8, 3, 2}, // before 'x', after one wide codepoint
		{9, 3, 3}, // '\n' after 'x'
		{10, 4, 1},
		{-5, 1, 1},
		{99, 4, 1},
	}
	for _, want := range cols {
		line, col := src.LineCol(want.offset)
		if line != want.line || col != want.col {
			t.Errorf("LineCol(%d) = %d:%d, want %d:%d", want.offset, line, col, want.line, want.col)
		}
	}
}

func TestSourcePositionClampsRange(t *testing.T) {
	src := reader.New("test.sim", []byte("abc\n"))
	pos := src.Position(-3, 99)
	if pos.Source != src || pos.Begin != 0 || pos.End != src.Len() {
		t.Fatalf("Position clamp = %+v", pos)
	}
	reversed := src.Position(3, 1)
	if reversed.Begin != 3 || reversed.End != 3 {
		t.Fatalf("reversed Position = %+v", reversed)
	}
}

func TestPositionStringAndMix(t *testing.T) {
	src := reader.New("test.sim", []byte("ab\ncd\n"))
	pos := src.Position(4, 5)
	if got := pos.String(); got != "test.sim:2:2" {
		t.Fatalf("Position.String = %q, want test.sim:2:2", got)
	}
	if got := (reader.Position{}).String(); got != "<unknown>:1:1" {
		t.Fatalf("zero Position.String = %q", got)
	}
	mixed := reader.Mix(src.Position(1, 2), src.Position(4, 5))
	if mixed.Source != src || mixed.Begin != 1 || mixed.End != 5 {
		t.Fatalf("Mix = %+v", mixed)
	}
}

func TestFirstInvalidUTF8(t *testing.T) {
	if got := reader.New("ok.sim", []byte("中文 ok")).FirstInvalidUTF8(); got != -1 {
		t.Fatalf("valid UTF-8 reported invalid at %d", got)
	}
	if got := reader.New("bad.sim", []byte("a\xffb")).FirstInvalidUTF8(); got != 1 {
		t.Fatalf("FirstInvalidUTF8 = %d, want 1", got)
	}
	if got := reader.New("trunc.sim", []byte("a\xe4\xb8")).FirstInvalidUTF8(); got != 1 {
		t.Fatalf("truncated UTF-8 reported at %d, want 1", got)
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.sim")
	if err := os.WriteFile(path, []byte("fn main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	src, err := reader.Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if string(src.Bytes()) != "fn main() {}\n" {
		t.Fatalf("loaded bytes = %q", src.Bytes())
	}
	if _, err := reader.Load(filepath.Join(dir, "missing.sim")); err == nil {
		t.Fatal("Load missing file should fail")
	}
}
