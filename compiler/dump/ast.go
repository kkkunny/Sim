package dump

import (
	"fmt"
	"io"
	"strings"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/token"
)

// AST renders the parsed AST to w and returns any writer error.
func AST(w io.Writer, file *ast.File) error {
	if file == nil {
		return nil
	}
	var b strings.Builder
	for i, decl := range file.Decls {
		if i > 0 {
			b.WriteByte('\n')
		}
		printASTDecl(&b, decl)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func printASTDecl(b *strings.Builder, decl ast.Decl) {
	if decl == nil {
		panic("dump.AST: nil declaration")
	}
	switch d := decl.(type) {
	case *ast.FnDecl:
		printASTAttrs(b, d.Attrs)
		printASTPub(b, d.Pub)
		printASTFnDecl(b, d)
	case *ast.ConstDecl:
		printASTAttrs(b, d.Attrs)
		printASTPub(b, d.Pub)
		fmt.Fprintf(b, "const %s: %s", d.Name.Text, astTypeString(d.Type))
		if d.Value != nil {
			b.WriteString(" = ")
			printASTExpr(b, d.Value)
		}
	case *ast.LetDecl:
		printASTAttrs(b, d.Attrs)
		printASTPub(b, d.Pub)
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
			printASTExpr(b, d.Value)
		}
	case *ast.UseDecl:
		printASTAttrs(b, d.Attrs)
		printASTPub(b, d.Pub)
		b.WriteString("use ")
		printASTPath(b, d.Path)
		if d.As.Kind == token.As {
			b.WriteString(" as ")
			if d.Glob {
				b.WriteByte('.')
			} else {
				b.WriteString(d.Alias.Text)
			}
		}
	case *ast.ImplDecl:
		printASTAttrs(b, d.Attrs)
		printASTPub(b, d.Pub)
		b.WriteString("impl")
		printASTTypeParams(b, d.TypeParams)
		b.WriteByte(' ')
		if d.Trait != nil {
			printASTTraitRef(b, d.Trait)
			b.WriteString(" for ")
		}
		b.WriteString(astTypeString(d.Target))
		printASTWhere(b, d.Where)
		b.WriteString(" {")
		for i, item := range d.Items {
			if i > 0 {
				b.WriteString("; ")
			} else {
				b.WriteByte(' ')
			}
			printASTImplItem(b, item)
		}
		if len(d.Items) > 0 {
			b.WriteByte(' ')
		}
		b.WriteByte('}')
	case *ast.TraitDecl:
		printASTAttrs(b, d.Attrs)
		printASTPub(b, d.Pub)
		fmt.Fprintf(b, "trait %s", d.Name.Text)
		printASTTypeParams(b, d.TypeParams)
		if len(d.Supertraits) > 0 {
			b.WriteString(": ")
			for i, bound := range d.Supertraits {
				if i > 0 {
					b.WriteString(" & ")
				}
				printASTTraitRef(b, bound)
			}
		}
		printASTWhere(b, d.Where)
		b.WriteString(" {")
		for i, item := range d.Items {
			if i > 0 {
				b.WriteString("; ")
			} else {
				b.WriteByte(' ')
			}
			printASTTraitItem(b, item)
		}
		if len(d.Items) > 0 {
			b.WriteByte(' ')
		}
		b.WriteByte('}')
	case *ast.TypeDecl:
		printASTAttrs(b, d.Attrs)
		printASTPub(b, d.Pub)
		fmt.Fprintf(b, "type %s", d.Name.Text)
		printASTTypeParams(b, d.TypeParams)
		if d.Struct != nil {
			b.WriteString(" struct {")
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
				fmt.Fprintf(b, "%s: %s", field.Name.Text, astTypeString(field.Type))
			}
			b.WriteString(" }")
		} else if d.Enum != nil {
			b.WriteString(" enum {")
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
					fmt.Fprintf(b, " = %s", variant.Discriminant.Text)
				}
			}
			b.WriteString(" }")
		} else if d.Underlying == nil {
			// 不透明类型没有主体。
		} else if d.Assign.Kind == 0 {
			fmt.Fprintf(b, " %s", astTypeString(d.Underlying))
		} else {
			fmt.Fprintf(b, " = %s", astTypeString(d.Underlying))
		}
	default:
		panic(fmt.Sprintf("dump.AST: unsupported declaration %T", decl))
	}
}

func printASTPub(b *strings.Builder, pub bool) {
	if pub {
		b.WriteString("pub ")
	}
}

func printASTFnDecl(b *strings.Builder, d *ast.FnDecl) {
	if d == nil {
		panic("dump.AST: nil function declaration")
	}
	b.WriteString("fn ")
	b.WriteString(d.Name.Text)
	printASTTypeParams(b, d.TypeParams)
	b.WriteByte('(')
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
	b.WriteByte(')')
	if d.Result != nil {
		b.WriteString(" -> ")
		b.WriteString(astTypeString(d.Result))
	}
	printASTWhere(b, d.Where)
	if d.Body != nil {
		b.WriteByte(' ')
		printASTBlock(b, d.Body, 0)
	}
}

func printASTTypeParams(b *strings.Builder, params []*ast.TypeParam) {
	if len(params) == 0 {
		return
	}
	b.WriteByte('<')
	for i, param := range params {
		if i > 0 {
			b.WriteString(", ")
		}
		if param.IsConst {
			b.WriteString("const ")
			b.WriteString(param.Name.Text)
			b.WriteString(": ")
			b.WriteString(astTypeString(param.Type))
			continue
		}
		b.WriteString(param.Name.Text)
		if len(param.Bounds) > 0 {
			b.WriteString(": ")
			printASTBounds(b, param.Bounds)
		}
	}
	b.WriteByte('>')
}

func printASTBounds(b *strings.Builder, bounds []*ast.TraitRef) {
	for i, bound := range bounds {
		if i > 0 {
			b.WriteString(" & ")
		}
		printASTTraitRef(b, bound)
	}
}

func printASTTraitRef(b *strings.Builder, ref *ast.TraitRef) {
	if ref == nil {
		panic("dump.AST: nil trait reference")
	}
	printASTPath(b, ref.Segments)
	b.WriteString(astTypeArgsString(ref.Args))
}

func printASTWhere(b *strings.Builder, constraints []*ast.Constraint) {
	if len(constraints) == 0 {
		return
	}
	b.WriteString(" where ")
	for i, constraint := range constraints {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(astTypeString(constraint.Type))
		b.WriteString(": ")
		printASTBounds(b, constraint.Bounds)
	}
}

func printASTTraitItem(b *strings.Builder, item ast.TraitItem) {
	switch it := item.(type) {
	case *ast.TraitMethod:
		if it == nil || it.Decl == nil {
			panic("dump.AST: nil trait method")
		}
		printASTFnDecl(b, it.Decl)
	case *ast.TraitAssocType:
		if it == nil {
			panic("dump.AST: nil trait associated type")
		}
		b.WriteString("type ")
		b.WriteString(it.Name.Text)
		if len(it.Bounds) > 0 {
			b.WriteString(": ")
			printASTBounds(b, it.Bounds)
		}
	case *ast.TraitConst:
		if it == nil {
			panic("dump.AST: nil trait constant")
		}
		b.WriteString("const ")
		b.WriteString(it.Name.Text)
		b.WriteString(": ")
		b.WriteString(astTypeString(it.Type))
		if it.Value != nil {
			b.WriteString(" = ")
			printASTExpr(b, it.Value)
		}
	default:
		panic(fmt.Sprintf("dump.AST: unsupported trait item %T", item))
	}
}

func printASTImplItem(b *strings.Builder, item ast.ImplItem) {
	switch it := item.(type) {
	case *ast.ImplFn:
		if it == nil || it.Decl == nil {
			panic("dump.AST: nil impl function")
		}
		printASTFnDecl(b, it.Decl)
	case *ast.ImplAssocType:
		if it == nil {
			panic("dump.AST: nil impl associated type")
		}
		b.WriteString("type ")
		b.WriteString(it.Name.Text)
		b.WriteString(" = ")
		b.WriteString(astTypeString(it.Value))
	case *ast.ImplConst:
		if it == nil {
			panic("dump.AST: nil impl constant")
		}
		b.WriteString("const ")
		b.WriteString(it.Name.Text)
		b.WriteString(": ")
		b.WriteString(astTypeString(it.Type))
		b.WriteString(" = ")
		printASTExpr(b, it.Value)
	default:
		panic(fmt.Sprintf("dump.AST: unsupported impl item %T", item))
	}
}

func printASTBlock(b *strings.Builder, block *ast.Block, depth int) {
	if block == nil {
		panic("dump.AST: nil block")
	}
	b.WriteString("{\n")
	indent := strings.Repeat("    ", depth+1)
	for _, stmt := range block.Stmts {
		b.WriteString(indent)
		printASTStmt(b, stmt, depth+1)
		b.WriteByte('\n')
	}
	b.WriteString(strings.Repeat("    ", depth))
	b.WriteByte('}')
}

func printASTStmt(b *strings.Builder, stmt ast.Stmt, depth int) {
	switch s := stmt.(type) {
	case *ast.BlockStmt:
		if s == nil || s.Block == nil {
			panic("dump.AST: nil block statement")
		}
		printASTBlock(b, s.Block, depth)
	case *ast.LetStmt:
		if s == nil {
			panic("dump.AST: nil let statement")
		}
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
		if s == nil {
			panic("dump.AST: nil break statement")
		}
		b.WriteString("break")
		if s.Value != nil {
			b.WriteByte(' ')
			printASTExpr(b, s.Value)
		}
	case *ast.ReturnStmt:
		if s == nil {
			panic("dump.AST: nil return statement")
		}
		b.WriteString("return")
		if s.Value != nil {
			b.WriteByte(' ')
			printASTExpr(b, s.Value)
		}
	case *ast.ExprStmt:
		if s == nil {
			panic("dump.AST: nil expression statement")
		}
		printASTExpr(b, s.Value)
	default:
		panic(fmt.Sprintf("dump.AST: unsupported statement %T", stmt))
	}
}

func printASTExpr(b *strings.Builder, expr ast.Expr) {
	switch e := expr.(type) {
	case *ast.IdentExpr:
		if e == nil {
			panic("dump.AST: nil identifier")
		}
		b.WriteString(e.Name.Text)
	case *ast.PathExpr:
		if e == nil {
			panic("dump.AST: nil path")
		}
		printASTPath(b, e.Path)
		b.WriteString(astTypeArgsString(e.TypeArgs))
	case *ast.CallExpr:
		if e == nil {
			panic("dump.AST: nil call")
		}
		printASTExpr(b, e.Callee)
		b.WriteString(astTypeArgsString(e.TypeArgs))
		b.WriteByte('(')
		for i, arg := range e.Args {
			if i > 0 {
				b.WriteString(", ")
			}
			printASTExpr(b, arg)
		}
		b.WriteByte(')')
	case *ast.IntegerLit:
		writeToken(b, e.Value, "integer literal")
	case *ast.FloatLit:
		writeToken(b, e.Value, "float literal")
	case *ast.CharLit:
		writeToken(b, e.Value, "character literal")
	case *ast.StringLit:
		writeToken(b, e.Value, "string literal")
	case *ast.BoolLit:
		writeToken(b, e.Value, "boolean literal")
	case *ast.AssignExpr:
		if e == nil {
			panic("dump.AST: nil assignment")
		}
		printASTExpr(b, e.Target)
		b.WriteByte(' ')
		b.WriteString(astTokenText(e.Op, "="))
		b.WriteByte(' ')
		printASTExpr(b, e.Value)
	case *ast.BinaryExpr:
		if e == nil {
			panic("dump.AST: nil binary expression")
		}
		b.WriteByte('(')
		printASTExpr(b, e.Left)
		b.WriteByte(' ')
		b.WriteString(astTokenText(e.Op, token.Kind(e.Op.Kind).String()))
		b.WriteByte(' ')
		printASTExpr(b, e.Right)
		b.WriteByte(')')
	case *ast.UnaryExpr:
		if e == nil {
			panic("dump.AST: nil unary expression")
		}
		b.WriteString(astTokenText(e.Op, ""))
		printASTExpr(b, e.Operand)
	case *ast.ConstExpr:
		if e == nil {
			panic("dump.AST: nil const expression")
		}
		b.WriteString("const ")
		printASTExpr(b, e.Value)
	case *ast.BorrowExpr:
		if e == nil {
			panic("dump.AST: nil borrow expression")
		}
		b.WriteByte('&')
		if e.Mutable {
			b.WriteString("mut ")
		}
		printASTExpr(b, e.Value)
	case *ast.DerefExpr:
		if e == nil {
			panic("dump.AST: nil dereference expression")
		}
		b.WriteByte('*')
		printASTExpr(b, e.Value)
	case *ast.BlockExpr:
		if e == nil || e.Block == nil {
			panic("dump.AST: nil block expression")
		}
		printASTBlock(b, e.Block, 0)
	case *ast.IfExpr:
		if e == nil {
			panic("dump.AST: nil if expression")
		}
		b.WriteString("if ")
		printASTExpr(b, e.Cond)
		b.WriteByte(' ')
		printASTBlock(b, e.Then, 1)
		if e.Else != nil {
			b.WriteString(" else ")
			printASTExpr(b, e.Else)
		}
	case *ast.ForExpr:
		if e == nil {
			panic("dump.AST: nil for expression")
		}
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
		if e == nil {
			panic("dump.AST: nil match expression")
		}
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
		if e == nil {
			panic("dump.AST: nil function expression")
		}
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
		if e == nil {
			panic("dump.AST: nil cast expression")
		}
		b.WriteByte('(')
		printASTExpr(b, e.Value)
		b.WriteString(" as ")
		b.WriteString(astTypeString(e.Type))
		b.WriteByte(')')
	case *ast.IndexExpr:
		if e == nil {
			panic("dump.AST: nil index expression")
		}
		printASTExpr(b, e.Base)
		b.WriteByte('[')
		printASTExpr(b, e.Index)
		b.WriteByte(']')
	case *ast.ArrayLit:
		if e == nil {
			panic("dump.AST: nil array literal")
		}
		b.WriteByte('[')
		for i, elem := range e.Elems {
			if i > 0 {
				b.WriteString(", ")
			}
			printASTExpr(b, elem)
		}
		b.WriteByte(']')
	case *ast.TupleLit:
		if e == nil {
			panic("dump.AST: nil tuple literal")
		}
		b.WriteByte('(')
		for i, elem := range e.Elems {
			if i > 0 {
				b.WriteString(", ")
			}
			printASTExpr(b, elem)
		}
		b.WriteByte(')')
	case *ast.StructLit:
		if e == nil {
			panic("dump.AST: nil struct literal")
		}
		printASTPath(b, e.Path)
		b.WriteString(astTypeArgsString(e.TypeArgs))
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
		if e == nil {
			panic("dump.AST: nil field expression")
		}
		printASTExpr(b, e.Base)
		b.WriteByte('.')
		b.WriteString(e.Field.Text)
	case *ast.GroupExpr:
		if e == nil {
			panic("dump.AST: nil group expression")
		}
		b.WriteByte('(')
		printASTExpr(b, e.Value)
		b.WriteByte(')')
	case *ast.TryExpr:
		if e == nil {
			panic("dump.AST: nil try expression")
		}
		printASTExpr(b, e.Value)
		b.WriteByte('?')
	default:
		panic(fmt.Sprintf("dump.AST: unsupported expression %T", expr))
	}
}

func printASTPattern(b *strings.Builder, p ast.Pattern) {
	switch pat := p.(type) {
	case *ast.WildcardPattern:
		b.WriteString("_")
	case *ast.IdentPattern:
		if pat == nil {
			panic("dump.AST: nil identifier pattern")
		}
		b.WriteString(pat.Name.Text)
	case *ast.LiteralPattern:
		if pat == nil {
			panic("dump.AST: nil literal pattern")
		}
		if pat.Sign.Kind != 0 {
			b.WriteString(pat.Sign.Text)
		}
		b.WriteString(pat.Value.Text)
	case *ast.TuplePattern:
		if pat == nil {
			panic("dump.AST: nil tuple pattern")
		}
		b.WriteByte('(')
		for i, elem := range pat.Elems {
			if i > 0 {
				b.WriteString(", ")
			}
			printASTPattern(b, elem)
		}
		b.WriteByte(')')
	case *ast.VariantPattern:
		if pat == nil {
			panic("dump.AST: nil variant pattern")
		}
		printASTPath(b, pat.Path)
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
	default:
		panic(fmt.Sprintf("dump.AST: unsupported pattern %T", p))
	}
}

func printASTPath(b *strings.Builder, segments []token.Token) {
	for i, seg := range segments {
		if i > 0 {
			b.WriteString("::")
		}
		b.WriteString(seg.Text)
	}
}

func printASTAttrs(b *strings.Builder, attrs []*ast.Attr) {
	for _, attr := range attrs {
		if attr == nil {
			continue
		}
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

func writeToken(b *strings.Builder, tok token.Token, what string) {
	if tok.Text == "" && tok.Kind == 0 {
		panic("dump.AST: missing " + what)
	}
	b.WriteString(tok.Text)
}

func astTokenText(tok token.Token, fallback string) string {
	if tok.Text != "" {
		return tok.Text
	}
	if fallback != "" {
		return fallback
	}
	return tok.Kind.String()
}

func astTypeString(t ast.TypeExpr) string {
	if t == nil {
		return "<nil>"
	}
	switch typ := t.(type) {
	case *ast.TypeName:
		return typ.Name.Text + astTypeArgsString(typ.Args)
	case *ast.TypePath:
		var b strings.Builder
		printASTPath(&b, typ.Segments)
		return b.String() + astTypeArgsString(typ.Args)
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
		var b strings.Builder
		b.WriteByte('(')
		for i, elem := range typ.Elems {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(astTypeString(elem))
		}
		b.WriteByte(')')
		return b.String()
	case *ast.FunctionType:
		var b strings.Builder
		b.WriteByte('(')
		for i, param := range typ.Params {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(astTypeString(param))
		}
		b.WriteString(") -> ")
		if typ.Result != nil {
			b.WriteString(astTypeString(typ.Result))
		}
		return b.String()
	case *ast.ConstArgExpr:
		var b strings.Builder
		printASTExpr(&b, typ.Value)
		return b.String()
	default:
		panic(fmt.Sprintf("dump.AST: unsupported type expression %T", t))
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
	return "::<" + strings.Join(parts, ", ") + ">"
}
