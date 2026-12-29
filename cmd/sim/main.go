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

const usageText = `usage: sim [options] <stage> <file.sim>

options:
  --error-format=text|json  format diagnostics (default: text)
  -o, --output <path>       compile output path (default: ./main.out)
  --opt=<0|1|2|3>           optimization level (default: 2)
  --target=<triple>         target triple (default: host)
  --cpu=<name>              target CPU (default: host CPU for native target)
  --features=<list>         target CPU features (default: host for native target)

stages:
  lex      print tokens
  parse    print AST
  analyze  print HIR
  codegen  print LLVM IR
  compile  compile to main.out (or --output) in the current directory
  debug    compile and run examples/main.sim (or the given file) from a temporary directory
`

type errorFormat string

const (
	formatText errorFormat = "text"
	formatJSON errorFormat = "json"
)

type cliOptions struct {
	format errorFormat
	output string
	target config.Target
}

func main() {
	stage, opts, args := parseArgs(os.Args[1:])
	switch stage {
	case "lex":
		lexSource(sourcePath(args), opts.format)
	case "parse":
		parseSource(sourcePath(args), opts.format)
	case "analyze":
		analyzeSource(sourcePath(args), opts)
	case "codegen":
		codegenSource(sourcePath(args), opts)
	case "compile":
		compileSource(sourcePath(args), opts)
	case "debug":
		debugSource(args, opts)
	default:
		fmt.Fprintf(os.Stderr, "error: unknown stage %q\n", stage)
		usage()
	}
}

func parseArgs(raw []string) (stage string, opts cliOptions, args []string) {
	opts.format = formatText
	nextValue := func(i *int, name string) string {
		if *i+1 >= len(raw) {
			fatalf("%s requires a value", name)
		}
		*i++
		return raw[*i]
	}
	for i := 0; i < len(raw); i++ {
		arg := raw[i]
		switch {
		case arg == "--error-format":
			opts.format = parseErrorFormat(nextValue(&i, arg))
		case strings.HasPrefix(arg, "--error-format="):
			opts.format = parseErrorFormat(strings.TrimPrefix(arg, "--error-format="))
		case arg == "-o" || arg == "--output":
			opts.output = nextValue(&i, arg)
		case strings.HasPrefix(arg, "--output="):
			opts.output = strings.TrimPrefix(arg, "--output=")
		case arg == "--opt":
			opts.target.OptLevel = parseOptLevel(nextValue(&i, arg))
		case strings.HasPrefix(arg, "--opt="):
			opts.target.OptLevel = parseOptLevel(strings.TrimPrefix(arg, "--opt="))
		case arg == "--target":
			opts.target.Triple = nextValue(&i, arg)
		case strings.HasPrefix(arg, "--target="):
			opts.target.Triple = strings.TrimPrefix(arg, "--target=")
		case arg == "--cpu":
			opts.target.CPU = nextValue(&i, arg)
		case strings.HasPrefix(arg, "--cpu="):
			opts.target.CPU = strings.TrimPrefix(arg, "--cpu=")
		case arg == "--features":
			opts.target.Features = nextValue(&i, arg)
		case strings.HasPrefix(arg, "--features="):
			opts.target.Features = strings.TrimPrefix(arg, "--features=")
		case strings.HasPrefix(arg, "-") && arg != "-":
			fatalf("unknown option %q", arg)
		default:
			args = append(args, arg)
		}
	}
	if len(args) == 0 {
		usage()
	}
	return args[0], opts, args[1:]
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

func parseOptLevel(value string) config.OptLevel {
	level, err := config.ParseOptLevel(value)
	if err != nil {
		fatalf("%v", err)
	}
	return level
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

func newSession(path string, opts cliOptions) *driver.Session {
	abs, err := filepath.Abs(path)
	if err != nil {
		fatalf("resolve source path %s: %v", path, err)
	}
	return driver.New(config.Options{ProjectRoot: filepath.Dir(abs), Target: opts.target})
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

func analyzeSource(path string, opts cliOptions) {
	session := newSession(path, opts)
	program := session.LoadProgram()
	printDiagnosticsOrExit(session.Reporter(), opts.format)
	dump.HIR(os.Stdout, program)
}

func codegenSource(path string, opts cliOptions) {
	session := newSession(path, opts)
	program := session.LoadProgram()
	printDiagnosticsOrExit(session.Reporter(), opts.format)

	backend, err := compiler.NewBackend(session.Options())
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
	modules, err := backend.GenerateModules(ctx, lirProgram)
	if err != nil {
		fatalf("LLVM code generation failed: %v", err)
	}
	defer func() {
		for _, module := range modules {
			module.Close()
		}
	}()
	for i, module := range modules {
		if i > 0 {
			fmt.Println()
		}
		fmt.Print(module.String())
	}
}

func compileSource(path string, opts cliOptions) {
	session := newSession(path, opts)
	program := session.LoadProgram()
	printDiagnosticsOrExit(session.Reporter(), opts.format)

	output := opts.output
	if output == "" {
		cwd, err := os.Getwd()
		if err != nil {
			fatalf("get working directory: %v", err)
		}
		output = filepath.Join(cwd, "main.out")
	}
	if err := session.Compile(program, output); err != nil {
		fatalf("compile failed: %v", err)
	}
}

func debugSource(args []string, opts cliOptions) {
	if len(args) > 1 {
		usage()
	}
	path := "examples/main.sim"
	if len(args) == 1 {
		path = args[0]
	}
	session := newSession(path, opts)
	program := session.LoadProgram()
	printDiagnosticsOrExit(session.Reporter(), opts.format)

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
