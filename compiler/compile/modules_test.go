package compile_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/abi"
	"github.com/kkkunny/Sim/compiler/compile"
	"github.com/kkkunny/Sim/compiler/config"
	"github.com/kkkunny/Sim/compiler/driver"
	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/mangle"
	"github.com/kkkunny/Sim/compiler/symbol"
	"github.com/kkkunny/go-llvm"
)

func TestGenerateModulesPerPackageAndLink(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "lib", "math.sim"), []byte(`pub fn add(a: i32, b: i32) -> i32 {
    return a + b
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.sim"), []byte(`fn main() {
    let x: i32 = lib::add(2, 3)
    x;
    {}
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	session := driver.New(config.Options{ProjectRoot: root})
	program := session.LoadProgram()
	if program == nil {
		t.Fatalf("frontend diagnostics: %+v", session.Reporter().Diagnostics())
	}
	lirProgram, err := session.Lower(program)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	backend, err := compile.NewBackend(config.Options{})
	if err != nil {
		t.Fatalf("NewBackend: %v", err)
	}
	defer backend.Close()
	if backend.ABI() != abi.SysVAMD64 {
		t.Fatalf("backend ABI = %q, want %q", backend.ABI(), abi.SysVAMD64)
	}
	ctx := llvm.NewContext()
	defer ctx.Close()
	modules, err := backend.GenerateModules(ctx, lirProgram)
	if err != nil {
		t.Fatalf("GenerateModules: %v", err)
	}
	if len(modules) != 2 {
		t.Fatalf("module count = %d, want 2 (lib and main packages)", len(modules))
	}
	libSym := mangle.FunctionSymbolKey(symbol.Key{PackagePath: "lib", Name: "add"})
	var libText, mainText string
	for _, module := range modules {
		text := module.String()
		if strings.Contains(text, "define i32 @"+libSym) {
			libText = text
		}
		if strings.Contains(text, "define i32 @main(") {
			mainText = text
		}
		module.Close()
	}
	if libText == "" {
		t.Fatal("library module does not define its own function")
	}
	if mainText == "" {
		t.Fatal("main module does not define main wrapper")
	}
	if strings.Contains(libText, "define i32 @main(") {
		t.Fatal("library module must not define the main wrapper")
	}
	if !strings.Contains(mainText, "declare i32 @"+libSym) {
		t.Fatalf("main module does not declare cross-package function %s:\n%s", libSym, mainText)
	}

	if _, err := compile.LookupLinker(); err != nil {
		t.Skip(err)
	}
	output := filepath.Join(t.TempDir(), "app")
	if err := compile.Compile(lirProgram, output, config.Options{}); err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if err := exec.Command(output).Run(); err != nil {
		t.Fatalf("run output: %v", err)
	}
}

func TestNewBackendRejectsUnsupportedTargetABI(t *testing.T) {
	for _, triple := range []string{
		"aarch64-unknown-linux-gnu",
		"x86_64-pc-windows-msvc",
		"x86_64-apple-darwin",
		"x86_64foo",
		"x86_64foo-unknown-linux-gnu",
	} {
		_, err := compile.NewBackend(config.Options{Target: config.Target{Triple: triple}})
		if err == nil || !strings.Contains(err.Error(), "unsupported ABI") {
			t.Fatalf("NewBackend(%q) error = %v, want unsupported ABI", triple, err)
		}
	}
}

func TestNewBackendAcceptsOptimizationOption(t *testing.T) {
	for _, level := range []config.OptLevel{config.OptNone, config.OptLess, config.OptDefault, config.OptAggressive} {
		backend, err := compile.NewBackend(config.Options{Target: config.Target{OptLevel: level}})
		if err != nil {
			t.Fatalf("NewBackend(%v): %v", level, err)
		}
		backend.Close()
	}
}

func TestBackendGenerateModulesRejectsPostVerifyStructuralMutations(t *testing.T) {
	newProgram := func(t *testing.T) (*lir.Program, *lir.Package) {
		t.Helper()
		program := compileSource(t, `fn helper() {}
fn main() {}`)
		for _, pkg := range program.Packages {
			for _, fn := range pkg.Functions {
				if fn == program.Main {
					return program, pkg
				}
			}
		}
		t.Fatal("main package not found")
		return nil, nil
	}
	tests := []struct {
		name   string
		mutate func(*lir.Program, *lir.Package)
	}{
		{
			name: "removed helper function",
			mutate: func(_ *lir.Program, mainPkg *lir.Package) {
				filtered := mainPkg.Functions[:0]
				for _, fn := range mainPkg.Functions {
					if fn != nil && fn.Symbol.Name == "helper" {
						continue
					}
					filtered = append(filtered, fn)
				}
				mainPkg.Functions = filtered
			},
		},
		{
			name: "changed drop glues",
			mutate: func(program *lir.Program, _ *lir.Package) {
				if program.DropGlues == nil {
					program.DropGlues = make(map[string]symbol.Key)
				}
				program.DropGlues["extra"] = symbol.Key{Name: "$drop_extra"}
			},
		},
		{
			name: "changed main package path",
			mutate: func(_ *lir.Program, mainPkg *lir.Package) {
				mainPkg.Path = "lib"
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			program, mainPkg := newProgram(t)
			tc.mutate(program, mainPkg)
			backend, err := compile.NewBackend(config.Options{})
			if err != nil {
				t.Fatalf("NewBackend: %v", err)
			}
			defer backend.Close()
			ctx := llvm.NewContext()
			defer ctx.Close()
			if modules, err := backend.GenerateModules(ctx, program); err == nil || !strings.Contains(err.Error(), "changed after verify") {
				for _, module := range modules {
					module.Close()
				}
				t.Fatalf("GenerateModules error = %v, want changed after verify rejection", err)
			}
		})
	}
}
