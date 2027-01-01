package hir

import (
	"fmt"
	"sort"
)

// Visitor 在 Walk 遍历到对应 HIR 节点时被调用；为 nil 的回调会被跳过。
// 回调均为前序调用，即先访问父节点，再按字段顺序访问其子节点。
//
// NestedFunctions 控制 FnExpr 是否进入其引用的闭包函数体。分析器通常把闭包
// 登记在 Package.HiddenFunctions 中并逐个函数独立扫描，因此默认不进入嵌套闭包；
// 需要完整遍历整个程序对象图的工具（例如穷举覆盖测试）可以将其设为 true。
type Visitor struct {
	Function        func(*Function)
	Block           func(*Block)
	Stmt            func(Stmt)
	Expr            func(Expr)
	Pattern         func(Pattern)
	Capture         func(*Capture)
	Local           func(*Local)
	NestedFunctions bool
}

// WalkProgram 按依赖顺序遍历 program 中的全部包以及 Main 函数。
// Program.Types 与 Program.Symbols 是类型上下文/符号索引而非 AST 节点，不会被遍历。
func WalkProgram(program *Program, visitor Visitor) {
	if program == nil {
		return
	}
	for _, pkg := range program.Packages {
		walkPackage(pkg, visitor)
	}
	walkFunction(program.Main, visitor)
}

// WalkPackage 遍历包中的全部函数、trait 方法、impl 方法与固有方法。
func WalkPackage(pkg *Package, visitor Visitor) {
	walkPackage(pkg, visitor)
}

// WalkFunction 遍历函数参数局部、函数体与捕获信息。
func WalkFunction(fn *Function, visitor Visitor) {
	walkFunction(fn, visitor)
}

// WalkBlock 遍历语句块及其语句。
func WalkBlock(block *Block, visitor Visitor) {
	walkBlock(block, visitor)
}

// WalkStmt 遍历语句及其子表达式。
func WalkStmt(stmt Stmt, visitor Visitor) {
	walkStmt(stmt, visitor)
}

// WalkExpr 遍历表达式及其子表达式、块与模式。
func WalkExpr(expr Expr, visitor Visitor) {
	walkExpr(expr, visitor)
}

// WalkPattern 遍历模式及其嵌套模式与绑定局部。
func WalkPattern(pattern Pattern, visitor Visitor) {
	walkPattern(pattern, visitor)
}

func walkPackage(pkg *Package, visitor Visitor) {
	if pkg == nil {
		return
	}
	for _, fn := range pkg.Functions {
		walkFunction(fn, visitor)
	}
	for _, fn := range pkg.HiddenFunctions {
		walkFunction(fn, visitor)
	}
	for _, tr := range pkg.Traits {
		if tr == nil {
			continue
		}
		for _, method := range tr.Methods {
			if method != nil {
				walkFunction(method.Fn, visitor)
			}
		}
	}
	for _, impl := range pkg.Impls {
		if impl == nil {
			continue
		}
		// map 遍历顺序不稳定；按方法名排序保证访问顺序确定。
		names := make([]string, 0, len(impl.Methods))
		for name := range impl.Methods {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			method := impl.Methods[name]
			if method != nil {
				walkFunction(method.Fn, visitor)
			}
		}
	}
	for _, method := range pkg.Methods {
		if method != nil {
			walkFunction(method.Fn, visitor)
		}
	}
}

func walkFunction(fn *Function, visitor Visitor) {
	if fn == nil {
		return
	}
	if visitor.Function != nil {
		visitor.Function(fn)
	}
	for _, param := range fn.Params {
		if param != nil {
			walkLocal(param.Local, visitor)
		}
	}
	walkBlock(fn.Body, visitor)
	for _, capture := range fn.Captures {
		walkCapture(capture, visitor)
	}
}

func walkLocal(local *Local, visitor Visitor) {
	if local == nil {
		return
	}
	if visitor.Local != nil {
		visitor.Local(local)
	}
}

func walkCapture(capture *Capture, visitor Visitor) {
	if capture == nil {
		return
	}
	if visitor.Capture != nil {
		visitor.Capture(capture)
	}
	walkLocal(capture.SourceLocal, visitor)
	walkCapture(capture.SourceCapture, visitor)
	walkLocal(capture.OriginLocal, visitor)
	walkLocal(capture.PlaceLocal, visitor)
}

func walkBlock(block *Block, visitor Visitor) {
	if block == nil {
		return
	}
	if visitor.Block != nil {
		visitor.Block(block)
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
		if s != nil {
			walkLocal(s.Local, visitor)
			walkExpr(s.Init, visitor)
		}
	case *DiscardStmt:
		if s != nil {
			walkExpr(s.Value, visitor)
		}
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
		panic(fmt.Sprintf("hir.Walk: unsupported statement %T", stmt))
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
	case *BlockExpr:
		if e != nil {
			walkBlock(e.Block, visitor)
		}
	case *IfExpr:
		if e != nil {
			walkExpr(e.Cond, visitor)
			walkBlock(e.Then, visitor)
			walkExpr(e.Else, visitor)
		}
	case *IntLit:
	case *BoolLit:
	case *FloatLit:
	case *StrLit:
	case *ConstRef:
	case *GlobalRef:
	case *LocalRef:
		if e != nil {
			walkLocal(e.Local, visitor)
		}
	case *FunctionValueExpr:
	case *CallExpr:
		if e != nil {
			walkExpr(e.CalleeValue, visitor)
			for _, arg := range e.Args {
				walkExpr(arg, visitor)
			}
		}
	case *AssignExpr:
		if e != nil {
			walkExpr(e.Target, visitor)
			walkExpr(e.Value, visitor)
		}
	case *BinaryExpr:
		if e != nil {
			walkExpr(e.Left, visitor)
			walkExpr(e.Right, visitor)
		}
	case *ForExpr:
		if e != nil {
			walkExpr(e.Cond, visitor)
			walkBlock(e.Body, visitor)
		}
	case *MatchExpr:
		if e != nil {
			walkExpr(e.Scrutinee, visitor)
			for _, arm := range e.Arms {
				if arm == nil {
					continue
				}
				walkPattern(arm.Pattern, visitor)
				walkExpr(arm.Value, visitor)
			}
		}
	case *LogicalExpr:
		if e != nil {
			walkExpr(e.Left, visitor)
			walkExpr(e.Right, visitor)
		}
	case *IndexExpr:
		if e != nil {
			walkExpr(e.Base, visitor)
			walkExpr(e.Index, visitor)
		}
	case *ArrayLit:
		if e != nil {
			for _, elem := range e.Elems {
				walkExpr(elem, visitor)
			}
		}
	case *TupleLit:
		if e != nil {
			for _, elem := range e.Elems {
				walkExpr(elem, visitor)
			}
		}
	case *StructLit:
		if e != nil {
			for _, field := range e.Fields {
				walkExpr(field, visitor)
			}
		}
	case *EnumLit:
		if e != nil {
			walkExpr(e.Payload, visitor)
		}
	case *FieldExpr:
		if e != nil {
			walkExpr(e.Base, visitor)
		}
	case *BorrowExpr:
		if e != nil {
			walkExpr(e.Value, visitor)
		}
	case *DerefExpr:
		if e != nil {
			walkExpr(e.Value, visitor)
		}
	case *CastExpr:
		if e != nil {
			walkExpr(e.Value, visitor)
		}
	case *UnaryExpr:
		if e != nil {
			walkExpr(e.Operand, visitor)
		}
	case *FnExpr:
		if e != nil && visitor.NestedFunctions {
			walkFunction(e.Function, visitor)
		}
	case *CaptureRef:
		if e != nil {
			walkCapture(e.Capture, visitor)
		}
	default:
		panic(fmt.Sprintf("hir.Walk: unsupported expression %T", expr))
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
	case *BindingPattern:
		if p != nil {
			walkLocal(p.Local, visitor)
		}
	case *LiteralPattern:
	case *TuplePattern:
		if p != nil {
			for _, elem := range p.Elems {
				walkPattern(elem, visitor)
			}
		}
	case *VariantPattern:
		if p != nil {
			walkPattern(p.Payload, visitor)
		}
	default:
		panic(fmt.Sprintf("hir.Walk: unsupported pattern %T", pattern))
	}
}
