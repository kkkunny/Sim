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

func TestPreparedProgramGenerateRejectsPostPrepareProgramChanges(t *testing.T) {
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
		libPkg := &lir.Package{Path: "lib", Functions: []*lir.Function{libFn}, Globals: []*lir.Global{global}}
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
		want   string
	}{
		{
			name:   "removed function",
			mutate: func(f *fixture) { f.mainPkg.Functions = []*lir.Function{f.mainFn} },
			want:   "missing prepared function helper",
		},
		{
			name: "added function",
			mutate: func(f *fixture) {
				extra := &lir.Function{
					Symbol: symbol.Key{Name: "extra"},
					Result: types.UnitType,
					Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
				}
				f.mainPkg.Functions = append(f.mainPkg.Functions, extra)
			},
			want: "unexpected function extra",
		},
		{
			name:   "added package",
			mutate: func(f *fixture) { f.program.Packages = append(f.program.Packages, &lir.Package{Path: "extra"}) },
			want:   "package list changed after prepare",
		},
		{
			name:   "removed package",
			mutate: func(f *fixture) { f.program.Packages = f.program.Packages[:1] },
			want:   "package list changed after prepare",
		},
		{
			name:   "reordered packages",
			mutate: func(f *fixture) { f.program.Packages = []*lir.Package{f.libPkg, f.mainPkg} },
			want:   "package list changed after prepare",
		},
		{
			name:   "changed main pointer",
			mutate: func(f *fixture) { f.program.Main = f.helper },
			want:   "main function changed after prepare",
		},
		{
			name:   "removed main function",
			mutate: func(f *fixture) { f.mainPkg.Functions = []*lir.Function{f.helper} },
			want:   "missing prepared function main",
		},
		{
			name:   "removed global",
			mutate: func(f *fixture) { f.libPkg.Globals = nil },
			want:   "missing prepared global G",
		},
		{
			name: "added global",
			mutate: func(f *fixture) {
				f.mainPkg.Globals = append(f.mainPkg.Globals, &lir.Global{Symbol: symbol.Key{Name: "G2"}, Type: types.I32})
			},
			want: "unexpected global G2",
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
			module := ir.NewModule(ctx, "generate")
			defer module.Close()
			module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
			if err := prepared.Generate(ctx, module, codegen.DefaultOptions()); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Generate error = %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestPreparedProgramRejectsPostPrepareInPlaceMutations(t *testing.T) {
	type fixture struct {
		program *lir.Program
		mainPkg *lir.Package
		mainFn  *lir.Function
		global  *lir.Global
	}
	newFixture := func() *fixture {
		mainFn := &lir.Function{
			Symbol: symbol.Key{Name: "main"},
			Result: types.UnitType,
			Locals: []lir.Local{{ID: 0, Name: "x", Type: types.I32}},
			Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
		}
		global := &lir.Global{Symbol: symbol.Key{Name: "G"}, Type: types.I32}
		mainPkg := &lir.Package{Path: "", Functions: []*lir.Function{mainFn}, Globals: []*lir.Global{global}}
		program := &lir.Program{
			Types:    types.NewContext(),
			Packages: []*lir.Package{mainPkg},
			Main:     mainFn,
		}
		return &fixture{program: program, mainPkg: mainPkg, mainFn: mainFn, global: global}
	}
	tests := []struct {
		name   string
		mutate func(*fixture)
		want   string
	}{
		{
			name: "typed nil local type",
			mutate: func(f *fixture) {
				var typ types.Type = (*types.Struct)(nil)
				f.mainFn.Locals[0].Type = typ
			},
			want: "nil type",
		},
		{
			name: "nested unit local type",
			mutate: func(f *fixture) {
				f.mainFn.Locals[0].Type = &types.Struct{
					Fields: []types.StructField{{Name: "bad", Type: types.UnitType}},
				}
			},
			want: "not storable",
		},
		{
			name:   "changed export symbol",
			mutate: func(f *fixture) { f.mainFn.ExportSymbol = "exported_after_prepare" },
			want:   "ExportSymbol changed after prepare",
		},
		{
			name:   "changed import symbol",
			mutate: func(f *fixture) { f.mainFn.ImportSymbol = "imported_after_prepare" },
			want:   "ImportSymbol changed after prepare",
		},
		{
			name:   "changed result type",
			mutate: func(f *fixture) { f.mainFn.Result = types.I32 },
			want:   "Result type changed after prepare",
		},
		{
			name:   "changed external flag",
			mutate: func(f *fixture) { f.mainFn.External = true },
			want:   "External changed after prepare",
		},
		{
			name:   "changed has env flag",
			mutate: func(f *fixture) { f.mainFn.HasEnv = true },
			want:   "HasEnv changed after prepare",
		},
		{
			name:   "changed global type",
			mutate: func(f *fixture) { f.global.Type = types.BoolType },
			want:   "global G Type changed after prepare",
		},
		{
			name: "typed nil global type",
			mutate: func(f *fixture) {
				var typ types.Type = (*types.Array)(nil)
				f.global.Type = typ
			},
			want: "has nil type",
		},
		{
			name:   "changed global external flag",
			mutate: func(f *fixture) { f.global.External = true },
			want:   "global G External changed after prepare",
		},
		{
			name: "changed global initializer flag",
			mutate: func(f *fixture) {
				f.global.HasInit = true
				f.global.Init = lir.ConstValue{Kind: lir.ConstInt, Int: 7}
			},
			want: "global G HasInit changed after prepare",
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
			newModule := func(name string) *ir.Module {
				module := ir.NewModule(ctx, name)
				module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
				return module
			}
			module := newModule("generate")
			if err := prepared.Generate(ctx, module, codegen.DefaultOptions()); err == nil || !strings.Contains(err.Error(), tc.want) {
				module.Close()
				t.Fatalf("Generate error = %v, want containing %q", err, tc.want)
			}
			module.Close()
			pkgModule := newModule("package")
			if err := prepared.GeneratePackage(ctx, pkgModule, f.mainPkg, codegen.DefaultOptions()); err == nil || !strings.Contains(err.Error(), tc.want) {
				pkgModule.Close()
				t.Fatalf("GeneratePackage error = %v, want containing %q", err, tc.want)
			}
			pkgModule.Close()
		})
	}
}

func TestPreparedProgramRejectsPostPrepareABICallbackTargetChanges(t *testing.T) {
	newFixture := func() (*lir.Program, *lir.Function) {
		tctx := types.NewContext()
		cbSig := tctx.Function([]types.Type{types.I32}, types.I32)
		ret := lir.PlaceOperand(lir.LocalPlace(0), types.I32)
		cbA := &lir.Function{
			Symbol: symbol.Key{Name: "cb_a"},
			Result: types.I32,
			Locals: []lir.Local{{ID: 0, Name: "x", Type: types.I32}},
			Params: []lir.LocalID{0},
			Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{Value: &ret}}},
		}
		cbB := &lir.Function{
			Symbol: symbol.Key{Name: "cb_b"},
			Result: types.I32,
			Locals: []lir.Local{{ID: 0, Name: "x", Type: types.I32}},
			Params: []lir.LocalID{0},
			Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{Value: &ret}}},
		}
		apply := &lir.Function{
			Symbol:       symbol.Key{Name: "apply"},
			Name:         "apply",
			External:     true,
			ImportSymbol: "sim_apply",
			Result:       types.I32,
			Locals:       []lir.Local{{ID: 0, Name: "cb", Type: cbSig}},
			Params:       []lir.LocalID{0},
		}
		mainFn := &lir.Function{
			Symbol: symbol.Key{Name: "main"},
			Result: types.UnitType,
			Locals: []lir.Local{{ID: 0, Name: "r", Type: types.I32}},
			Blocks: []*lir.Block{{
				ID:   0,
				Name: "entry",
				Insts: []lir.Inst{
					&lir.Call{
						Callee: apply.Symbol,
						Args:   []lir.Operand{lir.FunctionOperand(cbA.Symbol, cbSig)},
						Dest:   func() *lir.Place { p := lir.LocalPlace(0); return &p }(),
						Result: types.I32,
					},
				},
				Term: &lir.Return{},
			}},
		}
		program := &lir.Program{
			Types:    tctx,
			Packages: []*lir.Package{{Path: "", Functions: []*lir.Function{cbA, cbB, apply, mainFn}}},
			Main:     mainFn,
		}
		if err := lir.Verify(program); err != nil {
			t.Fatalf("callback fixture invalid: %v", err)
		}
		return program, mainFn
	}
	tests := []struct {
		name   string
		mutate func(*lir.Program, *lir.Function)
		want   string
	}{
		{
			name: "added callback target",
			mutate: func(program *lir.Program, mainFn *lir.Function) {
				tctx := program.Types
				cbSig := tctx.Function([]types.Type{types.I32}, types.I32)
				mainFn.Blocks[0].Insts = append(mainFn.Blocks[0].Insts, &lir.Call{
					Callee: symbol.Key{Name: "apply"},
					Args:   []lir.Operand{lir.FunctionOperand(symbol.Key{Name: "cb_b"}, cbSig)},
					Result: types.I32,
				})
			},
			want: "ABI callback targets changed after prepare",
		},
		{
			name: "removed callback target",
			mutate: func(_ *lir.Program, mainFn *lir.Function) {
				mainFn.Blocks[0].Insts[0].(*lir.Call).Args = nil
			},
			want: "ABI callback targets changed after prepare",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			program, mainFn := newFixture()
			prepared, err := codegen.PrepareProgram(program)
			if err != nil {
				t.Fatalf("PrepareProgram: %v", err)
			}
			tc.mutate(program, mainFn)
			ctx := llvm.NewContext()
			defer ctx.Close()
			module := ir.NewModule(ctx, "abi-callback-change")
			module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
			if err := prepared.Generate(ctx, module, codegen.DefaultOptions()); err == nil || !strings.Contains(err.Error(), tc.want) {
				module.Close()
				t.Fatalf("Generate error = %v, want containing %q", err, tc.want)
			}
			module.Close()
			pkgModule := ir.NewModule(ctx, "abi-callback-change-pkg")
			pkgModule.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
			if err := prepared.GeneratePackage(ctx, pkgModule, program.Packages[0], codegen.DefaultOptions()); err == nil || !strings.Contains(err.Error(), tc.want) {
				pkgModule.Close()
				t.Fatalf("GeneratePackage error = %v, want containing %q", err, tc.want)
			}
			pkgModule.Close()
			if err := prepared.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate error = %v, want containing %q", err, tc.want)
			}
			validatedModule := ir.NewModule(ctx, "abi-callback-change-validated")
			validatedModule.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
			if err := prepared.GeneratePackageValidated(ctx, validatedModule, program.Packages[0], codegen.DefaultOptions()); err == nil || !strings.Contains(err.Error(), tc.want) {
				validatedModule.Close()
				t.Fatalf("GeneratePackageValidated error = %v, want containing %q", err, tc.want)
			}
			validatedModule.Close()
		})
	}
}

func TestPrepareProgramRejectsNestedNonStorableAndAbstractTypes(t *testing.T) {
	newProgram := func(localType func(*types.Context) types.Type) *lir.Program {
		tctx := types.NewContext()
		mainFn := &lir.Function{
			Symbol: symbol.Key{Name: "main"},
			Result: types.UnitType,
			Locals: []lir.Local{{ID: 0, Name: "bad", Type: localType(tctx)}},
			Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
		}
		return &lir.Program{
			Types:    tctx,
			Packages: []*lir.Package{{Path: "", Functions: []*lir.Function{mainFn}}},
			Main:     mainFn,
		}
	}
	tests := []struct {
		name string
		typ  func(*types.Context) types.Type
		want string
	}{
		{
			name: "struct unit field",
			typ: func(*types.Context) types.Type {
				return &types.Struct{Fields: []types.StructField{{Name: "u", Type: types.UnitType}}}
			},
			want: "not storable",
		},
		{
			name: "struct never field",
			typ: func(*types.Context) types.Type {
				return &types.Struct{Fields: []types.StructField{{Name: "n", Type: types.NeverType}}}
			},
			want: "not storable",
		},
		{
			name: "tuple unit element",
			typ: func(ctx *types.Context) types.Type {
				return ctx.Tuple([]types.Type{types.I32, types.UnitType})
			},
			want: "not storable",
		},
		{
			name: "tuple never element",
			typ: func(ctx *types.Context) types.Type {
				return ctx.Tuple([]types.Type{types.NeverType})
			},
			want: "not storable",
		},
		{
			name: "array unit element",
			typ: func(ctx *types.Context) types.Type {
				return ctx.Array(3, types.UnitType)
			},
			want: "not storable",
		},
		{
			name: "array never element",
			typ: func(ctx *types.Context) types.Type {
				return ctx.Array(2, types.NeverType)
			},
			want: "not storable",
		},
		{
			name: "deep nested non-storable field",
			typ: func(ctx *types.Context) types.Type {
				inner := &types.Struct{Fields: []types.StructField{{Name: "u", Type: types.UnitType}}}
				return ctx.Array(2, ctx.Tuple([]types.Type{inner}))
			},
			want: "not storable",
		},
		{
			name: "self field",
			typ: func(*types.Context) types.Type {
				return &types.Struct{Fields: []types.StructField{{Name: "s", Type: types.SelfType}}}
			},
			want: "abstract type",
		},
		{
			name: "projection field",
			typ: func(*types.Context) types.Type {
				return &types.Array{
					Length: 2,
					Elem:   &types.Projection{Trait: "Iterator", Name: "Item"},
				}
			},
			want: "abstract type",
		},
		{
			name: "compile-time meta type field",
			typ: func(*types.Context) types.Type {
				return &types.Struct{Fields: []types.StructField{{Name: "t", Type: types.MetaType{}}}}
			},
			want: "compile-time type",
		},
		{
			name: "unresolved nonopaque nominal field",
			typ: func(ctx *types.Context) types.Type {
				nominal := ctx.Nominal(types.NominalKey{PackagePath: "main", Name: "Unresolved"})
				return &types.Tuple{Elems: []types.Type{nominal}}
			},
			want: "no underlying type",
		},
		{
			name: "nominal without identity field",
			typ: func(*types.Context) types.Type {
				return &types.Struct{Fields: []types.StructField{{
					Name: "n",
					Type: &types.Nominal{Underlying: types.I32},
				}}}
			},
			want: "without identity",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			program := newProgram(tc.typ)
			if _, err := codegen.PrepareProgram(program); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("PrepareProgram error = %v, want containing %q", err, tc.want)
			}
			ctx := llvm.NewContext()
			defer ctx.Close()
			module := ir.NewModule(ctx, "nested-nonstorable")
			defer module.Close()
			module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
			if err := codegen.Generate(ctx, module, program); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Generate error = %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestPreparedProgramRejectsPostPrepareTypeContextMetadataAndNestedTypeMutations(t *testing.T) {
	type fixture struct {
		program    *lir.Program
		mainPkg    *lir.Package
		mainFn     *lir.Function
		tctx       *types.Context
		nominal    *types.Nominal
		structType *types.Struct
	}
	newFixture := func() *fixture {
		tctx := types.NewContext()
		structType := tctx.NewStruct("main", []types.StructField{{Name: "x", Type: types.I32}})
		nominal := tctx.Nominal(types.NominalKey{PackagePath: "main", Name: "Payload"})
		tctx.SetNominalUnderlying(nominal, structType)
		tctx.SetNominalInfo(nominal, types.NominalInfo{ReprC: true})
		mainFn := &lir.Function{
			Symbol: symbol.Key{Name: "main"},
			Result: types.UnitType,
			Locals: []lir.Local{{ID: 0, Name: "p", Type: nominal}},
			Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
		}
		mainPkg := &lir.Package{Path: "", Functions: []*lir.Function{mainFn}}
		program := &lir.Program{
			Types:    tctx,
			Packages: []*lir.Package{mainPkg},
			Main:     mainFn,
			DropGlues: map[string]symbol.Key{
				types.Key(nominal): {Name: "$drop_payload"},
			},
			DropTypes: map[string]bool{
				types.Key(nominal): true,
			},
		}
		return &fixture{
			program:    program,
			mainPkg:    mainPkg,
			mainFn:     mainFn,
			tctx:       tctx,
			nominal:    nominal,
			structType: structType,
		}
	}
	tests := []struct {
		name   string
		mutate func(*fixture)
		want   string
	}{
		{
			name: "drop glues mutated",
			mutate: func(f *fixture) {
				f.program.DropGlues["extra"] = symbol.Key{Name: "$drop_extra"}
			},
			want: "drop glue metadata changed after prepare",
		},
		{
			name: "drop types mutated",
			mutate: func(f *fixture) {
				f.program.DropTypes["extra"] = true
			},
			want: "drop type metadata changed after prepare",
		},
		{
			name: "type context replaced",
			mutate: func(f *fixture) {
				f.program.Types = types.NewContext()
			},
			want: "type context changed after prepare",
		},
		{
			name: "nominal info opaque changed",
			mutate: func(f *fixture) {
				f.tctx.SetNominalInfo(f.nominal, types.NominalInfo{ReprC: true, Opaque: true})
			},
			want: "changed after prepare",
		},
		{
			name: "nominal info removed",
			mutate: func(f *fixture) {
				f.tctx.SetNominalInfo(f.nominal, types.NominalInfo{})
			},
			want: "changed after prepare",
		},
		{
			name: "nested struct field type mutated in place",
			mutate: func(f *fixture) {
				f.structType.Fields[0].Type = types.BoolType
			},
			want: "changed after prepare",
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
			newModule := func(name string) *ir.Module {
				module := ir.NewModule(ctx, name)
				module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
				return module
			}
			module := newModule("generate")
			if err := prepared.Generate(ctx, module, codegen.DefaultOptions()); err == nil || !strings.Contains(err.Error(), tc.want) {
				module.Close()
				t.Fatalf("Generate error = %v, want containing %q", err, tc.want)
			}
			module.Close()
			pkgModule := newModule("package")
			if err := prepared.GeneratePackage(ctx, pkgModule, f.mainPkg, codegen.DefaultOptions()); err == nil || !strings.Contains(err.Error(), tc.want) {
				pkgModule.Close()
				t.Fatalf("GeneratePackage error = %v, want containing %q", err, tc.want)
			}
			pkgModule.Close()
		})
	}
}

func TestPreparedProgramRejectsDuplicatePackagePointer(t *testing.T) {
	program, _ := minimalLIRProgram()
	program.Packages = append(program.Packages, program.Packages[0])
	if _, err := codegen.PrepareProgram(program); err == nil || !strings.Contains(err.Error(), "duplicate LIR package pointer") {
		t.Fatalf("PrepareProgram error = %v, want duplicate package pointer rejection", err)
	}
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "duplicate-package")
	defer module.Close()
	module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
	if err := codegen.Generate(ctx, module, program); err == nil || !strings.Contains(err.Error(), "duplicate LIR package pointer") {
		t.Fatalf("Generate error = %v, want duplicate package pointer rejection", err)
	}
}

func TestPreparedProgramABICallbackDriftErrorsAreDeterministic(t *testing.T) {
	newFixture := func() (*lir.Program, *lir.Function) {
		tctx := types.NewContext()
		cbSig := tctx.Function([]types.Type{types.I32}, types.I32)
		newCb := func(name string) *lir.Function {
			ret := lir.PlaceOperand(lir.LocalPlace(0), types.I32)
			return &lir.Function{
				Symbol: symbol.Key{Name: name},
				Result: types.I32,
				Locals: []lir.Local{{ID: 0, Name: "x", Type: types.I32}},
				Params: []lir.LocalID{0},
				Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{Value: &ret}}},
			}
		}
		cbA := newCb("cb_a")
		cbB := newCb("cb_b")
		cbC := newCb("cb_c")
		cbD := newCb("cb_d")
		apply := &lir.Function{
			Symbol:       symbol.Key{Name: "apply"},
			Name:         "apply",
			External:     true,
			ImportSymbol: "sim_apply",
			Result:       types.I32,
			Locals:       []lir.Local{{ID: 0, Name: "cb", Type: cbSig}},
			Params:       []lir.LocalID{0},
		}
		callApply := func(callee symbol.Key) lir.Inst {
			dest := lir.LocalPlace(0)
			return &lir.Call{
				Callee: apply.Symbol,
				Args:   []lir.Operand{lir.FunctionOperand(callee, cbSig)},
				Dest:   &dest,
				Result: types.I32,
			}
		}
		mainFn := &lir.Function{
			Symbol: symbol.Key{Name: "main"},
			Result: types.UnitType,
			Locals: []lir.Local{{ID: 0, Name: "r", Type: types.I32}},
			Blocks: []*lir.Block{{
				ID:    0,
				Name:  "entry",
				Insts: []lir.Inst{callApply(cbA.Symbol), callApply(cbB.Symbol)},
				Term:  &lir.Return{},
			}},
		}
		program := &lir.Program{
			Types:    tctx,
			Packages: []*lir.Package{{Path: "", Functions: []*lir.Function{cbA, cbB, cbC, cbD, apply, mainFn}}},
			Main:     mainFn,
		}
		if err := lir.Verify(program); err != nil {
			t.Fatalf("callback drift fixture invalid: %v", err)
		}
		return program, mainFn
	}
	program, mainFn := newFixture()
	prepared, err := codegen.PrepareProgram(program)
	if err != nil {
		t.Fatalf("PrepareProgram: %v", err)
	}
	cbSig := program.Types.Function([]types.Type{types.I32}, types.I32)
	dest := lir.LocalPlace(0)
	mainFn.Blocks[0].Insts = []lir.Inst{
		&lir.Call{Callee: symbol.Key{Name: "apply"}, Args: []lir.Operand{lir.FunctionOperand(symbol.Key{Name: "cb_d"}, cbSig)}, Dest: &dest, Result: types.I32},
		&lir.Call{Callee: symbol.Key{Name: "apply"}, Args: []lir.Operand{lir.FunctionOperand(symbol.Key{Name: "cb_c"}, cbSig)}, Dest: &dest, Result: types.I32},
	}
	ctx := llvm.NewContext()
	defer ctx.Close()
	expected := "LIR ABI callback targets changed after prepare: callback targets removed [cb_a, cb_b], added [cb_c, cb_d]"
	for i := 0; i < 32; i++ {
		module := ir.NewModule(ctx, "deterministic-callback-drift")
		module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
		err := prepared.Generate(ctx, module, codegen.DefaultOptions())
		module.Close()
		if err == nil {
			t.Fatalf("Generate succeeded on iteration %d, want callback drift error", i)
		}
		if err.Error() != expected {
			t.Fatalf("Generate error = %q, want %q", err.Error(), expected)
		}
	}
	module := ir.NewModule(ctx, "deterministic-callback-drift-pkg")
	module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
	err = prepared.GeneratePackage(ctx, module, program.Packages[0], codegen.DefaultOptions())
	module.Close()
	if err == nil || err.Error() != expected {
		t.Fatalf("GeneratePackage error = %v, want %q", err, expected)
	}
}

func TestPreparedProgramValidateAndGeneratePackageValidatedRejectSnapshotsDrift(t *testing.T) {
	type fixture struct {
		program *lir.Program
		mainPkg *lir.Package
		mainFn  *lir.Function
		helper  *lir.Function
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
			Locals: []lir.Local{{ID: 0, Name: "x", Type: types.I32}},
			Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
		}
		global := &lir.Global{Symbol: symbol.Key{Name: "G"}, Type: types.I32}
		mainPkg := &lir.Package{Path: "", Functions: []*lir.Function{mainFn, helper}, Globals: []*lir.Global{global}}
		program := &lir.Program{
			Types:    types.NewContext(),
			Packages: []*lir.Package{mainPkg},
			Main:     mainFn,
		}
		return &fixture{program: program, mainPkg: mainPkg, mainFn: mainFn, helper: helper, global: global}
	}
	tests := []struct {
		name   string
		mutate func(*fixture)
		want   string
	}{
		{
			name:   "changed result type",
			mutate: func(f *fixture) { f.mainFn.Result = types.I32 },
			want:   "Result type changed after prepare",
		},
		{
			name: "changed local type",
			mutate: func(f *fixture) {
				f.helper.Locals[0].Type = types.BoolType
			},
			want: "local 0 changed after prepare",
		},
		{
			name:   "changed export symbol",
			mutate: func(f *fixture) { f.mainFn.ExportSymbol = "exported" },
			want:   "ExportSymbol changed after prepare",
		},
		{
			name:   "changed global type",
			mutate: func(f *fixture) { f.global.Type = types.BoolType },
			want:   "global G Type changed after prepare",
		},
		{
			name: "drop glues mutated",
			mutate: func(f *fixture) {
				f.program.DropGlues = map[string]symbol.Key{"i32": {Name: "$drop_i32"}}
			},
			want: "drop glue metadata changed after prepare",
		},
		{
			name: "drop types mutated",
			mutate: func(f *fixture) {
				f.program.DropTypes = map[string]bool{"i32": true}
			},
			want: "drop type metadata changed after prepare",
		},
		{
			name:   "type context replaced",
			mutate: func(f *fixture) { f.program.Types = types.NewContext() },
			want:   "type context changed after prepare",
		},
		{
			name:   "main changed",
			mutate: func(f *fixture) { f.program.Main = f.helper },
			want:   "main function changed after prepare",
		},
		{
			name: "duplicate package pointer added",
			mutate: func(f *fixture) {
				f.program.Packages = append(f.program.Packages, f.mainPkg)
			},
			want: "package list changed after prepare",
		},
		{
			name: "removed helper function",
			mutate: func(f *fixture) {
				f.mainPkg.Functions = []*lir.Function{f.mainFn}
			},
			want: "missing prepared function helper",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture()
			prepared, err := codegen.PrepareProgram(f.program)
			if err != nil {
				t.Fatalf("PrepareProgram: %v", err)
			}
			if err := prepared.Validate(); err != nil {
				t.Fatalf("Validate before mutation: %v", err)
			}
			ctx := llvm.NewContext()
			defer ctx.Close()
			newModule := func(name string) *ir.Module {
				module := ir.NewModule(ctx, name)
				module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
				return module
			}
			validatedModule := newModule("validated-before")
			if err := prepared.GeneratePackageValidated(ctx, validatedModule, f.mainPkg, codegen.DefaultOptions()); err != nil {
				validatedModule.Close()
				t.Fatalf("GeneratePackageValidated before mutation: %v", err)
			}
			validatedModule.Close()

			tc.mutate(f)
			if err := prepared.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate error = %v, want containing %q", err, tc.want)
			}
			module := newModule("validated-after")
			if err := prepared.GeneratePackageValidated(ctx, module, f.mainPkg, codegen.DefaultOptions()); err == nil || !strings.Contains(err.Error(), tc.want) {
				module.Close()
				t.Fatalf("GeneratePackageValidated error = %v, want containing %q", err, tc.want)
			}
			module.Close()
		})
	}
}

func TestPreparedProgramValidateDetectsTypeMetadataAndNominalVariantDrift(t *testing.T) {
	type fixture struct {
		program    *lir.Program
		mainPkg    *lir.Package
		tctx       *types.Context
		nominal    *types.Nominal
		structType *types.Struct
		variant    *types.Nominal
	}
	newFixture := func() *fixture {
		tctx := types.NewContext()
		structType := tctx.NewStruct("main", []types.StructField{{Name: "x", Type: types.I32}})
		nominal := tctx.Nominal(types.NominalKey{PackagePath: "main", Name: "Payload"})
		tctx.SetNominalUnderlying(nominal, structType)
		tctx.SetNominalInfo(nominal, types.NominalInfo{ReprC: true})

		base := tctx.Nominal(types.NominalKey{PackagePath: "main", Name: "VariantBox"})
		tctx.SetNominalUnderlying(base, tctx.Tuple([]types.Type{types.SelfType, types.I32}))
		variant, ok := types.Substitute(tctx, base, func(current types.Type) types.Type {
			if _, isSelf := current.(types.Self); isSelf {
				return types.I32
			}
			return nil
		}, types.SubstituteOptions{}).(*types.Nominal)
		if !ok {
			t.Fatal("expected nominal variant")
		}
		mainFn := &lir.Function{
			Symbol: symbol.Key{Name: "main"},
			Result: types.UnitType,
			Locals: []lir.Local{
				{ID: 0, Name: "p", Type: nominal},
				{ID: 1, Name: "v", Type: variant},
			},
			Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
		}
		mainPkg := &lir.Package{Path: "", Functions: []*lir.Function{mainFn}}
		program := &lir.Program{
			Types:    tctx,
			Packages: []*lir.Package{mainPkg},
			Main:     mainFn,
		}
		return &fixture{program: program, mainPkg: mainPkg, tctx: tctx, nominal: nominal, structType: structType, variant: variant}
	}
	tests := []struct {
		name   string
		mutate func(*fixture)
		want   string
	}{
		{
			name: "nominal info opaque changed",
			mutate: func(f *fixture) {
				f.tctx.SetNominalInfo(f.nominal, types.NominalInfo{ReprC: true, Opaque: true})
			},
			want: "changed after prepare",
		},
		{
			name: "nested struct field type mutated in place",
			mutate: func(f *fixture) {
				f.structType.Fields[0].Type = types.BoolType
			},
			want: "changed after prepare",
		},
		{
			name: "nominal variant underlying changed",
			mutate: func(f *fixture) {
				f.tctx.SetNominalUnderlying(f.variant, f.tctx.Tuple([]types.Type{types.BoolType, types.BoolType}))
			},
			want: "changed after prepare",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture()
			prepared, err := codegen.PrepareProgram(f.program)
			if err != nil {
				t.Fatalf("PrepareProgram: %v", err)
			}
			if err := prepared.Validate(); err != nil {
				t.Fatalf("Validate before mutation: %v", err)
			}
			tc.mutate(f)
			if err := prepared.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate error = %v, want containing %q", err, tc.want)
			}
			ctx := llvm.NewContext()
			defer ctx.Close()
			module := ir.NewModule(ctx, "metadata-drift")
			module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
			if err := prepared.GeneratePackage(ctx, module, f.mainPkg, codegen.DefaultOptions()); err == nil || !strings.Contains(err.Error(), tc.want) {
				module.Close()
				t.Fatalf("GeneratePackage error = %v, want containing %q", err, tc.want)
			}
			module.Close()
		})
	}
}

func TestStandaloneGenerateEntryPointsValidateAndGeneratePackageValidated(t *testing.T) {
	ctx := llvm.NewContext()
	defer ctx.Close()
	newModule := func(name string) *ir.Module {
		module := ir.NewModule(ctx, name)
		module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
		return module
	}

	program, mainFn := minimalLIRProgram()
	module := newModule("standalone")
	if err := codegen.GenerateWithOptions(ctx, module, program, codegen.DefaultOptions()); err != nil {
		module.Close()
		t.Fatalf("GenerateWithOptions: %v", err)
	}
	module.Close()
	module = newModule("standalone-package")
	if err := codegen.GeneratePackageWithOptions(ctx, module, program, program.Packages[0], codegen.DefaultOptions()); err != nil {
		module.Close()
		t.Fatalf("GeneratePackageWithOptions: %v", err)
	}
	module.Close()

	prepared, err := codegen.PrepareProgram(program)
	if err != nil {
		t.Fatalf("PrepareProgram: %v", err)
	}
	module = newModule("validated-package")
	if err := prepared.GeneratePackageValidated(ctx, module, program.Packages[0], codegen.DefaultOptions()); err != nil {
		module.Close()
		t.Fatalf("GeneratePackageValidated: %v", err)
	}
	if text := module.String(); !strings.Contains(text, "@main(") {
		module.Close()
		t.Fatalf("GeneratePackageValidated module missing main wrapper:\n%s", text)
	}
	module.Close()

	// 独立入口也必须拒绝无效程序，而不是跳过准备期检查。
	invalid, _ := minimalLIRProgram()
	invalid.Packages = append(invalid.Packages, invalid.Packages[0])
	for name, call := range map[string]func(*ir.Module) error{
		"GenerateWithOptions": func(m *ir.Module) error {
			return codegen.GenerateWithOptions(ctx, m, invalid, codegen.DefaultOptions())
		},
		"GeneratePackageWithOptions": func(m *ir.Module) error {
			return codegen.GeneratePackageWithOptions(ctx, m, invalid, invalid.Packages[0], codegen.DefaultOptions())
		},
	} {
		m := newModule(name)
		err := call(m)
		m.Close()
		if err == nil || !strings.Contains(err.Error(), "duplicate LIR package pointer") {
			t.Fatalf("%s error = %v, want duplicate LIR package pointer rejection", name, err)
		}
	}
	_ = mainFn
}
