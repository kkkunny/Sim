package hir

import (
	"fmt"
	"io"
	"strings"
)

func Print(w io.Writer, pkg *Package) {
	var b strings.Builder
	for i, fn := range pkg.Functions {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "fn %s() ", fn.Name)
		printBlock(&b, fn.Body, 0)
	}
	io.WriteString(w, b.String())
}

func printBlock(b *strings.Builder, block *Block, depth int) {
	b.WriteString("{\n")
	for _, stmt := range block.Stmts {
		b.WriteString(strings.Repeat("    ", depth+1))
		switch s := stmt.(type) {
		case *BlockStmt:
			printBlock(b, s.Block, depth+1)
		}
		b.WriteByte('\n')
	}
	b.WriteString(strings.Repeat("    ", depth))
	b.WriteByte('}')
}
