package lower

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/types"
)

type scope struct {
	locals    []*hir.Local
	residuals []residualDrop
}

type loopContext struct {
	breakBlock    lir.BlockID
	continueBlock lir.BlockID
	resultLocal   lir.LocalID
	hasResult     bool
	resultType    types.Type
	scopeBase     int
}

type funcLowerer struct {
	*builder
	l                      *lowerer
	hirFn                  *hir.Function
	locals                 map[*hir.Local]lir.LocalID
	dropTrees              map[*hir.Local]*dropNode
	dropRoots              map[lir.LocalID]*dropNode
	forcePartialDropLocals map[*hir.Local]bool
	tempOwners             map[lir.LocalID]*hir.Local
	freshTemps             map[lir.LocalID]bool
	dropFlagLocals         []dropFlag
	scopes                 []*scope
	loops                  []*loopContext
	envParam               lir.LocalID
	layout                 *closureLayout
}

func (l *lowerer) lowerHIRFunction(fn *hir.Function, lf *lir.Function) {
	fl := &funcLowerer{
		builder:                newBuilder(l, lf),
		l:                      l,
		hirFn:                  fn,
		locals:                 make(map[*hir.Local]lir.LocalID),
		dropTrees:              make(map[*hir.Local]*dropNode),
		dropRoots:              make(map[lir.LocalID]*dropNode),
		forcePartialDropLocals: make(map[*hir.Local]bool),
		tempOwners:             make(map[lir.LocalID]*hir.Local),
		freshTemps:             make(map[lir.LocalID]bool),
	}
	if fn.HiddenEnv {
		lf.HasEnv = true
		if len(fn.Captures) > 0 {
			fl.layout = l.closureLayout(fn)
		}
		envType := l.rawPtrType
		if fl.layout != nil {
			envType = fl.layout.envPtrType
		}
		fl.envParam = fl.newLocal("$env", envType)
		lf.Params = append(lf.Params, fl.envParam)
		if fl.layout != nil {
			root := &dropNode{typ: fl.layout.envStruct}
			for _, capture := range fl.layout.moveCaptures {
				node := fl.layout.moveRoots[capture]
				if node == nil {
					continue
				}
				idx, ok := fl.layout.captureFields[capture]
				if !ok {
					fl.fail("missing env capture field for %s", capture.Name)
				}
				root.children = append(root.children, dropChild{
					step: dropStep{kind: dropPathField, index: idx},
					node: node,
				})
			}
			if len(root.children) > 0 {
				fl.dropRoots[fl.envParam] = root
			}
		}
	}
	stdParams := make([]*hir.Local, 0, len(fn.Params))
	for _, param := range fn.Params {
		if param == nil || param.Local == nil {
			continue
		}
		local := param.Local
		id := fl.newLocal(local.Name, local.Type)
		fl.locals[local] = id
		lf.Params = append(lf.Params, id)
		stdParams = append(stdParams, local)
	}
	if fn.External {
		return
	}
	if fn.Intrinsic != "" {
		fl.start(fl.newBlock("entry"))
		fl.lowerIntrinsic(fn)
		fl.finish()
		return
	}
	entry := fl.newBlock("entry")
	body := fl.newBlock("entry.body")
	fl.start(body)
	root := &scope{}
	fl.scopes = []*scope{root}
	for _, local := range stdParams {
		root.locals = append(root.locals, local)
		fl.ensureLocalDrop(local)
		fl.initLocalDrop(local)
	}
	if fn.Once && len(fn.Captures) > 0 {
		fl.emitOnceCheck(fn.Pos)
	}
	fl.lowerBlock(fn.Body, false, false)
	if !fl.terminated {
		if !isUnitOrNever(lf.Result) {
			fl.unreachable(fn.Pos)
		} else {
			fl.ret(nil, fn.Pos)
		}
	}
	fl.start(entry)
	fl.emitDropFlagInitializers(fn.Pos)
	fl.jump(body, fn.Pos)
	fl.finish()
}

func fnDisplayNameOrName(fn *hir.Function) string {
	if fn == nil {
		return "<nil>"
	}
	if fn.DisplayName != "" {
		return fn.DisplayName
	}
	return fn.Name
}

func (f *funcLowerer) fail(format string, args ...any) {
	panic(lowerError{msg: fmt.Sprintf("function %s: %s", fnDisplayNameOrName(f.hirFn), fmt.Sprintf(format, args...))})
}

func (f *funcLowerer) currentScope() *scope {
	if len(f.scopes) == 0 {
		f.fail("no active scope")
	}
	return f.scopes[len(f.scopes)-1]
}

func (f *funcLowerer) pushScope() {
	f.scopes = append(f.scopes, &scope{})
}

func (f *funcLowerer) popScope() {
	if len(f.scopes) == 0 {
		f.fail("scope underflow")
	}
	f.scopes = f.scopes[:len(f.scopes)-1]
}

func (f *funcLowerer) popTempScope() {
	if !f.terminated {
		f.emitScopeDrops(f.currentScope())
	}
	f.popScope()
}

func (f *funcLowerer) addLocalToScope(local *hir.Local) {
	f.currentScope().locals = append(f.currentScope().locals, local)
}

func (f *funcLowerer) localPlace(local *hir.Local) lir.Place {
	id, ok := f.locals[local]
	if !ok {
		f.fail("unknown local %s", local.Name)
	}
	return lir.LocalPlace(id)
}

func (f *funcLowerer) localType(local *hir.Local) types.Type {
	id, ok := f.locals[local]
	if !ok {
		f.fail("unknown local %s", local.Name)
	}
	return f.fn.LocalType(id)
}

func (f *funcLowerer) newHIRLocal(local *hir.Local, typ types.Type, init lir.Operand, pos reader.Position) {
	id := f.newLocal(local.Name, typ)
	f.locals[local] = id
	place := lir.LocalPlace(id)
	f.assign(place, &lir.Use{Pos: pos, Value: init}, pos)
	f.ensureLocalDrop(local)
	f.initLocalDrop(local)
	f.addLocalToScope(local)
}

func (f *funcLowerer) emitScopeDrops(sc *scope) {
	if sc == nil {
		return
	}
	for i := len(sc.locals) - 1; i >= 0; i-- {
		if f.terminated {
			return
		}
		f.dropLocal(sc.locals[i])
	}
	for _, residual := range sc.residuals {
		if f.terminated {
			return
		}
		if residual.typ == nil || f.l.tctx.IsCopy(residual.typ) || !f.l.needsDrop(residual.typ) {
			continue
		}
		f.emitDropGlueCall(residual.typ, residual.place, residual.pos)
	}
}

func (f *funcLowerer) emitActiveDrops(stop int) {
	for i := len(f.scopes) - 1; i >= stop; i-- {
		if f.terminated {
			return
		}
		f.emitScopeDrops(f.scopes[i])
	}
}

func (f *funcLowerer) lowerBlock(block *hir.Block, scoped bool, wantValue bool) (lir.Operand, bool) {
	if scoped {
		f.pushScope()
	}
	if block == nil {
		if scoped {
			f.popScope()
		}
		return lir.Operand{}, false
	}
	tail := -1
	if wantValue && !isUnitOrNever(block.Type) && len(block.Stmts) > 0 {
		switch block.Stmts[len(block.Stmts)-1].(type) {
		case *hir.ExprStmt, *hir.BlockStmt:
			tail = len(block.Stmts) - 1
		}
	}
	for i, stmt := range block.Stmts {
		if f.terminated {
			break
		}
		if i == tail {
			var op lir.Operand
			var has bool
			switch s := stmt.(type) {
			case *hir.ExprStmt:
				op, has = f.lowerExpr(s.Value)
			case *hir.BlockStmt:
				op, has = f.lowerBlock(s.Block, true, true)
			}
			if !f.terminated {
				f.emitScopeDrops(f.currentScope())
			}
			if scoped {
				f.popScope()
			}
			if f.terminated {
				return lir.Operand{}, false
			}
			return op, has
		}
		f.lowerStmt(stmt)
	}
	if !f.terminated {
		f.emitScopeDrops(f.currentScope())
	}
	if scoped {
		f.popScope()
	}
	return lir.Operand{}, false
}

func (f *funcLowerer) lowerStmt(stmt hir.Stmt) {
	if stmt == nil || f.terminated {
		return
	}
	switch s := stmt.(type) {
	case *hir.BlockStmt:
		f.lowerBlock(s.Block, true, false)
	case *hir.LetStmt:
		f.pushScope()
		op, has := f.lowerExpr(s.Init)
		if f.terminated {
			f.popScope()
			return
		}
		if !has {
			f.popScope()
			f.fail("local %s initializer has no value", s.Local.Name)
		}
		if s.Local == nil {
			f.popScope()
			f.fail("let statement without local")
		}
		// 完整初始化表达式产生的临时所有者在语句结束时释放，结果值随后移入新局部量。
		f.popTempScope()
		f.newHIRLocal(s.Local, s.Local.Type, op, s.Pos)
	case *hir.DiscardStmt:
		f.pushScope()
		op, has := f.lowerExpr(s.Value)
		if f.terminated {
			f.popScope()
			return
		}
		f.popTempScope()
		if !has {
			return
		}
		typ := s.Type
		if typ == nil {
			typ = op.Type
		}
		f.discardOperand(op, typ, s.Pos)
	case *hir.ExprStmt:
		f.pushScope()
		op, has := f.lowerExpr(s.Value)
		if f.terminated {
			f.popScope()
			return
		}
		f.popTempScope()
		if !has {
			return
		}
		typ := s.Type
		if typ == nil {
			typ = op.Type
		}
		f.discardOperand(op, typ, s.Pos)
	case *hir.ReturnStmt:
		var op lir.Operand
		has := false
		if s.Value != nil {
			op, has = f.lowerExpr(s.Value)
			if f.terminated {
				return
			}
		}
		f.emitActiveDrops(0)
		if f.terminated {
			return
		}
		if !isUnitOrNever(f.fn.Result) {
			if !has {
				f.fail("return value has no value")
			}
			value := op
			f.ret(&value, s.Pos)
			return
		}
		f.ret(nil, s.Pos)
	case *hir.BreakStmt:
		if len(f.loops) == 0 {
			f.fail("break outside loop reached lowering")
		}
		loop := f.loops[len(f.loops)-1]
		var op lir.Operand
		has := false
		if s.Value != nil {
			op, has = f.lowerExpr(s.Value)
			if f.terminated {
				return
			}
		}
		if loop.hasResult {
			if !has {
				f.fail("break value has no value")
			}
			dest := lir.LocalPlace(loop.resultLocal)
			f.assign(dest, &lir.Use{Pos: s.Pos, Value: op}, s.Pos)
		}
		f.emitActiveDrops(loop.scopeBase)
		if f.terminated {
			return
		}
		f.jump(loop.breakBlock, s.Pos)
	case *hir.ContinueStmt:
		if len(f.loops) == 0 {
			f.fail("continue outside loop reached lowering")
		}
		loop := f.loops[len(f.loops)-1]
		f.emitActiveDrops(loop.scopeBase)
		if f.terminated {
			return
		}
		f.jump(loop.continueBlock, s.Pos)
	default:
		f.fail("unsupported HIR statement %T", stmt)
	}
}
