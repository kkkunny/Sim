package analyze

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

func (a *Analyzer) finishScope(scope *localScope) {
	for _, b := range scope.order {
		if !b.exempt && !b.local.Used {
			a.reporter.Report(report.NewError(
				b.local.Pos, report.UnusedLocal,
				"local variable `%s` is never used", b.local.Name,
			).WithHelp("remove this binding or use its value"))
		}
	}
}

func (a *Analyzer) analyzeLet(stmt *ast.LetStmt, scope *localScope) hir.Stmt {
	mark := a.reporter.Mark()
	discard := stmt.Name.Text == "_"

	var declared types.Type
	hasAnnotation := stmt.Type != nil
	if hasAnnotation {
		declared = a.resolveTypeExprAt(stmt.Type, typePosLocal)
		if declared != nil && types.Equal(declared, types.UnitType) {
			a.reporter.Report(report.NewError(
				stmt.Type.Position(), report.UnitNotReturnType,
				"unit is only allowed as a function return type",
			).WithHelp("remove the `unit` annotation; local bindings must have a value type"))
			if !discard {
				a.bindErroredLocal(scope, stmt)
			}
			return nil
		}
		if declared != nil && !a.checkRuntimeType(stmt.Type.Position(), declared, "a runtime local binding") {
			if !discard {
				a.bindErroredLocal(scope, stmt)
			}
			return nil
		}
	}

	var init hir.Expr
	var initType types.Type
	if stmt.Value != nil {
		expected := expectation{typ: declared}
		if hasAnnotation && declared != nil {
			expected.pos = stmt.Type.Position()
			expected.reason = fmt.Sprintf("`%s` is declared with type `%s` here", stmt.Name.Text, declared)
		}
		init, initType = a.analyzeExprWith(stmt.Value, expected)
	}

	if discard {
		if hasAnnotation && declared == nil {
			return nil
		}
		if stmt.Value == nil {
			if !hasAnnotation {
				a.reporter.Report(report.NewError(
					stmt.Name.Pos, report.MissingLetTypeOrValue,
					"let binding `_` requires an initializer",
				).WithHelp("write `let _ = value` to discard a value"))
				return nil
			}
			if !types.HasZero(declared) {
				a.reporter.Report(report.NewError(
					stmt.Type.Position(), report.MissingZeroValue,
					"type `%s` has no zero value; provide an initializer", declared,
				).WithHelp("initialize the discard binding explicitly, for example `let _: %s = ...`", declared))
				return nil
			}
			init = a.zeroExpr(declared, stmt.Name.Pos)
			return &hir.DiscardStmt{Value: init, Type: declared, Pos: stmt.Position()}
		}
		if init == nil || initType == nil {
			return nil
		}
		return &hir.DiscardStmt{Value: init, Type: initType, Pos: stmt.Position()}
	}

	if hasAnnotation && declared == nil {
		a.bindErroredLocal(scope, stmt)
		return nil
	}
	if !hasAnnotation {
		if initType == nil {
			a.bindErroredLocal(scope, stmt)
			return nil
		}
		if types.Equal(initType, types.UnitType) {
			a.reporter.Report(report.NewError(
				stmt.Value.Position(), report.UnitNotStorable,
				"unit value cannot be stored in a local binding",
			).WithHelp("unit is the result of statements such as assignments; store an expression with a value instead"))
			a.bindErroredLocal(scope, stmt)
			return nil
		}
		declared = initType
	}
	if stmt.Value == nil {
		if !types.HasZero(declared) {
			a.reporter.Report(report.NewError(
				stmt.Type.Position(), report.MissingZeroValue,
				"type `%s` has no zero value; provide an initializer", declared,
			).WithHelp("initialize the binding explicitly, for example `let %s: %s = ...`", stmt.Name.Text, declared))
			a.bindErroredLocal(scope, stmt)
			return nil
		}
		init = a.zeroExpr(declared, stmt.Name.Pos)
	}

	local := &hir.Local{
		Name:    stmt.Name.Text,
		Pos:     stmt.Name.Pos,
		Type:    declared,
		Mutable: stmt.Mut,
	}
	if existing, exists := scope.bindings[local.Name]; exists {
		diag := report.NewError(
			stmt.Name.Pos, report.DuplicateLocal,
			"local variable `%s` is already defined in this scope", local.Name,
		)
		if existing.local.Pos.Source != nil {
			diag.WithLabel(existing.local.Pos, "first declaration is here")
		}
		a.reporter.Report(diag)
		existing.exempt = true
		return nil
	}

	b := &binding{local: local, owner: a.currentFunction, exempt: mark.Changed()}
	scope.bindings[local.Name] = b
	scope.order = append(scope.order, b)
	return &hir.LetStmt{Local: local, Init: init, Pos: stmt.Position()}
}

// bindErroredLocal 为初始化失败的绑定保留占位，避免后续引用产生级联错误
func (a *Analyzer) bindErroredLocal(scope *localScope, stmt *ast.LetStmt) {
	name := stmt.Name.Text
	if _, exists := scope.bindings[name]; exists {
		return
	}
	b := &binding{
		local: &hir.Local{
			Name:    name,
			Pos:     stmt.Name.Pos,
			Mutable: stmt.Mut,
		},
		owner:  a.currentFunction,
		exempt: true,
	}
	scope.bindings[name] = b
	scope.order = append(scope.order, b)
}

func (a *Analyzer) zeroExpr(t types.Type, pos reader.Position) hir.Expr {
	if n, ok := t.(*types.Nominal); ok {
		if st, ok := n.Underlying.(*types.Struct); ok {
			fields := make([]hir.Expr, len(st.Fields))
			for i, field := range st.Fields {
				fields[i] = a.zeroExpr(field.Type, pos)
			}
			return &hir.StructLit{Pos: pos, Fields: fields, Type: t}
		}
		if en, ok := n.Underlying.(*types.Enum); ok {
			return a.enumZeroExpr(t, en, pos)
		}
		return a.zeroExpr(n.Underlying, pos)
	}
	switch t := t.(type) {
	case *types.Struct:
		fields := make([]hir.Expr, len(t.Fields))
		for i, field := range t.Fields {
			fields[i] = a.zeroExpr(field.Type, pos)
		}
		return &hir.StructLit{Pos: pos, Fields: fields, Type: t}
	case *types.Enum:
		return a.enumZeroExpr(t, t, pos)
	case *types.Array:
		elems := make([]hir.Expr, t.Length)
		for i := range elems {
			elems[i] = a.zeroExpr(t.Elem, pos)
		}
		return &hir.ArrayLit{Pos: pos, Elems: elems, Type: t}
	case *types.Tuple:
		elems := make([]hir.Expr, len(t.Elems))
		for i, elem := range t.Elems {
			elems[i] = a.zeroExpr(elem, pos)
		}
		return &hir.TupleLit{Pos: pos, Elems: elems, Type: t}
	case *types.Function:
		return a.zeroFunctionExpr(t, pos)
	case types.Bool:
		return &hir.BoolLit{Pos: pos, Value: false}
	case types.Int:
		return &hir.IntLit{Pos: pos, Type: t, Value: 0}
	case types.Float:
		return &hir.FloatLit{Pos: pos, Type: t, Value: 0}
	case types.Str:
		return &hir.StrLit{Pos: pos, Type: t, Value: ""}
	default:
		panic("zero value requested for a type without a zero value")
	}
}

// zeroFunctionExpr 为函数类型生成一个隐藏占位函数，调用时忽略参数并返回结果类型的零值。
func (a *Analyzer) zeroFunctionExpr(t *types.Function, pos reader.Position) hir.Expr {
	validationOnly := a.isValidationOnlyFunction(a.currentFunction)
	placeholder, ok := a.zeroFunctions[t]
	if validationOnly {
		// 验证期产生的零值辅助不进入零值缓存或代码生成，避免后续真实代码复用未登记函数。
		ok = false
	}
	if !ok {
		params := make([]*hir.Param, len(t.Params))
		for i, paramType := range t.Params {
			params[i] = &hir.Param{
				Local: &hir.Local{
					Name: fmt.Sprintf("$arg%d", i),
					Pos:  pos,
					Type: paramType,
				},
				Pos: pos,
			}
		}
		name := fmt.Sprintf("$zero$%d", a.hiddenCounter)
		a.hiddenCounter++
		unitResult := types.Equal(t.Result, types.UnitType)
		placeholder = &hir.Function{
			Name:           name,
			NamePos:        pos,
			PackagePath:    a.packagePath,
			ExplicitResult: !unitResult,
			Params:         params,
			Result:         t.Result,
			Pos:            pos,
			HiddenEnv:      true,
		}
		if validationOnly {
			a.registerValidationOnlyFunction(placeholder)
		} else {
			a.zeroFunctions[t] = placeholder
			a.registerHiddenFunction(placeholder)
			a.symbols.AddFunction(placeholder)
		}
		if unitResult {
			placeholder.Body = &hir.Block{Pos: pos, Type: types.UnitType, Stmts: []hir.Stmt{}}
		} else {
			placeholder.Body = &hir.Block{
				Pos:  pos,
				Type: t.Result,
				Stmts: []hir.Stmt{
					&hir.ReturnStmt{Value: a.zeroExpr(t.Result, pos), Pos: pos},
				},
			}
		}
	}
	return &hir.FunctionValueExpr{Pos: pos, Target: placeholder.Key(), Type: t}
}

func (a *Analyzer) enumZeroExpr(t types.Type, en *types.Enum, pos reader.Position) hir.Expr {
	var payload hir.Expr
	if first := en.Variants[0]; first.Type != nil {
		payload = a.zeroExpr(first.Type, pos)
	}
	return &hir.EnumLit{Pos: pos, Type: t, VariantIndex: 0, Payload: payload}
}

func (a *Analyzer) analyzeAssignTarget(expr ast.Expr) (hir.Expr, types.Type) {
	for {
		group, ok := expr.(*ast.GroupExpr)
		if !ok {
			break
		}
		expr = group.Value
	}
	mark := a.reporter.Mark()
	target, typ, root, ok := a.analyzePlace(expr)
	if !ok {
		if !mark.Changed() {
			a.reporter.Report(report.NewError(
				expr.Position(), report.InvalidAssignmentTarget,
				"left side of assignment is not assignable",
			).WithHelp("only local variables and their fields can be assigned to"))
		}
		return nil, nil
	}
	_ = root
	a.checkAssignmentMutability(expr, target)
	return target, typ
}

func (a *Analyzer) checkAssignmentMutability(targetExpr ast.Expr, target hir.Expr) {
	if target == nil {
		return
	}
	info := a.placeMutability(target)
	if info.mutable {
		return
	}
	pos := targetExpr.Position()
	switch {
	case info.rootImmutable && info.root != nil:
		diag := report.NewError(
			pos, report.ImmutableAssignment,
			"cannot assign to immutable variable `%s`", info.root.Name,
		)
		if info.root.Pos.Source != nil {
			diag.WithLabel(info.root.Pos, "`%s` is declared immutable here", info.root.Name)
			insertPos := reader.Position{Source: info.root.Pos.Source, Begin: info.root.Pos.Begin, End: info.root.Pos.Begin}
			diag.WithFix(insertPos, "mut ", "declare `%s` as mutable with `mut`", info.root.Name)
		}
		a.reporter.Report(diag)
	case info.rootImmutable && info.rootGlobal != nil:
		diag := report.NewError(
			pos, report.ImmutableAssignment,
			"cannot assign to immutable global variable `%s`", info.rootGlobal.Name,
		)
		if info.rootGlobal.NamePos.Source != nil {
			diag.WithLabel(info.rootGlobal.NamePos, "`%s` is declared immutable here", info.rootGlobal.Name)
			insertPos := reader.Position{
				Source: info.rootGlobal.NamePos.Source,
				Begin:  info.rootGlobal.NamePos.Begin,
				End:    info.rootGlobal.NamePos.Begin,
			}
			diag.WithFix(insertPos, "mut ", "declare `%s` as mutable with `mut`", info.rootGlobal.Name)
		}
		a.reporter.Report(diag)
	case info.immutableField != nil:
		field := info.immutableField
		diag := report.NewError(
			pos, report.ImmutableFieldAssignment,
			"cannot assign to immutable field `%s`", field.name,
		)
		if field.pos.Source != nil {
			diag.WithLabel(field.pos, "field `%s` is declared immutable here", field.name)
			insertPos := reader.Position{Source: field.pos.Source, Begin: field.pos.Begin, End: field.pos.Begin}
			diag.WithFix(insertPos, "mut ", "declare field `%s` as mutable with `mut`", field.name)
		}
		a.reporter.Report(diag)
	case info.sharedRef:
		a.reporter.Report(report.NewError(
			pos, report.ImmutableFieldAssignment,
			"cannot assign through a shared reference",
		).WithHelp("use a `&mut` reference or a mutable binding"))
	default:
		a.reporter.Report(report.NewError(
			pos, report.ImmutableAssignment,
			"cannot assign to this place",
		).WithHelp("assign to a mutable binding or a mutable field"))
	}
}
