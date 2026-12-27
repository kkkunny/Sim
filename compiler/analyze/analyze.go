package analyze

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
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
				Name:           name,
				NamePos:        decl.Name.Pos,
				PackagePath:    a.packagePath,
				Pub:            decl.Pub,
				ExplicitResult: decl.Result != nil,
				Result:         types.UnitType,
				Pos:            decl.Position(),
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
	mark := a.reporter.Mark()
	body := a.analyzeBlock(decl.Body, scope, nil)
	if decl.Result != nil && fn.Result != nil && !mark.Changed() {
		if blockFlow(body).canFallthrough {
			a.reporter.Error(tailPosition(decl.Body), report.MissingReturn,
				"function %q with return type %s must return on all paths", fn.Name, fn.Result)
		}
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
