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

func syntheticPreludeGenericType(a *Analyzer, pkg *hir.Package, name string) *genericType {
	paramNames := []string{"T"}
	variants := []*ast.Variant{{Name: builtinToken("None")}}
	if name == "Result" {
		paramNames = []string{"T", "E"}
		variants = []*ast.Variant{
			{Name: builtinToken("Ok"), Type: &ast.TypeName{Name: builtinToken("T")}},
			{Name: builtinToken("Err"), Type: &ast.TypeName{Name: builtinToken("E")}},
		}
	} else {
		variants = []*ast.Variant{
			{Name: builtinToken("None")},
			{Name: builtinToken("Some"), Type: &ast.TypeName{Name: builtinToken("T")}},
		}
	}
	params := make([]*ast.TypeParam, len(paramNames))
	for i, paramName := range paramNames {
		params[i] = &ast.TypeParam{Name: builtinToken(paramName)}
	}
	decl := &ast.TypeDecl{
		Pub:        true,
		Name:       builtinToken(name),
		TypeParams: params,
		Enum:       &ast.EnumBody{Variants: variants},
	}
	return &genericType{
		owner:   a,
		pkg:     pkg,
		decl:    decl,
		name:    name,
		params:  params,
		builtin: true,
	}
}

func syntheticPreludeGenericTrait(a *Analyzer, name string) *genericTrait {
	arity, ok := prelude.BuiltinGenericTraitArity(name)
	if !ok {
		return nil
	}
	params := make([]*ast.TypeParam, arity)
	for i := range params {
		params[i] = &ast.TypeParam{Name: builtinToken("T")}
	}
	decl := &ast.TraitDecl{
		Pub:        true,
		Name:       builtinToken(name),
		TypeParams: params,
	}
	return &genericTrait{
		owner:       a,
		name:        name,
		params:      params,
		packagePath: prelude.PackagePath,
		builtin:     true,
		decl:        decl,
	}
}

// populatePreludeBuiltinExports 将 Go 侧实现的 prelude 类型/trait 纳入 std/prelude
// 的导出表，使限定路径、别名导入和通配导入与标准库源码导出一致。
func (a *Analyzer) populatePreludeBuiltinExports(exp *packageExports, pkg *hir.Package) {
	if a == nil || exp == nil || exp.Path != stdPreludePath() {
		return
	}
	if _, ok := exp.Types["Ordering"]; !ok {
		exp.Types["Ordering"] = exportedType{Type: prelude.Ordering(a.typeCtx), Pub: true}
	}
	for _, name := range []string{"Option", "Result"} {
		if _, ok := exp.GenericTypes[name]; !ok {
			exp.GenericTypes[name] = syntheticPreludeGenericType(a, pkg, name)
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
		if tmpl := syntheticPreludeGenericTrait(a, name); tmpl != nil {
			exp.GenericTraits[name] = tmpl
		}
	}
}
