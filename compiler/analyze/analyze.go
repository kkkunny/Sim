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
	breakPos  reader.Position
}

// analyzerState 保存单个包分析期间的全部可变状态。每次开始分析包时通过
// newAnalyzerState 整体重置，避免复用 Analyzer 时残留上一个包的声明、导入或检查状态。
type analyzerState struct {
	scope                       *localScope
	functions                   map[string]*hir.Function
	consts                      map[string]*constSymbol
	constsOrder                 []*constSymbol
	typeSymbols                 map[string]*typeSymbol
	typeOrder                   []*typeSymbol
	traitSymbols                map[string]*traitSymbol
	traitOrder                  []*traitSymbol
	imports                     map[string]*packageExports
	globConsts                  map[string]*hir.Const
	globals                     map[string]*globalSymbol
	globalsOrder                []*globalSymbol
	globGlobals                 map[string]*hir.Global
	globTypes                   map[string]types.Type
	globTraits                  map[string]*hir.Trait
	builtinTraits               map[string]*hir.Trait
	globFunctions               map[string]*hir.Function
	constMode                   bool
	currentFunction             *hir.Function
	currentTrait                *hir.Trait
	currentImpl                 *hir.TraitImpl
	implSelf                    types.Type
	pendingTraitMethods         []pendingTraitMethod
	pendingImpls                []*ast.ImplDecl
	pendingImplMethods          []pendingImplMethod
	pendingAssocTypeChecks      []assocTypeCheck
	implProcessed               map[*ast.ImplDecl]bool
	implsProcessing             bool
	pendingSupertraitChecks     []*hir.TraitImpl
	pendingCopyChecks           []*hir.TraitImpl
	pendingConcreteWhereChecks  []concreteImplWhereCheck
	excludedImpl                *hir.TraitImpl
	loops                       []*loopInfo
	hiddenFunctions             []*hir.Function
	hiddenFunctionSeen          map[*hir.Function]bool
	validationFunctions         []*hir.Function
	validationFunctionSeen      map[*hir.Function]bool
	validationOnlyDepth         int
	validationScopeStack        []uint64
	builtinFallbackTraits       map[hir.TraitKey]*hir.Trait
	genericTypeRevalidating     map[genericTypeRevalidationKey]bool
	zeroFunctions               map[types.Type]*hir.Function
	hiddenCounter               int
	closureParents              map[*hir.Function]*hir.Function
	ownershipTraitCache         map[*hir.Function]*hir.Trait
	captures                    map[*hir.Function]map[*hir.Local]*hir.Capture
	restrictedLocals            map[*hir.Local]bool
	indirectDepth               int
	allowABIFunctionValue       int
	pkg                         *hir.Package
	typeSubst                   map[string]types.Type
	genericFuncs                map[string]*genericFn
	genericTypes                map[string]*genericType
	genericTraits               map[string]*genericTrait
	genericFuncOrder            []*genericFn
	genericTypeOrder            []*genericType
	genericTraitOrder           []*genericTrait
	genericImplSeq              int
	globGenericFuncs            map[string]*genericFn
	globGenericTypes            map[string]*genericType
	globGenericTraits           map[string]*genericTrait
	genericFnInstances          map[*genericFn]map[string]*hir.Function
	genericFnAssumptionKeys     map[*genericFn]map[string]string
	genericTypeInstances        map[*genericType]map[string]types.Type
	genericTypeAssumptionKeys   map[*genericType]map[string]string
	genericTypeStates           map[*genericType]string
	genericTraitInstances       map[*genericTrait]map[string]*hir.Trait
	genericTraitAssumptionKeys  map[*genericTrait]map[string]string
	genericTraitStates          map[string]int
	genericMethodInstances      map[*genericMethod]map[string]*hir.Method
	genericMethodAssumptionKeys map[*genericMethod]map[string]string
	genericImplInstances        map[*genericImpl]map[string]*hir.TraitImpl
	genericImplAssumptionKeys   map[*genericImpl]map[string]string
	boundTraits                 map[hir.TraitKey]bool
	typeAssumptions             *validationAssumptions
	hasNewFunctions             bool
	genericImplSolving          map[string]bool
	pendingFnDecls              map[*hir.Function]*ast.FnDecl
	fnBodyStates                map[*hir.Function]fnBodyState
	analyzedImplMethodDecls     map[*ast.FnDecl]bool
	constParamTypes             map[*ast.TypeParam]types.Type
	constParamChecked           map[*ast.TypeParam]bool
	compileTimeDepth            int
	intrinsicFns                map[string]*hir.Function
	concreteImplWhere           map[*hir.TraitImpl][]hir.TraitConstraint
	concreteImplAdmitted        map[*hir.TraitImpl]bool
	concreteImplAdmissionActive bool
	deferTypeBounds             int
	pendingTypeBoundChecks      []deferredTypeBoundCheck
	inGenericCopyValidation     bool
}

func newAnalyzerState() analyzerState {
	return analyzerState{
		functions:                   make(map[string]*hir.Function),
		consts:                      make(map[string]*constSymbol),
		typeSymbols:                 make(map[string]*typeSymbol),
		traitSymbols:                make(map[string]*traitSymbol),
		imports:                     make(map[string]*packageExports),
		globConsts:                  make(map[string]*hir.Const),
		globals:                     make(map[string]*globalSymbol),
		globGlobals:                 make(map[string]*hir.Global),
		globTypes:                   make(map[string]types.Type),
		globTraits:                  make(map[string]*hir.Trait),
		builtinTraits:               make(map[string]*hir.Trait),
		globFunctions:               make(map[string]*hir.Function),
		implProcessed:               make(map[*ast.ImplDecl]bool),
		hiddenFunctionSeen:          make(map[*hir.Function]bool),
		validationFunctionSeen:      make(map[*hir.Function]bool),
		builtinFallbackTraits:       make(map[hir.TraitKey]*hir.Trait),
		genericTypeRevalidating:     make(map[genericTypeRevalidationKey]bool),
		zeroFunctions:               make(map[types.Type]*hir.Function),
		closureParents:              make(map[*hir.Function]*hir.Function),
		ownershipTraitCache:         make(map[*hir.Function]*hir.Trait),
		captures:                    make(map[*hir.Function]map[*hir.Local]*hir.Capture),
		restrictedLocals:            make(map[*hir.Local]bool),
		genericFuncs:                make(map[string]*genericFn),
		genericTypes:                make(map[string]*genericType),
		genericTraits:               make(map[string]*genericTrait),
		globGenericFuncs:            make(map[string]*genericFn),
		globGenericTypes:            make(map[string]*genericType),
		globGenericTraits:           make(map[string]*genericTrait),
		genericFnInstances:          make(map[*genericFn]map[string]*hir.Function),
		genericFnAssumptionKeys:     make(map[*genericFn]map[string]string),
		genericTypeInstances:        make(map[*genericType]map[string]types.Type),
		genericTypeAssumptionKeys:   make(map[*genericType]map[string]string),
		genericTypeStates:           make(map[*genericType]string),
		genericTraitInstances:       make(map[*genericTrait]map[string]*hir.Trait),
		genericTraitAssumptionKeys:  make(map[*genericTrait]map[string]string),
		genericTraitStates:          make(map[string]int),
		genericMethodInstances:      make(map[*genericMethod]map[string]*hir.Method),
		genericMethodAssumptionKeys: make(map[*genericMethod]map[string]string),
		genericImplInstances:        make(map[*genericImpl]map[string]*hir.TraitImpl),
		genericImplAssumptionKeys:   make(map[*genericImpl]map[string]string),
		boundTraits:                 make(map[hir.TraitKey]bool),
		genericImplSolving:          make(map[string]bool),
		pendingFnDecls:              make(map[*hir.Function]*ast.FnDecl),
		fnBodyStates:                make(map[*hir.Function]fnBodyState),
		analyzedImplMethodDecls:     make(map[*ast.FnDecl]bool),
		constParamTypes:             make(map[*ast.TypeParam]types.Type),
		constParamChecked:           make(map[*ast.TypeParam]bool),
		intrinsicFns:                make(map[string]*hir.Function),
		concreteImplWhere:           make(map[*hir.TraitImpl][]hir.TraitConstraint),
		concreteImplAdmitted:        make(map[*hir.TraitImpl]bool),
	}
}

type Analyzer struct {
	reporter             *report.Reporter
	typeCtx              *types.Context
	symbols              *hir.SymbolTable
	preludeExports       []*packageExports
	packagePath          string
	projectPackages      map[string]*packageExports
	typeMeta             *typeMetaStore
	globalImpls          []*hir.TraitImpl
	globalMethods        []*hir.Method
	genericMethodStore   *genericMethodStore
	genericImplStore     *genericImplStore
	traitDeclStore       *traitDeclStore
	validationRegistry   *validationRegistry
	validationStateEpoch uint64
	standalone           bool
	projectMode          bool
	analyzerState
}

func New(reporter *report.Reporter) *Analyzer {
	a := newAnalyzer(reporter, types.NewContext(), hir.NewSymbolTable())
	a.standalone = true
	return a
}

func newAnalyzer(reporter *report.Reporter, typeCtx *types.Context, symbols *hir.SymbolTable) *Analyzer {
	a := &Analyzer{
		reporter:      reporter,
		typeCtx:       typeCtx,
		symbols:       symbols,
		analyzerState: newAnalyzerState(),
	}
	a.validationRegistry = newValidationRegistry()
	a.validationRegistry.registerAnalyzer(a)
	return a
}

// Analyze 分析单个文件。每次调用都会重置包级可变状态；独立使用的 Analyzer
// 还会重置程序级类型上下文与符号表，因此复用 Analyzer 不会泄漏上一个包的声明或导入。
func (a *Analyzer) Analyze(file *ast.File) *hir.Package {
	if a.standalone {
		a.typeCtx = types.NewContext()
		a.symbols = hir.NewSymbolTable()
		a.typeMeta = newTypeMetaStore()
		a.globalImpls = nil
		a.globalMethods = nil
		a.genericMethodStore = &genericMethodStore{}
		a.genericImplStore = &genericImplStore{}
		a.traitDeclStore = newTraitDeclStore()
		a.validationRegistry = newValidationRegistry()
		a.validationRegistry.registerAnalyzer(a)
	}
	return a.analyzeFile(file)
}

// analyzeFile 在调用方已配置好程序级共享状态后分析单个包。
func (a *Analyzer) analyzeFile(file *ast.File) *hir.Package {
	a.analyzerState = newAnalyzerState()
	if a.validationRegistry == nil {
		a.validationRegistry = newValidationRegistry()
	}
	a.validationRegistry.registerAnalyzer(a)
	if a.typeMeta == nil {
		a.typeMeta = newTypeMetaStore()
	}
	if a.traitDeclStore == nil {
		a.traitDeclStore = newTraitDeclStore()
	}
	if a.genericImplStore == nil {
		a.genericImplStore = &genericImplStore{}
	}
	if a.genericMethodStore == nil {
		a.genericMethodStore = &genericMethodStore{}
	}
	pkg := &hir.Package{}
	a.pkg = pkg
	defined := make(map[string]bool)
	declPositions := make(map[string]reader.Position)
	hasMain := false
	type pendingFn struct {
		decl  *ast.FnDecl
		fn    *hir.Function
		attrs declAttrInfo
	}
	pendingFns := make([]pendingFn, 0, len(file.Decls))
	a.typeSymbols = make(map[string]*typeSymbol)
	a.typeOrder = nil
	a.traitSymbols = make(map[string]*traitSymbol)
	a.traitOrder = nil
	a.pendingTraitMethods = nil
	a.pendingImpls = nil
	a.pendingImplMethods = nil
	a.pendingAssocTypeChecks = nil
	a.implProcessed = make(map[*ast.ImplDecl]bool)
	a.implsProcessing = false
	a.constsOrder = nil
	a.globalsOrder = nil
	a.hiddenFunctions = nil
	a.hiddenFunctionSeen = make(map[*hir.Function]bool)
	a.validationFunctions = nil
	a.validationFunctionSeen = make(map[*hir.Function]bool)
	a.validationOnlyDepth = 0
	a.validationScopeStack = nil
	a.pendingConcreteWhereChecks = nil
	a.concreteImplAdmitted = make(map[*hir.TraitImpl]bool)
	a.concreteImplAdmissionActive = false
	a.deferTypeBounds = 0
	a.pendingTypeBoundChecks = nil
	a.excludedImpl = nil
	a.zeroFunctions = make(map[types.Type]*hir.Function)
	a.hiddenCounter = 0
	a.closureParents = make(map[*hir.Function]*hir.Function)
	a.captures = make(map[*hir.Function]map[*hir.Local]*hir.Capture)
	a.restrictedLocals = make(map[*hir.Local]bool)
	a.indirectDepth = 0
	a.pendingFnDecls = make(map[*hir.Function]*ast.FnDecl)
	a.fnBodyStates = make(map[*hir.Function]fnBodyState)
	a.analyzedImplMethodDecls = make(map[*ast.FnDecl]bool)
	a.constParamTypes = make(map[*ast.TypeParam]types.Type)
	a.constParamChecked = make(map[*ast.TypeParam]bool)
	a.compileTimeDepth = 0
	a.inGenericCopyValidation = false

	// 第一阶段：注册全部顶层名字并建立占位声明。
	for _, fileDecl := range file.Decls {
		if a.rejectReservedStdNames(fileDecl) {
			continue
		}
		switch decl := fileDecl.(type) {
		case *ast.FnDecl:
			attrs := a.validateAttrs(decl.Attrs, decl)
			name := decl.Name.Text
			if defined[name] {
				diag := report.NewError(
					decl.Name.Pos, report.DuplicateFunction,
					"function `%s` is already defined", name,
				)
				if prev, ok := declPositions[name]; ok && prev.Source != nil {
					diag.WithLabel(prev, "previous definition is here")
				}
				a.reporter.Report(diag)
				continue
			}
			defined[name] = true
			declPositions[name] = decl.Name.Pos
			if len(decl.TypeParams) > 0 {
				tmpl := &genericFn{owner: a, pkg: pkg, decl: decl, name: name, params: decl.TypeParams, where: decl.Where, attrs: attrs}
				if !a.validateGenericParams(tmpl.params) {
					continue
				}
				a.genericFuncs[name] = tmpl
				a.genericFuncOrder = append(a.genericFuncOrder, tmpl)
				continue
			}
			if name == "main" && a.packagePath == "" {
				hasMain = true
			}
			exportSymbol := ""
			if attrs.exportValid {
				exportSymbol = attrs.exportSymbol
			}
			fn := &hir.Function{
				Name:           name,
				NamePos:        decl.Name.Pos,
				PackagePath:    a.packagePath,
				Pub:            decl.Pub,
				External:       decl.Body == nil && attrs.importValid,
				ImportSymbol:   attrs.importSymbol,
				ExportSymbol:   exportSymbol,
				ExplicitResult: decl.Result != nil,
				Result:         types.UnitType,
				Pos:            decl.Position(),
			}
			pkg.Functions = append(pkg.Functions, fn)
			a.functions[name] = fn
			a.symbols.AddFunction(fn)
			if decl.Body != nil {
				a.pendingFnDecls[fn] = decl
			}
			pendingFns = append(pendingFns, pendingFn{decl: decl, fn: fn, attrs: attrs})
		case *ast.ConstDecl:
			attrs := a.validateAttrs(decl.Attrs, decl)
			name := decl.Name.Text
			if defined[name] {
				diag := report.NewError(
					decl.Name.Pos, report.DuplicateDeclaration,
					"top-level declaration `%s` is already defined", name,
				)
				if prev, ok := declPositions[name]; ok && prev.Source != nil {
					diag.WithLabel(prev, "previous definition is here")
				}
				a.reporter.Report(diag)
				continue
			}
			defined[name] = true
			declPositions[name] = decl.Name.Pos
			hirConst := &hir.Const{
				Name:        name,
				PackagePath: a.packagePath,
				NamePos:     decl.Name.Pos,
				Pos:         decl.Position(),
				Pub:         decl.Pub,
			}
			sym := &constSymbol{decl: decl, hir: hirConst, attrs: attrs}
			a.consts[name] = sym
			a.constsOrder = append(a.constsOrder, sym)
			pkg.Consts = append(pkg.Consts, hirConst)
			a.symbols.AddConst(hirConst)
		case *ast.LetDecl:
			attrs := a.validateAttrs(decl.Attrs, decl)
			name := decl.Name.Text
			if defined[name] {
				diag := report.NewError(
					decl.Name.Pos, report.DuplicateDeclaration,
					"top-level declaration `%s` is already defined", name,
				)
				if prev, ok := declPositions[name]; ok && prev.Source != nil {
					diag.WithLabel(prev, "previous definition is here")
				}
				a.reporter.Report(diag)
				continue
			}
			defined[name] = true
			declPositions[name] = decl.Name.Pos
			hirGlobal := &hir.Global{
				Name:        name,
				NamePos:     decl.Name.Pos,
				Pos:         decl.Position(),
				PackagePath: a.packagePath,
				Pub:         decl.Pub,
				Mutable:     decl.Mut,
			}
			sym := &globalSymbol{decl: decl, hir: hirGlobal, attrs: attrs}
			a.globals[name] = sym
			a.globalsOrder = append(a.globalsOrder, sym)
			pkg.Globals = append(pkg.Globals, hirGlobal)
			a.symbols.AddGlobal(hirGlobal)
		case *ast.TypeDecl:
			attrs := a.validateAttrs(decl.Attrs, decl)
			name := decl.Name.Text
			if defined[name] {
				diag := report.NewError(
					decl.Name.Pos, report.DuplicateDeclaration,
					"top-level declaration `%s` is already defined", name,
				)
				if prev, ok := declPositions[name]; ok && prev.Source != nil {
					diag.WithLabel(prev, "previous definition is here")
				}
				a.reporter.Report(diag)
				continue
			}
			defined[name] = true
			declPositions[name] = decl.Name.Pos
			if len(decl.TypeParams) > 0 {
				tmpl := &genericType{owner: a, pkg: pkg, decl: decl, name: name, params: decl.TypeParams, attrs: attrs}
				if !a.validateGenericParams(tmpl.params) {
					continue
				}
				a.genericTypes[name] = tmpl
				a.genericTypeOrder = append(a.genericTypeOrder, tmpl)
				a.typeSymbols[name] = &typeSymbol{decl: decl, generic: tmpl, attrs: attrs}
				continue
			}
			hirDecl := &hir.TypeDecl{
				Name:        name,
				PackagePath: a.packagePath,
				NamePos:     decl.Name.Pos,
				Pos:         decl.Position(),
				Pub:         decl.Pub,
				Aliased:     decl.Assign.Kind == token.Assign,
			}
			sym := &typeSymbol{decl: decl, hir: hirDecl, attrs: attrs}
			if !hirDecl.Aliased {
				sym.nominal = a.typeCtx.Nominal(types.NominalKey{PackagePath: a.packagePath, Name: name})
				a.typeCtx.SetNominalInfo(sym.nominal, types.NominalInfo{MustUse: attrs.mustUse})
				sym.resolved = sym.nominal
				hirDecl.Type = sym.nominal
			}
			a.typeSymbols[name] = sym
			a.typeOrder = append(a.typeOrder, sym)
			pkg.Types = append(pkg.Types, hirDecl)
			a.symbols.AddType(hirDecl)
		case *ast.TraitDecl:
			a.validateAttrs(decl.Attrs, decl)
			name := decl.Name.Text
			if defined[name] {
				diag := report.NewError(
					decl.Name.Pos, report.DuplicateDeclaration,
					"top-level declaration `%s` is already defined", name,
				)
				if prev, ok := declPositions[name]; ok && prev.Source != nil {
					diag.WithLabel(prev, "previous definition is here")
				}
				a.reporter.Report(diag)
				continue
			}
			defined[name] = true
			declPositions[name] = decl.Name.Pos
			if len(decl.TypeParams) > 0 {
				tmpl := &genericTrait{owner: a, pkg: pkg, decl: decl, name: name, params: decl.TypeParams, where: decl.Where, packagePath: a.packagePath}
				if !a.validateGenericParams(tmpl.params) {
					continue
				}
				a.genericTraits[name] = tmpl
				a.genericTraitOrder = append(a.genericTraitOrder, tmpl)
				a.traitSymbols[name] = &traitSymbol{decl: decl, generic: tmpl}
				continue
			}
			hirTrait := &hir.Trait{
				Name:        name,
				NamePos:     decl.Name.Pos,
				Pos:         decl.Position(),
				Pub:         decl.Pub,
				PackagePath: a.packagePath,
			}
			a.traitSymbols[name] = &traitSymbol{decl: decl, hir: hirTrait}
			a.traitOrder = append(a.traitOrder, a.traitSymbols[name])
			pkg.Traits = append(pkg.Traits, hirTrait)
			a.symbols.AddTrait(hirTrait)
		case *ast.ImplDecl:
			a.validateAttrs(decl.Attrs, decl)
			a.pendingImpls = append(a.pendingImpls, decl)
		case *ast.UseDecl:
			a.validateAttrs(decl.Attrs, decl)
		}
	}

	// 处理 use 导入。
	for _, fileDecl := range file.Decls {
		if use, ok := fileDecl.(*ast.UseDecl); ok {
			a.processUse(use, defined)
		}
	}
	// 自动导入标准库 prelude；本地顶层声明与显式导入优先。
	a.injectPreludeExports(defined)

	// 在解析类型/签名/方法体之前校验泛型模板的顶层结构，并登记全部泛型 impl
	// 模板，使 Copy/Drop 等 marker 在首次实例化类型时就已可见。
	a.validateGenericTemplates()
	a.registerGenericImplTemplates(pkg)

	// 阶段二：解析所有类型声明（按需递归解析依赖）。
	for _, sym := range a.typeOrder {
		a.resolveTypeSymbol(sym, sym.decl.Name.Pos)
	}

	for _, tmpl := range a.genericFuncOrder {
		a.validateConstParamTypes(tmpl.params)
	}
	for _, tmpl := range a.genericTypeOrder {
		a.validateConstParamTypes(tmpl.params)
	}
	for _, tmpl := range a.genericTraitOrder {
		a.validateConstParamTypes(tmpl.params)
	}

	for _, sym := range a.traitOrder {
		a.resolveTrait(sym)
	}
	a.checkTraitCycles()

	// 阶段三：解析函数签名与常量类型标注。
	for _, item := range pendingFns {
		decl := item.decl
		fn := item.fn
		if decl.Result != nil {
			if resultType := a.resolveTypeExprAt(decl.Result, typePosForbidden); resultType != nil {
				fn.Result = resultType
			} else {
				fn.Result = nil
			}
		}
		seenParams := make(map[string]reader.Position, len(decl.Params))
		for _, param := range decl.Params {
			if param.Name.Kind == token.Self {
				a.reporter.Report(report.NewError(
					param.Name.Pos, report.InvalidSelfContext,
					"`self` is only allowed as a receiver in trait or impl methods",
				).WithHelp("rename this parameter or move the function into a trait implementation"))
				continue
			}
			paramType := a.resolveTypeExprAt(param.Type, typePosParam)
			if paramType == nil {
				continue
			}
			if types.Equal(paramType, types.UnitType) {
				a.reporter.Report(report.NewError(
					param.Type.Position(), report.UnitNotReturnType,
					"unit is only allowed as a function return type",
				).WithHelp("remove `unit` from this parameter; parameters must have a value type"))
				continue
			}
			if prev, exists := seenParams[param.Name.Text]; exists {
				diag := report.NewError(
					param.Name.Pos, report.DuplicateParameter,
					"parameter `%s` is already defined", param.Name.Text,
				)
				if prev.Source != nil {
					diag.WithLabel(prev, "previous parameter is here")
				}
				a.reporter.Report(diag)
				continue
			}
			seenParams[param.Name.Text] = param.Name.Pos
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
			a.reporter.Report(report.NewError(
				decl.Name.Pos, report.InvalidMainSignature,
				"`main` must have signature `fn main()`",
			).WithHelp("remove parameters and the explicit return type from `main`"))
		}
		if fn.External || fn.ExportSymbol != "" {
			a.validateABIFunction(fn, decl)
		}
	}

	for _, sym := range a.constsOrder {
		if !sym.typeResolved {
			a.resolveConstType(sym)
		}
	}

	if !hasMain && a.packagePath == "" {
		a.reporter.Report(report.NewError(
			file.EOF.Pos, report.MissingMain,
			"program has no `main` function",
		).WithHelp("define a top-level `fn main() {}` entry point"))
	}

	a.ensurePendingImplsProcessed(pkg)
	a.checkGenericCopyImpls()
	a.refreshGenericTypeMarkers()
	a.checkGenericImplAssocBounds()
	a.checkConcreteImpls()
	a.refreshGenericTypeMarkers()
	a.applyGenericMarkerImplsToConcreteTargets()
	a.checkGenericImplSupertraits()
	a.checkCopyDropConflicts()
	a.checkImplTraitWhere()
	a.checkGenericImplTraitWhere()

	for _, sym := range a.globalsOrder {
		a.resolveGlobal(sym)
	}

	for _, sym := range a.constsOrder {
		if sym.state == constUnvisited {
			a.resolveConst(sym)
		}
	}

	for len(a.pendingTraitMethods) > 0 {
		item := a.pendingTraitMethods[0]
		a.pendingTraitMethods = a.pendingTraitMethods[1:]
		a.analyzePendingTraitMethod(item)
	}

	for len(a.pendingImplMethods) > 0 {
		item := a.pendingImplMethods[0]
		a.pendingImplMethods = a.pendingImplMethods[1:]
		a.analyzePendingImplMethod(item)
	}

	for _, item := range pendingFns {
		if item.decl.Body == nil {
			if !item.attrs.importPresent {
				a.reporter.Report(report.NewError(
					item.decl.Name.Pos, report.MissingFunctionBody,
					"function `%s` requires a body", item.fn.Name,
				).WithHelp("add `{ ... }` or declare it with `@import(c_symbol)`"))
			}
			item.fn.Body = &hir.Block{Pos: item.decl.Position(), Type: types.UnitType, Stmts: []hir.Stmt{}}
			continue
		}
		a.analyzePendingFunction(item.decl, item.fn)
	}
	a.instantiateConcreteGenericTraitRefs(file)
	if !a.projectMode {
		validateGenericTraitDefaultsAcross([]*Analyzer{a})
		if !a.reporter.HasErrors() {
			if !a.applyAllGenericMarkerFixpoint() {
				a.reporter.Report(report.NewError(
					reader.Position{}, report.Code("internal-error"),
					"internal error: generic marker fixpoint did not converge",
				))
			}
		}
		a.syncHiddenFunctions()
		a.filterValidationMetadata()
		a.runFinalPasses(pkg)
	}
	a.hasNewFunctions = false
	a.symbols.RegisterPackage(pkg)
	return pkg
}

// runFinalPasses 运行依赖完整 HIR 的闭包/约束/移动/借用检查。
// 每个阶段仅在之前没有错误时运行，避免在无效 HIR 上产生级联诊断；
// 各阶段也供项目级跨包泛型实例化后对新增函数补跑。
func (a *Analyzer) runFinalPasses(pkg *hir.Package) {
	if pkg == nil || a.reporter.HasErrors() {
		return
	}
	// 仅验证的默认方法体及其闭包只在最终检查阶段临时进入包视图，
	// 检查结束后立即剥离，既运行移动/借用/闭包检查又不进入代码生成。
	restoreValidation := a.installValidationFunctions(pkg)
	defer restoreValidation()
	a.analyzeClosures(pkg)
	if a.reporter.HasErrors() {
		return
	}
	a.checkMoves(pkg)
	if a.reporter.HasErrors() {
		return
	}
	a.checkBorrows(pkg)
}

func (a *Analyzer) analyzeFunctionBody(decl *ast.FnDecl, fn *hir.Function) *hir.Block {
	a.recordFunctionAssumptions(fn)
	if fn != nil && a.validationOnlyDepth == 0 && a.isValidationActive(fn) {
		restoreValidation := a.enterValidationOnlyContext()
		defer restoreValidation()
	}
	a.markCompileTimeFunction(fn)
	if fn != nil && fn.CompileTimeOnly {
		a.compileTimeDepth++
		defer func() { a.compileTimeDepth-- }()
	}
	scope := newLocalScope(nil)
	prevFn := a.currentFunction
	a.currentFunction = fn
	defer func() { a.currentFunction = prevFn }()
	for _, param := range fn.Params {
		scope.bindings[param.Local.Name] = &binding{local: param.Local, owner: fn, exempt: true}
		scope.order = append(scope.order, scope.bindings[param.Local.Name])
	}
	prevLoops := a.loops
	a.loops = nil
	defer func() { a.loops = prevLoops }()
	mark := a.reporter.Mark()
	body := a.analyzeBlock(decl.Body, scope, expectation{}, false)
	if decl.Result != nil && fn.Result != nil && !mark.Changed() {
		if blockFlow(body).canFallthrough {
			diag := report.NewError(
				tailPosition(decl.Body), report.MissingReturn,
				"function `%s` with return type `%s` must return on all paths", functionDisplayName(fn), fn.Result,
			).WithHelp("ensure every path ends with an explicit `return` statement")
			if fn.NamePos.Source != nil {
				diag.WithLabel(fn.NamePos, "function declared to return `%s` here", fn.Result)
			}
			a.reporter.Report(diag)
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

func (a *Analyzer) analyzeBlock(block *ast.Block, scope *localScope, expected expectation, tailUsed bool) *hir.Block {
	restoreScope := a.swapScope(scope)
	defer restoreScope()

	result := &hir.Block{Pos: block.Position(), Type: types.UnitType, Stmts: []hir.Stmt{}}
	terminated := false
	for i, stmt := range block.Stmts {
		isTail := i == len(block.Stmts)-1 && !terminated
		var tailExpected expectation
		if isTail {
			tailExpected = expected
		}
		switch s := stmt.(type) {
		case *ast.BlockStmt:
			childScope := newLocalScope(scope)
			nested := a.analyzeBlock(s.Block, childScope, tailExpected, isTail && tailUsed)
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
				a.reporter.Report(report.NewError(
					s.Continue.Pos, report.ContinueOutsideLoop,
					"`continue` is only allowed inside a loop",
				).WithHelp("move `continue` into the body of a `for` loop"))
			} else {
				result.Stmts = append(result.Stmts, &hir.ContinueStmt{Pos: s.Position()})
			}
			result.Type = types.NeverType
			terminated = true
		case *ast.ExprStmt:
			value, typ := a.analyzeExprWith(s.Value, tailExpected)
			if value != nil {
				result.Stmts = append(result.Stmts, &hir.ExprStmt{Value: value, Type: typ, Pos: s.Position()})
			}
			if a.typeCtx.IsMustUse(typ) && (!isTail || !tailUsed) {
				diag := report.NewError(
					s.Position(), report.UnusedMustUse,
					"value of `@must_use` type `%s` is discarded", typ,
				).WithHelp("bind the value, return it, handle it with `match`, or explicitly discard it with `let _ = ...`")
				a.reporter.Report(diag)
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
