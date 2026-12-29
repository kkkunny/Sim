package analyze

import (
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/prelude"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/types"
)

func returnBlock(pos reader.Position, value hir.Expr) *hir.Block {
	return &hir.Block{
		Pos:   pos,
		Type:  types.NeverType,
		Stmts: []hir.Stmt{&hir.ReturnStmt{Pos: pos, Value: value}},
	}
}

func (a *Analyzer) findBuiltinTryImpl(trait *hir.Trait, selfType types.Type) *hir.TraitImpl {
	if n, _, ok := prelude.GenericInstance(selfType, "Option"); ok && len(n.TypeArgs) == 1 {
		output := n.TypeArgs[0]
		residual := a.typeCtx.Tuple(nil)
		return a.instantiateBuiltinTryOption(trait, selfType, output, residual)
	}
	if n, _, ok := prelude.GenericInstance(selfType, "Result"); ok && len(n.TypeArgs) == 2 {
		output := n.TypeArgs[0]
		residual := n.TypeArgs[1]
		return a.instantiateBuiltinTryResult(trait, selfType, output, residual)
	}
	return nil
}

func (a *Analyzer) instantiateBuiltinTryOption(trait *hir.Trait, selfType, output, residual types.Type) *hir.TraitImpl {
	pos := reader.Position{}
	controlType, ok := prelude.Instantiate(a.typeCtx, "Result", []types.Type{output, residual})
	if !ok {
		return nil
	}
	selfLocal := &hir.Local{Name: "self", Pos: pos, Type: selfType}
	selfRef := &hir.LocalRef{Pos: pos, Local: selfLocal}
	valueLocal := &hir.Local{Name: "value", Pos: pos, Type: output}
	noneArm := &hir.MatchArm{
		Pattern: &hir.VariantPattern{Pos: pos, EnumType: selfType, VariantIndex: 0},
		Value: &hir.EnumLit{
			Pos:          pos,
			Type:         controlType,
			VariantIndex: 1,
			Payload:      &hir.TupleLit{Pos: pos, Type: residual, Elems: nil},
		},
	}
	someArm := &hir.MatchArm{
		Pattern: &hir.VariantPattern{
			Pos:          pos,
			EnumType:     selfType,
			VariantIndex: 1,
			Payload:      &hir.BindingPattern{Pos: pos, Local: valueLocal},
		},
		Value: &hir.EnumLit{
			Pos:          pos,
			Type:         controlType,
			VariantIndex: 0,
			Payload:      &hir.LocalRef{Pos: pos, Local: valueLocal},
		},
	}
	branchFn := a.newBuiltinImplFn(
		"Try::branch for "+selfType.String(), controlType,
		[]*hir.Param{{Local: selfLocal, Pos: pos}},
		returnBlock(pos, &hir.MatchExpr{
			Pos:           pos,
			Scrutinee:     selfRef,
			ScrutineeType: selfType,
			Arms:          []*hir.MatchArm{noneArm, someArm},
			Type:          controlType,
		}),
	)
	residualLocal := &hir.Local{Name: "residual", Pos: pos, Type: residual}
	fromFn := a.newBuiltinImplFn(
		"Try::from_residual for "+selfType.String(), selfType,
		[]*hir.Param{{Local: residualLocal, Pos: pos}},
		returnBlock(pos, &hir.EnumLit{Pos: pos, Type: selfType, VariantIndex: 0}),
	)
	methods := map[string]*hir.Method{
		"branch": {
			Fn: branchFn, Name: "branch", SelfType: selfType, Trait: trait.Key(),
			Receiver: hir.ReceiverValue, PackagePath: a.packagePath,
		},
		"from_residual": {
			Fn: fromFn, Name: "from_residual", SelfType: selfType, Trait: trait.Key(),
			Receiver: hir.ReceiverNone, PackagePath: a.packagePath,
		},
	}
	assoc := map[string]types.Type{
		"Output":   output,
		"Residual": residual,
	}
	return a.registerBuiltinTraitImpl(trait, selfType, methods, assoc)
}

func (a *Analyzer) instantiateBuiltinTryResult(trait *hir.Trait, selfType, output, residual types.Type) *hir.TraitImpl {
	pos := reader.Position{}
	controlType, ok := prelude.Instantiate(a.typeCtx, "Result", []types.Type{output, residual})
	if !ok {
		return nil
	}
	selfLocal := &hir.Local{Name: "self", Pos: pos, Type: selfType}
	branchFn := a.newBuiltinImplFn(
		"Try::branch for "+selfType.String(), controlType,
		[]*hir.Param{{Local: selfLocal, Pos: pos}},
		returnBlock(pos, &hir.LocalRef{
			Pos: pos, Local: selfLocal, Move: !a.typeCtx.IsCopy(selfType),
		}),
	)
	residualLocal := &hir.Local{Name: "residual", Pos: pos, Type: residual}
	fromFn := a.newBuiltinImplFn(
		"Try::from_residual for "+selfType.String(), selfType,
		[]*hir.Param{{Local: residualLocal, Pos: pos}},
		returnBlock(pos, &hir.EnumLit{
			Pos:          pos,
			Type:         controlType,
			VariantIndex: 1,
			Payload:      &hir.LocalRef{Pos: pos, Local: residualLocal, Move: !a.typeCtx.IsCopy(residual)},
		}),
	)
	methods := map[string]*hir.Method{
		"branch": {
			Fn: branchFn, Name: "branch", SelfType: selfType, Trait: trait.Key(),
			Receiver: hir.ReceiverValue, PackagePath: a.packagePath,
		},
		"from_residual": {
			Fn: fromFn, Name: "from_residual", SelfType: selfType, Trait: trait.Key(),
			Receiver: hir.ReceiverNone, PackagePath: a.packagePath,
		},
	}
	assoc := map[string]types.Type{
		"Output":   output,
		"Residual": residual,
	}
	return a.registerBuiltinTraitImpl(trait, selfType, methods, assoc)
}
