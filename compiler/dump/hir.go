package dump

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
)

// HIR renders the checked HIR program to w and returns any writer error.
// A nil program is treated as empty and produces no output.
func HIR(w io.Writer, program *hir.Program) error {
	if program == nil {
		return nil
	}
	var b strings.Builder
	for i, pkg := range program.Packages {
		if i > 0 {
			b.WriteByte('\n')
		}
		if pkg.Path != "" {
			fmt.Fprintf(&b, "// package %s\n", pkg.Path)
		}
		printPackage(&b, pkg)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func printPackage(b *strings.Builder, pkg *hir.Package) {
	for _, td := range pkg.Types {
		if td.Aliased {
			fmt.Fprintf(b, "type %s = %s\n", td.Name, td.Type)
		} else if st, ok := td.Underlying.(*types.Struct); ok {
			fmt.Fprintf(b, "type %s %s\n", td.Name, st)
		} else if en, ok := td.Underlying.(*types.Enum); ok {
			fmt.Fprintf(b, "type %s %s\n", td.Name, en)
		} else if td.Underlying == nil {
			fmt.Fprintf(b, "type %s\n", td.Name)
		} else {
			fmt.Fprintf(b, "type %s %s\n", td.Name, td.Type)
		}
	}
	for _, tr := range pkg.Traits {
		fmt.Fprintf(b, "trait %s", tr.Name)
		if len(tr.Supertraits) > 0 {
			b.WriteString(": ")
			for i, parent := range tr.Supertraits {
				if i > 0 {
					b.WriteString(" & ")
				}
				b.WriteString(parent.Name)
			}
		}
		b.WriteString(" {")
		for i, method := range tr.Methods {
			if i > 0 {
				b.WriteByte(';')
			}
			fmt.Fprintf(b, " fn %s(", method.Fn.Name)
			for j, param := range method.Fn.Params {
				if j > 0 {
					b.WriteString(", ")
				}
				fmt.Fprintf(b, "%s: %s", param.Local.Name, param.Local.Type)
			}
			fmt.Fprintf(b, ") -> %s", method.Fn.Result)
		}
		for _, assoc := range tr.AssocTypes {
			fmt.Fprintf(b, " type %s", assoc.Name)
		}
		for _, assoc := range tr.AssocConsts {
			fmt.Fprintf(b, " const %s: %s", assoc.Name, assoc.Type)
		}
		b.WriteString(" }\n")
	}
	for _, impl := range pkg.Impls {
		printHIRImpl(b, impl)
	}
	for _, c := range pkg.Consts {
		fmt.Fprintf(b, "const %s: %s = %+v\n", c.Name, c.Type, c.Value)
	}
	for _, g := range pkg.Globals {
		b.WriteString("let ")
		if g.Mutable {
			b.WriteString("mut ")
		}
		fmt.Fprintf(b, "%s: %s", g.Name, g.Type)
		if g.External {
			fmt.Fprintf(b, " @import(%s)", g.ImportSymbol)
		} else if g.HasInit {
			fmt.Fprintf(b, " = %+v", g.Init)
		}
		b.WriteByte('\n')
	}
	for i, fn := range pkg.Functions {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(b, "fn %s(", fn.Name)
		for i, param := range fn.Params {
			if i > 0 {
				b.WriteString(", ")
			}
			if param.Local.Mutable {
				b.WriteString("mut ")
			}
			fmt.Fprintf(b, "%s: %s", param.Local.Name, param.Local.Type)
		}
		b.WriteString(") ")
		printHIRBlock(b, fn.Body, 0)
	}
}

func printHIRImpl(b *strings.Builder, impl *hir.TraitImpl) {
	if impl == nil {
		return
	}
	b.WriteString("impl ")
	if !impl.Trait.IsZero() {
		b.WriteString(impl.Trait.String())
		b.WriteString(" for ")
	}
	if impl.SelfType != nil {
		b.WriteString(impl.SelfType.String())
	} else {
		b.WriteString("<nil>")
	}
	b.WriteString(" {")
	first := true
	writeSeparator := func() {
		if !first {
			b.WriteByte(';')
		}
		first = false
	}
	methodNames := make([]string, 0, len(impl.Methods))
	for name := range impl.Methods {
		methodNames = append(methodNames, name)
	}
	sort.Strings(methodNames)
	for _, name := range methodNames {
		method := impl.Methods[name]
		if method == nil || method.Fn == nil {
			continue
		}
		writeSeparator()
		fmt.Fprintf(b, " fn %s(", name)
		for i, param := range method.Fn.Params {
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(b, "%s: %s", param.Local.Name, param.Local.Type)
		}
		fmt.Fprintf(b, ") -> %s", method.Fn.Result)
	}
	typeNames := make([]string, 0, len(impl.AssocTypes))
	for name := range impl.AssocTypes {
		typeNames = append(typeNames, name)
	}
	sort.Strings(typeNames)
	for _, name := range typeNames {
		writeSeparator()
		fmt.Fprintf(b, " type %s = %s", name, impl.AssocTypes[name])
	}
	constNames := make([]string, 0, len(impl.AssocConsts))
	for name := range impl.AssocConsts {
		constNames = append(constNames, name)
	}
	sort.Strings(constNames)
	for _, name := range constNames {
		constDecl := impl.AssocConsts[name]
		if constDecl == nil {
			continue
		}
		writeSeparator()
		fmt.Fprintf(b, " const %s: %s", name, constDecl.Type)
	}
	b.WriteString(" }\n")
}

func printHIRBlock(b *strings.Builder, block *hir.Block, depth int) {
	b.WriteString("{\n")
	indent := strings.Repeat("    ", depth+1)
	for _, stmt := range block.Stmts {
		b.WriteString(indent)
		switch s := stmt.(type) {
		case *hir.BlockStmt:
			printHIRBlock(b, s.Block, depth+1)
		case *hir.LetStmt:
			b.WriteString("let ")
			if s.Local.Mutable {
				b.WriteString("mut ")
			}
			fmt.Fprintf(b, "%s: %s = ", s.Local.Name, s.Local.Type)
			printHIRExpr(b, s.Init)
		case *hir.DiscardStmt:
			b.WriteString("let _ = ")
			printHIRExpr(b, s.Value)
		case *hir.ContinueStmt:
			b.WriteString("continue")
		case *hir.BreakStmt:
			b.WriteString("break")
			if s.Value != nil {
				b.WriteByte(' ')
				printHIRExpr(b, s.Value)
			}
		case *hir.ReturnStmt:
			b.WriteString("return")
			if s.Value != nil {
				b.WriteByte(' ')
				printHIRExpr(b, s.Value)
			}
		case *hir.ExprStmt:
			printHIRExpr(b, s.Value)
		default:
			if stmt != nil {
				panic(fmt.Sprintf("dump.HIR: unsupported statement %T", stmt))
			}
		}
		b.WriteByte('\n')
	}
	b.WriteString(strings.Repeat("    ", depth))
	b.WriteByte('}')
}

func printHIRPattern(b *strings.Builder, pattern hir.Pattern) {
	switch p := pattern.(type) {
	case *hir.WildcardPattern:
		b.WriteString("_")
	case *hir.BindingPattern:
		if p.Local != nil {
			b.WriteString(p.Local.Name)
		}
	case *hir.LiteralPattern:
		switch p.Kind {
		case hir.PatternStr:
			fmt.Fprintf(b, "%q", p.Str)
		case hir.PatternFloat:
			fmt.Fprintf(b, "%g", p.Float)
		case hir.PatternBool:
			if p.Bool {
				b.WriteString("true")
			} else {
				b.WriteString("false")
			}
		default:
			if t, ok := p.Type.(types.Int); ok && t.Signed {
				fmt.Fprintf(b, "%d", int64(p.Int))
			} else {
				fmt.Fprintf(b, "%d", p.Int)
			}
		}
	case *hir.TuplePattern:
		b.WriteByte('(')
		for i, elem := range p.Elems {
			if i > 0 {
				b.WriteString(", ")
			}
			printHIRPattern(b, elem)
		}
		b.WriteByte(')')
	case *hir.VariantPattern:
		b.WriteString(p.EnumType.String())
		b.WriteString("::")
		if _, en, ok := types.AsEnum(p.EnumType); ok && p.VariantIndex >= 0 && p.VariantIndex < len(en.Variants) {
			b.WriteString(en.Variants[p.VariantIndex].Name)
		} else {
			fmt.Fprintf(b, "<variant %d>", p.VariantIndex)
		}
		if p.Payload != nil {
			b.WriteByte('(')
			printHIRPattern(b, p.Payload)
			b.WriteByte(')')
		}
	default:
		if pattern != nil {
			panic(fmt.Sprintf("dump.HIR: unsupported pattern %T", pattern))
		}
	}
}

func printHIRExpr(b *strings.Builder, expr hir.Expr) {
	switch e := expr.(type) {
	case *hir.IntLit:
		if e.Type.Signed {
			fmt.Fprintf(b, "%d", int64(e.Value))
		} else {
			fmt.Fprintf(b, "%d", e.Value)
		}
	case *hir.FloatLit:
		fmt.Fprintf(b, "%g", e.Value)
	case *hir.StrLit:
		fmt.Fprintf(b, "%q", e.Value)
	case *hir.BoolLit:
		if e.Value {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case *hir.ConstRef:
		b.WriteString(e.Target.Name)
	case *hir.GlobalRef:
		b.WriteString(e.Target.Name)
	case *hir.LocalRef:
		b.WriteString(e.Local.Name)
	case *hir.FunctionValueExpr:
		b.WriteString(e.Target.Name)
	case *hir.FnExpr:
		b.WriteString(e.Function.Name)
	case *hir.CaptureRef:
		b.WriteString(e.Capture.Name)
	case *hir.CallExpr:
		if !e.Callee.IsZero() {
			b.WriteString(e.Callee.Name)
		} else {
			printHIRExpr(b, e.CalleeValue)
		}
		b.WriteByte('(')
		for i, arg := range e.Args {
			if i > 0 {
				b.WriteString(", ")
			}
			printHIRExpr(b, arg)
		}
		b.WriteByte(')')
	case *hir.AssignExpr:
		if e.Target != nil {
			printHIRExpr(b, e.Target)
		} else {
			b.WriteString("<invalid>")
		}
		if e.Compound != nil {
			b.WriteByte(' ')
			b.WriteString(e.Compound.Op.String())
			if e.Compound.Kind == hir.CompoundAssignTrait && !e.Compound.Callee.IsZero() {
				b.WriteString(" [")
				b.WriteString(e.Compound.Callee.Name)
				b.WriteByte(']')
			}
			b.WriteString("= ")
		} else {
			b.WriteString(" = ")
		}
		printHIRExpr(b, e.Value)
	case *hir.BinaryExpr:
		b.WriteByte('(')
		printHIRExpr(b, e.Left)
		b.WriteByte(' ')
		b.WriteString(e.Op.String())
		b.WriteByte(' ')
		printHIRExpr(b, e.Right)
		b.WriteByte(')')
	case *hir.LogicalExpr:
		b.WriteByte('(')
		printHIRExpr(b, e.Left)
		b.WriteByte(' ')
		b.WriteString(e.Op.String())
		b.WriteByte(' ')
		printHIRExpr(b, e.Right)
		b.WriteByte(')')
	case *hir.IndexExpr:
		printHIRExpr(b, e.Base)
		b.WriteByte('[')
		if e.IsTuple {
			fmt.Fprintf(b, "%d", e.TupleIndex)
		} else {
			printHIRExpr(b, e.Index)
		}
		b.WriteByte(']')
	case *hir.ArrayLit:
		b.WriteByte('[')
		for i, elem := range e.Elems {
			if i > 0 {
				b.WriteString(", ")
			}
			printHIRExpr(b, elem)
		}
		b.WriteByte(']')
	case *hir.TupleLit:
		b.WriteByte('(')
		for i, elem := range e.Elems {
			if i > 0 {
				b.WriteString(", ")
			}
			printHIRExpr(b, elem)
		}
		b.WriteByte(')')
	case *hir.StructLit:
		b.WriteString(e.Type.String())
		b.WriteString(" {")
		_, st, ok := types.AsStruct(e.Type)
		for i, field := range e.Fields {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteByte(' ')
			if ok && i < len(st.Fields) {
				b.WriteString(st.Fields[i].Name)
			} else {
				fmt.Fprintf(b, "%d", i)
			}
			b.WriteString(": ")
			printHIRExpr(b, field)
		}
		b.WriteString(" }")
		if len(e.EvalOrder) > 0 {
			b.WriteString(" @eval[")
			for i, idx := range e.EvalOrder {
				if i > 0 {
					b.WriteByte(',')
				}
				fmt.Fprintf(b, "%d", idx)
			}
			b.WriteByte(']')
		}
	case *hir.EnumLit:
		b.WriteString(e.Type.String())
		b.WriteString("::")
		if _, en, ok := types.AsEnum(e.Type); ok && e.VariantIndex >= 0 && e.VariantIndex < len(en.Variants) {
			b.WriteString(en.Variants[e.VariantIndex].Name)
		} else {
			fmt.Fprintf(b, "<variant %d>", e.VariantIndex)
		}
		if e.Payload != nil {
			b.WriteByte('(')
			printHIRExpr(b, e.Payload)
			b.WriteByte(')')
		}
	case *hir.FieldExpr:
		printHIRExpr(b, e.Base)
		b.WriteByte('.')
		b.WriteString(e.Field)
	case *hir.CastExpr:
		b.WriteByte('(')
		printHIRExpr(b, e.Value)
		b.WriteString(" as ")
		b.WriteString(e.Type.String())
		b.WriteByte(')')
	case *hir.BlockExpr:
		printHIRBlock(b, e.Block, 1)
	case *hir.IfExpr:
		b.WriteString("if ")
		printHIRExpr(b, e.Cond)
		b.WriteByte(' ')
		printHIRBlock(b, e.Then, 1)
		if e.Else != nil {
			b.WriteString(" else ")
			printHIRExpr(b, e.Else)
		}
	case *hir.ForExpr:
		b.WriteString("for ")
		if e.Cond != nil {
			printHIRExpr(b, e.Cond)
			b.WriteByte(' ')
		}
		printHIRBlock(b, e.Body, 1)
	case *hir.MatchExpr:
		b.WriteString("match ")
		printHIRExpr(b, e.Scrutinee)
		b.WriteString(" {")
		for i, arm := range e.Arms {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteByte(' ')
			printHIRPattern(b, arm.Pattern)
			b.WriteString(" => ")
			printHIRExpr(b, arm.Value)
		}
		b.WriteString(" }")
	case *hir.UnaryExpr:
		b.WriteByte('(')
		b.WriteString(e.Op.String())
		printHIRExpr(b, e.Operand)
		b.WriteByte(')')
	case *hir.BorrowExpr:
		if ref, ok := e.Type.(*types.Ref); ok && ref.Mutable {
			b.WriteString("&mut ")
		} else {
			b.WriteByte('&')
		}
		printHIRExpr(b, e.Value)
	case *hir.DerefExpr:
		b.WriteByte('*')
		printHIRExpr(b, e.Value)
	default:
		if expr != nil {
			panic(fmt.Sprintf("dump.HIR: unsupported expression %T", expr))
		}
	}
}
