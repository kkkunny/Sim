package analyze

import (
	"strings"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/consteval"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
)

type typeState uint8

const (
	typeUnvisited typeState = iota
	typeResolving
	typeDone
	typeFailed
)

type typeSymbol struct {
	decl     *ast.TypeDecl
	hir      *hir.TypeDecl
	state    typeState
	resolved types.Type
	nominal  *types.Nominal
}

func (a *Analyzer) resolveTypeExpr(expr ast.TypeExpr) types.Type {
	switch t := expr.(type) {
	case *ast.TypeName:
		return a.resolveType(t.Name)
	case *ast.TypePath:
		exp, nameTok, ok := a.resolveExternalPackage(t.Segments)
		if !ok {
			path := strings.Join(tokenTexts(t.Segments[:len(t.Segments)-1]), "::")
			diag := report.NewError(
				pathPosition(t.Segments), report.UnknownPath,
				"unknown package path `%s`", path,
			)
			a.addDidYouMean(diag, path, a.packageCandidates())
			a.reporter.Report(diag)
			return nil
		}
		decl, ok := exp.Types[nameTok.Text]
		if !ok {
			diag := report.NewError(
				pathPosition(t.Segments), report.UnknownPath,
				"package `%s` has no type `%s`", exp.Path, nameTok.Text,
			)
			names := mapKeys(exp.Types)
			a.addDidYouMean(diag, nameTok.Text, names)
			addAvailableNames(diag, "types in this package", names)
			a.reporter.Report(diag)
			return nil
		}
		if !decl.Pub {
			a.reporter.Report(report.NewError(
				pathPosition(t.Segments), report.PrivateItem,
				"type `%s` in package `%s` is private", nameTok.Text, exp.Path,
			).WithHelp("mark the type with `pub` or use it inside its declaring package"))
			return nil
		}
		return decl.Type
	case *ast.ArrayType:
		length, ok := a.evalArrayLength(t.Length)
		if !ok {
			return nil
		}
		elem := a.resolveTypeExpr(t.Elem)
		if elem == nil {
			return nil
		}
		if types.Equal(elem, types.UnitType) {
			a.reporter.Report(report.NewError(
				t.Elem.Position(), report.UnitNotReturnType,
				"unit is only allowed as a function return type",
			).WithHelp("use a value type for array elements"))
			return nil
		}
		return types.NewArray(length, elem)
	case *ast.TupleType:
		elems := make([]types.Type, len(t.Elems))
		for i, elemExpr := range t.Elems {
			elemType := a.resolveTypeExpr(elemExpr)
			if elemType == nil {
				return nil
			}
			if types.Equal(elemType, types.UnitType) {
				a.reporter.Report(report.NewError(
					elemExpr.Position(), report.UnitNotReturnType,
					"unit is only allowed as a function return type",
				).WithHelp("use a value type for tuple elements"))
				return nil
			}
			elems[i] = elemType
		}
		return types.NewTuple(elems)
	default:
		return nil
	}
}

func (a *Analyzer) evalArrayLength(expr ast.Expr) (uint64, bool) {
	mark := a.reporter.Mark()
	prevMode := a.constMode
	prevScope := a.scope
	a.constMode = true
	a.scope = nil
	h, typ := a.analyzeExpr(expr, nil)
	a.constMode = prevMode
	a.scope = prevScope
	if h == nil || typ == nil || mark.Changed() {
		return 0, false
	}
	intType, ok := typ.(types.Int)
	if !ok {
		a.reporter.Report(report.NewError(
			expr.Position(), report.InvalidArrayLength,
			"array length must be a compile-time integer expression, found `%s`", typ,
		).WithHelp("use an integer constant expression as the array length"))
		return 0, false
	}
	value, err := consteval.Eval(h)
	if err != nil || value.Kind != hir.ConstInt {
		a.reporter.Report(report.NewError(
			expr.Position(), report.InvalidArrayLength,
			"array length must be a compile-time integer expression",
		).WithHelp("use an integer constant expression as the array length"))
		return 0, false
	}
	if intType.Signed && consteval.IsNegative(value.Int, intType) {
		a.reporter.Report(report.NewError(
			expr.Position(), report.InvalidArrayLength,
			"array length must not be negative",
		).WithHelp("use a non-negative integer for the array length"))
		return 0, false
	}
	return value.Int, true
}

func (a *Analyzer) resolveType(name token.Token) types.Type {
	if t, ok := types.Builtin(name.Text); ok {
		return t
	}
	if t, ok := a.globTypes[name.Text]; ok {
		return t
	}
	sym, ok := a.typeSymbols[name.Text]
	if !ok {
		diag := report.NewError(name.Pos, report.UnknownType, "unknown type `%s`", name.Text)
		a.addDidYouMean(diag, name.Text, a.typeCandidates())
		diag.WithHelp("declare a type with `type` or check the spelling")
		a.reporter.Report(diag)
		return nil
	}
	return a.resolveTypeSymbol(sym, name.Pos)
}

func (a *Analyzer) resolveStructFields(decl *ast.TypeDecl) (*types.Struct, bool) {
	seen := make(map[string]reader.Position, len(decl.Struct.Fields))
	fields := make([]types.StructField, 0, len(decl.Struct.Fields))
	ok := true
	for _, field := range decl.Struct.Fields {
		name := field.Name.Text
		if prev, exists := seen[name]; exists {
			diag := report.NewError(
				field.Name.Pos, report.DuplicateField,
				"struct field `%s` is already defined", name,
			)
			if prev.Source != nil {
				diag.WithLabel(prev, "previous field is here")
			}
			a.reporter.Report(diag)
			ok = false
			continue
		}
		seen[name] = field.Name.Pos
		fieldType := a.resolveTypeExpr(field.Type)
		if fieldType == nil {
			ok = false
			continue
		}
		if types.Equal(fieldType, types.UnitType) {
			a.reporter.Report(report.NewError(
				field.Type.Position(), report.UnitNotReturnType,
				"unit is only allowed as a function return type",
			).WithHelp("use a value type for struct fields"))
			ok = false
			continue
		}
		fields = append(fields, types.StructField{
			Name: name,
			Type: fieldType,
			Pub:  field.Pub,
			Pos:  field.Name.Pos,
		})
	}
	if !ok {
		return nil, false
	}
	return &types.Struct{PackagePath: a.packagePath, Fields: fields}, true
}

func (a *Analyzer) resolveTypeSymbol(sym *typeSymbol, refPos reader.Position) types.Type {
	switch sym.state {
	case typeDone:
		return sym.resolved
	case typeFailed:
		return nil
	case typeResolving:
		diag := report.NewError(
			refPos, report.RecursiveType,
			"type `%s` is defined recursively", sym.decl.Name.Text,
		).WithHelp("remove the by-value recursive reference; recursive types have infinite size")
		if sym.decl.Name.Pos.Source != nil && sym.decl.Name.Pos.Begin != refPos.Begin {
			diag.WithLabel(sym.decl.Name.Pos, "type declared here")
		}
		a.reporter.Report(diag)
		sym.state = typeFailed
		return nil
	}
	sym.state = typeResolving
	var underlying types.Type
	if sym.decl.Struct != nil {
		structType, ok := a.resolveStructFields(sym.decl)
		if !ok {
			sym.state = typeFailed
			return nil
		}
		underlying = structType
	} else {
		underlying = a.resolveTypeExpr(sym.decl.Underlying)
		if underlying == nil {
			sym.state = typeFailed
			return nil
		}
	}
	sym.hir.Underlying = underlying
	if sym.decl.Assign.Kind == token.Assign {
		sym.resolved = underlying
		sym.hir.Type = underlying
		sym.hir.Aliased = true
		sym.state = typeDone
		return underlying
	}
	if sym.nominal == nil {
		sym.nominal = &types.Nominal{Name: sym.hir.Name}
	}
	sym.nominal.Underlying = underlying
	sym.resolved = sym.nominal
	sym.hir.Type = sym.nominal
	sym.hir.Aliased = false
	sym.state = typeDone
	return sym.nominal
}
