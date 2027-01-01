package analyze

import (
	"sort"
	"strings"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
)

type PackageInput struct {
	Path string
	File *ast.File
}

type exportedType struct {
	Type types.Type
	Pub  bool
}

type packageExports struct {
	Path             string
	Functions        map[string]*hir.Function
	GenericFunctions map[string]*genericFn
	Consts           map[string]*hir.Const
	Globals          map[string]*hir.Global
	Types            map[string]exportedType
	GenericTypes     map[string]*genericType
	Traits           map[string]*hir.Trait
	GenericTraits    map[string]*genericTrait
}

func (a *Analyzer) buildPackageExports(pkg *hir.Package) *packageExports {
	exp := &packageExports{
		Path:             pkg.Path,
		Functions:        make(map[string]*hir.Function),
		GenericFunctions: make(map[string]*genericFn),
		Consts:           make(map[string]*hir.Const),
		Globals:          make(map[string]*hir.Global),
		Types:            make(map[string]exportedType),
		GenericTypes:     make(map[string]*genericType),
		Traits:           make(map[string]*hir.Trait),
		GenericTraits:    make(map[string]*genericTrait),
	}
	for name, tmpl := range a.genericFuncs {
		exp.GenericFunctions[name] = tmpl
	}
	for name, tmpl := range a.genericTypes {
		exp.GenericTypes[name] = tmpl
	}
	for name, tmpl := range a.genericTraits {
		exp.GenericTraits[name] = tmpl
	}
	for _, fn := range pkg.Functions {
		exp.Functions[fn.Name] = fn
	}
	for _, sym := range a.constsOrder {
		if sym.hir.Type != nil && sym.state == constDone {
			exp.Consts[sym.hir.Name] = sym.hir
		}
	}
	for _, sym := range a.globalsOrder {
		if sym.hir.Type != nil && sym.resolved && !sym.failed {
			exp.Globals[sym.hir.Name] = sym.hir
		}
	}
	for _, sym := range a.typeOrder {
		if sym.resolved != nil && sym.hir != nil {
			exp.Types[sym.hir.Name] = exportedType{Type: sym.resolved, Pub: sym.hir.Pub}
		}
	}
	for _, trait := range pkg.Traits {
		exp.Traits[trait.Name] = trait
	}
	a.populatePreludeBuiltinExports(exp, pkg)
	return exp
}

// AnalyzePackages 按依赖优先顺序分析多个包并合并为可供后端的程序
func AnalyzePackages(inputs []PackageInput, reporter *report.Reporter) *hir.Program {
	return AnalyzePackagesWithPrelude(inputs, nil, reporter)
}

// AnalyzePackagesWithPrelude 分析多个包，并把指定包路径的公开声明自动导入每个包。
func AnalyzePackagesWithPrelude(inputs []PackageInput, preludePaths []string, reporter *report.Reporter) *hir.Program {
	exports := make(map[string]*packageExports)
	typeCtx := types.NewContext()
	symbols := hir.NewSymbolTable()
	program := &hir.Program{Types: typeCtx, Symbols: symbols}
	preludeSet := make(map[string]bool, len(preludePaths))
	for _, p := range preludePaths {
		if p != "" {
			preludeSet[p] = true
		}
	}
	var preludeExports []*packageExports
	var analyzers []*Analyzer
	methodStore := &genericMethodStore{}
	implStore := &genericImplStore{}
	traitStore := newTraitDeclStore()
	typeMeta := newTypeMetaStore()
	validationRegistry := newValidationRegistry()
	for _, input := range inputs {
		a := newAnalyzer(reporter, typeCtx, symbols)
		a.projectMode = true
		a.typeMeta = typeMeta
		analyzers = append(analyzers, a)
		a.genericMethodStore = methodStore
		a.genericImplStore = implStore
		a.traitDeclStore = traitStore
		a.validationRegistry = validationRegistry
		validationRegistry.registerAnalyzer(a)
		a.packagePath = input.Path
		a.projectPackages = exports
		a.preludeExports = append([]*packageExports(nil), preludeExports...)
		var globalImpls []*hir.TraitImpl
		var globalMethods []*hir.Method
		for _, prev := range program.Packages {
			if prev == nil {
				continue
			}
			globalImpls = mergeTraitImpls(globalImpls, prev.Impls)
			globalMethods = mergeMethods(globalMethods, prev.Methods)
		}
		a.globalImpls = globalImpls
		a.globalMethods = globalMethods
		pkg := a.Analyze(input.File)
		pkg.Path = input.Path
		if input.Path == "" {
			for _, fn := range pkg.Functions {
				if fn.Name == "main" {
					program.Main = fn
					break
				}
			}
		}
		exp := a.buildPackageExports(pkg)
		exports[input.Path] = exp
		if preludeSet[input.Path] {
			preludeExports = append(preludeExports, exp)
		}
		program.Packages = append(program.Packages, pkg)
	}
	validateGenericTraitDefaultsAcross(analyzers)
	if !applyProjectMarkerFixpoint(analyzers) {
		reporter.Report(report.NewError(
			reader.Position{}, report.Code("internal-error"),
			"internal error: generic marker fixpoint did not converge",
		))
		filterValidationMetadataAcross(analyzers)
		return program
	}
	if !syncValidationHiddenFunctions(analyzers, validationRegistry) {
		reporter.Report(report.NewError(
			reader.Position{}, report.Code("internal-error"),
			"internal error: hidden function synchronization did not converge",
		))
		filterValidationMetadataAcross(analyzers)
		return program
	}
	filterValidationMetadataAcross(analyzers)
	if !reporter.HasErrors() {
		for _, a := range analyzers {
			if a == nil || a.pkg == nil {
				continue
			}
			a.hasNewFunctions = false
			a.runFinalPasses(a.pkg)
			if reporter.HasErrors() {
				break
			}
		}
	}
	return program
}

// injectPreludeExports 将预导入包的公开声明加入当前包的名称查找表；
// 本地声明与显式 use 别名优先，不会被覆盖。
func (a *Analyzer) injectPreludeExports(localDefined map[string]bool) {
	if len(a.preludeExports) == 0 {
		return
	}
	blocked := func(name string) bool {
		if name == "" || localDefined[name] {
			return true
		}
		if _, ok := a.imports[name]; ok {
			return true
		}
		if _, ok := a.globFunctions[name]; ok {
			return true
		}
		if _, ok := a.globConsts[name]; ok {
			return true
		}
		if _, ok := a.globGlobals[name]; ok {
			return true
		}
		if _, ok := a.globTypes[name]; ok {
			return true
		}
		if _, ok := a.globTraits[name]; ok {
			return true
		}
		if _, ok := a.globGenericFuncs[name]; ok {
			return true
		}
		if _, ok := a.globGenericTypes[name]; ok {
			return true
		}
		if _, ok := a.globGenericTraits[name]; ok {
			return true
		}
		return false
	}
	for _, exp := range a.preludeExports {
		if exp == nil || exp.Path == a.packagePath {
			continue
		}
		for name, fn := range exp.Functions {
			if fn.Pub && !blocked(name) {
				a.globFunctions[name] = fn
			}
		}
		for name, tmpl := range exp.GenericFunctions {
			if tmpl != nil && tmpl.decl != nil && tmpl.decl.Pub && !blocked(name) {
				a.globGenericFuncs[name] = tmpl
			}
		}
		for name, c := range exp.Consts {
			if c.Pub && !blocked(name) {
				a.globConsts[name] = c
			}
		}
		for name, g := range exp.Globals {
			if g.Pub && !blocked(name) {
				a.globGlobals[name] = g
			}
		}
		for name, typ := range exp.Types {
			if typ.Pub && !blocked(name) {
				a.globTypes[name] = typ.Type
			}
		}
		for name, tmpl := range exp.GenericTypes {
			if tmpl != nil && tmpl.decl != nil && tmpl.decl.Pub && !blocked(name) {
				a.globGenericTypes[name] = tmpl
			}
		}
		for name, tr := range exp.Traits {
			if tr.Pub && !blocked(name) {
				a.globTraits[name] = tr
			}
		}
		for name, tmpl := range exp.GenericTraits {
			if genericTraitExported(tmpl) && !blocked(name) {
				a.globGenericTraits[name] = tmpl
			}
		}
	}
}

func pathPosition(segments []token.Token) reader.Position {
	return reader.Mix(segments[0].Pos, segments[len(segments)-1].Pos)
}

func (a *Analyzer) resolvePackagePrefix(segments []token.Token) (*packageExports, bool) {
	if len(segments) == 0 {
		return nil, false
	}
	if len(segments) == 1 {
		if exp, ok := a.imports[segments[0].Text]; ok {
			return exp, true
		}
	}
	names := make([]string, len(segments))
	for i := range names {
		names[i] = segments[i].Text
	}
	exp, ok := a.projectPackages[strings.Join(names, "/")]
	return exp, ok
}

// resolveExternalEnumPath 将 `pkg::...::Type::Variant`（含单段包路径与 import 别名）
// 拆为外部包导出表、类型与变体 token。包前缀统一由 resolvePackagePrefix 解析。
func (a *Analyzer) resolveExternalEnumPath(path []token.Token) (*packageExports, token.Token, token.Token, bool) {
	if len(path) < 3 {
		return nil, token.Token{}, token.Token{}, false
	}
	exp, ok := a.resolvePackagePrefix(path[:len(path)-2])
	if !ok {
		return nil, token.Token{}, token.Token{}, false
	}
	return exp, path[len(path)-2], path[len(path)-1], true
}

func (a *Analyzer) resolveExternalPackage(segments []token.Token) (*packageExports, token.Token, bool) {
	if len(segments) < 2 {
		return nil, token.Token{}, false
	}
	exp, ok := a.resolvePackagePrefix(segments[:len(segments)-1])
	if !ok {
		return nil, token.Token{}, false
	}
	return exp, segments[len(segments)-1], true
}

func (a *Analyzer) analyzeExternalValue(segments []token.Token, pos reader.Position) (hir.Expr, types.Type) {
	exp, nameTok, ok := a.resolveExternalPackage(segments)
	if !ok {
		path := strings.Join(tokenTexts(segments[:len(segments)-1]), "::")
		diag := report.NewError(
			pathPosition(segments), report.UnknownPath,
			"unknown package path `%s`", path,
		)
		a.addDidYouMean(diag, path, a.packageCandidates())
		a.reporter.Report(diag)
		return nil, nil
	}
	if c, ok := exp.Consts[nameTok.Text]; ok {
		if !c.Pub {
			a.reporter.Report(report.NewError(
				pathPosition(segments), report.PrivateItem,
				"constant `%s` in package `%s` is private", nameTok.Text, exp.Path,
			).WithHelp("mark the constant with `pub` or use it inside its declaring package"))
			return nil, nil
		}
		return &hir.ConstRef{Pos: pos, Target: c.Key(), Type: c.Type, Value: c.Value}, c.Type
	}
	if g, ok := exp.Globals[nameTok.Text]; ok {
		if !g.Pub {
			a.reporter.Report(report.NewError(
				pathPosition(segments), report.PrivateItem,
				"global variable `%s` in package `%s` is private", nameTok.Text, exp.Path,
			).WithHelp("mark the global variable with `pub` or use it inside its declaring package"))
			return nil, nil
		}
		return &hir.GlobalRef{Pos: pos, Target: g.Key(), Type: g.Type}, g.Type
	}
	if fn, ok := exp.Functions[nameTok.Text]; ok {
		if !fn.Pub {
			a.reporter.Report(report.NewError(
				pathPosition(segments), report.PrivateItem,
				"function `%s` in package `%s` is private", nameTok.Text, exp.Path,
			).WithHelp("mark the function with `pub` or use it inside its declaring package"))
			return nil, nil
		}
		if !a.checkFunctionValueABI(fn, pos) {
			return nil, nil
		}
		ft := a.functionTypeOf(fn)
		return &hir.FunctionValueExpr{Pos: pos, Target: fn.Key(), Type: ft}, ft
	}
	diag := report.NewError(
		pathPosition(segments), report.UnknownPath,
		"package `%s` has no declaration `%s`", exp.Path, nameTok.Text,
	)
	names := mapKeys(exp.Consts)
	names = append(names, mapKeys(exp.Globals)...)
	names = append(names, mapKeys(exp.Functions)...)
	names = append(names, mapKeys(exp.Types)...)
	names = append(names, mapKeys(exp.Traits)...)
	a.addDidYouMean(diag, nameTok.Text, names)
	addAvailableNames(diag, "declarations in this package", names)
	a.reporter.Report(diag)
	return nil, nil
}

func tokenTexts(segments []token.Token) []string {
	result := make([]string, len(segments))
	for i, seg := range segments {
		result[i] = seg.Text
	}
	return result
}

type exportedItem struct {
	name         string
	kind         int // 0 func, 1 const, 2 type, 3 trait, 4 global, 5 generic fn, 6 generic type, 7 generic trait
	fn           *hir.Function
	c            *hir.Const
	g            *hir.Global
	typ          types.Type
	trait        *hir.Trait
	genericFn    *genericFn
	genericType  *genericType
	genericTrait *genericTrait
}

func (a *Analyzer) processUse(use *ast.UseDecl, localNames map[string]bool) {
	parts := make([]string, len(use.Path))
	for i, seg := range use.Path {
		parts[i] = seg.Text
	}
	pkgPath := strings.Join(parts, "/")
	exp, ok := a.projectPackages[pkgPath]
	if !ok {
		displayPath := strings.Join(parts, "::")
		diag := report.NewError(
			pathPosition(use.Path), report.UnknownPath,
			"unknown package path `%s`", displayPath,
		)
		a.addDidYouMean(diag, displayPath, a.packageCandidates())
		a.reporter.Report(diag)
		return
	}
	if use.Glob {
		var items []exportedItem
		for name, fn := range exp.Functions {
			if fn.Pub {
				items = append(items, exportedItem{name: name, kind: 0, fn: fn})
			}
		}
		for name, tmpl := range exp.GenericFunctions {
			if tmpl != nil && tmpl.decl != nil && tmpl.decl.Pub {
				items = append(items, exportedItem{name: name, kind: 5, genericFn: tmpl})
			}
		}
		for name, c := range exp.Consts {
			if c.Pub {
				items = append(items, exportedItem{name: name, kind: 1, c: c})
			}
		}
		for name, g := range exp.Globals {
			if g.Pub {
				items = append(items, exportedItem{name: name, kind: 4, g: g})
			}
		}
		for name, t := range exp.Types {
			if t.Pub {
				items = append(items, exportedItem{name: name, kind: 2, typ: t.Type})
			}
		}
		for name, tmpl := range exp.GenericTypes {
			if tmpl != nil && tmpl.decl != nil && tmpl.decl.Pub {
				items = append(items, exportedItem{name: name, kind: 6, genericType: tmpl})
			}
		}
		for name, tr := range exp.Traits {
			if tr.Pub {
				items = append(items, exportedItem{name: name, kind: 3, trait: tr})
			}
		}
		for name, tmpl := range exp.GenericTraits {
			if genericTraitExported(tmpl) {
				items = append(items, exportedItem{name: name, kind: 7, genericTrait: tmpl})
			}
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i].name != items[j].name {
				return items[i].name < items[j].name
			}
			return items[i].kind < items[j].kind
		})
		for _, item := range items {
			conflict := localNames[item.name]
			if !conflict {
				_, conflict = a.imports[item.name]
			}
			if !conflict {
				_, conflict = a.globConsts[item.name]
			}
			if !conflict {
				_, conflict = a.globGlobals[item.name]
			}
			if !conflict {
				_, conflict = a.globFunctions[item.name]
			}
			if !conflict {
				_, conflict = a.globTypes[item.name]
			}
			if !conflict {
				_, conflict = a.globTraits[item.name]
			}
			if !conflict {
				_, conflict = a.globGenericFuncs[item.name]
			}
			if !conflict {
				_, conflict = a.globGenericTypes[item.name]
			}
			if !conflict {
				_, conflict = a.globGenericTraits[item.name]
			}
			if conflict {
				a.reporter.Report(report.NewError(
					use.Position(), report.ImportConflict,
					"imported name `%s` conflicts with an existing name", item.name,
				).WithHelp("rename the local declaration or import the package with an explicit `as` alias"))
				continue
			}
			switch item.kind {
			case 0:
				a.globFunctions[item.name] = item.fn
			case 1:
				a.globConsts[item.name] = item.c
			case 2:
				a.globTypes[item.name] = item.typ
			case 3:
				a.globTraits[item.name] = item.trait
			case 4:
				a.globGlobals[item.name] = item.g
			case 5:
				a.globGenericFuncs[item.name] = item.genericFn
			case 6:
				a.globGenericTypes[item.name] = item.genericType
			case 7:
				a.globGenericTraits[item.name] = item.genericTrait
			}
		}
		return
	}
	aliasTok := use.Path[len(use.Path)-1]
	if use.As.Kind == token.As {
		aliasTok = use.Alias
	}
	alias := aliasTok.Text
	conflict := localNames[alias]
	if !conflict {
		_, conflict = a.imports[alias]
	}
	if !conflict {
		_, conflict = a.globConsts[alias]
	}
	if !conflict {
		_, conflict = a.globGlobals[alias]
	}
	if !conflict {
		_, conflict = a.globFunctions[alias]
	}
	if !conflict {
		_, conflict = a.globTypes[alias]
	}
	if !conflict {
		_, conflict = a.globTraits[alias]
	}
	if !conflict {
		_, conflict = a.globGenericFuncs[alias]
	}
	if !conflict {
		_, conflict = a.globGenericTypes[alias]
	}
	if !conflict {
		_, conflict = a.globGenericTraits[alias]
	}
	if conflict {
		a.reporter.Report(report.NewError(
			aliasTok.Pos, report.ImportConflict,
			"import alias `%s` conflicts with an existing name", alias,
		).WithHelp("choose a different alias with `as`, for example `use %s as other`", strings.Join(parts, "::")))
		return
	}
	a.imports[alias] = exp
}

func genericTraitExported(tmpl *genericTrait) bool {
	if tmpl == nil {
		return false
	}
	if tmpl.builtin {
		return tmpl.decl == nil || tmpl.decl.Pub
	}
	return tmpl.decl != nil && tmpl.decl.Pub
}
