package analyze

import (
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

func (a *Analyzer) checkCopyImpls() {
	for _, impl := range a.pendingCopyChecks {
		if impl == nil {
			continue
		}
		switch u := types.Underlying(impl.SelfType).(type) {
		case *types.Struct:
			for _, field := range u.Fields {
				if !a.isCopyType(field.Type, impl.SelfType, make(map[types.Type]bool)) {
					a.reporter.Report(report.NewError(
						impl.TargetPos, report.NotCopy,
						"type `%s` cannot implement Copy: field `%s` has non-Copy type `%s`",
						impl.SelfType, field.Name, field.Type,
					).WithHelp("make every field Copy, or do not implement Copy"))
				}
			}
		case *types.Enum:
			for _, variant := range u.Variants {
				if variant.Type == nil {
					continue
				}
				if !a.isCopyType(variant.Type, impl.SelfType, make(map[types.Type]bool)) {
					a.reporter.Report(report.NewError(
						impl.TargetPos, report.NotCopy,
						"type `%s` cannot implement Copy: variant `%s` has non-Copy payload type `%s`",
						impl.SelfType, variant.Name, variant.Type,
					).WithHelp("make every variant payload Copy, or do not implement Copy"))
				}
			}
		default:
			if !a.isCopyType(u, impl.SelfType, make(map[types.Type]bool)) {
				a.reporter.Report(report.NewError(
					impl.TargetPos, report.NotCopy,
					"type `%s` cannot implement Copy: underlying type `%s` is not Copy",
					impl.SelfType, u,
				).WithHelp("implement Copy only for types whose fields, payloads, and elements are Copy"))
			}
		}
	}
}

func (a *Analyzer) isCopyType(t types.Type, target types.Type, visiting map[types.Type]bool) bool {
	if t == nil {
		return false
	}
	if target != nil && types.Equal(t, target) {
		return true
	}
	if visiting[t] {
		return true
	}
	visiting[t] = true
	defer delete(visiting, t)
	switch t := t.(type) {
	case types.Bool, types.Int, types.Float, types.Unit:
		return true
	case types.Str:
		return false
	case *types.Ref:
		return !t.Mutable
	case *types.Tuple:
		for _, elem := range t.Elems {
			if !a.isCopyType(elem, target, visiting) {
				return false
			}
		}
		return true
	case *types.Array:
		return a.isCopyType(t.Elem, target, visiting)
	case *types.Function:
		return false
	case *types.Nominal:
		return a.hasCopyImpl(t)
	default:
		return false
	}
}

func (a *Analyzer) hasCopyImpl(t types.Type) bool {
	for _, impl := range a.globalImpls {
		if impl != nil && isCopyTrait(impl.Trait) && types.Equal(impl.SelfType, t) {
			return true
		}
	}
	return false
}

func (a *Analyzer) typeIsCopy(t types.Type) bool {
	return a.isCopyType(t, nil, make(map[types.Type]bool))
}
