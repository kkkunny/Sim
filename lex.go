//go:build lex

package main

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

func main() {
	src := readSource(sourcePath())
	reporter := report.NewReporter()
	lexer := lex.New(src, reporter)
	for {
		tok := lexer.Scan()
		if tok.Kind == token.Eof {
			break
		}
		fmt.Printf("%s: %s\n", tok.Pos, tok)
		if tok.Kind == token.Illegal {
			break
		}
	}
	printDiagnosticsOrExit(reporter)
}
