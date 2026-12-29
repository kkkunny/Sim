package dump

import (
	"fmt"
	"io"
	"strings"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/token"
)

func AST(w io.Writer, file *ast.File) {
	var b strings.Builder
	for i, decl := range file.Decls {
		if i > 0 {
			b.WriteByte('\n')
		}
		printASTAttrs(&b, declAttrList(decl))
		switch d := decl.(type) {
		case *ast.FnDecl:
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
				b.WriteString(astTypeString(param.Type))
			}
			b.WriteString(")")
			if d.Result != nil {
				b.WriteString(" -> ")
				b.WriteString(astTypeString(d.Result))
			}
			if d.Body != nil {
				b.WriteByte(' ')
				printASTBlock(&b, d.Body, 0)
			}
		case *ast.ConstDecl:
			fmt.Fprintf(&b, "const %s: %s", d.Name.Text, astTypeString(d.Type))
			if d.Value != nil {
				b.WriteString(" = ")
				printASTExpr(&b, d.Value)
			}
		case *ast.LetDecl:
			if d.Pub {
				b.WriteString("pub ")
			}
			b.WriteString("let ")
			if d.Mut {
				b.WriteString("mut ")
			}
			b.WriteString(d.Name.Text)
			if d.Type != nil {
				b.WriteString(": ")
				b.WriteString(astTypeString(d.Type))
			}
			if d.Value != nil {
				b.WriteString(" = ")
				printASTExpr(&b, d.Value)
			}
		case *ast.UseDecl:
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
		case *ast.ImplDecl:
			b.WriteString("impl ")
			if d.Trait != nil {
				for i, seg := range d.Trait.Segments {
					if i > 0 {
						b.WriteString("::")
					}
					b.WriteString(seg.Text)
				}
				b.WriteString(" for ")
			}
			b.WriteString(astTypeString(d.Target))
			b.WriteString(" { ... }")
		case *ast.TraitDecl:
			fmt.Fprintf(&b, "trait %s", d.Name.Text)
			if len(d.Supertraits) > 0 {
				b.WriteString(": ")
				for i, bound := range d.Supertraits {
					if i > 0 {
						b.WriteString(" & ")
					}
					for j, seg := range bound.Segments {
						if j > 0 {
							b.WriteString("::")
						}
						b.WriteString(seg.Text)
					}
				}
			}
			b.WriteString(" {")
			for i, item := range d.Items {
				if i > 0 {
					b.WriteString("; ")
				} else {
					b.WriteByte(' ')
				}
				switch it := item.(type) {
				case *ast.TraitMethod:
					b.WriteString("fn ")
					b.WriteString(it.Decl.Name.Text)
					b.WriteByte('(')
					for j, param := range it.Decl.Params {
						if j > 0 {
							b.WriteString(", ")
						}
						b.WriteString(param.Name.Text)
						b.WriteString(": ")
						b.WriteString(astTypeString(param.Type))
					}
					b.WriteByte(')')
					if it.Decl.Result != nil {
						b.WriteString(" -> ")
						b.WriteString(astTypeString(it.Decl.Result))
					}
				case *ast.TraitAssocType:
					b.WriteString("type ")
					b.WriteString(it.Name.Text)
				case *ast.TraitConst:
					b.WriteString("const ")
					b.WriteString(it.Name.Text)
					b.WriteString(": ")
					b.WriteString(astTypeString(it.Type))
				}
			}
			if len(d.Items) > 0 {
				b.WriteByte(' ')
			}
			b.WriteByte('}')
		case *ast.TypeDecl:
			if d.Struct != nil {
				fmt.Fprintf(&b, "type %s struct {", d.Name.Text)
				for i, field := range d.Struct.Fields {
					if i > 0 {
						b.WriteByte(',')
					}
					b.WriteByte(' ')
					if field.Pub {
						b.WriteString("pub ")
					}
					if field.Mut {
						b.WriteString("mut ")
					}
					fmt.Fprintf(&b, "%s: %s", field.Name.Text, astTypeString(field.Type))
				}
				b.WriteString(" }")
			} else if d.Enum != nil {
				fmt.Fprintf(&b, "type %s enum {", d.Name.Text)
				for i, variant := range d.Enum.Variants {
					if i > 0 {
						b.WriteByte(',')
					}
					b.WriteByte(' ')
					b.WriteString(variant.Name.Text)
					if variant.Type != nil {
						b.WriteString(": ")
						b.WriteString(astTypeString(variant.Type))
					}
					if variant.Assign.Kind == token.Assign {
						fmt.Fprintf(&b, " = %s", variant.Discriminant.Text)
					}
				}
				b.WriteString(" }")
			} else if d.Underlying == nil {
				fmt.Fprintf(&b, "type %s", d.Name.Text)
			} else if d.Assign.Kind == 0 {
				fmt.Fprintf(&b, "type %s %s", d.Name.Text, astTypeString(d.Underlying))
			} else {
				fmt.Fprintf(&b, "type %s = %s", d.Name.Text, astTypeString(d.Underlying))
			}
		}
	}
	io.WriteString(w, b.String())
}

func printASTBlock(b *strings.Builder, block *ast.Block, depth int) {
	b.WriteString("{\n")
	indent := strings.Repeat("    ", depth+1)
	for _, stmt := range block.Stmts {
		b.WriteString(indent)
		switch s := stmt.(type) {
		case *ast.BlockStmt:
			printASTBlock(b, s.Block, depth+1)
		case *ast.LetStmt:
			b.WriteString("let ")
			if s.Mut {
				b.WriteString("mut ")
			}
			b.WriteString(s.Name.Text)
			if s.Type != nil {
				b.WriteString(": ")
				b.WriteString(astTypeString(s.Type))
			}
			if s.Value != nil {
				b.WriteString(" = ")
				printASTExpr(b, s.Value)
			}
		case *ast.ContinueStmt:
			b.WriteString("continue")
		case *ast.BreakStmt:
			b.WriteString("break")
			if s.Value != nil {
				b.WriteByte(' ')
				printASTExpr(b, s.Value)
			}
		case *ast.ReturnStmt:
			b.WriteString("return")
			if s.Value != nil {
				b.WriteByte(' ')
				printASTExpr(b, s.Value)
			}
		case *ast.ExprStmt:
			printASTExpr(b, s.Value)
		}
		b.WriteByte('\n')
	}
	b.WriteString(strings.Repeat("    ", depth))
	b.WriteByte('}')
}

func printASTExpr(b *strings.Builder, expr ast.Expr) {
	switch e := expr.(type) {
	case *ast.IdentExpr:
		b.WriteString(e.Name.Text)
	case *ast.PathExpr:
		for i, seg := range e.Path {
			if i > 0 {
				b.WriteString("::")
			}
			b.WriteString(seg.Text)
		}
	case *ast.CallExpr:
		printASTExpr(b, e.Callee)
		b.WriteByte('(')
		for i, arg := range e.Args {
			if i > 0 {
				b.WriteString(", ")
			}
			printASTExpr(b, arg)
		}
		b.WriteByte(')')
	case *ast.IntegerLit:
		b.WriteString(e.Value.Text)
	case *ast.FloatLit:
		b.WriteString(e.Value.Text)
	case *ast.CharLit:
		b.WriteString(e.Value.Text)
	case *ast.StringLit:
		b.WriteString(e.Value.Text)
	case *ast.BoolLit:
		b.WriteString(e.Value.Text)
	case *ast.AssignExpr:
		printASTExpr(b, e.Target)
		b.WriteString(" = ")
		printASTExpr(b, e.Value)
	case *ast.BinaryExpr:
		b.WriteByte('(')
		printASTExpr(b, e.Left)
		b.WriteByte(' ')
		b.WriteString(e.Op.Text)
		b.WriteByte(' ')
		printASTExpr(b, e.Right)
		b.WriteByte(')')
	case *ast.UnaryExpr:
		b.WriteString(e.Op.Text)
		printASTExpr(b, e.Operand)
	case *ast.ConstExpr:
		b.WriteString("const ")
		printASTExpr(b, e.Value)
	case *ast.BorrowExpr:
		b.WriteByte('&')
		if e.Mutable {
			b.WriteString("mut ")
		}
		printASTExpr(b, e.Value)
	case *ast.DerefExpr:
		b.WriteByte('*')
		printASTExpr(b, e.Value)
	case *ast.BlockExpr:
		printASTBlock(b, e.Block, 0)
	case *ast.IfExpr:
		b.WriteString("if ")
		printASTExpr(b, e.Cond)
		b.WriteByte(' ')
		printASTBlock(b, e.Then, 1)
		if e.Else != nil {
			b.WriteString(" else ")
			printASTExpr(b, e.Else)
		}
	case *ast.ForExpr:
		b.WriteString("for ")
		if e.Iter != nil {
			if e.Mut {
				b.WriteString("mut ")
			}
			b.WriteString(e.Var.Text)
			b.WriteString(" in ")
			printASTExpr(b, e.Iter)
			b.WriteByte(' ')
		} else if e.Cond != nil {
			printASTExpr(b, e.Cond)
			b.WriteByte(' ')
		}
		printASTBlock(b, e.Body, 1)
	case *ast.MatchExpr:
		b.WriteString("match ")
		printASTExpr(b, e.Scrutinee)
		b.WriteString(" {")
		for i, arm := range e.Arms {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteByte(' ')
			printASTPattern(b, arm.Pattern)
			b.WriteString(" => ")
			printASTExpr(b, arm.Value)
		}
		b.WriteString(" }")
	case *ast.FnExpr:
		b.WriteString("fn(")
		for i, param := range e.Params {
			if i > 0 {
				b.WriteString(", ")
			}
			if param.Mut {
				b.WriteString("mut ")
			}
			b.WriteString(param.Name.Text)
			b.WriteString(": ")
			b.WriteString(astTypeString(param.Type))
		}
		b.WriteByte(')')
		if e.Result != nil {
			b.WriteString(" -> ")
			b.WriteString(astTypeString(e.Result))
		}
		b.WriteByte(' ')
		printASTBlock(b, e.Body, 0)
	case *ast.CastExpr:
		b.WriteByte('(')
		printASTExpr(b, e.Value)
		b.WriteString(" as ")
		b.WriteString(astTypeString(e.Type))
		b.WriteByte(')')
	case *ast.IndexExpr:
		printASTExpr(b, e.Base)
		b.WriteByte('[')
		printASTExpr(b, e.Index)
		b.WriteByte(']')
	case *ast.ArrayLit:
		b.WriteByte('[')
		for i, elem := range e.Elems {
			if i > 0 {
				b.WriteString(", ")
			}
			printASTExpr(b, elem)
		}
		b.WriteByte(']')
	case *ast.TupleLit:
		b.WriteByte('(')
		for i, elem := range e.Elems {
			if i > 0 {
				b.WriteString(", ")
			}
			printASTExpr(b, elem)
		}
		b.WriteByte(')')
	case *ast.StructLit:
		for i, seg := range e.Path {
			if i > 0 {
				b.WriteString("::")
			}
			b.WriteString(seg.Text)
		}
		b.WriteString(" {")
		for i, field := range e.Fields {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteByte(' ')
			b.WriteString(field.Name.Text)
			b.WriteString(": ")
			printASTExpr(b, field.Value)
		}
		b.WriteString(" }")
	case *ast.FieldExpr:
		printASTExpr(b, e.Base)
		b.WriteByte('.')
		b.WriteString(e.Field.Text)
	case *ast.GroupExpr:
		b.WriteByte('(')
		printASTExpr(b, e.Value)
		b.WriteByte(')')
	case *ast.TryExpr:
		printASTExpr(b, e.Value)
		b.WriteByte('?')
	}
}

func printASTPattern(b *strings.Builder, p ast.Pattern) {
	switch pat := p.(type) {
	case *ast.WildcardPattern:
		b.WriteString("_")
	case *ast.IdentPattern:
		b.WriteString(pat.Name.Text)
	case *ast.LiteralPattern:
		if pat.Sign.Kind != 0 {
			b.WriteString(pat.Sign.Text)
		}
		b.WriteString(pat.Value.Text)
	case *ast.TuplePattern:
		b.WriteByte('(')
		for i, elem := range pat.Elems {
			if i > 0 {
				b.WriteString(", ")
			}
			printASTPattern(b, elem)
		}
		b.WriteByte(')')
	case *ast.VariantPattern:
		for i, seg := range pat.Path {
			if i > 0 {
				b.WriteString("::")
			}
			b.WriteString(seg.Text)
		}
		if pat.HasArgs {
			b.WriteByte('(')
			for i, arg := range pat.Args {
				if i > 0 {
					b.WriteString(", ")
				}
				printASTPattern(b, arg)
			}
			b.WriteByte(')')
		}
	}
}

func astTypeString(t ast.TypeExpr) string {
	switch typ := t.(type) {
	case *ast.TypeName:
		return typ.Name.Text + astTypeArgsString(typ.Args)
	case *ast.TypePath:
		result := ""
		for i, seg := range typ.Segments {
			if i > 0 {
				result += "::"
			}
			result += seg.Text
		}
		return result + astTypeArgsString(typ.Args)
	case *ast.RefType:
		if typ.Mutable {
			return "&mut " + astTypeString(typ.Elem)
		}
		return "&" + astTypeString(typ.Elem)
	case *ast.ArrayType:
		b := new(strings.Builder)
		b.WriteByte('[')
		printASTExpr(b, typ.Length)
		b.WriteByte(']')
		b.WriteString(astTypeString(typ.Elem))
		return b.String()
	case *ast.TupleType:
		result := "("
		for i, elem := range typ.Elems {
			if i > 0 {
				result += ", "
			}
			result += astTypeString(elem)
		}
		return result + ")"
	case *ast.FunctionType:
		result := "("
		for i, param := range typ.Params {
			if i > 0 {
				result += ", "
			}
			result += astTypeString(param)
		}
		result += ") -> "
		if typ.Result != nil {
			result += astTypeString(typ.Result)
		}
		return result
	case *ast.ConstArgExpr:
		var b strings.Builder
		printASTExpr(&b, typ.Value)
		return b.String()
	default:
		return "<type>"
	}
}

func declAttrList(decl ast.Decl) []*ast.Attr {
	switch d := decl.(type) {
	case *ast.FnDecl:
		return d.Attrs
	case *ast.ConstDecl:
		return d.Attrs
	case *ast.LetDecl:
		return d.Attrs
	case *ast.TypeDecl:
		return d.Attrs
	case *ast.TraitDecl:
		return d.Attrs
	case *ast.ImplDecl:
		return d.Attrs
	case *ast.UseDecl:
		return d.Attrs
	default:
		return nil
	}
}

func printASTAttrs(b *strings.Builder, attrs []*ast.Attr) {
	for _, attr := range attrs {
		b.WriteByte('@')
		b.WriteString(attr.Name.Text)
		if attr.HasArg {
			b.WriteByte('(')
			b.WriteString(attr.Arg.Text)
			b.WriteByte(')')
		}
		b.WriteByte(' ')
	}
}

func astTypeArgsString(args []ast.TypeExpr) string {
	if len(args) == 0 {
		return ""
	}
	parts := make([]string, len(args))
	for i, arg := range args {
		parts[i] = astTypeString(arg)
	}
	return "<" + strings.Join(parts, ", ") + ">"
}
