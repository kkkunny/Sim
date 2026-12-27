package ast

import (
	"fmt"
	"io"
	"strings"

	"github.com/kkkunny/Sim/compiler/token"
)

func Print(w io.Writer, file *File) {
	var b strings.Builder
	for i, decl := range file.Decls {
		if i > 0 {
			b.WriteByte('\n')
		}
		switch d := decl.(type) {
		case *FnDecl:
			fmt.Fprintf(&b, "fn %s(", d.Name.Text)
			for i, param := range d.Params {
				if i > 0 {
					b.WriteString(", ")
				}
				if param.Mut {
					b.WriteString("mut ")
				}
				b.WriteString(param.Name.Text)
				b.WriteString(": ")
				b.WriteString(typeString(param.Type))
			}
			b.WriteString(")")
			if d.Result != nil {
				b.WriteString(" -> ")
				b.WriteString(typeString(d.Result))
			}
			b.WriteByte(' ')
			printBlock(&b, d.Body, 0)
		case *ConstDecl:
			fmt.Fprintf(&b, "const %s: %s", d.Name.Text, typeString(d.Type))
			if d.Value != nil {
				b.WriteString(" = ")
				printExpr(&b, d.Value)
			}
		case *UseDecl:
			if d.Pub {
				b.WriteString("pub ")
			}
			b.WriteString("use ")
			for i, seg := range d.Path {
				if i > 0 {
					b.WriteString("::")
				}
				b.WriteString(seg.Text)
			}
			if d.As.Kind == token.As {
				b.WriteString(" as ")
				if d.Glob {
					b.WriteByte('.')
				} else {
					b.WriteString(d.Alias.Text)
				}
			}
		case *TypeDecl:
			if d.Assign.Kind == 0 {
				fmt.Fprintf(&b, "type %s %s", d.Name.Text, typeString(d.Underlying))
			} else {
				fmt.Fprintf(&b, "type %s = %s", d.Name.Text, typeString(d.Underlying))
			}
		}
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
			if s.Mut {
				b.WriteString("mut ")
			}
			b.WriteString(s.Name.Text)
			if s.Type != nil {
				b.WriteString(": ")
				b.WriteString(typeString(s.Type))
			}
			if s.Value != nil {
				b.WriteString(" = ")
				printExpr(b, s.Value)
			}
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
	case *IdentExpr:
		b.WriteString(e.Name.Text)
	case *PathExpr:
		for i, seg := range e.Path {
			if i > 0 {
				b.WriteString("::")
			}
			b.WriteString(seg.Text)
		}
	case *CallExpr:
		calleePath := e.Path
		if len(calleePath) == 0 {
			calleePath = []token.Token{e.Callee}
		}
		for i, seg := range calleePath {
			if i > 0 {
				b.WriteString("::")
			}
			b.WriteString(seg.Text)
		}
		b.WriteByte('(')
		for i, arg := range e.Args {
			if i > 0 {
				b.WriteString(", ")
			}
			printExpr(b, arg)
		}
		b.WriteByte(')')
	case *IntegerLit:
		b.WriteString(e.Value.Text)
	case *FloatLit:
		b.WriteString(e.Value.Text)
	case *CharLit:
		b.WriteString(e.Value.Text)
	case *StringLit:
		b.WriteString(e.Value.Text)
	case *BoolLit:
		b.WriteString(e.Value.Text)
	case *AssignExpr:
		printExpr(b, e.Target)
		b.WriteString(" = ")
		printExpr(b, e.Value)
	case *BinaryExpr:
		b.WriteByte('(')
		printExpr(b, e.Left)
		b.WriteByte(' ')
		b.WriteString(e.Op.Text)
		b.WriteByte(' ')
		printExpr(b, e.Right)
		b.WriteByte(')')
	case *UnaryExpr:
		b.WriteString(e.Op.Text)
		printExpr(b, e.Operand)
	case *BlockExpr:
		printBlock(b, e.Block, 0)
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
	case *CastExpr:
		b.WriteByte('(')
		printExpr(b, e.Value)
		b.WriteString(" as ")
		b.WriteString(typeString(e.Type))
		b.WriteByte(')')
	case *IndexExpr:
		printExpr(b, e.Base)
		b.WriteByte('[')
		printExpr(b, e.Index)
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
	case *GroupExpr:
		b.WriteByte('(')
		printExpr(b, e.Value)
		b.WriteByte(')')
	}
}

func typeString(t TypeExpr) string {
	switch typ := t.(type) {
	case *TypeName:
		return typ.Name.Text
	case *TypePath:
		result := ""
		for i, seg := range typ.Segments {
			if i > 0 {
				result += "::"
			}
			result += seg.Text
		}
		return result
	case *ArrayType:
		b := new(strings.Builder)
		b.WriteByte('[')
		printExpr(b, typ.Length)
		b.WriteByte(']')
		b.WriteString(typeString(typ.Elem))
		return b.String()
	case *TupleType:
		result := "("
		for i, elem := range typ.Elems {
			if i > 0 {
				result += ", "
			}
			result += typeString(elem)
		}
		return result + ")"
	default:
		return "<type>"
	}
}
