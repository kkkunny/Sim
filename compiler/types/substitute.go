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
// 重建的复合类型通过 ctx 规范驻留，并保留声明元数据：名义类型的底层类型与属性、
// struct 字段修饰、enum 变体判别值、数组长度、ArrayPattern 长度参数以及
// ConstArg 的值与值类型。若名义类型的底层类型被重写，结果是一个在 ctx 中注册、
// 键包含重写后底层类型的独立名义变体，而不是与原规范实例共享键的脱离节点；因此
// ctx.Canonical(result)、把结果嵌入 ctx 构造的复合类型以及再次 Substitute 都会
// 保留该变体及其递归自引用。递归函数类型仅在其子树确实发生替换时重建，从而保留
// 递归环。replace 应为纯函数：实现可能在预检查与重写阶段多次调用它。
func Substitute(ctx *Context, t Type, replace func(Type) Type, opts SubstituteOptions) Type {
	if isNilType(t) || replace == nil {
		return t
	}
	if ctx == nil {
		ctx = NewContext()
	}
	ctx.ensure()
	ctx.syncPlaceholders()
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
	result := s.rewrite(t)
	if result == nil || result == t {
		return result
	}
	return s.canonicalize(result)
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
	raw            map[Type]bool
	canon          map[Type]Type
	nominalOrigin  map[*Nominal]*Nominal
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

func (s *substitution) markRaw(t Type) {
	if s.raw == nil {
		s.raw = make(map[Type]bool)
	}
	s.raw[t] = true
}

func (s *substitution) isRaw(t Type) bool {
	return t != nil && s.raw != nil && s.raw[t]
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
	if !s.hasTraversableEdges(t) {
		return t
	}
	if fn, ok := t.(*Function); ok {
		if !hasReplacement(t, s.replace, s.edges) {
			s.setMemo(t, t)
			return t
		}
		raw := &Function{}
		s.markRaw(raw)
		s.setMemo(t, raw)
		params, _ := s.rewriteSlice(fn.Params, EdgeFunctionParam)
		result := fn.Result
		if s.edges.Has(EdgeFunctionResult) && !isNilType(result) {
			result = s.rewrite(result)
		}
		raw.Params = params
		raw.Result = result
		return raw
	}
	if s.active != nil && s.active[t] {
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
		out := &Tuple{Elems: append([]Type(nil), elems...)}
		s.markRaw(out)
		return out
	case *Array:
		if !s.edges.Has(EdgeArrayElem) || isNilType(x.Elem) {
			return x
		}
		elem := s.rewrite(x.Elem)
		if elem == x.Elem {
			return x
		}
		out := &Array{Length: x.Length, Elem: elem}
		s.markRaw(out)
		return out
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
		out := &ArrayPattern{LengthParam: x.LengthParam, LengthType: lengthType, Elem: elem}
		s.markRaw(out)
		return out
	case *Struct:
		if !s.edges.Has(EdgeStructField) || len(x.Fields) == 0 {
			return x
		}
		var fields []StructField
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
			} else if fields != nil {
				fields[i] = field
			}
		}
		if fields == nil {
			return x
		}
		out := &Struct{PackagePath: x.PackagePath, Fields: fields}
		s.markRaw(out)
		return out
	case *Enum:
		if !s.edges.Has(EdgeEnumVariant) || len(x.Variants) == 0 {
			return x
		}
		var variants []EnumVariant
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
			} else if variants != nil {
				variants[i] = variant
			}
		}
		if variants == nil {
			return x
		}
		out := &Enum{PackagePath: x.PackagePath, Variants: variants, TagBits: x.TagBits}
		s.markRaw(out)
		return out
	case *Ref:
		if !s.edges.Has(EdgeRefElem) || isNilType(x.Elem) {
			return x
		}
		elem := s.rewrite(x.Elem)
		if elem == x.Elem {
			return x
		}
		out := &Ref{Elem: elem, Mutable: x.Mutable}
		s.markRaw(out)
		return out
	case *Ptr:
		if !s.edges.Has(EdgePtrElem) || isNilType(x.Elem) {
			return x
		}
		elem := s.rewrite(x.Elem)
		if elem == x.Elem {
			return x
		}
		out := &Ptr{Elem: elem}
		s.markRaw(out)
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
		s.markRaw(out)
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
	allowUnderlying := s.edges.Has(EdgeNominalUnderlying) && !isNilType(x.Underlying)
	underlyingNeeds := allowUnderlying && hasReplacement(x.Underlying, s.replace, s.edges)
	if !argsChanged && !underlyingNeeds {
		return x
	}
	var rebuilt *Nominal
	if argsChanged && s.rebuildNominal != nil {
		canonicalArgs := make([]Type, len(args))
		for i, arg := range args {
			canonicalArgs[i] = s.canonicalize(arg)
		}
		if replacement := s.rebuildNominal(x, canonicalArgs); replacement != nil && replacement != Type(x) {
			nominal, ok := replacement.(*Nominal)
			if !ok {
				return replacement
			}
			rebuilt = nominal
			args = canonicalArgs
		}
	}
	if rebuilt != nil && !underlyingNeeds {
		if !x.variant && !rebuilt.variant {
			s.preserveNominalInfo(x, rebuilt)
			s.setMemo(x, rebuilt)
			return rebuilt
		}
		// 变体名义类型的身份包含底层类型：回调返回普通规范名义类型时不能直接
		// 丢弃已有变体身份与底层类型，需走下方重建并重新规范化路径。
	}
	cp := &Nominal{
		PackagePath: x.PackagePath,
		Name:        x.Name,
		TypeArgs:    append([]Type(nil), args...),
		Underlying:  x.Underlying,
		variant:     x.variant,
	}
	underlyingFromRebuilt := false
	if rebuilt != nil {
		cp.PackagePath = rebuilt.PackagePath
		cp.Name = rebuilt.Name
		cp.TypeArgs = append([]Type(nil), rebuilt.TypeArgs...)
		if !isNilType(rebuilt.Underlying) {
			cp.Underlying = rebuilt.Underlying
			// 回调可能原样携带原底层类型的结构副本（指针不同）；只要其中仍含
			// 可替换子类型或与原始底层结构相等，就必须继续重写而不是当作新底层。
			carriedOriginal := rebuilt.Underlying == x.Underlying || Equal(rebuilt.Underlying, x.Underlying)
			if carriedOriginal {
				underlyingFromRebuilt = false
			} else if !hasReplacement(rebuilt.Underlying, s.replace, s.edges) {
				underlyingFromRebuilt = true
			} else {
				underlyingFromRebuilt = false
			}
		} else if !x.variant {
			cp.Underlying = rebuilt.Underlying
		}
		cp.variant = rebuilt.variant || x.variant
	}
	if s.edges.Has(EdgeNominalUnderlying) || cp.variant {
		// 保留底层类型引用，供 AllEdges 重写或已有变体延续。
	} else {
		cp.Underlying = nil
	}
	s.markRaw(cp)
	if s.nominalOrigin == nil {
		s.nominalOrigin = make(map[*Nominal]*Nominal)
	}
	s.nominalOrigin[cp] = x
	s.setMemo(x, cp)
	underlyingChanged := false
	if allowUnderlying && !underlyingFromRebuilt {
		source := x.Underlying
		if rebuilt != nil {
			if !isNilType(rebuilt.Underlying) {
				source = rebuilt.Underlying
			} else if !x.variant {
				source = nil
			}
		}
		if !isNilType(source) {
			rewritten := s.rewrite(source)
			if rewritten != source {
				cp.Underlying = rewritten
				underlyingChanged = true
			} else {
				cp.Underlying = source
			}
		}
	}
	if underlyingChanged || (rebuilt != nil && rebuilt.variant && !Equal(rebuilt.Underlying, x.Underlying)) {
		cp.variant = true
	}
	if !argsChanged && !underlyingChanged && rebuilt == nil {
		s.setMemo(x, x)
		delete(s.raw, cp)
		delete(s.nominalOrigin, cp)
		return x
	}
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
		s.ctx.setNominalInfoRaw(target, info)
	}
}

func (s *substitution) rewriteFunction(x *Function) Type {
	if x == nil {
		return x
	}
	// 函数类型在 rewrite 中已整体重建；此处仅覆盖未被上述路径处理的场景。
	params, paramsChanged := s.rewriteSlice(x.Params, EdgeFunctionParam)
	result := x.Result
	resultChanged := false
	if s.edges.Has(EdgeFunctionResult) && !isNilType(x.Result) {
		result = s.rewrite(x.Result)
		resultChanged = result != x.Result
	}
	if !paramsChanged && !resultChanged {
		return x
	}
	out := &Function{Params: append([]Type(nil), params...), Result: result}
	s.markRaw(out)
	return out
}

func (s *substitution) canonicalize(t Type) Type {
	if t == nil || !s.isRaw(t) {
		return t
	}
	if s.canon == nil {
		s.canon = make(map[Type]Type)
	}
	if existing := s.canon[t]; existing != nil {
		return existing
	}
	switch x := t.(type) {
	case *Nominal:
		return s.canonicalizeNominal(x)
	case *Tuple:
		return s.canonicalizeTuple(x)
	case *Array:
		return s.canonicalizeArray(x)
	case *ArrayPattern:
		return s.canonicalizeArrayPattern(x)
	case *Struct:
		out := &Struct{PackagePath: x.PackagePath, Fields: make([]StructField, len(x.Fields))}
		s.canon[t] = out
		for i, field := range x.Fields {
			out.Fields[i] = field
			out.Fields[i].Type = s.canonicalize(field.Type)
		}
		return out
	case *Enum:
		out := &Enum{PackagePath: x.PackagePath, Variants: make([]EnumVariant, len(x.Variants)), TagBits: x.TagBits}
		s.canon[t] = out
		for i, variant := range x.Variants {
			out.Variants[i] = variant
			out.Variants[i].Type = s.canonicalize(variant.Type)
		}
		return out
	case *Ref:
		return s.canonicalizeRef(x)
	case *Ptr:
		out := &Ptr{Elem: s.canonicalize(x.Elem)}
		s.canon[t] = out
		return out
	case *Function:
		return s.canonicalizeFunction(x)
	case *ConstArg:
		out := &ConstArg{Value: x.Value, ValueType: s.canonicalize(x.ValueType)}
		s.canon[t] = out
		return out
	default:
		s.canon[t] = t
		return t
	}
}

func (s *substitution) canonicalizeSlice(in []Type) []Type {
	if in == nil {
		return nil
	}
	out := make([]Type, len(in))
	for i, elem := range in {
		out[i] = s.canonicalize(elem)
	}
	return out
}

func (s *substitution) canonicalizeNominal(x *Nominal) Type {
	if s.canon != nil {
		if existing := s.canon[x]; existing != nil {
			return existing
		}
	}
	rawKey := Key(x)
	if existing, ok := s.ctx.nominals[rawKey]; ok && Key(existing) == rawKey {
		if !x.variant && existing != nil && existing.Underlying == nil && x.Underlying != nil {
			existing.Underlying = s.canonicalize(x.Underlying)
		}
		s.canon[x] = existing
		if origin := s.nominalOrigin[x]; origin != nil {
			s.preserveNominalInfo(origin, existing)
		}
		return existing
	}
	origin := s.nominalOrigin[x]
	if !x.variant {
		n := &Nominal{
			PackagePath: x.PackagePath,
			Name:        x.Name,
		}
		n.setCachedTypeKey(rawKey)
		s.canon[x] = n
		n.TypeArgs = s.canonicalizeSlice(x.TypeArgs)
		n.Underlying = s.canonicalize(x.Underlying)
		key := Key(n)
		if existing, ok := s.ctx.nominals[key]; ok && Key(existing) == key {
			if existing.Underlying == nil && n.Underlying != nil {
				existing.Underlying = n.Underlying
			}
			s.canon[x] = existing
			if origin != nil {
				s.preserveNominalInfo(origin, existing)
			}
			return existing
		}
		s.ctx.nominals[key] = n
		s.ctx.canonicalNominals[n] = struct{}{}
		s.ctx.mark(n)
		if origin != nil {
			s.preserveNominalInfo(origin, n)
		}
		return n
	}
	n := &Nominal{
		PackagePath: x.PackagePath,
		Name:        x.Name,
		variant:     true,
	}
	n.setCachedTypeKey(rawKey)
	s.canon[x] = n
	n.TypeArgs = s.canonicalizeSlice(x.TypeArgs)
	n.Underlying = s.canonicalize(x.Underlying)
	key := Key(n)
	if existing, ok := s.ctx.nominals[key]; ok && Key(existing) == key {
		s.canon[x] = existing
		if origin != nil {
			s.preserveNominalInfo(origin, existing)
		}
		return existing
	}
	s.ctx.nominals[key] = n
	s.ctx.canonicalNominals[n] = struct{}{}
	s.ctx.mark(n)
	if origin != nil {
		s.preserveNominalInfo(origin, n)
	}
	return n
}

func (s *substitution) canonicalizeTuple(x *Tuple) Type {
	rawKey := Key(x)
	if existing, ok := s.ctx.tuples[rawKey]; ok && Key(existing) == rawKey {
		s.canon[x] = existing
		return existing
	}
	n := &Tuple{}
	n.setCachedTypeKey(rawKey)
	s.canon[x] = n
	n.Elems = s.canonicalizeSlice(x.Elems)
	key := Key(n)
	if existing, ok := s.ctx.tuples[key]; ok && Key(existing) == key {
		s.canon[x] = existing
		return existing
	}
	s.ctx.tuples[key] = n
	s.ctx.mark(n)
	return n
}

func (s *substitution) canonicalizeArray(x *Array) Type {
	rawKey := Key(x)
	if existing, ok := s.ctx.arrays[rawKey]; ok && Key(existing) == rawKey {
		s.canon[x] = existing
		return existing
	}
	n := &Array{Length: x.Length}
	n.setCachedTypeKey(rawKey)
	s.canon[x] = n
	n.Elem = s.canonicalize(x.Elem)
	key := Key(n)
	if existing, ok := s.ctx.arrays[key]; ok && Key(existing) == key {
		s.canon[x] = existing
		return existing
	}
	s.ctx.arrays[key] = n
	s.ctx.mark(n)
	return n
}

func (s *substitution) canonicalizeArrayPattern(x *ArrayPattern) Type {
	rawKey := Key(x)
	if existing, ok := s.ctx.arrayPatterns[rawKey]; ok && Key(existing) == rawKey {
		s.canon[x] = existing
		return existing
	}
	n := &ArrayPattern{LengthParam: x.LengthParam}
	n.setCachedTypeKey(rawKey)
	s.canon[x] = n
	n.LengthType = s.canonicalize(x.LengthType)
	n.Elem = s.canonicalize(x.Elem)
	key := Key(n)
	if existing, ok := s.ctx.arrayPatterns[key]; ok && Key(existing) == key {
		s.canon[x] = existing
		return existing
	}
	s.ctx.arrayPatterns[key] = n
	s.ctx.mark(n)
	return n
}

func (s *substitution) canonicalizeRef(x *Ref) Type {
	rawKey := Key(x)
	if existing, ok := s.ctx.refs[rawKey]; ok && Key(existing) == rawKey {
		s.canon[x] = existing
		return existing
	}
	n := &Ref{Mutable: x.Mutable}
	n.setCachedTypeKey(rawKey)
	s.canon[x] = n
	n.Elem = s.canonicalize(x.Elem)
	key := Key(n)
	if existing, ok := s.ctx.refs[key]; ok && Key(existing) == key {
		s.canon[x] = existing
		return existing
	}
	s.ctx.refs[key] = n
	s.ctx.mark(n)
	return n
}

func (s *substitution) canonicalizeFunction(x *Function) Type {
	rawKey := Key(x)
	if existing, ok := s.ctx.functions[rawKey]; ok && Key(existing) == rawKey {
		s.canon[x] = existing
		return existing
	}
	n := &Function{}
	n.setCachedTypeKey(rawKey)
	s.canon[x] = n
	n.Params = s.canonicalizeSlice(x.Params)
	n.Result = s.canonicalize(x.Result)
	key := Key(n)
	if existing, ok := s.ctx.functions[key]; ok && Key(existing) == key {
		s.canon[x] = existing
		return existing
	}
	s.ctx.functions[key] = n
	s.ctx.mark(n)
	return n
}
