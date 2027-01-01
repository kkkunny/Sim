package analyze

import (
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/prelude"
	"github.com/kkkunny/Sim/compiler/types"
)

// validationAssumptions 是统一的验证假设上下文：按规范化类型键记录该类型被假定
// 实现的 trait 集合（含传递父 trait）。它用于默认方法体验证、泛型辅助实例以及
// 最终所有权/借用检查，使抽象 Self、Self::Projection 与 where 约束保持一致。
type validationAssumptions struct {
	byType    map[string]map[hir.TraitKey]bool
	implyMemo map[string]bool
	copyMemo  map[string]bool
	traitMemo map[string]bool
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
	ass.implyMemo = nil
	ass.copyMemo = nil
	ass.traitMemo = nil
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
	memoKey := types.Key(typ) + "|" + canonicalTraitKey(targetKey).String()
	if ass.implyMemo != nil {
		if value, ok := ass.implyMemo[memoKey]; ok {
			return value
		}
	}
	result := false
	if set[targetKey] {
		result = true
	} else {
		target := a.traitByKeyForProbe(targetKey)
		if target == nil || target.Key() != targetKey {
			// 内建 marker trait（Copy/Drop 等）可能尚未登记到符号表或键路径变体。
			if fallback := a.builtinTraitFallback(targetKey); fallback != nil {
				target = fallback
			}
		}
		if target != nil {
			for assumedKey := range set {
				if sameTrait(assumedKey, target) {
					result = true
					break
				}
				assumed := a.traitByKeyForProbe(assumedKey)
				if assumed == nil || assumed.Key() != assumedKey {
					if fallback := a.builtinTraitFallback(assumedKey); fallback != nil {
						assumed = fallback
					}
				}
				if assumed != nil && a.traitHasSupertrait(assumed, target) {
					result = true
					break
				}
			}
		}
	}
	if ass.implyMemo == nil {
		ass.implyMemo = make(map[string]bool)
	}
	ass.implyMemo[memoKey] = result
	return result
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
	if a == nil {
		return builtinTraitFallbackWithContext(types.NewContext(), key)
	}
	if a.builtinFallbackTraits != nil {
		if trait := a.builtinFallbackTraits[key]; trait != nil {
			return trait
		}
	}
	ctx := a.typeCtx
	if ctx == nil {
		ctx = types.NewContext()
	}
	trait := builtinTraitFallbackWithContext(ctx, key)
	if trait != nil {
		if a.builtinFallbackTraits == nil {
			a.builtinFallbackTraits = make(map[hir.TraitKey]*hir.Trait)
		}
		a.builtinFallbackTraits[key] = trait
	}
	return trait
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

func writeSignatureField(b *strings.Builder, field string) {
	fmt.Fprintf(b, "%d:", len(field))
	b.WriteString(field)
}

func writeSignatureBoolFlags(b *strings.Builder, flags ...bool) {
	var fb strings.Builder
	fb.Grow(len(flags))
	for _, flag := range flags {
		if flag {
			fb.WriteByte('1')
		} else {
			fb.WriteByte('0')
		}
	}
	writeSignatureField(b, fb.String())
}

func writeSignatureAssumptionMap(b *strings.Builder, ass *validationAssumptions) {
	if ass == nil || len(ass.byType) == 0 {
		writeSignatureField(b, "0")
		return
	}
	keys := make([]string, 0, len(ass.byType))
	for key := range ass.byType {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	writeSignatureField(b, strconv.Itoa(len(keys)))
	for _, key := range keys {
		set := ass.byType[key]
		writeSignatureField(b, key)
		traits := make([]string, 0, len(set))
		for traitKey := range set {
			traits = append(traits, traitKey.String())
		}
		sort.Strings(traits)
		writeSignatureField(b, strconv.Itoa(len(traits)))
		for _, trait := range traits {
			writeSignatureField(b, trait)
		}
	}
}

func writeSignatureBoundTraits(b *strings.Builder, traits map[hir.TraitKey]bool) {
	items := make([]string, 0, len(traits))
	for traitKey := range traits {
		items = append(items, traitKey.String())
	}
	sort.Strings(items)
	writeSignatureField(b, strconv.Itoa(len(items)))
	for _, item := range items {
		writeSignatureField(b, item)
	}
}

// validationAssumptionSignatureFor 同时纳入请求方与模板所有者的探针/验证状态，
// 使依赖 owner.inGenericCopyValidation 或探针上下文身份的缓存实例不会被误复用。
// 所有字段使用长度前缀编码，避免假设/类型键中的分隔符造成碰撞。
func validationAssumptionSignatureFor(owner, requester *Analyzer) string {
	if requester == nil {
		return ""
	}
	a := requester
	var b strings.Builder
	writeSignatureField(&b, "v2")
	scopeID := ""
	if len(a.validationScopeStack) > 0 {
		scopeID = strconv.FormatUint(a.validationScopeStack[len(a.validationScopeStack)-1], 10)
	}
	writeSignatureField(&b, scopeID)
	writeSignatureField(&b, strconv.Itoa(a.validationOnlyDepth))
	ownerCopyValidation := false
	ownerValidationOnly := false
	ownerProbeMode := false
	ownerCopyProbe := false
	ownerProbeTraits := false
	var ownerCopyScope, ownerProbeScope uint64
	if owner != nil && owner != requester {
		ownerCopyValidation = owner.inGenericCopyValidation
		ownerValidationOnly = owner.inValidationOnlyContext()
		if owner.genericImplStore != nil {
			ownerProbeMode = owner.genericImplStore.probeMode
			ownerCopyProbe = owner.genericImplStore.copyProbeTraits != nil
			ownerCopyScope = owner.genericImplStore.copyProbeScope
			ownerProbeTraits = owner.genericImplStore.probeTraits != nil
			ownerProbeScope = owner.genericImplStore.probeTraitsScope
		}
	}
	writeSignatureBoolFlags(&b, ownerCopyValidation, ownerValidationOnly, ownerProbeMode, ownerCopyProbe, ownerProbeTraits)
	writeSignatureField(&b, strconv.FormatUint(ownerCopyScope, 10))
	writeSignatureField(&b, strconv.FormatUint(ownerProbeScope, 10))
	writeSignatureAssumptionMap(&b, a.typeAssumptions)
	writeSignatureBoundTraits(&b, a.boundTraits)
	copyProbe := a.inCopyProbeMode()
	probeMode := false
	probeTraits := false
	var copyProbeScope, probeTraitsScope uint64
	if a.genericImplStore != nil {
		probeMode = a.genericImplStore.probeMode
		copyProbeScope = a.genericImplStore.copyProbeScope
		probeTraits = a.genericImplStore.probeTraits != nil
		probeTraitsScope = a.genericImplStore.probeTraitsScope
	}
	writeSignatureBoolFlags(&b, copyProbe, probeMode, probeTraits, a.inGenericCopyValidation, a.inValidationOnlyContext())
	writeSignatureField(&b, strconv.FormatUint(copyProbeScope, 10))
	writeSignatureField(&b, strconv.FormatUint(probeTraitsScope, 10))
	return b.String()
}

const maxRecordedAssumptionSignatures = 8

func encodeAssumptionSignature(sig string) string {
	return "s" + hex.EncodeToString([]byte(sig))
}

func decodeAssumptionSignatureToken(token string) (string, bool) {
	if !strings.HasPrefix(token, "s") {
		return "", false
	}
	decoded, err := hex.DecodeString(token[1:])
	if err != nil {
		return "", false
	}
	return string(decoded), true
}

func assumptionSignatureTokens(recorded string) []string {
	if recorded == "" {
		return nil
	}
	raw := strings.Split(recorded, "\x00")
	tokens := make([]string, 0, len(raw))
	for _, part := range raw {
		if part != "" {
			tokens = append(tokens, part)
		}
	}
	return tokens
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
	for _, part := range assumptionSignatureTokens(recorded) {
		if part == token {
			continue
		}
		parts = append(parts, part)
	}
	parts = append(parts, token)
	if len(parts) > maxRecordedAssumptionSignatures {
		parts = parts[len(parts)-maxRecordedAssumptionSignatures:]
	}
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
	for _, part := range assumptionSignatureTokens(recorded) {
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
	parts := assumptionSignatureTokens(recorded)
	for i := len(parts) - 1; i >= 0; i-- {
		if decoded, ok := decodeAssumptionSignatureToken(parts[i]); ok {
			return decoded
		}
	}
	return ""
}

// assumptionSignatureScopeField 读取 v2 签名中的验证作用域字段。
func assumptionSignatureScopeField(sig string) (string, bool) {
	readField := func(cur string) (string, string, bool) {
		idx := strings.IndexByte(cur, ':')
		if idx <= 0 {
			return "", cur, false
		}
		length, err := strconv.Atoi(cur[:idx])
		if err != nil || length < 0 || idx+1+length > len(cur) {
			return "", cur, false
		}
		return cur[idx+1 : idx+1+length], cur[idx+1+length:], true
	}
	version, rest, ok := readField(sig)
	if !ok || version != "v2" {
		return "", false
	}
	scope, _, ok := readField(rest)
	if !ok {
		return "", false
	}
	return scope, true
}

func filterAssumptionSignatureTokens(recorded string, drop func(sig string) bool) string {
	if recorded == "" {
		return ""
	}
	parts := assumptionSignatureTokens(recorded)
	kept := parts[:0]
	for _, part := range parts {
		if sig, ok := decodeAssumptionSignatureToken(part); ok && drop(sig) {
			continue
		}
		kept = append(kept, part)
	}
	return strings.Join(kept, "\x00")
}

func filterAssumptionSignatureKeyMap[K comparable](keys map[K]map[string]string, drop func(sig string) bool) {
	if keys == nil {
		return
	}
	for tmpl, entries := range keys {
		if entries == nil {
			continue
		}
		for key, recorded := range entries {
			filtered := filterAssumptionSignatureTokens(recorded, drop)
			if filtered == "" {
				delete(entries, key)
			} else {
				entries[key] = filtered
			}
		}
		if len(entries) == 0 {
			delete(keys, tmpl)
		}
	}
}

// clearValidationScopeAssumptionSignatures 在验证作用域退出时清除该作用域的
// 缓存假设签名，防止每个验证任务都永久累积新的签名 token。
func (a *Analyzer) clearValidationScopeAssumptionSignatures(scopeIDs ...uint64) {
	if a == nil || len(scopeIDs) == 0 {
		return
	}
	want := make(map[string]bool, len(scopeIDs))
	for _, id := range scopeIDs {
		if id != 0 {
			want[strconv.FormatUint(id, 10)] = true
		}
	}
	if len(want) == 0 {
		return
	}
	drop := func(sig string) bool {
		scope, ok := assumptionSignatureScopeField(sig)
		return ok && want[scope]
	}
	seen := make(map[*Analyzer]bool)
	clearOn := func(target *Analyzer) {
		if target == nil || seen[target] {
			return
		}
		seen[target] = true
		filterAssumptionSignatureKeyMap(target.genericTypeAssumptionKeys, drop)
		filterAssumptionSignatureKeyMap(target.genericTraitAssumptionKeys, drop)
		filterAssumptionSignatureKeyMap(target.genericImplAssumptionKeys, drop)
		filterAssumptionSignatureKeyMap(target.genericMethodAssumptionKeys, drop)
		filterAssumptionSignatureKeyMap(target.genericFnAssumptionKeys, drop)
	}
	clearOn(a)
	if a.validationRegistry != nil {
		for _, target := range a.validationRegistry.analyzers {
			clearOn(target)
		}
	}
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
