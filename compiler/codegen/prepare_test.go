package codegen_test

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/codegen"
	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
)

func TestPreparedProgramGeneratesFullAndPackageModules(t *testing.T) {
	program := frontendProgram(t, `fn helper(x: i32) -> i32 {
    return x + 1
}

fn main() {
    let v: i32 = helper(1)
    v;
    {}
}`)
	prepared, err := codegen.PrepareProgram(program)
	if err != nil {
		t.Fatalf("PrepareProgram: %v", err)
	}
	ctx := llvm.NewContext()
	defer ctx.Close()

	newModule := func(name string) *ir.Module {
		module := ir.NewModule(ctx, name)
		module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
		return module
	}

	full := newModule("full")
	defer full.Close()
	if err := prepared.Generate(ctx, full, codegen.DefaultOptions()); err != nil {
		t.Fatalf("prepared Generate: %v", err)
	}
	if text := full.String(); !strings.Contains(text, "@main(") || !strings.Contains(text, "define internal") {
		t.Fatalf("full module missing expected definitions:\n%s", text)
	}

	var mainPkg *lir.Package
	for _, p := range program.Packages {
		for _, fn := range p.Functions {
			if fn == program.Main {
				mainPkg = p
			}
		}
	}
	if mainPkg == nil {
		t.Fatal("main package not found")
	}
	pkgModule := newModule("pkg")
	defer pkgModule.Close()
	if err := prepared.GeneratePackage(ctx, pkgModule, mainPkg, codegen.DefaultOptions()); err != nil {
		t.Fatalf("prepared GeneratePackage: %v", err)
	}
	if text := pkgModule.String(); !strings.Contains(text, "@main(") {
		t.Fatalf("package module missing main wrapper:\n%s", text)
	}

	if _, err := codegen.PrepareProgram(nil); err == nil || !strings.Contains(err.Error(), "missing LIR program") {
		t.Fatalf("PrepareProgram(nil) error = %v", err)
	}
}
