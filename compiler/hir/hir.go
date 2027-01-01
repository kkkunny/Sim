package hir

import (
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/types"
)

// Program 是可供后端生成的完整程序，包含按依赖顺序排列的全部包
type Program struct {
	Packages []*Package
	Main     *Function
	Types    *types.Context
	Symbols  *SymbolTable
}

type Package struct {
	Path            string
	Functions       []*Function
	HiddenFunctions []*Function
	Consts          []*Const
	Globals         []*Global
	Types           []*TypeDecl
	Traits          []*Trait
	Impls           []*TraitImpl
	Methods         []*Method
}

type TypeDecl struct {
	Name        string
	PackagePath string
	NamePos     reader.Position
	Pos         reader.Position
	Pub         bool
	Aliased     bool
	ReprC       bool
	Opaque      bool
	Type        types.Type
	Underlying  types.Type
}

func (d *TypeDecl) Key() SymbolKey {
	return SymbolKey{PackagePath: d.PackagePath, Name: d.Name}
}

type Trait struct {
	Name        string
	NamePos     reader.Position
	Pos         reader.Position
	Pub         bool
	PackagePath string
	// Builtin 标记由编译器内建声明的标准库 trait（Copy/Drop/运算符等），
	// 用于区分用户在同一包中声明的同名 trait。
	Builtin bool
	// TypeArgs 是泛型 trait 实例化实参的规范键；GenericArgs 保留具体类型实参。
	TypeArgs    string
	GenericArgs []types.Type
	Supertraits []TraitKey
	Where       []TraitConstraint
	Methods     []*TraitMethod
	AssocTypes  []*TraitAssocType
	AssocConsts []*TraitConst
}

// TraitConstraint 是 trait 或方法声明上保留的 where 约束（类型已解析）。
type TraitConstraint struct {
	Type   types.Type
	Bounds []TraitKey
}

func (t *Trait) Key() TraitKey {
	return TraitKey{PackagePath: t.PackagePath, Name: t.Name, Builtin: t.Builtin, TypeArgs: t.TypeArgs}
}

// Method 是一个可被静态解析调用的方法或关联函数：既包括固有项，也包括 trait impl 的具体项。
type Method struct {
	Fn       *Function
	Name     string
	NamePos  reader.Position
	SelfType types.Type
	Trait    TraitKey // 零值表示固有方法/关联函数
	Receiver ReceiverKind
	Inherent bool
	// Generic 标记由泛型方法单态化生成的实例；实例不参与普通方法查找，避免遮蔽其他实参组合。
	Generic     bool
	PackagePath string
	// Where 是方法声明自身的 where 约束（已按 impl 的 Self/关联类型解析）。
	Where []TraitConstraint
}

// TraitImpl 是一份具体的 trait 实现见证，只包含具体类型（泛型 impl 由泛型章节扩展）。
type TraitImpl struct {
	Pos         reader.Position
	TargetPos   reader.Position
	PackagePath string
	Trait       TraitKey
	SelfType    types.Type
	Methods     map[string]*Method
	AssocTypes  map[string]types.Type
	AssocConsts map[string]*Const
}

type ReceiverKind uint8

const (
	ReceiverNone ReceiverKind = iota
	ReceiverValue
	ReceiverShared
	ReceiverMutable
)

type TraitMethod struct {
	Fn       *Function
	Receiver ReceiverKind
	HasBody  bool
	Where    []TraitConstraint
}

type TraitAssocType struct {
	Name    string
	NamePos reader.Position
	Pos     reader.Position
	Bounds  []TraitKey
}

type TraitConst struct {
	Name       string
	NamePos    reader.Position
	Pos        reader.Position
	Type       types.Type
	HasDefault bool
	Value      ConstValue
}

type ConstKind uint8

const (
	ConstInt ConstKind = iota + 1
	ConstBool
	ConstFloat
	ConstStr
	ConstUnit
	ConstTuple
	ConstArray
	ConstStruct
	ConstEnum
	ConstType
)

type ConstValue struct {
	Kind         ConstKind
	Int          uint64
	Bool         bool
	Float        float64
	Str          string
	Elems        []ConstValue
	VariantIndex int
	Type         types.Type
}

type Const struct {
	Name        string
	PackagePath string
	NamePos     reader.Position
	Pos         reader.Position
	Pub         bool
	Type        types.Type
	Value       ConstValue
}

func (c *Const) Key() SymbolKey {
	return SymbolKey{PackagePath: c.PackagePath, Name: c.Name}
}

type Global struct {
	Name         string
	NamePos      reader.Position
	Pos          reader.Position
	PackagePath  string
	Pub          bool
	Mutable      bool
	External     bool
	ImportSymbol string
	Type         types.Type
	HasInit      bool
	Init         ConstValue
}

func (g *Global) Key() SymbolKey {
	return SymbolKey{PackagePath: g.PackagePath, Name: g.Name}
}

type Function struct {
	Name string
	// SymbolName 用于内部符号身份（例如 trait 方法占位函数）避免与同名顶层声明冲突；
	// 为空时 Key 使用 Name。
	SymbolName      string
	NamePos         reader.Position
	PackagePath     string
	Pub             bool
	External        bool
	ImportSymbol    string
	ExportSymbol    string
	Intrinsic       string
	ExplicitResult  bool
	Params          []*Param
	Result          types.Type
	Pos             reader.Position
	Body            *Block
	DisplayName     string
	HiddenEnv       bool
	Restricted      bool // 捕获受限值时该闭包为受限值（E3）
	Escapes         bool // 闭包值逃逸出当前函数（返回/存入聚合/作为实参）
	Once            bool // 闭包体会移出 Move 捕获，只能成功调用一次
	CompileTimeOnly bool // 签名或函数体只在编译期使用（含 type/类型值），不生成运行期代码
	Captures        []*Capture
}

func (f *Function) Key() SymbolKey {
	name := f.Name
	if f.SymbolName != "" {
		name = f.SymbolName
	}
	return SymbolKey{PackagePath: f.PackagePath, Name: name}
}

type CaptureMode uint8

const (
	CaptureNone CaptureMode = iota
	CaptureCopy
	CaptureShared
	CaptureMut
	CaptureMove
)

func (m CaptureMode) String() string {
	switch m {
	case CaptureCopy:
		return "copy"
	case CaptureShared:
		return "shared"
	case CaptureMut:
		return "mut"
	case CaptureMove:
		return "move"
	default:
		return "none"
	}
}

type Capture struct {
	Name            string
	Type            types.Type
	Index           int
	SourceLocal     *Local
	SourceCapture   *Capture
	Restricted      bool // 该捕获使闭包成为受限闭包（E3）
	ValueRestricted bool // 被捕获的变量值本身是引用/受限闭包
	Mode            CaptureMode
	OriginLocal     *Local // 最初被捕获的外层局部（用于可变性与生命周期检查）
	PlaceLocal      *Local // 闭包体内表示该捕获的合成局部
}

type CaptureRef struct {
	Pos     reader.Position
	Capture *Capture
	Type    types.Type
	// Move 标记该捕获字段的读取执行所有权移动（语义分析设置）。
	Move bool
}

func (*CaptureRef) exprNode()                   {}
func (e *CaptureRef) Position() reader.Position { return e.Pos }

type FnExpr struct {
	Pos      reader.Position
	Function *Function
	Type     types.Type
}

func (*FnExpr) exprNode()                   {}
func (e *FnExpr) Position() reader.Position { return e.Pos }

type Param struct {
	Local *Local
	Pos   reader.Position
}

type Block struct {
	Pos   reader.Position
	Stmts []Stmt
	Type  types.Type
}

type Stmt interface {
	stmtNode()
	Position() reader.Position
}

type BlockStmt struct {
	Block *Block
}

func (*BlockStmt) stmtNode()                   {}
func (s *BlockStmt) Position() reader.Position { return s.Block.Pos }

type Local struct {
	Name    string
	Pos     reader.Position
	Type    types.Type
	Mutable bool
	Used    bool
}

type LetStmt struct {
	Local *Local
	Init  Expr
	Pos   reader.Position
}

func (*LetStmt) stmtNode()                   {}
func (s *LetStmt) Position() reader.Position { return s.Pos }

type DiscardStmt struct {
	Value Expr
	Type  types.Type
	Pos   reader.Position
}

func (*DiscardStmt) stmtNode()                   {}
func (s *DiscardStmt) Position() reader.Position { return s.Pos }

type BreakStmt struct {
	Value Expr
	Pos   reader.Position
}

func (*BreakStmt) stmtNode()                   {}
func (s *BreakStmt) Position() reader.Position { return s.Pos }

type ContinueStmt struct {
	Pos reader.Position
}

func (*ContinueStmt) stmtNode()                   {}
func (s *ContinueStmt) Position() reader.Position { return s.Pos }

type ReturnStmt struct {
	Value Expr
	Pos   reader.Position
}

func (*ReturnStmt) stmtNode()                   {}
func (s *ReturnStmt) Position() reader.Position { return s.Pos }

type ExprStmt struct {
	Value Expr
	Type  types.Type
	Pos   reader.Position
}

func (*ExprStmt) stmtNode()                   {}
func (s *ExprStmt) Position() reader.Position { return s.Pos }

type Expr interface {
	exprNode()
	Position() reader.Position
}

type BlockExpr struct {
	Pos   reader.Position
	Block *Block
	Type  types.Type
}

func (*BlockExpr) exprNode()                   {}
func (e *BlockExpr) Position() reader.Position { return e.Pos }

type IfExpr struct {
	Pos  reader.Position
	Cond Expr
	Then *Block
	Else Expr
	Type types.Type
}

func (*IfExpr) exprNode()                   {}
func (e *IfExpr) Position() reader.Position { return e.Pos }

type IntLit struct {
	Pos   reader.Position
	Type  types.Int
	Value uint64
}

func (*IntLit) exprNode()                   {}
func (e *IntLit) Position() reader.Position { return e.Pos }

type BoolLit struct {
	Pos   reader.Position
	Value bool
}

func (*BoolLit) exprNode()                   {}
func (e *BoolLit) Position() reader.Position { return e.Pos }

type FloatLit struct {
	Pos   reader.Position
	Type  types.Float
	Value float64
}

func (*FloatLit) exprNode()                   {}
func (e *FloatLit) Position() reader.Position { return e.Pos }

type StrLit struct {
	Pos   reader.Position
	Type  types.Type
	Value string
}

func (*StrLit) exprNode()                   {}
func (e *StrLit) Position() reader.Position { return e.Pos }

type ConstRef struct {
	Pos    reader.Position
	Target SymbolKey
	Type   types.Type
	Value  ConstValue
}

func (*ConstRef) exprNode()                   {}
func (e *ConstRef) Position() reader.Position { return e.Pos }

type GlobalRef struct {
	Pos    reader.Position
	Target SymbolKey
	Type   types.Type
}

func (*GlobalRef) exprNode()                   {}
func (e *GlobalRef) Position() reader.Position { return e.Pos }

type LocalRef struct {
	Pos   reader.Position
	Local *Local
	// Move 标记该 place 读取执行所有权移动（非 Copy 类型按值使用时由语义分析标记）。
	Move bool
}

func (*LocalRef) exprNode()                   {}
func (e *LocalRef) Position() reader.Position { return e.Pos }

type FunctionValueExpr struct {
	Pos    reader.Position
	Target SymbolKey
	Type   types.Type
}

func (*FunctionValueExpr) exprNode()                   {}
func (e *FunctionValueExpr) Position() reader.Position { return e.Pos }

// FunctionSymbol 返回该 HIR 节点引用的函数符号，用于依赖/提升遍历区分函数与常量/全局。
func (e *FunctionValueExpr) FunctionSymbol() SymbolKey {
	if e == nil {
		return SymbolKey{}
	}
	return e.Target
}

type CallExpr struct {
	Pos         reader.Position
	Callee      SymbolKey
	CalleeValue Expr
	CalleeType  *types.Function
	Args        []Expr
	Type        types.Type
}

func (*CallExpr) exprNode()                   {}
func (e *CallExpr) Position() reader.Position { return e.Pos }

// FunctionSymbol 返回调用目标函数符号。
func (e *CallExpr) FunctionSymbol() SymbolKey {
	if e == nil {
		return SymbolKey{}
	}
	return e.Callee
}

// CompoundAssignKind 区分复合赋值的内建数值运算与 trait 运算符调用。
type CompoundAssignKind uint8

const (
	CompoundAssignBinary CompoundAssignKind = iota + 1
	CompoundAssignTrait
)

// CompoundAssign 描述复合赋值 a op= b 的运算符解析结果。
// 目标 place 只保存在 AssignExpr.Target 中，不会在 Value 中重复出现；
// 低下阶段对目标 place 只求值一次，并按 Receiver 适配旧值接收者。
type CompoundAssign struct {
	Kind       CompoundAssignKind
	Op         BinaryOp
	Callee     SymbolKey
	CalleeType *types.Function
	Receiver   ReceiverKind
}

// FunctionSymbol 返回复合赋值运算符调用的函数符号。
func (e *CompoundAssign) FunctionSymbol() SymbolKey {
	if e == nil {
		return SymbolKey{}
	}
	return e.Callee
}

type AssignExpr struct {
	Pos        reader.Position
	Target     Expr
	Value      Expr
	TargetType types.Type
	// Compound 非 nil 表示复合赋值；Value 已按运算符右参数完成适配。
	Compound *CompoundAssign
}

func (*AssignExpr) exprNode()                   {}
func (e *AssignExpr) Position() reader.Position { return e.Pos }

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

func (op BinaryOp) String() string {
	switch op {
	case Add:
		return "+"
	case Sub:
		return "-"
	case Mul:
		return "*"
	case Div:
		return "/"
	case Rem:
		return "%"
	case Eq:
		return "=="
	case Ne:
		return "!="
	case Lt:
		return "<"
	case Le:
		return "<="
	case Gt:
		return ">"
	case Ge:
		return ">="
	case BitAnd:
		return "&"
	case BitOr:
		return "|"
	case BitXor:
		return "^"
	case Shl:
		return "<<"
	case Shr:
		return ">>"
	default:
		panic("invalid binary operator")
	}
}

type BinaryExpr struct {
	Pos         reader.Position
	Op          BinaryOp
	Left        Expr
	Right       Expr
	Type        types.Type
	OperandType types.Type
}

func (*BinaryExpr) exprNode()                   {}
func (e *BinaryExpr) Position() reader.Position { return e.Pos }

type ForExpr struct {
	Pos      reader.Position
	Cond     Expr
	Body     *Block
	Type     types.Type
	Infinite bool
}

func (*ForExpr) exprNode()                   {}
func (e *ForExpr) Position() reader.Position { return e.Pos }

type MatchArm struct {
	Pattern Pattern
	Value   Expr
}

type MatchExpr struct {
	Pos           reader.Position
	Scrutinee     Expr
	ScrutineeType types.Type
	Arms          []*MatchArm
	Type          types.Type
}

func (*MatchExpr) exprNode()                   {}
func (e *MatchExpr) Position() reader.Position { return e.Pos }

type Pattern interface {
	patternNode()
	Position() reader.Position
}

type WildcardPattern struct {
	Pos reader.Position
}

func (*WildcardPattern) patternNode()                {}
func (p *WildcardPattern) Position() reader.Position { return p.Pos }

type BindingPattern struct {
	Pos   reader.Position
	Local *Local
}

func (*BindingPattern) patternNode()                {}
func (p *BindingPattern) Position() reader.Position { return p.Pos }

type LiteralPatternKind uint8

const (
	PatternInt LiteralPatternKind = iota + 1
	PatternFloat
	PatternStr
	PatternBool
)

type LiteralPattern struct {
	Pos   reader.Position
	Type  types.Type
	Kind  LiteralPatternKind
	Int   uint64
	Float float64
	Str   string
	Bool  bool
}

func (*LiteralPattern) patternNode()                {}
func (p *LiteralPattern) Position() reader.Position { return p.Pos }

type TuplePattern struct {
	Pos   reader.Position
	Elems []Pattern
}

func (*TuplePattern) patternNode()                {}
func (p *TuplePattern) Position() reader.Position { return p.Pos }

type VariantPattern struct {
	Pos          reader.Position
	EnumType     types.Type
	VariantIndex int
	Payload      Pattern // nil 表示单元变体
}

func (*VariantPattern) patternNode()                {}
func (p *VariantPattern) Position() reader.Position { return p.Pos }

type LogicalOp uint8

const (
	LogicalAnd LogicalOp = iota + 1
	LogicalOr
)

func (op LogicalOp) String() string {
	switch op {
	case LogicalAnd:
		return "&&"
	case LogicalOr:
		return "||"
	default:
		panic("invalid logical operator")
	}
}

type LogicalExpr struct {
	Pos   reader.Position
	Op    LogicalOp
	Left  Expr
	Right Expr
	Type  types.Type
}

func (*LogicalExpr) exprNode()                   {}
func (e *LogicalExpr) Position() reader.Position { return e.Pos }

type IndexExpr struct {
	Pos        reader.Position
	Base       Expr
	BaseType   types.Type
	Index      Expr
	Type       types.Type
	IsTuple    bool
	TupleIndex int
	// Move 标记该 place 读取执行所有权移动（语义分析设置）。
	Move bool
}

func (*IndexExpr) exprNode()                   {}
func (e *IndexExpr) Position() reader.Position { return e.Pos }

type ArrayLit struct {
	Pos   reader.Position
	Elems []Expr
	Type  types.Type
}

func (*ArrayLit) exprNode()                   {}
func (e *ArrayLit) Position() reader.Position { return e.Pos }

type TupleLit struct {
	Pos   reader.Position
	Elems []Expr
	Type  types.Type
}

func (*TupleLit) exprNode()                   {}
func (e *TupleLit) Position() reader.Position { return e.Pos }

type StructLit struct {
	Pos reader.Position
	// Fields 按类型声明的字段顺序排列（布局顺序）。
	Fields []Expr
	// EvalOrder 给出 Fields 中下标按源码书写顺序求值的次序；
	// 为空表示按声明顺序 0..len(Fields)-1 求值。
	EvalOrder []int
	Type      types.Type
}

func (*StructLit) exprNode()                   {}
func (e *StructLit) Position() reader.Position { return e.Pos }

type EnumLit struct {
	Pos          reader.Position
	Type         types.Type
	VariantIndex int
	Payload      Expr // 单元变体为 nil
}

func (*EnumLit) exprNode()                   {}
func (e *EnumLit) Position() reader.Position { return e.Pos }

type FieldExpr struct {
	Pos        reader.Position
	Base       Expr
	BaseType   types.Type
	Field      string
	FieldIndex int
	Type       types.Type
	AutoDeref  bool
	// Move 标记该 place 读取执行所有权移动（语义分析设置）。
	Move bool
}

func (*FieldExpr) exprNode()                   {}
func (e *FieldExpr) Position() reader.Position { return e.Pos }

// BorrowExpr 是借用表达式 / 内部隐式借用，取 place 的地址；类型为引用类型。
type BorrowExpr struct {
	Pos   reader.Position
	Value Expr
	Type  types.Type
}

func (*BorrowExpr) exprNode()                   {}
func (e *BorrowExpr) Position() reader.Position { return e.Pos }

// DerefExpr 是解引用表达式 *expr；结果是一个 place，类型为其引用的目标类型。
type DerefExpr struct {
	Pos     reader.Position
	Value   Expr
	Type    types.Type
	Mutable bool // true 表示目标 place 可写（来自 &mut T）
}

func (*DerefExpr) exprNode()                   {}
func (e *DerefExpr) Position() reader.Position { return e.Pos }

type CastExpr struct {
	Pos    reader.Position
	Value  Expr
	Source types.Type
	Type   types.Type
}

func (*CastExpr) exprNode()                   {}
func (e *CastExpr) Position() reader.Position { return e.Pos }

type UnaryOp uint8

const (
	Neg UnaryOp = iota + 1
	Pos
	Not
)

func (op UnaryOp) String() string {
	switch op {
	case Neg:
		return "-"
	case Pos:
		return "+"
	case Not:
		return "!"
	default:
		panic("invalid unary operator")
	}
}

type UnaryExpr struct {
	Pos     reader.Position
	Op      UnaryOp
	Operand Expr
	Type    types.Type
}

func (*UnaryExpr) exprNode()                   {}
func (e *UnaryExpr) Position() reader.Position { return e.Pos }
