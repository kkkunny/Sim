package codegen_test

import (
	"strings"
	"testing"

	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"

	"github.com/kkkunny/Sim/compiler/codegen"
	"github.com/kkkunny/Sim/compiler/hir"
)

func TestGenerateModule(t *testing.T) {
	pkg := &hir.Package{Functions: []*hir.Function{
		{Name: "main", Body: &hir.Block{}},
		{Name: "helper", Body: &hir.Block{Stmts: []hir.Stmt{&hir.BlockStmt{Block: &hir.Block{}}}}},
	}}

	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "test")
	defer module.Close()

	if err := codegen.Generate(ctx, module, pkg); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	text := module.String()

	for _, want := range []string{
		"define internal void @_sim_fn_6d61696e()",
		"define internal void @_sim_fn_68656c706572()",
		"define i32 @main(i32",
		"call void @_sim_fn_6d61696e()",
		"ret i32 0",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("module does not contain %q:\n%s", want, text)
		}
	}
}
