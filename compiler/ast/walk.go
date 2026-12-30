package ast

import "fmt"

// Visitor 在 Walk 遍历到对应节点时被调用；为 nil 的回调会被跳过
type Visitor struct {
	Decl     func(Decl)
	Stmt     func(Stmt)
	Expr     func(Expr)
	TypeExpr func(TypeExpr)
	Pattern  func(Pattern)
	TraitRef func(*TraitRef)
	Attr     func(*Attr)
}

// Walk 按前序遍历 file 中的全部声明与嵌套节点
func Walk(file *File, visitor Visitor) {
	if file == nil {
		return
	}
	for _, decl := range file.Decls {
		walkDecl(decl, visitor)
	}
}

func walkDecl(decl Decl, visitor Visitor) {
	if decl == nil {
		return
	}
	if visitor.Decl != nil {
		visitor.Decl(decl)
	}
	switch d := decl.(type) {
	case *FnDecl:
		if d == nil {
			return
		}
		walkAttrs(d.Attrs, visitor)
		walkFnDecl(d, visitor, false)
	case *ConstDecl:
		if d == nil {
			return
		}
		walkAttrs(d.Attrs, visitor)
		walkType(d.Type, visitor)
		walkExpr(d.Value, visitor)
	case *LetDecl:
		if d == nil {
			return
		}
		walkAttrs(d.Attrs, visitor)
		walkType(d.Type, visitor)
		walkExpr(d.Value, visitor)
	case *UseDecl:
		if d != nil {
			walkAttrs(d.Attrs, visitor)
		}
	case *ImplDecl:
		if d == nil {
			return
		}
		walkAttrs(d.Attrs, visitor)
		walkTypeParams(d.TypeParams, visitor)
		walkTraitRef(d.Trait, visitor)
		walkType(d.Target, visitor)
		walkConstraints(d.Where, visitor)
		for _, item := range d.Items {
			switch it := item.(type) {
			case *ImplFn:
				if it == nil || it.Decl == nil {
					continue
				}
				walkFnDecl(it.Decl, visitor, true)
			case *ImplAssocType:
				if it != nil {
					walkType(it.Value, visitor)
				}
			case *ImplConst:
				if it != nil {
					walkType(it.Type, visitor)
					walkExpr(it.Value, visitor)
				}
			default:
				panic(fmt.Sprintf("ast.Walk: unsupported impl item %T", item))
			}
		}
	case *TraitDecl:
		if d == nil {
			return
		}
		walkAttrs(d.Attrs, visitor)
		walkTypeParams(d.TypeParams, visitor)
		for _, bound := range d.Supertraits {
			walkTraitRef(bound, visitor)
		}
		walkConstraints(d.Where, visitor)
		for _, item := range d.Items {
			switch it := item.(type) {
			case *TraitMethod:
				if it == nil || it.Decl == nil {
					continue
				}
				walkFnDecl(it.Decl, visitor, true)
			case *TraitAssocType:
				if it == nil {
					continue
				}
				for _, bound := range it.Bounds {
					walkTraitRef(bound, visitor)
				}
			case *TraitConst:
				if it == nil {
					continue
				}
				walkType(it.Type, visitor)
				walkExpr(it.Value, visitor)
			default:
				panic(fmt.Sprintf("ast.Walk: unsupported trait item %T", item))
			}
		}
	case *TypeDecl:
		if d == nil {
			return
		}
		walkAttrs(d.Attrs, visitor)
		walkTypeParams(d.TypeParams, visitor)
		walkConstraints(d.Where, visitor)
		if d.Struct != nil {
			for _, field := range d.Struct.Fields {
				if field != nil {
					walkType(field.Type, visitor)
				}
			}
		}
		if d.Enum != nil {
			for _, variant := range d.Enum.Variants {
				if variant != nil {
					walkType(variant.Type, visitor)
				}
			}
		}
		walkType(d.Underlying, visitor)
	default:
		panic(fmt.Sprintf("ast.Walk: unsupported declaration %T", decl))
	}
}

func walkFnDecl(d *FnDecl, visitor Visitor, emitDecl bool) {
	if d == nil {
		return
	}
	if emitDecl && visitor.Decl != nil {
		visitor.Decl(d)
	}
	walkAttrs(d.Attrs, visitor)
	walkTypeParams(d.TypeParams, visitor)
	for _, param := range d.Params {
		if param != nil {
			walkType(param.Type, visitor)
		}
	}
	walkType(d.Result, visitor)
	walkConstraints(d.Where, visitor)
	walkBlock(d.Body, visitor)
}

func walkAttrs(attrs []*Attr, visitor Visitor) {
	for _, attr := range attrs {
		if attr == nil {
			continue
		}
		if visitor.Attr != nil {
			visitor.Attr(attr)
		}
	}
}

func walkTypeParams(params []*TypeParam, visitor Visitor) {
	for _, param := range params {
		if param == nil {
			continue
		}
		walkType(param.Type, visitor)
		for _, bound := range param.Bounds {
			walkTraitRef(bound, visitor)
		}
	}
}

func walkConstraints(constraints []*Constraint, visitor Visitor) {
	for _, constraint := range constraints {
		if constraint == nil {
			continue
		}
		walkType(constraint.Type, visitor)
		for _, bound := range constraint.Bounds {
			walkTraitRef(bound, visitor)
		}
	}
}

func walkTraitRef(ref *TraitRef, visitor Visitor) {
	if ref == nil {
		return
	}
	if visitor.TraitRef != nil {
		visitor.TraitRef(ref)
	}
	for _, arg := range ref.Args {
		walkType(arg, visitor)
	}
}

func walkBlock(block *Block, visitor Visitor) {
	if block == nil {
		return
	}
	for _, stmt := range block.Stmts {
		walkStmt(stmt, visitor)
	}
}

func walkStmt(stmt Stmt, visitor Visitor) {
	if stmt == nil {
		return
	}
	if visitor.Stmt != nil {
		visitor.Stmt(stmt)
	}
	switch s := stmt.(type) {
	case *BlockStmt:
		if s != nil {
			walkBlock(s.Block, visitor)
		}
	case *LetStmt:
		if s == nil {
			return
		}
		walkType(s.Type, visitor)
		walkExpr(s.Value, visitor)
	case *BreakStmt:
		if s != nil {
			walkExpr(s.Value, visitor)
		}
	case *ContinueStmt:
	case *ReturnStmt:
		if s != nil {
			walkExpr(s.Value, visitor)
		}
	case *ExprStmt:
		if s != nil {
			walkExpr(s.Value, visitor)
		}
	default:
		panic(fmt.Sprintf("ast.Walk: unsupported statement %T", stmt))
	}
}

func walkType(t TypeExpr, visitor Visitor) {
	if t == nil {
		return
	}
	if visitor.TypeExpr != nil {
		visitor.TypeExpr(t)
	}
	switch typ := t.(type) {
	case *TypeName:
		if typ == nil {
			return
		}
		for _, arg := range typ.Args {
			walkType(arg, visitor)
		}
	case *TypePath:
		if typ == nil {
			return
		}
		for _, arg := range typ.Args {
			walkType(arg, visitor)
		}
	case *RefType:
		if typ == nil {
			return
		}
		walkType(typ.Elem, visitor)
	case *ArrayType:
		if typ == nil {
			return
		}
		walkExpr(typ.Length, visitor)
		walkType(typ.Elem, visitor)
	case *TupleType:
		if typ == nil {
			return
		}
		for _, elem := range typ.Elems {
			walkType(elem, visitor)
		}
	case *FunctionType:
		if typ == nil {
			return
		}
		for _, param := range typ.Params {
			walkType(param, visitor)
		}
		walkType(typ.Result, visitor)
	case *ConstArgExpr:
		if typ != nil {
			walkExpr(typ.Value, visitor)
		}
	default:
		panic(fmt.Sprintf("ast.Walk: unsupported type expression %T", t))
	}
}

func walkExpr(expr Expr, visitor Visitor) {
	if expr == nil {
		return
	}
	if visitor.Expr != nil {
		visitor.Expr(expr)
	}
	switch e := expr.(type) {
	case *IdentExpr:
	case *PathExpr:
		if e != nil {
			for _, arg := range e.TypeArgs {
				walkType(arg, visitor)
			}
		}
	case *IntegerLit:
	case *FloatLit:
	case *CharLit:
	case *StringLit:
	case *BoolLit:
	case *CallExpr:
		if e == nil {
			return
		}
		walkExpr(e.Callee, visitor)
		for _, arg := range e.TypeArgs {
			walkType(arg, visitor)
		}
		for _, arg := range e.Args {
			walkExpr(arg, visitor)
		}
	case *AssignExpr:
		if e == nil {
			return
		}
		walkExpr(e.Target, visitor)
		walkExpr(e.Value, visitor)
	case *BinaryExpr:
		if e == nil {
			return
		}
		walkExpr(e.Left, visitor)
		walkExpr(e.Right, visitor)
	case *UnaryExpr:
		if e != nil {
			walkExpr(e.Operand, visitor)
		}
	case *ConstExpr:
		if e != nil {
			walkExpr(e.Value, visitor)
		}
	case *BorrowExpr:
		if e != nil {
			walkExpr(e.Value, visitor)
		}
	case *DerefExpr:
		if e != nil {
			walkExpr(e.Value, visitor)
		}
	case *BlockExpr:
		if e != nil {
			walkBlock(e.Block, visitor)
		}
	case *IfExpr:
		if e == nil {
			return
		}
		walkExpr(e.Cond, visitor)
		walkBlock(e.Then, visitor)
		walkExpr(e.Else, visitor)
	case *ForExpr:
		if e == nil {
			return
		}
		walkExpr(e.Cond, visitor)
		walkExpr(e.Iter, visitor)
		walkBlock(e.Body, visitor)
	case *MatchExpr:
		if e == nil {
			return
		}
		walkExpr(e.Scrutinee, visitor)
		for _, arm := range e.Arms {
			if arm == nil {
				continue
			}
			walkPattern(arm.Pattern, visitor)
			walkExpr(arm.Value, visitor)
		}
	case *FnExpr:
		if e == nil {
			return
		}
		for _, param := range e.Params {
			if param != nil {
				walkType(param.Type, visitor)
			}
		}
		walkType(e.Result, visitor)
		walkBlock(e.Body, visitor)
	case *CastExpr:
		if e == nil {
			return
		}
		walkExpr(e.Value, visitor)
		walkType(e.Type, visitor)
	case *IndexExpr:
		if e == nil {
			return
		}
		walkExpr(e.Base, visitor)
		walkExpr(e.Index, visitor)
	case *ArrayLit:
		if e == nil {
			return
		}
		for _, elem := range e.Elems {
			walkExpr(elem, visitor)
		}
	case *TupleLit:
		if e == nil {
			return
		}
		for _, elem := range e.Elems {
			walkExpr(elem, visitor)
		}
	case *StructLit:
		if e == nil {
			return
		}
		for _, arg := range e.TypeArgs {
			walkType(arg, visitor)
		}
		for _, field := range e.Fields {
			if field != nil {
				walkExpr(field.Value, visitor)
			}
		}
	case *FieldExpr:
		if e != nil {
			walkExpr(e.Base, visitor)
		}
	case *GroupExpr:
		if e != nil {
			walkExpr(e.Value, visitor)
		}
	case *TryExpr:
		if e != nil {
			walkExpr(e.Value, visitor)
		}
	default:
		panic(fmt.Sprintf("ast.Walk: unsupported expression %T", expr))
	}
}

func walkPattern(pattern Pattern, visitor Visitor) {
	if pattern == nil {
		return
	}
	if visitor.Pattern != nil {
		visitor.Pattern(pattern)
	}
	switch p := pattern.(type) {
	case *WildcardPattern:
	case *IdentPattern:
	case *LiteralPattern:
	case *TuplePattern:
		if p != nil {
			for _, elem := range p.Elems {
				walkPattern(elem, visitor)
			}
		}
	case *VariantPattern:
		if p != nil {
			for _, arg := range p.Args {
				walkPattern(arg, visitor)
			}
		}
	default:
		panic(fmt.Sprintf("ast.Walk: unsupported pattern %T", pattern))
	}
}
