package hir

import (
	"github.com/kkkunny/Sim/compiler/reader"
)

type Package struct {
	Functions []*Function
}

type Function struct {
	Name    string
	NamePos reader.Position
	Pos     reader.Position
	Body    *Block
}

type Block struct {
	Pos   reader.Position
	Stmts []Stmt
}

type Stmt interface {
	stmtNode()
	Position() reader.Position
}

type BlockStmt struct {
	Block *Block
}

func (*BlockStmt) stmtNode() {}

func (s *BlockStmt) Position() reader.Position { return s.Block.Pos }
