package analyze

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
)

func arrayCategory(expr ast.Expr) int {
	switch e := expr.(type) {
	case *ast.IntegerLit:
		return 1
	case *ast.CharLit:
		return 2
	case *ast.FloatLit:
		return 3
	case *ast.BoolLit:
		return 4
	case *ast.StringLit:
		return 5
	case *ast.GroupExpr:
		return arrayCategory(e.Value)
	case *ast.UnaryExpr:
		if e.Op.Kind == token.Minus || e.Op.Kind == token.Plus {
			return arrayCategory(e.Operand)
		}
	case *ast.BinaryExpr:
		if isLiteralOnlyNumericExpr(e) {
			if containsFloatLiteral(e) {
				return 3
			}
			return 1
		}
	}
	return 0
}

func containsFloatLiteral(expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.FloatLit:
		return true
	case *ast.GroupExpr:
		return containsFloatLiteral(e.Value)
	case *ast.UnaryExpr:
		return containsFloatLiteral(e.Operand)
	case *ast.BinaryExpr:
		return containsFloatLiteral(e.Left) || containsFloatLiteral(e.Right)
	default:
		return false
	}
}

func isArrayLiteralLike(expr ast.Expr) bool {
	return arrayCategory(expr) != 0
}

func defaultLiteralArrayElemType(elems []ast.Expr) types.Type {
	firstCat := arrayCategory(elems[0])
	hasFloat := false
	allNumeric := true
	for _, elem := range elems {
		cat := arrayCategory(elem)
		if cat == 3 {
			hasFloat = true
		}
		if cat != 1 && cat != 3 {
			allNumeric = false
		}
	}
	if allNumeric {
		if hasFloat {
			return types.F64
		}
		return types.I64
	}
	same := true
	for _, elem := range elems[1:] {
		if arrayCategory(elem) != firstCat {
			same = false
			break
		}
	}
	if same {
		switch firstCat {
		case 1:
			return types.I64
		case 2:
			return types.I32
		case 3:
			return types.F64
		case 4:
			return types.BoolType
		case 5:
			return types.StrType
		}
	}
	switch firstCat {
	case 1:
		return types.I64
	case 2:
		return types.I32
	case 3:
		return types.F64
	case 4:
		return types.BoolType
	case 5:
		return types.StrType
	}
	return types.I64
}

func (a *Analyzer) analyzeArrayLit(expr *ast.ArrayLit, expected expectation) (hir.Expr, types.Type) {
	expectedArray, _ := expected.typ.(*types.Array)
	if expectedArray != nil && expectedArray.Length != uint64(len(expr.Elems)) {
		diag := report.NewError(
			expr.Position(), report.TypeMismatch,
			"array literal has %d element(s), but expected type `%s` requires %d",
			len(expr.Elems), expectedArray, expectedArray.Length,
		).WithHelp("adjust the literal to contain exactly %d element(s), or change the array type", expectedArray.Length)
		if expected.pos.Source != nil && expected.reason != "" {
			diag.WithLabel(expected.pos, "%s", expected.reason)
		}
		a.reporter.Report(diag)
		return nil, nil
	}
	if expectedArray == nil && len(expr.Elems) == 0 {
		a.reporter.Report(report.NewError(
			expr.Position(), report.TypeMismatch,
			"cannot infer the element type of an empty array literal",
		).WithHelp("annotate the binding with an array type, for example `let x: [N]i32 = []`"))
		return nil, nil
	}

	var elemType types.Type
	candidateIdx := -1
	var candidateValue hir.Expr
	if expectedArray != nil {
		elemType = expectedArray.Elem
	} else {
		allLiteral := true
		for _, elem := range expr.Elems {
			if !isArrayLiteralLike(elem) {
				allLiteral = false
				break
			}
		}
		if allLiteral {
			elemType = defaultLiteralArrayElemType(expr.Elems)
		} else {
			for i, elem := range expr.Elems {
				if !isArrayLiteralLike(elem) {
					candidateIdx = i
					break
				}
			}
			var t types.Type
			candidateValue, t = a.analyzeExpr(expr.Elems[candidateIdx], nil)
			if candidateValue == nil || t == nil {
				return nil, nil
			}
			elemType = t
		}
	}
	if types.Equal(elemType, types.UnitType) {
		a.reporter.Report(report.NewError(
			expr.Position(), report.UnitNotReturnType,
			"array element cannot have type `unit`",
		).WithHelp("array elements must have a storable value type"))
		return nil, nil
	}

	values := make([]hir.Expr, len(expr.Elems))
	for i, elemExpr := range expr.Elems {
		if i == candidateIdx {
			values[i] = candidateValue
			continue
		}
		mark := a.reporter.Mark()
		elemExpected := expectation{typ: elemType}
		if expected.pos.Source != nil {
			elemExpected.pos = expected.pos
			elemExpected.reason = expected.reason
		}
		value, valueType := a.analyzeExprWith(elemExpr, elemExpected)
		if value == nil || valueType == nil {
			return nil, nil
		}
		if !types.Equal(valueType, elemType) {
			if !mark.Changed() {
				a.reportTypeMismatch(elemExpr.Position(), expectation{typ: elemType}, valueType)
			}
			return nil, nil
		}
		values[i] = value
	}
	if typeContainsForbiddenRef(elemType) {
		a.reportReferenceEscape(expr.Elems[0].Position(), "reference type is not allowed in array elements")
		return nil, nil
	}
	for i, value := range values {
		if a.isRestrictedExpr(value) {
			a.reportRestrictedEscape(expr.Elems[i].Position(), "be stored in an array")
			return nil, nil
		}
	}
	if expectedArray != nil {
		return &hir.ArrayLit{Pos: expr.Position(), Elems: values, Type: expectedArray}, expectedArray
	}
	arrType := types.NewArray(uint64(len(values)), elemType)
	return &hir.ArrayLit{Pos: expr.Position(), Elems: values, Type: arrType}, arrType
}

func (a *Analyzer) analyzeIndex(expr *ast.IndexExpr) (hir.Expr, types.Type) {
	base, baseType := a.analyzeExpr(expr.Base, nil)
	if base == nil || baseType == nil {
		return nil, nil
	}
	if arrayType, ok := baseType.(*types.Array); ok {
		idx, typ := a.analyzeArrayIndex(base, arrayType, expr.Index, expr.Position())
		if idx == nil {
			return nil, nil
		}
		return idx, typ
	}
	tupleType, ok := baseType.(*types.Tuple)
	if !ok {
		return a.analyzeIndexTrait(expr, base, baseType)
	}
	idx, typ := a.analyzeTupleIndex(base, tupleType, expr.Index, expr.Position())
	if idx == nil {
		return nil, nil
	}
	return idx, typ
}

func (a *Analyzer) analyzeArrayIndex(base hir.Expr, arrayType *types.Array, indexExpr ast.Expr, pos reader.Position) (*hir.IndexExpr, types.Type) {
	var index hir.Expr
	var indexType types.Type
	if isLiteralOnlyNumericExpr(indexExpr) {
		index, indexType = a.analyzeExprWith(indexExpr, expectation{typ: types.Usize})
	} else {
		index, indexType = a.analyzeExpr(indexExpr, nil)
	}
	if index == nil || indexType == nil {
		return nil, nil
	}
	if !types.Equal(indexType, types.Usize) {
		diag := report.NewError(
			indexExpr.Position(), report.IndexTypeMismatch,
			"array index must have type `usize`, found `%s`", indexType,
		)
		if help := typeMismatchHelp(types.Usize, indexType); help != "" {
			diag.WithHelp("%s", help)
		}
		a.reporter.Report(diag)
		return nil, nil
	}
	return &hir.IndexExpr{
		Pos:      pos,
		Base:     base,
		BaseType: arrayType,
		Index:    index,
		Type:     arrayType.Elem,
	}, arrayType.Elem
}

func (a *Analyzer) analyzeTupleIndex(base hir.Expr, tupleType *types.Tuple, indexExpr ast.Expr, pos reader.Position) (*hir.IndexExpr, types.Type) {
	lit, ok := indexExpr.(*ast.IntegerLit)
	if !ok {
		a.reporter.Report(report.NewError(
			indexExpr.Position(), report.InvalidIndex,
			"tuple index must be a compile-time integer literal",
		).WithHelp("write the tuple element position as an integer literal such as `0`"))
		return nil, nil
	}
	index := lit.Value.Lit.Int
	if lit.Value.Lit.IntOverflow || index >= uint64(len(tupleType.Elems)) {
		diag := report.NewError(
			indexExpr.Position(), report.InvalidIndex,
			"tuple index `%s` is out of bounds for `%s`", lit.Value.Text, tupleType,
		)
		if len(tupleType.Elems) == 0 {
			diag.WithHelp("this tuple has no elements")
		} else {
			diag.WithHelp("valid tuple indices are `0` to `%d`", len(tupleType.Elems)-1)
		}
		a.reporter.Report(diag)
		return nil, nil
	}
	elemType := tupleType.Elems[index]
	return &hir.IndexExpr{
		Pos:        pos,
		Base:       base,
		BaseType:   tupleType,
		Type:       elemType,
		IsTuple:    true,
		TupleIndex: int(index),
	}, elemType
}

func (a *Analyzer) analyzeTuple(expr *ast.TupleLit, expected expectation) (hir.Expr, types.Type) {
	var expectedTuple *types.Tuple
	if expected.typ != nil {
		if t, ok := types.Underlying(expected.typ).(*types.Tuple); ok {
			expectedTuple = t
		}
	}
	if expectedTuple != nil && len(expectedTuple.Elems) != len(expr.Elems) {
		diag := report.NewError(
			expr.Position(), report.TypeMismatch,
			"expected tuple with %d element(s), found %d", len(expectedTuple.Elems), len(expr.Elems),
		)
		if expected.pos.Source != nil && expected.reason != "" {
			diag.WithLabel(expected.pos, "%s", expected.reason)
		}
		a.reporter.Report(diag)
		return nil, nil
	}
	elems := make([]hir.Expr, len(expr.Elems))
	elemTypes := make([]types.Type, len(expr.Elems))
	for i, elemExpr := range expr.Elems {
		elemExpected := expectation{}
		if expectedTuple != nil {
			elemExpected.typ = expectedTuple.Elems[i]
			if expected.pos.Source != nil {
				elemExpected.pos = expected.pos
				elemExpected.reason = expected.reason
			}
		}
		value, valueType := a.analyzeExprWith(elemExpr, elemExpected)
		if value == nil || valueType == nil {
			return nil, nil
		}
		elems[i] = value
		elemTypes[i] = valueType
	}
	for i, elemType := range elemTypes {
		if typeContainsForbiddenRef(elemType) {
			a.reportReferenceEscape(expr.Elems[i].Position(), "reference type is not allowed in tuple elements")
			return nil, nil
		}
		if a.isRestrictedExpr(elems[i]) {
			a.reportRestrictedEscape(expr.Elems[i].Position(), "be stored in a tuple")
			return nil, nil
		}
	}
	tupleType := types.NewTuple(elemTypes)
	return &hir.TupleLit{Pos: expr.Position(), Elems: elems, Type: tupleType}, tupleType
}

func (a *Analyzer) analyzeIndexTrait(expr *ast.IndexExpr, base hir.Expr, baseType types.Type) (hir.Expr, types.Type) {
	impl := a.findTraitImpl(a.builtinTrait("Index"), baseType)
	if impl == nil {
		a.reporter.Report(report.NewError(
			expr.Position(), report.InvalidIndex,
			"cannot index value of type `%s`", baseType,
		).WithHelp("implement trait `Index` for this type or index an array/tuple"))
		return nil, nil
	}
	method := impl.Methods["index"]
	if method == nil {
		a.reporter.Report(report.NewError(
			expr.Position(), report.InvalidIndex,
			"trait `Index` has no concrete `index` method for `%s`", baseType,
		))
		return nil, nil
	}
	var index hir.Expr
	var indexType types.Type
	if isLiteralOnlyNumericExpr(expr.Index) {
		index, indexType = a.analyzeExprWith(expr.Index, expectation{typ: types.Usize})
	} else {
		index, indexType = a.analyzeExpr(expr.Index, nil)
	}
	if index == nil || indexType == nil {
		return nil, nil
	}
	if !types.Equal(indexType, types.Usize) {
		a.reporter.Report(report.NewError(
			expr.Index.Position(), report.IndexTypeMismatch,
			"index must have type `usize`, found `%s`", indexType,
		))
		return nil, nil
	}
	recvArg, ok := a.adaptReceiver(expr.Position(), expr.Base, base, baseType, method)
	if !ok {
		return nil, nil
	}
	call := &hir.CallExpr{
		Pos: expr.Position(), Callee: method.Fn, CalleeType: functionTypeOf(method.Fn),
		Args: []hir.Expr{recvArg, index}, Type: method.Fn.Result,
	}
	return call, method.Fn.Result
}
