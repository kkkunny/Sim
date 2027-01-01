package lir

import (
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/symbol"
	"github.com/kkkunny/Sim/compiler/types"
)

type ConstKind uint8

const (
	ConstInt ConstKind = iota + 1
	ConstBool
	ConstFloat
	ConstStr
	ConstNull
	ConstArray
	ConstTuple
	ConstStruct
	ConstEnum
	// ConstZero 表示由 LLVM zeroinitializer 构造的全零值；lowering 仅在零字节
	// 初始化与逐字段构造语义等价时生成（不含函数值、字符串、枚举等非零表示）。
	ConstZero
)

type ConstValue struct {
	Kind         ConstKind
	Int          uint64
	Bool         bool
	Float        float64
	Str          string
	Elems        []ConstValue
	VariantIndex int
}

type OperandKind uint8

const (
	OperandConst OperandKind = iota + 1
	OperandPlace
	OperandFunction
)

type Operand struct {
	Kind     OperandKind
	Type     types.Type
	Const    ConstValue
	Place    Place
	Function symbol.Key
}

func ConstOperand(v ConstValue, typ types.Type) Operand {
	return Operand{Kind: OperandConst, Type: typ, Const: v}
}

func PlaceOperand(place Place, typ types.Type) Operand {
	return Operand{Kind: OperandPlace, Type: typ, Place: place}
}

func FunctionOperand(key symbol.Key, typ *types.Function) Operand {
	return Operand{Kind: OperandFunction, Type: typ, Function: key}
}

type BinaryOp uint8

const (
	Add BinaryOp = iota + 1
	Sub
	Mul
	Div
	Rem
	Eq
	Ne
	Lt
	Le
	Gt
	Ge
	BitAnd
	BitOr
	BitXor
	Shl
	Shr
)

type UnaryOp uint8

const (
	Neg UnaryOp = iota + 1
	Pos
	Not
	IsNull
)

type AggregateKind uint8

const (
	AggregateStruct AggregateKind = iota + 1
	AggregateTuple
	AggregateArray
)

type Rvalue interface {
	rvalueNode()
	Position() reader.Position
}

type Use struct {
	Pos   reader.Position
	Value Operand
}

func (*Use) rvalueNode()                 {}
func (r *Use) Position() reader.Position { return r.Pos }

type Binary struct {
	Pos         reader.Position
	Op          BinaryOp
	Left, Right Operand
	Type        types.Type
	OperandType types.Type
}

func (*Binary) rvalueNode()                 {}
func (r *Binary) Position() reader.Position { return r.Pos }

type Unary struct {
	Pos     reader.Position
	Op      UnaryOp
	Operand Operand
	Type    types.Type
}

func (*Unary) rvalueNode()                 {}
func (r *Unary) Position() reader.Position { return r.Pos }

type Cast struct {
	Pos        reader.Position
	Value      Operand
	SourceType types.Type
	Type       types.Type
}

func (*Cast) rvalueNode()                 {}
func (r *Cast) Position() reader.Position { return r.Pos }

type Aggregate struct {
	Pos   reader.Position
	Kind  AggregateKind
	Type  types.Type
	Elems []Operand
}

func (*Aggregate) rvalueNode()                 {}
func (r *Aggregate) Position() reader.Position { return r.Pos }

type EnumConstruct struct {
	Pos          reader.Position
	Type         types.Type
	VariantIndex int
	Payload      *Operand
}

func (*EnumConstruct) rvalueNode()                 {}
func (r *EnumConstruct) Position() reader.Position { return r.Pos }

type Borrow struct {
	Pos   reader.Position
	Place Place
	Type  types.Type
}

func (*Borrow) rvalueNode()                 {}
func (r *Borrow) Position() reader.Position { return r.Pos }

// String/数值格式化内建 rvalue 与 analyze/stdlib_intrinsics.go 中的固定内建名集合对应；
// 目前集中在此处声明并由 lower.Intrinsic 显式构造，后续可抽成声明式登记表统一维护。
type StringEqual struct {
	Pos   reader.Position
	Left  Operand
	Right Operand
}

func (*StringEqual) rvalueNode()                 {}
func (r *StringEqual) Position() reader.Position { return r.Pos }

type StringLen struct {
	Pos   reader.Position
	Value Operand
}

func (*StringLen) rvalueNode()                 {}
func (r *StringLen) Position() reader.Position { return r.Pos }

type StringClone struct {
	Pos   reader.Position
	Value Operand
}

func (*StringClone) rvalueNode()                 {}
func (r *StringClone) Position() reader.Position { return r.Pos }

type StringConcat struct {
	Pos         reader.Position
	Left, Right Operand
}

func (*StringConcat) rvalueNode()                 {}
func (r *StringConcat) Position() reader.Position { return r.Pos }

type StringCompare struct {
	Pos         reader.Position
	Left, Right Operand
}

func (*StringCompare) rvalueNode()                 {}
func (r *StringCompare) Position() reader.Position { return r.Pos }

type StringByte struct {
	Pos   reader.Position
	Value Operand
	Index Operand
}

func (*StringByte) rvalueNode()                 {}
func (r *StringByte) Position() reader.Position { return r.Pos }

type StringFromByte struct {
	Pos   reader.Position
	Value Operand
}

func (*StringFromByte) rvalueNode()                 {}
func (r *StringFromByte) Position() reader.Position { return r.Pos }

type IntToStr struct {
	Pos    reader.Position
	Value  Operand
	Signed bool
}

func (*IntToStr) rvalueNode()                 {}
func (r *IntToStr) Position() reader.Position { return r.Pos }

type FloatToStr struct {
	Pos   reader.Position
	Value Operand
}

func (*FloatToStr) rvalueNode()                 {}
func (r *FloatToStr) Position() reader.Position { return r.Pos }

type AddrOf struct {
	Pos   reader.Position
	Place Place
	Type  types.Type
}

func (*AddrOf) rvalueNode()                 {}
func (r *AddrOf) Position() reader.Position { return r.Pos }

type FnAddr struct {
	Pos    reader.Position
	Target symbol.Key
	Type   types.Type
}

func (*FnAddr) rvalueNode()                 {}
func (r *FnAddr) Position() reader.Position { return r.Pos }

type ClosureValue struct {
	Pos    reader.Position
	Target symbol.Key
	Env    Operand
	Type   *types.Function
}

func (*ClosureValue) rvalueNode()                 {}
func (r *ClosureValue) Position() reader.Position { return r.Pos }

type HeapAlloc struct {
	Pos      reader.Position
	Value    Operand
	ElemType types.Type
	Type     types.Type
}

func (*HeapAlloc) rvalueNode()                 {}
func (r *HeapAlloc) Position() reader.Position { return r.Pos }

type Inst interface {
	instNode()
	Position() reader.Position
}

type Assign struct {
	Pos   reader.Position
	Dest  Place
	Value Rvalue
}

func (*Assign) instNode()                   {}
func (i *Assign) Position() reader.Position { return i.Pos }

type Call struct {
	Pos    reader.Position
	Callee symbol.Key
	Args   []Operand
	Dest   *Place
	Result types.Type
}

func (*Call) instNode()                   {}
func (i *Call) Position() reader.Position { return i.Pos }

type CallIndirect struct {
	Pos        reader.Position
	Callee     Operand
	CalleeType *types.Function
	Args       []Operand
	Dest       *Place
	Result     types.Type
}

func (*CallIndirect) instNode()                   {}
func (i *CallIndirect) Position() reader.Position { return i.Pos }

// CallRaw 通过原始函数指针直接调用（无 env-first 调整），用于内部 drop glue 等。
type CallRaw struct {
	Pos    reader.Position
	Callee Operand
	Args   []Operand
	Dest   *Place
	Result types.Type
}

func (*CallRaw) instNode()                   {}
func (i *CallRaw) Position() reader.Position { return i.Pos }

type HeapFree struct {
	Pos     reader.Position
	Pointer Operand
}

func (*HeapFree) instNode()                   {}
func (i *HeapFree) Position() reader.Position { return i.Pos }

// StringDrop 释放 place 中拥有的堆分配字符串存储。
// 静态字面量与 C ABI 只读视图的 owned 标志为 0，不会调用 free。
type StringDrop struct {
	Pos   reader.Position
	Place Place
}

func (*StringDrop) instNode()                   {}
func (i *StringDrop) Position() reader.Position { return i.Pos }

type Terminator interface {
	termNode()
	Position() reader.Position
}

type Goto struct {
	Pos    reader.Position
	Target BlockID
}

func (*Goto) termNode()                   {}
func (t *Goto) Position() reader.Position { return t.Pos }

type Branch struct {
	Pos  reader.Position
	Cond Operand
	Then BlockID
	Else BlockID
}

func (*Branch) termNode()                   {}
func (t *Branch) Position() reader.Position { return t.Pos }

type Return struct {
	Pos   reader.Position
	Value *Operand
}

func (*Return) termNode()                   {}
func (t *Return) Position() reader.Position { return t.Pos }

type Trap struct {
	Pos reader.Position
}

func (*Trap) termNode()                   {}
func (t *Trap) Position() reader.Position { return t.Pos }

type Unreachable struct {
	Pos reader.Position
}

func (*Unreachable) termNode()                   {}
func (t *Unreachable) Position() reader.Position { return t.Pos }
