package lir

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/symbol"
	"github.com/kkkunny/Sim/compiler/types"
)

// Verify 检查 LIR 的结构不变量：具体类型、局部量/块引用、终结指令与直接调用目标。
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
	for _, pkg := range program.Packages {
		if pkg == nil {
			continue
		}
		for _, fn := range pkg.Functions {
			if fn == nil {
				continue
			}
			if _, exists := funcs[fn.Symbol]; exists {
				return fmt.Errorf("duplicate function symbol %s", fn.Symbol)
			}
			funcs[fn.Symbol] = fn
		}
		for _, g := range pkg.Globals {
			if g == nil {
				continue
			}
			globals[g.Symbol] = g
			if err := verifyType(program.Types, g.Type); err != nil {
				return fmt.Errorf("global %s type: %w", g.Symbol, err)
			}
		}
	}
	for _, fn := range funcs {
		if err := verifyFunction(program, fn, funcs, globals); err != nil {
			return fmt.Errorf("function %s: %w", fn.Symbol, err)
		}
	}
	return nil
}

func verifyType(tctx *types.Context, t types.Type) error {
	return verifyTypeVisiting(tctx, t, make(map[types.Type]bool))
}

func verifyTypeVisiting(tctx *types.Context, t types.Type, visiting map[types.Type]bool) error {
	if t == nil {
		return fmt.Errorf("nil type")
	}
	if visiting[t] {
		return nil
	}
	visiting[t] = true
	defer delete(visiting, t)
	switch t := t.(type) {
	case types.Self, *types.Projection:
		return fmt.Errorf("abstract type %s in LIR", t)
	case *types.Nominal:
		if t.PackagePath == "" && t.Name == "" {
			return fmt.Errorf("nominal type without identity")
		}
		for _, arg := range t.TypeArgs {
			if err := verifyTypeVisiting(tctx, arg, visiting); err != nil {
				return err
			}
		}
		if t.Underlying != nil && !tctx.IsOpaque(t) {
			if err := verifyTypeVisiting(tctx, t.Underlying, visiting); err != nil {
				return err
			}
		}
	case *types.Tuple:
		for _, elem := range t.Elems {
			if err := verifyTypeVisiting(tctx, elem, visiting); err != nil {
				return err
			}
		}
	case *types.Array:
		return verifyTypeVisiting(tctx, t.Elem, visiting)
	case *types.Ref:
		return verifyTypeVisiting(tctx, t.Elem, visiting)
	case *types.Ptr:
		if t.Elem != nil {
			return verifyTypeVisiting(tctx, t.Elem, visiting)
		}
	case *types.Function:
		for _, param := range t.Params {
			if err := verifyTypeVisiting(tctx, param, visiting); err != nil {
				return err
			}
		}
		return verifyTypeVisiting(tctx, t.Result, visiting)
	case *types.Struct:
		for _, field := range t.Fields {
			if err := verifyTypeVisiting(tctx, field.Type, visiting); err != nil {
				return err
			}
		}
	case *types.Enum:
		for _, variant := range t.Variants {
			if variant.Type != nil {
				if err := verifyTypeVisiting(tctx, variant.Type, visiting); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func verifyFunction(program *Program, fn *Function, funcs map[symbol.Key]*Function, globals map[symbol.Key]*Global) error {
	if err := verifyType(program.Types, fn.ResultType()); err != nil {
		return fmt.Errorf("result: %w", err)
	}
	for i, local := range fn.Locals {
		if local.ID != LocalID(i) {
			return fmt.Errorf("local id %d out of order (index %d)", local.ID, i)
		}
		if err := verifyType(program.Types, local.Type); err != nil {
			return fmt.Errorf("local %s: %w", local.Name, err)
		}
	}
	for _, id := range fn.Params {
		if int(id) >= len(fn.Locals) {
			return fmt.Errorf("parameter local %d out of range", id)
		}
	}
	if fn.External {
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
		if block.Term == nil {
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
		_, err := program.PlaceType(fn, place)
		return err
	}
	checkOperand := func(op Operand) error {
		if op.Type == nil {
			return fmt.Errorf("operand has nil type")
		}
		if err := verifyType(program.Types, op.Type); err != nil {
			return err
		}
		switch op.Kind {
		case OperandConst:
			if op.Const.Kind == 0 {
				return fmt.Errorf("constant operand has no kind")
			}
		case OperandPlace:
			return checkPlace(op.Place)
		case OperandFunction:
			if _, ok := funcs[op.Function]; !ok {
				return fmt.Errorf("unknown function operand %s", op.Function)
			}
		default:
			return fmt.Errorf("invalid operand kind %d", op.Kind)
		}
		return nil
	}
	checkRvalue := func(rv Rvalue) error {
		switch r := rv.(type) {
		case *Use:
			return checkOperand(r.Value)
		case *Binary:
			if err := checkOperand(r.Left); err != nil {
				return err
			}
			return checkOperand(r.Right)
		case *Unary:
			return checkOperand(r.Operand)
		case *Cast:
			return checkOperand(r.Value)
		case *Aggregate:
			for _, elem := range r.Elems {
				if err := checkOperand(elem); err != nil {
					return err
				}
			}
		case *EnumConstruct:
			if r.Payload != nil {
				return checkOperand(*r.Payload)
			}
		case *Borrow:
			return checkPlace(r.Place)
		case *AddrOf:
			return checkPlace(r.Place)
		case *FnAddr:
			if _, ok := funcs[r.Target]; !ok {
				return fmt.Errorf("unknown function %s", r.Target)
			}
		case *ClosureValue:
			if _, ok := funcs[r.Target]; !ok {
				return fmt.Errorf("unknown closure function %s", r.Target)
			}
			return checkOperand(r.Env)
		case *HeapAlloc:
			return checkOperand(r.Value)
		case *StringEqual:
			if err := checkOperand(r.Left); err != nil {
				return err
			}
			return checkOperand(r.Right)
		case *StringLen:
			return checkOperand(r.Value)
		case *StringClone:
			return checkOperand(r.Value)
		case *StringConcat:
			if err := checkOperand(r.Left); err != nil {
				return err
			}
			return checkOperand(r.Right)
		case *StringCompare:
			if err := checkOperand(r.Left); err != nil {
				return err
			}
			return checkOperand(r.Right)
		case *StringByte:
			if err := checkOperand(r.Value); err != nil {
				return err
			}
			return checkOperand(r.Index)
		case *StringFromByte:
			return checkOperand(r.Value)
		case *IntToStr:
			return checkOperand(r.Value)
		case *FloatToStr:
			return checkOperand(r.Value)
		case *OptionTake:
			return checkPlace(r.Place)
		case *ArrayWrapOptions:
			return checkOperand(r.Value)
		default:
			return fmt.Errorf("unsupported rvalue %T", rv)
		}
		return nil
	}
	for _, block := range fn.Blocks {
		for _, inst := range block.Insts {
			switch i := inst.(type) {
			case *Assign:
				if err := checkPlace(i.Dest); err != nil {
					return fmt.Errorf("block %s: dest: %w", block.Name, err)
				}
				if i.Value == nil {
					return fmt.Errorf("block %s: assignment without value", block.Name)
				}
				if err := checkRvalue(i.Value); err != nil {
					return fmt.Errorf("block %s: %w", block.Name, err)
				}
			case *Call:
				target, ok := funcs[i.Callee]
				if !ok {
					return fmt.Errorf("block %s: unknown callee %s", block.Name, i.Callee)
				}
				if i.Dest != nil {
					if err := checkPlace(*i.Dest); err != nil {
						return fmt.Errorf("block %s: call dest: %w", block.Name, err)
					}
				}
				if !types.Equal(i.Result, target.ResultType()) {
					return fmt.Errorf("block %s: call result %s does not match %s", block.Name, i.Result, target.ResultType())
				}
				for _, arg := range i.Args {
					if err := checkOperand(arg); err != nil {
						return fmt.Errorf("block %s: %w", block.Name, err)
					}
				}
			case *CallIndirect:
				if err := checkOperand(i.Callee); err != nil {
					return fmt.Errorf("block %s: %w", block.Name, err)
				}
				if i.CalleeType == nil {
					return fmt.Errorf("block %s: indirect call without signature", block.Name)
				}
				if i.Dest != nil {
					if err := checkPlace(*i.Dest); err != nil {
						return fmt.Errorf("block %s: call dest: %w", block.Name, err)
					}
				}
				for _, arg := range i.Args {
					if err := checkOperand(arg); err != nil {
						return fmt.Errorf("block %s: %w", block.Name, err)
					}
				}
			case *CallRaw:
				if err := checkOperand(i.Callee); err != nil {
					return fmt.Errorf("block %s: %w", block.Name, err)
				}
				if i.Dest != nil {
					if err := checkPlace(*i.Dest); err != nil {
						return fmt.Errorf("block %s: call dest: %w", block.Name, err)
					}
				}
				for _, arg := range i.Args {
					if err := checkOperand(arg); err != nil {
						return fmt.Errorf("block %s: %w", block.Name, err)
					}
				}
			case *HeapFree:
				if err := checkOperand(i.Pointer); err != nil {
					return fmt.Errorf("block %s: %w", block.Name, err)
				}
			default:
				return fmt.Errorf("block %s: unsupported instruction %T", block.Name, inst)
			}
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
			if _, ok := blocks[t.Then]; !ok {
				return fmt.Errorf("block %s: unknown then target %d", block.Name, t.Then)
			}
			if _, ok := blocks[t.Else]; !ok {
				return fmt.Errorf("block %s: unknown else target %d", block.Name, t.Else)
			}
		case *Return:
			if t.Value != nil {
				if err := checkOperand(*t.Value); err != nil {
					return fmt.Errorf("block %s: return: %w", block.Name, err)
				}
			}
		case *Trap, *Unreachable:
		default:
			return fmt.Errorf("block %s: unsupported terminator %T", block.Name, block.Term)
		}
	}
	return nil
}
