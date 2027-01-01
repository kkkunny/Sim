package analyze

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/types"
)

func parseConstExpr(t *testing.T, expr string) ast.Expr {
	t.Helper()
	file := parseArchitectureTestFile(t, "const-expr.sim", "const X: i32 = "+expr+"\n")
	if len(file.Decls) != 1 {
		t.Fatalf("expression %q parsed %d declarations, want 1", expr, len(file.Decls))
	}
	decl, ok := file.Decls[0].(*ast.ConstDecl)
	if !ok || decl.Value == nil {
		t.Fatalf("expression %q parsed decl %T, want *ast.ConstDecl with value", expr, file.Decls[0])
	}
	return decl.Value
}

func TestRound6ExprContainsUnboundConstIsExhaustive(t *testing.T) {
	constParams := map[string]*ast.TypeParam{
		"N": {IsConst: true},
	}
	unbound := []string{
		"N",
		"(N)",
		"const N",
		"-N",
		"N + 1",
		"{ N }",
		"{ let z: i32 = N; z }",
		"if N > 0 { N } else { N }",
		"match N { _ => N }",
		"match N { _ => { let z: i32 = N; z } }",
		"for N > 0 { let z: i32 = N; z }",
		"buf[N]",
		"N.field",
		"x = N",
		"&N",
		"*N",
		"N?",
		"foo::<[N]u8>()",
		"foo::<{N}>()",
		"foo::<Buffer::<{N}>>()",
		"foo(N)",
		"N as usize",
		"[N, N]",
		"(N, N)",
		"P { v: N }",
		"fn() -> i32 { return N }",
	}
	bound := map[string]types.Type{"N": &types.ConstArg{ValueType: types.Usize}}
	for _, source := range unbound {
		expr := parseConstExpr(t, source)
		if !exprContainsUnboundConst(expr, map[string]types.Type{}, constParams) {
			t.Errorf("exprContainsUnboundConst(%q, unbound) = false, want true", source)
		}
		if exprContainsUnboundConst(expr, bound, constParams) {
			t.Errorf("exprContainsUnboundConst(%q, bound) = true, want false", source)
		}
		if exprContainsUnboundConst(expr, map[string]types.Type{}, map[string]*ast.TypeParam{}) {
			t.Errorf("exprContainsUnboundConst(%q, no const params) = true, want false", source)
		}
	}
	notConstRefs := []string{
		"1",
		"x.N",
		`"N"`,
		"{ let y: i32 = 1; y }",
	}
	for _, source := range notConstRefs {
		expr := parseConstExpr(t, source)
		if exprContainsUnboundConst(expr, map[string]types.Type{}, constParams) {
			t.Errorf("exprContainsUnboundConst(%q) = true, want false", source)
		}
	}
}
