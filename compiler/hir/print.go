package hir

import (
	"fmt"
	"io"
	"strings"
)

func Print(w io.Writer, pkg *Package) {
	var b strings.Builder
	for _, td := range pkg.Types {
		kind := "type"
		if td.Aliased {
			fmt.Fprintf(&b, "type %s = %s\n", td.Name, td.Type)
		} else {
			fmt.Fprintf(&b, "%s %s %s\n", kind, td.Name, td.Type)
		}
	}
	for _, c := range pkg.Consts {
		fmt.Fprintf(&b, "const %s: %s = %+v\n", c.Name, c.Type, c.Value)
	}
	for i, fn := range pkg.Functions {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "fn %s(", fn.Name)
		for i, param := range fn.Params {
			if i > 0 {
				b.WriteString(", ")
			}
			if param.Local.Mutable {
				b.WriteString("mut ")
			}
			fmt.Fprintf(&b, "%s: %s", param.Local.Name, param.Local.Type)
		}
		b.WriteString(") ")
		printBlock(&b, fn.Body, 0)
	}
	io.WriteString(w, b.String())
}

func printBlock(b *strings.Builder, block *Block, depth int) {
	b.WriteString("{\n")
	indent := strings.Repeat("    ", depth+1)
	for _, stmt := range block.Stmts {
		b.WriteString(indent)
		switch s := stmt.(type) {
		case *BlockStmt:
			printBlock(b, s.Block, depth+1)
		case *LetStmt:
			b.WriteString("let ")
			if s.Local.Mutable {
				b.WriteString("mut ")
			}
			fmt.Fprintf(b, "%s: %s = ", s.Local.Name, s.Local.Type)
			printExpr(b, s.Init)
		case *ContinueStmt:
			b.WriteString("continue")
		case *BreakStmt:
			b.WriteString("break")
			if s.Value != nil {
				b.WriteByte(' ')
				printExpr(b, s.Value)
			}
		case *ReturnStmt:
			b.WriteString("return")
			if s.Value != nil {
				b.WriteByte(' ')
				printExpr(b, s.Value)
			}
		case *ExprStmt:
			printExpr(b, s.Value)
		}
		b.WriteByte('\n')
	}
	b.WriteString(strings.Repeat("    ", depth))
	b.WriteByte('}')
}

func printExpr(b *strings.Builder, expr Expr) {
	switch e := expr.(type) {
	case *IntLit:
		if e.Type.Signed {
			fmt.Fprintf(b, "%d", int64(e.Value))
		} else {
			fmt.Fprintf(b, "%d", e.Value)
		}
	case *FloatLit:
		fmt.Fprintf(b, "%g", e.Value)
	case *StrLit:
		fmt.Fprintf(b, "%q", e.Value)
	case *BoolLit:
		if e.Value {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case *ConstRef:
		b.WriteString(e.Const.Name)
	case *LocalRef:
		b.WriteString(e.Local.Name)
	case *CallExpr:
		b.WriteString(e.Callee.Name)
		b.WriteByte('(')
		for i, arg := range e.Args {
			if i > 0 {
				b.WriteString(", ")
			}
			printExpr(b, arg)
		}
		b.WriteByte(')')
	case *AssignExpr:
		if e.Target != nil {
			b.WriteString(e.Target.Name)
		} else {
			b.WriteString("<invalid>")
		}
		b.WriteString(" = ")
		printExpr(b, e.Value)
	case *BinaryExpr:
		b.WriteByte('(')
		printExpr(b, e.Left)
		b.WriteByte(' ')
		b.WriteString(e.Op.String())
		b.WriteByte(' ')
		printExpr(b, e.Right)
		b.WriteByte(')')
	case *LogicalExpr:
		b.WriteByte('(')
		printExpr(b, e.Left)
		b.WriteByte(' ')
		b.WriteString(e.Op.String())
		b.WriteByte(' ')
		printExpr(b, e.Right)
		b.WriteByte(')')
	case *IndexExpr:
		printExpr(b, e.Base)
		b.WriteByte('[')
		if e.IsTuple {
			fmt.Fprintf(b, "%d", e.TupleIndex)
		} else {
			printExpr(b, e.Index)
		}
		b.WriteByte(']')
	case *ArrayLit:
		b.WriteByte('[')
		for i, elem := range e.Elems {
			if i > 0 {
				b.WriteString(", ")
			}
			printExpr(b, elem)
		}
		b.WriteByte(']')
	case *TupleLit:
		b.WriteByte('(')
		for i, elem := range e.Elems {
			if i > 0 {
				b.WriteString(", ")
			}
			printExpr(b, elem)
		}
		b.WriteByte(')')
	case *CastExpr:
		b.WriteByte('(')
		printExpr(b, e.Value)
		b.WriteString(" as ")
		b.WriteString(e.Type.String())
		b.WriteByte(')')
	case *BlockExpr:
		printBlock(b, e.Block, 1)
	case *IfExpr:
		b.WriteString("if ")
		printExpr(b, e.Cond)
		b.WriteByte(' ')
		printBlock(b, e.Then, 1)
		if e.Else != nil {
			b.WriteString(" else ")
			printExpr(b, e.Else)
		}
	case *ForExpr:
		b.WriteString("for ")
		if e.Cond != nil {
			printExpr(b, e.Cond)
			b.WriteByte(' ')
		}
		printBlock(b, e.Body, 1)
	case *UnaryExpr:
		b.WriteByte('(')
		b.WriteString(e.Op.String())
		printExpr(b, e.Operand)
		b.WriteByte(')')
	}
}
