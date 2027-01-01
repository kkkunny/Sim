package types

// HasZero 报告类型是否具有零值。暂无零值类型将在后续特性中加入。
func HasZero(t Type) bool {
	if isNilType(t) {
		return false
	}
	result := true
	Walk(t, WalkVisitor{
		Visit: func(node WalkNode) WalkAction {
			switch t := node.Type.(type) {
			case Bool, Int, Float, Str:
				return WalkSkipChildren
			case *Nominal:
				if t == nil || t.Underlying == nil {
					result = false
					return WalkStop
				}
				return WalkContinue
			case *Array:
				if t == nil {
					result = false
					return WalkStop
				}
				if t.Length == 0 {
					return WalkSkipChildren
				}
				return WalkContinue
			case *Tuple:
				if t == nil {
					result = false
					return WalkStop
				}
				return WalkContinue
			case *Struct:
				if t == nil {
					result = false
					return WalkStop
				}
				return WalkContinue
			case *Enum:
				if t == nil || len(t.Variants) == 0 {
					result = false
					return WalkStop
				}
				if t.Variants[0].Type == nil {
					return WalkSkipChildren
				}
				return WalkContinue
			case *Ref:
				result = false
				return WalkStop
			case *Function:
				if t == nil {
					result = false
					return WalkStop
				}
				if t.Result == nil || Equal(t.Result, UnitType) {
					return WalkSkipChildren
				}
				return WalkContinue
			default:
				result = false
				return WalkStop
			}
		},
		Edge: func(parent Type, child TypeChild) bool {
			switch parent.(type) {
			case *Nominal:
				return child.Edge == EdgeNominalUnderlying
			case *Array:
				return child.Edge == EdgeArrayElem
			case *Tuple:
				return child.Edge == EdgeTupleElem
			case *Struct:
				return child.Edge == EdgeStructField
			case *Enum:
				return child.Edge == EdgeEnumVariant && child.Index == 0
			case *Function:
				return child.Edge == EdgeFunctionResult
			default:
				return false
			}
		},
	})
	return result
}

// IsCopy 报告类型在上下文语义下是否具有 Copy 语义。
func (c *Context) IsCopy(t Type) bool {
	if isNilType(t) {
		return false
	}
	result := true
	Walk(t, WalkVisitor{
		Visit: func(node WalkNode) WalkAction {
			switch t := node.Type.(type) {
			case Bool, Int, Float, Unit, MetaType:
				return WalkSkipChildren
			case Str, Never, Self:
				result = false
				return WalkStop
			case *Ref:
				if t == nil || t.Mutable {
					result = false
					return WalkStop
				}
				return WalkSkipChildren
			case *Tuple:
				if t == nil {
					result = false
					return WalkStop
				}
				return WalkContinue
			case *Array:
				if t == nil {
					result = false
					return WalkStop
				}
				return WalkContinue
			case *Nominal:
				if t == nil {
					result = false
					return WalkStop
				}
				info := c.NominalInfo(t)
				if info.Opaque || info.Copy {
					return WalkSkipChildren
				}
				if info.CopyIfArgs {
					if len(t.TypeArgs) == 0 {
						result = false
						return WalkStop
					}
					return WalkContinue
				}
				result = false
				return WalkStop
			default:
				result = false
				return WalkStop
			}
		},
		Edge: func(parent Type, child TypeChild) bool {
			switch parent.(type) {
			case *Tuple:
				return child.Edge == EdgeTupleElem
			case *Array:
				return child.Edge == EdgeArrayElem
			case *Nominal:
				return child.Edge == EdgeNominalArg
			default:
				return false
			}
		},
		OnCycle: func(WalkNode) WalkAction {
			result = false
			return WalkStop
		},
	})
	return result
}
