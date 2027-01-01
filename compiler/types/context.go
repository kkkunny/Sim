package types

// NominalKey 是名义类型在程序中的稳定身份：声明它的包路径与名字。
type NominalKey struct {
	PackagePath string
	Name        string
}

func (k NominalKey) String() string {
	if k.PackagePath == "" {
		return k.Name
	}
	return k.PackagePath + "::" + k.Name
}

// NominalInfo 保存名义类型的语义属性；这些属性属于类型上下文，而不存放在类型节点上。
type NominalInfo struct {
	MustUse bool
	ReprC   bool
	Opaque  bool
	Copy    bool
	// CopyIfArgs 表示泛型名义类型在全部类型实参都是 Copy 时结构上为 Copy
	// （例如标准库预导入的 Option/Result）。待显式泛型 impl 落地后可移入 trait 求解。
	CopyIfArgs bool
}

// Context 持有一次编译中的所有类型定义，负责类型驻留、规范化与属性查询。
type Context struct {
	nominals          map[string]*Nominal
	canonicalNominals map[*Nominal]struct{}
	infos             map[*Nominal]NominalInfo
	declInfoOwners    map[string]map[*Nominal]NominalInfo
	declInfoBest      map[string]declInfoChoice
	tuples            map[string]*Tuple
	arrays            map[string]*Array
	arrayPatterns     map[string]*ArrayPattern
	refs              map[string]*Ref
	functions         map[string]*Function
	projections       map[string]*Projection
	// placeholderKeys 记录函数类型占位符最近一次参与键计算时的规范键；
	// 占位符字段被回填后，键变化会触发驻留缓存重建，避免留下过期缓存键。
	placeholderKeys map[*Function]string
	order           map[any]uint64
	nextOrder       uint64
	infoVersion     uint64
}

func NewContext() *Context {
	c := &Context{}
	c.ensure()
	return c
}

func (c *Context) ensure() {
	if c.nominals == nil {
		c.nominals = make(map[string]*Nominal)
	}
	if c.canonicalNominals == nil {
		c.canonicalNominals = make(map[*Nominal]struct{})
	}
	if c.infos == nil {
		c.infos = make(map[*Nominal]NominalInfo)
	}
	if c.declInfoOwners == nil {
		c.declInfoOwners = make(map[string]map[*Nominal]NominalInfo)
	}
	if c.declInfoBest == nil {
		c.declInfoBest = make(map[string]declInfoChoice)
	}
	if c.tuples == nil {
		c.tuples = make(map[string]*Tuple)
	}
	if c.arrays == nil {
		c.arrays = make(map[string]*Array)
	}
	if c.arrayPatterns == nil {
		c.arrayPatterns = make(map[string]*ArrayPattern)
	}
	if c.refs == nil {
		c.refs = make(map[string]*Ref)
	}
	if c.functions == nil {
		c.functions = make(map[string]*Function)
	}
	if c.projections == nil {
		c.projections = make(map[string]*Projection)
	}
	if c.placeholderKeys == nil {
		c.placeholderKeys = make(map[*Function]string)
	}
	if c.order == nil {
		c.order = make(map[any]uint64)
	}
}

func (c *Context) mark(v any) {
	if _, ok := c.order[v]; ok {
		return
	}
	c.order[v] = c.nextOrder
	c.nextOrder++
}

// syncPlaceholders 在每次驻留操作前检查占位符字段是否已回填；若键发生变化，
// 先清除所有驻留类型上的缓存键，再重新索引复合类型缓存，保证后续查询仍命中原规范实例。
func (c *Context) syncPlaceholders() {
	if len(c.placeholderKeys) == 0 {
		return
	}
	changed := false
	for fn, previous := range c.placeholderKeys {
		// 直接按当前字段计算键，不先清空缓存键；只有占位符确实被回填时才
		// 更新记录并重建缓存，避免只读场景下的无意义写入。
		key := computeKey(fn)
		if key != previous {
			c.placeholderKeys[fn] = key
			changed = true
		}
	}
	if changed {
		c.reindexCaches()
	}
}

func (c *Context) orderOf(v any) uint64 {
	if ord, ok := c.order[v]; ok {
		return ord
	}
	return ^uint64(0)
}

func (c *Context) clearCachedKeys() {
	for _, n := range c.nominals {
		n.setCachedTypeKey("")
	}
	for _, t := range c.tuples {
		t.setCachedTypeKey("")
	}
	for _, t := range c.arrays {
		t.setCachedTypeKey("")
	}
	for _, t := range c.arrayPatterns {
		t.setCachedTypeKey("")
	}
	for _, t := range c.refs {
		t.setCachedTypeKey("")
	}
	for _, t := range c.functions {
		t.setCachedTypeKey("")
	}
	for _, t := range c.projections {
		t.setCachedTypeKey("")
	}
	for fn := range c.placeholderKeys {
		fn.setCachedTypeKey("")
	}
}

func reindexCache[T any](m map[string]*T, keyOf func(*T) string, order map[any]uint64) map[string]*T {
	out := make(map[string]*T, len(m))
	chosen := make(map[string]uint64, len(m))
	for _, value := range m {
		key := keyOf(value)
		ord, ok := order[any(value)]
		if !ok {
			ord = ^uint64(0)
		}
		if previous, exists := chosen[key]; exists && previous <= ord {
			continue
		}
		out[key] = value
		chosen[key] = ord
	}
	return out
}

func (c *Context) reindexCaches() {
	c.clearCachedKeys()

	oldNominals := c.nominals
	oldInfos := c.infos
	newNominals := make(map[string]*Nominal, len(oldNominals))
	keysByOld := make(map[*Nominal]string, len(oldNominals))
	chosen := make(map[string]uint64, len(oldNominals))
	for _, n := range oldNominals {
		key := Key(n)
		keysByOld[n] = key
		ord := c.orderOf(n)
		if prev, exists := chosen[key]; exists && prev <= ord {
			continue
		}
		newNominals[key] = n
		chosen[key] = ord
	}
	winnerByOld := make(map[*Nominal]*Nominal, len(oldNominals))
	for oldPtr, key := range keysByOld {
		winnerByOld[oldPtr] = newNominals[key]
	}
	for key, n := range newNominals {
		n.setCachedTypeKey(key)
	}
	c.nominals = newNominals
	c.canonicalNominals = make(map[*Nominal]struct{}, len(newNominals))
	for _, n := range newNominals {
		c.canonicalNominals[n] = struct{}{}
	}
	if len(oldInfos) > 0 {
		infos := make(map[*Nominal]NominalInfo, len(oldInfos))
		infoOrder := make(map[*Nominal]uint64, len(oldInfos))
		for oldOwner, info := range oldInfos {
			newOwner := oldOwner
			if winner, ok := winnerByOld[oldOwner]; ok {
				newOwner = winner
			}
			ord := c.orderOf(oldOwner)
			if _, exists := infos[newOwner]; exists && infoOrder[newOwner] <= ord {
				continue
			}
			infos[newOwner] = info
			infoOrder[newOwner] = ord
		}
		c.infos = infos
	} else if c.infos != nil {
		c.infos = make(map[*Nominal]NominalInfo)
	}
	c.rebuildDeclInfoIndex()

	c.tuples = reindexCache(c.tuples, func(t *Tuple) string { return Key(t) }, c.order)
	for key, t := range c.tuples {
		t.setCachedTypeKey(key)
	}
	c.arrays = reindexCache(c.arrays, func(t *Array) string { return Key(t) }, c.order)
	for key, t := range c.arrays {
		t.setCachedTypeKey(key)
	}
	c.arrayPatterns = reindexCache(c.arrayPatterns, func(t *ArrayPattern) string { return Key(t) }, c.order)
	for key, t := range c.arrayPatterns {
		t.setCachedTypeKey(key)
	}
	c.refs = reindexCache(c.refs, func(t *Ref) string { return Key(t) }, c.order)
	for key, t := range c.refs {
		t.setCachedTypeKey(key)
	}
	c.functions = reindexCache(c.functions, func(t *Function) string { return Key(t) }, c.order)
	for key, t := range c.functions {
		t.setCachedTypeKey(key)
	}
	c.projections = reindexCache(c.projections, func(t *Projection) string { return Key(t) }, c.order)
	for key, t := range c.projections {
		t.setCachedTypeKey(key)
	}
}

func (c *Context) internalizeSlice(in []Type, visiting map[Type]Type) []Type {
	if in == nil {
		return nil
	}
	out := make([]Type, len(in))
	for i, elem := range in {
		out[i] = c.internalize(elem, visiting)
	}
	return out
}

// internalize 将外部构造（或手工副本）的类型节点规范化到当前上下文：
// 已存在等价的驻留实例时复用规范指针；否则登记新的规范实例。
// 函数占位符保持其指针身份（便于回填），但只规范化其字段中的子类型。
func (c *Context) internalize(t Type, visiting map[Type]Type) Type {
	if t == nil {
		return nil
	}
	switch v := t.(type) {
	case Bool, Int, Float, Str, Unit, Never, MetaType, Self:
		return t
	case *Nominal:
		if v == nil {
			return t
		}
		if mapped, ok := visiting[t]; ok {
			return mapped
		}
		if v.variant {
			if _, canonical := c.canonicalNominals[v]; !canonical {
				// 结构副本的 cachedKey 可能来自修改前的原变体；按当前字段重算身份。
				v.setCachedTypeKey("")
			}
			rawKey := Key(v)
			if existing, ok := c.nominals[rawKey]; ok && Key(existing) == rawKey {
				visiting[t] = existing
				c.applyCopyInfoFrom(existing, v)
				return existing
			}
			n := &Nominal{PackagePath: v.PackagePath, Name: v.Name, variant: true}
			visiting[t] = n
			n.TypeArgs = c.internalizeSlice(v.TypeArgs, visiting)
			n.Underlying = c.internalize(v.Underlying, visiting)
			key := Key(n)
			if existing, ok := c.nominals[key]; ok && Key(existing) == key {
				visiting[t] = existing
				c.applyCopyInfoFrom(existing, v)
				return existing
			}
			n.setCachedTypeKey(key)
			c.nominals[key] = n
			c.canonicalNominals[n] = struct{}{}
			c.mark(n)
			c.applyCopyInfoFrom(n, v)
			return n
		}
		rawKey := Key(v)
		if existing, ok := c.nominals[rawKey]; ok && Key(existing) == rawKey {
			visiting[t] = existing
			c.mergeNominalUnderlying(existing, v, visiting)
			c.applyCopyInfoFrom(existing, v)
			return existing
		}
		n := &Nominal{PackagePath: v.PackagePath, Name: v.Name}
		visiting[t] = n
		n.TypeArgs = c.internalizeSlice(v.TypeArgs, visiting)
		key := Key(n)
		if existing, ok := c.nominals[key]; ok && Key(existing) == key {
			visiting[t] = existing
			c.mergeNominalUnderlying(existing, v, visiting)
			c.applyCopyInfoFrom(existing, v)
			return existing
		}
		n.setCachedTypeKey(key)
		c.nominals[key] = n
		c.canonicalNominals[n] = struct{}{}
		c.mark(n)
		c.mergeNominalUnderlying(n, v, visiting)
		c.applyCopyInfoFrom(n, v)
		return n
	case *Struct:
		if v == nil {
			return t
		}
		if mapped, ok := visiting[t]; ok {
			return mapped
		}
		ns := &Struct{PackagePath: v.PackagePath, Fields: make([]StructField, len(v.Fields))}
		visiting[t] = ns
		changed := false
		for i, field := range v.Fields {
			ns.Fields[i] = field
			fieldType := c.internalize(field.Type, visiting)
			ns.Fields[i].Type = fieldType
			if fieldType != field.Type {
				changed = true
			}
		}
		if !changed {
			return v
		}
		return ns
	case *Enum:
		if v == nil {
			return t
		}
		if mapped, ok := visiting[t]; ok {
			return mapped
		}
		ne := &Enum{PackagePath: v.PackagePath, Variants: make([]EnumVariant, len(v.Variants)), TagBits: v.TagBits}
		visiting[t] = ne
		changed := false
		for i, variant := range v.Variants {
			ne.Variants[i] = variant
			if variant.Type == nil {
				continue
			}
			variantType := c.internalize(variant.Type, visiting)
			ne.Variants[i].Type = variantType
			if variantType != variant.Type {
				changed = true
			}
		}
		if !changed {
			return v
		}
		return ne
	case *Tuple:
		if v == nil {
			return t
		}
		if mapped, ok := visiting[t]; ok {
			return mapped
		}
		rawKey := Key(v)
		if existing, ok := c.tuples[rawKey]; ok && Key(existing) == rawKey {
			visiting[t] = existing
			return existing
		}
		nt := &Tuple{}
		visiting[t] = nt
		nt.Elems = c.internalizeSlice(v.Elems, visiting)
		key := Key(nt)
		if existing, ok := c.tuples[key]; ok && Key(existing) == key {
			visiting[t] = existing
			return existing
		}
		nt.setCachedTypeKey(key)
		c.tuples[key] = nt
		c.mark(nt)
		return nt
	case *Array:
		if v == nil {
			return t
		}
		if mapped, ok := visiting[t]; ok {
			return mapped
		}
		rawKey := Key(v)
		if existing, ok := c.arrays[rawKey]; ok && Key(existing) == rawKey {
			visiting[t] = existing
			return existing
		}
		na := &Array{Length: v.Length}
		visiting[t] = na
		na.Elem = c.internalize(v.Elem, visiting)
		key := Key(na)
		if existing, ok := c.arrays[key]; ok && Key(existing) == key {
			visiting[t] = existing
			return existing
		}
		na.setCachedTypeKey(key)
		c.arrays[key] = na
		c.mark(na)
		return na
	case *ArrayPattern:
		if v == nil {
			return t
		}
		if mapped, ok := visiting[t]; ok {
			return mapped
		}
		rawKey := Key(v)
		if existing, ok := c.arrayPatterns[rawKey]; ok && Key(existing) == rawKey {
			visiting[t] = existing
			return existing
		}
		na := &ArrayPattern{LengthParam: v.LengthParam}
		visiting[t] = na
		na.LengthType = c.internalize(v.LengthType, visiting)
		na.Elem = c.internalize(v.Elem, visiting)
		key := Key(na)
		if existing, ok := c.arrayPatterns[key]; ok && Key(existing) == key {
			visiting[t] = existing
			return existing
		}
		na.setCachedTypeKey(key)
		c.arrayPatterns[key] = na
		c.mark(na)
		return na
	case *Ref:
		if v == nil {
			return t
		}
		if mapped, ok := visiting[t]; ok {
			return mapped
		}
		rawKey := Key(v)
		if existing, ok := c.refs[rawKey]; ok && Key(existing) == rawKey {
			visiting[t] = existing
			return existing
		}
		nr := &Ref{Mutable: v.Mutable}
		visiting[t] = nr
		nr.Elem = c.internalize(v.Elem, visiting)
		key := Key(nr)
		if existing, ok := c.refs[key]; ok && Key(existing) == key {
			visiting[t] = existing
			return existing
		}
		nr.setCachedTypeKey(key)
		c.refs[key] = nr
		c.mark(nr)
		return nr
	case *Function:
		if v == nil {
			return t
		}
		if _, isPlaceholder := c.placeholderKeys[v]; isPlaceholder {
			if mapped, ok := visiting[t]; ok {
				return mapped
			}
			visiting[t] = v
			v.Params = c.internalizeSlice(v.Params, visiting)
			v.Result = c.internalize(v.Result, visiting)
			return v
		}
		if mapped, ok := visiting[t]; ok {
			return mapped
		}
		rawKey := Key(v)
		if existing, ok := c.functions[rawKey]; ok && Key(existing) == rawKey {
			visiting[t] = existing
			return existing
		}
		nf := &Function{}
		visiting[t] = nf
		nf.Params = c.internalizeSlice(v.Params, visiting)
		nf.Result = c.internalize(v.Result, visiting)
		key := Key(nf)
		if existing, ok := c.functions[key]; ok && Key(existing) == key {
			visiting[t] = existing
			return existing
		}
		nf.setCachedTypeKey(key)
		c.functions[key] = nf
		c.mark(nf)
		return nf
	case *Projection:
		if v == nil {
			return t
		}
		key := Key(v)
		if existing, ok := c.projections[key]; ok && Key(existing) == key {
			return existing
		}
		p := &Projection{Trait: v.Trait, Name: v.Name}
		p.setCachedTypeKey(key)
		c.projections[key] = p
		c.mark(p)
		return p
	case *ConstArg:
		if v == nil {
			return t
		}
		if mapped, ok := visiting[t]; ok {
			return mapped
		}
		if v.ValueType == nil {
			return v
		}
		canonicalType := c.internalize(v.ValueType, visiting)
		if canonicalType == v.ValueType {
			return v
		}
		out := &ConstArg{Value: v.Value, ValueType: canonicalType}
		visiting[t] = out
		return out
	default:
		return t
	}
}

// mergeNominalUnderlying 在规范化外部/手工副本时保留名义类型的底层定义元数据：
// 新建规范实例会复制输入的 Underlying；命中已有实例时仅在其缺少 Underlying 时补齐，
// 不覆盖已有定义。Underlying 内部引用通过 visiting 映射到规范实例，避免丢失递归环。
func (c *Context) mergeNominalUnderlying(dst, src *Nominal, visiting map[Type]Type) {
	if dst == nil || src == nil || src.Underlying == nil || dst.Underlying != nil {
		return
	}
	dst.Underlying = c.internalize(src.Underlying, visiting)
}

// Canonical 返回类型在当前上下文中的规范驻留形式；nil、标量与非驻留聚合类型原样返回，
// 手工构造的驻留类型/递归图会按结构规范化并复用已有规范实例。
// 分析器后续构造手工类型节点后可用本方法接入上下文，避免产生脱离缓存的等价副本。
func (c *Context) Canonical(t Type) Type {
	c.ensure()
	c.syncPlaceholders()
	return c.internalize(t, make(map[Type]Type))
}

// Nominal 返回 key 对应的规范非泛型名义类型；不存在时创建占位定义。
func (c *Context) Nominal(key NominalKey) *Nominal {
	return c.nominalInstance(key, nil)
}

// GenericNominal 返回 key 与类型实参对应的规范泛型实例。
func (c *Context) GenericNominal(key NominalKey, args []Type) *Nominal {
	return c.nominalInstance(key, args)
}

func (c *Context) nominalInstance(key NominalKey, args []Type) *Nominal {
	c.ensure()
	c.syncPlaceholders()
	canonicalArgs := c.internalizeSlice(args, make(map[Type]Type))
	probe := &Nominal{
		PackagePath: key.PackagePath,
		Name:        key.Name,
		TypeArgs:    canonicalArgs,
	}
	internKey := Key(probe)
	if existing, ok := c.nominals[internKey]; ok {
		if Key(existing) == internKey {
			return existing
		}
		delete(c.nominals, internKey)
	}
	n := &Nominal{
		PackagePath: key.PackagePath,
		Name:        key.Name,
		TypeArgs:    append([]Type(nil), canonicalArgs...),
	}
	actualKey := Key(n)
	if existing, ok := c.nominals[actualKey]; ok && Key(existing) == actualKey {
		return existing
	}
	n.setCachedTypeKey(actualKey)
	c.nominals[actualKey] = n
	c.canonicalNominals[n] = struct{}{}
	c.mark(n)
	return n
}

// SetNominalUnderlying 为名义类型设置底层表示。若同一身份的规范实例已驻留，
// 则同步更新该规范实例与传入实例；否则将传入实例的规范副本登记为驻留实例，
// 避免后续 Context.Nominal/GenericNominal 返回缺少底层表示的副本。
//
// 变体名义类型（Substitute 生成）的键包含 Underlying；修改其底层类型会改变身份。
// 若新身份与上下文中已有变体冲突，则保持原值不变，避免破坏驻留映射唯一性。
// 传入非规范变体副本时先清除可能过期的 cachedKey，并在任何路径结束后把副本
// 的字段与 cachedKey 同步为规范实例，确保旧键重用后副本仍解析到同一变体。
func (c *Context) SetNominalUnderlying(n *Nominal, underlying Type) {
	if n == nil {
		return
	}
	c.ensure()
	c.syncPlaceholders()
	if n.variant {
		if _, canonical := c.canonicalNominals[n]; !canonical {
			// 结构副本可能携带旧身份的 cachedKey（或已修改字段），必须按当前字段重算身份。
			n.setCachedTypeKey("")
		}
	}
	canonical, _ := c.internalize(n, make(map[Type]Type)).(*Nominal)
	if canonical == nil {
		canonical = n
	}
	if !canonical.variant {
		canonical.Underlying = underlying
		if n != canonical {
			syncNominalState(n, canonical)
		}
		return
	}
	if canonical.Underlying == underlying {
		if n != canonical {
			syncNominalState(n, canonical)
		}
		return
	}
	oldUnderlying := canonical.Underlying
	oldKey := Key(canonical)
	canonical.Underlying = underlying
	canonical.setCachedTypeKey("")
	newKey := Key(canonical)
	if existing, ok := c.nominals[newKey]; ok && existing != nil && existing != canonical && Key(existing) == newKey {
		canonical.Underlying = oldUnderlying
		canonical.setCachedTypeKey(oldKey)
		if n != canonical {
			syncNominalState(n, canonical)
		}
		return
	}
	c.reindexCaches()
	if n != canonical {
		syncNominalState(n, canonical)
	}
}

type declInfoChoice struct {
	owner      *Nominal
	nonVariant bool
	key        string
	info       NominalInfo
}

func nominalDeclInfoKey(n *Nominal) string {
	if n == nil {
		return ""
	}
	probe := &Nominal{PackagePath: n.PackagePath, Name: n.Name, TypeArgs: n.TypeArgs}
	return Key(probe)
}

func declInfoChoiceFor(owner *Nominal, info NominalInfo) declInfoChoice {
	return declInfoChoice{
		owner:      owner,
		nonVariant: owner != nil && !owner.variant,
		key:        Key(owner),
		info:       info,
	}
}

func betterDeclInfoChoice(candidate, current declInfoChoice) bool {
	if current.owner == nil {
		return true
	}
	if candidate.nonVariant != current.nonVariant {
		return candidate.nonVariant
	}
	return candidate.key < current.key
}

func (c *Context) setNominalInfoRaw(n *Nominal, info NominalInfo) {
	if n == nil {
		return
	}
	c.ensure()
	c.infoVersion++
	if old, ok := c.infos[n]; ok && old != (NominalInfo{}) {
		c.removeDeclInfoOwner(n)
	}
	if info == (NominalInfo{}) {
		delete(c.infos, n)
		return
	}
	c.infos[n] = info
	key := nominalDeclInfoKey(n)
	owners := c.declInfoOwners[key]
	if owners == nil {
		owners = make(map[*Nominal]NominalInfo)
		c.declInfoOwners[key] = owners
	}
	owners[n] = info
	candidate := declInfoChoiceFor(n, info)
	current := c.declInfoBest[key]
	if betterDeclInfoChoice(candidate, current) {
		c.declInfoBest[key] = candidate
	}
}

func (c *Context) removeDeclInfoOwner(n *Nominal) {
	key := nominalDeclInfoKey(n)
	owners := c.declInfoOwners[key]
	if owners == nil {
		return
	}
	delete(owners, n)
	if len(owners) == 0 {
		delete(c.declInfoOwners, key)
		delete(c.declInfoBest, key)
		return
	}
	best := c.declInfoBest[key]
	if best.owner != n {
		return
	}
	best = declInfoChoice{}
	for owner, info := range owners {
		candidate := declInfoChoiceFor(owner, info)
		if betterDeclInfoChoice(candidate, best) {
			best = candidate
		}
	}
	if best.owner == nil {
		delete(c.declInfoBest, key)
	} else {
		c.declInfoBest[key] = best
	}
}

func (c *Context) rebuildDeclInfoIndex() {
	c.declInfoOwners = make(map[string]map[*Nominal]NominalInfo)
	c.declInfoBest = make(map[string]declInfoChoice)
	for n, info := range c.infos {
		if n == nil || info == (NominalInfo{}) {
			continue
		}
		key := nominalDeclInfoKey(n)
		owners := c.declInfoOwners[key]
		if owners == nil {
			owners = make(map[*Nominal]NominalInfo)
			c.declInfoOwners[key] = owners
		}
		owners[n] = info
		candidate := declInfoChoiceFor(n, info)
		if betterDeclInfoChoice(candidate, c.declInfoBest[key]) {
			c.declInfoBest[key] = candidate
		}
	}
}

func (c *Context) applyCopyInfoFrom(dst, src *Nominal) {
	if dst == nil {
		return
	}
	if c.infos[dst] != (NominalInfo{}) {
		return
	}
	if info := c.nominalInfoForCopy(src); info != (NominalInfo{}) {
		c.setNominalInfoRaw(dst, info)
	}
}

// nominalInfoForCopy 在规范化结构副本时安全读取元数据：优先命中当前身份，
// 再回退到同一声明（同名同实参）的规范名义类型索引，避免副本缺少 infos 条目时丢属性。
func (c *Context) nominalInfoForCopy(n *Nominal) NominalInfo {
	if n == nil {
		return NominalInfo{}
	}
	if info := c.infos[n]; info != (NominalInfo{}) {
		return info
	}
	key := computeKey(n)
	if canonical, ok := c.nominals[key]; ok && canonical != nil && Key(canonical) == key {
		if info := c.infos[canonical]; info != (NominalInfo{}) {
			return info
		}
	}
	if choice, ok := c.declInfoBest[nominalDeclInfoKey(n)]; ok {
		return choice.info
	}
	return NominalInfo{}
}

// syncNominalState 把非规范副本同步到规范名义实例的身份、底层与缓存键。
// 仅在副本指针与规范实例不同且调用方持有可写副本时使用；规范实例本身不换指针。
func syncNominalState(dst, src *Nominal) {
	if dst == nil || src == nil || dst == src {
		return
	}
	dst.PackagePath = src.PackagePath
	dst.Name = src.Name
	dst.TypeArgs = src.TypeArgs
	dst.Underlying = src.Underlying
	dst.variant = src.variant
	dst.cachedKey = src.cachedKey
}

// NominalInfo 查询名义类型的语义属性。规范实例按指针直接命中；手工副本回退到
// 规范键查找，保证结构等价副本仍能读取规范实例的属性。若函数占位符字段被直接
// 修改而尚未触发下一次驻留同步，规范键索引可能暂时过期；此时按当前结构只读扫描
// 已驻留名义类型以匹配等价实例。
// 查询是只读的：不调用 syncPlaceholders，也不写入任何缓存键或驻留索引，
// 因此可在只读程序上并发调用。需要回填函数占位符时应优先使用 FillFunctionPlaceholder。
func (c *Context) NominalInfo(n *Nominal) NominalInfo {
	if n == nil {
		return NominalInfo{}
	}
	if _, ok := c.canonicalNominals[n]; ok {
		return c.infos[n]
	}
	// 非规范副本的 cachedKey 可能来自修改前的旧身份，必须按当前字段重新计算。
	key := computeKey(n)
	if canonical, ok := c.nominals[key]; ok && canonical != nil && computeKey(canonical) == key {
		return c.infos[canonical]
	}
	for _, canonical := range c.nominals {
		if canonical == nil || computeKey(canonical) != key {
			continue
		}
		return c.infos[canonical]
	}
	return NominalInfo{}
}

func (c *Context) SetNominalInfo(n *Nominal, info NominalInfo) {
	if n == nil {
		return
	}
	c.ensure()
	c.syncPlaceholders()
	canonical, _ := c.internalize(n, make(map[Type]Type)).(*Nominal)
	if canonical == nil {
		canonical = n
		key := Key(n)
		if existing, ok := c.nominals[key]; ok {
			canonical = existing
		} else {
			n.setCachedTypeKey(key)
			c.nominals[key] = n
			c.mark(n)
		}
	}
	c.canonicalNominals[canonical] = struct{}{}
	c.setNominalInfoRaw(canonical, info)
}

// InfoVersion 返回名义类型元数据（含 Copy marker）的单调修改版本号，
// 供分析器缓存键判断查询期间状态是否发生变化。
func (c *Context) InfoVersion() uint64 {
	if c == nil {
		return 0
	}
	return c.infoVersion
}

func (c *Context) IsMustUse(t Type) bool {
	n, ok := t.(*Nominal)
	return ok && c.NominalInfo(n).MustUse
}

func (c *Context) IsReprC(t Type) bool {
	n, ok := t.(*Nominal)
	return ok && c.NominalInfo(n).ReprC
}

func (c *Context) IsOpaque(t Type) bool {
	n, ok := t.(*Nominal)
	return ok && c.NominalInfo(n).Opaque
}

func (c *Context) Tuple(elems []Type) *Tuple {
	c.ensure()
	c.syncPlaceholders()
	canonicalElems := c.internalizeSlice(elems, make(map[Type]Type))
	key := Key(&Tuple{Elems: canonicalElems})
	if existing, ok := c.tuples[key]; ok {
		if Key(existing) == key {
			return existing
		}
		delete(c.tuples, key)
	}
	t := &Tuple{Elems: canonicalElems}
	t.setCachedTypeKey(key)
	c.tuples[key] = t
	c.mark(t)
	return t
}

func (c *Context) Array(length uint64, elem Type) *Array {
	c.ensure()
	c.syncPlaceholders()
	canonicalElem := c.internalize(elem, make(map[Type]Type))
	key := Key(&Array{Length: length, Elem: canonicalElem})
	if existing, ok := c.arrays[key]; ok {
		if Key(existing) == key {
			return existing
		}
		delete(c.arrays, key)
	}
	t := &Array{Length: length, Elem: canonicalElem}
	t.setCachedTypeKey(key)
	c.arrays[key] = t
	c.mark(t)
	return t
}

// ArrayPattern 返回泛型 impl 目标模式中长度由 const 泛型参数决定的规范数组类型。
func (c *Context) ArrayPattern(lengthParam string, lengthType, elem Type) *ArrayPattern {
	c.ensure()
	c.syncPlaceholders()
	visiting := make(map[Type]Type)
	canonicalLengthType := c.internalize(lengthType, visiting)
	canonicalElem := c.internalize(elem, visiting)
	key := Key(&ArrayPattern{LengthParam: lengthParam, LengthType: canonicalLengthType, Elem: canonicalElem})
	if existing, ok := c.arrayPatterns[key]; ok {
		if Key(existing) == key {
			return existing
		}
		delete(c.arrayPatterns, key)
	}
	t := &ArrayPattern{LengthParam: lengthParam, LengthType: canonicalLengthType, Elem: canonicalElem}
	t.setCachedTypeKey(key)
	c.arrayPatterns[key] = t
	c.mark(t)
	return t
}

func (c *Context) Ref(elem Type, mutable bool) *Ref {
	c.ensure()
	c.syncPlaceholders()
	canonicalElem := c.internalize(elem, make(map[Type]Type))
	key := Key(&Ref{Elem: canonicalElem, Mutable: mutable})
	if existing, ok := c.refs[key]; ok {
		if Key(existing) == key {
			return existing
		}
		delete(c.refs, key)
	}
	t := &Ref{Elem: canonicalElem, Mutable: mutable}
	t.setCachedTypeKey(key)
	c.refs[key] = t
	c.mark(t)
	return t
}

func (c *Context) Function(params []Type, result Type) *Function {
	c.ensure()
	c.syncPlaceholders()
	visiting := make(map[Type]Type)
	canonicalParams := c.internalizeSlice(params, visiting)
	canonicalResult := c.internalize(result, visiting)
	key := Key(&Function{Params: canonicalParams, Result: canonicalResult})
	if existing, ok := c.functions[key]; ok {
		if Key(existing) == key {
			return existing
		}
		delete(c.functions, key)
	}
	t := &Function{Params: canonicalParams, Result: canonicalResult}
	t.setCachedTypeKey(key)
	c.functions[key] = t
	c.mark(t)
	return t
}

// NewFunctionPlaceholder 创建未驻留的函数类型占位符，仅供递归函数类型别名在解析期间回填。
// 占位符会被上下文追踪，字段回填后下一次驻留操作会自动重建受影响的缓存键。
// 调用方应优先使用 FillFunctionPlaceholder 回填参数与结果；直接写入 Params/Result
// 仅保证只读查询（含 NominalInfo）能看到新结构，驻留缓存直到下一次驻留操作才重建。
func (c *Context) NewFunctionPlaceholder() *Function {
	c.ensure()
	c.syncPlaceholders()
	fn := &Function{}
	c.placeholderKeys[fn] = Key(fn)
	return fn
}

// FillFunctionPlaceholder 安全回填函数类型占位符：规范化实参类型并立即同步上下文缓存。
// 分析器后续应使用本方法替代直接赋值 fn.Params/fn.Result，以保持驻留缓存与占位符键一致。
func (c *Context) FillFunctionPlaceholder(fn *Function, params []Type, result Type) {
	if fn == nil {
		return
	}
	c.ensure()
	c.syncPlaceholders()
	if _, ok := c.placeholderKeys[fn]; !ok {
		c.placeholderKeys[fn] = Key(fn)
	}
	visiting := make(map[Type]Type)
	fn.Params = c.internalizeSlice(params, visiting)
	fn.Result = c.internalize(result, visiting)
	c.syncPlaceholders()
}

func (c *Context) Projection(trait, name string) *Projection {
	c.ensure()
	c.syncPlaceholders()
	key := Key(&Projection{Trait: trait, Name: name})
	if existing, ok := c.projections[key]; ok {
		if Key(existing) == key {
			return existing
		}
		delete(c.projections, key)
	}
	t := &Projection{Trait: trait, Name: name}
	t.setCachedTypeKey(key)
	c.projections[key] = t
	c.mark(t)
	return t
}

func (c *Context) NewStruct(packagePath string, fields []StructField) *Struct {
	return &Struct{PackagePath: packagePath, Fields: append([]StructField(nil), fields...)}
}

func (c *Context) NewEnum(packagePath string, variants []EnumVariant, tagBits uint32) *Enum {
	return &Enum{PackagePath: packagePath, Variants: append([]EnumVariant(nil), variants...), TagBits: tagBits}
}
