package codegen

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/mangle"
	"github.com/kkkunny/Sim/compiler/runtime"
	"github.com/kkkunny/Sim/compiler/symbol"
	"github.com/kkkunny/Sim/compiler/types"
	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
)

type value = llvm.Value[llvm.DynT]

// Generate 将全部 LIR 包合并到一个 module 中生成并验证。
// 调用方拥有 ctx 和 module，并负责在生成前把目标布局应用到 module。
func Generate(ctx *llvm.Context, module *ir.Module, program *lir.Program) error {
	return GenerateWithOptions(ctx, module, program, DefaultOptions())
}

func GenerateWithOptions(ctx *llvm.Context, module *ir.Module, program *lir.Program, opts Options) error {
	prepared, err := PrepareProgram(program)
	if err != nil {
		return err
	}
	// PrepareProgram 刚刚完成完整验证并建立快照，其间没有可观察修改点，直接生成即可。
	return prepared.generateValidated(ctx, module, prepared.allFunctions, prepared.allGlobals, true, false, opts)
}

// GeneratePackageWithOptions 只把指定 LIR 包生成到一个 module 中；
// 跨包函数/全局通过外部声明引用，便于按包输出目标文件并链接。
func GeneratePackageWithOptions(ctx *llvm.Context, module *ir.Module, program *lir.Program, pkg *lir.Package, opts Options) error {
	if program == nil {
		return fmt.Errorf("missing LIR program")
	}
	if pkg == nil {
		return fmt.Errorf("missing LIR package")
	}
	prepared, err := PrepareProgram(program)
	if err != nil {
		return err
	}
	return prepared.generatePackage(ctx, module, pkg, opts, packageNoValidation)
}

// preparedPackageSnapshot 记录准备阶段某个 LIR 包的路径与函数/全局条目快照，
// 用于在 GeneratePackage 时检测准备后发生的删除、新增、跨包移动或路径修改。
type preparedPackageSnapshot struct {
	path      string
	functions []*lir.Function
	globals   []*lir.Global
}

type preparedLocalSnapshot struct {
	id   lir.LocalID
	name string
	typ  types.Type
}

type preparedFunctionSnapshot struct {
	symbol       symbol.Key
	name         string
	hasEnv       bool
	external     bool
	importSymbol string
	exportSymbol string
	params       []lir.LocalID
	result       types.Type
	locals       []preparedLocalSnapshot
	fingerprint  uint64
}

type preparedGlobalSnapshot struct {
	symbol          symbol.Key
	name            string
	typ             types.Type
	mutable         bool
	external        bool
	importSymbol    string
	hasInit         bool
	init            lir.ConstValue
	typeFingerprint uint64
}

// PreparedProgram 缓存整个 LIR 程序的函数/全局索引、ABI 回调目标扫描结果等
// 全程序分析数据，供单模块生成或 Backend 按包生成多个模块时复用。
// 准备后程序按快照视为不可变：Generate/GeneratePackage 会验证成员、条目、
// 语义字段、类型槽与 ABI 回调目标没有漂移，再进入代码生成。
type PreparedProgram struct {
	program                *lir.Program
	typesCtx               *types.Context
	mainFn                 *lir.Function
	packageOrder           []*lir.Package
	packages               map[*lir.Package]*preparedPackageSnapshot
	allFunctions           []*lir.Function
	allGlobals             []*lir.Global
	lirFunctions           map[symbol.Key]*lir.Function
	lirGlobals             map[symbol.Key]*lir.Global
	functionSnapshots      map[*lir.Function]*preparedFunctionSnapshot
	globalSnapshots        map[*lir.Global]*preparedGlobalSnapshot
	dropGlues              map[string]symbol.Key
	dropTypes              map[string]bool
	abiCallbackTargets     map[symbol.Key]bool
	packageCallbackTargets map[*lir.Package]map[symbol.Key]bool
	fingerprint            uint64
}

// PrepareProgram 为 LIR 程序建立可复用的代码生成索引。它总是执行完整的 lir.Verify，
// 拒绝无效指令引用、类型契约或节点接口，并计算一次程序语义指纹作为后续快照基准。
func PrepareProgram(program *lir.Program) (*PreparedProgram, error) {
	prepared, err := prepareProgramStructure(program)
	if err != nil {
		return nil, err
	}
	fingerprint, err := lir.VerifyWithFingerprint(program)
	if err != nil {
		return nil, err
	}
	_, fnFingerprints, globalFingerprints, ok := lir.VerifiedSnapshot(program)
	if !ok {
		return nil, fmt.Errorf("LIR program verification snapshot missing after Verify")
	}
	prepared.finishPrepare(fingerprint, fnFingerprints, globalFingerprints)
	return prepared, nil
}

// PrepareVerifiedProgram 为已经通过 lir.Verify 验证的程序建立代码生成索引，复用
// Verify 记录的指纹与逐函数/全局类型摘要，不再重复完整验证。若程序尚无验证快照，
// 则回退到完整校验的 PrepareProgram。准备前会先比较当前程序与 Verify 期指纹及
// 函数/全局成员集合；验证后发生的任何结构、路径、析构元数据或函数体修改都会被
// 拒绝，避免把修改后的状态错误地采纳为新的准备期基线。
func PrepareVerifiedProgram(program *lir.Program) (*PreparedProgram, error) {
	fingerprint, fnFingerprints, globalFingerprints, verified := lir.VerifiedSnapshot(program)
	if !verified {
		return PrepareProgram(program)
	}
	if current := lir.Fingerprint(program); current != fingerprint {
		return nil, fmt.Errorf("LIR program changed after verify")
	}
	prepared, err := prepareProgramStructure(program)
	if err != nil {
		return nil, err
	}
	if err := prepared.validateVerifiedMembership(fnFingerprints, globalFingerprints); err != nil {
		return nil, err
	}
	prepared.finishPrepare(fingerprint, fnFingerprints, globalFingerprints)
	return prepared, nil
}

func (p *PreparedProgram) validateVerifiedMembership(fnFingerprints map[*lir.Function]uint64, globalFingerprints map[*lir.Global]uint64) error {
	if len(fnFingerprints) != len(p.allFunctions) {
		return fmt.Errorf("LIR program function membership changed after verify")
	}
	for _, fn := range p.allFunctions {
		if _, ok := fnFingerprints[fn]; !ok {
			return fmt.Errorf("LIR function %s changed after verify", fn.Symbol)
		}
	}
	if len(globalFingerprints) != len(p.allGlobals) {
		return fmt.Errorf("LIR program global membership changed after verify")
	}
	for _, g := range p.allGlobals {
		if _, ok := globalFingerprints[g]; !ok {
			return fmt.Errorf("LIR global %s changed after verify", g.Symbol)
		}
	}
	return nil
}

func prepareProgramStructure(program *lir.Program) (*PreparedProgram, error) {
	if program == nil {
		return nil, fmt.Errorf("missing LIR program")
	}
	if program.Types == nil {
		return nil, fmt.Errorf("LIR program has no type context")
	}
	if program.Main == nil {
		return nil, fmt.Errorf("LIR program has no main function")
	}
	allFunctions := make([]*lir.Function, 0, len(program.Functions()))
	seenSymbols := make(map[symbol.Key]bool, cap(allFunctions))
	lirFunctions := make(map[symbol.Key]*lir.Function, cap(allFunctions))
	var allGlobals []*lir.Global
	seenGlobalSymbols := make(map[symbol.Key]bool)
	lirGlobals := make(map[symbol.Key]*lir.Global)
	packageOrder := append([]*lir.Package(nil), program.Packages...)
	packageSnapshots := make(map[*lir.Package]*preparedPackageSnapshot, len(program.Packages))
	functionSnapshots := make(map[*lir.Function]*preparedFunctionSnapshot)
	globalSnapshots := make(map[*lir.Global]*preparedGlobalSnapshot)
	for i, pkg := range program.Packages {
		if pkg == nil {
			return nil, fmt.Errorf("LIR program package %d is nil", i)
		}
		if _, duplicate := packageSnapshots[pkg]; duplicate {
			return nil, fmt.Errorf("duplicate LIR package pointer at index %d", i)
		}
		packageSnapshots[pkg] = &preparedPackageSnapshot{
			path:      pkg.Path,
			functions: append([]*lir.Function(nil), pkg.Functions...),
			globals:   append([]*lir.Global(nil), pkg.Globals...),
		}
		for j, fn := range pkg.Functions {
			if fn == nil {
				return nil, fmt.Errorf("LIR package %q function %d is nil", pkg.Path, j)
			}
			if seenSymbols[fn.Symbol] {
				return nil, fmt.Errorf("duplicate LIR function %s", fn.Symbol)
			}
			seenSymbols[fn.Symbol] = true
			lirFunctions[fn.Symbol] = fn
			allFunctions = append(allFunctions, fn)
			functionSnapshots[fn] = snapshotFunction(fn)
		}
		for k, g := range pkg.Globals {
			if g == nil {
				return nil, fmt.Errorf("LIR package %q global %d is nil", pkg.Path, k)
			}
			if seenGlobalSymbols[g.Symbol] {
				return nil, fmt.Errorf("duplicate LIR global %s", g.Symbol)
			}
			seenGlobalSymbols[g.Symbol] = true
			lirGlobals[g.Symbol] = g
			allGlobals = append(allGlobals, g)
			globalSnapshots[g] = snapshotGlobal(g)
		}
	}
	if lirFunctions[program.Main.Symbol] != program.Main {
		return nil, fmt.Errorf("main function %s is not declared in any package", program.Main.Symbol)
	}
	return &PreparedProgram{
		program:           program,
		typesCtx:          program.Types,
		mainFn:            program.Main,
		packageOrder:      packageOrder,
		packages:          packageSnapshots,
		allFunctions:      allFunctions,
		allGlobals:        allGlobals,
		lirFunctions:      lirFunctions,
		lirGlobals:        lirGlobals,
		functionSnapshots: functionSnapshots,
		globalSnapshots:   globalSnapshots,
		dropGlues:         cloneDropGlues(program.DropGlues),
		dropTypes:         cloneDropTypes(program.DropTypes),
	}, nil
}

func (p *PreparedProgram) finishPrepare(fingerprint uint64, fnFingerprints map[*lir.Function]uint64, globalFingerprints map[*lir.Global]uint64) {
	if fnFingerprints == nil {
		fnFingerprints = lir.FunctionFingerprints(p.program, p.allFunctions)
	}
	for _, fn := range p.allFunctions {
		snapshot := p.functionSnapshots[fn]
		if snapshot == nil {
			continue
		}
		// 若验证快照缺少该函数（验证后又新增），保留零摘要使后续校验拒绝。
		snapshot.fingerprint = fnFingerprints[fn]
	}
	if globalFingerprints == nil {
		globalFingerprints = lir.GlobalTypeFingerprints(p.program, p.allGlobals)
	}
	for _, g := range p.allGlobals {
		snapshot := p.globalSnapshots[g]
		if snapshot == nil {
			continue
		}
		// 若验证快照缺少该全局量（验证后又新增），保留零摘要使后续校验拒绝。
		snapshot.typeFingerprint = globalFingerprints[g]
	}
	p.packageCallbackTargets = make(map[*lir.Package]map[symbol.Key]bool, len(p.packageOrder))
	p.abiCallbackTargets = make(map[symbol.Key]bool)
	for _, pkg := range p.packageOrder {
		targets := collectABICallbackTargets(pkg.Functions, p.lirFunctions)
		p.packageCallbackTargets[pkg] = targets
		for key := range targets {
			p.abiCallbackTargets[key] = true
		}
	}
	p.fingerprint = fingerprint
}

func snapshotFunction(fn *lir.Function) *preparedFunctionSnapshot {
	locals := make([]preparedLocalSnapshot, len(fn.Locals))
	for i, local := range fn.Locals {
		locals[i] = preparedLocalSnapshot{id: local.ID, name: local.Name, typ: local.Type}
	}
	return &preparedFunctionSnapshot{
		symbol:       fn.Symbol,
		name:         fn.Name,
		hasEnv:       fn.HasEnv,
		external:     fn.External,
		importSymbol: fn.ImportSymbol,
		exportSymbol: fn.ExportSymbol,
		params:       append([]lir.LocalID(nil), fn.Params...),
		result:       fn.Result,
		locals:       locals,
	}
}

func snapshotGlobal(g *lir.Global) *preparedGlobalSnapshot {
	return &preparedGlobalSnapshot{
		symbol:       g.Symbol,
		name:         g.Name,
		typ:          g.Type,
		mutable:      g.Mutable,
		external:     g.External,
		importSymbol: g.ImportSymbol,
		hasInit:      g.HasInit,
		init:         cloneConstValue(g.Init),
	}
}

func cloneConstValue(v lir.ConstValue) lir.ConstValue {
	out := v
	if v.Elems != nil {
		out.Elems = make([]lir.ConstValue, len(v.Elems))
		for i, elem := range v.Elems {
			out.Elems[i] = cloneConstValue(elem)
		}
	}
	return out
}

func equalConstValue(a, b lir.ConstValue) bool {
	if a.Kind != b.Kind || a.Int != b.Int || a.Bool != b.Bool ||
		math.Float64bits(a.Float) != math.Float64bits(b.Float) ||
		a.Str != b.Str || a.VariantIndex != b.VariantIndex || len(a.Elems) != len(b.Elems) {
		return false
	}
	for i := range a.Elems {
		if !equalConstValue(a.Elems[i], b.Elems[i]) {
			return false
		}
	}
	return true
}

func cloneDropGlues(in map[string]symbol.Key) map[string]symbol.Key {
	if in == nil {
		return nil
	}
	out := make(map[string]symbol.Key, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cloneDropTypes(in map[string]bool) map[string]bool {
	if in == nil {
		return nil
	}
	out := make(map[string]bool, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func sameTypeSlot(a, b types.Type) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a == b
}

func (p *PreparedProgram) generateValidated(ctx *llvm.Context, module *ir.Module, localFns []*lir.Function, localGlobals []*lir.Global, includeMain bool, externalSimSymbols bool, opts Options) error {
	if p == nil || p.program == nil {
		return fmt.Errorf("missing LIR program")
	}
	return generate(ctx, module, p.program, p, localFns, localGlobals, includeMain, externalSimSymbols, opts)
}

// Generate 用已建立的程序索引把全部 LIR 生成到一个 module。
func (p *PreparedProgram) Generate(ctx *llvm.Context, module *ir.Module, opts Options) error {
	if p == nil || p.program == nil {
		return fmt.Errorf("missing LIR program")
	}
	if err := p.validatePreparedProgram(); err != nil {
		return err
	}
	return p.generateValidated(ctx, module, p.allFunctions, p.allGlobals, true, false, opts)
}

// Validate 重新验证当前 LIR 程序与准备阶段快照一致。
func (p *PreparedProgram) Validate() error {
	if p == nil || p.program == nil {
		return fmt.Errorf("missing LIR program")
	}
	return p.validatePreparedProgram()
}

type packageValidation uint8

const (
	packageNoValidation packageValidation = iota
	packageTargetValidation
	packageFullValidation
)

// GeneratePackage 用已建立的程序索引只生成指定 LIR 包对应的 module。
func (p *PreparedProgram) GeneratePackage(ctx *llvm.Context, module *ir.Module, pkg *lir.Package, opts Options) error {
	return p.generatePackage(ctx, module, pkg, opts, packageFullValidation)
}

// GeneratePackageValidated 按包生成 module，但只校验目标包快照与全局元数据，
// 不重新计算全程序指纹或扫描其他包函数体，因此按包生成的总成本与程序规模线性相关。
// 目标包的函数（含函数体/类型摘要）、全局量、ABI 回调目标与析构元数据仍会被校验，
// 防止生成过期或错误包内容。
func (p *PreparedProgram) GeneratePackageValidated(ctx *llvm.Context, module *ir.Module, pkg *lir.Package, opts Options) error {
	return p.generatePackage(ctx, module, pkg, opts, packageTargetValidation)
}

func (p *PreparedProgram) generatePackage(ctx *llvm.Context, module *ir.Module, pkg *lir.Package, opts Options, validation packageValidation) error {
	if p == nil || p.program == nil {
		return fmt.Errorf("missing LIR program")
	}
	if pkg == nil {
		return fmt.Errorf("missing LIR package")
	}
	snapshot, ok := p.packages[pkg]
	if !ok {
		return fmt.Errorf("LIR package %q is not part of the prepared program (foreign package)", pkg.Path)
	}
	if pkg.Path != snapshot.path {
		return fmt.Errorf("LIR package path changed after prepare: prepared %q, found %q", snapshot.path, pkg.Path)
	}
	fns, globals, err := p.preparedPackageEntries(pkg)
	if err != nil {
		return err
	}
	if err := validatePreparedPackageEntries(snapshot, fns, globals); err != nil {
		return fmt.Errorf("LIR package %q changed after prepare: %w", snapshot.path, err)
	}
	switch validation {
	case packageFullValidation:
		if err := p.validatePreparedProgram(); err != nil {
			return err
		}
	case packageTargetValidation:
		if err := p.validatePreparedPackage(pkg, fns, globals); err != nil {
			return err
		}
	case packageNoValidation:
	}
	return p.generateValidated(ctx, module, fns, globals, pkg.Path == "", true, opts)
}

// validatePreparedProgram 在每次完整生成前验证当前 LIR 程序与准备阶段一致：
// 先复用全程序指纹作为快速路径，只有指纹漂移时才执行节点/快照/回调目标细化校验，
// 以返回具体的漂移原因。指纹一致即可证明全部语义状态未变化。
func (p *PreparedProgram) validatePreparedProgram() error {
	program := p.program
	if program.Types != p.typesCtx {
		return fmt.Errorf("LIR program type context changed after prepare")
	}
	fingerprint := lir.Fingerprint(program)
	if fingerprint == p.fingerprint {
		return nil
	}
	if err := lir.ValidateNodeInterfaces(program); err != nil {
		return err
	}
	if err := p.validatePreparedProgramSnapshots(); err != nil {
		return err
	}
	return fmt.Errorf("LIR program changed after prepare")
}

// validateProgramMetadata 校验不依赖函数体的全局归属与结构元数据。
func (p *PreparedProgram) validateProgramMetadata() error {
	program := p.program
	if program.Types != p.typesCtx {
		return fmt.Errorf("LIR program type context changed after prepare")
	}
	if len(program.Packages) != len(p.packageOrder) {
		return fmt.Errorf("LIR program package list changed after prepare: prepared %d package(s), found %d", len(p.packageOrder), len(program.Packages))
	}
	for i, pkg := range program.Packages {
		if pkg == nil {
			return fmt.Errorf("LIR program package %d is nil", i)
		}
		if pkg != p.packageOrder[i] {
			return fmt.Errorf("LIR program package list changed after prepare at index %d: prepared %q, found %q", i, p.packageOrder[i].Path, pkg.Path)
		}
		snapshot, ok := p.packages[pkg]
		if !ok {
			return fmt.Errorf("LIR package %q is not part of the prepared program (foreign package)", pkg.Path)
		}
		if pkg.Path != snapshot.path {
			return fmt.Errorf("LIR package path changed after prepare: prepared %q, found %q", snapshot.path, pkg.Path)
		}
		fns, globals, err := p.preparedPackageEntries(pkg)
		if err != nil {
			return err
		}
		if err := validatePreparedPackageEntries(snapshot, fns, globals); err != nil {
			return fmt.Errorf("LIR package %q changed after prepare: %w", snapshot.path, err)
		}
	}
	if program.Main != p.mainFn {
		return fmt.Errorf("LIR main function changed after prepare")
	}
	if p.lirFunctions[p.mainFn.Symbol] != p.mainFn {
		return fmt.Errorf("LIR main function %s is not declared in prepared functions", p.mainFn.Symbol)
	}
	return nil
}

func (p *PreparedProgram) validateDropMetadata() error {
	program := p.program
	if !sameDropGlues(program.DropGlues, p.dropGlues) {
		return fmt.Errorf("LIR drop glue metadata changed after prepare")
	}
	if !sameDropTypes(program.DropTypes, p.dropTypes) {
		return fmt.Errorf("LIR drop type metadata changed after prepare")
	}
	return nil
}

func callbackTargetDriftError(prepared, live map[symbol.Key]bool) error {
	removed := make([]symbol.Key, 0)
	for key := range prepared {
		if !live[key] {
			removed = append(removed, key)
		}
	}
	added := make([]symbol.Key, 0)
	for key := range live {
		if !prepared[key] {
			added = append(added, key)
		}
	}
	if len(removed) == 0 && len(added) == 0 {
		return nil
	}
	sortSymbolKeys(removed)
	sortSymbolKeys(added)
	if len(removed) == 1 && len(added) == 0 {
		return fmt.Errorf("LIR ABI callback targets changed after prepare: callback target %s was removed", removed[0])
	}
	if len(removed) == 0 && len(added) == 1 {
		return fmt.Errorf("LIR ABI callback targets changed after prepare: callback target %s was added", added[0])
	}
	parts := make([]string, 0, 2)
	if len(removed) > 0 {
		parts = append(parts, "removed ["+joinSymbolKeys(removed)+"]")
	}
	if len(added) > 0 {
		parts = append(parts, "added ["+joinSymbolKeys(added)+"]")
	}
	return fmt.Errorf("LIR ABI callback targets changed after prepare: callback targets %s", strings.Join(parts, ", "))
}

// validatePreparedPackage 校验目标包的函数/全局元数据、ABI 回调目标与语义摘要，
// 并校验全局归属与析构元数据；不扫描其他包的函数体。
func (p *PreparedProgram) validatePreparedPackage(pkg *lir.Package, fns []*lir.Function, globals []*lir.Global) error {
	if err := p.validateProgramMetadata(); err != nil {
		return err
	}
	for _, fn := range fns {
		if err := p.validateFunctionMetadata(fn); err != nil {
			return err
		}
	}
	for _, g := range globals {
		if err := p.validateGlobalMetadata(g); err != nil {
			return err
		}
	}
	liveTargets := collectABICallbackTargets(fns, p.lirFunctions)
	if err := callbackTargetDriftError(p.packageCallbackTargets[pkg], liveTargets); err != nil {
		return err
	}
	if err := p.validateDropMetadata(); err != nil {
		return err
	}
	if err := p.validateFunctionFingerprints(fns); err != nil {
		return err
	}
	for _, g := range globals {
		if err := p.validateGlobalFingerprint(g); err != nil {
			return err
		}
	}
	return nil
}

// validatePreparedProgramSnapshots 执行完整的快照细化校验：全局归属、所有包的
// 函数/全局元数据、全局 ABI 回调目标、析构元数据及函数/全局语义摘要。
func (p *PreparedProgram) validatePreparedProgramSnapshots() error {
	if err := p.validateProgramMetadata(); err != nil {
		return err
	}
	allFns := make([]*lir.Function, 0, len(p.allFunctions))
	allGlobals := make([]*lir.Global, 0, len(p.allGlobals))
	for _, pkg := range p.program.Packages {
		snapshot, ok := p.packages[pkg]
		if !ok {
			return fmt.Errorf("LIR package %q is not part of the prepared program (foreign package)", pkg.Path)
		}
		if pkg.Path != snapshot.path {
			return fmt.Errorf("LIR package path changed after prepare: prepared %q, found %q", snapshot.path, pkg.Path)
		}
		fns, globals, err := p.preparedPackageEntries(pkg)
		if err != nil {
			return err
		}
		if err := validatePreparedPackageEntries(snapshot, fns, globals); err != nil {
			return fmt.Errorf("LIR package %q changed after prepare: %w", snapshot.path, err)
		}
		for _, fn := range fns {
			if err := p.validateFunctionMetadata(fn); err != nil {
				return err
			}
			allFns = append(allFns, fn)
		}
		for _, g := range globals {
			if err := p.validateGlobalMetadata(g); err != nil {
				return err
			}
			allGlobals = append(allGlobals, g)
		}
	}
	liveTargets := collectABICallbackTargets(p.allFunctions, p.lirFunctions)
	if err := callbackTargetDriftError(p.abiCallbackTargets, liveTargets); err != nil {
		return err
	}
	if err := p.validateDropMetadata(); err != nil {
		return err
	}
	if err := p.validateFunctionFingerprints(allFns); err != nil {
		return err
	}
	for _, g := range allGlobals {
		if err := p.validateGlobalFingerprint(g); err != nil {
			return err
		}
	}
	return nil
}

func (p *PreparedProgram) validateFunctionMetadata(fn *lir.Function) error {
	snapshot, ok := p.functionSnapshots[fn]
	if !ok {
		return fmt.Errorf("LIR function %s is not part of the prepared program", fn.Symbol)
	}
	if fn.Symbol != snapshot.symbol {
		return fmt.Errorf("LIR function %s symbol changed after prepare: prepared %s, found %s", snapshot.symbol, snapshot.symbol, fn.Symbol)
	}
	if fn.Name != snapshot.name {
		return fmt.Errorf("LIR function %s Name changed after prepare: prepared %q, found %q", snapshot.symbol, snapshot.name, fn.Name)
	}
	if fn.HasEnv != snapshot.hasEnv {
		return fmt.Errorf("LIR function %s HasEnv changed after prepare", snapshot.symbol)
	}
	if fn.External != snapshot.external {
		return fmt.Errorf("LIR function %s External changed after prepare", snapshot.symbol)
	}
	if fn.ImportSymbol != snapshot.importSymbol {
		return fmt.Errorf("LIR function %s ImportSymbol changed after prepare: prepared %q, found %q", snapshot.symbol, snapshot.importSymbol, fn.ImportSymbol)
	}
	if fn.ExportSymbol != snapshot.exportSymbol {
		return fmt.Errorf("LIR function %s ExportSymbol changed after prepare: prepared %q, found %q", snapshot.symbol, snapshot.exportSymbol, fn.ExportSymbol)
	}
	if !sameTypeSlot(fn.Result, snapshot.result) {
		return fmt.Errorf("LIR function %s Result type changed after prepare", snapshot.symbol)
	}
	if len(fn.Params) != len(snapshot.params) {
		return fmt.Errorf("LIR function %s Params changed after prepare: prepared %d, found %d", snapshot.symbol, len(snapshot.params), len(fn.Params))
	}
	for i := range fn.Params {
		if fn.Params[i] != snapshot.params[i] {
			return fmt.Errorf("LIR function %s Params[%d] changed after prepare", snapshot.symbol, i)
		}
	}
	if len(fn.Locals) != len(snapshot.locals) {
		return fmt.Errorf("LIR function %s Locals changed after prepare: prepared %d, found %d", snapshot.symbol, len(snapshot.locals), len(fn.Locals))
	}
	for i, local := range fn.Locals {
		preparedLocal := snapshot.locals[i]
		if local.ID != preparedLocal.id || local.Name != preparedLocal.name || !sameTypeSlot(local.Type, preparedLocal.typ) {
			return fmt.Errorf("LIR function %s local %d changed after prepare", snapshot.symbol, i)
		}
	}
	return nil
}

func (p *PreparedProgram) validateFunctionFingerprints(fns []*lir.Function) error {
	if len(fns) == 0 {
		return nil
	}
	fingerprints := lir.FunctionFingerprints(p.program, fns)
	for _, fn := range fns {
		snapshot, ok := p.functionSnapshots[fn]
		if !ok {
			return fmt.Errorf("LIR function %s is not part of the prepared program", fn.Symbol)
		}
		if fingerprints[fn] != snapshot.fingerprint {
			return fmt.Errorf("LIR function %s body or type changed after prepare", snapshot.symbol)
		}
	}
	return nil
}

func (p *PreparedProgram) validateGlobalMetadata(g *lir.Global) error {
	snapshot, ok := p.globalSnapshots[g]
	if !ok {
		return fmt.Errorf("LIR global %s is not part of the prepared program", g.Symbol)
	}
	if g.Symbol != snapshot.symbol {
		return fmt.Errorf("LIR global %s symbol changed after prepare: prepared %s, found %s", snapshot.symbol, snapshot.symbol, g.Symbol)
	}
	if g.Name != snapshot.name {
		return fmt.Errorf("LIR global %s Name changed after prepare: prepared %q, found %q", snapshot.symbol, snapshot.name, g.Name)
	}
	if !sameTypeSlot(g.Type, snapshot.typ) {
		return fmt.Errorf("LIR global %s Type changed after prepare", snapshot.symbol)
	}
	if g.Mutable != snapshot.mutable {
		return fmt.Errorf("LIR global %s Mutable changed after prepare", snapshot.symbol)
	}
	if g.External != snapshot.external {
		return fmt.Errorf("LIR global %s External changed after prepare", snapshot.symbol)
	}
	if g.ImportSymbol != snapshot.importSymbol {
		return fmt.Errorf("LIR global %s ImportSymbol changed after prepare: prepared %q, found %q", snapshot.symbol, snapshot.importSymbol, g.ImportSymbol)
	}
	if g.HasInit != snapshot.hasInit {
		return fmt.Errorf("LIR global %s HasInit changed after prepare", snapshot.symbol)
	}
	if !equalConstValue(g.Init, snapshot.init) {
		return fmt.Errorf("LIR global %s initializer changed after prepare", snapshot.symbol)
	}
	return nil
}

func (p *PreparedProgram) validateGlobalFingerprint(g *lir.Global) error {
	snapshot, ok := p.globalSnapshots[g]
	if !ok {
		return fmt.Errorf("LIR global %s is not part of the prepared program", g.Symbol)
	}
	if lir.TypeFingerprint(p.typesCtx, g.Type) != snapshot.typeFingerprint {
		return fmt.Errorf("LIR global %s type changed after prepare", snapshot.symbol)
	}
	return nil
}

func sortSymbolKeys(keys []symbol.Key) {
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].PackagePath != keys[j].PackagePath {
			return keys[i].PackagePath < keys[j].PackagePath
		}
		return keys[i].Name < keys[j].Name
	})
}

func joinSymbolKeys(keys []symbol.Key) string {
	parts := make([]string, len(keys))
	for i, key := range keys {
		parts[i] = key.String()
	}
	return strings.Join(parts, ", ")
}

func sameDropGlues(a, b map[string]symbol.Key) bool {
	if len(a) != len(b) {
		return false
	}
	for key, value := range a {
		other, ok := b[key]
		if !ok || other != value {
			return false
		}
	}
	return true
}

func sameDropTypes(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for key, value := range a {
		if other, ok := b[key]; !ok || other != value {
			return false
		}
	}
	return true
}

// validatePreparedPackageEntries 双向校验当前包的函数/全局条目与准备阶段快照一致：
// 既拒绝删除已有条目，也拒绝新增或从其他包移入的条目，并要求顺序保持不变。
func validatePreparedPackageEntries(snapshot *preparedPackageSnapshot, fns []*lir.Function, globals []*lir.Global) error {
	if err := validatePreparedFunctions(snapshot.functions, fns); err != nil {
		return err
	}
	return validatePreparedGlobals(snapshot.globals, globals)
}

func validatePreparedFunctions(prepared, current []*lir.Function) error {
	preparedSet := make(map[*lir.Function]bool, len(prepared))
	for _, fn := range prepared {
		preparedSet[fn] = true
	}
	currentSet := make(map[*lir.Function]bool, len(current))
	for _, fn := range current {
		currentSet[fn] = true
	}
	for _, fn := range prepared {
		if !currentSet[fn] {
			return fmt.Errorf("missing prepared function %s", fn.Symbol)
		}
	}
	for _, fn := range current {
		if !preparedSet[fn] {
			return fmt.Errorf("unexpected function %s (added or moved after prepare)", fn.Symbol)
		}
	}
	if len(prepared) != len(current) {
		return fmt.Errorf("function entry count changed from %d to %d", len(prepared), len(current))
	}
	for i := range prepared {
		if current[i] != prepared[i] {
			return fmt.Errorf("function entry %d reordered after prepare: found %s, want %s", i, current[i].Symbol, prepared[i].Symbol)
		}
	}
	return nil
}

func validatePreparedGlobals(prepared, current []*lir.Global) error {
	preparedSet := make(map[*lir.Global]bool, len(prepared))
	for _, g := range prepared {
		preparedSet[g] = true
	}
	currentSet := make(map[*lir.Global]bool, len(current))
	for _, g := range current {
		currentSet[g] = true
	}
	for _, g := range prepared {
		if !currentSet[g] {
			return fmt.Errorf("missing prepared global %s", g.Symbol)
		}
	}
	for _, g := range current {
		if !preparedSet[g] {
			return fmt.Errorf("unexpected global %s (added or moved after prepare)", g.Symbol)
		}
	}
	if len(prepared) != len(current) {
		return fmt.Errorf("global entry count changed from %d to %d", len(prepared), len(current))
	}
	for i := range prepared {
		if current[i] != prepared[i] {
			return fmt.Errorf("global entry %d reordered after prepare: found %s, want %s", i, current[i].Symbol, prepared[i].Symbol)
		}
	}
	return nil
}

// preparedPackageEntries 校验包内条目与准备阶段索引一致，拒绝 nil、重复符号
// 或准备后被替换的条目，避免生成阶段静默丢弃或覆盖函数/全局定义。
func (p *PreparedProgram) preparedPackageEntries(pkg *lir.Package) ([]*lir.Function, []*lir.Global, error) {
	fns := make([]*lir.Function, 0, len(pkg.Functions))
	seenFns := make(map[symbol.Key]bool, len(pkg.Functions))
	for j, fn := range pkg.Functions {
		if fn == nil {
			return nil, nil, fmt.Errorf("LIR package %q function %d is nil", pkg.Path, j)
		}
		if seenFns[fn.Symbol] {
			return nil, nil, fmt.Errorf("duplicate LIR function %s", fn.Symbol)
		}
		seenFns[fn.Symbol] = true
		fns = append(fns, fn)
	}
	for _, fn := range fns {
		if p.lirFunctions[fn.Symbol] != fn {
			return nil, nil, fmt.Errorf("LIR package %q unexpected function %s (not part of the prepared program)", pkg.Path, fn.Symbol)
		}
	}
	globals := make([]*lir.Global, 0, len(pkg.Globals))
	seenGlobals := make(map[symbol.Key]bool, len(pkg.Globals))
	for k, g := range pkg.Globals {
		if g == nil {
			return nil, nil, fmt.Errorf("LIR package %q global %d is nil", pkg.Path, k)
		}
		if seenGlobals[g.Symbol] {
			return nil, nil, fmt.Errorf("duplicate LIR global %s", g.Symbol)
		}
		seenGlobals[g.Symbol] = true
		globals = append(globals, g)
	}
	for _, g := range globals {
		if p.lirGlobals[g.Symbol] != g {
			return nil, nil, fmt.Errorf("LIR package %q unexpected global %s (not part of the prepared program)", pkg.Path, g.Symbol)
		}
	}
	return fns, globals, nil
}

func generate(ctx *llvm.Context, module *ir.Module, program *lir.Program, prepared *PreparedProgram, localFns []*lir.Function, localGlobals []*lir.Global, includeMain bool, externalSimSymbols bool, opts Options) error {
	opts, err := opts.normalized()
	if err != nil {
		return err
	}
	layout := module.DataLayout()
	defer layout.Close()

	lirFunctions := prepared.lirFunctions
	lirGlobals := prepared.lirGlobals
	trapIntrinsic, ok := ir.FindIntrinsic("llvm.trap")
	if !ok {
		return fmt.Errorf("LLVM intrinsic llvm.trap not found")
	}
	trapFn, ok := trapIntrinsic.Declaration(module, nil)
	if !ok {
		return fmt.Errorf("declare llvm.trap intrinsic")
	}

	builder := ir.NewBuilder(ctx)
	closed := false
	defer func() {
		if !closed {
			_ = builder.Close()
		}
	}()
	shared := &sharedCodegen{
		ctx:                ctx,
		program:            program,
		module:             module,
		builder:            builder,
		layout:             layout,
		tctx:               program.Types,
		trapIntrinsic:      trapIntrinsic,
		trapFn:             trapFn,
		opts:               opts,
		externalSimSymbols: externalSimSymbols,
		mapper:             newTypeMapper(ctx, layout, program.Types),
		runtime:            runtime.NewCache(opts.Runtime, ctx, module),
		functions:          make(map[symbol.Key]ir.Function, len(localFns)),
		lirFunctions:       lirFunctions,
		lirGlobals:         lirGlobals,
		globals:            make(map[symbol.Key]llvm.Value[llvm.PtrT], len(localGlobals)),
		adapters:           make(map[symbol.Key]ir.Function),
		abiPlans:           make(map[symbol.Key]*abiCallPlan),
		abiThunks:          make(map[symbol.Key]ir.Function),
		abiWrappers:        make(map[string]ir.Function),
		abiCallbackTargets: prepared.abiCallbackTargets,
		abiOwnsPredicates:  make(map[string]abiOwnsPredicate),
		stringLiterals:     make(map[string]llvm.Value[llvm.PtrT]),
		cStringLiterals:    make(map[string]llvm.Value[llvm.PtrT]),
	}

	if err := declareGlobals(ctx, module, localGlobals, shared); err != nil {
		return err
	}
	seenLocalNames := make(map[string]bool, len(localFns))
	seenLocalSymbols := make(map[symbol.Key]bool, len(localFns))
	for _, fn := range localFns {
		if fn == nil {
			return fmt.Errorf("nil LIR function reached codegen")
		}
		if seenLocalSymbols[fn.Symbol] {
			return fmt.Errorf("duplicate LIR function %s reached codegen", fn.Symbol)
		}
		seenLocalSymbols[fn.Symbol] = true
		name := functionSymbol(fn)
		if seenLocalNames[name] {
			return fmt.Errorf("duplicate function symbol %q reached codegen", name)
		}
		seenLocalNames[name] = true
		llvmFn, err := shared.declareFunction(fn)
		if err != nil {
			return err
		}
		shared.functions[fn.Symbol] = llvmFn
	}

	for _, fn := range localFns {
		if fn == nil || fn.External {
			continue
		}
		llvmFn := shared.functions[fn.Symbol]
		gen := &functionGenerator{
			ctx:           ctx,
			builder:       builder,
			module:        module,
			fn:            llvmFn,
			fnLIR:         fn,
			shared:        shared,
			resultType:    functionResult(fn),
			trapIntrinsic: trapIntrinsic,
			slots:         make(map[lir.LocalID]ir.Alloca),
			blocks:        make(map[lir.BlockID]ir.Block),
			layout:        layout,
		}
		if isABIFunction(fn) {
			plan := shared.abiPlans[fn.Symbol]
			gen.abiPlan = plan
			if plan != nil && plan.sret {
				gen.sretPtr = llvmFn.ParamAs[llvm.PtrT](0)
			}
		}
		if err := gen.functionBody(fn); err != nil {
			return fmt.Errorf("function %s: %w", fn.Symbol, err)
		}
	}

	// 适配器/ABI thunk/回调包装层可能继续派生新的 thunk（例如回调所有权检查），
	// 因此统一循环直到所有待生成队列清空。
	for {
		switch {
		case len(shared.pendingAdapters) > 0:
			job := shared.pendingAdapters[0]
			shared.pendingAdapters = shared.pendingAdapters[1:]
			if err := shared.emitAdapter(job); err != nil {
				return fmt.Errorf("function adapter %s: %w", job.target.Symbol, err)
			}
		case len(shared.pendingABIThunks) > 0:
			job := shared.pendingABIThunks[0]
			shared.pendingABIThunks = shared.pendingABIThunks[1:]
			if err := shared.emitABIThunk(job); err != nil {
				return fmt.Errorf("ABI thunk %s: %w", job.target.Symbol, err)
			}
		case len(shared.pendingABIWrappers) > 0:
			job := shared.pendingABIWrappers[0]
			shared.pendingABIWrappers = shared.pendingABIWrappers[1:]
			if err := shared.emitABIWrapper(job); err != nil {
				return fmt.Errorf("ABI callback wrapper: %w", err)
			}
		default:
			goto pendingDone
		}
	}
pendingDone:
	if shared.pendingABICallbackEnvDrop {
		builder.MoveToEnd(shared.abiCallbackEnvDrop.NewBlock("entry"))
		freeFn, err := shared.runtime.FreeChecked()
		if err != nil {
			return err
		}
		envPtr := shared.abiCallbackEnvDrop.Param(0).Dyn()
		builder.Call[llvm.VoidT](freeFn, []llvm.AnyValue{envPtr}, "")
		builder.RetVoid()
	}

	if includeMain {
		mainFn, _, err := shared.functionLLVM(program.Main.Symbol)
		if err != nil {
			return fmt.Errorf("main function: %w", err)
		}
		i32 := ctx.Int(32)
		ptr := ctx.Ptr(0)
		entryType := ctx.Fn(i32, []llvm.AnyType{i32, ptr, ptr}, false)
		entry := module.NewFunction("main", entryType)
		builder.MoveToEnd(entry.NewBlock("entry"))
		builder.Call[llvm.VoidT](mainFn, nil, "")
		builder.Ret(ctx.ConstInt(i32, 0))
	}

	if err := builder.Close(); err != nil {
		return err
	}
	closed = true
	return module.Verify()
}

type sharedCodegen struct {
	ctx                *llvm.Context
	program            *lir.Program
	module             *ir.Module
	builder            *ir.Builder
	layout             *llvm.DataLayout
	tctx               *types.Context
	opts               Options
	externalSimSymbols bool
	mapper             *typeMapper
	trapIntrinsic      ir.Intrinsic
	trapFn             ir.Function
	runtime            *runtime.Cache
	functions          map[symbol.Key]ir.Function
	lirFunctions       map[symbol.Key]*lir.Function
	lirGlobals         map[symbol.Key]*lir.Global
	globals            map[symbol.Key]llvm.Value[llvm.PtrT]
	adapters           map[symbol.Key]ir.Function
	pendingAdapters    []adapterJob
	adapterCounter     int

	abiPlans                  map[symbol.Key]*abiCallPlan
	abiThunks                 map[symbol.Key]ir.Function
	pendingABIThunks          []abiThunkJob
	abiWrappers               map[string]ir.Function
	pendingABIWrappers        []abiWrapperJob
	abiWrapperCounter         int
	abiCallbackTargets        map[symbol.Key]bool
	abiOwnsPredicates         map[string]abiOwnsPredicate
	abiOwnsCounter            int
	abiCallbackEnvDrop        ir.Function
	hasABICallbackEnvDrop     bool
	pendingABICallbackEnvDrop bool

	stringCounter   int
	stringLiterals  map[string]llvm.Value[llvm.PtrT]
	cStringLiterals map[string]llvm.Value[llvm.PtrT]
}

func (s *sharedCodegen) functionSignature(fn *lir.Function) ([]llvm.AnyType, llvm.AnyType, *abiCallPlan, error) {
	if isABIFunction(fn) {
		plan, err := s.planABIForFunction(fn)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("function %s ABI signature: %w", fn.Symbol, err)
		}
		return plan.paramTypes, plan.result.llvmType, plan, nil
	}
	paramTypes := make([]llvm.AnyType, 0, len(fn.Params))
	for i, paramID := range fn.Params {
		t, err := s.mapper.typeOf(fn.LocalType(paramID))
		if err != nil {
			return nil, nil, nil, fmt.Errorf("function %s parameter %d: %w", fn.Symbol, i, err)
		}
		paramTypes = append(paramTypes, t)
	}
	retType, err := s.mapper.typeOf(functionResult(fn))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("function %s return type: %w", fn.Symbol, err)
	}
	return paramTypes, retType, nil, nil
}

func (s *sharedCodegen) declareFunction(fn *lir.Function) (ir.Function, error) {
	paramTypes, retType, plan, err := s.functionSignature(fn)
	if err != nil {
		return ir.Function{}, err
	}
	fnType := s.ctx.Fn(retType, paramTypes, false)
	name := functionSymbol(fn)
	var llvmFn ir.Function
	if existing, ok := s.module.GetFunction(name); ok {
		if !existing.Signature().Equal(fnType) {
			return ir.Function{}, fmt.Errorf("function %s conflicts with existing declaration %s", fn.Symbol, name)
		}
		llvmFn = existing
	} else {
		llvmFn = s.module.NewFunction(name, fnType)
		if isABIFunction(fn) {
			llvmFn.SetLinkage(llvm.LinkageExternal)
			applyABIFunctionAttrs(s.ctx, llvmFn, plan)
		} else if s.externalSimSymbols {
			llvmFn.SetLinkage(llvm.LinkageExternal)
		} else {
			llvmFn.SetLinkage(llvm.LinkageInternal)
		}
	}
	if plan != nil {
		s.abiPlans[fn.Symbol] = plan
	}
	return llvmFn, nil
}

// functionLLVM 返回当前 module 中符号对应的 LLVM 函数；跨包引用按需声明外部函数。
func (s *sharedCodegen) functionLLVM(key symbol.Key) (ir.Function, *lir.Function, error) {
	if fn, ok := s.functions[key]; ok {
		return fn, s.lirFunctions[key], nil
	}
	lirFn, ok := s.lirFunctions[key]
	if !ok || lirFn == nil {
		return ir.Function{}, nil, fmt.Errorf("function %s has no LIR declaration", key)
	}
	llvmFn, err := s.declareFunction(lirFn)
	if err != nil {
		return ir.Function{}, nil, err
	}
	if !isABIFunction(lirFn) {
		llvmFn.SetLinkage(llvm.LinkageExternal)
	}
	s.functions[key] = llvmFn
	return llvmFn, lirFn, nil
}

// globalPtr 返回当前 module 中全局变量的地址；跨包引用按需声明外部全局。
func (s *sharedCodegen) globalPtr(key symbol.Key) (llvm.Value[llvm.PtrT], *lir.Global, error) {
	if ptr, ok := s.globals[key]; ok {
		return ptr, s.lirGlobals[key], nil
	}
	g, ok := s.lirGlobals[key]
	if !ok || g == nil {
		return llvm.Value[llvm.PtrT]{}, nil, fmt.Errorf("global %s has no LIR declaration", key)
	}
	globalType, err := s.mapper.typeOf(g.Type)
	if err != nil {
		return llvm.Value[llvm.PtrT]{}, nil, fmt.Errorf("global %s type: %w", key, err)
	}
	name := mangle.GlobalSymbolKey(key)
	if g.External && g.ImportSymbol != "" {
		name = g.ImportSymbol
	}
	var gv ir.Global
	if existing, ok := s.module.GetGlobal(name); ok {
		if !existing.ValueType().Equal(globalType) {
			return llvm.Value[llvm.PtrT]{}, nil, fmt.Errorf("global %s conflicts with existing declaration %s", key, name)
		}
		gv = existing
	} else {
		gv = s.module.NewGlobal(name, globalType)
		gv.SetLinkage(llvm.LinkageExternal)
		gv.SetConstant(!g.Mutable && !g.External)
	}
	s.globals[key] = gv.Value
	return gv.Value, g, nil
}

type adapterJob struct {
	adapter    ir.Function
	target     *lir.Function
	targetLLVM ir.Function
}

// ensureAdapter 为普通顶层函数生成 env-first 适配 thunk，使函数值与闭包共用调用约定。
func (s *sharedCodegen) ensureAdapter(target *lir.Function) (ir.Function, error) {
	if target == nil {
		return ir.Function{}, fmt.Errorf("missing adapter target")
	}
	if fn, ok := s.adapters[target.Symbol]; ok {
		return fn, nil
	}
	targetLLVM, _, err := s.functionLLVM(target.Symbol)
	if err != nil {
		return ir.Function{}, err
	}
	paramTypes := make([]llvm.AnyType, 0, len(target.Params)+1)
	paramTypes = append(paramTypes, s.ctx.Ptr(0))
	for i, paramID := range target.Params {
		t, err := s.mapper.typeOf(target.LocalType(paramID))
		if err != nil {
			return ir.Function{}, fmt.Errorf("parameter %d: %w", i, err)
		}
		paramTypes = append(paramTypes, t)
	}
	retType, err := s.mapper.typeOf(functionResult(target))
	if err != nil {
		return ir.Function{}, fmt.Errorf("return type: %w", err)
	}
	name := fmt.Sprintf("_sim_adapter_%d", s.adapterCounter)
	s.adapterCounter++
	fn := s.module.NewFunction(name, s.ctx.Fn(retType, paramTypes, false))
	fn.SetLinkage(llvm.LinkageInternal)
	s.adapters[target.Symbol] = fn
	s.pendingAdapters = append(s.pendingAdapters, adapterJob{
		adapter: fn, target: target, targetLLVM: targetLLVM,
	})
	return fn, nil
}

func (s *sharedCodegen) emitAdapter(job adapterJob) error {
	s.builder.MoveToEnd(job.adapter.NewBlock("entry"))
	if isABIFunction(job.target) {
		plan, err := s.planABIForFunction(job.target)
		if err != nil {
			return err
		}
		gen := &functionGenerator{
			ctx:     s.ctx,
			builder: s.builder,
			module:  s.module,
			fn:      job.adapter,
			shared:  s,
			layout:  s.layout,
		}
		argVals := make([]value, len(job.target.Params))
		for i := range job.target.Params {
			argVals[i] = job.adapter.Param(uint(i + 1)).Dyn()
		}
		v, hasValue, err := gen.callABIFunction(job.targetLLVM, plan, argVals, nil)
		if err != nil {
			return err
		}
		paramTypes := make([]types.Type, len(job.target.Params))
		for i, paramID := range job.target.Params {
			paramTypes[i] = job.target.LocalType(paramID)
		}
		if err := gen.releaseABIParams(paramTypes, argVals, job.target.ExportSymbol != ""); err != nil {
			return err
		}
		if hasValue {
			s.builder.Ret(v)
		} else {
			s.builder.RetVoid()
		}
		return nil
	}
	args := make([]llvm.AnyValue, len(job.target.Params))
	for i := range job.target.Params {
		args[i] = job.adapter.Param(uint(i + 1)).Dyn()
	}
	if isUnitType(functionResult(job.target)) {
		s.builder.Call[llvm.VoidT](job.targetLLVM, args, "")
		s.builder.RetVoid()
		return nil
	}
	call := s.builder.Call[llvm.DynT](job.targetLLVM, args, "")
	s.builder.Ret(call.Value)
	return nil
}

func functionPointer(fn ir.Function) (llvm.Value[llvm.PtrT], error) {
	value, err := fn.AsValue().As[llvm.PtrT]()
	if err != nil {
		return llvm.Value[llvm.PtrT]{}, err
	}
	return value, nil
}

func functionSymbol(fn *lir.Function) string {
	if fn.External && fn.ImportSymbol != "" {
		return fn.ImportSymbol
	}
	if fn.ExportSymbol != "" {
		return fn.ExportSymbol
	}
	return mangle.FunctionSymbolKey(fn.Symbol)
}

func declareGlobals(ctx *llvm.Context, module *ir.Module, globals []*lir.Global, shared *sharedCodegen) error {
	for _, global := range globals {
		if global == nil {
			continue
		}
		globalType, err := shared.mapper.typeOf(global.Type)
		if err != nil {
			return fmt.Errorf("global %s type: %w", global.Name, err)
		}
		var gv ir.Global
		if global.External {
			if existing, ok := module.GetGlobal(global.ImportSymbol); ok {
				if !existing.ValueType().Equal(globalType) {
					return fmt.Errorf("external global %s is imported with conflicting types", global.ImportSymbol)
				}
				gv = existing
			} else {
				gv = module.NewGlobal(global.ImportSymbol, globalType)
				gv.SetLinkage(llvm.LinkageExternal)
				gv.SetConstant(false)
			}
		} else {
			name := mangle.GlobalSymbolKey(global.Symbol)
			if existing, ok := module.GetGlobal(name); ok {
				if !existing.ValueType().Equal(globalType) {
					return fmt.Errorf("global %s conflicts with existing declaration", global.Symbol)
				}
				gv = existing
			} else {
				gv = module.NewGlobal(name, globalType)
				if shared.externalSimSymbols {
					gv.SetLinkage(llvm.LinkageExternal)
				} else {
					gv.SetLinkage(llvm.LinkageInternal)
				}
				if global.HasInit {
					init, err := buildGlobalConstant(shared.mapper, global.Type, global.Init)
					if err != nil {
						return fmt.Errorf("global %s initializer: %w", global.Name, err)
					}
					gv.SetInitializer(init)
				} else {
					gv.SetInitializer(ctx.ConstZero(globalType.DynType()).Dyn())
				}
				gv.SetConstant(!global.Mutable)
			}
		}
		shared.globals[global.Symbol] = gv.Value
	}
	return nil
}
