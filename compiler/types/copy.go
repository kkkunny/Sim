package types

// IsCopy 报告类型是否具有 Copy 语义。
//
// 标量、unit、()、共享引用、元素全为 Copy 的元组/数组是内建 Copy；标准库预导入的
// Ordering 以及负载全为 Copy 的 Option/Result 由标准库提供 Copy 实现。用户声明的
// 名义类型（struct/enum/新类型）只有在语义分析验证了显式 `impl Copy` 后才会置位
// Nominal.Copy，因此这里不会替它们隐式推导。
func IsCopy(t Type) bool {
	switch t := t.(type) {
	case Bool, Int, Float, Unit:
		return true
	case Str, Never, Self:
		return false
	case *Ref:
		return t != nil && !t.Mutable
	case *Tuple:
		if t == nil {
			return false
		}
		for _, elem := range t.Elems {
			if !IsCopy(elem) {
				return false
			}
		}
		return true
	case *Array:
		if t == nil {
			return false
		}
		return IsCopy(t.Elem)
	case *Nominal:
		if t == nil {
			return false
		}
		// @opaque 外部句柄按指针宽度值传递，内建 Copy 语义。
		if t.Opaque {
			return true
		}
		if t.Copy {
			return true
		}
		if t == preludeOrdering {
			return true
		}
		if t.GenericKey == preludeGenericKey("Option") || t.GenericKey == preludeGenericKey("Result") {
			for _, arg := range t.TypeArgs {
				if !IsCopy(arg) {
					return false
				}
			}
			return true
		}
		return false
	default:
		return false
	}
}
