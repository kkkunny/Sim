package ast

import (
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/token"
)

type File struct {
	Decls []*FnDecl
	EOF   token.Token
}

type FnDecl struct {
	Fn     token.Token
	Name   token.Token
	LParen token.Token
	RParen token.Token
	Body   *Block
}

func (f *FnDecl) Position() reader.Position {
	return reader.Mix(f.Fn.Pos, f.Body.Position())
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
