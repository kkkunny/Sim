package analyze

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/prelude"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
)

const metaHasTraitName = "has_trait"

func (a *Analyzer) isHasTraitPath(path []token.Token) bool {
	if len(path) == 1 && path[0].Text == metaHasTraitName {
		return true
	}
	if len(path) == 2 && path[1].Text == metaHasTraitName {
		if exp, ok := a.imports[path[0].Text]; ok && prelude.IsMetaPath(exp.Path) {
			return true
		}
	}
	return len(path) == 3 && prelude.IsMetaPath(path[0].Text+"/"+path[1].Text) && path[2].Text == metaHasTraitName
}

func (a *Analyzer) evalTypeValueArgument(expr ast.Expr) types.Type {
	h, typ := a.analyzeExprWith(expr, expectation{typ: types.MetaType{}})
	if h == nil || typ == nil {
		return nil
	}
	if !types.Equal(typ, types.MetaType{}) {
		return nil
	}
	value, err := a.evalConst(h)
	if err != nil {
		a.reportConstEvalError(expr.Position(), "cannot evaluate type value argument", err)
		return nil
	}
	if value.Kind != hir.ConstType || value.Type == nil {
		a.reporter.Report(report.NewError(
			expr.Position(), report.ConstEvalError,
			"expected a type value argument",
		))
		return nil
	}
	return value.Type
}

func (a *Analyzer) resolveTraitNameExpr(expr ast.Expr) *hir.Trait {
	switch e := expr.(type) {
	case *ast.IdentExpr:
		if trait := a.lookupTraitByName(e.Name.Text); trait != nil {
			return trait
		}
		if trait := a.builtinTrait(e.Name.Text); trait != nil {
			return trait
		}
		a.reporter.Report(report.NewError(
			e.Name.Pos, report.UnknownTrait,
			"unknown trait `%s`", e.Name.Text,
		).WithHelp("pass a trait declared in scope to `has_trait`"))
		return nil
	case *ast.PathExpr:
		if len(e.TypeArgs) != 0 {
			a.reporter.Report(report.NewError(
				e.Position(), report.InvalidTypeArguments,
				"`has_trait` does not support generic trait arguments yet",
			))
			return nil
		}
		if len(e.Path) >= 2 {
			if exp, nameTok, ok := a.resolveExternalPackage(e.Path); ok {
				if trait, exists := exp.Traits[nameTok.Text]; exists {
					if !trait.Pub {
						a.reporter.Report(report.NewError(
							e.Position(), report.PrivateItem,
							"trait `%s` in package `%s` is private", nameTok.Text, exp.Path,
						))
						return nil
					}
					return trait
				}
			}
		}
		if len(e.Path) == 1 {
			if trait := a.lookupTraitByName(e.Path[0].Text); trait != nil {
				return trait
			}
			if trait := a.builtinTrait(e.Path[0].Text); trait != nil {
				return trait
			}
		}
		a.reporter.Report(report.NewError(
			e.Position(), report.UnknownTrait,
			"unknown trait `%s`", joinTokenText(e.Path, "::"),
		).WithHelp("pass a trait declared in scope to `has_trait`"))
		return nil
	default:
		a.reporter.Report(report.NewError(
			expr.Position(), report.ConstEvalError,
			"second argument of `has_trait` must name a trait",
		))
		return nil
	}
}

func (a *Analyzer) tryAnalyzeMetaBuiltinCall(expr *ast.CallExpr, path []token.Token) (hir.Expr, types.Type, bool) {
	if !a.isHasTraitPath(path) {
		return nil, nil, false
	}
	if len(callTypeArgs(expr)) != 0 {
		a.reporter.Report(report.NewError(
			expr.Position(), report.InvalidTypeArguments,
			"`has_trait` does not take generic arguments",
		))
		return nil, nil, true
	}
	if !a.inCompileTimeContext() {
		a.reporter.Report(report.NewError(
			expr.Position(), report.ConstEvalError,
			"`has_trait` can only be used in a compile-time context",
		).WithHelp("use it in `const` initializers, `if const` conditions, or type-level functions"))
		return nil, nil, true
	}
	if len(expr.Args) != 2 {
		a.reporter.Report(report.NewError(
			expr.Position(), report.ArgumentCount,
			"`has_trait` expects 2 argument(s), found %d", len(expr.Args),
		).WithHelp("write `has_trait(T, Trait)`"))
		return nil, nil, true
	}
	target := a.evalTypeValueArgument(expr.Args[0])
	if target == nil {
		return nil, nil, true
	}
	trait := a.resolveTraitNameExpr(expr.Args[1])
	if trait == nil {
		return nil, nil, true
	}
	implemented := a.typeImplementsTrait(trait, target)
	return &hir.ConstRef{
		Pos:   expr.Position(),
		Type:  types.BoolType,
		Value: hir.ConstValue{Kind: hir.ConstBool, Bool: implemented},
	}, types.BoolType, true
}
