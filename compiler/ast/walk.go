package ast

import "fmt"

// Visitor 在 Walk 遍历到对应节点时被调用；为 nil 的回调会被跳过
type Visitor struct {
	Decl     func(Decl)
	Stmt     func(Stmt)
	Expr     func(Expr)
	TypeExpr func(TypeExpr)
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
		for _, param := range d.Params {
			if param != nil {
				walkType(param.Type, visitor)
			}
		}
		if d.Result != nil {
			walkType(d.Result, visitor)
		}
		walkBlock(d.Body, visitor)
	case *ConstDecl:
		if d == nil {
			return
		}
		walkType(d.Type, visitor)
		if d.Value != nil {
			walkExpr(d.Value, visitor)
		}
	case *LetDecl:
		if d == nil {
			return
		}
		walkType(d.Type, visitor)
		if d.Value != nil {
			walkExpr(d.Value, visitor)
		}
	case *UseDecl:
	case *ImplDecl:
		if d == nil {
			return
		}
		if d.Trait != nil {
			for _, arg := range d.Trait.Args {
				walkType(arg, visitor)
			}
		}
		walkType(d.Target, visitor)
		for _, item := range d.Items {
			switch it := item.(type) {
			case *ImplFn:
				if it == nil || it.Decl == nil {
					continue
				}
				for _, param := range it.Decl.Params {
					if param != nil {
						walkType(param.Type, visitor)
					}
				}
				walkType(it.Decl.Result, visitor)
				walkBlock(it.Decl.Body, visitor)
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
		for _, bound := range d.Supertraits {
			for _, arg := range bound.Args {
				walkType(arg, visitor)
			}
		}
		for _, item := range d.Items {
			switch it := item.(type) {
			case *TraitMethod:
				if it == nil || it.Decl == nil {
					continue
				}
				for _, param := range it.Decl.Params {
					if param != nil {
						walkType(param.Type, visitor)
					}
				}
				walkType(it.Decl.Result, visitor)
				walkBlock(it.Decl.Body, visitor)
			case *TraitAssocType:
				if it == nil {
					continue
				}
				for _, bound := range it.Bounds {
					for _, arg := range bound.Args {
						walkType(arg, visitor)
					}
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
		if s.Type != nil {
			walkType(s.Type, visitor)
		}
		if s.Value != nil {
			walkExpr(s.Value, visitor)
		}
	case *BreakStmt:
		if s != nil && s.Value != nil {
			walkExpr(s.Value, visitor)
		}
	case *ContinueStmt:
	case *ReturnStmt:
		if s != nil && s.Value != nil {
			walkExpr(s.Value, visitor)
		}
	case *ExprStmt:
		if s != nil && s.Value != nil {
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
		if typ.Length != nil {
			walkExpr(typ.Length, visitor)
		}
		if typ.Elem != nil {
			walkType(typ.Elem, visitor)
		}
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
		if typ != nil && typ.Value != nil {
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
	case *IntegerLit:
	case *FloatLit:
	case *CharLit:
	case *StringLit:
	case *BoolLit:
	case *CallExpr:
		if e == nil {
			return
		}
		if e.Callee != nil {
			walkExpr(e.Callee, visitor)
		}
		for _, arg := range e.Args {
			if arg != nil {
				walkExpr(arg, visitor)
			}
		}
	case *AssignExpr:
		if e == nil {
			return
		}
		if e.Target != nil {
			walkExpr(e.Target, visitor)
		}
		if e.Value != nil {
			walkExpr(e.Value, visitor)
		}
	case *BinaryExpr:
		if e == nil {
			return
		}
		if e.Left != nil {
			walkExpr(e.Left, visitor)
		}
		if e.Right != nil {
			walkExpr(e.Right, visitor)
		}
	case *UnaryExpr:
		if e == nil {
			return
		}
		if e.Operand != nil {
			walkExpr(e.Operand, visitor)
		}
	case *ConstExpr:
		if e == nil {
			return
		}
		if e.Value != nil {
			walkExpr(e.Value, visitor)
		}
	case *BorrowExpr:
		if e == nil {
			return
		}
		if e.Value != nil {
			walkExpr(e.Value, visitor)
		}
	case *DerefExpr:
		if e == nil {
			return
		}
		if e.Value != nil {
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
		if e.Cond != nil {
			walkExpr(e.Cond, visitor)
		}
		walkBlock(e.Then, visitor)
		if e.Else != nil {
			walkExpr(e.Else, visitor)
		}
	case *ForExpr:
		if e == nil {
			return
		}
		if e.Cond != nil {
			walkExpr(e.Cond, visitor)
		}
		if e.Iter != nil {
			walkExpr(e.Iter, visitor)
		}
		walkBlock(e.Body, visitor)
	case *MatchExpr:
		if e == nil {
			return
		}
		if e.Scrutinee != nil {
			walkExpr(e.Scrutinee, visitor)
		}
		for _, arm := range e.Arms {
			if arm != nil && arm.Value != nil {
				walkExpr(arm.Value, visitor)
			}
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
		if e.Result != nil {
			walkType(e.Result, visitor)
		}
		walkBlock(e.Body, visitor)
	case *CastExpr:
		if e == nil {
			return
		}
		if e.Value != nil {
			walkExpr(e.Value, visitor)
		}
		if e.Type != nil {
			walkType(e.Type, visitor)
		}
	case *IndexExpr:
		if e == nil {
			return
		}
		if e.Base != nil {
			walkExpr(e.Base, visitor)
		}
		if e.Index != nil {
			walkExpr(e.Index, visitor)
		}
	case *ArrayLit:
		if e == nil {
			return
		}
		for _, elem := range e.Elems {
			if elem != nil {
				walkExpr(elem, visitor)
			}
		}
	case *TupleLit:
		if e == nil {
			return
		}
		for _, elem := range e.Elems {
			if elem != nil {
				walkExpr(elem, visitor)
			}
		}
	case *StructLit:
		if e == nil {
			return
		}
		for _, field := range e.Fields {
			if field != nil && field.Value != nil {
				walkExpr(field.Value, visitor)
			}
		}
	case *FieldExpr:
		if e == nil {
			return
		}
		if e.Base != nil {
			walkExpr(e.Base, visitor)
		}
	case *GroupExpr:
		if e != nil && e.Value != nil {
			walkExpr(e.Value, visitor)
		}
	case *TryExpr:
		if e != nil && e.Value != nil {
			walkExpr(e.Value, visitor)
		}
	default:
		panic(fmt.Sprintf("ast.Walk: unsupported expression %T", expr))
	}
}
