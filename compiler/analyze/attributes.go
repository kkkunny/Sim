package analyze

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

type declAttrInfo struct {
	mustUse       bool
	importPresent bool
	importValid   bool
	importSymbol  string
	exportPresent bool
	exportValid   bool
	exportSymbol  string
	opaquePresent bool
	opaqueValid   bool
	reprC         bool
}

func (a *Analyzer) validateAttrs(attrs []*ast.Attr, decl ast.Decl) declAttrInfo {
	var info declAttrInfo
	var importAttr, exportAttr *ast.Attr
	for _, attr := range attrs {
		if attr == nil {
			continue
		}
		switch attr.Name.Text {
		case "import":
			if importAttr == nil {
				importAttr = attr
			}
		case "export":
			if exportAttr == nil {
				exportAttr = attr
			}
		}
	}
	if importAttr != nil && exportAttr != nil {
		a.reporter.Report(report.NewError(
			exportAttr.Name.Pos, report.ConflictingAttributes,
			"`@export` and `@import` cannot be used together",
		).WithHelp("remove one of the attributes"))
		return declAttrInfo{}
	}
	for _, attr := range attrs {
		if attr == nil {
			continue
		}
		name := attr.Name.Text
		switch name {
		case "must_use":
			if attr.HasArg {
				a.reportAttrArg(attr, "attribute `@must_use` does not take an argument")
				continue
			}
			td, ok := decl.(*ast.TypeDecl)
			if !ok || !isMustUseTarget(td) {
				a.reportAttrTarget(attr, "`@must_use` can only be used on a top-level `type` definition (struct, enum, or nominal newtype)")
				continue
			}
			info.mustUse = true
		case "repr":
			argOK := true
			if !attr.HasArg {
				a.reportAttrMissingArg(attr, "attribute `@repr` requires one argument, for example `@repr(c)`")
				argOK = false
			} else if attr.Arg.Text != "c" {
				a.reportAttrArg(attr, "unsupported argument `%s` for `@repr`; only `c` is supported", attr.Arg.Text)
				argOK = false
			}
			td, ok := decl.(*ast.TypeDecl)
			targetOK := ok && td.Struct != nil
			if !targetOK {
				a.reportAttrTarget(attr, "`@repr(c)` can only be used on a `type Name struct { ... }` declaration")
			}
			if argOK && targetOK {
				info.reprC = true
			}
		case "opaque":
			info.opaquePresent = true
			if attr.HasArg {
				a.reportAttrArg(attr, "attribute `@opaque` does not take an argument")
				continue
			}
			td, ok := decl.(*ast.TypeDecl)
			if !ok || !isOpaqueTarget(td) {
				a.reportAttrTarget(attr, "`@opaque` can only be used on a body-less top-level `type Name` declaration")
				continue
			}
			info.opaqueValid = true
		case "import":
			info.importPresent = true
			argOK := true
			if !attr.HasArg {
				a.reportAttrMissingArg(attr, "attribute `@import` requires one C symbol argument, for example `@import(c_puts)`")
				argOK = false
			}
			if argOK {
				info.importSymbol = attr.Arg.Text
			}
			targetOK := false
			switch d := decl.(type) {
			case *ast.FnDecl:
				if len(d.TypeParams) > 0 {
					a.reportAttrTarget(attr, "`@import` cannot be used on a generic function")
				} else if d.Body == nil {
					targetOK = true
				} else {
					a.reportAttrTarget(attr, "`@import` can only be used on a top-level function without a body or an immutable top-level `let` without an initializer")
				}
			case *ast.LetDecl:
				targetOK = d.Value == nil && !d.Mut
				if !targetOK {
					a.reportAttrTarget(attr, "`@import` can only be used on a top-level function without a body or an immutable top-level `let` without an initializer")
				}
			default:
				a.reportAttrTarget(attr, "`@import` can only be used on a top-level function without a body or an immutable top-level `let` without an initializer")
			}
			symbolOK := true
			if argOK && targetOK {
				symbolOK = a.validateABIAttrSymbol(attr, false)
			}
			info.importValid = argOK && targetOK && symbolOK
		case "export":
			info.exportPresent = true
			argOK := true
			if !attr.HasArg {
				a.reportAttrMissingArg(attr, "attribute `@export` requires one C symbol argument, for example `@export(c_add)`")
				argOK = false
			}
			if argOK {
				info.exportSymbol = attr.Arg.Text
			}
			declFn, ok := decl.(*ast.FnDecl)
			targetOK := false
			if !ok {
				a.reportAttrTarget(attr, "`@export` can only be used on a top-level function with a body")
			} else if len(declFn.TypeParams) > 0 {
				a.reportAttrTarget(attr, "`@export` cannot be used on a generic function")
			} else if declFn.Body == nil {
				a.reportAttrTarget(attr, "`@export` can only be used on a top-level function with a body")
			} else {
				targetOK = true
			}
			symbolOK := true
			if argOK && targetOK {
				symbolOK = a.validateABIAttrSymbol(attr, true)
			}
			info.exportValid = argOK && targetOK && symbolOK
		default:
			pos := attr.Name.Pos
			if attr.Name.Text == "" {
				pos = attr.Position()
			}
			a.reporter.Report(report.NewError(
				pos, report.UnknownAttribute,
				"unknown attribute `@%s`", name,
			).WithHelp("supported attributes are `@must_use`, `@import`, `@export`, `@repr`, and `@opaque`"))
		}
	}
	// 无效属性只报告属性诊断，不产生语义上的 @opaque/@import 存在性，避免抑制缺失体检查。
	info.opaquePresent = info.opaqueValid
	info.importPresent = info.importValid
	return info
}

func isMustUseTarget(td *ast.TypeDecl) bool {
	if td == nil {
		return false
	}
	if td.Struct != nil || td.Enum != nil {
		return true
	}
	return td.Underlying != nil && td.Assign.Kind != token.Assign
}

func isOpaqueTarget(td *ast.TypeDecl) bool {
	if td == nil {
		return false
	}
	return td.Struct == nil && td.Enum == nil && td.Underlying == nil && td.Assign.Kind == 0
}

func (a *Analyzer) reportAttrArg(attr *ast.Attr, format string, args ...any) {
	pos := attr.Position()
	if attr.HasArg {
		pos = attr.Arg.Pos
	}
	a.reporter.Report(report.NewError(pos, report.InvalidAttributeArgument, format, args...))
}

func (a *Analyzer) reportAttrMissingArg(attr *ast.Attr, format string, args ...any) {
	a.reporter.Report(report.NewError(attr.Name.Pos, report.InvalidAttributeArgument, format, args...))
}

func (a *Analyzer) reportAttrTarget(attr *ast.Attr, format string, args ...any) {
	a.reporter.Report(report.NewError(attr.Name.Pos, report.InvalidAttributeTarget, format, args...))
}
