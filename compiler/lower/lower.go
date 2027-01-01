// Package lower 将检查后的 HIR 降低为目标无关的 LIR：
// 完成单态化预备、闭包转换、模式脱糖、控制流 CFG 化以及显式 drop/glue 生成。
// 所有用户可见错误都应已在分析阶段报告；这里返回的错误只表示编译器内部不变量被破坏。
package lower

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/abi"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/symbol"
	"github.com/kkkunny/Sim/compiler/types"
)

type lowerError struct {
	msg string
}

func fail(format string, args ...any) {
	panic(lowerError{msg: fmt.Sprintf(format, args...)})
}

type dropMethod struct {
	self types.Type
	fn   symbol.Key
}

type dropGlueEntry struct {
	pkgPath string
	typ     types.Type
	sym     symbol.Key
}

type closureLayout struct {
	fn            *hir.Function
	envStruct     *types.Struct
	envPtrType    types.Type
	dropSymbol    symbol.Key
	captureFields map[*hir.Capture]uint64
	moveRoots     map[*hir.Capture]*dropNode
	moveCaptures  []*hir.Capture
	envFlagFields []dropFlag
}

type lowerer struct {
	program              *hir.Program
	out                  *lir.Program
	tctx                 *types.Context
	packages             map[string]*lir.Package
	hirFuncs             map[symbol.Key]*hir.Function
	lirFuncs             map[symbol.Key]*lir.Function
	hirOrder             []*hir.Function
	dropMethods          []dropMethod
	dropMethodIndex      map[string]symbol.Key
	needsDropCache       map[types.Type]bool
	partialDropPathCache map[*hir.Function]*partialDropPaths

	glueEntries      []dropGlueEntry
	glueProcessed    int
	envDrops         []*closureLayout
	envDropProcessed int

	closureLayouts   map[*hir.Function]*closureLayout
	partialCopyCache map[*hir.Function]map[string]bool
	headerStruct     *types.Struct
	rawPtrType       types.Type
	genCounter       int
}

// Lower 将完整 HIR 程序降低为 LIR。
func Lower(program *hir.Program) (out *lir.Program, err error) {
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(lowerError); ok {
				out = nil
				err = fmt.Errorf("lowering failed: %s", e.msg)
				return
			}
			panic(r)
		}
	}()
	if program == nil || program.Types == nil {
		return nil, fmt.Errorf("lowering failed: missing program or type context")
	}
	l := &lowerer{
		program:              program,
		tctx:                 program.Types,
		packages:             make(map[string]*lir.Package),
		hirFuncs:             make(map[symbol.Key]*hir.Function),
		lirFuncs:             make(map[symbol.Key]*lir.Function),
		closureLayouts:       make(map[*hir.Function]*closureLayout),
		partialCopyCache:     make(map[*hir.Function]map[string]bool),
		needsDropCache:       make(map[types.Type]bool),
		partialDropPathCache: make(map[*hir.Function]*partialDropPaths),
		rawPtrType:           &types.Ptr{},
	}
	l.out = &lir.Program{
		Types:     l.tctx,
		DropGlues: make(map[string]symbol.Key),
		DropTypes: make(map[string]bool),
	}
	l.headerStruct = l.tctx.NewStruct("", []types.StructField{
		{Name: "$drop", Type: l.rawPtrType},
		{Name: "$consumed", Type: types.BoolType},
	})
	l.setup(program)
	l.indexDropMethods()
	l.prepareABICleanupGlues()
	l.lowerAll()
	l.processGenerated()
	if program.Main != nil {
		mainFn, ok := l.lirFuncs[program.Main.Key()]
		if !ok {
			fail("missing main function %s", program.Main.Key())
		}
		l.out.Main = mainFn
	}
	pruneUnusedStdCode(l.out)
	if err := lir.Verify(l.out); err != nil {
		return nil, fmt.Errorf("invalid LIR: %w", err)
	}
	return l.out, nil
}

func (l *lowerer) packageFor(path string) *lir.Package {
	if pkg, ok := l.packages[path]; ok {
		return pkg
	}
	pkg := &lir.Package{Path: path}
	l.packages[path] = pkg
	l.out.Packages = append(l.out.Packages, pkg)
	return pkg
}

func (l *lowerer) setup(program *hir.Program) {
	for _, pkg := range program.Packages {
		lp := l.packageFor(pkg.Path)
		for _, g := range pkg.Globals {
			var init lir.ConstValue
			if g.HasInit {
				init = convertConstValue(g.Init)
			}
			lp.Globals = append(lp.Globals, &lir.Global{
				Symbol:       g.Key(),
				Name:         g.Name,
				Type:         g.Type,
				Mutable:      g.Mutable,
				External:     g.External,
				ImportSymbol: g.ImportSymbol,
				HasInit:      g.HasInit,
				Init:         init,
				Pos:          g.Pos,
			})
		}
		for _, impl := range pkg.Impls {
			if impl == nil || !impl.Trait.Builtin || impl.Trait.Name != "Drop" {
				continue
			}
			method := impl.Methods["drop"]
			if method != nil && method.Fn != nil {
				l.dropMethods = append(l.dropMethods, dropMethod{self: impl.SelfType, fn: method.Fn.Key()})
			}
		}
		for _, fn := range pkg.Functions {
			if fn != nil && fn.CompileTimeOnly {
				continue
			}
			l.registerHIRFunction(lp, fn)
		}
		for _, fn := range pkg.HiddenFunctions {
			if fn != nil && fn.CompileTimeOnly {
				continue
			}
			l.registerHIRFunction(lp, fn)
		}
	}
}

func (l *lowerer) registerHIRFunction(lp *lir.Package, fn *hir.Function) {
	if fn == nil {
		return
	}
	key := fn.Key()
	if _, exists := l.hirFuncs[key]; exists {
		fail("duplicate HIR function %s", key)
	}
	lf := &lir.Function{
		Symbol:       key,
		Name:         fn.Name,
		DisplayName:  fn.DisplayName,
		Pos:          fn.Pos,
		HasEnv:       fn.HiddenEnv,
		External:     fn.External,
		ImportSymbol: fn.ImportSymbol,
		ExportSymbol: fn.ExportSymbol,
		Result:       fn.Result,
	}
	if lf.Result == nil {
		lf.Result = types.UnitType
	}
	l.hirFuncs[key] = fn
	l.lirFuncs[key] = lf
	l.hirOrder = append(l.hirOrder, fn)
	lp.Functions = append(lp.Functions, lf)
}

func (l *lowerer) lowerAll() {
	for _, fn := range l.hirOrder {
		l.lowerHIRFunction(fn, l.lirFuncs[fn.Key()])
	}
}

func (l *lowerer) processGenerated() {
	for l.envDropProcessed < len(l.envDrops) || l.glueProcessed < len(l.glueEntries) {
		for l.envDropProcessed < len(l.envDrops) {
			layout := l.envDrops[l.envDropProcessed]
			l.envDropProcessed++
			l.emitEnvDrop(layout)
		}
		for l.glueProcessed < len(l.glueEntries) {
			entry := l.glueEntries[l.glueProcessed]
			l.glueProcessed++
			l.emitDropGlue(entry.typ, entry.sym)
		}
	}
}

func (l *lowerer) indexDropMethods() {
	l.dropMethodIndex = make(map[string]symbol.Key, len(l.dropMethods))
	for _, m := range l.dropMethods {
		l.dropMethodIndex[types.Key(m.self)] = m.fn
	}
}

// dropMethodFor 返回类型自身显式 Drop 实现的方法符号。
func (l *lowerer) dropMethodFor(t types.Type) (symbol.Key, bool) {
	if t == nil {
		return symbol.Key{}, false
	}
	if l.dropMethodIndex == nil {
		l.indexDropMethods()
	}
	method, ok := l.dropMethodIndex[types.Key(t)]
	return method, ok
}

func (l *lowerer) needsDrop(t types.Type) bool {
	if t == nil {
		return false
	}
	if cached, ok := l.needsDropCache[t]; ok {
		return cached
	}
	return l.computeNeedsDrop(t)
}

// computeNeedsDrop 用一次图闭包计算从 root 可达且尚未缓存的类型节点的 needsDrop，
// 并通过反向边把“需要析构”性质传播给所有祖先。等价类中的共享 DAG 与递归环都只
// 访问一次，避免按路径重复展开。
func (l *lowerer) computeNeedsDrop(root types.Type) bool {
	index := make(map[types.Type]int)
	var nodes []types.Type
	var edges [][2]int
	var seeds []int
	add := func(t types.Type) int {
		if i, ok := index[t]; ok {
			return i
		}
		i := len(nodes)
		index[t] = i
		nodes = append(nodes, t)
		return i
	}
	add(root)
	for qi := 0; qi < len(nodes); qi++ {
		cur := nodes[qi]
		if l.needsDropDirect(cur) {
			seeds = append(seeds, qi)
			continue
		}
		for _, child := range l.needsDropChildren(cur) {
			if child == nil {
				continue
			}
			if cached, ok := l.needsDropCache[child]; ok {
				if cached {
					seeds = append(seeds, qi)
				}
				continue
			}
			ci := add(child)
			edges = append(edges, [2]int{qi, ci})
		}
	}
	reverse := make([][]int, len(nodes))
	for _, edge := range edges {
		reverse[edge[1]] = append(reverse[edge[1]], edge[0])
	}
	result := make([]bool, len(nodes))
	queue := make([]int, 0, len(seeds))
	for _, seed := range seeds {
		if !result[seed] {
			result[seed] = true
			queue = append(queue, seed)
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, parent := range reverse[cur] {
			if !result[parent] {
				result[parent] = true
				queue = append(queue, parent)
			}
		}
	}
	for i, t := range nodes {
		l.needsDropCache[t] = result[i]
	}
	return result[0]
}

func (l *lowerer) needsDropDirect(t types.Type) bool {
	if t == nil {
		return false
	}
	if _, ok := l.dropMethodFor(t); ok {
		return true
	}
	switch t.(type) {
	case *types.Function, types.Str:
		return true
	default:
		return false
	}
}

func (l *lowerer) needsDropChildren(t types.Type) []types.Type {
	switch t := t.(type) {
	case *types.Nominal:
		if t == nil || t.Underlying == nil {
			return nil
		}
		return []types.Type{t.Underlying}
	case *types.Struct:
		if t == nil {
			return nil
		}
		children := make([]types.Type, len(t.Fields))
		for i, field := range t.Fields {
			children[i] = field.Type
		}
		return children
	case *types.Enum:
		if t == nil {
			return nil
		}
		children := make([]types.Type, 0, len(t.Variants))
		for _, variant := range t.Variants {
			if variant.Type != nil {
				children = append(children, variant.Type)
			}
		}
		return children
	case *types.Tuple:
		if t == nil {
			return nil
		}
		return t.Elems
	case *types.Array:
		if t == nil || t.Length == 0 {
			return nil
		}
		return []types.Type{t.Elem}
	default:
		return nil
	}
}

func (l *lowerer) ensureDropGlue(pkgPath string, t types.Type) (symbol.Key, bool) {
	if !l.needsDrop(t) {
		return symbol.Key{}, false
	}
	for _, entry := range l.glueEntries {
		if entry.pkgPath == pkgPath && types.Equal(entry.typ, t) {
			return entry.sym, true
		}
	}
	l.genCounter++
	sym := symbol.Key{PackagePath: pkgPath, Name: fmt.Sprintf("$lir$drop$%d", l.genCounter)}
	entry := dropGlueEntry{pkgPath: pkgPath, typ: t, sym: sym}
	l.glueEntries = append(l.glueEntries, entry)
	return sym, true
}

func (l *lowerer) recordDropGlue(t types.Type, sym symbol.Key) {
	if l.out.DropGlues == nil {
		l.out.DropGlues = make(map[string]symbol.Key)
	}
	key := types.Key(t)
	if _, exists := l.out.DropGlues[key]; !exists {
		l.out.DropGlues[key] = sym
	}
	if l.out.DropTypes == nil {
		l.out.DropTypes = make(map[string]bool)
	}
	l.out.DropTypes[key] = true
}

// prepareABICleanupGlues 为所有 ABI 函数签名及回调签名中的可按值清理类型统一预生成析构胶水。
// 这样 ABI 适配层和回调包装层始终能通过 Program.DropGlue 找到胶水，不会因遗漏而静默跳过释放。
func (l *lowerer) prepareABICleanupGlues() {
	for _, fn := range l.hirOrder {
		if fn == nil || !(fn.External || fn.ExportSymbol != "") {
			continue
		}
		pkgPath := fn.Key().PackagePath
		for _, param := range fn.Params {
			if param == nil || param.Local == nil {
				continue
			}
			l.prepareABICleanupType(pkgPath, param.Local.Type, make(map[types.Type]bool))
		}
	}
}

func (l *lowerer) prepareABICleanupType(pkgPath string, t types.Type, visiting map[types.Type]bool) {
	if t == nil || visiting[t] {
		return
	}
	visiting[t] = true
	defer delete(visiting, t)
	if ft, ok := t.(*types.Function); ok && ft != nil {
		for _, callbackParam := range ft.Params {
			l.prepareABICleanupType(pkgPath, callbackParam, visiting)
		}
		return
	}
	if !l.abiCallerCleanupNeedsGlue(t) {
		return
	}
	sym, ok := l.ensureDropGlue(pkgPath, t)
	if !ok {
		fail("internal lowering error: missing drop glue for ABI cleanup type %s", t)
	}
	l.recordDropGlue(t, sym)
}

func (l *lowerer) abiCallerCleanupNeedsGlue(t types.Type) bool {
	if t == nil || abi.IsStrParamType(t) {
		return false
	}
	if _, ok := t.(*types.Function); ok {
		return false
	}
	return l.needsDrop(t)
}

func convertConstAggregateElems(elems []hir.ConstValue) []lir.ConstValue {
	out := make([]lir.ConstValue, len(elems))
	for i, elem := range elems {
		out[i] = convertConstValue(elem)
	}
	return out
}

func convertConstValue(v hir.ConstValue) lir.ConstValue {
	switch v.Kind {
	case hir.ConstInt:
		return lir.ConstValue{Kind: lir.ConstInt, Int: v.Int}
	case hir.ConstBool:
		return lir.ConstValue{Kind: lir.ConstBool, Bool: v.Bool}
	case hir.ConstFloat:
		return lir.ConstValue{Kind: lir.ConstFloat, Float: v.Float}
	case hir.ConstStr:
		return lir.ConstValue{Kind: lir.ConstStr, Str: v.Str}
	case hir.ConstArray:
		return lir.ConstValue{Kind: lir.ConstArray, Elems: convertConstAggregateElems(v.Elems)}
	case hir.ConstTuple:
		return lir.ConstValue{Kind: lir.ConstTuple, Elems: convertConstAggregateElems(v.Elems)}
	case hir.ConstStruct:
		return lir.ConstValue{Kind: lir.ConstStruct, Elems: convertConstAggregateElems(v.Elems)}
	case hir.ConstEnum:
		return lir.ConstValue{Kind: lir.ConstEnum, VariantIndex: v.VariantIndex, Elems: convertConstAggregateElems(v.Elems)}
	case hir.ConstUnit:
		fail("unit constant is not storable in a global initializer")
		return lir.ConstValue{}
	case hir.ConstType:
		fail("type value constant is not storable in a global initializer")
		return lir.ConstValue{}
	default:
		fail("unsupported constant value kind %d in global initializer", v.Kind)
		return lir.ConstValue{}
	}
}
