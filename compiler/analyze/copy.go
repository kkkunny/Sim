package analyze

import (
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

// checkCopyImpls 验证 `impl Copy for T {}` 的结构条件，并把通过检查的名义类型标记为
// Copy。检查按不动点迭代：嵌套类型的 Copy 实现可以后出现，但一个不合法的 Copy
// 实现不会让引用它的外层类型被误判为 Copy。
func (a *Analyzer) checkCopyImpls() {
	// 本包声明的名义类型先恢复为非 Copy；从依赖包导入的类型已在各自分析阶段完成验证。
	for _, sym := range a.typeOrder {
		if sym != nil && sym.nominal != nil {
			info := a.typeCtx.NominalInfo(sym.nominal)
			info.Copy = false
			a.typeCtx.SetNominalInfo(sym.nominal, info)
		}
	}

	candidates := make([]*types.Nominal, 0, len(a.pendingCopyChecks))
	seen := make(map[*types.Nominal]bool, len(a.pendingCopyChecks))
	for _, impl := range a.pendingCopyChecks {
		if impl == nil {
			continue
		}
		n, ok := impl.SelfType.(*types.Nominal)
		if !ok || a.typeIsDrop(n) || seen[n] {
			continue
		}
		seen[n] = true
		candidates = append(candidates, n)
	}

	changed := true
	for changed {
		changed = false
		for _, n := range candidates {
			info := a.typeCtx.NominalInfo(n)
			if info.Copy || !copyNominalComplete(a.typeCtx, n) {
				continue
			}
			info.Copy = true
			a.typeCtx.SetNominalInfo(n, info)
			changed = true
		}
	}

	for _, impl := range a.pendingCopyChecks {
		if impl == nil {
			continue
		}
		n, ok := impl.SelfType.(*types.Nominal)
		if !ok {
			a.reporter.Report(report.NewError(
				impl.TargetPos, report.NotCopy,
				"type `%s` cannot implement Copy: Copy can only be implemented for a nominal type",
				impl.SelfType,
			).WithHelp("implement Copy for a type declared in this package"))
			continue
		}
		if a.typeIsDrop(n) || a.typeCtx.IsCopy(n) {
			// Copy+Drop 直接冲突由 checkCopyDropConflicts 报告；合法 Copy 无需再报错。
			continue
		}
		a.reportCopyViolations(impl, n)
	}
}

// copyNominalComplete 检查一个名义类型的直接声明的全部字段/变体负载/底层类型是否
// 都是 Copy。对 struct/enum 必须检查直接字段；对新类型必须要求其底层类型本身是 Copy，
// 不能穿过新类型继续展开（新类型不继承底层的 trait 实现）。
func copyNominalComplete(ctx *types.Context, n *types.Nominal) bool {
	if n == nil || n.Underlying == nil {
		return false
	}
	switch u := n.Underlying.(type) {
	case *types.Struct:
		for _, field := range u.Fields {
			if !ctx.IsCopy(field.Type) {
				return false
			}
		}
		return true
	case *types.Enum:
		for _, variant := range u.Variants {
			if variant.Type != nil && !ctx.IsCopy(variant.Type) {
				return false
			}
		}
		return true
	default:
		return ctx.IsCopy(u)
	}
}

func (a *Analyzer) reportCopyViolations(impl *hir.TraitImpl, n *types.Nominal) {
	switch u := n.Underlying.(type) {
	case *types.Struct:
		for _, field := range u.Fields {
			if !a.typeCtx.IsCopy(field.Type) {
				a.reporter.Report(report.NewError(
					impl.TargetPos, report.NotCopy,
					"type `%s` cannot implement Copy: field `%s` has non-Copy type `%s`",
					impl.SelfType, field.Name, field.Type,
				).WithHelp("make every field Copy, or do not implement Copy"))
			}
		}
	case *types.Enum:
		for _, variant := range u.Variants {
			if variant.Type == nil || a.typeCtx.IsCopy(variant.Type) {
				continue
			}
			a.reporter.Report(report.NewError(
				impl.TargetPos, report.NotCopy,
				"type `%s` cannot implement Copy: variant `%s` has non-Copy payload type `%s`",
				impl.SelfType, variant.Name, variant.Type,
			).WithHelp("make every variant payload Copy, or do not implement Copy"))
		}
	case nil:
		a.reporter.Report(report.NewError(
			impl.TargetPos, report.NotCopy,
			"type `%s` cannot implement Copy: it has no concrete representation",
			impl.SelfType,
		).WithHelp("implement Copy only for concrete nominal types"))
	default:
		if !a.typeCtx.IsCopy(u) {
			a.reporter.Report(report.NewError(
				impl.TargetPos, report.NotCopy,
				"type `%s` cannot implement Copy: underlying type `%s` is not Copy",
				impl.SelfType, u,
			).WithHelp("implement Copy only for types whose fields, payloads, and elements are Copy"))
		}
	}
}

// typeIsCopy 返回当前程序语义下类型是否具有 Copy 语义（含结构条件检查结果）。
func (a *Analyzer) typeIsCopy(t types.Type) bool {
	return a.typeCtx.IsCopy(t)
}

func (a *Analyzer) typeIsDrop(t types.Type) bool {
	for _, impl := range a.globalImpls {
		if impl != nil && isDropTrait(impl.Trait) && types.Equal(impl.SelfType, t) {
			return true
		}
	}
	return false
}

func (a *Analyzer) checkCopyDropConflicts() {
	for i, impl := range a.globalImpls {
		if impl == nil {
			continue
		}
		isCopy := isCopyTrait(impl.Trait)
		isDrop := isDropTrait(impl.Trait)
		if !isCopy && !isDrop {
			continue
		}
		for j := 0; j < i; j++ {
			prev := a.globalImpls[j]
			if prev == nil || !types.Equal(prev.SelfType, impl.SelfType) {
				continue
			}
			if (isCopy && isDropTrait(prev.Trait)) || (isDrop && isCopyTrait(prev.Trait)) {
				a.reporter.Report(report.NewError(
					impl.TargetPos, report.CopyDropConflict,
					"type `%s` cannot implement both Copy and Drop", impl.SelfType,
				).WithHelp("remove either the Copy impl or the Drop impl"))
				break
			}
		}
	}
}
