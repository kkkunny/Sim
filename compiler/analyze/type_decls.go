package analyze

import (
	"strings"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/consteval"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/prelude"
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
	attrs    declAttrInfo
	state    typeState
	resolved types.Type
	nominal  *types.Nominal
	generic  *genericType
}

type typePosition uint8

const (
	typePosForbidden typePosition = iota
	typePosParam
	typePosLocal
)

func (a *Analyzer) resolveTypeExpr(expr ast.TypeExpr) types.Type {
	return a.resolveTypeExprAt(expr, typePosForbidden)
}

func (a *Analyzer) resolveTypeExprAt(expr ast.TypeExpr, pos typePosition) types.Type {
	switch t := expr.(type) {
	case *ast.ConstArgExpr:
		return a.resolveConstTypeValueExpr(t.Value)
	case *ast.TypeName:
		return a.resolveTypeRef(t.Name, t.Args)
	case *ast.TypePath:
		if len(t.Segments) >= 1 && t.Segments[0].Kind == token.SelfType {
			return a.resolveSelfAssociatedType(t)
		}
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
		if tmpl, ok := exp.GenericTypes[nameTok.Text]; ok {
			if !tmpl.decl.Pub {
				a.reporter.Report(report.NewError(
					pathPosition(t.Segments), report.PrivateItem,
					"type `%s` in package `%s` is private", nameTok.Text, exp.Path,
				).WithHelp("mark the type with `pub` or use it inside its declaring package"))
				return nil
			}
			if len(t.Args) != len(tmpl.params) {
				a.reporter.Report(report.NewError(
					pathPosition(t.Segments), report.InvalidTypeArguments,
					"generic type `%s` expects %d type argument(s), found %d", nameTok.Text, len(tmpl.params), len(t.Args),
				).WithHelp("provide exactly %d type argument(s)", len(tmpl.params)))
				return nil
			}
			args, ok := a.resolveGenericArgs(tmpl.owner, tmpl.params, t.Args)
			if !ok {
				return nil
			}
			return tmpl.owner.instantiateGenericType(tmpl, args, a, pathPosition(t.Segments))
		}
		if c, ok := exp.Consts[nameTok.Text]; ok {
			if !c.Pub {
				a.reporter.Report(report.NewError(
					pathPosition(t.Segments), report.PrivateItem,
					"constant `%s` in package `%s` is private", nameTok.Text, exp.Path,
				))
				return nil
			}
			if len(t.Args) != 0 {
				a.reporter.Report(report.NewError(
					pathPosition(t.Segments), report.InvalidTypeArguments,
					"constant `%s` is not a generic type", nameTok.Text,
				))
				return nil
			}
			return a.constTypeValueFromHIR(c, pathPosition(t.Segments))
		}
		decl, ok := exp.Types[nameTok.Text]
		if !ok {
			diag := report.NewError(
				pathPosition(t.Segments), report.UnknownPath,
				"package `%s` has no type `%s`", exp.Path, nameTok.Text,
			)
			names := mapKeys(exp.Types)
			names = append(names, mapKeys(exp.GenericTypes)...)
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
		if len(t.Args) != 0 {
			a.reporter.Report(report.NewError(
				pathPosition(t.Segments), report.InvalidTypeArguments,
				"type `%s` does not take type arguments", decl.Type,
			).WithHelp("remove the `::<...>` type arguments"))
			return nil
		}
		return decl.Type
	case *ast.ArrayType:
		length, ok := a.evalArrayLength(t.Length)
		if !ok {
			return nil
		}
		elem := a.resolveTypeExprAt(t.Elem, typePosForbidden)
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
		return a.typeCtx.Array(length, elem)
	case *ast.TupleType:
		elems := make([]types.Type, len(t.Elems))
		for i, elemExpr := range t.Elems {
			elemType := a.resolveTypeExprAt(elemExpr, typePosForbidden)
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
		return a.typeCtx.Tuple(elems)
	case *ast.FunctionType:
		return a.resolveFunctionType(t)
	case *ast.RefType:
		if pos != typePosParam && pos != typePosLocal {
			a.reportReferenceEscape(t.Position(), "reference type is not allowed in this position")
			return nil
		}
		elem := a.resolveTypeExprAt(t.Elem, typePosParam)
		if elem == nil {
			return nil
		}
		if _, nested := elem.(*types.Ref); nested {
			a.reporter.Report(report.NewError(
				t.Position(), report.NestedReference,
				"reference types cannot be nested",
			).WithHelp("references are single-level borrows; write `&T` or `&mut T`"))
			return nil
		}
		if types.Equal(elem, types.UnitType) {
			a.reporter.Report(report.NewError(
				t.Elem.Position(), report.UnitNotReturnType,
				"unit is only allowed as a function return type",
			).WithHelp("use a value type behind the reference"))
			return nil
		}
		if typeContainsCompileTimeOnly(elem) {
			a.runtimeCompileTimeTypeError(t.Elem.Position(), elem, "a reference")
			return nil
		}
		return a.typeCtx.Ref(elem, t.Mutable)
	default:
		return nil
	}
}

func (a *Analyzer) resolveSelfAssociatedType(t *ast.TypePath) types.Type {
	if len(t.Segments) != 2 {
		a.reporter.Report(report.NewError(
			t.Position(), report.UnknownAssociatedItem,
			"expected `Self::AssociatedType`",
		).WithHelp("associated types are accessed by a single name after `Self::`"))
		return nil
	}
	name := t.Segments[1].Text
	if a.currentImpl != nil {
		if typ, ok := a.currentImpl.AssocTypes[name]; ok {
			return typ
		}
		if a.currentTrait == nil {
			a.reporter.Report(report.NewError(
				t.Position(), report.InvalidSelfContext,
				"inherent impl has no associated type `%s`", name,
			).WithHelp("`Self::%s` is only allowed in trait implementations; use a concrete type name or declare the item in a trait impl", name))
			return nil
		}
		// 临时校验 impl 可能尚未包含缺失的关联类型；此时回退到 trait 声明投影，
		// 由 missing-trait-item 报告缺失，而不是在 trait 声明或方法签名处级联报错。
		for _, assoc := range a.currentTrait.AssocTypes {
			if assoc.Name == name {
				return a.typeCtx.Projection(a.currentTrait.PackagePath+"::"+a.currentTrait.Name, name)
			}
		}
		a.reporter.Report(report.NewError(
			t.Position(), report.UnknownAssociatedItem,
			"trait `%s` has no associated type `%s`", a.currentTrait.Name, name,
		).WithHelp("declare `type %s = ...` in the impl", name))
		return nil
	}
	if a.currentTrait != nil {
		if a.implSelf != nil && !types.Equal(a.implSelf, types.SelfType) {
			if impl := a.findTraitImpl(a.currentTrait, a.implSelf); impl != nil {
				if typ, ok := impl.AssocTypes[name]; ok {
					return typ
				}
			}
		}
		for _, assoc := range a.currentTrait.AssocTypes {
			if assoc.Name == name {
				return a.typeCtx.Projection(a.currentTrait.PackagePath+"::"+a.currentTrait.Name, name)
			}
		}
		a.reporter.Report(report.NewError(
			t.Position(), report.UnknownAssociatedItem,
			"trait `%s` has no associated type `%s`", a.currentTrait.Name, name,
		).WithHelp("declare `type %s` in the trait", name))
		return nil
	}
	if a.implSelf != nil {
		a.reporter.Report(report.NewError(
			t.Position(), report.InvalidSelfContext,
			"inherent impl has no associated type `%s`", name,
		).WithHelp("`Self::%s` is only allowed in trait implementations; use a concrete type name or declare the item in a trait impl", name))
		return nil
	}
	a.reporter.Report(report.NewError(
		t.Position(), report.InvalidSelfContext,
		"`Self` is only allowed inside trait or impl declarations",
	).WithHelp("use a concrete type name here"))
	return nil
}

func (a *Analyzer) resolveFunctionType(t *ast.FunctionType) types.Type {
	a.indirectDepth++
	defer func() { a.indirectDepth-- }()
	params := make([]types.Type, len(t.Params))
	for i, paramExpr := range t.Params {
		paramType := a.resolveTypeExprAt(paramExpr, typePosParam)
		if paramType == nil {
			return nil
		}
		if types.Equal(paramType, types.UnitType) {
			a.reporter.Report(report.NewError(
				paramExpr.Position(), report.UnitNotReturnType,
				"unit is only allowed as a function return type",
			).WithHelp("use a value type for function parameters"))
			return nil
		}
		params[i] = paramType
	}
	if t.Result == nil {
		return nil
	}
	result := a.resolveTypeExprAt(t.Result, typePosForbidden)
	if result == nil {
		return nil
	}
	return a.typeCtx.Function(params, result)
}

func (a *Analyzer) resolveTypeRef(name token.Token, argExprs []ast.TypeExpr) types.Type {
	if name.Kind == token.SelfType {
		if a.currentTrait == nil && a.currentImpl == nil && a.implSelf == nil {
			a.reporter.Report(report.NewError(
				name.Pos, report.InvalidSelfContext,
				"`Self` is only allowed inside trait or impl declarations",
			).WithHelp("use a concrete type name here"))
			return nil
		}
		if len(argExprs) != 0 {
			a.reporter.Report(report.NewError(
				name.Pos, report.InvalidTypeArguments,
				"type `Self` does not take type arguments",
			).WithHelp("remove the `::<...>` type arguments"))
			return nil
		}
		if a.implSelf != nil {
			return a.implSelf
		}
		return types.SelfType
	}
	if len(argExprs) == 0 {
		if t, ok := a.typeSubstLookup(name.Text); ok {
			if _, isConst := t.(*types.ConstArg); isConst {
				a.reporter.Report(report.NewError(
					name.Pos, report.InvalidTypeArguments,
					"const generic parameter `%s` is not a type", name.Text,
				).WithHelp("use the const parameter in a compile-time value expression instead"))
				return nil
			}
			return t
		}
		if prelude.IsGenericName(name.Text) && !a.hasNamedType(name.Text) {
			arity, _ := prelude.GenericArity(name.Text)
			a.reporter.Report(report.NewError(
				name.Pos, report.InvalidTypeArguments,
				"generic type `%s` requires %d type argument(s)", name.Text, arity,
			).WithHelp("write `%s::<...>` with concrete type arguments", name.Text))
			return nil
		}
		if tmpl, ok := a.genericTypes[name.Text]; ok {
			a.reporter.Report(report.NewError(
				name.Pos, report.InvalidTypeArguments,
				"generic type `%s` requires %d type argument(s)", name.Text, len(tmpl.params),
			).WithHelp("write `%s::<...>` with concrete type arguments", name.Text))
			return nil
		}
		if tmpl, ok := a.globGenericTypes[name.Text]; ok {
			a.reporter.Report(report.NewError(
				name.Pos, report.InvalidTypeArguments,
				"generic type `%s` requires %d type argument(s)", name.Text, len(tmpl.params),
			).WithHelp("write `%s::<...>` with concrete type arguments", name.Text))
			return nil
		}
		return a.resolveType(name)
	}
	if _, ok := a.typeSubstLookup(name.Text); ok {
		a.reporter.Report(report.NewError(
			name.Pos, report.InvalidTypeArguments,
			"type parameter `%s` does not take type arguments", name.Text,
		))
		return nil
	}
	if tmpl, ok := a.genericTypes[name.Text]; ok {
		if len(argExprs) != len(tmpl.params) {
			a.reporter.Report(report.NewError(
				name.Pos, report.InvalidTypeArguments,
				"generic type `%s` expects %d generic argument(s), found %d", name.Text, len(tmpl.params), len(argExprs),
			).WithHelp("provide exactly %d generic argument(s)", len(tmpl.params)))
			return nil
		}
		args, ok := a.resolveGenericArgs(tmpl.owner, tmpl.params, argExprs)
		if !ok {
			return nil
		}
		return tmpl.owner.instantiateGenericType(tmpl, args, a, name.Pos)
	}
	if tmpl, ok := a.globGenericTypes[name.Text]; ok {
		if len(argExprs) != len(tmpl.params) {
			a.reporter.Report(report.NewError(
				name.Pos, report.InvalidTypeArguments,
				"generic type `%s` expects %d generic argument(s), found %d", name.Text, len(tmpl.params), len(argExprs),
			).WithHelp("provide exactly %d generic argument(s)", len(tmpl.params)))
			return nil
		}
		args, ok := a.resolveGenericArgs(tmpl.owner, tmpl.params, argExprs)
		if !ok {
			return nil
		}
		return tmpl.owner.instantiateGenericType(tmpl, args, a, name.Pos)
	}
	args := make([]types.Type, len(argExprs))
	for i, argExpr := range argExprs {
		argType := a.resolveTypeExprAt(argExpr, typePosForbidden)
		if argType == nil {
			return nil
		}
		if types.Equal(argType, types.UnitType) {
			a.reporter.Report(report.NewError(
				argExpr.Position(), report.UnitNotReturnType,
				"unit is only allowed as a function return type",
			).WithHelp("use a value type as a type argument"))
			return nil
		}
		if typeContainsForbiddenRef(argType) {
			a.reportReferenceEscape(argExpr.Position(), "reference type is not allowed as a generic type argument")
			return nil
		}
		args[i] = argType
	}
	if prelude.IsGenericName(name.Text) && !a.hasNamedType(name.Text) {
		if instance, ok := prelude.Instantiate(a.typeCtx, name.Text, args); ok {
			return instance
		}
		arity, _ := prelude.GenericArity(name.Text)
		a.reporter.Report(report.NewError(
			name.Pos, report.InvalidTypeArguments,
			"generic type `%s` expects %d type argument(s), found %d", name.Text, arity, len(args),
		).WithHelp("provide exactly %d type argument(s)", arity))
		return nil
	}
	if _, ok := types.Builtin(name.Text); ok || a.hasNamedType(name.Text) {
		a.reporter.Report(report.NewError(
			name.Pos, report.InvalidTypeArguments,
			"type `%s` does not take type arguments", name.Text,
		).WithHelp("remove the `::<...>` type arguments"))
		return nil
	}
	return a.resolveType(name)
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
	value, err := a.evalConst(h)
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
	maxLength := uint64(^uint(0) >> 1)
	if value.Int > maxLength {
		a.reporter.Report(report.NewError(
			expr.Position(), report.InvalidArrayLength,
			"array length %d exceeds the maximum supported length %d", value.Int, maxLength,
		).WithHelp("use an array length that fits in the target platform's signed word size"))
		return 0, false
	}
	return value.Int, true
}

func (a *Analyzer) resolveType(name token.Token) types.Type {
	if t, ok := types.Builtin(name.Text); ok {
		return t
	}
	if sym, ok := a.typeSymbols[name.Text]; ok {
		if sym.generic != nil {
			a.reporter.Report(report.NewError(
				name.Pos, report.InvalidTypeArguments,
				"generic type `%s` requires %d type argument(s)", name.Text, len(sym.generic.params),
			).WithHelp("write `%s::<...>` with concrete type arguments", name.Text))
			return nil
		}
		return a.resolveTypeSymbol(sym, name.Pos)
	}
	if sym, ok := a.consts[name.Text]; ok {
		if !a.resolveConst(sym) {
			return nil
		}
		return a.constTypeValueFromHIR(sym.hir, name.Pos)
	}
	if t, ok := a.globTypes[name.Text]; ok {
		return t
	}
	if c, ok := a.globConsts[name.Text]; ok {
		return a.constTypeValueFromHIR(c, name.Pos)
	}
	if prelude.IsBuiltinTypeName(name.Text) {
		return prelude.Ordering(a.typeCtx)
	}
	diag := report.NewError(name.Pos, report.UnknownType, "unknown type `%s`", name.Text)
	a.addDidYouMean(diag, name.Text, a.typeCandidates())
	diag.WithHelp("declare a type with `type` or check the spelling")
	a.reporter.Report(diag)
	return nil
}

func (a *Analyzer) resolveStructFields(decl *ast.TypeDecl) (*types.Struct, bool) {
	seen := make(map[string]reader.Position, len(decl.Struct.Fields))
	fields := make([]types.StructField, 0, len(decl.Struct.Fields))
	positions := make([]reader.Position, 0, len(decl.Struct.Fields))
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
		fieldType := a.resolveTypeExprAt(field.Type, typePosForbidden)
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
		if typeContainsCompileTimeOnly(fieldType) {
			a.runtimeCompileTimeTypeError(field.Type.Position(), fieldType, "a struct field")
			ok = false
			continue
		}
		fields = append(fields, types.StructField{
			Name:    name,
			Type:    fieldType,
			Pub:     field.Pub,
			Mutable: field.Mut,
		})
		positions = append(positions, field.Name.Pos)
	}
	if !ok {
		return nil, false
	}
	st := a.typeCtx.NewStruct(a.packagePath, fields)
	a.typeMeta.setFieldPos(st, positions)
	return st, true
}

func discriminantFits(value uint64, bits uint32) bool {
	switch bits {
	case 0:
		return false
	case 64:
		return true
	default:
		return value < uint64(1)<<bits
	}
}

func (a *Analyzer) resolveEnumVariants(decl *ast.TypeDecl) (*types.Enum, bool) {
	count := len(decl.Enum.Variants)
	tagBits := types.TagBitsForVariantCount(count)
	seenNames := make(map[string]reader.Position, count)
	seenExplicit := make(map[uint64]reader.Position)
	explicitValues := make(map[uint64]bool)
	variants := make([]types.EnumVariant, 0, count)
	variantPositions := make([]reader.Position, 0, count)
	explicit := make([]bool, 0, count)
	ok := true
	for _, variant := range decl.Enum.Variants {
		name := variant.Name.Text
		if prev, exists := seenNames[name]; exists {
			diag := report.NewError(
				variant.Name.Pos, report.DuplicateVariant,
				"enum variant `%s` is already defined", name,
			)
			if prev.Source != nil {
				diag.WithLabel(prev, "previous variant is here")
			}
			a.reporter.Report(diag)
			ok = false
			continue
		}
		seenNames[name] = variant.Name.Pos
		var payload types.Type
		if variant.Type != nil {
			payload = a.resolveTypeExprAt(variant.Type, typePosForbidden)
			if payload == nil {
				ok = false
				continue
			}
			if types.Equal(payload, types.UnitType) {
				a.reporter.Report(report.NewError(
					variant.Type.Position(), report.UnitNotReturnType,
					"unit is only allowed as a function return type",
				).WithHelp("omit `: unit` to declare a unit variant"))
				ok = false
				continue
			}
			if typeContainsCompileTimeOnly(payload) {
				a.runtimeCompileTimeTypeError(variant.Type.Position(), payload, "an enum payload")
				ok = false
				continue
			}
			if tuple, isTuple := payload.(*types.Tuple); isTuple && len(tuple.Elems) == 0 {
				a.reporter.Report(report.NewError(
					variant.Type.Position(), report.InvalidVariantPayload,
					"enum variant payload cannot be the empty tuple `()`",
				).WithHelp("declare `%s` as a unit variant without `: ()`", name))
				ok = false
				continue
			}
		}
		hasExplicit := variant.Assign.Kind == token.Assign
		var disc uint64
		if hasExplicit {
			if payload != nil {
				a.reporter.Report(report.NewError(
					variant.Discriminant.Pos, report.InvalidDiscriminant,
					"payload variant `%s` cannot specify an explicit discriminant", name,
				).WithHelp("explicit discriminants are only allowed on unit variants"))
				ok = false
				continue
			}
			little := variant.Discriminant
			if little.Lit.IntOverflow || !discriminantFits(little.Lit.Int, tagBits) {
				a.reporter.Report(report.NewError(
					little.Pos, report.DiscriminantOutOfRange,
					"discriminant `%s` of variant `%s` does not fit in %d bits",
					little.Text, name, tagBits,
				).WithHelp("use a value between 0 and %d for this enum", uint64(1)<<tagBits-1))
				ok = false
				continue
			}
			disc = little.Lit.Int
			if prev, exists := seenExplicit[disc]; exists {
				diag := report.NewError(
					little.Pos, report.DuplicateDiscriminant,
					"discriminant %d is already used by another variant", disc,
				)
				if prev.Source != nil {
					diag.WithLabel(prev, "previous discriminant is here")
				}
				a.reporter.Report(diag)
				ok = false
				continue
			}
			seenExplicit[disc] = little.Pos
			explicitValues[disc] = true
		}
		variants = append(variants, types.EnumVariant{
			Name:         name,
			Type:         payload,
			Discriminant: disc,
		})
		variantPositions = append(variantPositions, variant.Name.Pos)
		explicit = append(explicit, hasExplicit)
	}
	if !ok {
		return nil, false
	}
	next := uint64(0)
	for i := range variants {
		if explicit[i] {
			continue
		}
		for explicitValues[next] {
			next++
		}
		variants[i].Discriminant = next
		next++
	}
	en := a.typeCtx.NewEnum(a.packagePath, variants, tagBits)
	a.typeMeta.setVariantPos(en, variantPositions)
	return en, true
}

func (a *Analyzer) resolveTypeSymbol(sym *typeSymbol, refPos reader.Position) types.Type {
	switch sym.state {
	case typeDone:
		return sym.resolved
	case typeFailed:
		return nil
	case typeResolving:
		if a.indirectDepth > 0 {
			if sym.resolved != nil {
				return sym.resolved
			}
			if sym.nominal != nil {
				return sym.nominal
			}
		}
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
	if sym.decl.Assign.Kind == token.Assign {
		if fnExpr, ok := sym.decl.Underlying.(*ast.FunctionType); ok {
			placeholder := a.typeCtx.NewFunctionPlaceholder()
			sym.resolved = placeholder
			sym.hir.Type = placeholder
			sym.hir.Aliased = true
			resolved := a.resolveFunctionType(fnExpr)
			if resolved == nil {
				sym.state = typeFailed
				return nil
			}
			fnType := resolved.(*types.Function)
			a.typeCtx.FillFunctionPlaceholder(placeholder, fnType.Params, fnType.Result)
			sym.hir.Underlying = placeholder
			sym.resolved = placeholder
			sym.hir.Type = placeholder
			sym.state = typeDone
			return placeholder
		}
	}
	var underlying types.Type
	if sym.decl.Struct != nil {
		structType, ok := a.resolveStructFields(sym.decl)
		if !ok {
			sym.state = typeFailed
			return nil
		}
		underlying = structType
	} else if sym.decl.Enum != nil {
		enumType, ok := a.resolveEnumVariants(sym.decl)
		if !ok {
			sym.state = typeFailed
			return nil
		}
		underlying = enumType
	} else if sym.decl.Underlying == nil {
		if !sym.attrs.opaquePresent {
			a.reporter.Report(report.NewError(
				sym.decl.Name.Pos, report.MissingTypeBody,
				"type `%s` requires a body", sym.decl.Name.Text,
			).WithHelp("write `type %s = T`, `type %s T`, `type %s struct { ... }`, `type %s enum { ... }`, or annotate an external type with `@opaque`",
				sym.decl.Name.Text, sym.decl.Name.Text, sym.decl.Name.Text, sym.decl.Name.Text))
			sym.state = typeFailed
			return nil
		}
		// @opaque 外部类型：保持无底层类型，不参与构造。
		if sym.nominal == nil {
			sym.nominal = a.typeCtx.Nominal(types.NominalKey{PackagePath: a.packagePath, Name: sym.hir.Name})
		}
		info := a.typeCtx.NominalInfo(sym.nominal)
		info.MustUse = sym.attrs.mustUse
		if sym.attrs.opaqueValid {
			info.Opaque = true
			sym.hir.Opaque = true
		}
		a.typeCtx.SetNominalInfo(sym.nominal, info)
		sym.resolved = sym.nominal
		sym.hir.Type = sym.nominal
		sym.hir.Aliased = false
		sym.state = typeDone
		return sym.nominal
	} else {
		underlying = a.resolveTypeExprAt(sym.decl.Underlying, typePosForbidden)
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
		sym.nominal = a.typeCtx.Nominal(types.NominalKey{PackagePath: a.packagePath, Name: sym.hir.Name})
	}
	a.typeCtx.SetNominalUnderlying(sym.nominal, underlying)
	info := a.typeCtx.NominalInfo(sym.nominal)
	info.MustUse = sym.attrs.mustUse
	if sym.attrs.reprC {
		info.ReprC = true
		sym.hir.ReprC = true
		a.validateReprCStructFields(sym, sym.decl, underlying)
	}
	a.typeCtx.SetNominalInfo(sym.nominal, info)
	sym.resolved = sym.nominal
	sym.hir.Type = sym.nominal
	sym.hir.Aliased = false
	sym.state = typeDone
	return sym.nominal
}

func (a *Analyzer) reportReferenceEscape(pos reader.Position, format string, args ...any) {
	a.reporter.Report(report.NewError(pos, report.ReferenceEscape, format, args...).
		WithHelp("references are only valid in local bindings, parameters, function type parameters, temporaries, and call arguments; use an owned value or arena handle instead"))
}

// typeContainsForbiddenRef 报告类型中是否包含不允许存入聚合/跨边界的引用类型。
// 函数类型的参数位置允许引用（E1），因此不把函数类型参数中的引用视为禁止项。
func typeContainsForbiddenRef(t types.Type) bool {
	return typeContainsRefImpl(t, false, make(map[types.Type]bool))
}

func typeContainsRefImpl(t types.Type, includeFunctionParams bool, visiting map[types.Type]bool) bool {
	if t == nil || visiting[t] {
		return false
	}
	visiting[t] = true
	defer delete(visiting, t)
	switch t := t.(type) {
	case *types.Ref:
		return true
	case *types.Nominal:
		for _, arg := range t.TypeArgs {
			if typeContainsRefImpl(arg, includeFunctionParams, visiting) {
				return true
			}
		}
		if t.Underlying != nil && typeContainsRefImpl(t.Underlying, includeFunctionParams, visiting) {
			return true
		}
		return false
	case *types.Struct:
		for _, field := range t.Fields {
			if typeContainsRefImpl(field.Type, includeFunctionParams, visiting) {
				return true
			}
		}
		return false
	case *types.Enum:
		for _, variant := range t.Variants {
			if variant.Type != nil && typeContainsRefImpl(variant.Type, includeFunctionParams, visiting) {
				return true
			}
		}
		return false
	case *types.Tuple:
		for _, elem := range t.Elems {
			if typeContainsRefImpl(elem, includeFunctionParams, visiting) {
				return true
			}
		}
		return false
	case *types.Array:
		return typeContainsRefImpl(t.Elem, includeFunctionParams, visiting)
	case *types.Function:
		if includeFunctionParams {
			for _, param := range t.Params {
				if typeContainsRefImpl(param, includeFunctionParams, visiting) {
					return true
				}
			}
			return typeContainsRefImpl(t.Result, includeFunctionParams, visiting)
		}
		return false
	default:
		return false
	}
}
