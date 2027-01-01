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

func validateOperandInterfaces(tc *typeChecker, op Operand) error {
	return tc.slot("operand", op.Type, false)
}

func validateRvalueInterfaces(tc *typeChecker, rv Rvalue) error {
	if isNilInterface(rv) {
		return fmt.Errorf("nil rvalue")
	}
	checkType := func(what string, typ types.Type) error {
		return tc.slot(what, typ, false)
	}
	switch r := rv.(type) {
	case *Use:
		return validateOperandInterfaces(tc, r.Value)
	case *Binary:
		if err := validateOperandInterfaces(tc, r.Left); err != nil {
			return err
		}
		if err := validateOperandInterfaces(tc, r.Right); err != nil {
			return err
		}
		if err := checkType("binary result type", r.Type); err != nil {
			return err
		}
		return checkType("binary operand type", r.OperandType)
	case *Unary:
		if err := validateOperandInterfaces(tc, r.Operand); err != nil {
			return err
		}
		return checkType("unary result type", r.Type)
	case *Cast:
		if err := validateOperandInterfaces(tc, r.Value); err != nil {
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
			if err := validateOperandInterfaces(tc, elem); err != nil {
				return err
			}
		}
	case *EnumConstruct:
		if err := checkType("enum construct type", r.Type); err != nil {
			return err
		}
		if r.Payload != nil {
			return validateOperandInterfaces(tc, *r.Payload)
		}
	case *Borrow:
		return checkType("borrow reference type", r.Type)
	case *AddrOf:
		return checkType("addr-of pointer type", r.Type)
	case *FnAddr:
		return checkType("function address type", r.Type)
	case *ClosureValue:
		if isNilLIRType(r.Type) {
			return fmt.Errorf("closure value has nil function type")
		}
		if err := tc.validate(r.Type, false); err != nil {
			return fmt.Errorf("closure value function type: %w", err)
		}
		return validateOperandInterfaces(tc, r.Env)
	case *HeapAlloc:
		if err := validateOperandInterfaces(tc, r.Value); err != nil {
			return err
		}
		if err := checkType("heap alloc element type", r.ElemType); err != nil {
			return err
		}
		return checkType("heap alloc pointer type", r.Type)
	case *StringEqual:
		if err := validateOperandInterfaces(tc, r.Left); err != nil {
			return err
		}
		return validateOperandInterfaces(tc, r.Right)
	case *StringLen:
		return validateOperandInterfaces(tc, r.Value)
	case *StringClone:
		return validateOperandInterfaces(tc, r.Value)
	case *StringConcat:
		if err := validateOperandInterfaces(tc, r.Left); err != nil {
			return err
		}
		return validateOperandInterfaces(tc, r.Right)
	case *StringCompare:
		if err := validateOperandInterfaces(tc, r.Left); err != nil {
			return err
		}
		return validateOperandInterfaces(tc, r.Right)
	case *StringByte:
		if err := validateOperandInterfaces(tc, r.Value); err != nil {
			return err
		}
		return validateOperandInterfaces(tc, r.Index)
	case *StringFromByte:
		return validateOperandInterfaces(tc, r.Value)
	case *IntToStr:
		return validateOperandInterfaces(tc, r.Value)
	case *FloatToStr:
		return validateOperandInterfaces(tc, r.Value)
	}
	return nil
}

func validateInstInterfaces(tc *typeChecker, inst Inst) error {
	if isNilInterface(inst) {
		return fmt.Errorf("nil instruction")
	}
	switch i := inst.(type) {
	case *Assign:
		return validateRvalueInterfaces(tc, i.Value)
	case *Call:
		for _, arg := range i.Args {
			if err := validateOperandInterfaces(tc, arg); err != nil {
				return err
			}
		}
		return tc.slot("call result type", i.Result, true)
	case *CallIndirect:
		if err := validateOperandInterfaces(tc, i.Callee); err != nil {
			return err
		}
		if isNilLIRType(i.CalleeType) {
			return fmt.Errorf("indirect call has nil signature")
		}
		if err := tc.validate(i.CalleeType, false); err != nil {
			return fmt.Errorf("indirect call signature: %w", err)
		}
		for _, arg := range i.Args {
			if err := validateOperandInterfaces(tc, arg); err != nil {
				return err
			}
		}
		return tc.slot("indirect call result type", i.Result, true)
	case *CallRaw:
		if err := validateOperandInterfaces(tc, i.Callee); err != nil {
			return err
		}
		for _, arg := range i.Args {
			if err := validateOperandInterfaces(tc, arg); err != nil {
				return err
			}
		}
		return tc.slot("raw call result type", i.Result, true)
	case *HeapFree:
		return validateOperandInterfaces(tc, i.Pointer)
	case *StringDrop:
		return nil
	}
	return nil
}

func validateTermInterfaces(tc *typeChecker, term Terminator) error {
	if isNilInterface(term) {
		return fmt.Errorf("nil terminator")
	}
	switch t := term.(type) {
	case *Goto:
		return nil
	case *Branch:
		return validateOperandInterfaces(tc, t.Cond)
	case *Return:
		if t.Value != nil {
			return validateOperandInterfaces(tc, *t.Value)
		}
		return nil
	case *Trap, *Unreachable:
		return nil
	}
	return nil
}

// ValidateNodeInterfaces 检查 LIR 函数体中的接口值（指令、rvalue、终结子、
// 操作数及其类型）是否为空或 typed-nil，并验证所有类型槽均具象可存储。
// 类型验证在一次调用内使用独立 checker 并按节点记忆化，避免共享 DAG 重复
// 遍历；该函数不写入 program 或类型上下文，因此可对只读程序并发调用。
func ValidateNodeInterfaces(program *Program) error {
	if program == nil {
		return fmt.Errorf("missing LIR program")
	}
	return validateNodeInterfaces(program, newTypeChecker(program.Types))
}

// ValidateNodeInterfacesWithFingerprint 返回程序当前的语义指纹，并在需要时
// 完成接口/类型槽验证。若 program 最近一次完整 Verify 成功时记录的指纹与
// 当前指纹一致，则直接复用该验证结果，避免对未变化的 LIR 节点/类型表面
// 重复验证；否则重新验证并记录当前指纹。
func ValidateNodeInterfacesWithFingerprint(program *Program) (uint64, error) {
	if program == nil {
		return 0, fmt.Errorf("missing LIR program")
	}
	fingerprint := Fingerprint(program)
	if program.hasVerifiedFingerprint(fingerprint) {
		return fingerprint, nil
	}
	if err := validateNodeInterfaces(program, newTypeChecker(program.Types)); err != nil {
		return 0, err
	}
	program.rememberVerifiedFingerprint(fingerprint)
	return fingerprint, nil
}

func (p *Program) rememberVerifiedFingerprint(fingerprint uint64) {
	if p == nil {
		return
	}
	p.verifiedMu.Lock()
	p.verifiedFingerprint = fingerprint
	p.verifiedFunctionFingerprints = nil
	p.verifiedGlobalTypeFingerprints = nil
	p.verified = true
	p.verifiedMu.Unlock()
}

func (p *Program) rememberVerifiedSnapshot(fingerprint uint64, functionFingerprints map[*Function]uint64, globalFingerprints map[*Global]uint64) {
	if p == nil {
		return
	}
	p.verifiedMu.Lock()
	p.verifiedFingerprint = fingerprint
	p.verifiedFunctionFingerprints = functionFingerprints
	p.verifiedGlobalTypeFingerprints = globalFingerprints
	p.verified = true
	p.verifiedMu.Unlock()
}

func (p *Program) hasVerifiedFingerprint(fingerprint uint64) bool {
	if p == nil {
		return false
	}
	p.verifiedMu.RLock()
	ok := p.verified && p.verifiedFingerprint == fingerprint
	p.verifiedMu.RUnlock()
	return ok
}

// VerifiedSnapshot 返回最近一次完整 Verify 成功时记录的指纹与逐函数/全局类型摘要。
// 返回值是防御性浅拷贝；若没有完整快照则 ok=false。
func VerifiedSnapshot(program *Program) (fingerprint uint64, functionFingerprints map[*Function]uint64, globalFingerprints map[*Global]uint64, ok bool) {
	if program == nil {
		return 0, nil, nil, false
	}
	program.verifiedMu.RLock()
	if !program.verified || program.verifiedFunctionFingerprints == nil || program.verifiedGlobalTypeFingerprints == nil {
		program.verifiedMu.RUnlock()
		return 0, nil, nil, false
	}
	fingerprint = program.verifiedFingerprint
	functionFingerprints = make(map[*Function]uint64, len(program.verifiedFunctionFingerprints))
	for fn, fp := range program.verifiedFunctionFingerprints {
		functionFingerprints[fn] = fp
	}
	globalFingerprints = make(map[*Global]uint64, len(program.verifiedGlobalTypeFingerprints))
	for g, fp := range program.verifiedGlobalTypeFingerprints {
		globalFingerprints[g] = fp
	}
	program.verifiedMu.RUnlock()
	return fingerprint, functionFingerprints, globalFingerprints, true
}

// VerifiedFingerprint 返回最近一次完整 Verify 成功时记录的语义指纹。它不重新
// 计算当前程序指纹，调用方只能把结果当作验证凭证；程序在此之后被原地修改时，
// 后续 Validate/Generate 的全指纹比对仍会检测到漂移。
func VerifiedFingerprint(program *Program) (uint64, bool) {
	if program == nil {
		return 0, false
	}
	program.verifiedMu.RLock()
	fingerprint, ok := program.verifiedFingerprint, program.verified
	program.verifiedMu.RUnlock()
	if !ok {
		return 0, false
	}
	return fingerprint, true
}

func validateNodeInterfaces(program *Program, tc *typeChecker) error {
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
			if err := tc.validate(g.Type, false); err != nil {
				return fmt.Errorf("LIR package %q global %d type: %w", pkg.Path, i, err)
			}
		}
		for _, fn := range pkg.Functions {
			if fn == nil {
				continue
			}
			if fn.Result != nil {
				if isNilLIRType(fn.Result) {
					return fmt.Errorf("function %s result has typed-nil type", fn.Symbol)
				}
				if err := tc.validate(fn.Result, true); err != nil {
					return fmt.Errorf("function %s result type: %w", fn.Symbol, err)
				}
			}
			for i, local := range fn.Locals {
				if isNilLIRType(local.Type) {
					return fmt.Errorf("function %s local %d has nil type", fn.Symbol, i)
				}
				if err := tc.validate(local.Type, false); err != nil {
					return fmt.Errorf("function %s local %d type: %w", fn.Symbol, i, err)
				}
			}
			for blockIdx, block := range fn.Blocks {
				if block == nil {
					return fmt.Errorf("function %s block %d is nil", fn.Symbol, blockIdx)
				}
				for j, inst := range block.Insts {
					if err := validateInstInterfaces(tc, inst); err != nil {
						return fmt.Errorf("function %s block %s instruction %d: %w", fn.Symbol, block.Name, j, err)
					}
				}
				if err := validateTermInterfaces(tc, block.Term); err != nil {
					return fmt.Errorf("function %s block %s terminator: %w", fn.Symbol, block.Name, err)
				}
			}
		}
	}
	return nil
}
