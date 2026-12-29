package ast

import (
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/token"
)

type File struct {
	Decls []Decl
	EOF   token.Token
}

type Decl interface {
	declNode()
	Position() reader.Position
	DeclName() token.Token
}

type Attr struct {
	At     token.Token
	Name   token.Token
	LParen token.Token
	Arg    token.Token
	RParen token.Token
	HasArg bool
}

func (a *Attr) Position() reader.Position {
	if a.HasArg {
		return reader.Mix(a.At.Pos, a.RParen.Pos)
	}
	return reader.Mix(a.At.Pos, a.Name.Pos)
}

type Param struct {
	Mut  bool
	Name token.Token
	Type TypeExpr
}

func (p *Param) Position() reader.Position {
	return reader.Mix(p.Name.Pos, p.Type.Position())
}

// TypeParam 是泛型参数：类型参数 <T: Bounds> 或编译期值参数 <const N: Type>。
type TypeParam struct {
	Const   token.Token
	IsConst bool
	Name    token.Token
	Colon   token.Token
	Bounds  []*TraitRef
	Type    TypeExpr
}

func (p *TypeParam) Position() reader.Position {
	end := p.Name.Pos
	if p.Type != nil {
		end = p.Type.Position()
	} else if len(p.Bounds) > 0 {
		end = p.Bounds[len(p.Bounds)-1].Position()
	}
	start := p.Name.Pos
	if p.IsConst {
		start = p.Const.Pos
	}
	return reader.Mix(start, end)
}

// Constraint 是 where 子句中的一条 Type: Bounds 约束。
type Constraint struct {
	Type   TypeExpr
	Colon  token.Token
	Bounds []*TraitRef
}

func (c *Constraint) Position() reader.Position {
	if c == nil || c.Type == nil {
		return reader.Position{}
	}
	end := c.Type.Position()
	if len(c.Bounds) > 0 {
		end = c.Bounds[len(c.Bounds)-1].Position()
	}
	return reader.Mix(c.Type.Position(), end)
}

type FnDecl struct {
	Pub        bool
	Attrs      []*Attr
	Fn         token.Token
	Name       token.Token
	TypeParams []*TypeParam
	LParen     token.Token
	Params     []*Param
	RParen     token.Token
	Arrow      token.Token
	Result     TypeExpr
	Where      []*Constraint
	Body       *Block
}

func (*FnDecl) declNode() {}

func (f *FnDecl) DeclName() token.Token {
	return f.Name
}

func (f *FnDecl) Position() reader.Position {
	if f.Body != nil {
		return reader.Mix(f.Fn.Pos, f.Body.Position())
	}
	if f.Result != nil {
		return reader.Mix(f.Fn.Pos, f.Result.Position())
	}
	return reader.Mix(f.Fn.Pos, f.RParen.Pos)
}

type ConstDecl struct {
	Pub    bool
	Attrs  []*Attr
	Const  token.Token
	Name   token.Token
	Colon  token.Token
	Type   TypeExpr
	Assign token.Token
	Value  Expr
}

func (*ConstDecl) declNode() {}

func (d *ConstDecl) DeclName() token.Token {
	return d.Name
}

func (d *ConstDecl) Position() reader.Position {
	end := d.Type.Position()
	if d.Value != nil {
		end = d.Value.Position()
	}
	return reader.Mix(d.Const.Pos, end)
}

type LetDecl struct {
	Pub    bool
	Attrs  []*Attr
	Let    token.Token
	Mut    bool
	Name   token.Token
	Type   TypeExpr
	Assign token.Token
	Value  Expr
}

func (*LetDecl) declNode() {}

func (d *LetDecl) DeclName() token.Token {
	return d.Name
}

func (d *LetDecl) Position() reader.Position {
	end := d.Name.Pos
	if d.Type != nil {
		end = d.Type.Position()
	}
	if d.Value != nil {
		end = d.Value.Position()
	}
	return reader.Mix(d.Let.Pos, end)
}

type UseDecl struct {
	Pub   bool
	Attrs []*Attr
	Use   token.Token
	Path  []token.Token
	As    token.Token
	Alias token.Token
	Glob  bool
}

func (*UseDecl) declNode() {}

func (d *UseDecl) DeclName() token.Token {
	if !d.Glob && d.Alias.Text != "" {
		return d.Alias
	}
	return d.Path[len(d.Path)-1]
}

func (d *UseDecl) Position() reader.Position {
	end := d.Path[len(d.Path)-1].Pos
	if d.As.Kind == token.As {
		if d.Glob {
			end = d.Alias.Pos
		} else {
			end = d.Alias.Pos
		}
	}
	return reader.Mix(d.Use.Pos, end)
}

type Field struct {
	Pub   bool
	Mut   bool
	Name  token.Token
	Colon token.Token
	Type  TypeExpr
}

type StructBody struct {
	Struct token.Token
	LBrace token.Token
	Fields []*Field
	RBrace token.Token
}

func (b *StructBody) Position() reader.Position {
	return reader.Mix(b.Struct.Pos, b.RBrace.Pos)
}

type Variant struct {
	Name         token.Token
	Colon        token.Token
	Type         TypeExpr
	Assign       token.Token
	Discriminant token.Token
}

type EnumBody struct {
	Enum     token.Token
	LBrace   token.Token
	Variants []*Variant
	RBrace   token.Token
}

func (b *EnumBody) Position() reader.Position {
	return reader.Mix(b.Enum.Pos, b.RBrace.Pos)
}

type TraitItem interface {
	traitItemNode()
	Position() reader.Position
}

// TraitRef 是 trait 约束中的 trait 路径引用。
type TraitRef struct {
	Segments []token.Token
	Args     []TypeExpr
}

func (r *TraitRef) Position() reader.Position {
	return reader.Mix(r.Segments[0].Pos, r.Segments[len(r.Segments)-1].Pos)
}

// TraitAssocType 是 trait 中的关联类型声明 type Name [: Bounds]。
type TraitAssocType struct {
	Type   token.Token
	Name   token.Token
	Colon  token.Token
	Bounds []*TraitRef
}

func (*TraitAssocType) traitItemNode() {}

func (t *TraitAssocType) Position() reader.Position {
	end := t.Name.Pos
	if len(t.Bounds) > 0 {
		end = t.Bounds[len(t.Bounds)-1].Position()
	}
	return reader.Mix(t.Type.Pos, end)
}

// TraitConst 是 trait 中的关联常量声明 const NAME: Type [= Expr]。
type TraitConst struct {
	Const  token.Token
	Name   token.Token
	Colon  token.Token
	Type   TypeExpr
	Assign token.Token
	Value  Expr
}

func (*TraitConst) traitItemNode() {}

func (c *TraitConst) Position() reader.Position {
	end := c.Type.Position()
	if c.Value != nil {
		end = c.Value.Position()
	}
	return reader.Mix(c.Const.Pos, end)
}

// TraitMethod 是 trait 中的方法签名，可带默认实现体。
type TraitMethod struct {
	Decl *FnDecl
}

func (*TraitMethod) traitItemNode() {}

func (m *TraitMethod) Position() reader.Position {
	return m.Decl.Position()
}

type ImplItem interface {
	implItemNode()
	Position() reader.Position
}

type ImplFn struct {
	Decl *FnDecl
}

func (*ImplFn) implItemNode() {}

func (f *ImplFn) Position() reader.Position { return f.Decl.Position() }

type ImplAssocType struct {
	Type   token.Token
	Name   token.Token
	Assign token.Token
	Value  TypeExpr
}

func (*ImplAssocType) implItemNode() {}

func (t *ImplAssocType) Position() reader.Position {
	return reader.Mix(t.Type.Pos, t.Value.Position())
}

type ImplConst struct {
	Const  token.Token
	Name   token.Token
	Colon  token.Token
	Type   TypeExpr
	Assign token.Token
	Value  Expr
}

func (*ImplConst) implItemNode() {}

func (c *ImplConst) Position() reader.Position {
	return reader.Mix(c.Const.Pos, c.Value.Position())
}

type ImplDecl struct {
	Pub        bool
	Attrs      []*Attr
	Impl       token.Token
	TypeParams []*TypeParam
	Trait      *TraitRef
	For        token.Token
	Target     TypeExpr
	Where      []*Constraint
	LBrace     token.Token
	Items      []ImplItem
	RBrace     token.Token
}

func (*ImplDecl) declNode() {}

func (d *ImplDecl) DeclName() token.Token { return d.Impl }

func (d *ImplDecl) Position() reader.Position {
	return reader.Mix(d.Impl.Pos, d.RBrace.Pos)
}

type TraitDecl struct {
	Pub         bool
	Attrs       []*Attr
	Trait       token.Token
	Name        token.Token
	TypeParams  []*TypeParam
	Colon       token.Token
	Supertraits []*TraitRef
	Where       []*Constraint
	LBrace      token.Token
	Items       []TraitItem
	RBrace      token.Token
}

func (*TraitDecl) declNode() {}

func (d *TraitDecl) DeclName() token.Token {
	return d.Name
}

func (d *TraitDecl) Position() reader.Position {
	return reader.Mix(d.Trait.Pos, d.RBrace.Pos)
}

type TypeDecl struct {
	Pub        bool
	Attrs      []*Attr
	Type       token.Token
	Name       token.Token
	TypeParams []*TypeParam
	Where      []*Constraint
	Assign     token.Token
	Underlying TypeExpr
	Struct     *StructBody
	Enum       *EnumBody
}

func (*TypeDecl) declNode() {}

func (d *TypeDecl) DeclName() token.Token {
	return d.Name
}

func (d *TypeDecl) Position() reader.Position {
	if d.Struct != nil {
		return reader.Mix(d.Type.Pos, d.Struct.RBrace.Pos)
	}
	if d.Enum != nil {
		return reader.Mix(d.Type.Pos, d.Enum.RBrace.Pos)
	}
	if d.Underlying == nil {
		return reader.Mix(d.Type.Pos, d.Name.Pos)
	}
	return reader.Mix(d.Type.Pos, d.Underlying.Position())
}

type Block struct {
	LBrace token.Token
	RBrace token.Token
	Stmts  []Stmt
}

func (b *Block) Position() reader.Position {
	return reader.Mix(b.LBrace.Pos, b.RBrace.Pos)
}

type Stmt interface {
	stmtNode()
	Position() reader.Position
}

type BlockStmt struct {
	Block *Block
}

func (*BlockStmt) stmtNode() {}

func (s *BlockStmt) Position() reader.Position {
	return s.Block.Position()
}

type TypeExpr interface {
	typeNode()
	Position() reader.Position
}

type TypeName struct {
	Name token.Token
	Args []TypeExpr
}

func (*TypeName) typeNode() {}

func (t *TypeName) Position() reader.Position {
	return t.Name.Pos
}

// RefType 是单层借用类型 &T 或 &mut T；Elem 不能再是引用类型。
type RefType struct {
	And     token.Token
	Mutable bool
	Mut     token.Token
	Elem    TypeExpr
}

func (*RefType) typeNode() {}

func (t *RefType) Position() reader.Position {
	return reader.Mix(t.And.Pos, t.Elem.Position())
}

type ArrayType struct {
	LBracket token.Token
	Length   Expr
	RBracket token.Token
	Elem     TypeExpr
}

func (*ArrayType) typeNode() {}

func (t *ArrayType) Position() reader.Position {
	return reader.Mix(t.LBracket.Pos, t.Elem.Position())
}

// ConstArgExpr 表示泛型实参位置上的编译期值表达式（如 Buffer::<2> / f::<N + 1>）。
// 它在语法上占据 TypeExpr 位置，由分析器按对应 const 泛型参数解析为编译期值。
type ConstArgExpr struct {
	Value Expr
}

func (*ConstArgExpr) typeNode() {}

func (t *ConstArgExpr) Position() reader.Position { return t.Value.Position() }

type TypePath struct {
	Segments []token.Token
	Args     []TypeExpr
}

func (*TypePath) typeNode() {}

func (t *TypePath) Position() reader.Position {
	return reader.Mix(t.Segments[0].Pos, t.Segments[len(t.Segments)-1].Pos)
}

type TupleType struct {
	LParen token.Token
	Elems  []TypeExpr
	RParen token.Token
}

func (*TupleType) typeNode() {}

func (t *TupleType) Position() reader.Position {
	return reader.Mix(t.LParen.Pos, t.RParen.Pos)
}

type FunctionType struct {
	LParen token.Token
	Params []TypeExpr
	RParen token.Token
	Arrow  token.Token
	Result TypeExpr
}

func (*FunctionType) typeNode() {}

func (t *FunctionType) Position() reader.Position {
	end := t.Result.Position()
	if t.Result == nil {
		end = t.Arrow.Pos
	}
	return reader.Mix(t.LParen.Pos, end)
}

type LetStmt struct {
	Let   token.Token
	Mut   bool
	Name  token.Token
	Type  TypeExpr
	Value Expr
}

func (*LetStmt) stmtNode() {}

func (s *LetStmt) Position() reader.Position {
	end := s.Name.Pos
	if s.Type != nil {
		end = s.Type.Position()
	}
	if s.Value != nil {
		end = s.Value.Position()
	}
	return reader.Mix(s.Let.Pos, end)
}

type BreakStmt struct {
	Break token.Token
	Value Expr
}

func (*BreakStmt) stmtNode() {}

func (s *BreakStmt) Position() reader.Position {
	if s.Value != nil {
		return reader.Mix(s.Break.Pos, s.Value.Position())
	}
	return s.Break.Pos
}

type ContinueStmt struct {
	Continue token.Token
}

func (*ContinueStmt) stmtNode() {}

func (s *ContinueStmt) Position() reader.Position {
	return s.Continue.Pos
}

type ReturnStmt struct {
	Return token.Token
	Value  Expr
}

func (*ReturnStmt) stmtNode() {}

func (s *ReturnStmt) Position() reader.Position {
	if s.Value != nil {
		return reader.Mix(s.Return.Pos, s.Value.Position())
	}
	return s.Return.Pos
}

type ExprStmt struct {
	Value Expr
}

func (*ExprStmt) stmtNode() {}

func (s *ExprStmt) Position() reader.Position {
	return s.Value.Position()
}

type Expr interface {
	exprNode()
	Position() reader.Position
}

type IdentExpr struct {
	Name token.Token
}

func (*IdentExpr) exprNode() {}

func (e *IdentExpr) Position() reader.Position {
	return e.Name.Pos
}

type PathExpr struct {
	Path     []token.Token
	TypeArgs []TypeExpr
}

func (*PathExpr) exprNode() {}

func (e *PathExpr) Position() reader.Position {
	return reader.Mix(e.Path[0].Pos, e.Path[len(e.Path)-1].Pos)
}

type CallExpr struct {
	Callee   Expr
	TypeArgs []TypeExpr
	LParen   token.Token
	Args     []Expr
	RParen   token.Token
}

func (*CallExpr) exprNode() {}

func (e *CallExpr) Position() reader.Position {
	return reader.Mix(e.Callee.Position(), e.RParen.Pos)
}

type IntegerLit struct {
	Value token.Token
}

func (*IntegerLit) exprNode() {}

func (e *IntegerLit) Position() reader.Position {
	return e.Value.Pos
}

type FloatLit struct {
	Value token.Token
}

func (*FloatLit) exprNode() {}

func (e *FloatLit) Position() reader.Position {
	return e.Value.Pos
}

type CharLit struct {
	Value token.Token
}

func (*CharLit) exprNode() {}

func (e *CharLit) Position() reader.Position {
	return e.Value.Pos
}

type StringLit struct {
	Value token.Token
}

func (*StringLit) exprNode() {}

func (e *StringLit) Position() reader.Position {
	return e.Value.Pos
}

type BoolLit struct {
	Value token.Token
}

func (*BoolLit) exprNode() {}

func (e *BoolLit) Position() reader.Position {
	return e.Value.Pos
}

type AssignExpr struct {
	Target Expr
	Op     token.Token
	Value  Expr
}

func (*AssignExpr) exprNode() {}

func (e *AssignExpr) Position() reader.Position {
	return reader.Mix(e.Target.Position(), e.Value.Position())
}

type BinaryExpr struct {
	Left  Expr
	Op    token.Token
	Right Expr
}

func (*BinaryExpr) exprNode() {}

func (e *BinaryExpr) Position() reader.Position {
	return reader.Mix(e.Left.Position(), e.Right.Position())
}

type UnaryExpr struct {
	Op      token.Token
	Operand Expr
}

func (*UnaryExpr) exprNode() {}

func (e *UnaryExpr) Position() reader.Position {
	return reader.Mix(e.Op.Pos, e.Operand.Position())
}

// ConstExpr 是一元前缀表达式 const Expr，强制在编译期求值 Expr。
type ConstExpr struct {
	Const token.Token
	Value Expr
}

func (*ConstExpr) exprNode() {}

func (e *ConstExpr) Position() reader.Position {
	return reader.Mix(e.Const.Pos, e.Value.Position())
}

// BorrowExpr 是借用表达式 &place / &mut place，operand 必须是 place。
type BorrowExpr struct {
	And     token.Token
	Mut     token.Token
	Mutable bool
	Value   Expr
}

func (*BorrowExpr) exprNode() {}

func (e *BorrowExpr) Position() reader.Position {
	return reader.Mix(e.And.Pos, e.Value.Position())
}

// DerefExpr 是解引用表达式 *expr，结果类型为引用指向的类型 T。
type DerefExpr struct {
	Star  token.Token
	Value Expr
}

func (*DerefExpr) exprNode() {}

func (e *DerefExpr) Position() reader.Position {
	return reader.Mix(e.Star.Pos, e.Value.Position())
}

type BlockExpr struct {
	Block *Block
}

func (*BlockExpr) exprNode() {}

func (e *BlockExpr) Position() reader.Position {
	return e.Block.Position()
}

type IfExpr struct {
	If   token.Token
	Cond Expr
	Then *Block
	Else Expr
}

func (*IfExpr) exprNode() {}

func (e *IfExpr) Position() reader.Position {
	end := e.Then.Position()
	if e.Else != nil {
		end = e.Else.Position()
	}
	return reader.Mix(e.If.Pos, end)
}

type ForExpr struct {
	For  token.Token
	Cond Expr
	// 范围循环形态：for [mut] Var in Iter { ... }
	Mut  bool
	Var  token.Token
	In   token.Token
	Iter Expr
	Body *Block
}

func (*ForExpr) exprNode() {}

func (e *ForExpr) Position() reader.Position {
	end := e.Body.Position()
	if e.Cond != nil || e.Iter != nil {
		end = e.Body.Position()
	}
	return reader.Mix(e.For.Pos, end)
}

type MatchArm struct {
	Pattern Pattern
	Arrow   token.Token
	Value   Expr
}

type MatchExpr struct {
	Match     token.Token
	Scrutinee Expr
	LBrace    token.Token
	Arms      []*MatchArm
	RBrace    token.Token
}

func (*MatchExpr) exprNode() {}

func (e *MatchExpr) Position() reader.Position {
	return reader.Mix(e.Match.Pos, e.RBrace.Pos)
}

type FnExpr struct {
	Fn     token.Token
	LParen token.Token
	Params []*Param
	RParen token.Token
	Arrow  token.Token
	Result TypeExpr
	Body   *Block
}

func (*FnExpr) exprNode() {}

func (e *FnExpr) Position() reader.Position {
	return reader.Mix(e.Fn.Pos, e.Body.Position())
}

type Pattern interface {
	patternNode()
	Position() reader.Position
}

type WildcardPattern struct {
	Underscore token.Token
}

func (*WildcardPattern) patternNode() {}

func (p *WildcardPattern) Position() reader.Position {
	return p.Underscore.Pos
}

type IdentPattern struct {
	Name token.Token
}

func (*IdentPattern) patternNode() {}

func (p *IdentPattern) Position() reader.Position {
	return p.Name.Pos
}

type LiteralPattern struct {
	Sign  token.Token
	Value token.Token
}

func (*LiteralPattern) patternNode() {}

func (p *LiteralPattern) Position() reader.Position {
	if p.Sign.Kind != 0 {
		return reader.Mix(p.Sign.Pos, p.Value.Pos)
	}
	return p.Value.Pos
}

type TuplePattern struct {
	LParen token.Token
	Elems  []Pattern
	RParen token.Token
}

func (*TuplePattern) patternNode() {}

func (p *TuplePattern) Position() reader.Position {
	return reader.Mix(p.LParen.Pos, p.RParen.Pos)
}

type VariantPattern struct {
	Path    []token.Token
	LParen  token.Token
	Args    []Pattern
	RParen  token.Token
	HasArgs bool
}

func (*VariantPattern) patternNode() {}

func (p *VariantPattern) Position() reader.Position {
	if p.HasArgs {
		return reader.Mix(p.Path[0].Pos, p.RParen.Pos)
	}
	return reader.Mix(p.Path[0].Pos, p.Path[len(p.Path)-1].Pos)
}

type CastExpr struct {
	Value Expr
	As    token.Token
	Type  TypeExpr
}

func (*CastExpr) exprNode() {}

func (e *CastExpr) Position() reader.Position {
	return reader.Mix(e.Value.Position(), e.Type.Position())
}

type IndexExpr struct {
	Base     Expr
	LBracket token.Token
	Index    Expr
	RBracket token.Token
}

func (*IndexExpr) exprNode() {}

func (e *IndexExpr) Position() reader.Position {
	return reader.Mix(e.Base.Position(), e.RBracket.Pos)
}

type ArrayLit struct {
	LBracket token.Token
	Elems    []Expr
	RBracket token.Token
}

func (*ArrayLit) exprNode() {}

func (e *ArrayLit) Position() reader.Position {
	return reader.Mix(e.LBracket.Pos, e.RBracket.Pos)
}

type TupleLit struct {
	LParen token.Token
	Elems  []Expr
	RParen token.Token
}

func (*TupleLit) exprNode() {}

func (e *TupleLit) Position() reader.Position {
	return reader.Mix(e.LParen.Pos, e.RParen.Pos)
}

type StructFieldInit struct {
	Name  token.Token
	Colon token.Token
	Value Expr
}

type StructLit struct {
	Path   []token.Token
	LBrace token.Token
	Fields []*StructFieldInit
	RBrace token.Token
}

func (*StructLit) exprNode() {}

func (e *StructLit) Position() reader.Position {
	return reader.Mix(e.Path[0].Pos, e.RBrace.Pos)
}

type FieldExpr struct {
	Base  Expr
	Dot   token.Token
	Field token.Token
}

func (*FieldExpr) exprNode() {}

func (e *FieldExpr) Position() reader.Position {
	return reader.Mix(e.Base.Position(), e.Field.Pos)
}

type GroupExpr struct {
	LParen token.Token
	Value  Expr
	RParen token.Token
}

// TryExpr 是后缀错误传播表达式 Expr?。
type TryExpr struct {
	Value    Expr
	Question token.Token
}

func (*TryExpr) exprNode() {}

func (e *TryExpr) Position() reader.Position {
	return reader.Mix(e.Value.Position(), e.Question.Pos)
}

func (*GroupExpr) exprNode() {}

func (e *GroupExpr) Position() reader.Position {
	return reader.Mix(e.LParen.Pos, e.RParen.Pos)
}
