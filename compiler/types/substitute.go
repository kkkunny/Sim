package types

// SubstituteOptions 控制 Substitute 的结构化重写行为。
type SubstituteOptions struct {
	// Edges 限制参与重写的子类型字段；零值表示 AllEdges。
	Edges TypeEdge
	// RebuildNominal 在名义类型的类型实参发生变化时替代默认的
	// Context.GenericNominal 重建逻辑。返回 nil 时回退到默认逻辑。
	RebuildNominal func(original *Nominal, args []Type) Type
}

// Substitute 对类型图 t 做一次环安全的虚拟替换：replace 在节点进入时前序调用，
// 返回非 nil 且不同于原节点的类型时整体替换该节点（不再重写其子节点）；返回 nil
// 或原节点表示继续结构化遍历。没有任何节点被替换时直接返回原 t 且不分配新节点。
//
// 重建的复合类型通过 ctx 驻留，并保留声明元数据：名义类型的底层类型与属性、
// struct 字段修饰、enum 变体判别值、数组长度、ArrayPattern 长度参数以及
// ConstArg 的值与值类型。若同一身份名义类型的底层类型被重写，会生成保留新
// 底层类型的独立副本，包含它的复合类型也会保留该副本而不把它规范化回旧实例。
// 递归函数类型仅在子树确实发生替换时创建函数占位符，从而保留递归环。
// replace 应为纯函数：实现可能在预检查与重写阶段多次调用它。
func Substitute(ctx *Context, t Type, replace func(Type) Type, opts SubstituteOptions) Type {
	if isNilType(t) || replace == nil {
		return t
	}
	if ctx == nil {
		ctx = NewContext()
	}
	edges := opts.Edges
	if edges == 0 {
		edges = AllEdges
	}
	if !hasReplacement(t, replace, edges) {
		return t
	}
	s := &substitution{
		ctx:            ctx,
		replace:        replace,
		edges:          edges,
		rebuildNominal: opts.RebuildNominal,
	}
	return s.rewrite(t)
}

func hasReplacement(t Type, replace func(Type) Type, edges TypeEdge) bool {
	return ContainsType(t, edges, func(current Type) bool {
		replacement := replace(current)
		return replacement != nil && replacement != current
	})
}

type substitution struct {
	ctx            *Context
	replace        func(Type) Type
	edges          TypeEdge
	rebuildNominal func(original *Nominal, args []Type) Type
	active         map[Type]bool
	memo           map[Type]Type
	detached       map[Type]bool
}

func (s *substitution) markDetached(t Type) {
	if t == nil {
		return
	}
	if s.detached == nil {
		s.detached = make(map[Type]bool)
	}
	s.detached[t] = true
}

func (s *substitution) isDetached(t Type) bool {
	return t != nil && s.detached != nil && s.detached[t]
}

func (s *substitution) anyDetachedSlice(types []Type) bool {
	for _, t := range types {
		if s.isDetached(t) {
			return true
		}
	}
	return false
}

func (s *substitution) memoValue(t Type) Type {
	if s.memo == nil {
		return nil
	}
	return s.memo[t]
}

func (s *substitution) setMemo(t, result Type) {
	if s.memo == nil {
		s.memo = make(map[Type]Type)
	}
	s.memo[t] = result
}

func (s *substitution) rewrite(t Type) Type {
	if isNilType(t) {
		return t
	}
	if replacement := s.replace(t); replacement != nil && replacement != t {
		return replacement
	}
	if existing := s.memoValue(t); existing != nil {
		return existing
	}
	if s.active != nil && s.active[t] {
		if _, ok := t.(*Function); ok {
			placeholder := s.ctx.NewFunctionPlaceholder()
			s.setMemo(t, placeholder)
			return placeholder
		}
		return t
	}
	if !s.hasTraversableEdges(t) {
		return t
	}
	if _, ok := t.(*Function); ok && !hasReplacement(t, s.replace, s.edges) {
		s.setMemo(t, t)
		return t
	}
	if s.active == nil {
		s.active = make(map[Type]bool)
	}
	s.active[t] = true
	defer delete(s.active, t)
	result := s.rewriteChildren(t)
	s.setMemo(t, result)
	return result
}

func (s *substitution) hasTraversableEdges(t Type) bool {
	switch t := t.(type) {
	case *Nominal:
		if s.edges.Has(EdgeNominalArg) && len(t.TypeArgs) > 0 {
			return true
		}
		return s.edges.Has(EdgeNominalUnderlying) && !isNilType(t.Underlying)
	case *Tuple:
		return s.edges.Has(EdgeTupleElem) && len(t.Elems) > 0
	case *Array:
		return s.edges.Has(EdgeArrayElem) && !isNilType(t.Elem)
	case *ArrayPattern:
		if s.edges.Has(EdgeArrayPatternLengthType) && !isNilType(t.LengthType) {
			return true
		}
		return s.edges.Has(EdgeArrayPatternElem) && !isNilType(t.Elem)
	case *Struct:
		return s.edges.Has(EdgeStructField) && len(t.Fields) > 0
	case *Enum:
		if !s.edges.Has(EdgeEnumVariant) {
			return false
		}
		for _, variant := range t.Variants {
			if !isNilType(variant.Type) {
				return true
			}
		}
		return false
	case *Ref:
		return s.edges.Has(EdgeRefElem) && !isNilType(t.Elem)
	case *Ptr:
		return s.edges.Has(EdgePtrElem) && !isNilType(t.Elem)
	case *Function:
		if s.edges.Has(EdgeFunctionParam) && len(t.Params) > 0 {
			return true
		}
		return s.edges.Has(EdgeFunctionResult) && !isNilType(t.Result)
	case *ConstArg:
		return s.edges.Has(EdgeConstArgValueType) && !isNilType(t.ValueType)
	default:
		return false
	}
}

func (s *substitution) rewriteSlice(in []Type, edge TypeEdge) ([]Type, bool) {
	if len(in) == 0 || !s.edges.Has(edge) {
		return in, false
	}
	var out []Type
	for i, elem := range in {
		rewritten := s.rewrite(elem)
		if rewritten != elem {
			if out == nil {
				out = make([]Type, len(in))
				copy(out, in[:i])
			}
			out[i] = rewritten
		} else if out != nil {
			out[i] = elem
		}
	}
	if out == nil {
		return in, false
	}
	return out, true
}

func (s *substitution) rewriteChildren(t Type) Type {
	switch x := t.(type) {
	case *Nominal:
		return s.rewriteNominal(x)
	case *Tuple:
		elems, changed := s.rewriteSlice(x.Elems, EdgeTupleElem)
		if !changed {
			return x
		}
		if s.anyDetachedSlice(elems) {
			out := &Tuple{Elems: append([]Type(nil), elems...)}
			s.markDetached(out)
			return out
		}
		return s.ctx.Tuple(elems)
	case *Array:
		if !s.edges.Has(EdgeArrayElem) || isNilType(x.Elem) {
			return x
		}
		elem := s.rewrite(x.Elem)
		if elem == x.Elem {
			return x
		}
		if s.isDetached(elem) {
			out := &Array{Length: x.Length, Elem: elem}
			s.markDetached(out)
			return out
		}
		return s.ctx.Array(x.Length, elem)
	case *ArrayPattern:
		lengthType := x.LengthType
		elem := x.Elem
		changed := false
		if s.edges.Has(EdgeArrayPatternLengthType) && !isNilType(x.LengthType) {
			rewritten := s.rewrite(x.LengthType)
			if rewritten != x.LengthType {
				lengthType = rewritten
				changed = true
			}
		}
		if s.edges.Has(EdgeArrayPatternElem) && !isNilType(x.Elem) {
			rewritten := s.rewrite(x.Elem)
			if rewritten != x.Elem {
				elem = rewritten
				changed = true
			}
		}
		if !changed {
			return x
		}
		if s.isDetached(lengthType) || s.isDetached(elem) {
			out := &ArrayPattern{LengthParam: x.LengthParam, LengthType: lengthType, Elem: elem}
			s.markDetached(out)
			return out
		}
		return s.ctx.ArrayPattern(x.LengthParam, lengthType, elem)
	case *Struct:
		if !s.edges.Has(EdgeStructField) || len(x.Fields) == 0 {
			return x
		}
		var fields []StructField
		detached := false
		for i, field := range x.Fields {
			rewritten := field
			if !isNilType(field.Type) {
				rewritten.Type = s.rewrite(field.Type)
			}
			if rewritten.Type != field.Type {
				if fields == nil {
					fields = make([]StructField, len(x.Fields))
					copy(fields, x.Fields[:i])
				}
				fields[i] = rewritten
				if s.isDetached(rewritten.Type) {
					detached = true
				}
			} else if fields != nil {
				fields[i] = field
			}
		}
		if fields == nil {
			return x
		}
		out := &Struct{PackagePath: x.PackagePath, Fields: fields}
		if detached {
			s.markDetached(out)
		}
		return out
	case *Enum:
		if !s.edges.Has(EdgeEnumVariant) || len(x.Variants) == 0 {
			return x
		}
		var variants []EnumVariant
		detached := false
		for i, variant := range x.Variants {
			rewritten := variant
			if !isNilType(variant.Type) {
				rewritten.Type = s.rewrite(variant.Type)
			}
			if rewritten.Type != variant.Type {
				if variants == nil {
					variants = make([]EnumVariant, len(x.Variants))
					copy(variants, x.Variants[:i])
				}
				variants[i] = rewritten
				if s.isDetached(rewritten.Type) {
					detached = true
				}
			} else if variants != nil {
				variants[i] = variant
			}
		}
		if variants == nil {
			return x
		}
		out := &Enum{PackagePath: x.PackagePath, Variants: variants, TagBits: x.TagBits}
		if detached {
			s.markDetached(out)
		}
		return out
	case *Ref:
		if !s.edges.Has(EdgeRefElem) || isNilType(x.Elem) {
			return x
		}
		elem := s.rewrite(x.Elem)
		if elem == x.Elem {
			return x
		}
		if s.isDetached(elem) {
			out := &Ref{Elem: elem, Mutable: x.Mutable}
			s.markDetached(out)
			return out
		}
		return s.ctx.Ref(elem, x.Mutable)
	case *Ptr:
		if !s.edges.Has(EdgePtrElem) || isNilType(x.Elem) {
			return x
		}
		elem := s.rewrite(x.Elem)
		if elem == x.Elem {
			return x
		}
		out := &Ptr{Elem: elem}
		if s.isDetached(elem) {
			s.markDetached(out)
		}
		return out
	case *Function:
		return s.rewriteFunction(x)
	case *ConstArg:
		if !s.edges.Has(EdgeConstArgValueType) || isNilType(x.ValueType) {
			return x
		}
		valueType := s.rewrite(x.ValueType)
		if valueType == x.ValueType {
			return x
		}
		out := &ConstArg{Value: x.Value, ValueType: valueType}
		if s.isDetached(valueType) {
			s.markDetached(out)
		}
		return out
	default:
		return x
	}
}

func (s *substitution) rewriteNominal(x *Nominal) Type {
	if x == nil {
		return x
	}
	args := x.TypeArgs
	argsChanged := false
	if s.edges.Has(EdgeNominalArg) && len(x.TypeArgs) > 0 {
		if rewritten, changed := s.rewriteSlice(x.TypeArgs, EdgeNominalArg); changed {
			args = rewritten
			argsChanged = true
		}
	}
	target := x
	detachedTarget := false
	argsDetached := s.anyDetachedSlice(args)
	if argsChanged && argsDetached {
		target = &Nominal{
			PackagePath: x.PackagePath,
			Name:        x.Name,
			TypeArgs:    append([]Type(nil), args...),
			Underlying:  x.Underlying,
		}
		detachedTarget = true
	} else if argsChanged {
		var rebuilt *Nominal
		if s.rebuildNominal != nil {
			if replacement := s.rebuildNominal(x, args); replacement != nil && replacement != Type(x) {
				if nominal, ok := replacement.(*Nominal); ok {
					rebuilt = nominal
				} else {
					return replacement
				}
			}
		}
		if rebuilt == nil {
			rebuilt = s.ctx.GenericNominal(NominalKey{PackagePath: x.PackagePath, Name: x.Name}, args)
		}
		target = rebuilt
		if target == x {
			target = &Nominal{
				PackagePath: x.PackagePath,
				Name:        x.Name,
				TypeArgs:    append([]Type(nil), args...),
				Underlying:  x.Underlying,
			}
			detachedTarget = true
		}
	}
	allowUnderlying := s.edges.Has(EdgeNominalUnderlying) && !isNilType(x.Underlying)
	if !allowUnderlying {
		if target != x {
			s.preserveNominalInfo(x, target)
			if detachedTarget {
				s.markDetached(target)
			}
		}
		return target
	}
	if target != x {
		s.preserveNominalInfo(x, target)
		if detachedTarget {
			s.markDetached(target)
		}
		s.setMemo(x, target)
		underlying := s.rewrite(x.Underlying)
		if underlying != x.Underlying || (target.Underlying == nil && !isNilType(underlying)) {
			if detachedTarget || s.isDetached(underlying) {
				target.Underlying = underlying
			} else {
				s.ctx.SetNominalUnderlying(target, underlying)
			}
		}
		if detachedTarget {
			s.markDetached(target)
		}
		return target
	}
	if !argsChanged && !hasReplacement(x.Underlying, s.replace, s.edges) {
		return x
	}
	// 同一身份的底层类型或类型实参发生变化：创建浅副本以保持输入不可变，
	// 并提前登记回边，使递归名义类型在重写底层时指向副本本身。
	cp := &Nominal{
		PackagePath: x.PackagePath,
		Name:        x.Name,
		TypeArgs:    append([]Type(nil), args...),
		Underlying:  x.Underlying,
		cachedKey:   x.cachedKey,
	}
	s.markDetached(cp)
	s.setMemo(x, cp)
	underlying := s.rewrite(x.Underlying)
	if underlying == x.Underlying {
		if !argsChanged {
			s.setMemo(x, x)
			return x
		}
		cp.Underlying = x.Underlying
	} else {
		cp.Underlying = underlying
	}
	s.markDetached(cp)
	return cp
}

func (s *substitution) preserveNominalInfo(original, target *Nominal) {
	if original == nil || target == nil || original == target {
		return
	}
	info := s.ctx.NominalInfo(original)
	if info == (NominalInfo{}) {
		return
	}
	if s.ctx.NominalInfo(target) == (NominalInfo{}) {
		s.ctx.SetNominalInfo(target, info)
	}
}

func (s *substitution) rewriteFunction(x *Function) Type {
	if x == nil {
		return x
	}
	params := x.Params
	paramsChanged := false
	if s.edges.Has(EdgeFunctionParam) && len(x.Params) > 0 {
		params, paramsChanged = s.rewriteSlice(x.Params, EdgeFunctionParam)
	}
	result := x.Result
	resultChanged := false
	if s.edges.Has(EdgeFunctionResult) && !isNilType(x.Result) {
		result = s.rewrite(x.Result)
		resultChanged = result != x.Result
	}
	detachedChildren := s.anyDetachedSlice(params) || s.isDetached(result)
	if placeholder, ok := s.memoValue(x).(*Function); ok && placeholder != nil && placeholder != x {
		if detachedChildren {
			s.ctx.ensure()
			placeholder.Params = append([]Type(nil), params...)
			placeholder.Result = result
			placeholder.setCachedTypeKey("")
			s.ctx.placeholderKeys[placeholder] = Key(placeholder)
			s.markDetached(placeholder)
			return placeholder
		}
		s.ctx.FillFunctionPlaceholder(placeholder, params, result)
		return placeholder
	}
	if !paramsChanged && !resultChanged {
		return x
	}
	if detachedChildren {
		out := &Function{Params: append([]Type(nil), params...), Result: result}
		s.markDetached(out)
		return out
	}
	return s.ctx.Function(params, result)
}
