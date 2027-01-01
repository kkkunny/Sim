package lir

import (
	"fmt"
	"sort"

	"github.com/kkkunny/Sim/compiler/symbol"
	"github.com/kkkunny/Sim/compiler/types"
)

// Verify 检查 LIR 的结构与类型不变量：具体类型、局部量/块引用、
// 操作数与 place 类型、调用签名/返回值、聚合与枚举构造、终结指令与全局初始化常量。
func Verify(program *Program) error {
	if program == nil {
		return fmt.Errorf("nil program")
	}
	if program.Types == nil {
		return fmt.Errorf("program has no type context")
	}
	if program.Main == nil {
		return fmt.Errorf("program has no main function")
	}
	funcs := make(map[symbol.Key]*Function)
	globals := make(map[symbol.Key]*Global)
	var funcOrder []*Function
	for i, pkg := range program.Packages {
		if pkg == nil {
			return fmt.Errorf("package %d is nil", i)
		}
		for j, fn := range pkg.Functions {
			if fn == nil {
				return fmt.Errorf("package %q function %d is nil", pkg.Path, j)
			}
			if _, exists := funcs[fn.Symbol]; exists {
				return fmt.Errorf("duplicate function symbol %s", fn.Symbol)
			}
			funcs[fn.Symbol] = fn
			funcOrder = append(funcOrder, fn)
		}
		for k, g := range pkg.Globals {
			if g == nil {
				return fmt.Errorf("package %q global %d is nil", pkg.Path, k)
			}
			if _, exists := globals[g.Symbol]; exists {
				return fmt.Errorf("duplicate global symbol %s", g.Symbol)
			}
			globals[g.Symbol] = g
			if err := verifyType(program.Types, g.Type); err != nil {
				return fmt.Errorf("global %s type: %w", g.Symbol, err)
			}
			if g.External && g.HasInit {
				return fmt.Errorf("external global %s has an initializer", g.Symbol)
			}
			if g.HasInit {
				if err := verifyConstValue(program.Types, g.Type, g.Init, 0, false); err != nil {
					return fmt.Errorf("global %s initializer: %w", g.Symbol, err)
				}
			}
		}
	}
	if err := ValidateNodeInterfaces(program); err != nil {
		return err
	}
	if err := verifyDropGlues(program, funcs); err != nil {
		return err
	}
	mainFn, ok := funcs[program.Main.Symbol]
	if !ok || mainFn != program.Main {
		return fmt.Errorf("main function %s is not declared in any package", program.Main.Symbol)
	}
	if mainFn.External {
		return fmt.Errorf("main function %s must not be external", mainFn.Symbol)
	}
	if mainFn.HasEnv {
		return fmt.Errorf("main function %s must not capture an environment", mainFn.Symbol)
	}
	if len(mainFn.Params) != 0 {
		return fmt.Errorf("main function %s must not have parameters", mainFn.Symbol)
	}
	if !types.Equal(mainFn.ResultType(), types.UnitType) {
		return fmt.Errorf("main function %s must return unit, found %s", mainFn.Symbol, mainFn.ResultType())
	}
	for _, fn := range funcOrder {
		if err := verifyFunction(program, fn, funcs, globals); err != nil {
			return fmt.Errorf("function %s: %w", fn.Symbol, err)
		}
	}
	return nil
}

func verifyDropGlues(program *Program, funcs map[symbol.Key]*Function) error {
	if len(program.DropGlues) > 0 {
		keys := make([]string, 0, len(program.DropGlues))
		for key := range program.DropGlues {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if key == "" {
				return fmt.Errorf("drop glue entry has an empty type key")
			}
			sym := program.DropGlues[key]
			if sym.IsZero() {
				return fmt.Errorf("drop glue for type key %q has an empty symbol", key)
			}
			fn, ok := funcs[sym]
			if !ok || fn == nil {
				return fmt.Errorf("drop glue for type key %q references missing function %s", key, sym)
			}
			if len(fn.Params) != 1 {
				return fmt.Errorf("drop glue %s must have exactly one parameter, found %d", sym, len(fn.Params))
			}
			if !types.Equal(fn.ResultType(), types.UnitType) {
				return fmt.Errorf("drop glue %s must return unit, found %s", sym, fn.ResultType())
			}
			paramType, ok := fn.LocalType(fn.Params[0]).(*types.Ptr)
			if !ok || paramType == nil || paramType.Elem == nil {
				return fmt.Errorf("drop glue %s parameter must be a typed pointer", sym)
			}
			if got := types.Key(paramType.Elem); got != key {
				return fmt.Errorf("drop glue %s parameter element type does not match registered type key %q", sym, key)
			}
		}
	}
	dropKeys := make([]string, 0, len(program.DropTypes))
	for key := range program.DropTypes {
		dropKeys = append(dropKeys, key)
	}
	sort.Strings(dropKeys)
	for _, key := range dropKeys {
		if key == "" {
			return fmt.Errorf("drop types entry has an empty type key")
		}
		if _, ok := program.DropGlues[key]; !ok {
			return fmt.Errorf("drop types entry %q has no matching drop glue", key)
		}
	}
	return nil
}

func verifyType(tctx *types.Context, t types.Type) error {
	return verifyTypeWithAllowUnit(tctx, t, false)
}

func verifyTypeAllowUnit(tctx *types.Context, t types.Type) error {
	return verifyTypeWithAllowUnit(tctx, t, true)
}

func isNilLIRType(t types.Type) bool {
	if t == nil {
		return true
	}
	switch t := t.(type) {
	case types.Bool, types.Int, types.Float, types.Str, types.Unit, types.Never, types.MetaType, types.Self:
		return false
	case *types.Nominal:
		return t == nil
	case *types.Tuple:
		return t == nil
	case *types.Array:
		return t == nil
	case *types.ArrayPattern:
		return t == nil
	case *types.Struct:
		return t == nil
	case *types.Enum:
		return t == nil
	case *types.Ref:
		return t == nil
	case *types.Ptr:
		return t == nil
	case *types.Projection:
		return t == nil
	case *types.Function:
		return t == nil
	case *types.ConstArg:
		return t == nil
	default:
		return false
	}
}

func verifyTypeChildrenNonNil(t types.Type) error {
	switch t := t.(type) {
	case *types.Nominal:
		for i, arg := range t.TypeArgs {
			if isNilLIRType(arg) {
				return fmt.Errorf("nominal type argument %d is nil", i)
			}
		}
		// 接口 nil 与 typed-nil（例如 (*types.Struct)(nil)）需要区分：
		// opaque 名义类型允许 Underlying 为接口 nil，但任何 typed-nil 都是非法的，
		// 且 types.Walk 会跳过 nil 子节点，因此必须在此显式检查。
		if t.Underlying != nil && isNilLIRType(t.Underlying) {
			return fmt.Errorf("nominal type %s has nil underlying type", t)
		}
	case *types.Tuple:
		for i, elem := range t.Elems {
			if isNilLIRType(elem) {
				return fmt.Errorf("tuple element %d has nil type", i)
			}
		}
	case *types.Array:
		if isNilLIRType(t.Elem) {
			return fmt.Errorf("array element has nil type")
		}
	case *types.ArrayPattern:
		if isNilLIRType(t.LengthType) {
			return fmt.Errorf("array pattern length type is nil")
		}
		if isNilLIRType(t.Elem) {
			return fmt.Errorf("array pattern element has nil type")
		}
	case *types.Struct:
		for i, field := range t.Fields {
			if isNilLIRType(field.Type) {
				name := field.Name
				if name == "" {
					name = fmt.Sprintf("#%d", i)
				}
				return fmt.Errorf("struct field %q has nil type", name)
			}
		}
	case *types.Enum:
		for i, variant := range t.Variants {
			// 无负载变体的 Type 是接口 nil，属于合法 unit 变体；
			// typed-nil 负载类型必须显式拒绝。
			if variant.Type != nil && isNilLIRType(variant.Type) {
				name := variant.Name
				if name == "" {
					name = fmt.Sprintf("#%d", i)
				}
				return fmt.Errorf("enum variant %q has nil type", name)
			}
		}
	case *types.Ref:
		if isNilLIRType(t.Elem) {
			return fmt.Errorf("reference element type is nil")
		}
	case *types.Ptr:
		// 原始无类型指针（Elem 为 nil 接口）是合法内部类型；
		// 但指向 typed-nil 的指针必须显式拒绝，避免后续 String/遍历 panic。
		if t.Elem != nil && isNilLIRType(t.Elem) {
			return fmt.Errorf("pointer element type is nil")
		}
	case *types.Function:
		for i, param := range t.Params {
			if isNilLIRType(param) {
				return fmt.Errorf("function parameter %d has nil type", i)
			}
		}
		if isNilLIRType(t.Result) {
			return fmt.Errorf("function result type is nil")
		}
	case *types.ConstArg:
		if isNilLIRType(t.ValueType) {
			return fmt.Errorf("const argument value type is nil")
		}
	}
	return nil
}

func verifyTypeWithAllowUnit(tctx *types.Context, t types.Type, allowUnit bool) error {
	if isNilLIRType(t) {
		return fmt.Errorf("nil type")
	}
	var err error
	allowByNode := make(map[types.Type]bool)
	types.Walk(t, types.WalkVisitor{
		Visit: func(node types.WalkNode) types.WalkAction {
			if err != nil {
				return types.WalkStop
			}
			typ := node.Type
			allowed := allowUnit
			if node.Parent != nil {
				switch node.Edge {
				case types.EdgeFunctionResult:
					allowed = true
				case types.EdgeNominalUnderlying:
					allowed = allowByNode[node.Parent]
				default:
					allowed = false
				}
			}
			allowByNode[typ] = allowed
			if err = verifyTypeChildrenNonNil(typ); err != nil {
				return types.WalkStop
			}
			if types.Equal(typ, types.UnitType) || types.IsNever(typ) {
				if allowed {
					return types.WalkSkipChildren
				}
				err = fmt.Errorf("type %s is not storable in LIR", typ)
				return types.WalkStop
			}
			switch typ := typ.(type) {
			case types.Self, *types.Projection:
				err = fmt.Errorf("abstract type %s in LIR", typ)
				return types.WalkStop
			case types.MetaType:
				err = fmt.Errorf("compile-time type %s in LIR", typ)
				return types.WalkStop
			case *types.Nominal:
				if typ.PackagePath == "" && typ.Name == "" {
					err = fmt.Errorf("nominal type without identity")
					return types.WalkStop
				}
			}
			return types.WalkContinue
		},
		Leave: func(node types.WalkNode) {
			if err != nil {
				return
			}
			nominal, ok := node.Type.(*types.Nominal)
			if ok && nominal.Underlying == nil && !tctx.IsOpaque(nominal) {
				err = fmt.Errorf("nominal type %s has no underlying type", nominal)
			}
		},
		Edge: func(parent types.Type, child types.TypeChild) bool {
			if child.Edge == types.EdgeNominalUnderlying {
				if nominal, ok := parent.(*types.Nominal); ok && tctx.IsOpaque(nominal) {
					return false
				}
			}
			return true
		},
	})
	return err
}

func verifyConstValue(tctx *types.Context, typ types.Type, v ConstValue, depth int, allowStr bool) error {
	if depth > 1024 {
		return fmt.Errorf("constant value nesting too deep")
	}
	if typ == nil {
		return fmt.Errorf("constant has nil type")
	}
	if err := verifyType(tctx, typ); err != nil {
		return err
	}
	base := types.Underlying(typ)
	switch v.Kind {
	case ConstBool:
		if _, ok := base.(types.Bool); !ok {
			return fmt.Errorf("bool constant has type %s", typ)
		}
		return nil
	case ConstInt:
		if _, ok := base.(types.Int); !ok {
			return fmt.Errorf("integer constant has type %s", typ)
		}
		return nil
	case ConstFloat:
		if _, ok := base.(types.Float); !ok {
			return fmt.Errorf("float constant has type %s", typ)
		}
		return nil
	case ConstStr:
		if !allowStr {
			return fmt.Errorf("string constant is not allowed in global or aggregate constant")
		}
		if _, ok := base.(types.Str); !ok {
			return fmt.Errorf("string constant has type %s", typ)
		}
		return nil
	case ConstNull:
		switch base.(type) {
		case *types.Ptr, *types.Ref:
			return nil
		default:
			return fmt.Errorf("null constant has non-pointer type %s", typ)
		}
	case ConstArray:
		arr, ok := base.(*types.Array)
		if !ok {
			return fmt.Errorf("array constant has type %s", typ)
		}
		if uint64(len(v.Elems)) != arr.Length {
			return fmt.Errorf("array constant has %d element(s), want %d", len(v.Elems), arr.Length)
		}
		for i, elem := range v.Elems {
			if err := verifyConstValue(tctx, arr.Elem, elem, depth+1, false); err != nil {
				return fmt.Errorf("array element %d: %w", i, err)
			}
		}
		return nil
	case ConstTuple:
		tuple, ok := base.(*types.Tuple)
		if !ok {
			return fmt.Errorf("tuple constant has type %s", typ)
		}
		if len(v.Elems) != len(tuple.Elems) {
			return fmt.Errorf("tuple constant has %d element(s), want %d", len(v.Elems), len(tuple.Elems))
		}
		for i, elem := range v.Elems {
			if err := verifyConstValue(tctx, tuple.Elems[i], elem, depth+1, false); err != nil {
				return fmt.Errorf("tuple element %d: %w", i, err)
			}
		}
		return nil
	case ConstStruct:
		st, ok := base.(*types.Struct)
		if !ok {
			return fmt.Errorf("struct constant has type %s", typ)
		}
		if len(v.Elems) != len(st.Fields) {
			return fmt.Errorf("struct constant has %d field(s), want %d", len(v.Elems), len(st.Fields))
		}
		for i, field := range v.Elems {
			if err := verifyConstValue(tctx, st.Fields[i].Type, field, depth+1, false); err != nil {
				return fmt.Errorf("struct field %s: %w", st.Fields[i].Name, err)
			}
		}
		return nil
	case ConstEnum:
		en, ok := base.(*types.Enum)
		if !ok {
			return fmt.Errorf("enum constant has type %s", typ)
		}
		if len(en.Variants) == 0 || v.VariantIndex < 0 || v.VariantIndex >= len(en.Variants) {
			return fmt.Errorf("enum constant variant index %d out of range", v.VariantIndex)
		}
		variant := en.Variants[v.VariantIndex]
		if variant.Type == nil {
			if len(v.Elems) != 0 {
				return fmt.Errorf("unit variant %s has payload", variant.Name)
			}
			return nil
		}
		if len(v.Elems) != 1 {
			return fmt.Errorf("variant %s requires one payload value", variant.Name)
		}
		if err := verifyConstValue(tctx, variant.Type, v.Elems[0], depth+1, false); err != nil {
			return fmt.Errorf("variant %s payload: %w", variant.Name, err)
		}
		return nil
	default:
		return fmt.Errorf("invalid constant kind %d", v.Kind)
	}
}

func verifyFunction(program *Program, fn *Function, funcs map[symbol.Key]*Function, globals map[symbol.Key]*Global) error {
	if err := verifyTypeAllowUnit(program.Types, fn.ResultType()); err != nil {
		return fmt.Errorf("result: %w", err)
	}
	for i, local := range fn.Locals {
		if local.ID != LocalID(i) {
			return fmt.Errorf("local id %d out of order (index %d)", local.ID, i)
		}
		if types.Equal(local.Type, types.UnitType) || types.IsNever(local.Type) {
			return fmt.Errorf("local %s has non-storable type %s", local.Name, local.Type)
		}
		if err := verifyType(program.Types, local.Type); err != nil {
			return fmt.Errorf("local %s: %w", local.Name, err)
		}
	}
	seenParams := make(map[LocalID]bool, len(fn.Params))
	for _, id := range fn.Params {
		if int(id) >= len(fn.Locals) {
			return fmt.Errorf("parameter local %d out of range", id)
		}
		if seenParams[id] {
			return fmt.Errorf("duplicate parameter local %d", id)
		}
		seenParams[id] = true
	}
	if fn.External {
		if len(fn.Blocks) != 0 {
			return fmt.Errorf("external function has blocks")
		}
		return nil
	}
	if len(fn.Blocks) == 0 {
		return fmt.Errorf("no blocks")
	}
	blocks := make(map[BlockID]*Block, len(fn.Blocks))
	for i, block := range fn.Blocks {
		if block == nil {
			return fmt.Errorf("nil block at %d", i)
		}
		if block.ID != BlockID(i) {
			return fmt.Errorf("block id %d out of order (index %d)", block.ID, i)
		}
		if isNilInterface(block.Term) {
			return fmt.Errorf("block %s has no terminator", block.Name)
		}
		blocks[block.ID] = block
	}
	checkPlace := func(place Place) error {
		if place.IsGlobal {
			if _, ok := globals[place.Global]; !ok {
				return fmt.Errorf("unknown global %s", place.Global)
			}
		} else if int(place.Local) >= len(fn.Locals) {
			return fmt.Errorf("unknown local %d", place.Local)
		}
		for _, proj := range place.Projs {
			switch proj.Kind {
			case ProjArrayDynamic:
				if int(proj.IndexLocal) >= len(fn.Locals) {
					return fmt.Errorf("unknown array index local %d", proj.IndexLocal)
				}
				if !types.Equal(fn.LocalType(proj.IndexLocal), types.Usize) {
					return fmt.Errorf("array index local %d has type %s, want usize", proj.IndexLocal, fn.LocalType(proj.IndexLocal))
				}
			case ProjDeref, ProjField, ProjTuple, ProjArrayConst, ProjVariantPayload, ProjEnumTag, ProjFnCode, ProjFnEnv:
			default:
				return fmt.Errorf("unknown projection kind %d", proj.Kind)
			}
		}
		_, err := program.PlaceType(fn, place)
		return err
	}
	checkOperand := func(op Operand) error {
		if isNilLIRType(op.Type) {
			return fmt.Errorf("operand has nil type")
		}
		if err := verifyType(program.Types, op.Type); err != nil {
			return err
		}
		switch op.Kind {
		case OperandConst:
			return verifyConstValue(program.Types, op.Type, op.Const, 0, true)
		case OperandPlace:
			if err := checkPlace(op.Place); err != nil {
				return err
			}
			placeType, err := program.PlaceType(fn, op.Place)
			if err != nil {
				return err
			}
			if !sameLIRType(op.Type, placeType) {
				return fmt.Errorf("operand type %s does not match place type %s", op.Type, placeType)
			}
		case OperandFunction:
			target, ok := funcs[op.Function]
			if !ok {
				return fmt.Errorf("unknown function operand %s", op.Function)
			}
			ft, ok := op.Type.(*types.Function)
			if !ok {
				return fmt.Errorf("function operand has non-function type %s", op.Type)
			}
			if err := verifyFunctionTypeMatches(fn, target, ft); err != nil {
				return fmt.Errorf("function operand %s: %w", op.Function, err)
			}
		default:
			return fmt.Errorf("invalid operand kind %d", op.Kind)
		}
		return nil
	}
	checkRvalue := func(rv Rvalue, destType types.Type) error {
		if isNilInterface(rv) {
			return fmt.Errorf("nil rvalue")
		}
		checkResult := func(result types.Type) error {
			if result == nil {
				return fmt.Errorf("rvalue %T has nil result type", rv)
			}
			if err := verifyType(program.Types, result); err != nil {
				return err
			}
			if !sameLIRType(destType, result) {
				return fmt.Errorf("rvalue %T result type %s does not match destination type %s", rv, result, destType)
			}
			return nil
		}
		switch r := rv.(type) {
		case *Use:
			if err := checkOperand(r.Value); err != nil {
				return err
			}
			if !sameLIRType(r.Value.Type, destType) {
				return fmt.Errorf("use operand type %s does not match destination type %s", r.Value.Type, destType)
			}
			return nil
		case *Binary:
			if err := checkOperand(r.Left); err != nil {
				return err
			}
			if err := checkOperand(r.Right); err != nil {
				return err
			}
			if r.OperandType == nil {
				return fmt.Errorf("binary rvalue has nil operand type")
			}
			if err := verifyType(program.Types, r.OperandType); err != nil {
				return err
			}
			if !types.Equal(r.Left.Type, r.OperandType) || !types.Equal(r.Right.Type, r.OperandType) {
				return fmt.Errorf("binary operand types %s/%s do not match declared operand type %s", r.Left.Type, r.Right.Type, r.OperandType)
			}
			switch r.Op {
			case Eq, Ne, Lt, Le, Gt, Ge:
				if !types.Equal(r.Type, types.BoolType) {
					return fmt.Errorf("comparison result type %s is not bool", r.Type)
				}
				switch types.Underlying(r.OperandType).(type) {
				case types.Int, types.Float, types.Bool:
				default:
					return fmt.Errorf("comparison operand type %s is invalid", r.OperandType)
				}
				if err := verifyType(program.Types, r.Type); err != nil {
					return err
				}
			case Add, Sub, Mul, Div, Rem:
				if !types.Equal(r.Type, r.OperandType) {
					return fmt.Errorf("arithmetic result type %s does not match operand type %s", r.Type, r.OperandType)
				}
				switch types.Underlying(r.OperandType).(type) {
				case types.Int, types.Float:
				default:
					return fmt.Errorf("arithmetic operand type %s is invalid", r.OperandType)
				}
			case BitAnd, BitOr, BitXor, Shl, Shr:
				if !types.Equal(r.Type, r.OperandType) {
					return fmt.Errorf("bitwise result type %s does not match operand type %s", r.Type, r.OperandType)
				}
				if _, ok := types.Underlying(r.OperandType).(types.Int); !ok {
					return fmt.Errorf("bitwise operand type %s is not integer", r.OperandType)
				}
			default:
				return fmt.Errorf("unknown binary operator %d", r.Op)
			}
			return checkResult(r.Type)
		case *Unary:
			if err := checkOperand(r.Operand); err != nil {
				return err
			}
			if err := checkResult(r.Type); err != nil {
				return err
			}
			switch r.Op {
			case IsNull:
				if !types.Equal(r.Type, types.BoolType) {
					return fmt.Errorf("is-null result type %s is not bool", r.Type)
				}
				switch types.Underlying(r.Operand.Type).(type) {
				case *types.Ptr, *types.Ref:
				default:
					return fmt.Errorf("is-null operand type %s is not pointer-like", r.Operand.Type)
				}
			case Neg, Pos:
				if !types.Equal(r.Operand.Type, r.Type) {
					return fmt.Errorf("unary operand type %s does not match result type %s", r.Operand.Type, r.Type)
				}
				switch types.Underlying(r.Type).(type) {
				case types.Int, types.Float:
				default:
					return fmt.Errorf("unary %s operand type %s is not numeric", unaryOpName(r.Op), r.Operand.Type)
				}
			case Not:
				if !types.Equal(r.Operand.Type, r.Type) {
					return fmt.Errorf("unary operand type %s does not match result type %s", r.Operand.Type, r.Type)
				}
				if _, ok := types.Underlying(r.Type).(types.Bool); !ok {
					return fmt.Errorf("not operand type %s is not bool", r.Operand.Type)
				}
			default:
				return fmt.Errorf("unknown unary operator %d", r.Op)
			}
			return nil
		case *Cast:
			if err := checkOperand(r.Value); err != nil {
				return err
			}
			if r.SourceType == nil {
				return fmt.Errorf("cast has nil source type")
			}
			if err := verifyType(program.Types, r.SourceType); err != nil {
				return err
			}
			if !types.Equal(r.Value.Type, r.SourceType) {
				return fmt.Errorf("cast operand type %s does not match source type %s", r.Value.Type, r.SourceType)
			}
			if !validCastDomain(r.SourceType, r.Type) {
				return fmt.Errorf("cast from %s to %s is not supported", r.SourceType, r.Type)
			}
			return checkResult(r.Type)
		case *Aggregate:
			if r.Type == nil {
				return fmt.Errorf("aggregate has nil type")
			}
			if err := checkResult(r.Type); err != nil {
				return err
			}
			switch r.Kind {
			case AggregateStruct:
				_, st, ok := types.AsStruct(r.Type)
				if !ok {
					return fmt.Errorf("struct aggregate has non-struct type %s", r.Type)
				}
				if len(r.Elems) != len(st.Fields) {
					return fmt.Errorf("struct aggregate has %d element(s), want %d", len(r.Elems), len(st.Fields))
				}
				for i, elem := range r.Elems {
					if err := checkOperand(elem); err != nil {
						return fmt.Errorf("struct element %d: %w", i, err)
					}
					if !sameLIRType(elem.Type, st.Fields[i].Type) {
						return fmt.Errorf("struct element %d type %s does not match field type %s", i, elem.Type, st.Fields[i].Type)
					}
				}
			case AggregateTuple:
				tuple, ok := types.Underlying(r.Type).(*types.Tuple)
				if !ok {
					return fmt.Errorf("tuple aggregate has non-tuple type %s", r.Type)
				}
				if len(r.Elems) != len(tuple.Elems) {
					return fmt.Errorf("tuple aggregate has %d element(s), want %d", len(r.Elems), len(tuple.Elems))
				}
				for i, elem := range r.Elems {
					if err := checkOperand(elem); err != nil {
						return fmt.Errorf("tuple element %d: %w", i, err)
					}
					if !sameLIRType(elem.Type, tuple.Elems[i]) {
						return fmt.Errorf("tuple element %d type %s does not match %s", i, elem.Type, tuple.Elems[i])
					}
				}
			case AggregateArray:
				arr, ok := types.Underlying(r.Type).(*types.Array)
				if !ok {
					return fmt.Errorf("array aggregate has non-array type %s", r.Type)
				}
				if uint64(len(r.Elems)) != arr.Length {
					return fmt.Errorf("array aggregate has %d element(s), want %d", len(r.Elems), arr.Length)
				}
				for i, elem := range r.Elems {
					if err := checkOperand(elem); err != nil {
						return fmt.Errorf("array element %d: %w", i, err)
					}
					if !sameLIRType(elem.Type, arr.Elem) {
						return fmt.Errorf("array element %d type %s does not match %s", i, elem.Type, arr.Elem)
					}
				}
			default:
				return fmt.Errorf("unknown aggregate kind %d", r.Kind)
			}
			return nil
		case *EnumConstruct:
			if r.Type == nil {
				return fmt.Errorf("enum construct has nil type")
			}
			if err := checkResult(r.Type); err != nil {
				return err
			}
			_, en, ok := types.AsEnum(r.Type)
			if !ok {
				return fmt.Errorf("enum construct has non-enum type %s", r.Type)
			}
			if len(en.Variants) == 0 || r.VariantIndex < 0 || r.VariantIndex >= len(en.Variants) {
				return fmt.Errorf("enum construct has invalid variant index %d", r.VariantIndex)
			}
			variant := en.Variants[r.VariantIndex]
			if variant.Type == nil {
				if r.Payload != nil {
					return fmt.Errorf("unit variant %s has payload", variant.Name)
				}
				return nil
			}
			if r.Payload == nil {
				return fmt.Errorf("variant %s requires payload", variant.Name)
			}
			if err := checkOperand(*r.Payload); err != nil {
				return err
			}
			if !types.Equal(r.Payload.Type, variant.Type) {
				return fmt.Errorf("variant %s payload type %s does not match %s", variant.Name, r.Payload.Type, variant.Type)
			}
			return nil
		case *Borrow:
			if err := checkPlace(r.Place); err != nil {
				return err
			}
			placeType, err := program.PlaceType(fn, r.Place)
			if err != nil {
				return err
			}
			ref, ok := r.Type.(*types.Ref)
			if !ok || ref == nil {
				return fmt.Errorf("borrow has non-reference type %s", r.Type)
			}
			if !types.Equal(ref.Elem, placeType) {
				return fmt.Errorf("borrow reference element %s does not match place type %s", ref.Elem, placeType)
			}
			return checkResult(r.Type)
		case *AddrOf:
			if err := checkPlace(r.Place); err != nil {
				return err
			}
			placeType, err := program.PlaceType(fn, r.Place)
			if err != nil {
				return err
			}
			ptr, ok := r.Type.(*types.Ptr)
			if !ok || ptr == nil {
				return fmt.Errorf("addr-of has non-pointer type %s", r.Type)
			}
			if ptr.Elem != nil && !types.Equal(ptr.Elem, placeType) {
				return fmt.Errorf("addr-of pointer element %s does not match place type %s", ptr.Elem, placeType)
			}
			return checkResult(r.Type)
		case *FnAddr:
			if _, ok := funcs[r.Target]; !ok {
				return fmt.Errorf("unknown function %s", r.Target)
			}
			if _, ok := r.Type.(*types.Ptr); !ok {
				return fmt.Errorf("function address has non-pointer type %s", r.Type)
			}
			return checkResult(r.Type)
		case *ClosureValue:
			target, ok := funcs[r.Target]
			if !ok {
				return fmt.Errorf("unknown closure function %s", r.Target)
			}
			ft := r.Type
			if ft == nil {
				return fmt.Errorf("closure value has nil function type")
			}
			if err := verifyFunctionTypeMatches(fn, target, ft); err != nil {
				return fmt.Errorf("closure function %s: %w", r.Target, err)
			}
			if err := checkOperand(r.Env); err != nil {
				return err
			}
			if _, ok := types.Underlying(r.Env.Type).(*types.Ptr); !ok {
				return fmt.Errorf("closure env has non-pointer type %s", r.Env.Type)
			}
			return checkResult(r.Type)
		case *HeapAlloc:
			if err := checkOperand(r.Value); err != nil {
				return err
			}
			if r.ElemType == nil {
				return fmt.Errorf("heap alloc has nil element type")
			}
			if err := verifyType(program.Types, r.ElemType); err != nil {
				return err
			}
			if !types.Equal(r.Value.Type, r.ElemType) {
				return fmt.Errorf("heap alloc value type %s does not match element type %s", r.Value.Type, r.ElemType)
			}
			ptr, ok := r.Type.(*types.Ptr)
			if !ok || ptr == nil {
				return fmt.Errorf("heap alloc has non-pointer type %s", r.Type)
			}
			if !types.Equal(ptr.Elem, r.ElemType) {
				return fmt.Errorf("heap alloc pointer element %s does not match %s", ptr.Elem, r.ElemType)
			}
			return checkResult(r.Type)
		case *StringEqual:
			if err := checkOperand(r.Left); err != nil {
				return err
			}
			if err := checkOperand(r.Right); err != nil {
				return err
			}
			if !isStrValueType(r.Left.Type) {
				return fmt.Errorf("string equality left operand type %s is not str", r.Left.Type)
			}
			if !isStrValueType(r.Right.Type) {
				return fmt.Errorf("string equality right operand type %s is not str", r.Right.Type)
			}
			if !types.Equal(destType, types.BoolType) {
				return fmt.Errorf("string equality result type %s is not bool", destType)
			}
			return nil
		case *StringLen:
			if err := checkOperand(r.Value); err != nil {
				return err
			}
			if !isStrRefType(r.Value.Type) {
				return fmt.Errorf("string length operand type %s is not &str", r.Value.Type)
			}
			if !types.Equal(destType, types.Usize) {
				return fmt.Errorf("string length result type %s is not usize", destType)
			}
			return nil
		case *StringClone:
			if err := checkOperand(r.Value); err != nil {
				return err
			}
			if !isStrRefType(r.Value.Type) {
				return fmt.Errorf("string clone operand type %s is not &str", r.Value.Type)
			}
			if _, ok := types.Underlying(destType).(types.Str); !ok {
				return fmt.Errorf("string clone result type %s is not str", destType)
			}
			return nil
		case *StringConcat:
			if err := checkOperand(r.Left); err != nil {
				return err
			}
			if err := checkOperand(r.Right); err != nil {
				return err
			}
			if !isStrRefType(r.Left.Type) {
				return fmt.Errorf("string concat left operand type %s is not &str", r.Left.Type)
			}
			if !isStrRefType(r.Right.Type) {
				return fmt.Errorf("string concat right operand type %s is not &str", r.Right.Type)
			}
			if _, ok := types.Underlying(destType).(types.Str); !ok {
				return fmt.Errorf("string concat result type %s is not str", destType)
			}
			return nil
		case *StringCompare:
			if err := checkOperand(r.Left); err != nil {
				return err
			}
			if err := checkOperand(r.Right); err != nil {
				return err
			}
			if !isStrRefType(r.Left.Type) {
				return fmt.Errorf("string compare left operand type %s is not &str", r.Left.Type)
			}
			if !isStrRefType(r.Right.Type) {
				return fmt.Errorf("string compare right operand type %s is not &str", r.Right.Type)
			}
			if !types.Equal(destType, types.I32) {
				return fmt.Errorf("string compare result type %s is not i32", destType)
			}
			return nil
		case *StringByte:
			if err := checkOperand(r.Value); err != nil {
				return err
			}
			if err := checkOperand(r.Index); err != nil {
				return err
			}
			if !isStrRefType(r.Value.Type) {
				return fmt.Errorf("string byte operand type %s is not &str", r.Value.Type)
			}
			if !types.Equal(r.Index.Type, types.Usize) {
				return fmt.Errorf("string byte index type %s is not usize", r.Index.Type)
			}
			if !types.Equal(destType, types.U8) {
				return fmt.Errorf("string byte result type %s is not u8", destType)
			}
			return nil
		case *StringFromByte:
			if err := checkOperand(r.Value); err != nil {
				return err
			}
			if !types.Equal(r.Value.Type, types.U8) {
				return fmt.Errorf("byte string operand type %s is not u8", r.Value.Type)
			}
			if _, ok := types.Underlying(destType).(types.Str); !ok {
				return fmt.Errorf("byte string result type %s is not str", destType)
			}
			return nil
		case *IntToStr:
			if err := checkOperand(r.Value); err != nil {
				return err
			}
			intType, ok := types.Underlying(r.Value.Type).(types.Int)
			if !ok || intType.Bits != 64 || intType.Signed != r.Signed {
				return fmt.Errorf("integer to string operand type %s does not match signed=%v i64", r.Value.Type, r.Signed)
			}
			if _, ok := types.Underlying(destType).(types.Str); !ok {
				return fmt.Errorf("integer to string result type %s is not str", destType)
			}
			return nil
		case *FloatToStr:
			if err := checkOperand(r.Value); err != nil {
				return err
			}
			floatType, ok := types.Underlying(r.Value.Type).(types.Float)
			if !ok || floatType.Bits != 64 {
				return fmt.Errorf("float to string operand type %s is not f64", r.Value.Type)
			}
			if _, ok := types.Underlying(destType).(types.Str); !ok {
				return fmt.Errorf("float to string result type %s is not str", destType)
			}
			return nil
		default:
			return fmt.Errorf("unsupported rvalue %T", rv)
		}
	}
	checkDestPlace := func(dest *Place) error {
		if dest == nil {
			return fmt.Errorf("missing call destination")
		}
		return checkPlace(*dest)
	}
	for _, block := range fn.Blocks {
		for _, inst := range block.Insts {
			if isNilInterface(inst) {
				return fmt.Errorf("block %s: nil instruction", block.Name)
			}
			switch i := inst.(type) {
			case *Assign:
				if err := checkPlace(i.Dest); err != nil {
					return fmt.Errorf("block %s: dest: %w", block.Name, err)
				}
				destType, err := program.PlaceType(fn, i.Dest)
				if err != nil {
					return fmt.Errorf("block %s: dest type: %w", block.Name, err)
				}
				if i.Value == nil {
					return fmt.Errorf("block %s: assignment without value", block.Name)
				}
				if err := checkRvalue(i.Value, destType); err != nil {
					return fmt.Errorf("block %s: %w", block.Name, err)
				}
			case *Call:
				target, ok := funcs[i.Callee]
				if !ok {
					return fmt.Errorf("block %s: unknown callee %s", block.Name, i.Callee)
				}
				if len(i.Args) != len(target.Params) {
					return fmt.Errorf("block %s: call to %s has %d arg(s), want %d", block.Name, i.Callee, len(i.Args), len(target.Params))
				}
				for idx, arg := range i.Args {
					if err := checkOperand(arg); err != nil {
						return fmt.Errorf("block %s: call arg %d: %w", block.Name, idx, err)
					}
					paramType := target.LocalType(target.Params[idx])
					if !sameLIRType(arg.Type, paramType) {
						return fmt.Errorf("block %s: call arg %d type %s does not match parameter type %s", block.Name, idx, arg.Type, paramType)
					}
				}
				if !types.Equal(i.Result, target.ResultType()) {
					return fmt.Errorf("block %s: call result %s does not match %s", block.Name, i.Result, target.ResultType())
				}
				if err := verifyCallDest(program, fn, i.Result, i.Dest, checkDestPlace); err != nil {
					return fmt.Errorf("block %s: %w", block.Name, err)
				}
			case *CallIndirect:
				if err := checkOperand(i.Callee); err != nil {
					return fmt.Errorf("block %s: %w", block.Name, err)
				}
				if i.CalleeType == nil {
					return fmt.Errorf("block %s: indirect call without signature", block.Name)
				}
				if err := verifyType(program.Types, i.CalleeType); err != nil {
					return fmt.Errorf("block %s: indirect call signature: %w", block.Name, err)
				}
				if !types.Equal(i.Callee.Type, i.CalleeType) {
					return fmt.Errorf("block %s: indirect callee type %s does not match signature %s", block.Name, i.Callee.Type, i.CalleeType)
				}
				if len(i.Args) != len(i.CalleeType.Params) {
					return fmt.Errorf("block %s: indirect call has %d arg(s), want %d", block.Name, len(i.Args), len(i.CalleeType.Params))
				}
				for idx, arg := range i.Args {
					if err := checkOperand(arg); err != nil {
						return fmt.Errorf("block %s: indirect call arg %d: %w", block.Name, idx, err)
					}
					if !types.Equal(arg.Type, i.CalleeType.Params[idx]) {
						return fmt.Errorf("block %s: indirect call arg %d type %s does not match %s", block.Name, idx, arg.Type, i.CalleeType.Params[idx])
					}
				}
				expectedResult := i.CalleeType.Result
				if expectedResult == nil {
					expectedResult = types.UnitType
				}
				if !types.Equal(i.Result, expectedResult) {
					return fmt.Errorf("block %s: indirect call result %s does not match %s", block.Name, i.Result, expectedResult)
				}
				if err := verifyCallDest(program, fn, i.Result, i.Dest, checkDestPlace); err != nil {
					return fmt.Errorf("block %s: %w", block.Name, err)
				}
			case *CallRaw:
				if err := checkOperand(i.Callee); err != nil {
					return fmt.Errorf("block %s: %w", block.Name, err)
				}
				if _, ok := types.Underlying(i.Callee.Type).(*types.Ptr); !ok {
					return fmt.Errorf("block %s: raw callee type %s is not a pointer", block.Name, i.Callee.Type)
				}
				for idx, arg := range i.Args {
					if err := checkOperand(arg); err != nil {
						return fmt.Errorf("block %s: raw call arg %d: %w", block.Name, idx, err)
					}
				}
				if i.Result == nil {
					return fmt.Errorf("block %s: raw call has nil result type", block.Name)
				}
				if err := verifyTypeAllowUnit(program.Types, i.Result); err != nil {
					return fmt.Errorf("block %s: raw call result: %w", block.Name, err)
				}
				if err := verifyCallDest(program, fn, i.Result, i.Dest, checkDestPlace); err != nil {
					return fmt.Errorf("block %s: %w", block.Name, err)
				}
			case *HeapFree:
				if err := checkOperand(i.Pointer); err != nil {
					return fmt.Errorf("block %s: %w", block.Name, err)
				}
				if _, ok := types.Underlying(i.Pointer.Type).(*types.Ptr); !ok {
					return fmt.Errorf("block %s: heap free operand type %s is not a pointer", block.Name, i.Pointer.Type)
				}
			case *StringDrop:
				if err := checkPlace(i.Place); err != nil {
					return fmt.Errorf("block %s: %w", block.Name, err)
				}
				placeType, err := program.PlaceType(fn, i.Place)
				if err != nil {
					return fmt.Errorf("block %s: %w", block.Name, err)
				}
				if _, ok := types.Underlying(placeType).(types.Str); !ok {
					return fmt.Errorf("block %s: string drop place type %s is not str", block.Name, placeType)
				}
			default:
				return fmt.Errorf("block %s: unsupported instruction %T", block.Name, inst)
			}
		}
		if isNilInterface(block.Term) {
			return fmt.Errorf("block %s: nil terminator", block.Name)
		}
		switch t := block.Term.(type) {
		case *Goto:
			if _, ok := blocks[t.Target]; !ok {
				return fmt.Errorf("block %s: unknown target %d", block.Name, t.Target)
			}
		case *Branch:
			if err := checkOperand(t.Cond); err != nil {
				return fmt.Errorf("block %s: branch cond: %w", block.Name, err)
			}
			if !types.Equal(t.Cond.Type, types.BoolType) {
				return fmt.Errorf("block %s: branch condition type %s is not bool", block.Name, t.Cond.Type)
			}
			if _, ok := blocks[t.Then]; !ok {
				return fmt.Errorf("block %s: unknown then target %d", block.Name, t.Then)
			}
			if _, ok := blocks[t.Else]; !ok {
				return fmt.Errorf("block %s: unknown else target %d", block.Name, t.Else)
			}
		case *Return:
			resultType := fn.ResultType()
			unitResult := types.Equal(resultType, types.UnitType) || types.IsNever(resultType)
			if unitResult {
				if t.Value != nil {
					return fmt.Errorf("block %s: unit-returning function returns a value", block.Name)
				}
				continue
			}
			if t.Value == nil {
				return fmt.Errorf("block %s: missing return value for %s", block.Name, resultType)
			}
			if err := checkOperand(*t.Value); err != nil {
				return fmt.Errorf("block %s: return: %w", block.Name, err)
			}
			if !sameLIRType(t.Value.Type, resultType) {
				return fmt.Errorf("block %s: return type %s does not match function result %s", block.Name, t.Value.Type, resultType)
			}
		case *Trap, *Unreachable:
		default:
			return fmt.Errorf("block %s: unsupported terminator %T", block.Name, block.Term)
		}
	}
	return nil
}

// sameLIRType 比较类型时忽略最外层名义包装：零值常量按底层类型构造，
// 写入名义类型位置时二者的 LLVM 表示相同。
func sameLIRType(a, b types.Type) bool {
	if types.Equal(a, b) {
		return true
	}
	return types.Equal(types.Underlying(a), types.Underlying(b))
}

func isStrValueType(t types.Type) bool {
	_, ok := types.Underlying(t).(types.Str)
	return ok
}

func isStrRefType(t types.Type) bool {
	ref, ok := t.(*types.Ref)
	return ok && ref != nil && isStrValueType(ref.Elem)
}

func validCastDomain(from, to types.Type) bool {
	src := types.Underlying(from)
	dst := types.Underlying(to)
	if types.Equal(src, dst) {
		return true
	}
	if isNumericLIRType(src) && isNumericLIRType(dst) {
		return true
	}
	srcPtr, srcIsPtr := src.(*types.Ptr)
	dstPtr, dstIsPtr := dst.(*types.Ptr)
	if !srcIsPtr || !dstIsPtr {
		return false
	}
	// 仅允许无类型原始指针与带类型指针互转，或指向同一底层表示的指针转换
	// （例如 drop glue 将 *Nominal 转为 *Underlying）；禁止任意指针/引用互转。
	if srcPtr.Elem == nil || dstPtr.Elem == nil {
		return true
	}
	return types.Equal(types.Underlying(srcPtr.Elem), types.Underlying(dstPtr.Elem))
}

func isNumericLIRType(t types.Type) bool {
	switch t.(type) {
	case types.Int, types.Float:
		return true
	default:
		return false
	}
}

func unaryOpName(op UnaryOp) string {
	switch op {
	case Neg:
		return "neg"
	case Pos:
		return "pos"
	case Not:
		return "not"
	default:
		return "unary"
	}
}

func verifyFunctionTypeMatches(caller *Function, target *Function, ft *types.Function) error {
	if ft == nil {
		return fmt.Errorf("nil function type")
	}
	params := target.Params
	if target.HasEnv && len(params) > 0 {
		params = params[1:]
	}
	if len(params) != len(ft.Params) {
		return fmt.Errorf("function has %d parameter(s), function type has %d", len(params), len(ft.Params))
	}
	for i, id := range params {
		pt := target.LocalType(id)
		if !types.Equal(pt, ft.Params[i]) {
			return fmt.Errorf("parameter %d type %s does not match function type %s", i, pt, ft.Params[i])
		}
	}
	if target.ResultType() != nil && ft.Result != nil && !types.Equal(target.ResultType(), ft.Result) {
		return fmt.Errorf("result type %s does not match function type %s", target.ResultType(), ft.Result)
	}
	_ = caller
	return nil
}

func verifyCallDest(program *Program, fn *Function, result types.Type, dest *Place, checkDest func(*Place) error) error {
	unitResult := types.Equal(result, types.UnitType) || types.IsNever(result)
	if unitResult {
		if dest != nil {
			return fmt.Errorf("unit call has a destination")
		}
		return nil
	}
	if dest == nil {
		return fmt.Errorf("non-unit call to %s has no destination", result)
	}
	if err := checkDest(dest); err != nil {
		return fmt.Errorf("call dest: %w", err)
	}
	destType, err := program.PlaceType(fn, *dest)
	if err != nil {
		return fmt.Errorf("call dest: %w", err)
	}
	if !types.Equal(destType, result) {
		return fmt.Errorf("call dest type %s does not match result type %s", destType, result)
	}
	return nil
}
