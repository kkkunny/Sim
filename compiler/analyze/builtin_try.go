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
	for _, desc := range prelude.GenericEnumDescriptors() {
		if desc.Try == nil {
			continue
		}
		n, _, ok := prelude.GenericInstance(selfType, desc.Name)
		if !ok || len(n.TypeArgs) != desc.Arity() {
			continue
		}
		try := desc.Try
		output := n.TypeArgs[try.OutputArg]
		var residual types.Type
		if try.ResidualArg >= 0 {
			residual = n.TypeArgs[try.ResidualArg]
		} else {
			residual = a.typeCtx.Tuple(nil)
		}
		return a.instantiateBuiltinTry(trait, desc, selfType, output, residual)
	}
	return nil
}

func (a *Analyzer) instantiateBuiltinTry(trait *hir.Trait, desc *prelude.EnumDescriptor, selfType, output, residual types.Type) *hir.TraitImpl {
	pos := reader.Position{}
	try := desc.Try
	if try == nil {
		return nil
	}
	controlDesc, ok := prelude.LookupGenericEnum(try.ControlEnum)
	if !ok {
		return nil
	}
	controlType, ok := prelude.Instantiate(a.typeCtx, controlDesc.Name, []types.Type{output, residual})
	if !ok {
		return nil
	}
	fromResidualIdx, ok := desc.VariantIndex(try.FromResidualVariant)
	if !ok {
		return nil
	}
	controlOkIdx, ok := controlDesc.VariantIndex(try.ControlOkVariant)
	if !ok {
		return nil
	}
	controlFailIdx, ok := controlDesc.VariantIndex(try.ControlFailVariant)
	if !ok {
		return nil
	}
	tryTrait, ok := prelude.LookupBuiltinTrait(prelude.TryTraitName)
	if !ok || len(tryTrait.AssocTypes) < 2 {
		return nil
	}

	selfLocal := &hir.Local{Name: "self", Pos: pos, Type: selfType}
	var branchBody *hir.Block
	if try.BranchIdentity {
		branchBody = returnBlock(pos, &hir.LocalRef{
			Pos: pos, Local: selfLocal, Move: !a.typeCtx.IsCopy(selfType),
		})
	} else {
		branchOkIdx, ok := desc.VariantIndex(try.BranchOkVariant)
		if !ok {
			return nil
		}
		branchFailIdx, ok := desc.VariantIndex(try.BranchFailVariant)
		if !ok {
			return nil
		}
		valueLocal := &hir.Local{Name: "value", Pos: pos, Type: output}
		failArm := &hir.MatchArm{
			Pattern: &hir.VariantPattern{Pos: pos, EnumType: selfType, VariantIndex: branchFailIdx},
			Value: &hir.EnumLit{
				Pos:          pos,
				Type:         controlType,
				VariantIndex: controlFailIdx,
				Payload:      &hir.TupleLit{Pos: pos, Type: residual, Elems: nil},
			},
		}
		okArm := &hir.MatchArm{
			Pattern: &hir.VariantPattern{
				Pos:          pos,
				EnumType:     selfType,
				VariantIndex: branchOkIdx,
				Payload:      &hir.BindingPattern{Pos: pos, Local: valueLocal},
			},
			Value: &hir.EnumLit{
				Pos:          pos,
				Type:         controlType,
				VariantIndex: controlOkIdx,
				Payload:      &hir.LocalRef{Pos: pos, Local: valueLocal},
			},
		}
		branchBody = returnBlock(pos, &hir.MatchExpr{
			Pos:           pos,
			Scrutinee:     &hir.LocalRef{Pos: pos, Local: selfLocal},
			ScrutineeType: selfType,
			Arms:          []*hir.MatchArm{failArm, okArm},
			Type:          controlType,
		})
	}
	branchFn := a.newBuiltinImplFn(
		"Try::branch for "+selfType.String(), controlType,
		[]*hir.Param{{Local: selfLocal, Pos: pos}},
		branchBody,
	)
	residualLocal := &hir.Local{Name: "residual", Pos: pos, Type: residual}
	var fromBody *hir.Block
	if try.BranchIdentity {
		fromBody = returnBlock(pos, &hir.EnumLit{
			Pos:          pos,
			Type:         controlType,
			VariantIndex: controlFailIdx,
			Payload:      &hir.LocalRef{Pos: pos, Local: residualLocal, Move: !a.typeCtx.IsCopy(residual)},
		})
	} else {
		fromBody = returnBlock(pos, &hir.EnumLit{Pos: pos, Type: selfType, VariantIndex: fromResidualIdx})
	}
	fromFn := a.newBuiltinImplFn(
		"Try::from_residual for "+selfType.String(), selfType,
		[]*hir.Param{{Local: residualLocal, Pos: pos}},
		fromBody,
	)
	methods := map[string]*hir.Method{
		prelude.TryBranchMethodName: {
			Fn: branchFn, Name: prelude.TryBranchMethodName, SelfType: selfType, Trait: trait.Key(),
			Receiver: hir.ReceiverValue, PackagePath: a.packagePath,
		},
		prelude.TryFromResidualMethodName: {
			Fn: fromFn, Name: prelude.TryFromResidualMethodName, SelfType: selfType, Trait: trait.Key(),
			Receiver: hir.ReceiverNone, PackagePath: a.packagePath,
		},
	}
	assoc := map[string]types.Type{
		tryTrait.AssocTypes[0]: output,
		tryTrait.AssocTypes[1]: residual,
	}
	return a.registerBuiltinTraitImpl(trait, selfType, methods, assoc)
}
