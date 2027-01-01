package analyze

import (
	"sort"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
)

// validationAssumptions 是统一的验证假设上下文：按规范化类型键记录该类型被假定
// 实现的 trait 集合（含传递父 trait）。它用于默认方法体验证、泛型辅助实例以及
// 最终所有权/借用检查，使抽象 Self、Self::Projection 与 where 约束保持一致。
type validationAssumptions struct {
	byType map[string]map[hir.TraitKey]bool
}

func newValidationAssumptions() *validationAssumptions {
	return &validationAssumptions{byType: make(map[string]map[hir.TraitKey]bool)}
}

func (v *validationAssumptions) clone() *validationAssumptions {
	if v == nil || len(v.byType) == 0 {
		return nil
	}
	out := newValidationAssumptions()
	for key, set := range v.byType {
		if len(set) == 0 {
			continue
		}
		copied := make(map[hir.TraitKey]bool, len(set))
		for traitKey := range set {
			copied[traitKey] = true
		}
		out.byType[key] = copied
	}
	if len(out.byType) == 0 {
		return nil
	}
	return out
}

func (v *validationAssumptions) empty() bool {
	return v == nil || len(v.byType) == 0
}

func mergeValidationAssumptions(groups ...*validationAssumptions) *validationAssumptions {
	out := newValidationAssumptions()
	changed := false
	for _, group := range groups {
		if group == nil {
			continue
		}
		for key, set := range group.byType {
			if len(set) == 0 {
				continue
			}
			changed = true
			target := out.byType[key]
			if target == nil {
				target = make(map[hir.TraitKey]bool, len(set))
				out.byType[key] = target
			}
			for traitKey := range set {
				target[traitKey] = true
			}
		}
	}
	if !changed {
		return nil
	}
	return out
}

func (a *Analyzer) ensureAssumptionSet(ass *validationAssumptions, typ types.Type) map[hir.TraitKey]bool {
	if ass == nil || typ == nil {
		return nil
	}
	if ass.byType == nil {
		ass.byType = make(map[string]map[hir.TraitKey]bool)
	}
	key := types.Key(typ)
	set := ass.byType[key]
	if set == nil {
		set = make(map[hir.TraitKey]bool)
		ass.byType[key] = set
	}
	return set
}

func (a *Analyzer) addTraitKeyToAssumptions(ass *validationAssumptions, typ types.Type, traitKey hir.TraitKey) {
	if a == nil || ass == nil || typ == nil || traitKey.IsZero() {
		return
	}
	set := a.ensureAssumptionSet(ass, typ)
	var add func(hir.TraitKey)
	seen := make(map[hir.TraitKey]bool)
	add = func(key hir.TraitKey) {
		if key.IsZero() || seen[key] {
			return
		}
		seen[key] = true
		set[key] = true
		trait := a.traitByKeyForProbe(key)
		if trait == nil {
			return
		}
		for _, parentKey := range trait.Supertraits {
			add(parentKey)
		}
	}
	add(traitKey)
}

func (a *Analyzer) addTraitToAssumptions(ass *validationAssumptions, typ types.Type, trait *hir.Trait) {
	if trait == nil {
		return
	}
	a.addTraitKeyToAssumptions(ass, typ, trait.Key())
}

func (a *Analyzer) addWhereConstraintsToAssumptions(ass *validationAssumptions, constraints []hir.TraitConstraint) {
	if ass == nil || len(constraints) == 0 {
		return
	}
	for _, constraint := range constraints {
		if constraint.Type == nil {
			continue
		}
		for _, bound := range constraint.Bounds {
			a.addTraitKeyToAssumptions(ass, constraint.Type, bound)
		}
	}
}

// buildTraitAssumptions 汇总 trait 声明上下文的全部隐式假设：
// Self 实现当前 trait 及传递父 trait、关联类型约束、trait/method 级 where 约束，
// 以及泛型 trait 实例化时由实参满足的模板参数约束。
func (a *Analyzer) buildTraitAssumptions(trait *hir.Trait, methodWhere []hir.TraitConstraint) *validationAssumptions {
	if a == nil || trait == nil {
		return nil
	}
	ass := newValidationAssumptions()
	if a.traitDeclStore != nil {
		if stored := a.traitDeclStore.traitAssumptions[trait]; stored != nil {
			ass = mergeValidationAssumptions(ass, stored)
		}
	}
	a.addTraitToAssumptions(ass, types.SelfType, trait)
	a.addWhereConstraintsToAssumptions(ass, trait.Where)

	visited := make(map[hir.TraitKey]bool)
	var visitAssoc func(*hir.Trait)
	visitAssoc = func(current *hir.Trait) {
		if current == nil || visited[current.Key()] {
			return
		}
		visited[current.Key()] = true
		for _, assoc := range current.AssocTypes {
			if assoc == nil {
				continue
			}
			proj := a.typeCtx.Projection(current.PackagePath+"::"+current.Name, assoc.Name)
			for _, bound := range assoc.Bounds {
				a.addTraitKeyToAssumptions(ass, proj, bound)
			}
		}
		for _, parentKey := range current.Supertraits {
			if parent := a.traitByKeyForProbe(parentKey); parent != nil {
				visitAssoc(parent)
			}
		}
	}
	visitAssoc(trait)
	a.addWhereConstraintsToAssumptions(ass, methodWhere)
	if ass.empty() {
		return nil
	}
	return ass
}

func (a *Analyzer) assumptionsImplyTrait(ass *validationAssumptions, typ types.Type, trait *hir.Trait) bool {
	if trait == nil {
		return false
	}
	return a.assumptionsImplyTraitKey(ass, typ, trait.Key())
}

func (a *Analyzer) assumptionsImplyTraitKey(ass *validationAssumptions, typ types.Type, targetKey hir.TraitKey) bool {
	if a == nil || ass == nil || typ == nil || targetKey.IsZero() {
		return false
	}
	set := ass.byType[types.Key(typ)]
	if len(set) == 0 {
		return false
	}
	if set[targetKey] {
		return true
	}
	target := a.traitByKeyForProbe(targetKey)
	if target == nil {
		// 内建 marker trait（Copy/Drop）可能尚未登记到符号表。
		if targetKey.Builtin && targetKey.Name == "Copy" {
			target = &hir.Trait{PackagePath: targetKey.PackagePath, Name: targetKey.Name, Builtin: true}
		} else {
			return false
		}
	}
	for assumedKey := range set {
		if sameTrait(assumedKey, target) {
			return true
		}
		if assumed := a.traitByKeyForProbe(assumedKey); assumed != nil && a.traitHasSupertrait(assumed, target) {
			return true
		}
	}
	return false
}

// assumedTraitsForType 返回某类型通过验证假设得到的有序 trait 列表（仅用于方法查找）。
func (a *Analyzer) assumedTraitsForType(ass *validationAssumptions, typ types.Type) []*hir.Trait {
	if a == nil || ass == nil || typ == nil {
		return nil
	}
	set := ass.byType[types.Key(typ)]
	if len(set) == 0 {
		return nil
	}
	keys := make([]hir.TraitKey, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].String() < keys[j].String() })
	var result []*hir.Trait
	seen := make(map[hir.TraitKey]bool)
	for _, key := range keys {
		if seen[key] {
			continue
		}
		trait := a.traitByKeyForProbe(key)
		if trait == nil {
			continue
		}
		seen[key] = true
		result = append(result, trait)
	}
	return result
}

func (a *Analyzer) recordFunctionAssumptions(fn *hir.Function) {
	if a == nil || fn == nil || a.traitDeclStore == nil || a.typeAssumptions == nil {
		return
	}
	if a.traitDeclStore.functionAssumptions == nil {
		a.traitDeclStore.functionAssumptions = make(map[*hir.Function]*validationAssumptions)
	}
	if cloned := a.typeAssumptions.clone(); cloned != nil {
		a.traitDeclStore.functionAssumptions[fn] = cloned
	}
}

// ownershipAssumptionsForFunction 返回函数（或闭包父链）保存的验证假设，
// 供最终移动/借用/捕获检查在抽象类型上复用分析期约束。
func (a *Analyzer) ownershipAssumptionsForFunction(fn *hir.Function) *validationAssumptions {
	if a == nil || fn == nil || a.traitDeclStore == nil {
		return nil
	}
	seen := make(map[*hir.Function]bool)
	for cur := fn; cur != nil && !seen[cur]; cur = a.closureParents[cur] {
		seen[cur] = true
		if ass := a.traitDeclStore.functionAssumptions[cur]; ass != nil {
			return ass
		}
	}
	return nil
}
