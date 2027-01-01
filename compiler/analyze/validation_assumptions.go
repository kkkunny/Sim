package analyze

import (
	"fmt"
	"sort"
	"strings"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/prelude"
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
		if trait == nil || trait.Key() != key {
			if fallback := a.builtinTraitFallback(key); fallback != nil {
				trait = fallback
			}
		}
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
		a.addTraitToAssumptions(ass, types.SelfType, current)
		a.addWhereConstraintsToAssumptions(ass, current.Where)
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
	if target == nil || target.Key() != targetKey {
		// 内建 marker trait（Copy/Drop 等）可能尚未登记到符号表或键路径变体。
		if fallback := a.builtinTraitFallback(targetKey); fallback != nil {
			target = fallback
		}
		if target == nil {
			return false
		}
	}
	for assumedKey := range set {
		if sameTrait(assumedKey, target) {
			return true
		}
		assumed := a.traitByKeyForProbe(assumedKey)
		if assumed == nil || assumed.Key() != assumedKey {
			if fallback := a.builtinTraitFallback(assumedKey); fallback != nil {
				assumed = fallback
			}
		}
		if assumed != nil && a.traitHasSupertrait(assumed, target) {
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
		if trait == nil || trait.Key() != key {
			if fallback := a.builtinTraitFallback(key); fallback != nil {
				trait = fallback
			}
		}
		if trait == nil {
			continue
		}
		seen[key] = true
		result = append(result, trait)
	}
	return result
}

func (a *Analyzer) builtinTraitFallback(key hir.TraitKey) *hir.Trait {
	var ctx *types.Context
	if a != nil {
		ctx = a.typeCtx
	}
	if ctx == nil {
		ctx = types.NewContext()
	}
	return builtinTraitFallbackWithContext(ctx, key)
}

// builtinTraitFallback 保留无上下文入口，便于独立测试与无分析器场景使用。
func builtinTraitFallback(key hir.TraitKey) *hir.Trait {
	return builtinTraitFallbackWithContext(types.NewContext(), key)
}

func builtinTraitFallbackWithContext(ctx *types.Context, key hir.TraitKey) *hir.Trait {
	if ctx == nil || !key.Builtin || key.Name == "" || key.TypeArgs != "" {
		return nil
	}
	if _, ok := prelude.LookupBuiltinTrait(key.Name); !ok {
		return nil
	}
	trait := prelude.BuiltinTrait(ctx, key.Name)
	if trait == nil {
		return nil
	}
	trait.PackagePath = key.PackagePath
	trait.Supertraits = nil
	for _, parentKey := range preludeBuiltinTraitSupertraitKeys(key.Name, key.PackagePath) {
		trait.Supertraits = append(trait.Supertraits, parentKey)
	}
	return trait
}

func preludeBuiltinTraitSupertraitKeys(name, packagePath string) []hir.TraitKey {
	desc, ok := prelude.LookupBuiltinTrait(name)
	if !ok {
		return nil
	}
	var keys []hir.TraitKey
	for _, parentName := range desc.Supertraits {
		keys = append(keys, hir.TraitKey{PackagePath: packagePath, Name: parentName, Builtin: true})
	}
	return keys
}

func addTraitKeyClosure(keys map[hir.TraitKey]bool, trait *hir.Trait, lookup func(hir.TraitKey) *hir.Trait) {
	if keys == nil || trait == nil {
		return
	}
	var add func(*hir.Trait)
	add = func(t *hir.Trait) {
		if t == nil || keys[t.Key()] {
			return
		}
		keys[t.Key()] = true
		for _, parentKey := range t.Supertraits {
			if parent := lookup(parentKey); parent != nil {
				add(parent)
			}
		}
	}
	add(trait)
}

// validationAssumptionSignature 生成当前请求方验证假设上下文的确定性签名，
// 用于判断缓存泛型实例是否在相同假设上下文下创建。
func validationAssumptionSignature(a *Analyzer) string {
	return validationAssumptionSignatureFor(nil, a)
}

// validationAssumptionSignatureFor 同时纳入请求方与模板所有者的探针/验证状态，
// 使依赖 owner.inGenericCopyValidation 或探针上下文身份的缓存实例不会被误复用。
func validationAssumptionSignatureFor(owner, requester *Analyzer) string {
	if requester == nil {
		return ""
	}
	a := requester
	var b strings.Builder
	if owner != nil && owner != requester {
		if owner.inGenericCopyValidation {
			b.WriteString("oV")
		}
		if owner.inValidationOnlyContext() {
			b.WriteString("oO")
		}
		if owner.genericImplStore != nil {
			if owner.genericImplStore.probeMode {
				b.WriteString("oZ")
			}
			if owner.genericImplStore.copyProbeTraits != nil {
				fmt.Fprintf(&b, "oC%d", owner.genericImplStore.copyProbeScope)
			}
			if owner.genericImplStore.probeTraits != nil {
				fmt.Fprintf(&b, "oT%d", owner.genericImplStore.probeTraitsScope)
			}
		}
	}
	if a.typeAssumptions != nil && len(a.typeAssumptions.byType) > 0 {
		keys := make([]string, 0, len(a.typeAssumptions.byType))
		for key := range a.typeAssumptions.byType {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		b.WriteString("A{")
		for _, key := range keys {
			set := a.typeAssumptions.byType[key]
			traits := make([]string, 0, len(set))
			for traitKey := range set {
				traits = append(traits, traitKey.String())
			}
			sort.Strings(traits)
			b.WriteString(key)
			b.WriteByte('=')
			b.WriteString(strings.Join(traits, ","))
			b.WriteByte(';')
		}
		b.WriteByte('}')
	}
	if len(a.boundTraits) > 0 {
		traits := make([]string, 0, len(a.boundTraits))
		for traitKey := range a.boundTraits {
			traits = append(traits, traitKey.String())
		}
		sort.Strings(traits)
		b.WriteString("B{")
		b.WriteString(strings.Join(traits, ","))
		b.WriteByte('}')
	}
	if a.inCopyProbeMode() {
		b.WriteString("P")
		if a.genericImplStore != nil {
			fmt.Fprintf(&b, "C%d", a.genericImplStore.copyProbeScope)
		}
	}
	if a.genericImplStore != nil {
		if a.genericImplStore.probeMode {
			b.WriteString("Z")
		}
		if a.genericImplStore.probeTraits != nil {
			fmt.Fprintf(&b, "T%d", a.genericImplStore.probeTraitsScope)
		}
	}
	if a.inGenericCopyValidation {
		b.WriteString("V")
	}
	if a.inValidationOnlyContext() {
		b.WriteString("O")
	}
	return b.String()
}

func encodeAssumptionSignature(sig string) string {
	return "s" + sig
}

func setGenericAssumptionKey[K comparable](keys map[K]map[string]string, tmpl K, key, sig string) {
	if keys == nil {
		return
	}
	m := keys[tmpl]
	if m == nil {
		m = make(map[string]string)
		keys[tmpl] = m
	}
	token := encodeAssumptionSignature(sig)
	recorded := m[key]
	var parts []string
	for _, part := range strings.Split(recorded, "\x00") {
		if part == "" || part == token {
			continue
		}
		parts = append(parts, part)
	}
	parts = append(parts, token)
	m[key] = strings.Join(parts, "\x00")
}

// hasGenericAssumptionSignature 报告该缓存实例是否已在给定假设签名下校验过；
// 记录多个已校验签名可避免验证期与真实上下文来回切换时反复重校验。
func hasGenericAssumptionSignature[K comparable](keys map[K]map[string]string, tmpl K, key, sig string) bool {
	if keys == nil {
		return false
	}
	m := keys[tmpl]
	if m == nil {
		return false
	}
	recorded, ok := m[key]
	if !ok {
		return false
	}
	token := encodeAssumptionSignature(sig)
	for _, part := range strings.Split(recorded, "\x00") {
		if part == token {
			return true
		}
	}
	return false
}

func getGenericAssumptionKey[K comparable](keys map[K]map[string]string, tmpl K, key string) string {
	if keys == nil {
		return ""
	}
	m := keys[tmpl]
	if m == nil {
		return ""
	}
	recorded := m[key]
	if recorded == "" {
		return ""
	}
	parts := strings.Split(recorded, "\x00")
	for i := len(parts) - 1; i >= 0; i-- {
		if part := parts[i]; strings.HasPrefix(part, "s") {
			return strings.TrimPrefix(part, "s")
		}
	}
	return ""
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
