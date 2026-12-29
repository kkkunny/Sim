package lower

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/types"
)

// builder 管理一个 LIR 函数的基本块与局部量构造。
type builder struct {
	l          *lowerer
	fn         *lir.Function
	cur        lir.BlockID
	terminated bool
	tempCount  int
}

func newBuilder(l *lowerer, fn *lir.Function) *builder {
	return &builder{l: l, fn: fn}
}

func (b *builder) fail(format string, args ...any) {
	panic(lowerError{msg: fmt.Sprintf(format, args...)})
}

func (b *builder) newLocal(name string, typ types.Type) lir.LocalID {
	id := lir.LocalID(len(b.fn.Locals))
	b.fn.Locals = append(b.fn.Locals, lir.Local{ID: id, Name: name, Type: typ})
	return id
}

func (b *builder) newTemp(typ types.Type, prefix string) lir.LocalID {
	b.tempCount++
	name := fmt.Sprintf("$%s%d", prefix, b.tempCount)
	return b.newLocal(name, typ)
}

func (b *builder) newBlock(name string) lir.BlockID {
	id := lir.BlockID(len(b.fn.Blocks))
	b.fn.Blocks = append(b.fn.Blocks, &lir.Block{ID: id, Name: name})
	return id
}

func (b *builder) start(id lir.BlockID) {
	if int(id) < 0 || int(id) >= len(b.fn.Blocks) {
		b.fail("unknown block %d", id)
	}
	b.cur = id
	b.terminated = false
}

func (b *builder) block(id lir.BlockID) *lir.Block {
	if int(id) < 0 || int(id) >= len(b.fn.Blocks) {
		b.fail("unknown block %d", id)
	}
	return b.fn.Blocks[id]
}

func (b *builder) emit(inst lir.Inst) {
	if b.terminated {
		b.fail("emit %T after terminator in %s", inst, b.fn.Name)
	}
	block := b.block(b.cur)
	if block.Term != nil {
		b.fail("emit %T into terminated block %s/%s", inst, b.fn.Name, block.Name)
	}
	block.Insts = append(block.Insts, inst)
}

func (b *builder) terminate(term lir.Terminator) {
	if b.terminated {
		b.fail("duplicate terminator %T in %s", term, b.fn.Name)
	}
	block := b.block(b.cur)
	if block.Term != nil {
		b.fail("block %s/%s already has terminator", b.fn.Name, block.Name)
	}
	block.Term = term
	b.terminated = true
}

func (b *builder) jump(id lir.BlockID, pos reader.Position) {
	b.terminate(&lir.Goto{Pos: pos, Target: id})
}

func (b *builder) branch(cond lir.Operand, thenID, elseID lir.BlockID, pos reader.Position) {
	b.terminate(&lir.Branch{Pos: pos, Cond: cond, Then: thenID, Else: elseID})
}

func (b *builder) ret(value *lir.Operand, pos reader.Position) {
	b.terminate(&lir.Return{Pos: pos, Value: value})
}

func (b *builder) trap(pos reader.Position) {
	b.terminate(&lir.Trap{Pos: pos})
}

func (b *builder) unreachable(pos reader.Position) {
	b.terminate(&lir.Unreachable{Pos: pos})
}

func (b *builder) assign(dest lir.Place, rv lir.Rvalue, pos reader.Position) {
	b.emit(&lir.Assign{Pos: pos, Dest: dest, Value: rv})
}

func (b *builder) materialize(rv lir.Rvalue, typ types.Type, pos reader.Position, prefix string) lir.Operand {
	local := b.newTemp(typ, prefix)
	b.assign(lir.LocalPlace(local), rv, pos)
	return lir.PlaceOperand(lir.LocalPlace(local), typ)
}

func (b *builder) materializeUse(op lir.Operand, pos reader.Position, prefix string) lir.Operand {
	return b.materialize(&lir.Use{Pos: pos, Value: op}, op.Type, pos, prefix)
}

func (b *builder) finish() {
	for _, block := range b.fn.Blocks {
		if block.Term == nil {
			block.Term = &lir.Unreachable{Pos: b.fn.Pos}
		}
	}
}

func isUnitOrNever(t types.Type) bool {
	return t == nil || types.Equal(t, types.UnitType) || types.IsNever(t)
}
