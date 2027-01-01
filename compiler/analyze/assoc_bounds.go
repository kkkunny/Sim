package analyze

import (
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

type assocTypeCheck struct {
	traitName   string
	assoc       *hir.TraitAssocType
	value       types.Type
	pos         reader.Position
	assumptions *validationAssumptions
}

func (a *Analyzer) queueAssocTypeCheck(target *Analyzer, traitName string, assoc *hir.TraitAssocType, value types.Type, pos reader.Position, assumptions *validationAssumptions) {
	if target == nil {
		target = a
	}
	if target == nil || assoc == nil || len(assoc.Bounds) == 0 || value == nil {
		return
	}
	target.pendingAssocTypeChecks = append(target.pendingAssocTypeChecks, assocTypeCheck{
		traitName:   traitName,
		assoc:       assoc,
		value:       value,
		pos:         pos,
		assumptions: assumptions.clone(),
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
		a.typeAssumptions = check.assumptions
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
		a.typeAssumptions = savedAssumptions
	}
}
