package driver_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/compile"
	"github.com/kkkunny/Sim/compiler/config"
	"github.com/kkkunny/Sim/compiler/driver"
)

func TestSessionOptionsAndReporter(t *testing.T) {
	opts := config.Options{
		ProjectRoot: "/project",
		StdRoot:     "/std",
		Prelude:     []string{"std/prelude"},
		Target:      config.Target{Triple: "x86_64-unknown-linux-gnu", OptLevel: config.OptLess},
	}
	session := driver.New(opts)
	if session.Reporter() == nil {
		t.Fatal("Reporter is nil")
	}
	if len(session.Reporter().Diagnostics()) != 0 || session.Reporter().HasErrors() {
		t.Fatalf("new reporter should be empty: %+v", session.Reporter().Diagnostics())
	}
	got := session.Options()
	if got.ProjectRoot != opts.ProjectRoot || got.StdRoot != opts.StdRoot ||
		len(got.Prelude) != 1 || got.Prelude[0] != opts.Prelude[0] || got.Target != opts.Target {
		t.Fatalf("Options = %+v, want %+v", got, opts)
	}
}

func TestSessionOptionsPreludeIsolation(t *testing.T) {
	opts := config.Options{Prelude: []string{"std/prelude"}}
	session := driver.New(opts)
	opts.Prelude[0] = "caller-mutated"
	got := session.Options()
	if len(got.Prelude) != 1 || got.Prelude[0] != "std/prelude" {
		t.Fatalf("caller mutation leaked into session: %+v", got.Prelude)
	}
	got.Prelude[0] = "caller-mutated-returned"
	again := session.Options()
	if len(again.Prelude) != 1 || again.Prelude[0] != "std/prelude" {
		t.Fatalf("returned Prelude aliases session state: %+v", again.Prelude)
	}
}

func TestParseSource(t *testing.T) {
	session := driver.New(config.Options{})
	file := session.ParseSource("test.sim", []byte("fn main() {}\n"))
	if file == nil || len(file.Decls) != 1 {
		t.Fatalf("ParseSource returned %+v", file)
	}
	if len(session.Reporter().Diagnostics()) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", session.Reporter().Diagnostics())
	}

	bad := driver.New(config.Options{})
	bad.ParseSource("bad.sim", []byte("fn main( {\n"))
	if !bad.Reporter().HasErrors() {
		t.Fatal("ParseSource should report syntax errors")
	}
}

func TestAnalyzeSource(t *testing.T) {
	session := driver.New(config.Options{})
	program := session.AnalyzeSource("test.sim", []byte("fn main() {}\n"))
	if program == nil {
		t.Fatalf("AnalyzeSource failed: %+v", session.Reporter().Diagnostics())
	}
	if program.Main == nil {
		t.Fatal("AnalyzeSource program has no Main")
	}
	if len(session.Reporter().Diagnostics()) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", session.Reporter().Diagnostics())
	}

	bad := driver.New(config.Options{})
	program = bad.AnalyzeSource("bad.sim", []byte("fn main() { missing_name }\n"))
	if program != nil {
		t.Fatal("AnalyzeSource should return nil on errors")
	}
	if !bad.Reporter().HasErrors() {
		t.Fatal("AnalyzeSource should report semantic errors")
	}
}

func TestLoadProgramProjectRootAndOptions(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "lib", "lib.sim"), []byte("pub fn value() -> i32 { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.sim"), []byte("fn main() {\n    let x: i32 = lib::value()\n    x;\n    {}\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	session := driver.New(config.Options{ProjectRoot: root})
	program := session.LoadProgram()
	if program == nil {
		t.Fatalf("LoadProgram failed: %+v", session.Reporter().Diagnostics())
	}
	if program.Main == nil {
		t.Fatal("LoadProgram program has no Main")
	}
	seenLib := false
	for _, pkg := range program.Packages {
		if pkg.Path == "lib" {
			seenLib = true
		}
	}
	if !seenLib {
		t.Fatalf("LoadProgram packages = %+v, missing lib package", program.Packages)
	}

	empty := driver.New(config.Options{ProjectRoot: t.TempDir()})
	if program := empty.LoadProgram(); program != nil {
		t.Fatal("LoadProgram should fail for empty project")
	}
	if !empty.Reporter().HasErrors() {
		t.Fatal("LoadProgram should report diagnostics for empty project")
	}
}

func TestLoadProgramUsesConfiguredStdRootAndPrelude(t *testing.T) {
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "main.sim"), []byte("use std::custom\nfn main() {\n    let x: i32 = custom::value()\n    x;\n    {}\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stdRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(stdRoot, "custom"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stdRoot, "custom", "lib.sim"), []byte("pub fn value() -> i32 { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	session := driver.New(config.Options{
		ProjectRoot: project,
		StdRoot:     stdRoot,
		Prelude:     []string{"std/custom"},
	})
	if program := session.LoadProgram(); program == nil {
		t.Fatalf("LoadProgram failed: %+v", session.Reporter().Diagnostics())
	}
}

func TestSessionLowerAndGenerateModules(t *testing.T) {
	session := driver.New(config.Options{})
	program := session.AnalyzeSource("test.sim", []byte("fn main() {}\n"))
	if program == nil {
		t.Fatalf("AnalyzeSource failed: %+v", session.Reporter().Diagnostics())
	}
	lirProgram, err := session.Lower(program)
	if err != nil {
		t.Fatalf("Lower: %v", err)
	}
	codegen, err := session.GenerateModules(lirProgram)
	if err != nil {
		t.Fatalf("GenerateModules: %v", err)
	}
	defer codegen.Close()
	modules := codegen.Modules()
	if len(modules) == 0 {
		t.Fatal("GenerateModules produced no modules")
	}
	foundMain := false
	for _, module := range modules {
		if strings.Contains(module.String(), "define i32 @main(") {
			foundMain = true
		}
	}
	if !foundMain {
		t.Fatal("generated modules do not define main wrapper")
	}
}

func TestCompile(t *testing.T) {
	if _, err := compile.LookupLinker(); err != nil {
		t.Skip(err)
	}
	session := driver.New(config.Options{})
	program := session.AnalyzeSource("test.sim", []byte("fn main() {}\n"))
	if program == nil {
		t.Fatalf("AnalyzeSource failed: %+v", session.Reporter().Diagnostics())
	}
	output := filepath.Join(t.TempDir(), "main.out")
	if err := session.Compile(program, output); err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if err := exec.Command(output).Run(); err != nil {
		t.Fatalf("run compiled executable: %v", err)
	}
}
