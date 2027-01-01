package types

// TypeEdge 标识复合类型节点到其子类型字段的边。每个常量是一个位，可组合成边掩码。
type TypeEdge uint32

const (
	EdgeNominalArg TypeEdge = 1 << iota
	EdgeNominalUnderlying
	EdgeTupleElem
	EdgeArrayElem
	EdgeArrayPatternLengthType
	EdgeArrayPatternElem
	EdgeStructField
	EdgeEnumVariant
	EdgeRefElem
	EdgePtrElem
	EdgeFunctionParam
	EdgeFunctionResult
	EdgeConstArgValueType
)

// StructuralEdges 是同构类型替换/模式遍历使用的默认字段集合：只包含名义类型的
// 类型实参和复合类型的结构子节点，不穿过名义底层类型、struct/enum 字段、指针或
// const 实参类型。
const StructuralEdges TypeEdge = EdgeNominalArg |
	EdgeTupleElem |
	EdgeArrayElem |
	EdgeArrayPatternElem |
	EdgeRefElem |
	EdgeFunctionParam |
	EdgeFunctionResult

// AllEdges 包含类型节点的全部子类型字段。
const AllEdges TypeEdge = StructuralEdges |
	EdgeNominalUnderlying |
	EdgeArrayPatternLengthType |
	EdgeStructField |
	EdgeEnumVariant |
	EdgePtrElem |
	EdgeConstArgValueType

// Has 报告边掩码是否允许 edge。零值掩码表示不限制边。
func (e TypeEdge) Has(edge TypeEdge) bool {
	return e == 0 || e&edge != 0
}

// TypeChild 描述父类型节点的一个直接子类型字段。
type TypeChild struct {
	Edge  TypeEdge
	Index int
	Type  Type
}

// VisitChildren 按声明字段顺序枚举 t 的所有直接子类型；返回 false 可提前终止枚举。
// nil 与 typed-nil 子类型会被跳过。该函数不递归、不分配。
func VisitChildren(t Type, visit func(TypeChild) bool) {
	if visit == nil || isNilType(t) {
		return
	}
	emit := func(edge TypeEdge, index int, child Type) bool {
		if isNilType(child) {
			return true
		}
		return visit(TypeChild{Edge: edge, Index: index, Type: child})
	}
	switch t := t.(type) {
	case *Nominal:
		for i, arg := range t.TypeArgs {
			if !emit(EdgeNominalArg, i, arg) {
				return
			}
		}
		emit(EdgeNominalUnderlying, 0, t.Underlying)
	case *Tuple:
		for i, elem := range t.Elems {
			if !emit(EdgeTupleElem, i, elem) {
				return
			}
		}
	case *Array:
		emit(EdgeArrayElem, 0, t.Elem)
	case *ArrayPattern:
		if !emit(EdgeArrayPatternLengthType, 0, t.LengthType) {
			return
		}
		emit(EdgeArrayPatternElem, 0, t.Elem)
	case *Struct:
		for i, field := range t.Fields {
			if !emit(EdgeStructField, i, field.Type) {
				return
			}
		}
	case *Enum:
		for i, variant := range t.Variants {
			if !emit(EdgeEnumVariant, i, variant.Type) {
				return
			}
		}
	case *Ref:
		emit(EdgeRefElem, 0, t.Elem)
	case *Ptr:
		emit(EdgePtrElem, 0, t.Elem)
	case *Function:
		for i, param := range t.Params {
			if !emit(EdgeFunctionParam, i, param) {
				return
			}
		}
		emit(EdgeFunctionResult, 0, t.Result)
	case *ConstArg:
		emit(EdgeConstArgValueType, 0, t.ValueType)
	}
}

// WalkNode 是 Walk 访问到的一个类型节点及其父边信息。
type WalkNode struct {
	Type   Type
	Parent Type
	Edge   TypeEdge
	Index  int
}

// WalkAction 控制 Walk 在访问节点后的遍历行为。
type WalkAction uint8

const (
	WalkContinue WalkAction = iota
	WalkSkipChildren
	WalkStop
)

// WalkVisitor 控制类型图遍历的钩子。所有回调均为可选。
//
// Visit 在节点首次进入时前序调用；Leave 在节点子树遍历完成后调用；OnCycle 在
// 遇到当前遍历路径上的回边时调用（默认直接跳过该边）。Edges 为零时遍历全部字段。
type WalkVisitor struct {
	Edges   TypeEdge
	Visit   func(WalkNode) WalkAction
	Leave   func(WalkNode)
	OnCycle func(WalkNode) WalkAction
	Edge    func(parent Type, child TypeChild) bool
}

// Walk 按声明字段顺序深度优先遍历从 t 可达的类型图。每个可达节点只访问一次：
// 已完成的节点不会因共享 DAG 的另一条路径重复展开；当前活动路径上的回边调用
// OnCycle（默认直接跳过该边）。返回值在遍历被 WalkStop 提前终止时为 false，否则为 true。
func Walk(t Type, visitor WalkVisitor) bool {
	if isNilType(t) {
		return true
	}
	w := typeWalker{visitor: visitor}
	return w.walk(WalkNode{Type: t})
}

type typeWalker struct {
	visitor WalkVisitor
	state   map[Type]uint8 // 1 active, 2 completed
}

func (w *typeWalker) walk(node WalkNode) bool {
	t := node.Type
	if isNilType(t) {
		return true
	}
	if w.state != nil {
		switch w.state[t] {
		case 2:
			return true
		case 1:
			if w.visitor.OnCycle != nil && w.visitor.OnCycle(node) == WalkStop {
				return false
			}
			return true
		}
	}
	if w.state == nil && !hasTypeChildren(t) {
		// 标量根节点走零分配快速路径。
		action := WalkContinue
		if w.visitor.Visit != nil {
			action = w.visitor.Visit(node)
		}
		if action == WalkStop {
			return false
		}
		if w.visitor.Leave != nil {
			w.visitor.Leave(node)
		}
		return true
	}
	if w.state == nil {
		w.state = make(map[Type]uint8)
	}
	w.state[t] = 1
	action := WalkContinue
	if w.visitor.Visit != nil {
		action = w.visitor.Visit(node)
	}
	if action == WalkStop {
		delete(w.state, t)
		return false
	}
	if action == WalkSkipChildren || !hasTypeChildren(t) {
		w.state[t] = 2
		if w.visitor.Leave != nil {
			w.visitor.Leave(node)
		}
		return true
	}
	stopped := false
	VisitChildren(t, func(child TypeChild) bool {
		if !w.visitor.Edges.Has(child.Edge) {
			return true
		}
		if w.visitor.Edge != nil && !w.visitor.Edge(t, child) {
			return true
		}
		if !w.walk(WalkNode{Type: child.Type, Parent: t, Edge: child.Edge, Index: child.Index}) {
			stopped = true
			return false
		}
		return true
	})
	if stopped {
		delete(w.state, t)
		return false
	}
	w.state[t] = 2
	if w.visitor.Leave != nil {
		w.visitor.Leave(node)
	}
	return true
}

// ContainsType 报告 t 的可达类型节点（按 edges 限制字段）中是否存在满足 pred 的节点。
func ContainsType(t Type, edges TypeEdge, pred func(Type) bool) bool {
	if pred == nil || isNilType(t) {
		return false
	}
	found := false
	Walk(t, WalkVisitor{
		Edges: edges,
		Visit: func(node WalkNode) WalkAction {
			if pred(node.Type) {
				found = true
				return WalkStop
			}
			return WalkContinue
		},
	})
	return found
}

func hasTypeChildren(t Type) bool {
	switch t := t.(type) {
	case *Nominal:
		if t == nil {
			return false
		}
		return len(t.TypeArgs) > 0 || !isNilType(t.Underlying)
	case *Tuple:
		return t != nil && len(t.Elems) > 0
	case *Array:
		return t != nil && !isNilType(t.Elem)
	case *ArrayPattern:
		return t != nil && (!isNilType(t.LengthType) || !isNilType(t.Elem))
	case *Struct:
		if t == nil {
			return false
		}
		for _, field := range t.Fields {
			if !isNilType(field.Type) {
				return true
			}
		}
		return false
	case *Enum:
		if t == nil {
			return false
		}
		for _, variant := range t.Variants {
			if !isNilType(variant.Type) {
				return true
			}
		}
		return false
	case *Ref:
		return t != nil && !isNilType(t.Elem)
	case *Ptr:
		return t != nil && !isNilType(t.Elem)
	case *Function:
		return t != nil && (len(t.Params) > 0 || !isNilType(t.Result))
	case *ConstArg:
		return t != nil && !isNilType(t.ValueType)
	default:
		return false
	}
}

func isNilType(t Type) bool {
	if t == nil {
		return true
	}
	switch t := t.(type) {
	case Bool, Int, Float, Str, Unit, Never, MetaType, Self:
		return false
	case *Nominal:
		return t == nil
	case *Tuple:
		return t == nil
	case *Array:
		return t == nil
	case *ArrayPattern:
		return t == nil
	case *Struct:
		return t == nil
	case *Enum:
		return t == nil
	case *Ref:
		return t == nil
	case *Ptr:
		return t == nil
	case *Projection:
		return t == nil
	case *Function:
		return t == nil
	case *ConstArg:
		return t == nil
	default:
		return false
	}
}
