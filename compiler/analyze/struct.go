package analyze

import (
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
		a.reporter.Error(pos, report.NotStruct,
			"type %s is not a struct", typ)
		return nil, nil, false
	}
	return typ, st, true
}

func (a *Analyzer) analyzeStructLit(expr *ast.StructLit, expected types.Type) (hir.Expr, types.Type) {
	structType, st, ok := a.resolveStructType(expr.Path, expr.Position())
	if !ok {
		return nil, nil
	}

	provided := make([]*ast.StructFieldInit, len(st.Fields))
	okFields := true
	for _, init := range expr.Fields {
		idx := st.FieldIndex(init.Name.Text)
		if idx < 0 {
			a.reporter.Error(init.Name.Pos, report.UnknownField,
				"struct %s has no field %q", structType, init.Name.Text)
			okFields = false
			continue
		}
		if provided[idx] != nil {
			a.reporter.Error(init.Name.Pos, report.DuplicateField,
				"field %q is initialized more than once", init.Name.Text)
			okFields = false
			continue
		}
		provided[idx] = init
		field := st.Fields[idx]
		if !field.Pub && st.PackagePath != a.packagePath {
			a.reporter.Error(init.Name.Pos, report.PrivateField,
				"field %q of struct %s is private", field.Name, structType)
			okFields = false
		}
	}
	for i, field := range st.Fields {
		if provided[i] == nil {
			a.reporter.Error(expr.Position(), report.MissingField,
				"struct literal %s is missing field %q", structType, field.Name)
			okFields = false
		}
	}

	values := make([]hir.Expr, len(st.Fields))
	for i, field := range st.Fields {
		init := provided[i]
		if init == nil {
			continue
		}
		mark := a.reporter.Mark()
		value, valueType := a.analyzeExpr(init.Value, field.Type)
		if value == nil || valueType == nil {
			okFields = false
			continue
		}
		if !types.Equal(valueType, field.Type) {
			if !mark.Changed() {
				a.reporter.Error(init.Value.Position(), report.TypeMismatch,
					"expected field %q to have type %s, found %s",
					field.Name, field.Type, valueType)
			}
			okFields = false
			continue
		}
		if mark.Changed() {
			okFields = false
			continue
		}
		values[i] = value
	}
	if !okFields {
		return nil, nil
	}
	return &hir.StructLit{
		Pos:    expr.Position(),
		Fields: values,
		Type:   structType,
	}, structType
}

func (a *Analyzer) analyzeFieldExpr(expr *ast.FieldExpr) (hir.Expr, types.Type) {
	base, baseType := a.analyzeExpr(expr.Base, nil)
	if base == nil || baseType == nil {
		return nil, nil
	}
	return a.resolveField(base, baseType, expr.Field, expr.Position())
}

func (a *Analyzer) resolveField(base hir.Expr, baseType types.Type, fieldTok token.Token, pos reader.Position) (hir.Expr, types.Type) {
	_, st, ok := types.AsStruct(baseType)
	if !ok {
		a.reporter.Error(pos, report.InvalidFieldAccess,
			"cannot access field %q on non-struct type %s", fieldTok.Text, baseType)
		return nil, nil
	}
	idx := st.FieldIndex(fieldTok.Text)
	if idx < 0 {
		a.reporter.Error(fieldTok.Pos, report.UnknownField,
			"struct %s has no field %q", baseType, fieldTok.Text)
		return nil, nil
	}
	field := st.Fields[idx]
	if !field.Pub && st.PackagePath != a.packagePath {
		a.reporter.Error(fieldTok.Pos, report.PrivateField,
			"field %q of struct %s is private", field.Name, baseType)
		return nil, nil
	}
	return &hir.FieldExpr{
		Pos:        pos,
		Base:       base,
		BaseType:   baseType,
		Field:      field.Name,
		FieldIndex: idx,
		Type:       field.Type,
	}, field.Type
}

func (a *Analyzer) analyzePlace(expr ast.Expr) (hir.Expr, types.Type, *hir.Local, bool) {
	switch e := expr.(type) {
	case *ast.GroupExpr:
		return a.analyzePlace(e.Value)
	case *ast.IdentExpr:
		b, ok := a.scope.lookup(e.Name.Text)
		if !ok {
			a.reporter.Error(e.Name.Pos, report.UnknownIdentifier,
				"unknown identifier %q", e.Name.Text)
			return nil, nil, nil, false
		}
		b.local.Used = true
		return &hir.LocalRef{Pos: e.Position(), Local: b.local}, b.local.Type, b.local, true
	case *ast.FieldExpr:
		base, baseType, root, ok := a.analyzePlace(e.Base)
		if !ok {
			return nil, nil, nil, false
		}
		target, typ := a.resolveField(base, baseType, e.Field, e.Position())
		if target == nil || typ == nil {
			return nil, nil, root, false
		}
		return target, typ, root, true
	default:
		return nil, nil, nil, false
	}
}
