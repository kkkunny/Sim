package analyze

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/prelude"
	"github.com/kkkunny/Sim/compiler/token"
)

func builtinToken(text string) token.Token {
	return token.Token{Kind: token.Ident, Text: text}
}

func syntheticPreludeGenericType(a *Analyzer, pkg *hir.Package, desc *prelude.EnumDescriptor) *genericType {
	params := make([]*ast.TypeParam, len(desc.TypeParams))
	for i, paramName := range desc.TypeParams {
		params[i] = &ast.TypeParam{Name: builtinToken(paramName)}
	}
	variants := make([]*ast.Variant, len(desc.Variants))
	for i, variant := range desc.Variants {
		astVariant := &ast.Variant{Name: builtinToken(variant.Name)}
		if variant.HasPayload() {
			astVariant.Type = &ast.TypeName{Name: builtinToken(desc.TypeParams[variant.PayloadArg])}
		}
		variants[i] = astVariant
	}
	decl := &ast.TypeDecl{
		Pub:        true,
		Name:       builtinToken(desc.Name),
		TypeParams: params,
		Enum:       &ast.EnumBody{Variants: variants},
	}
	return &genericType{
		owner:   a,
		pkg:     pkg,
		decl:    decl,
		name:    desc.Name,
		params:  params,
		builtin: true,
	}
}

func syntheticPreludeGenericTrait(a *Analyzer, desc *prelude.TraitDescriptor) *genericTrait {
	params := make([]*ast.TypeParam, desc.Arity())
	for i := range params {
		params[i] = &ast.TypeParam{Name: builtinToken(desc.TypeParams[i])}
	}
	decl := &ast.TraitDecl{
		Pub:        true,
		Name:       builtinToken(desc.Name),
		TypeParams: params,
	}
	return &genericTrait{
		owner:       a,
		name:        desc.Name,
		params:      params,
		packagePath: prelude.PackagePath,
		builtin:     true,
		decl:        decl,
	}
}

// populatePreludeBuiltinExports 将 Go 侧实现的 prelude 类型/trait 纳入 std/prelude
// 的导出表，使限定路径、别名导入和通配导入与标准库源码导出一致。
func (a *Analyzer) populatePreludeBuiltinExports(exp *packageExports, pkg *hir.Package) {
	if a == nil || exp == nil || !prelude.IsPreludePath(exp.Path) {
		return
	}
	for _, desc := range prelude.BuiltinTypeDescriptors() {
		if _, ok := exp.Types[desc.Name]; ok {
			continue
		}
		if typ, ok := prelude.BuiltinType(a.typeCtx, desc.Name); ok {
			exp.Types[desc.Name] = exportedType{Type: typ, Pub: true}
		}
	}
	for _, desc := range prelude.GenericEnumDescriptors() {
		if _, ok := exp.GenericTypes[desc.Name]; !ok {
			exp.GenericTypes[desc.Name] = syntheticPreludeGenericType(a, pkg, desc)
		}
	}
	for _, name := range prelude.BuiltinTraitNames() {
		if _, ok := exp.Traits[name]; ok {
			continue
		}
		if trait := a.builtinTrait(name); trait != nil {
			trait.Pub = true
			exp.Traits[name] = trait
		}
	}
	for _, name := range prelude.BuiltinGenericTraitNames() {
		if _, ok := exp.GenericTraits[name]; ok {
			continue
		}
		if desc, ok := prelude.LookupGenericTrait(name); ok {
			exp.GenericTraits[name] = syntheticPreludeGenericTrait(a, desc)
		}
	}
}
