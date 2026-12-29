package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/kkkunny/go-llvm"

	compiler "github.com/kkkunny/Sim/compiler/compile"
	"github.com/kkkunny/Sim/compiler/config"
	"github.com/kkkunny/Sim/compiler/driver"
	"github.com/kkkunny/Sim/compiler/dump"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/lower"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

const usageText = `usage: sim [--error-format=text|json] <stage> <file.sim>

options:
  --error-format=text|json  format diagnostics (default: text)

stages:
  lex      print tokens
  parse    print AST
  analyze  print HIR
  codegen  print LLVM IR
  compile  compile to main.out in the current directory
  debug    compile and run examples/main.sim (or the given file) from a temporary directory
`

type errorFormat string

const (
	formatText errorFormat = "text"
	formatJSON errorFormat = "json"
)

func main() {
	stage, format, args := parseArgs(os.Args[1:])
	switch stage {
	case "lex":
		lexSource(sourcePath(args), format)
	case "parse":
		parseSource(sourcePath(args), format)
	case "analyze":
		analyzeSource(sourcePath(args), format)
	case "codegen":
		codegenSource(sourcePath(args), format)
	case "compile":
		compileSource(sourcePath(args), format)
	case "debug":
		debugSource(args, format)
	default:
		fmt.Fprintf(os.Stderr, "error: unknown stage %q\n", stage)
		usage()
	}
}

func parseArgs(raw []string) (stage string, format errorFormat, args []string) {
	format = formatText
	for i := 0; i < len(raw); i++ {
		arg := raw[i]
		switch {
		case arg == "--error-format":
			if i+1 >= len(raw) {
				fatalf("--error-format requires a value (text or json)")
			}
			i++
			format = parseErrorFormat(raw[i])
		case strings.HasPrefix(arg, "--error-format="):
			format = parseErrorFormat(strings.TrimPrefix(arg, "--error-format="))
		case strings.HasPrefix(arg, "-") && arg != "-":
			fatalf("unknown option %q", arg)
		default:
			args = append(args, arg)
		}
	}
	if len(args) == 0 {
		usage()
	}
	return args[0], format, args[1:]
}

func parseErrorFormat(value string) errorFormat {
	switch errorFormat(value) {
	case formatText, formatJSON:
		return errorFormat(value)
	default:
		fatalf("unknown error format %q (expected text or json)", value)
		return formatText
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

func printDiagnosticsOrExit(reporter *report.Reporter, format errorFormat) {
	if reporter.HasErrors() {
		if format == formatJSON {
			if err := reporter.PrintJSON(os.Stderr); err != nil {
				fatalf("write diagnostics: %v", err)
			}
		} else {
			reporter.Print(os.Stderr)
		}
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

func lexSource(path string, format errorFormat) {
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
	printDiagnosticsOrExit(reporter, format)
}

func parseSource(path string, format errorFormat) {
	src := readSource(path)
	session := driver.New(config.Options{})
	file := session.ParseSource(path, src.Bytes())
	printDiagnosticsOrExit(session.Reporter(), format)
	dump.AST(os.Stdout, file)
}

func analyzeSource(path string, format errorFormat) {
	session := newSession(path)
	program := session.LoadProgram()
	printDiagnosticsOrExit(session.Reporter(), format)
	dump.HIR(os.Stdout, program)
}

func codegenSource(path string, format errorFormat) {
	session := newSession(path)
	program := session.LoadProgram()
	printDiagnosticsOrExit(session.Reporter(), format)

	backend, err := compiler.NewBackend()
	if err != nil {
		fatalf("initialize LLVM backend: %v", err)
	}
	defer backend.Close()

	lirProgram, err := lower.Lower(program)
	if err != nil {
		fatalf("lowering failed: %v", err)
	}
	ctx := llvm.NewContext()
	defer ctx.Close()
	module, err := backend.Generate(ctx, lirProgram)
	if err != nil {
		fatalf("LLVM code generation failed: %v", err)
	}
	defer module.Close()
	fmt.Print(module.String())
}

func compileSource(path string, format errorFormat) {
	session := newSession(path)
	program := session.LoadProgram()
	printDiagnosticsOrExit(session.Reporter(), format)

	cwd, err := os.Getwd()
	if err != nil {
		fatalf("get working directory: %v", err)
	}
	output := filepath.Join(cwd, "main.out")
	if err := session.Compile(program, output); err != nil {
		fatalf("compile failed: %v", err)
	}
}

func debugSource(args []string, format errorFormat) {
	if len(args) > 1 {
		usage()
	}
	path := "examples/main.sim"
	if len(args) == 1 {
		path = args[0]
	}
	session := newSession(path)
	program := session.LoadProgram()
	printDiagnosticsOrExit(session.Reporter(), format)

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
