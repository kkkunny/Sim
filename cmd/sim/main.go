package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/kkkunny/go-llvm"

	compiler "github.com/kkkunny/Sim/compiler/compile"
	"github.com/kkkunny/Sim/compiler/config"
	"github.com/kkkunny/Sim/compiler/driver"
	"github.com/kkkunny/Sim/compiler/dump"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

const usageText = `usage: sim <stage> <file.sim>

stages:
  lex      print tokens
  parse    print AST
  analyze  print HIR
  codegen  print LLVM IR
  compile  compile to main.out in the current directory
  debug    compile and run examples/main.sim (or the given file) from a temporary directory
`

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	stage := os.Args[1]
	args := os.Args[2:]
	switch stage {
	case "lex":
		lexSource(sourcePath(args))
	case "parse":
		parseSource(sourcePath(args))
	case "analyze":
		analyzeSource(sourcePath(args))
	case "codegen":
		codegenSource(sourcePath(args))
	case "compile":
		compileSource(sourcePath(args))
	case "debug":
		debugSource(args)
	default:
		fmt.Fprintf(os.Stderr, "error: unknown stage %q\n", stage)
		usage()
	}
}

func usage() {
	fmt.Fprint(os.Stderr, usageText)
	os.Exit(2)
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "error: "+format+"\n", args...)
	os.Exit(1)
}

func sourcePath(args []string) string {
	if len(args) != 1 {
		usage()
	}
	path := args[0]
	if filepath.Ext(path) != config.SourceCodeFileExtName {
		fmt.Fprintf(os.Stderr, "error: source file must have %s extension: %s\n", config.SourceCodeFileExtName, path)
		os.Exit(2)
	}
	return path
}

func readSource(path string) *reader.Source {
	src, err := reader.Load(path)
	if err != nil {
		fatalf("read %s: %v", path, err)
	}
	return src
}

func printDiagnosticsOrExit(reporter *report.Reporter) {
	if reporter.HasErrors() {
		reporter.Print(os.Stderr)
		os.Exit(1)
	}
}

func newSession(path string) *driver.Session {
	abs, err := filepath.Abs(path)
	if err != nil {
		fatalf("resolve source path %s: %v", path, err)
	}
	return driver.New(config.Options{ProjectRoot: filepath.Dir(abs)})
}

func lexSource(path string) {
	src := readSource(path)
	reporter := report.NewReporter()
	lexer := lex.New(src, reporter)
	for {
		tok := lexer.Scan()
		if tok.Kind == token.Eof {
			break
		}
		fmt.Printf("%s: %s\n", tok.Pos, tok)
		if tok.Kind == token.Illegal {
			break
		}
	}
	printDiagnosticsOrExit(reporter)
}

func parseSource(path string) {
	src := readSource(path)
	session := driver.New(config.Options{})
	file := session.ParseSource(path, src.Bytes())
	printDiagnosticsOrExit(session.Reporter())
	dump.AST(os.Stdout, file)
}

func analyzeSource(path string) {
	session := newSession(path)
	program := session.LoadProgram()
	printDiagnosticsOrExit(session.Reporter())
	dump.HIR(os.Stdout, program)
}

func codegenSource(path string) {
	session := newSession(path)
	program := session.LoadProgram()
	printDiagnosticsOrExit(session.Reporter())

	backend, err := compiler.NewBackend()
	if err != nil {
		fatalf("initialize LLVM backend: %v", err)
	}
	defer backend.Close()

	ctx := llvm.NewContext()
	defer ctx.Close()
	module, err := backend.Generate(ctx, program)
	if err != nil {
		fatalf("LLVM code generation failed: %v", err)
	}
	defer module.Close()
	fmt.Print(module.String())
}

func compileSource(path string) {
	session := newSession(path)
	program := session.LoadProgram()
	printDiagnosticsOrExit(session.Reporter())

	cwd, err := os.Getwd()
	if err != nil {
		fatalf("get working directory: %v", err)
	}
	output := filepath.Join(cwd, "main.out")
	if err := session.Compile(program, output); err != nil {
		fatalf("compile failed: %v", err)
	}
}

func debugSource(args []string) {
	if len(args) > 1 {
		usage()
	}
	path := "examples/main.sim"
	if len(args) == 1 {
		path = args[0]
	}
	session := newSession(path)
	program := session.LoadProgram()
	printDiagnosticsOrExit(session.Reporter())

	dir, err := os.MkdirTemp("", "sim-debug-*")
	if err != nil {
		fatalf("create debug directory: %v", err)
	}
	defer os.RemoveAll(dir)

	output := filepath.Join(dir, "main.out")
	if err := session.Compile(program, output); err != nil {
		fatalf("compile failed: %v", err)
	}

	cmd := exec.Command(output)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			os.Exit(exitErr.ExitCode())
		}
		fatalf("run %s: %v", output, err)
	}
}
