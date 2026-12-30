package analyze

import (
	"fmt"
	"strings"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
)

func (a *Analyzer) resolveStructType(path []token.Token, pos reader.Position) (types.Type, *types.Struct, bool) {
	var typ types.Type
	if len(path) == 1 {
		typ = a.resolveType(path[0])
	} else {
		typ = a.resolveTypeExpr(&ast.TypePath{Segments: path})
	}
	if typ == nil {
		return nil, nil, false
	}
	_, st, ok := types.AsStruct(typ)
	if !ok {
		a.reporter.Report(report.NewError(
			pos, report.NotStruct,
			"type `%s` is not a struct", typ,
		).WithHelp("struct literals and field access require a struct type"))
		return nil, nil, false
	}
	return typ, st, true
}

func (a *Analyzer) analyzeStructLit(expr *ast.StructLit, expected types.Type) (hir.Expr, types.Type) {
	structType, st, pre, ok := a.resolveStructLitType(expr, expected)
	if !ok {
		return nil, nil
	}

	provided := make([]*ast.StructFieldInit, len(st.Fields))
	okFields := true
	for _, init := range expr.Fields {
		idx := st.FieldIndex(init.Name.Text)
		if idx < 0 {
			diag := report.NewError(
				init.Name.Pos, report.UnknownField,
				"struct `%s` has no field `%s`", structType, init.Name.Text,
			)
			candidates := a.structFieldCandidates(st)
			a.addDidYouMean(diag, init.Name.Text, candidates)
			addAvailableNames(diag, "fields of this struct", candidates)
			a.reporter.Report(diag)
			okFields = false
			continue
		}
		if prev := provided[idx]; prev != nil {
			diag := report.NewError(
				init.Name.Pos, report.DuplicateField,
				"field `%s` is initialized more than once", init.Name.Text,
			)
			diag.WithLabel(prev.Name.Pos, "first initialized here")
			a.reporter.Report(diag)
			okFields = false
			continue
		}
		provided[idx] = init
		field := st.Fields[idx]
		if !field.Pub && st.PackagePath != a.packagePath {
			a.reporter.Report(report.NewError(
				init.Name.Pos, report.PrivateField,
				"field `%s` of struct `%s` is private", field.Name, structType,
			).WithHelp("mark the field with `pub` or construct the struct inside its declaring package"))
			okFields = false
		}
	}
	var missing []string
	for i, field := range st.Fields {
		if provided[i] == nil {
			missing = append(missing, field.Name)
			okFields = false
		}
	}
	if len(missing) > 0 {
		diag := report.NewError(
			expr.Position(), report.MissingField,
			"struct literal `%s` is missing %s", structType, missingFieldText(missing),
		).WithHelp("initialize every field of the struct in the literal")
		a.reporter.Report(diag)
	}

	values := make([]hir.Expr, len(st.Fields))
	evalOrder := make([]int, 0, len(expr.Fields))
	// 按源码书写顺序分析字段表达式，布局值仍按下标写入声明顺序数组。
	for _, init := range expr.Fields {
		idx := st.FieldIndex(init.Name.Text)
		if idx < 0 || provided[idx] != init {
			continue
		}
		field := st.Fields[idx]
		fieldPos := a.fieldPos(st, idx)
		mark := a.reporter.Mark()
		var value hir.Expr
		var valueType types.Type
		if p := pre[init]; p != nil {
			value, valueType = p.value, p.typ
			if !types.Equal(valueType, field.Type) && isAdaptableLiteralExpr(init.Value) {
				value, valueType = a.analyzeExprWith(init.Value, expectation{
					typ:    field.Type,
					pos:    fieldPos,
					reason: fmt.Sprintf("field `%s` is declared with type `%s` here", field.Name, field.Type),
				})
			}
		} else {
			value, valueType = a.analyzeExprWith(init.Value, expectation{
				typ:    field.Type,
				pos:    fieldPos,
				reason: fmt.Sprintf("field `%s` is declared with type `%s` here", field.Name, field.Type),
			})
		}
		if value == nil || valueType == nil {
			okFields = false
			continue
		}
		if !types.Equal(valueType, field.Type) {
			if !mark.Changed() {
				diag := report.NewError(
					init.Value.Position(), report.TypeMismatch,
					"expected field `%s` to have type `%s`, found `%s`",
					field.Name, field.Type, valueType,
				)
				if fieldPos.Source != nil {
					diag.WithLabel(fieldPos, "field `%s` is declared with type `%s` here", field.Name, field.Type)
				}
				if help := typeMismatchHelp(field.Type, valueType); help != "" {
					diag.WithHelp("%s", help)
				}
				a.reporter.Report(diag)
			}
			okFields = false
			continue
		}
		if mark.Changed() {
			okFields = false
			continue
		}
		values[idx] = value
		evalOrder = append(evalOrder, idx)
	}
	if okFields {
		for i, field := range st.Fields {
			value := values[i]
			if value == nil {
				continue
			}
			if typeContainsForbiddenRef(field.Type) {
				a.reportReferenceEscape(provided[i].Value.Position(), "reference type is not allowed in a struct field")
				okFields = false
				continue
			}
		}
	}
	if !okFields {
		return nil, nil
	}
	return &hir.StructLit{
		Pos:       expr.Position(),
		Fields:    values,
		EvalOrder: evalOrder,
		Type:      structType,
	}, structType
}

func missingFieldText(names []string) string {
	if len(names) == 1 {
		return fmt.Sprintf("field `%s`", names[0])
	}
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = "`" + name + "`"
	}
	return "fields " + strings.Join(quoted, ", ")
}

func (a *Analyzer) analyzeFieldExpr(expr *ast.FieldExpr) (hir.Expr, types.Type) {
	base, baseType := a.analyzeExpr(expr.Base, nil)
	if base == nil || baseType == nil {
		return nil, nil
	}
	return a.resolveField(base, baseType, expr.Field, expr.Position())
}

func (a *Analyzer) resolveField(base hir.Expr, baseType types.Type, fieldTok token.Token, pos reader.Position) (hir.Expr, types.Type) {
	if baseType == nil {
		return nil, nil
	}
	autoDeref := false
	fieldBaseType := baseType
	if ref, ok := baseType.(*types.Ref); ok {
		autoDeref = true
		fieldBaseType = ref.Elem
	}
	_, st, ok := types.AsStruct(fieldBaseType)
	if !ok {
		a.reporter.Report(report.NewError(
			pos, report.InvalidFieldAccess,
			"cannot access field `%s` on non-struct type `%s`", fieldTok.Text, baseType,
		).WithHelp("field access requires a struct type"))
		return nil, nil
	}
	idx := st.FieldIndex(fieldTok.Text)
	if idx < 0 {
		diag := report.NewError(
			fieldTok.Pos, report.UnknownField,
			"struct `%s` has no field `%s`", baseType, fieldTok.Text,
		)
		candidates := a.structFieldCandidates(st)
		a.addDidYouMean(diag, fieldTok.Text, candidates)
		addAvailableNames(diag, "fields of this struct", candidates)
		a.reporter.Report(diag)
		return nil, nil
	}
	field := st.Fields[idx]
	if !field.Pub && st.PackagePath != a.packagePath {
		a.reporter.Report(report.NewError(
			fieldTok.Pos, report.PrivateField,
			"field `%s` of struct `%s` is private", field.Name, baseType,
		).WithHelp("mark the field with `pub` or access it from its declaring package"))
		return nil, nil
	}
	return &hir.FieldExpr{
		Pos:        pos,
		Base:       base,
		BaseType:   baseType,
		Field:      field.Name,
		FieldIndex: idx,
		Type:       field.Type,
		AutoDeref:  autoDeref,
	}, field.Type
}

func (a *Analyzer) analyzePlace(expr ast.Expr) (hir.Expr, types.Type, *hir.Local, bool) {
	switch e := expr.(type) {
	case *ast.GroupExpr:
		return a.analyzePlace(e.Value)
	case *ast.IdentExpr:
		b, ok := a.scope.lookup(e.Name.Text)
		if !ok {
			if g, exists := a.globals[e.Name.Text]; exists {
				if !a.resolveGlobal(g) {
					return nil, nil, nil, false
				}
				if g.hir.Type == nil {
					return &hir.GlobalRef{Pos: e.Position(), Target: g.hir.Key(), Type: g.hir.Type}, nil, nil, true
				}
				return &hir.GlobalRef{Pos: e.Position(), Target: g.hir.Key(), Type: g.hir.Type}, g.hir.Type, nil, true
			}
			if g, exists := a.globGlobals[e.Name.Text]; exists {
				return &hir.GlobalRef{Pos: e.Position(), Target: g.Key(), Type: g.Type}, g.Type, nil, true
			}
			diag := report.NewError(
				e.Name.Pos, report.UnknownIdentifier,
				"unknown identifier `%s`", e.Name.Text,
			)
			a.addDidYouMean(diag, e.Name.Text, a.identifierCandidates())
			a.reporter.Report(diag)
			return nil, nil, nil, false
		}
		if a.currentFunction != nil && a.currentFunction.HiddenEnv && b.owner != a.currentFunction {
			b.local.Used = true
			if b.local.Type == nil {
				return &hir.LocalRef{Pos: e.Position(), Local: b.local}, nil, nil, true
			}
			capture := a.ensureCapture(a.currentFunction, b)
			return &hir.CaptureRef{Pos: e.Position(), Capture: capture, Type: b.local.Type}, b.local.Type, b.local, true
		}
		b.local.Used = true
		if b.local.Type == nil {
			return &hir.LocalRef{Pos: e.Position(), Local: b.local}, nil, nil, true
		}
		return &hir.LocalRef{Pos: e.Position(), Local: b.local}, b.local.Type, b.local, true
	case *ast.FieldExpr:
		base, baseType, root, ok := a.analyzePlace(e.Base)
		if !ok {
			return nil, nil, nil, false
		}
		if baseType == nil {
			return nil, nil, nil, true
		}
		target, typ := a.resolveField(base, baseType, e.Field, e.Position())
		if target == nil || typ == nil {
			return nil, nil, root, false
		}
		return target, typ, root, true
	case *ast.IndexExpr:
		base, baseType, root, ok := a.analyzePlace(e.Base)
		if !ok {
			return nil, nil, nil, false
		}
		if baseType == nil {
			return nil, nil, nil, true
		}
		if ref, ok := baseType.(*types.Ref); ok {
			base = &hir.DerefExpr{Pos: base.Position(), Value: base, Type: ref.Elem, Mutable: ref.Mutable}
			baseType = ref.Elem
		}
		switch bt := baseType.(type) {
		case *types.Array:
			idx, typ := a.analyzeArrayIndex(base, bt, e.Index, e.Position())
			if idx == nil || typ == nil {
				return nil, nil, root, false
			}
			return idx, typ, root, true
		case *types.Tuple:
			idx, typ := a.analyzeTupleIndex(base, bt, e.Index, e.Position())
			if idx == nil || typ == nil {
				return nil, nil, root, false
			}
			return idx, typ, root, true
		default:
			return nil, nil, root, false
		}
	case *ast.DerefExpr:
		target, typ := a.analyzeDerefExpr(e)
		if target == nil || typ == nil {
			return nil, nil, nil, false
		}
		return target, typ, nil, true
	case *ast.PathExpr:
		exp, nameTok, ok := a.resolveExternalPackage(e.Path)
		if !ok {
			path := strings.Join(tokenTexts(e.Path[:len(e.Path)-1]), "::")
			diag := report.NewError(
				pathPosition(e.Path), report.UnknownPath,
				"unknown package path `%s`", path,
			)
			a.addDidYouMean(diag, path, a.packageCandidates())
			a.reporter.Report(diag)
			return nil, nil, nil, false
		}
		g, ok := exp.Globals[nameTok.Text]
		if !ok {
			diag := report.NewError(
				pathPosition(e.Path), report.UnknownPath,
				"package `%s` has no global variable `%s`", exp.Path, nameTok.Text,
			)
			a.addDidYouMean(diag, nameTok.Text, mapKeys(exp.Globals))
			a.reporter.Report(diag)
			return nil, nil, nil, false
		}
		if !g.Pub {
			a.reporter.Report(report.NewError(
				pathPosition(e.Path), report.PrivateItem,
				"global variable `%s` in package `%s` is private", nameTok.Text, exp.Path,
			).WithHelp("mark the global variable with `pub` or use it inside its declaring package"))
			return nil, nil, nil, false
		}
		return &hir.GlobalRef{Pos: e.Position(), Target: g.Key(), Type: g.Type}, g.Type, nil, true
	default:
		return nil, nil, nil, false
	}
}
