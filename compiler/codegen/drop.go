package codegen

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/consteval"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
)

type dropImpl struct {
	self   types.Type
	method *hir.Method
}

func collectDropImpls(program *hir.Program) []dropImpl {
	var result []dropImpl
	if program == nil {
		return result
	}
	for _, pkg := range program.Packages {
		for _, impl := range pkg.Impls {
			if impl == nil || !impl.Trait.Builtin || impl.Trait.Name != "Drop" {
				continue
			}
			method := impl.Methods["drop"]
			if method != nil && method.Fn != nil {
				result = append(result, dropImpl{self: impl.SelfType, method: method})
			}
		}
	}
	return result
}

func (s *sharedCodegen) dropMethodFor(t types.Type) *hir.Method {
	if t == nil {
		return nil
	}
	for _, impl := range s.dropImpls {
		if types.Equal(impl.self, t) {
			return impl.method
		}
	}
	return nil
}

func (s *sharedCodegen) needsDrop(t types.Type) bool {
	return s.needsDropVisiting(t, make(map[types.Type]bool))
}

func (s *sharedCodegen) needsDropVisiting(t types.Type, visiting map[types.Type]bool) bool {
	if t == nil || visiting[t] {
		return false
	}
	visiting[t] = true
	defer delete(visiting, t)
	if s.dropMethodFor(t) != nil {
		return true
	}
	switch t := t.(type) {
	case *types.Nominal:
		if t.Underlying == nil {
			return false
		}
		return s.needsDropVisiting(t.Underlying, visiting)
	case *types.Struct:
		for _, field := range t.Fields {
			if s.needsDropVisiting(field.Type, visiting) {
				return true
			}
		}
		return false
	case *types.Enum:
		for _, variant := range t.Variants {
			if variant.Type != nil && s.needsDropVisiting(variant.Type, visiting) {
				return true
			}
		}
		return false
	case *types.Tuple:
		for _, elem := range t.Elems {
			if s.needsDropVisiting(elem, visiting) {
				return true
			}
		}
		return false
	case *types.Array:
		return t.Length > 0 && s.needsDropVisiting(t.Elem, visiting)
	case *types.Function:
		return true
	default:
		return false
	}
}

type dropPathKind uint8

const (
	dropPathField dropPathKind = iota + 1
	dropPathTuple
	dropPathArray
)

type dropStep struct {
	kind  dropPathKind
	index uint64
}

type dropChild struct {
	transparent bool
	step        dropStep
	node        *dropNode
}

type dropNode struct {
	typ         types.Type
	method      *hir.Method
	enumPayload bool
	wholeArray  bool
	funcValue   bool
	flag        ir.Alloca
	hasFlag     bool
	children    []dropChild
}

func (g *functionGenerator) newDropFlag(name string) ir.Alloca {
	flag := g.builder.Alloca(g.ctx.Int(1), name)
	g.builder.Store(g.ctx.ConstInt(g.ctx.Int(1), 0), flag)
	return flag
}

func (g *functionGenerator) buildDropNode(t types.Type, name string) (*dropNode, error) {
	if t == nil || !g.shared.needsDrop(t) {
		return nil, nil
	}
	node := &dropNode{typ: t, method: g.shared.dropMethodFor(t)}
	if node.method != nil {
		node.flag = g.newDropFlag(name + ".drop")
		node.hasFlag = true
	}
	appendChild := func(child dropChild) error {
		if child.node == nil {
			return nil
		}
		node.children = append(node.children, child)
		return nil
	}
	switch t := t.(type) {
	case *types.Nominal:
		if t.Underlying == nil {
			break
		}
		switch u := t.Underlying.(type) {
		case *types.Struct:
			for i, field := range u.Fields {
				if !g.shared.needsDrop(field.Type) {
					continue
				}
				child, err := g.buildDropNode(field.Type, fmt.Sprintf("%s.f%d", name, i))
				if err != nil {
					return nil, err
				}
				_ = appendChild(dropChild{step: dropStep{kind: dropPathField, index: uint64(i)}, node: child})
			}
		case *types.Enum:
			if g.enumPayloadNeedsDrop(u) {
				if !node.hasFlag {
					node.flag = g.newDropFlag(name + ".drop")
					node.hasFlag = true
				}
				node.enumPayload = true
			}
		default:
			if g.shared.needsDrop(u) {
				child, err := g.buildDropNode(u, name+".new")
				if err != nil {
					return nil, err
				}
				_ = appendChild(dropChild{transparent: true, node: child})
			}
		}
	case *types.Struct:
		for i, field := range t.Fields {
			if !g.shared.needsDrop(field.Type) {
				continue
			}
			child, err := g.buildDropNode(field.Type, fmt.Sprintf("%s.f%d", name, i))
			if err != nil {
				return nil, err
			}
			_ = appendChild(dropChild{step: dropStep{kind: dropPathField, index: uint64(i)}, node: child})
		}
	case *types.Tuple:
		for i, elem := range t.Elems {
			if !g.shared.needsDrop(elem) {
				continue
			}
			child, err := g.buildDropNode(elem, fmt.Sprintf("%s.t%d", name, i))
			if err != nil {
				return nil, err
			}
			_ = appendChild(dropChild{step: dropStep{kind: dropPathTuple, index: uint64(i)}, node: child})
		}
	case *types.Array:
		if t.Length > 0 && g.shared.needsDrop(t.Elem) {
			if t.Length <= 256 {
				for i := uint64(0); i < t.Length; i++ {
					child, err := g.buildDropNode(t.Elem, fmt.Sprintf("%s.a%d", name, i))
					if err != nil {
						return nil, err
					}
					_ = appendChild(dropChild{step: dropStep{kind: dropPathArray, index: i}, node: child})
				}
			} else {
				node.flag = g.newDropFlag(name + ".drop")
				node.hasFlag = true
				node.wholeArray = true
			}
		}
	case *types.Enum:
		if g.enumPayloadNeedsDrop(t) {
			if !node.hasFlag {
				node.flag = g.newDropFlag(name + ".drop")
				node.hasFlag = true
			}
			node.enumPayload = true
		}
	case *types.Function:
		node.flag = g.newDropFlag(name + ".drop")
		node.hasFlag = true
		node.funcValue = true
	}
	if !node.hasFlag && len(node.children) == 0 && node.method == nil {
		return nil, nil
	}
	return node, nil
}

func (g *functionGenerator) enumPayloadNeedsDrop(e *types.Enum) bool {
	if e == nil {
		return false
	}
	for _, variant := range e.Variants {
		if variant.Type != nil && g.shared.needsDrop(variant.Type) {
			return true
		}
	}
	return false
}

func (g *functionGenerator) ensureLocalDrop(local *hir.Local, slot ir.Alloca) error {
	if local == nil || !g.shared.needsDrop(local.Type) {
		return nil
	}
	if g.dropStates[local] != nil {
		return nil
	}
	g.dropCounter++
	node, err := g.buildDropNode(local.Type, fmt.Sprintf("%s.drop%d", local.Name, g.dropCounter))
	if err != nil {
		return err
	}
	g.dropStates[local] = node
	return nil
}

func (g *functionGenerator) setNodeFlags(node *dropNode, initialized bool) {
	if node == nil {
		return
	}
	if node.hasFlag {
		var v uint64
		if initialized {
			v = 1
		}
		g.builder.Store(g.ctx.ConstInt(g.ctx.Int(1), v), node.flag)
	}
	for _, child := range node.children {
		g.setNodeFlags(child.node, initialized)
	}
}

func (g *functionGenerator) initLocalDrop(local *hir.Local) {
	if local == nil {
		return
	}
	g.setNodeFlags(g.dropStates[local], true)
}

func (g *functionGenerator) clearLocalDrop(local *hir.Local) {
	if local == nil {
		return
	}
	g.setNodeFlags(g.dropStates[local], false)
}

func (g *functionGenerator) dropLocal(local *hir.Local) error {
	if local == nil {
		return nil
	}
	node := g.dropStates[local]
	if node == nil {
		return nil
	}
	slot, ok := g.slots[local]
	if !ok {
		return fmt.Errorf("local %s has no stack slot for drop", local.Name)
	}
	return g.dropNodeAt(slot.Value, node)
}

func (g *functionGenerator) dropNodeAt(ptr llvm.Value[llvm.PtrT], node *dropNode) error {
	if node == nil {
		return nil
	}
	if node.hasFlag {
		loaded := g.builder.Load[llvm.DynT](node.flag, g.ctx.Int(1).DynType(), "drop.flag")
		cond, err := g.asInt(loaded.Value)
		if err != nil {
			return err
		}
		thenBlock := g.fn.NewBlock("drop.then")
		mergeBlock := g.fn.NewBlock("drop.merge")
		g.builder.CondBr(cond, thenBlock, mergeBlock)
		g.builder.MoveToEnd(thenBlock)
		g.term = false
		g.builder.Store(g.ctx.ConstInt(g.ctx.Int(1), 0), node.flag)
		if node.method != nil {
			if err := g.callDropMethod(node.method, ptr); err != nil {
				return err
			}
		}
		if node.enumPayload {
			if en := g.enumOf(node.typ); en != nil {
				if err := g.dropEnumPayload(ptr, en); err != nil {
					return err
				}
			}
		}
		if node.wholeArray {
			if err := g.dropValueAt(ptr, node.typ); err != nil {
				return err
			}
		}
		if node.funcValue {
			if err := g.dropFunctionValue(ptr); err != nil {
				return err
			}
		}
		if !g.term {
			g.builder.Br(mergeBlock)
		}
		g.builder.MoveToEnd(mergeBlock)
		g.term = false
	}
	for _, child := range node.children {
		childPtr, err := g.dropChildPtr(ptr, node.typ, child)
		if err != nil {
			return err
		}
		if err := g.dropNodeAt(childPtr, child.node); err != nil {
			return err
		}
	}
	return nil
}

func (g *functionGenerator) enumOf(t types.Type) *types.Enum {
	if t == nil {
		return nil
	}
	switch t := t.(type) {
	case *types.Nominal:
		if t.Underlying != nil {
			return g.enumOf(t.Underlying)
		}
	case *types.Enum:
		return t
	}
	return nil
}

func (g *functionGenerator) dropChildPtr(ptr llvm.Value[llvm.PtrT], parent types.Type, child dropChild) (llvm.Value[llvm.PtrT], error) {
	if child.transparent {
		return ptr, nil
	}
	container, err := llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, parent)
	if err != nil {
		return llvm.Value[llvm.PtrT]{}, err
	}
	zero := g.ctx.ConstInt(g.ctx.Int(32), 0).Value
	index := g.ctx.ConstInt(g.ctx.Int(32), child.step.index).Value
	return g.builder.GEP(container, ptr, []llvm.ValueRef[llvm.IntT]{zero, index}, ""), nil
}

func (g *functionGenerator) callDropMethod(method *hir.Method, ptr llvm.Value[llvm.PtrT]) error {
	if method == nil || method.Fn == nil {
		return nil
	}
	callee, ok := g.functions[method.Fn.Key()]
	if !ok {
		return fmt.Errorf("drop method %s has no declaration", method.Fn.Name)
	}
	g.builder.Call[llvm.VoidT](callee, []llvm.AnyValue{ptr.Dyn()}, "")
	return nil
}

func (g *functionGenerator) dropValueAt(ptr llvm.Value[llvm.PtrT], typ types.Type) error {
	if typ == nil || !g.shared.needsDrop(typ) {
		return nil
	}
	if method := g.shared.dropMethodFor(typ); method != nil {
		if err := g.callDropMethod(method, ptr); err != nil {
			return err
		}
	}
	switch t := typ.(type) {
	case *types.Nominal:
		if t.Underlying == nil {
			return nil
		}
		switch u := t.Underlying.(type) {
		case *types.Struct:
			return g.dropStructFields(ptr, t, u)
		case *types.Enum:
			return g.dropEnumPayload(ptr, u)
		default:
			return g.dropValueAt(ptr, u)
		}
	case *types.Struct:
		return g.dropStructFields(ptr, t, t)
	case *types.Tuple:
		return g.dropTuple(ptr, t)
	case *types.Array:
		return g.dropArray(ptr, t)
	case *types.Enum:
		return g.dropEnumPayload(ptr, t)
	case *types.Function:
		return g.dropFunctionValue(ptr)
	default:
		return nil
	}
}

func (g *functionGenerator) dropFunctionValue(ptr llvm.Value[llvm.PtrT]) error {
	pairType := g.ctx.Struct([]llvm.AnyType{g.ctx.Ptr(0), g.ctx.Ptr(0)}, false)
	zero := g.ctx.ConstInt(g.ctx.Int(32), 0).Value
	one := g.ctx.ConstInt(g.ctx.Int(32), 1).Value
	envPtrField := g.builder.GEP(pairType, ptr, []llvm.ValueRef[llvm.IntT]{zero, one}, "")
	loadedEnv := g.builder.Load[llvm.DynT](envPtrField, g.ctx.Ptr(0).DynType(), "closure.env")
	env, err := loadedEnv.Value.As[llvm.PtrT]()
	if err != nil {
		return err
	}
	nonNull := g.builder.IsNotNull(env.Dyn(), "")
	thenBlock := g.fn.NewBlock("drop.closure.then")
	mergeBlock := g.fn.NewBlock("drop.closure.merge")
	g.builder.CondBr(nonNull, thenBlock, mergeBlock)
	g.builder.MoveToEnd(thenBlock)
	g.term = false
	headerType := g.ctx.Struct([]llvm.AnyType{g.ctx.Ptr(0), g.ctx.Int(1)}, false)
	dropFnField := g.builder.GEP(headerType, env, []llvm.ValueRef[llvm.IntT]{zero, zero}, "")
	loadedDrop := g.builder.Load[llvm.DynT](dropFnField, g.ctx.Ptr(0).DynType(), "closure.dropfn")
	dropFn, err := loadedDrop.Value.As[llvm.PtrT]()
	if err != nil {
		return err
	}
	sig := g.ctx.Fn(g.ctx.Void(), []llvm.AnyType{g.ctx.Ptr(0)}, false)
	g.builder.CallIndirect[llvm.VoidT](dropFn, sig, []llvm.AnyValue{env.Dyn()}, "")
	if !g.term {
		g.builder.Br(mergeBlock)
	}
	g.builder.MoveToEnd(mergeBlock)
	g.term = false
	return nil
}

func (g *functionGenerator) dropStructFields(ptr llvm.Value[llvm.PtrT], parent types.Type, st *types.Struct) error {
	container, err := llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, parent)
	if err != nil {
		return err
	}
	zero := g.ctx.ConstInt(g.ctx.Int(32), 0).Value
	for i, field := range st.Fields {
		if !g.shared.needsDrop(field.Type) {
			continue
		}
		idx := g.ctx.ConstInt(g.ctx.Int(32), uint64(i)).Value
		fieldPtr := g.builder.GEP(container, ptr, []llvm.ValueRef[llvm.IntT]{zero, idx}, "")
		if err := g.dropValueAt(fieldPtr, field.Type); err != nil {
			return err
		}
	}
	return nil
}

func (g *functionGenerator) dropTuple(ptr llvm.Value[llvm.PtrT], tuple *types.Tuple) error {
	container, err := llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, tuple)
	if err != nil {
		return err
	}
	zero := g.ctx.ConstInt(g.ctx.Int(32), 0).Value
	for i, elem := range tuple.Elems {
		if !g.shared.needsDrop(elem) {
			continue
		}
		idx := g.ctx.ConstInt(g.ctx.Int(32), uint64(i)).Value
		elemPtr := g.builder.GEP(container, ptr, []llvm.ValueRef[llvm.IntT]{zero, idx}, "")
		if err := g.dropValueAt(elemPtr, elem); err != nil {
			return err
		}
	}
	return nil
}

func (g *functionGenerator) dropArray(ptr llvm.Value[llvm.PtrT], arr *types.Array) error {
	if arr.Length == 0 || !g.shared.needsDrop(arr.Elem) {
		return nil
	}
	container, err := llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, arr)
	if err != nil {
		return err
	}
	i64 := g.ctx.Int(64)
	idxSlot := g.builder.Alloca(i64, "drop.arr.idx")
	g.builder.Store(g.ctx.ConstInt(i64, 0), idxSlot)
	condBlock := g.fn.NewBlock("drop.arr.cond")
	bodyBlock := g.fn.NewBlock("drop.arr.body")
	endBlock := g.fn.NewBlock("drop.arr.end")
	g.builder.Br(condBlock)

	g.builder.MoveToEnd(condBlock)
	g.term = false
	loaded := g.builder.Load[llvm.DynT](idxSlot, i64.DynType(), "")
	idx, err := g.asInt(loaded.Value)
	if err != nil {
		return err
	}
	limit := g.ctx.ConstInt(i64, arr.Length).Value
	inRange := g.builder.ICmp(llvm.IntULT, idx, limit, "")
	g.builder.CondBr(inRange, bodyBlock, endBlock)

	g.builder.MoveToEnd(bodyBlock)
	g.term = false
	zero := g.ctx.ConstInt(i64, 0).Value
	elemPtr := g.builder.GEP(container, ptr, []llvm.ValueRef[llvm.IntT]{zero, idx}, "")
	if err := g.dropValueAt(elemPtr, arr.Elem); err != nil {
		return err
	}
	next := g.builder.Add(idx, g.ctx.ConstInt(i64, 1), "")
	g.builder.Store(next, idxSlot)
	g.builder.Br(condBlock)

	g.builder.MoveToEnd(endBlock)
	g.term = false
	return nil
}

func (g *functionGenerator) dropEnumPayload(ptr llvm.Value[llvm.PtrT], en *types.Enum) error {
	if en == nil || len(en.Variants) == 0 || !g.enumPayloadNeedsDrop(en) {
		return nil
	}
	if len(en.Variants) == 1 {
		variant := en.Variants[0]
		if variant.Type == nil || !g.shared.needsDrop(variant.Type) {
			return nil
		}
		return g.dropValueAt(ptr, variant.Type)
	}
	info, err := enumLLVMInfoOf(g.ctx, g.layout, g.shared.typeCtx, en)
	if err != nil {
		return err
	}
	tagType := g.ctx.Int(en.TagBits)
	zero := g.ctx.ConstInt(g.ctx.Int(32), 0).Value
	tagPtr := g.builder.GEP(info.llvmType, ptr, []llvm.ValueRef[llvm.IntT]{zero, zero}, "")
	loadedTag := g.builder.Load[llvm.DynT](tagPtr, tagType.DynType(), "")
	tag, err := g.asInt(loadedTag.Value)
	if err != nil {
		return err
	}
	endBlock := g.fn.NewBlock("drop.enum.end")
	for _, variant := range en.Variants {
		if variant.Type == nil || !g.shared.needsDrop(variant.Type) {
			continue
		}
		caseBlock := g.fn.NewBlock("drop.enum.case")
		nextBlock := g.fn.NewBlock("drop.enum.next")
		expected := g.ctx.ConstInt(tagType, variant.Discriminant).Value
		cond := g.builder.ICmp(llvm.IntEQ, tag, expected, "")
		g.builder.CondBr(cond, caseBlock, nextBlock)

		g.builder.MoveToEnd(caseBlock)
		g.term = false
		var payloadPtr llvm.Value[llvm.PtrT]
		if info.hasUnion {
			one := g.ctx.ConstInt(g.ctx.Int(32), 1).Value
			payloadPtr = g.builder.GEP(info.llvmType, ptr, []llvm.ValueRef[llvm.IntT]{zero, one}, "")
		} else {
			payloadType, err := llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, variant.Type)
			if err != nil {
				return err
			}
			payloadPtr = g.builder.Alloca(payloadType, "drop.enum.payload").Value
		}
		if err := g.dropValueAt(payloadPtr, variant.Type); err != nil {
			return err
		}
		if !g.term {
			g.builder.Br(endBlock)
		}
		g.builder.MoveToEnd(nextBlock)
		g.term = false
	}
	g.builder.Br(endBlock)
	g.builder.MoveToEnd(endBlock)
	g.term = false
	return nil
}

func (g *functionGenerator) resolveLocalPlace(expr hir.Expr) (*hir.Local, []dropStep, bool) {
	if expr == nil {
		return nil, nil, false
	}
	switch e := expr.(type) {
	case *hir.LocalRef:
		if e.Local == nil {
			return nil, nil, false
		}
		return e.Local, nil, true
	case *hir.FieldExpr:
		if e.AutoDeref {
			return nil, nil, false
		}
		local, steps, ok := g.resolveLocalPlace(e.Base)
		if !ok {
			return nil, nil, false
		}
		steps = append(steps, dropStep{kind: dropPathField, index: uint64(e.FieldIndex)})
		return local, steps, true
	case *hir.IndexExpr:
		local, steps, ok := g.resolveLocalPlace(e.Base)
		if !ok {
			return nil, nil, false
		}
		if e.IsTuple {
			steps = append(steps, dropStep{kind: dropPathTuple, index: uint64(e.TupleIndex)})
			return local, steps, true
		}
		value, err := consteval.Eval(e.Index)
		if err != nil || value.Kind != hir.ConstInt {
			return nil, nil, false
		}
		steps = append(steps, dropStep{kind: dropPathArray, index: value.Int})
		return local, steps, true
	default:
		return nil, nil, false
	}
}

func findDropNode(node *dropNode, steps []dropStep) *dropNode {
	if node == nil {
		return nil
	}
	if len(steps) == 0 {
		return node
	}
	step := steps[0]
	for _, child := range node.children {
		if child.transparent {
			if found := findDropNode(child.node, steps); found != nil {
				return found
			}
			continue
		}
		if child.step == step {
			return findDropNode(child.node, steps[1:])
		}
	}
	return nil
}

func (g *functionGenerator) placeDropNode(expr hir.Expr) (*hir.Local, []dropStep, *dropNode, bool) {
	local, steps, ok := g.resolveLocalPlace(expr)
	if !ok {
		return nil, nil, nil, false
	}
	node := findDropNode(g.dropStates[local], steps)
	if node == nil {
		return local, steps, nil, false
	}
	return local, steps, node, true
}

func (g *functionGenerator) clearPlaceDrop(expr hir.Expr) {
	if _, _, node, ok := g.placeDropNode(expr); ok {
		g.setNodeFlags(node, false)
	}
}

func (g *functionGenerator) initPlaceDrop(expr hir.Expr) {
	if _, _, node, ok := g.placeDropNode(expr); ok {
		g.setNodeFlags(node, true)
	}
}

func (g *functionGenerator) dropPlaceOld(ptr llvm.Value[llvm.PtrT], expr hir.Expr, typ types.Type) error {
	if typ == nil || !g.shared.needsDrop(typ) {
		return nil
	}
	if _, _, node, ok := g.placeDropNode(expr); ok {
		return g.dropNodeAt(ptr, node)
	}
	if _, _, ok := g.resolveLocalPlace(expr); ok {
		return nil
	}
	return g.dropValueAt(ptr, typ)
}
