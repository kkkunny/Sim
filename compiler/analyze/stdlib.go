package analyze

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/prelude"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
)

func (a *Analyzer) isStdPackage() bool {
	return prelude.IsStdPath(a.packagePath)
}

func (a *Analyzer) isStdPrelude() bool {
	return prelude.IsPreludePath(a.packagePath)
}

// stdAllowsImpl 报告标准库包是否拥有给定 trait 的实现权限（内建类型与内建 trait 归 std 所有）。
func (a *Analyzer) stdAllowsImpl(traitPkg string) bool {
	return a.isStdPackage() && prelude.IsStdPath(traitPkg)
}

func isStdBuiltinInherentTarget(t types.Type) bool {
	switch t.(type) {
	case types.Bool, types.Int, types.Float, types.Str:
		return true
	default:
		return false
	}
}

func topLevelDeclName(decl ast.Decl) (token.Token, bool) {
	switch d := decl.(type) {
	case *ast.FnDecl:
		return d.Name, true
	case *ast.ConstDecl:
		return d.Name, true
	case *ast.LetDecl:
		return d.Name, true
	case *ast.TypeDecl:
		return d.Name, true
	case *ast.TraitDecl:
		return d.Name, true
	default:
		return token.Token{}, false
	}
}

// rejectReservedStdNames 防止用户包重新声明标准库唯一提供的入口（目前为 panic）。
func (a *Analyzer) rejectReservedStdNames(decl ast.Decl) bool {
	tok, ok := topLevelDeclName(decl)
	if !ok || tok.Text != "panic" || a.isStdPrelude() {
		return false
	}
	a.reporter.Report(report.NewError(
		tok.Pos, report.DuplicateDeclaration,
		"`panic` is declared uniquely by the standard library prelude",
	).WithHelp("remove this declaration and call the prelude `panic(msg)` directly"))
	return true
}
