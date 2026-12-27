package analyze

import (
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/hir/types"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

type loopInfo struct {
	infinite  bool
	expected  types.Type
	hasBreak  bool
	breakType types.Type
}

type Analyzer struct {
	reporter        *report.Reporter
	scope           *localScope
	functions       map[string]*hir.Function
	consts          map[string]*constSymbol
	constsOrder     []*constSymbol
	typeSymbols     map[string]*typeSymbol
	typeOrder       []*typeSymbol
	packagePath     string
	projectPackages map[string]*packageExports
	imports         map[string]*packageExports
	globConsts      map[string]*hir.Const
	globTypes       map[string]types.Type
	globFunctions   map[string]*hir.Function
	constMode       bool
	currentFunction *hir.Function
	loops           []*loopInfo
}

func New(reporter *report.Reporter) *Analyzer {
	return &Analyzer{
		reporter:      reporter,
		functions:     make(map[string]*hir.Function),
		consts:        make(map[string]*constSymbol),
		typeSymbols:   make(map[string]*typeSymbol),
		imports:       make(map[string]*packageExports),
		globConsts:    make(map[string]*hir.Const),
		globTypes:     make(map[string]types.Type),
		globFunctions: make(map[string]*hir.Function),
	}
}

func (a *Analyzer) Analyze(file *ast.File) *hir.Package {
	pkg := &hir.Package{}
	defined := make(map[string]bool)
	hasMain := false
	type pendingFn struct {
		decl *ast.FnDecl
		fn   *hir.Function
	}
	pendingFns := make([]pendingFn, 0, len(file.Decls))
	a.typeSymbols = make(map[string]*typeSymbol)
	a.typeOrder = nil
	a.constsOrder = nil

	// 第一阶段：注册全部顶层名字并建立占位声明。
	for _, fileDecl := range file.Decls {
		switch decl := fileDecl.(type) {
		case *ast.FnDecl:
			name := decl.Name.Text
			if defined[name] {
				a.reporter.Error(decl.Name.Pos, report.DuplicateFunction,
					"function %q is already defined", name)
				continue
			}
			defined[name] = true
			if name == "main" && a.packagePath == "" {
				hasMain = true
			}
			fn := &hir.Function{
				Name:        name,
				NamePos:     decl.Name.Pos,
				PackagePath: a.packagePath,
				Pub:         decl.Pub,
				Result:      types.UnitType,
				Pos:         decl.Position(),
			}
			pkg.Functions = append(pkg.Functions, fn)
			a.functions[name] = fn
			pendingFns = append(pendingFns, pendingFn{decl: decl, fn: fn})
		case *ast.ConstDecl:
			name := decl.Name.Text
			if defined[name] {
				a.reporter.Error(decl.Name.Pos, report.DuplicateDeclaration,
					"top-level declaration %q is already defined", name)
				continue
			}
			defined[name] = true
			hirConst := &hir.Const{
				Name:    name,
				NamePos: decl.Name.Pos,
				Pos:     decl.Position(),
				Pub:     decl.Pub,
			}
			sym := &constSymbol{decl: decl, hir: hirConst}
			a.consts[name] = sym
			a.constsOrder = append(a.constsOrder, sym)
			pkg.Consts = append(pkg.Consts, hirConst)
		case *ast.TypeDecl:
			name := decl.Name.Text
			if defined[name] {
				a.reporter.Error(decl.Name.Pos, report.DuplicateDeclaration,
					"top-level declaration %q is already defined", name)
				continue
			}
			defined[name] = true
			hirDecl := &hir.TypeDecl{
				Name:    name,
				NamePos: decl.Name.Pos,
				Pos:     decl.Position(),
				Pub:     decl.Pub,
				Aliased: decl.Assign.Kind == token.Assign,
			}
			sym := &typeSymbol{decl: decl, hir: hirDecl}
			if !hirDecl.Aliased {
				sym.nominal = &types.Nominal{Name: name}
				sym.resolved = sym.nominal
				hirDecl.Type = sym.nominal
			}
			a.typeSymbols[name] = sym
			a.typeOrder = append(a.typeOrder, sym)
			pkg.Types = append(pkg.Types, hirDecl)
		}
	}

	// 处理 use 导入。
	for _, fileDecl := range file.Decls {
		if use, ok := fileDecl.(*ast.UseDecl); ok {
			a.processUse(use, defined)
		}
	}

	// 阶段二：解析所有类型声明（按需递归解析依赖）。
	for _, sym := range a.typeOrder {
		a.resolveTypeSymbol(sym, sym.decl.Name.Pos)
	}

	// 阶段三：解析函数签名与常量类型标注。
	for _, item := range pendingFns {
		decl := item.decl
		fn := item.fn
		if decl.Result != nil {
			if resultType := a.resolveTypeExpr(decl.Result); resultType != nil {
				fn.Result = resultType
			} else {
				fn.Result = nil
			}
		}
		seenParams := make(map[string]bool, len(decl.Params))
		for _, param := range decl.Params {
			paramType := a.resolveTypeExpr(param.Type)
			if paramType == nil {
				continue
			}
			if types.Equal(paramType, types.UnitType) {
				a.reporter.Error(param.Type.Position(), report.UnitNotReturnType,
					"unit is only allowed as a function return type")
				continue
			}
			if seenParams[param.Name.Text] {
				a.reporter.Error(param.Name.Pos, report.DuplicateParameter,
					"parameter %q is already defined", param.Name.Text)
				continue
			}
			seenParams[param.Name.Text] = true
			fn.Params = append(fn.Params, &hir.Param{
				Local: &hir.Local{
					Name:    param.Name.Text,
					Pos:     param.Name.Pos,
					Type:    paramType,
					Mutable: param.Mut,
				},
				Pos: param.Position(),
			})
		}
		if a.packagePath == "" && fn.Name == "main" && (len(decl.Params) != 0 || (decl.Result != nil && fn.Result != nil && !types.Equal(fn.Result, types.UnitType))) {
			a.reporter.Error(decl.Name.Pos, report.InvalidMainSignature,
				"main must have signature fn main()")
		}
	}

	for _, sym := range a.constsOrder {
		if !sym.typeResolved {
			a.resolveConstType(sym)
		}
	}

	if !hasMain && a.packagePath == "" {
		a.reporter.Error(file.EOF.Pos, report.MissingMain, "program has no 'main' function")
	}

	for _, sym := range a.constsOrder {
		if sym.state == constUnvisited {
			a.resolveConst(sym)
		}
	}

	for _, item := range pendingFns {
		item.fn.Body = a.analyzeFunctionBody(item.decl, item.fn)
	}
	return pkg
}

func (a *Analyzer) analyzeFunctionBody(decl *ast.FnDecl, fn *hir.Function) *hir.Block {
	scope := newLocalScope(nil)
	prevFn := a.currentFunction
	a.currentFunction = fn
	defer func() { a.currentFunction = prevFn }()
	for _, param := range fn.Params {
		scope.bindings[param.Local.Name] = &binding{local: param.Local, exempt: true}
		scope.order = append(scope.order, scope.bindings[param.Local.Name])
	}
	prevLoops := a.loops
	a.loops = nil
	defer func() { a.loops = prevLoops }()
	errorsBefore := len(a.reporter.Diagnostics())
	var expected types.Type
	if fn.Result != nil {
		expected = fn.Result
	}
	body := a.analyzeBlock(decl.Body, scope, expected)
	if fn.Result != nil && body.Type != nil && !types.Equal(body.Type, fn.Result) &&
		!types.IsNever(body.Type) && len(a.reporter.Diagnostics()) == errorsBefore {
		a.reporter.Error(tailPosition(decl.Body), report.ReturnTypeMismatch,
			"function %q returns %s, but its body has type %s", fn.Name, fn.Result, body.Type)
	}
	return body
}

func tailPosition(block *ast.Block) reader.Position {
	if len(block.Stmts) == 0 {
		return block.Position()
	}
	last := block.Stmts[len(block.Stmts)-1]
	switch s := last.(type) {
	case *ast.ExprStmt:
		return s.Position()
	case *ast.BlockStmt:
		return s.Block.Position()
	default:
		return last.Position()
	}
}

func (a *Analyzer) analyzeBlock(block *ast.Block, scope *localScope, expected types.Type) *hir.Block {
	prev := a.scope
	a.scope = scope
	defer func() { a.scope = prev }()

	result := &hir.Block{Pos: block.Position(), Type: types.UnitType, Stmts: []hir.Stmt{}}
	terminated := false
	for i, stmt := range block.Stmts {
		var tailExpected types.Type
		if i == len(block.Stmts)-1 && !terminated {
			tailExpected = expected
		}
		switch s := stmt.(type) {
		case *ast.BlockStmt:
			childScope := newLocalScope(scope)
			nested := a.analyzeBlock(s.Block, childScope, tailExpected)
			result.Stmts = append(result.Stmts, &hir.BlockStmt{
				Block: nested,
			})
			if nested.Type != nil {
				result.Type = nested.Type
				if types.IsNever(nested.Type) {
					terminated = true
				}
			} else {
				result.Type = nil
			}
		case *ast.LetStmt:
			if let := a.analyzeLet(s, scope); let != nil {
				result.Stmts = append(result.Stmts, let)
			}
			result.Type = types.UnitType
		case *ast.ReturnStmt:
			if ret := a.analyzeReturn(s); ret != nil {
				result.Stmts = append(result.Stmts, ret)
			}
			result.Type = types.NeverType
			terminated = true
		case *ast.BreakStmt:
			if brk := a.analyzeBreak(s); brk != nil {
				result.Stmts = append(result.Stmts, brk)
			}
			result.Type = types.NeverType
			terminated = true
		case *ast.ContinueStmt:
			if len(a.loops) == 0 {
				a.reporter.Error(s.Continue.Pos, report.ContinueOutsideLoop,
					"continue is only allowed inside a loop")
			} else {
				result.Stmts = append(result.Stmts, &hir.ContinueStmt{Pos: s.Position()})
			}
			result.Type = types.NeverType
			terminated = true
		case *ast.ExprStmt:
			value, typ := a.analyzeExpr(s.Value, tailExpected)
			if value != nil {
				result.Stmts = append(result.Stmts, &hir.ExprStmt{Value: value, Pos: s.Position()})
			}
			result.Type = typ
			if types.IsNever(typ) {
				terminated = true
			}
		}
	}
	if terminated {
		result.Type = types.NeverType
	}
	a.finishScope(scope)
	return result
}

func (a *Analyzer) analyzeReturn(stmt *ast.ReturnStmt) *hir.ReturnStmt {
	fn := a.currentFunction
	if fn == nil || fn.Result == nil {
		return nil
	}
	var value hir.Expr
	if stmt.Value == nil {
		if !types.Equal(fn.Result, types.UnitType) {
			a.reporter.Error(stmt.Return.Pos, report.ReturnTypeMismatch,
				"return without a value in function returning %s", fn.Result)
		}
	} else {
		value, _ = a.analyzeExpr(stmt.Value, fn.Result)
	}
	return &hir.ReturnStmt{Value: value, Pos: stmt.Position()}
}

func (a *Analyzer) finishScope(scope *localScope) {
	for _, b := range scope.order {
		if !b.exempt && !b.local.Used {
			a.reporter.Error(b.local.Pos, report.UnusedLocal,
				"local variable %q is never used", b.local.Name)
		}
	}
}

func (a *Analyzer) analyzeLet(stmt *ast.LetStmt, scope *localScope) *hir.LetStmt {
	errorCount := len(a.reporter.Diagnostics())

	var declared types.Type
	hasAnnotation := stmt.Type != nil
	if hasAnnotation {
		declared = a.resolveTypeExpr(stmt.Type)
		if declared != nil && types.Equal(declared, types.UnitType) {
			a.reporter.Error(stmt.Type.Position(), report.UnitNotReturnType,
				"unit is only allowed as a function return type")
			return nil
		}
	}

	var init hir.Expr
	var initType types.Type
	if stmt.Value != nil {
		init, initType = a.analyzeExpr(stmt.Value, declared)
	}

	if hasAnnotation && declared == nil {
		return nil
	}
	if !hasAnnotation {
		if initType == nil {
			return nil
		}
		if types.Equal(initType, types.UnitType) {
			a.reporter.Error(stmt.Value.Position(), report.UnitNotStorable,
				"unit value cannot be stored in a local binding")
			return nil
		}
		declared = initType
	}
	if stmt.Value == nil {
		if !types.HasZero(declared) {
			a.reporter.Error(stmt.Type.Position(), report.MissingZeroValue,
				"type %s has no zero value; provide an initializer", declared)
			return nil
		}
		init = zeroExpr(declared, stmt.Name.Pos)
	}

	local := &hir.Local{
		Name:    stmt.Name.Text,
		Pos:     stmt.Name.Pos,
		Type:    declared,
		Mutable: stmt.Mut,
	}
	if existing, exists := scope.bindings[local.Name]; exists {
		a.reporter.Error(stmt.Name.Pos, report.DuplicateLocal,
			"local variable %q is already defined in this scope", local.Name)
		existing.exempt = true
		return nil
	}

	b := &binding{local: local, exempt: len(a.reporter.Diagnostics()) > errorCount}
	scope.bindings[local.Name] = b
	scope.order = append(scope.order, b)
	return &hir.LetStmt{Local: local, Init: init, Pos: stmt.Position()}
}

func zeroExpr(t types.Type, pos reader.Position) hir.Expr {
	if n, ok := t.(*types.Nominal); ok {
		return zeroExpr(n.Underlying, pos)
	}
	switch t := t.(type) {
	case *types.Array:
		elems := make([]hir.Expr, t.Length)
		for i := range elems {
			elems[i] = zeroExpr(t.Elem, pos)
		}
		return &hir.ArrayLit{Pos: pos, Elems: elems, Type: t}
	case *types.Tuple:
		elems := make([]hir.Expr, len(t.Elems))
		for i, elem := range t.Elems {
			elems[i] = zeroExpr(elem, pos)
		}
		return &hir.TupleLit{Pos: pos, Elems: elems, Type: t}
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

func (a *Analyzer) analyzeExpr(expr ast.Expr, expected types.Type) (hir.Expr, types.Type) {
	var result hir.Expr
	var actual types.Type
	errorsBefore := len(a.reporter.Diagnostics())
	if a.constMode {
		switch expr.(type) {
		case *ast.IntegerLit, *ast.FloatLit, *ast.CharLit, *ast.StringLit, *ast.BoolLit,
			*ast.IdentExpr, *ast.UnaryExpr, *ast.BinaryExpr, *ast.GroupExpr:
		default:
			a.reporter.Error(expr.Position(), report.ConstEvalError,
				"expression cannot be evaluated at compile time")
			return nil, nil
		}
	}

	switch e := expr.(type) {
	case *ast.IntegerLit:
		if floatType, ok := expected.(types.Float); ok {
			mag, err := parseIntegerLiteralText(e.Value.Text)
			if err != nil {
				a.reporter.Error(e.Value.Pos, report.IntegerLiteralOutOfRange,
					"integer literal %q does not fit in %s", e.Value.Text, floatType)
			}
			result = &hir.FloatLit{Pos: e.Position(), Type: floatType, Value: float64(mag)}
			actual = floatType
			break
		}
		target := types.I64
		if intType, ok := expected.(types.Int); ok {
			target = intType
		}
		value, ok := integerLiteralValue(e.Value.Text, target)
		if !ok {
			a.reporter.Error(e.Value.Pos, report.IntegerLiteralOutOfRange,
				"integer literal %q does not fit in %s", e.Value.Text, target)
		}
		result = &hir.IntLit{Pos: e.Position(), Type: target, Value: value}
		actual = target
	case *ast.FloatLit:
		target := types.F64
		if floatType, ok := expected.(types.Float); ok {
			target = floatType
		}
		cleaned := make([]byte, 0, len(e.Value.Text))
		for i := 0; i < len(e.Value.Text); i++ {
			if e.Value.Text[i] != '_' {
				cleaned = append(cleaned, e.Value.Text[i])
			}
		}
		value, err := strconv.ParseFloat(string(cleaned), int(target.Bits))
		if err != nil {
			a.reporter.Error(e.Value.Pos, report.FloatLiteralOutOfRange,
				"float literal %q is out of range for %s", e.Value.Text, target)
		}
		result = &hir.FloatLit{Pos: e.Position(), Type: target, Value: value}
		actual = target
	case *ast.CharLit:
		target := types.I32
		if intType, ok := expected.(types.Int); ok {
			target = intType
		}
		r, valid, escErr := decodeCharLiteral(e.Value.Text)
		if escErr != nil {
			a.reporter.Error(escapePosition(e.Value.Pos, escErr), report.InvalidEscape,
				"invalid escape sequence in character literal")
		} else if !valid {
			a.reporter.Error(e.Value.Pos, report.InvalidCharLiteral,
				"invalid character literal %q", e.Value.Text)
		} else if !intValueFits(uint64(r), target) {
			a.reporter.Error(e.Value.Pos, report.IntegerLiteralOutOfRange,
				"character literal %q does not fit in %s", e.Value.Text, target)
		}
		result = &hir.IntLit{Pos: e.Position(), Type: target, Value: uint64(r)}
		actual = target
	case *ast.StringLit:
		value, escErr := decodeStringLiteral(e.Value.Text)
		if escErr != nil {
			a.reporter.Error(escapePosition(e.Value.Pos, escErr), report.InvalidEscape,
				"invalid escape sequence in string literal")
		}
		var target types.Type = types.StrType
		if expected != nil {
			if _, ok := types.Underlying(expected).(types.Str); ok {
				target = expected
			}
		}
		result = &hir.StrLit{Pos: e.Position(), Type: target, Value: value}
		actual = target
	case *ast.BoolLit:
		result = &hir.BoolLit{Pos: e.Position(), Value: e.Value.Kind == token.True}
		actual = types.BoolType
	case *ast.PathExpr:
		result, actual = a.analyzeExternalValue(e.Path, e.Position())
	case *ast.IdentExpr:
		if !a.constMode {
			if b, ok := a.scope.lookup(e.Name.Text); ok {
				b.local.Used = true
				result = &hir.LocalRef{Pos: e.Position(), Local: b.local}
				actual = b.local.Type
				break
			}
		}
		if sym, ok := a.consts[e.Name.Text]; ok {
			if !a.resolveConst(sym) {
				return nil, nil
			}
			result = &hir.ConstRef{Pos: e.Position(), Const: sym.hir}
			actual = sym.hir.Type
			break
		}
		if c, ok := a.globConsts[e.Name.Text]; ok {
			result = &hir.ConstRef{Pos: e.Position(), Const: c}
			actual = c.Type
			break
		}
		a.reporter.Error(e.Name.Pos, report.UnknownIdentifier,
			"unknown identifier %q", e.Name.Text)
		return nil, nil
	case *ast.CallExpr:
		result, actual = a.analyzeCall(e)
	case *ast.AssignExpr:
		target := a.analyzeAssignTarget(e.Target)
		var rhsExpected types.Type
		if target != nil {
			rhsExpected = target.Type
		}
		value, _ := a.analyzeExpr(e.Value, rhsExpected)
		result = &hir.AssignExpr{Pos: e.Position(), Target: target, Value: value}
		actual = types.UnitType
	case *ast.BinaryExpr:
		if e.Op.Kind == token.AndAnd || e.Op.Kind == token.OrOr {
			result, actual = a.analyzeLogical(e)
		} else {
			result, actual = a.analyzeBinary(e, expected)
		}
	case *ast.UnaryExpr:
		result, actual = a.analyzeUnary(e, expected)
	case *ast.CastExpr:
		result, actual = a.analyzeCast(e)
	case *ast.TupleLit:
		result, actual = a.analyzeTuple(e, expected)
	case *ast.IndexExpr:
		result, actual = a.analyzeIndex(e)
	case *ast.ArrayLit:
		result, actual = a.analyzeArrayLit(e, expected)
	case *ast.IfExpr:
		result, actual = a.analyzeIf(e, expected)
	case *ast.ForExpr:
		result, actual = a.analyzeFor(e, expected)
	case *ast.BlockExpr:
		result, actual = a.analyzeBlockExpr(e, expected)
	case *ast.GroupExpr:
		return a.analyzeExpr(e.Value, expected)
	}

	if expected != nil && actual != nil && !types.Equal(actual, expected) &&
		!types.IsNever(actual) && len(a.reporter.Diagnostics()) == errorsBefore {
		a.reporter.Error(expr.Position(), report.TypeMismatch,
			"expected type %s, found %s", expected, actual)
	}
	return result, actual
}

func (a *Analyzer) analyzeBlockExpr(expr *ast.BlockExpr, expected types.Type) (hir.Expr, types.Type) {
	block := a.analyzeBlock(expr.Block, newLocalScope(a.scope), expected)
	if block.Type == nil {
		return nil, nil
	}
	return &hir.BlockExpr{Pos: expr.Position(), Block: block, Type: block.Type}, block.Type
}

func (a *Analyzer) analyzeFor(expr *ast.ForExpr, expected types.Type) (hir.Expr, types.Type) {
	infinite := expr.Cond == nil
	var cond hir.Expr
	loop := &loopInfo{infinite: infinite}
	if infinite {
		loop.expected = expected
	} else {
		analyzedCond, condType := a.analyzeExpr(expr.Cond, types.BoolType)
		if analyzedCond == nil || condType == nil {
			return nil, nil
		}
		if !types.Equal(condType, types.BoolType) {
			return nil, nil
		}
		cond = analyzedCond
	}
	a.loops = append(a.loops, loop)
	body := a.analyzeBlock(expr.Body, newLocalScope(a.scope), types.UnitType)
	a.loops = a.loops[:len(a.loops)-1]
	var resultType types.Type = types.UnitType
	if infinite && loop.hasBreak && loop.breakType != nil {
		resultType = loop.breakType
	}
	forExpr := &hir.ForExpr{
		Pos:      expr.Position(),
		Cond:     cond,
		Body:     body,
		Infinite: infinite,
		Type:     resultType,
	}
	return forExpr, resultType
}

func (a *Analyzer) analyzeBreak(stmt *ast.BreakStmt) *hir.BreakStmt {
	if len(a.loops) == 0 {
		a.reporter.Error(stmt.Break.Pos, report.BreakOutsideLoop,
			"break is only allowed inside a loop")
		return nil
	}
	loop := a.loops[len(a.loops)-1]
	if stmt.Value == nil {
		if loop.infinite {
			a.recordBreakType(loop, types.UnitType, stmt.Break.Pos)
		}
		return &hir.BreakStmt{Pos: stmt.Position()}
	}
	if !loop.infinite {
		a.reporter.Error(stmt.Break.Pos, report.InvalidBreakValue,
			"break with a value is only allowed in an infinite loop")
		return &hir.BreakStmt{Pos: stmt.Position()}
	}
	errorsBefore := len(a.reporter.Diagnostics())
	var expected types.Type
	if loop.hasBreak {
		expected = loop.breakType
	} else if loop.expected != nil {
		expected = loop.expected
	}
	value, valueType := a.analyzeExpr(stmt.Value, expected)
	if value == nil || valueType == nil {
		return &hir.BreakStmt{Pos: stmt.Position()}
	}
	if len(a.reporter.Diagnostics()) == errorsBefore {
		a.recordBreakType(loop, valueType, stmt.Value.Position())
	}
	return &hir.BreakStmt{Value: value, Pos: stmt.Position()}
}

func (a *Analyzer) recordBreakType(loop *loopInfo, typ types.Type, pos reader.Position) {
	if !loop.hasBreak {
		loop.hasBreak = true
		loop.breakType = typ
		return
	}
	if !types.Equal(loop.breakType, typ) {
		a.reporter.Error(pos, report.TypeMismatch,
			"break value has type %s, but previous break values have type %s", typ, loop.breakType)
	}
}

func unifyIfTypes(thenType, elseType types.Type) types.Type {
	if types.IsNever(thenType) {
		if types.IsNever(elseType) {
			return types.NeverType
		}
		return elseType
	}
	if types.IsNever(elseType) {
		return thenType
	}
	if thenType != nil && elseType != nil && types.Equal(thenType, elseType) {
		return thenType
	}
	return nil
}

func (a *Analyzer) analyzeIf(expr *ast.IfExpr, expected types.Type) (hir.Expr, types.Type) {
	cond, condType := a.analyzeExpr(expr.Cond, types.BoolType)
	if cond == nil || condType == nil {
		return nil, nil
	}
	if !types.Equal(condType, types.BoolType) {
		return nil, nil
	}
	thenExpected := expected
	if expr.Else == nil {
		thenExpected = nil
	}
	errorsBeforeBranches := len(a.reporter.Diagnostics())
	thenBlock := a.analyzeBlock(expr.Then, newLocalScope(a.scope), thenExpected)
	if expr.Else == nil {
		return &hir.IfExpr{
			Pos:  expr.Position(),
			Cond: cond,
			Then: thenBlock,
			Type: types.UnitType,
		}, types.UnitType
	}
	if thenBlock.Type == nil {
		return nil, nil
	}
	elseExpr, elseType := a.analyzeExpr(expr.Else, expected)
	if elseExpr == nil || elseType == nil {
		return nil, nil
	}
	resultType := unifyIfTypes(thenBlock.Type, elseType)
	if resultType == nil {
		if len(a.reporter.Diagnostics()) == errorsBeforeBranches {
			a.reporter.Error(expr.Else.Position(), report.TypeMismatch,
				"if branches have different types: %s and %s", thenBlock.Type, elseType)
		}
		return nil, nil
	}
	return &hir.IfExpr{
		Pos:  expr.Position(),
		Cond: cond,
		Then: thenBlock,
		Else: elseExpr,
		Type: resultType,
	}, resultType
}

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

func (a *Analyzer) analyzeArrayLit(expr *ast.ArrayLit, expected types.Type) (hir.Expr, types.Type) {
	expectedArray, _ := expected.(*types.Array)
	if expectedArray != nil && expectedArray.Length != uint64(len(expr.Elems)) {
		a.reporter.Error(expr.Position(), report.TypeMismatch,
			"array literal has %d element(s), but expected type %s requires %d",
			len(expr.Elems), expectedArray, expectedArray.Length)
		return nil, nil
	}
	if expectedArray == nil && len(expr.Elems) == 0 {
		a.reporter.Error(expr.Position(), report.TypeMismatch,
			"cannot infer the element type of an empty array literal")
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
		a.reporter.Error(expr.Position(), report.UnitNotReturnType,
			"array element cannot have type unit")
		return nil, nil
	}

	values := make([]hir.Expr, len(expr.Elems))
	for i, elemExpr := range expr.Elems {
		if i == candidateIdx {
			values[i] = candidateValue
			continue
		}
		errorsBefore := len(a.reporter.Diagnostics())
		value, valueType := a.analyzeExpr(elemExpr, elemType)
		if value == nil || valueType == nil {
			return nil, nil
		}
		if !types.Equal(valueType, elemType) {
			if len(a.reporter.Diagnostics()) == errorsBefore {
				a.reporter.Error(elemExpr.Position(), report.TypeMismatch,
					"expected type %s, found %s", elemType, valueType)
			}
			return nil, nil
		}
		values[i] = value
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
		index, indexType := a.analyzeExpr(expr.Index, types.Usize)
		if index == nil || indexType == nil {
			return nil, nil
		}
		if !types.Equal(indexType, types.Usize) {
			return nil, nil
		}
		return &hir.IndexExpr{
			Pos:      expr.Position(),
			Base:     base,
			BaseType: baseType,
			Index:    index,
			Type:     arrayType.Elem,
		}, arrayType.Elem
	}
	tupleType, ok := baseType.(*types.Tuple)
	if !ok {
		a.reporter.Error(expr.Position(), report.InvalidIndex,
			"cannot index value of type %s", baseType)
		return nil, nil
	}
	lit, ok := expr.Index.(*ast.IntegerLit)
	if !ok {
		a.reporter.Error(expr.Index.Position(), report.InvalidIndex,
			"tuple index must be a compile-time integer literal")
		return nil, nil
	}
	index, err := parseIntegerLiteralText(lit.Value.Text)
	if err != nil || index >= uint64(len(tupleType.Elems)) {
		a.reporter.Error(expr.Index.Position(), report.InvalidIndex,
			"tuple index %s is out of bounds for %s", lit.Value.Text, tupleType)
		return nil, nil
	}
	elemType := tupleType.Elems[index]
	return &hir.IndexExpr{
		Pos:        expr.Position(),
		Base:       base,
		BaseType:   baseType,
		Type:       elemType,
		IsTuple:    true,
		TupleIndex: int(index),
	}, elemType
}

func (a *Analyzer) analyzeTuple(expr *ast.TupleLit, expected types.Type) (hir.Expr, types.Type) {
	var expectedTuple *types.Tuple
	if expected != nil {
		if t, ok := types.Underlying(expected).(*types.Tuple); ok {
			expectedTuple = t
		}
	}
	if expectedTuple != nil && len(expectedTuple.Elems) != len(expr.Elems) {
		a.reporter.Error(expr.Position(), report.TypeMismatch,
			"expected tuple with %d element(s), found %d", len(expectedTuple.Elems), len(expr.Elems))
		return nil, nil
	}
	elems := make([]hir.Expr, len(expr.Elems))
	elemTypes := make([]types.Type, len(expr.Elems))
	for i, elemExpr := range expr.Elems {
		var elemExpected types.Type
		if expectedTuple != nil {
			elemExpected = expectedTuple.Elems[i]
		}
		value, valueType := a.analyzeExpr(elemExpr, elemExpected)
		if value == nil || valueType == nil {
			return nil, nil
		}
		elems[i] = value
		elemTypes[i] = valueType
	}
	tupleType := types.NewTuple(elemTypes)
	return &hir.TupleLit{Pos: expr.Position(), Elems: elems, Type: tupleType}, tupleType
}

func isNumericType(t types.Type) bool {
	switch t.(type) {
	case types.Int, types.Float:
		return true
	default:
		return false
	}
}

func (a *Analyzer) analyzeCast(expr *ast.CastExpr) (hir.Expr, types.Type) {
	target := a.resolveTypeExpr(expr.Type)
	if target == nil {
		return nil, nil
	}
	value, source := a.analyzeExpr(expr.Value, nil)
	if value == nil || source == nil {
		return nil, nil
	}
	srcBase := types.Underlying(source)
	dstBase := types.Underlying(target)
	allowed := false
	if !types.Equal(srcBase, types.UnitType) && !types.Equal(dstBase, types.UnitType) {
		if types.Equal(srcBase, dstBase) {
			allowed = true
		} else if isNumericType(srcBase) && isNumericType(dstBase) {
			allowed = true
		}
	}
	if !allowed {
		a.reporter.Error(expr.Position(), report.InvalidCast,
			"cannot convert %s to %s with 'as'", source, target)
		return nil, nil
	}
	return &hir.CastExpr{
		Pos:    expr.Position(),
		Value:  value,
		Source: source,
		Type:   target,
	}, target
}

func (a *Analyzer) analyzeLogical(expr *ast.BinaryExpr) (hir.Expr, types.Type) {
	left, leftType := a.analyzeExpr(expr.Left, types.BoolType)
	right, rightType := a.analyzeExpr(expr.Right, types.BoolType)
	if left == nil || right == nil {
		return nil, nil
	}
	if !types.Equal(leftType, types.BoolType) || !types.Equal(rightType, types.BoolType) {
		return nil, nil
	}
	op := hir.LogicalAnd
	if expr.Op.Kind == token.OrOr {
		op = hir.LogicalOr
	}
	return &hir.LogicalExpr{
		Pos:   expr.Position(),
		Op:    op,
		Left:  left,
		Right: right,
		Type:  types.BoolType,
	}, types.BoolType
}

// analyzeBinary 分析整数算术表达式。整数字面量按期望类型或其他操作数类型适配；
// 两侧最终必须为同一整数类型，结果类型与操作数相同。
func (a *Analyzer) analyzeBinary(expr *ast.BinaryExpr, expected types.Type) (hir.Expr, types.Type) {
	op, ok := binaryOp(expr.Op.Kind)
	if !ok {
		panic("parser produced an unsupported binary operator " + expr.Op.String())
	}
	comparison := op >= hir.Eq && op <= hir.Ge
	bitwise := op == hir.BitAnd || op == hir.BitOr || op == hir.BitXor || op == hir.Shl || op == hir.Shr

	context := expected
	if comparison {
		context = nil
	} else {
		switch context.(type) {
		case types.Int, types.Float:
		default:
			context = nil
		}
	}

	var left, right hir.Expr
	var leftType, rightType types.Type
	leftLiteral := isLiteralOnlyNumericExpr(expr.Left)
	rightLiteral := isLiteralOnlyNumericExpr(expr.Right)

	switch {
	case leftLiteral && rightLiteral:
		left, leftType = a.analyzeExpr(expr.Left, context)
		right, rightType = a.analyzeExpr(expr.Right, context)
	case leftLiteral:
		right, rightType = a.analyzeExpr(expr.Right, nil)
		leftContext := context
		if leftContext == nil {
			switch t := rightType.(type) {
			case types.Int:
				leftContext = t
			case types.Float:
				leftContext = t
			}
		}
		left, leftType = a.analyzeExpr(expr.Left, leftContext)
	case rightLiteral:
		left, leftType = a.analyzeExpr(expr.Left, nil)
		rightContext := context
		if rightContext == nil {
			switch t := leftType.(type) {
			case types.Int:
				rightContext = t
			case types.Float:
				rightContext = t
			}
		}
		right, rightType = a.analyzeExpr(expr.Right, rightContext)
	default:
		left, leftType = a.analyzeExpr(expr.Left, nil)
		right, rightType = a.analyzeExpr(expr.Right, nil)
	}

	if left == nil || right == nil {
		return nil, nil
	}

	if bitwise {
		leftInt, leftOK := leftType.(types.Int)
		rightInt, rightOK := rightType.(types.Int)
		if !leftOK || !rightOK {
			a.reporter.Error(expr.Position(), report.TypeMismatch,
				"operator %s requires integer operands, found %s and %s",
				expr.Op.Text, leftType, rightType)
			return nil, nil
		}
		if !types.Equal(leftInt, rightInt) {
			a.reporter.Error(expr.Position(), report.TypeMismatch,
				"operator %s requires operands of the same type, found %s and %s",
				expr.Op.Text, leftInt, rightInt)
			return nil, nil
		}
		return &hir.BinaryExpr{
			Pos:         expr.Position(),
			Op:          op,
			Left:        left,
			Right:       right,
			Type:        leftInt,
			OperandType: leftInt,
		}, leftInt
	}

	if comparison {
		if !types.Equal(leftType, rightType) {
			a.reporter.Error(expr.Position(), report.TypeMismatch,
				"operator %s requires operands of the same type, found %s and %s",
				expr.Op.Text, leftType, rightType)
			return nil, nil
		}
		switch leftType.(type) {
		case types.Int, types.Bool, types.Float:
		default:
			a.reporter.Error(expr.Position(), report.TypeMismatch,
				"operator %s is not supported for type %s", expr.Op.Text, leftType)
			return nil, nil
		}
		return &hir.BinaryExpr{
			Pos:         expr.Position(),
			Op:          op,
			Left:        left,
			Right:       right,
			Type:        types.BoolType,
			OperandType: leftType,
		}, types.BoolType
	}

	if !types.Equal(leftType, rightType) {
		a.reporter.Error(expr.Position(), report.TypeMismatch,
			"operator %s requires operands of the same type, found %s and %s",
			expr.Op.Text, leftType, rightType)
		return nil, nil
	}
	switch leftType.(type) {
	case types.Int, types.Float:
	default:
		a.reporter.Error(expr.Position(), report.TypeMismatch,
			"operator %s requires numeric operands, found %s and %s",
			expr.Op.Text, leftType, rightType)
		return nil, nil
	}
	return &hir.BinaryExpr{
		Pos:         expr.Position(),
		Op:          op,
		Left:        left,
		Right:       right,
		Type:        leftType,
		OperandType: leftType,
	}, leftType
}

// analyzeUnary 分析一元运算符 ! - +。直接作用于整数字面量的负号按可表示范围适配，
// 其余一元运算要求操作数为对应类型。
func (a *Analyzer) analyzeUnary(expr *ast.UnaryExpr, expected types.Type) (hir.Expr, types.Type) {
	if expr.Op.Kind == token.Minus {
		if lit, ok := expr.Operand.(*ast.IntegerLit); ok {
			if floatType, ok := expected.(types.Float); ok {
				mag, err := parseIntegerLiteralText(lit.Value.Text)
				if err != nil {
					a.reporter.Error(expr.Position(), report.IntegerLiteralOutOfRange,
						"negative integer literal -%s does not fit in %s", lit.Value.Text, floatType)
				}
				return &hir.FloatLit{Pos: expr.Position(), Type: floatType, Value: -float64(mag)}, floatType
			}
			target := types.I64
			if intType, ok := expected.(types.Int); ok {
				target = intType
			}
			value, ok := negativeIntegerLiteralValue(lit.Value.Text, target)
			if !ok {
				a.reporter.Error(expr.Position(), report.IntegerLiteralOutOfRange,
					"negative integer literal -%s does not fit in %s", lit.Value.Text, target)
			}
			return &hir.IntLit{Pos: expr.Position(), Type: target, Value: value}, target
		}
	}

	var operandExpected types.Type
	if expr.Op.Kind == token.Minus || expr.Op.Kind == token.Plus {
		switch t := expected.(type) {
		case types.Int:
			if isLiteralOnlyNumericExpr(expr.Operand) {
				operandExpected = t
			}
		case types.Float:
			if isLiteralOnlyNumericExpr(expr.Operand) {
				operandExpected = t
			}
		}
	}
	operand, operandType := a.analyzeExpr(expr.Operand, operandExpected)
	if operand == nil {
		return nil, nil
	}

	switch expr.Op.Kind {
	case token.Bang:
		if !types.Equal(operandType, types.BoolType) {
			a.reporter.Error(expr.Position(), report.TypeMismatch,
				"operator ! requires a bool operand, found %s", operandType)
			return nil, nil
		}
		return &hir.UnaryExpr{
			Pos:     expr.Position(),
			Op:      hir.Not,
			Operand: operand,
			Type:    types.BoolType,
		}, types.BoolType
	case token.Minus, token.Plus:
		switch operandType.(type) {
		case types.Int, types.Float:
		default:
			a.reporter.Error(expr.Position(), report.TypeMismatch,
				"operator %s requires a numeric operand, found %s", expr.Op.Text, operandType)
			return nil, nil
		}
		op := hir.Neg
		if expr.Op.Kind == token.Plus {
			op = hir.Pos
		}
		return &hir.UnaryExpr{
			Pos:     expr.Position(),
			Op:      op,
			Operand: operand,
			Type:    operandType,
		}, operandType
	default:
		panic("parser produced an unsupported unary operator " + expr.Op.String())
	}
}

// isLiteralOnlyNumericExpr 报告表达式是否完全由数值字面量与算术运算构成，
// 此类表达式可以按上下文期望类型适配。
func isLiteralOnlyNumericExpr(expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.IntegerLit, *ast.FloatLit:
		return true
	case *ast.BinaryExpr:
		return isLiteralOnlyNumericExpr(e.Left) && isLiteralOnlyNumericExpr(e.Right)
	case *ast.UnaryExpr:
		return (e.Op.Kind == token.Minus || e.Op.Kind == token.Plus) && isLiteralOnlyNumericExpr(e.Operand)
	case *ast.GroupExpr:
		return isLiteralOnlyNumericExpr(e.Value)
	default:
		return false
	}
}

func binaryOp(kind token.Kind) (hir.BinaryOp, bool) {
	switch kind {
	case token.Plus:
		return hir.Add, true
	case token.Minus:
		return hir.Sub, true
	case token.Star:
		return hir.Mul, true
	case token.Slash:
		return hir.Div, true
	case token.Percent:
		return hir.Rem, true
	case token.Eq:
		return hir.Eq, true
	case token.Ne:
		return hir.Ne, true
	case token.Lt:
		return hir.Lt, true
	case token.Le:
		return hir.Le, true
	case token.Gt:
		return hir.Gt, true
	case token.Ge:
		return hir.Ge, true
	case token.BitAnd:
		return hir.BitAnd, true
	case token.BitOr:
		return hir.BitOr, true
	case token.BitXor:
		return hir.BitXor, true
	case token.Shl:
		return hir.Shl, true
	case token.Shr:
		return hir.Shr, true
	default:
		return 0, false
	}
}

func (a *Analyzer) analyzeCall(expr *ast.CallExpr) (hir.Expr, types.Type) {
	path := expr.Path
	if len(path) == 0 {
		path = []token.Token{expr.Callee}
	}
	if len(path) > 1 {
		exp, nameTok, ok := a.resolveExternalPackage(path)
		if !ok {
			a.reporter.Error(pathPosition(path), report.UnknownPath,
				"unknown package path %q", strings.Join(tokenTexts(path[:len(path)-1]), "::"))
			return nil, nil
		}
		fn, ok := exp.Functions[nameTok.Text]
		if !ok {
			a.reporter.Error(pathPosition(path), report.UnknownPath,
				"package %q has no function %q", exp.Path, nameTok.Text)
			return nil, nil
		}
		if !fn.Pub {
			a.reporter.Error(pathPosition(path), report.PrivateItem,
				"function %q in package %q is private", nameTok.Text, exp.Path)
			return nil, nil
		}
		return a.analyzeCallTarget(expr, fn, strings.Join(tokenTexts(path), "::"))
	}
	if b, ok := a.scope.lookup(expr.Callee.Text); ok {
		b.local.Used = true
		a.reporter.Error(expr.Callee.Pos, report.NotCallable,
			"%q is not callable", expr.Callee.Text)
		return nil, nil
	}
	fn, ok := a.functions[expr.Callee.Text]
	if !ok {
		if fn, ok = a.globFunctions[expr.Callee.Text]; !ok {
			a.reporter.Error(expr.Callee.Pos, report.UnknownIdentifier,
				"unknown function %q", expr.Callee.Text)
			return nil, nil
		}
	}
	return a.analyzeCallTarget(expr, fn, expr.Callee.Text)
}

func (a *Analyzer) analyzeCallTarget(expr *ast.CallExpr, fn *hir.Function, displayName string) (hir.Expr, types.Type) {
	if len(expr.Args) != len(fn.Params) {
		a.reporter.Error(expr.Position(), report.ArgumentCount,
			"function %q expects %d argument(s), found %d",
			displayName, len(fn.Params), len(expr.Args))
	}
	args := make([]hir.Expr, len(expr.Args))
	for i, argExpr := range expr.Args {
		var expected types.Type
		if i < len(fn.Params) {
			expected = fn.Params[i].Local.Type
		}
		arg, _ := a.analyzeExpr(argExpr, expected)
		args[i] = arg
	}
	if len(expr.Args) != len(fn.Params) {
		return nil, nil
	}
	return &hir.CallExpr{
		Pos:    expr.Position(),
		Callee: fn,
		Args:   args,
		Type:   fn.Result,
	}, fn.Result
}

func (a *Analyzer) analyzeAssignTarget(expr ast.Expr) *hir.Local {
	for {
		group, ok := expr.(*ast.GroupExpr)
		if !ok {
			break
		}
		expr = group.Value
	}
	ident, ok := expr.(*ast.IdentExpr)
	if !ok {
		a.reporter.Error(expr.Position(), report.InvalidAssignmentTarget,
			"left side of assignment is not assignable")
		return nil
	}
	b, ok := a.scope.lookup(ident.Name.Text)
	if !ok {
		a.reporter.Error(ident.Name.Pos, report.UnknownIdentifier,
			"unknown identifier %q", ident.Name.Text)
		return nil
	}
	b.local.Used = true
	if !b.local.Mutable {
		a.reporter.Error(ident.Position(), report.ImmutableAssignment,
			"cannot assign to immutable variable %q", b.local.Name)
	}
	return b.local
}

func parseIntegerLiteralText(text string) (uint64, error) {
	base := 10
	digits := text
	if len(text) >= 2 && text[0] == '0' {
		switch text[1] {
		case 'x', 'X':
			base = 16
			digits = text[2:]
		case 'b', 'B':
			base = 2
			digits = text[2:]
		case 'o', 'O':
			base = 8
			digits = text[2:]
		}
	}
	cleaned := make([]byte, 0, len(digits))
	for i := 0; i < len(digits); i++ {
		if digits[i] != '_' {
			cleaned = append(cleaned, digits[i])
		}
	}
	return strconv.ParseUint(string(cleaned), base, 64)
}

func intValueFits(value uint64, target types.Int) bool {
	if target.Signed {
		var maxValue uint64
		if target.Bits == 64 {
			maxValue = math.MaxInt64
		} else {
			maxValue = (uint64(1) << (target.Bits - 1)) - 1
		}
		return value <= maxValue
	}
	if target.Bits < 64 {
		return value <= (uint64(1)<<target.Bits)-1
	}
	return true
}

type escapeError struct {
	offset int
	length int
}

func escapePosition(pos reader.Position, err *escapeError) reader.Position {
	if pos.Source == nil {
		return pos
	}
	begin := pos.Begin + err.offset
	end := begin + err.length
	if end < begin {
		end = begin
	}
	return pos.Source.Position(begin, end)
}

func decodeCharLiteral(raw string) (rune, bool, *escapeError) {
	if len(raw) < 2 || raw[0] != '\'' || raw[len(raw)-1] != '\'' {
		return 0, false, nil
	}
	decoded, escErr := decodeEscapedContent(raw[1 : len(raw)-1])
	if escErr != nil {
		escErr.offset++
		return 0, false, escErr
	}
	if !utf8.ValidString(decoded) {
		return 0, false, nil
	}
	runes := []rune(decoded)
	if len(runes) != 1 {
		return 0, false, nil
	}
	return runes[0], true, nil
}

func decodeStringLiteral(raw string) (string, *escapeError) {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return "", nil
	}
	decoded, escErr := decodeEscapedContent(raw[1 : len(raw)-1])
	if escErr != nil {
		escErr.offset++
		return "", escErr
	}
	return decoded, nil
}

func hexDigitValue(c byte) (int, bool) {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0'), true
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10, true
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10, true
	default:
		return 0, false
	}
}

func decodeEscapedContent(content string) (string, *escapeError) {
	var b strings.Builder
	for i := 0; i < len(content); {
		if content[i] != '\\' {
			r, size := utf8.DecodeRuneInString(content[i:])
			if r == utf8.RuneError && size == 1 {
				return "", &escapeError{offset: i, length: 1}
			}
			b.WriteString(content[i : i+size])
			i += size
			continue
		}
		start := i
		i++
		if i >= len(content) {
			return "", &escapeError{offset: start, length: 1}
		}
		esc := content[i]
		i++
		switch esc {
		case '0':
			b.WriteByte(0)
		case 't':
			b.WriteByte('\t')
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case '\\':
			b.WriteByte('\\')
		case '"':
			b.WriteByte('"')
		case '\'':
			b.WriteByte('\'')
		case 'e':
			b.WriteByte(0x1b)
		case 'x':
			if i+2 > len(content) {
				return "", &escapeError{offset: start, length: len(content) - start}
			}
			hi, ok1 := hexDigitValue(content[i])
			lo, ok2 := hexDigitValue(content[i+1])
			if !ok1 || !ok2 {
				return "", &escapeError{offset: start, length: 4}
			}
			i += 2
			val := hi*16 + lo
			if val >= 0x80 {
				return "", &escapeError{offset: start, length: 4}
			}
			b.WriteByte(byte(val))
		case 'u':
			if i >= len(content) || content[i] != '{' {
				length := len(content) - start
				if length > 2 {
					length = 2
				}
				return "", &escapeError{offset: start, length: length}
			}
			i++
			val := 0
			digits := 0
			valid := true
			for i < len(content) && content[i] != '}' {
				d, ok := hexDigitValue(content[i])
				if !ok {
					valid = false
					break
				}
				digits++
				if digits > 6 {
					valid = false
					break
				}
				val = val*16 + d
				i++
			}
			if !valid || i >= len(content) || content[i] != '}' || digits == 0 {
				return "", &escapeError{offset: start, length: len(content) - start}
			}
			i++
			if val > 0x10FFFF || (val >= 0xD800 && val <= 0xDFFF) {
				return "", &escapeError{offset: start, length: i - start}
			}
			b.WriteRune(rune(val))
		default:
			return "", &escapeError{offset: start, length: 2}
		}
	}
	return b.String(), nil
}

func integerLiteralValue(text string, target types.Int) (uint64, bool) {
	value, err := parseIntegerLiteralText(text)
	if err != nil || !intValueFits(value, target) {
		return 0, false
	}
	return value, true
}

// negativeIntegerLiteralValue 处理直接加负号的整数字面量，允许有符号类型的最小负数，
// 返回按目标位宽截断后的二补码表示。
func negativeIntegerLiteralValue(text string, target types.Int) (uint64, bool) {
	magnitude, err := parseIntegerLiteralText(text)
	if err != nil {
		return 0, false
	}
	if magnitude == 0 {
		return 0, true
	}
	if !target.Signed {
		return 0, false
	}
	var maxMagnitude uint64
	if target.Bits == 64 {
		maxMagnitude = uint64(1) << 63
	} else {
		maxMagnitude = uint64(1) << (target.Bits - 1)
	}
	if magnitude > maxMagnitude {
		return 0, false
	}
	return ^magnitude + 1, true
}
