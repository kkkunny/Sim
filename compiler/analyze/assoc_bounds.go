package analyze

import (
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

type assocTypeCheck struct {
	traitName       string
	assoc           *hir.TraitAssocType
	value           types.Type
	pos             reader.Position
	assumptions     *validationAssumptions
	validationOnly  bool
	validationScope uint64
}

func (a *Analyzer) queueAssocTypeCheck(target *Analyzer, traitName string, assoc *hir.TraitAssocType, value types.Type, pos reader.Position, assumptions *validationAssumptions) {
	if target == nil {
		target = a
	}
	if target == nil || assoc == nil || len(assoc.Bounds) == 0 || value == nil {
		return
	}
	provisional := assumptions != nil && assumptions.provisional
	scope := uint64(0)
	if assumptions != nil && assumptions.validationScope != 0 {
		scope = assumptions.validationScope
	}
	if ok, s := a.validationProvenance(); ok {
		provisional = true
		if scope == 0 {
			scope = s
		}
	}
	if target != nil {
		if ok, s := target.validationProvenance(); ok {
			provisional = true
			if scope == 0 {
				scope = s
			}
		}
	}
	cloned := assumptions.clone()
	if cloned != nil && provisional {
		cloned.markProvisional(scope)
	}
	target.pendingAssocTypeChecks = append(target.pendingAssocTypeChecks, assocTypeCheck{
		traitName:       traitName,
		assoc:           assoc,
		value:           value,
		pos:             pos,
		assumptions:     cloned,
		validationOnly:  provisional,
		validationScope: scope,
	})
}

func (a *Analyzer) checkAssociatedTypeBounds() {
	if a == nil || len(a.pendingAssocTypeChecks) == 0 {
		return
	}
	checks := a.pendingAssocTypeChecks
	a.pendingAssocTypeChecks = nil
	for _, check := range checks {
		if check.assoc == nil || check.value == nil {
			continue
		}
		savedAssumptions := a.typeAssumptions
		savedDepth := a.validationOnlyDepth
		savedScopes := a.validationScopeStack
		a.typeAssumptions = check.assumptions
		if check.validationOnly {
			if check.validationScope != 0 {
				a.validationScopeStack = append(append([]uint64(nil), savedScopes...), check.validationScope)
			}
			if a.validationOnlyDepth == 0 {
				a.validationOnlyDepth = 1
			}
			if a.typeAssumptions == nil {
				a.typeAssumptions = newValidationAssumptions()
			}
			a.typeAssumptions.markProvisional(check.validationScope)
		}
		func() {
			defer func() {
				a.typeAssumptions = savedAssumptions
				a.validationOnlyDepth = savedDepth
				a.validationScopeStack = savedScopes
			}()
			for _, boundKey := range check.assoc.Bounds {
				bound := a.traitByKey(boundKey)
				if bound == nil {
					bound = builtinTraitFallback(boundKey)
				}
				if bound == nil {
					continue
				}
				if a.typeImplementsTrait(bound, check.value) {
					continue
				}
				a.reporter.Report(report.NewError(
					check.pos, report.MissingTraitImpl,
					"type `%s` does not implement trait `%s` required by associated type `%s`",
					check.value, bound.Name, check.assoc.Name,
				).WithHelp("implement `%s` for `%s` or change the associated type", bound.Name, check.value))
			}
		}()
	}
}
