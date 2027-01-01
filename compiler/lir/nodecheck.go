package lir

import (
	"fmt"
	"reflect"

	"github.com/kkkunny/Sim/compiler/types"
)

func isTypedNilInterface(v any) bool {
	if v == nil {
		return false
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return rv.IsNil()
	default:
		return false
	}
}

func isNilInterface(v any) bool {
	return v == nil || isTypedNilInterface(v)
}

func validateOperandInterfaces(op Operand) error {
	if isNilLIRType(op.Type) {
		return fmt.Errorf("operand has nil type")
	}
	return nil
}

func validateRvalueInterfaces(rv Rvalue) error {
	if isNilInterface(rv) {
		return fmt.Errorf("nil rvalue")
	}
	checkType := func(what string, typ types.Type) error {
		if isNilLIRType(typ) {
			return fmt.Errorf("%s has nil type", what)
		}
		return nil
	}
	switch r := rv.(type) {
	case *Use:
		return validateOperandInterfaces(r.Value)
	case *Binary:
		if err := validateOperandInterfaces(r.Left); err != nil {
			return err
		}
		if err := validateOperandInterfaces(r.Right); err != nil {
			return err
		}
		if err := checkType("binary result type", r.Type); err != nil {
			return err
		}
		return checkType("binary operand type", r.OperandType)
	case *Unary:
		if err := validateOperandInterfaces(r.Operand); err != nil {
			return err
		}
		return checkType("unary result type", r.Type)
	case *Cast:
		if err := validateOperandInterfaces(r.Value); err != nil {
			return err
		}
		if err := checkType("cast source type", r.SourceType); err != nil {
			return err
		}
		return checkType("cast result type", r.Type)
	case *Aggregate:
		if err := checkType("aggregate type", r.Type); err != nil {
			return err
		}
		for _, elem := range r.Elems {
			if err := validateOperandInterfaces(elem); err != nil {
				return err
			}
		}
	case *EnumConstruct:
		if err := checkType("enum construct type", r.Type); err != nil {
			return err
		}
		if r.Payload != nil {
			return validateOperandInterfaces(*r.Payload)
		}
	case *Borrow:
		return checkType("borrow reference type", r.Type)
	case *AddrOf:
		return checkType("addr-of pointer type", r.Type)
	case *FnAddr:
		return checkType("function address type", r.Type)
	case *ClosureValue:
		if r.Type == nil {
			return fmt.Errorf("closure value has nil function type")
		}
		return validateOperandInterfaces(r.Env)
	case *HeapAlloc:
		if err := validateOperandInterfaces(r.Value); err != nil {
			return err
		}
		if err := checkType("heap alloc element type", r.ElemType); err != nil {
			return err
		}
		return checkType("heap alloc pointer type", r.Type)
	case *StringEqual:
		if err := validateOperandInterfaces(r.Left); err != nil {
			return err
		}
		return validateOperandInterfaces(r.Right)
	case *StringLen:
		return validateOperandInterfaces(r.Value)
	case *StringClone:
		return validateOperandInterfaces(r.Value)
	case *StringConcat:
		if err := validateOperandInterfaces(r.Left); err != nil {
			return err
		}
		return validateOperandInterfaces(r.Right)
	case *StringCompare:
		if err := validateOperandInterfaces(r.Left); err != nil {
			return err
		}
		return validateOperandInterfaces(r.Right)
	case *StringByte:
		if err := validateOperandInterfaces(r.Value); err != nil {
			return err
		}
		return validateOperandInterfaces(r.Index)
	case *StringFromByte:
		return validateOperandInterfaces(r.Value)
	case *IntToStr:
		return validateOperandInterfaces(r.Value)
	case *FloatToStr:
		return validateOperandInterfaces(r.Value)
	}
	return nil
}

func validateInstInterfaces(inst Inst) error {
	if isNilInterface(inst) {
		return fmt.Errorf("nil instruction")
	}
	checkType := func(what string, typ types.Type) error {
		if isNilLIRType(typ) {
			return fmt.Errorf("%s has nil type", what)
		}
		return nil
	}
	switch i := inst.(type) {
	case *Assign:
		return validateRvalueInterfaces(i.Value)
	case *Call:
		for _, arg := range i.Args {
			if err := validateOperandInterfaces(arg); err != nil {
				return err
			}
		}
		return checkType("call result type", i.Result)
	case *CallIndirect:
		if err := validateOperandInterfaces(i.Callee); err != nil {
			return err
		}
		if i.CalleeType == nil {
			return fmt.Errorf("indirect call has nil signature")
		}
		for _, arg := range i.Args {
			if err := validateOperandInterfaces(arg); err != nil {
				return err
			}
		}
		return checkType("indirect call result type", i.Result)
	case *CallRaw:
		if err := validateOperandInterfaces(i.Callee); err != nil {
			return err
		}
		for _, arg := range i.Args {
			if err := validateOperandInterfaces(arg); err != nil {
				return err
			}
		}
		return checkType("raw call result type", i.Result)
	case *HeapFree:
		return validateOperandInterfaces(i.Pointer)
	case *StringDrop:
		return nil
	}
	return nil
}

func validateTermInterfaces(term Terminator) error {
	if isNilInterface(term) {
		return fmt.Errorf("nil terminator")
	}
	switch t := term.(type) {
	case *Goto:
		return nil
	case *Branch:
		return validateOperandInterfaces(t.Cond)
	case *Return:
		if t.Value != nil {
			return validateOperandInterfaces(*t.Value)
		}
		return nil
	case *Trap, *Unreachable:
		return nil
	}
	return nil
}

// ValidateNodeInterfaces 检查 LIR 函数体中的接口值（指令、rvalue、终结子、
// 操作数及其类型）是否为空或 typed-nil，避免后续代码生成扫描解引用 panic。
func ValidateNodeInterfaces(program *Program) error {
	if program == nil {
		return fmt.Errorf("missing LIR program")
	}
	for _, pkg := range program.Packages {
		if pkg == nil {
			continue
		}
		for i, g := range pkg.Globals {
			if g == nil {
				continue
			}
			if isNilLIRType(g.Type) {
				return fmt.Errorf("LIR package %q global %d has nil type", pkg.Path, i)
			}
		}
		for _, fn := range pkg.Functions {
			if fn == nil {
				continue
			}
			if fn.Result != nil && isNilLIRType(fn.Result) {
				return fmt.Errorf("function %s result has typed-nil type", fn.Symbol)
			}
			for i, local := range fn.Locals {
				if isNilLIRType(local.Type) {
					return fmt.Errorf("function %s local %d has nil type", fn.Symbol, i)
				}
			}
			for blockIdx, block := range fn.Blocks {
				if block == nil {
					return fmt.Errorf("function %s block %d is nil", fn.Symbol, blockIdx)
				}
				for j, inst := range block.Insts {
					if err := validateInstInterfaces(inst); err != nil {
						return fmt.Errorf("function %s block %s instruction %d: %w", fn.Symbol, block.Name, j, err)
					}
				}
				if err := validateTermInterfaces(block.Term); err != nil {
					return fmt.Errorf("function %s block %s terminator: %w", fn.Symbol, block.Name, err)
				}
			}
		}
	}
	return nil
}
