package codegen_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/codegen"
	"github.com/kkkunny/Sim/compiler/config"
	"github.com/kkkunny/Sim/compiler/driver"
	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/symbol"
	"github.com/kkkunny/Sim/compiler/types"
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

func minimalLIRProgram() (*lir.Program, *lir.Function) {
	mainFn := &lir.Function{
		Symbol: symbol.Key{Name: "main"},
		Result: types.UnitType,
		Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
	}
	return &lir.Program{
		Types:    types.NewContext(),
		Packages: []*lir.Package{{Path: "", Functions: []*lir.Function{mainFn}}},
		Main:     mainFn,
	}, mainFn
}

func TestPrepareProgramAndGenerateRejectNilAndDuplicateEntries(t *testing.T) {
	tests := []struct {
		name      string
		mutate    func(*lir.Program, *lir.Function)
		wantErr   string
		wantFuncs int
	}{
		{
			name: "nil package",
			mutate: func(program *lir.Program, _ *lir.Function) {
				program.Packages = append(program.Packages, nil)
			},
			wantErr:   "is nil",
			wantFuncs: 1,
		},
		{
			name: "nil function",
			mutate: func(program *lir.Program, _ *lir.Function) {
				program.Packages[0].Functions = append(program.Packages[0].Functions, nil)
			},
			wantErr:   "function 1 is nil",
			wantFuncs: 1,
		},
		{
			name: "nil global",
			mutate: func(program *lir.Program, _ *lir.Function) {
				program.Packages[0].Globals = append(program.Packages[0].Globals, nil)
			},
			wantErr:   "global 0 is nil",
			wantFuncs: 1,
		},
		{
			name: "duplicate function symbol",
			mutate: func(program *lir.Program, mainFn *lir.Function) {
				program.Packages[0].Functions = append(program.Packages[0].Functions, &lir.Function{
					Symbol:   mainFn.Symbol,
					Result:   types.UnitType,
					External: true,
				})
			},
			wantErr:   "duplicate",
			wantFuncs: 2,
		},
		{
			name: "duplicate global symbol",
			mutate: func(program *lir.Program, _ *lir.Function) {
				g1 := &lir.Global{Symbol: symbol.Key{Name: "G"}, Type: types.I32}
				g2 := &lir.Global{Symbol: symbol.Key{Name: "G"}, Type: types.I32}
				program.Packages[0].Globals = []*lir.Global{g1, g2}
			},
			wantErr:   "duplicate",
			wantFuncs: 1,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			program, mainFn := minimalLIRProgram()
			tc.mutate(program, mainFn)
			if err := lir.Verify(program); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Verify error = %v, want containing %q", err, tc.wantErr)
			}
			if _, err := codegen.PrepareProgram(program); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("PrepareProgram error = %v, want containing %q", err, tc.wantErr)
			}
			ctx := llvm.NewContext()
			defer ctx.Close()
			module := ir.NewModule(ctx, "invalid")
			defer module.Close()
			module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
			if err := codegen.Generate(ctx, module, program); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Generate error = %v, want containing %q", err, tc.wantErr)
			}
			fns := program.Functions()
			if len(fns) != tc.wantFuncs {
				t.Fatalf("Program.Functions() length = %d, want %d", len(fns), tc.wantFuncs)
			}
			for _, fn := range fns {
				if fn == nil {
					t.Fatal("Program.Functions() retained nil entry")
				}
			}
		})
	}
}

func TestPreparedProgramSharedCallbackTargetsAcrossPackages(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("base/lib.sim", `pub let mut DROPS: i32 = 0

@repr(c)
pub type Payload struct {
    pub x: i64,
}

impl Drop for Payload {
    fn drop(self: &mut Self) {
        DROPS = DROPS + 1
    }
}
`)
	write("cb/lib.sim", `pub fn callback(p: base::Payload) -> i64 {
    return p.x
}
`)
	write("api/lib.sim", `@export(sim_apply_payload)
pub fn apply(cb: (base::Payload) -> i64, p: base::Payload) -> i64 {
    return cb(p)
}
`)
	write("main.sim", `fn main() {
    let r: i64 = api::apply(cb::callback, base::Payload { x: 7 })
    if r != 7 || base::DROPS != 1 {
        let bad: i32 = 1 / 0
        let _ = bad
    }
    {}
}
`)
	session := driver.New(config.Options{ProjectRoot: root})
	hirProgram := session.LoadProgram()
	if hirProgram == nil {
		t.Fatalf("frontend diagnostics: %+v", session.Reporter().Diagnostics())
	}
	program, err := session.Lower(hirProgram)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	prepared, err := codegen.PrepareProgram(program)
	if err != nil {
		t.Fatalf("PrepareProgram: %v", err)
	}
	ctx := llvm.NewContext()
	defer ctx.Close()
	var apiText, mainText string
	for _, pkg := range program.Packages {
		if pkg == nil || (len(pkg.Functions) == 0 && len(pkg.Globals) == 0) {
			continue
		}
		module := ir.NewModule(ctx, pkg.Path)
		module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
		if err := prepared.GeneratePackage(ctx, module, pkg, codegen.DefaultOptions()); err != nil {
			module.Close()
			t.Fatalf("GeneratePackage(%s): %v", pkg.Path, err)
		}
		text := module.String()
		module.Close()
		switch pkg.Path {
		case "api":
			apiText = text
		case "":
			mainText = text
		}
	}
	if !strings.Contains(apiText, "@_sim_abi_cb_") {
		t.Fatalf("api package module missing cached callback wrapper:\n%s", apiText)
	}
	if !strings.Contains(apiText, "@_sim_abi_thunk_") || !strings.Contains(apiText, "@_sim_abi_owns_") {
		t.Fatalf("api package module missing cross-package cached callback ownership target:\n%s", apiText)
	}
	if !strings.Contains(mainText, "@_sim_abi_thunk_") {
		t.Fatalf("main package module missing callback thunk:\n%s", mainText)
	}
}

func TestPrepareProgramAndGenerateRejectTypedNilNodes(t *testing.T) {
	newProgram := func() *lir.Program {
		mainFn := &lir.Function{
			Symbol: symbol.Key{Name: "main"},
			Result: types.UnitType,
			Locals: []lir.Local{{ID: 0, Name: "x", Type: types.I32}},
			Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
		}
		return &lir.Program{
			Types:    types.NewContext(),
			Packages: []*lir.Package{{Path: "", Functions: []*lir.Function{mainFn}}},
			Main:     mainFn,
		}
	}
	cases := []struct {
		name   string
		mutate func(*lir.Program)
		want   string
	}{
		{
			name: "typed nil instruction",
			mutate: func(program *lir.Program) {
				var inst lir.Inst = (*lir.Call)(nil)
				program.Main.Blocks[0].Insts = append(program.Main.Blocks[0].Insts, inst)
			},
			want: "nil instruction",
		},
		{
			name: "typed nil rvalue",
			mutate: func(program *lir.Program) {
				var rv lir.Rvalue = (*lir.Use)(nil)
				program.Main.Blocks[0].Insts = append(program.Main.Blocks[0].Insts, &lir.Assign{
					Dest:  lir.LocalPlace(0),
					Value: rv,
				})
			},
			want: "nil rvalue",
		},
		{
			name: "typed nil terminator",
			mutate: func(program *lir.Program) {
				var term lir.Terminator = (*lir.Goto)(nil)
				program.Main.Blocks[0].Term = term
			},
			want: "nil terminator",
		},
		{
			name: "typed nil operand type",
			mutate: func(program *lir.Program) {
				var typ types.Type = (*types.Struct)(nil)
				program.Main.Blocks[0].Insts = append(program.Main.Blocks[0].Insts, &lir.Assign{
					Dest: lir.LocalPlace(0),
					Value: &lir.Use{Value: lir.Operand{
						Kind:  lir.OperandConst,
						Type:  typ,
						Const: lir.ConstValue{Kind: lir.ConstInt, Int: 1},
					}},
				})
			},
			want: "operand has nil type",
		},
		{
			name: "nested array element typed nil",
			mutate: func(program *lir.Program) {
				program.Main.Locals[0].Type = &types.Array{
					Length: 2,
					Elem:   (*types.Struct)(nil),
				}
			},
			want: "array element has nil type",
		},
		{
			name: "nested struct field typed nil",
			mutate: func(program *lir.Program) {
				program.Main.Locals[0].Type = &types.Struct{
					Fields: []types.StructField{
						{Name: "ok", Type: types.I32},
						{Name: "bad", Type: (*types.Enum)(nil)},
					},
				}
			},
			want: `struct field "bad" has nil type`,
		},
		{
			name: "nested function parameter typed nil",
			mutate: func(program *lir.Program) {
				program.Main.Locals[0].Type = &types.Function{
					Params: []types.Type{types.I32, (*types.Struct)(nil)},
					Result: types.UnitType,
				}
			},
			want: "function parameter 1 has nil type",
		},
		{
			name: "nested function result typed nil",
			mutate: func(program *lir.Program) {
				program.Main.Locals[0].Type = &types.Function{
					Params: []types.Type{types.I32},
					Result: (*types.Struct)(nil),
				}
			},
			want: "function result type is nil",
		},
		{
			name: "nested nominal underlying typed nil",
			mutate: func(program *lir.Program) {
				program.Main.Locals[0].Type = &types.Nominal{
					PackagePath: "main",
					Name:        "BadUnderlying",
					Underlying:  (*types.Struct)(nil),
				}
			},
			want: "nil underlying type",
		},
		{
			name: "nested function result slot typed nil",
			mutate: func(program *lir.Program) {
				program.Main.Result = &types.Array{
					Length: 1,
					Elem:   (*types.Struct)(nil),
				}
			},
			want: "array element has nil type",
		},
		{
			name: "nested global type typed nil",
			mutate: func(program *lir.Program) {
				program.Packages[0].Globals = append(program.Packages[0].Globals, &lir.Global{
					Symbol: symbol.Key{Name: "G"},
					Type: &types.Struct{
						Fields: []types.StructField{{Name: "bad", Type: (*types.Struct)(nil)}},
					},
				})
			},
			want: `struct field "bad" has nil type`,
		},
		{
			name: "nested indirect call signature typed nil",
			mutate: func(program *lir.Program) {
				program.Main.Blocks[0].Insts = append(program.Main.Blocks[0].Insts, &lir.CallIndirect{
					Callee: lir.PlaceOperand(lir.LocalPlace(0), types.I32),
					CalleeType: &types.Function{
						Params: []types.Type{(*types.Struct)(nil)},
						Result: types.UnitType,
					},
					Result: types.UnitType,
				})
			},
			want: "function parameter 0 has nil type",
		},
		{
			name: "nested closure value type typed nil",
			mutate: func(program *lir.Program) {
				program.Main.Blocks[0].Insts = append(program.Main.Blocks[0].Insts, &lir.Assign{
					Dest: lir.LocalPlace(0),
					Value: &lir.ClosureValue{
						Type: &types.Function{
							Params: []types.Type{types.I32},
							Result: (*types.Struct)(nil),
						},
						Env: lir.PlaceOperand(lir.LocalPlace(0), &types.Ptr{}),
					},
				})
			},
			want: "function result type is nil",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			program := newProgram()
			tc.mutate(program)
			if _, err := codegen.PrepareProgram(program); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("PrepareProgram error = %v, want containing %q", err, tc.want)
			}
			ctx := llvm.NewContext()
			defer ctx.Close()
			module := ir.NewModule(ctx, "typed-nil")
			defer module.Close()
			module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
			if err := codegen.Generate(ctx, module, program); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Generate error = %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestPreparedProgramGeneratePackageRejectsPostPrepareEntryChanges(t *testing.T) {
	type fixture struct {
		program *lir.Program
		mainPkg *lir.Package
		libPkg  *lir.Package
		mainFn  *lir.Function
		helper  *lir.Function
		libFn   *lir.Function
		global  *lir.Global
	}
	newFixture := func() *fixture {
		mainFn := &lir.Function{
			Symbol: symbol.Key{Name: "main"},
			Result: types.UnitType,
			Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
		}
		helper := &lir.Function{
			Symbol: symbol.Key{Name: "helper"},
			Result: types.UnitType,
			Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
		}
		libFn := &lir.Function{
			Symbol: symbol.Key{Name: "lib_fn"},
			Result: types.UnitType,
			Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
		}
		global := &lir.Global{Symbol: symbol.Key{Name: "G"}, Type: types.I32}
		mainPkg := &lir.Package{Path: "", Functions: []*lir.Function{mainFn, helper}}
		libPkg := &lir.Package{
			Path:      "lib",
			Functions: []*lir.Function{libFn},
			Globals:   []*lir.Global{global},
		}
		program := &lir.Program{
			Types:    types.NewContext(),
			Packages: []*lir.Package{mainPkg, libPkg},
			Main:     mainFn,
		}
		return &fixture{
			program: program,
			mainPkg: mainPkg,
			libPkg:  libPkg,
			mainFn:  mainFn,
			helper:  helper,
			libFn:   libFn,
			global:  global,
		}
	}
	tests := []struct {
		name   string
		mutate func(*fixture)
		target func(*fixture) *lir.Package
		want   string
	}{
		{
			name: "removed main function",
			mutate: func(f *fixture) {
				f.mainPkg.Functions = []*lir.Function{f.helper}
			},
			target: func(f *fixture) *lir.Package { return f.mainPkg },
			want:   "missing prepared function main",
		},
		{
			name: "removed helper function",
			mutate: func(f *fixture) {
				f.mainPkg.Functions = []*lir.Function{f.mainFn}
			},
			target: func(f *fixture) *lir.Package { return f.mainPkg },
			want:   "missing prepared function helper",
		},
		{
			name: "removed global",
			mutate: func(f *fixture) {
				f.libPkg.Globals = nil
			},
			target: func(f *fixture) *lir.Package { return f.libPkg },
			want:   "missing prepared global G",
		},
		{
			name: "changed package path",
			mutate: func(f *fixture) {
				f.mainPkg.Path = "renamed"
			},
			target: func(f *fixture) *lir.Package { return f.mainPkg },
			want:   "path changed",
		},
		{
			name: "moved function removed from source package",
			mutate: func(f *fixture) {
				f.mainPkg.Functions = []*lir.Function{f.mainFn}
				f.libPkg.Functions = []*lir.Function{f.libFn, f.helper}
			},
			target: func(f *fixture) *lir.Package { return f.mainPkg },
			want:   "missing prepared function helper",
		},
		{
			name: "moved function added to destination package",
			mutate: func(f *fixture) {
				f.mainPkg.Functions = []*lir.Function{f.mainFn}
				f.libPkg.Functions = []*lir.Function{f.libFn, f.helper}
			},
			target: func(f *fixture) *lir.Package { return f.libPkg },
			want:   "unexpected function helper",
		},
		{
			name: "moved global removed from source package",
			mutate: func(f *fixture) {
				f.libPkg.Globals = nil
				f.mainPkg.Globals = []*lir.Global{f.global}
			},
			target: func(f *fixture) *lir.Package { return f.libPkg },
			want:   "missing prepared global G",
		},
		{
			name: "moved global added to destination package",
			mutate: func(f *fixture) {
				f.libPkg.Globals = nil
				f.mainPkg.Globals = []*lir.Global{f.global}
			},
			target: func(f *fixture) *lir.Package { return f.mainPkg },
			want:   "unexpected global G",
		},
		{
			name: "added function from another package",
			mutate: func(f *fixture) {
				f.mainPkg.Functions = append(f.mainPkg.Functions, f.libFn)
			},
			target: func(f *fixture) *lir.Package { return f.mainPkg },
			want:   "unexpected function lib_fn",
		},
		{
			name: "reordered functions",
			mutate: func(f *fixture) {
				f.mainPkg.Functions = []*lir.Function{f.helper, f.mainFn}
			},
			target: func(f *fixture) *lir.Package { return f.mainPkg },
			want:   "reordered",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture()
			prepared, err := codegen.PrepareProgram(f.program)
			if err != nil {
				t.Fatalf("PrepareProgram: %v", err)
			}
			tc.mutate(f)
			ctx := llvm.NewContext()
			defer ctx.Close()
			module := ir.NewModule(ctx, "post-prepare")
			defer module.Close()
			module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
			if err := prepared.GeneratePackage(ctx, module, tc.target(f), codegen.DefaultOptions()); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("GeneratePackage error = %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestPreparedProgramGeneratePackageRejectsInvalidPackage(t *testing.T) {
	program, mainFn := minimalLIRProgram()
	mainPkg := program.Packages[0]
	prepared, err := codegen.PrepareProgram(program)
	if err != nil {
		t.Fatalf("PrepareProgram: %v", err)
	}
	ctx := llvm.NewContext()
	defer ctx.Close()
	newModule := func() *ir.Module {
		module := ir.NewModule(ctx, "invalid-package")
		module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
		return module
	}

	foreign := &lir.Package{Path: "", Functions: []*lir.Function{mainFn}}
	module := newModule()
	if err := prepared.GeneratePackage(ctx, module, foreign, codegen.DefaultOptions()); err == nil || !strings.Contains(err.Error(), "foreign") {
		t.Fatalf("foreign package error = %v, want foreign package rejection", err)
	}
	module.Close()

	module = newModule()
	if err := prepared.GeneratePackage(ctx, module, nil, codegen.DefaultOptions()); err == nil || !strings.Contains(err.Error(), "missing LIR package") {
		t.Fatalf("nil package error = %v, want missing package rejection", err)
	}
	module.Close()

	tests := []struct {
		name    string
		mutate  func()
		restore func()
		want    string
	}{
		{
			name: "nil function",
			mutate: func() {
				mainPkg.Functions = append(mainPkg.Functions, nil)
			},
			restore: func() { mainPkg.Functions = mainPkg.Functions[:len(mainPkg.Functions)-1] },
			want:    "function 1 is nil",
		},
		{
			name: "nil global",
			mutate: func() {
				mainPkg.Globals = append(mainPkg.Globals, nil)
			},
			restore: func() { mainPkg.Globals = mainPkg.Globals[:len(mainPkg.Globals)-1] },
			want:    "global 0 is nil",
		},
		{
			name: "duplicate function symbol with different export",
			mutate: func() {
				mainPkg.Functions = append(mainPkg.Functions, &lir.Function{
					Symbol:       mainFn.Symbol,
					ExportSymbol: "other_export",
					Result:       types.UnitType,
					External:     true,
				})
			},
			restore: func() { mainPkg.Functions = mainPkg.Functions[:len(mainPkg.Functions)-1] },
			want:    "duplicate LIR function",
		},
		{
			name: "duplicate global symbol",
			mutate: func() {
				g1 := &lir.Global{Symbol: symbol.Key{Name: "G"}, Type: types.I32}
				g2 := &lir.Global{Symbol: symbol.Key{Name: "G"}, Type: types.I32}
				mainPkg.Globals = []*lir.Global{g1, g2}
			},
			restore: func() { mainPkg.Globals = nil },
			want:    "duplicate LIR global",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.mutate()
			defer tc.restore()
			module := newModule()
			defer module.Close()
			if err := prepared.GeneratePackage(ctx, module, mainPkg, codegen.DefaultOptions()); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("GeneratePackage error = %v, want containing %q", err, tc.want)
			}
		})
	}
}
