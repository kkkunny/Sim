package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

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

const usageText = `usage: sim [options] <stage> <file.sim | dir>

options:
  --error-format=text|json  format diagnostics (default: text)
  -o, --output <path>       compile output path (default: ./main.out)
  --opt=<0|1|2|3>           optimization level (default: 2)
  --target=<triple>         target triple (default: host)
  --cpu=<name>              target CPU (default: host CPU for native target)
  --features=<list>         target CPU features (default: host for native target)

stages:
  lex      print tokens (requires a .sim file)
  parse    print AST (requires a .sim file)
  analyze  print HIR (file.sim or project directory)
  codegen  print LLVM IR (file.sim or project directory)
  compile  compile to main.out (or --output) in the current directory
  debug    compile and run examples/main.sim (or the given file/directory) in a temporary directory

project inputs:
  A .sim file must exist and be a regular file; its parent directory is used as the project root.
  A directory selects that directory as the project root for analyze/codegen/compile/debug.
`

const (
	exitOK      = 0
	exitFailure = 1
	exitUsage   = 2
)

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

type argError struct {
	message   string
	showUsage bool
}

func (e *argError) Error() string { return e.message }

func newArgError(showUsage bool, format string, args ...any) error {
	return &argError{message: fmt.Sprintf(format, args...), showUsage: showUsage}
}

type cli struct {
	stdout io.Writer
	stderr io.Writer
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	return (&cli{stdout: stdout, stderr: stderr}).run(args)
}

func (c *cli) run(raw []string) int {
	stage, opts, args, err := parseArgs(raw)
	if err != nil {
		fmt.Fprintf(c.stderr, "error: %v\n", err)
		var argErr *argError
		if errors.As(err, &argErr) && argErr.showUsage {
			_, _ = io.WriteString(c.stderr, usageText)
		}
		return exitUsage
	}
	switch stage {
	case "lex":
		if len(args) != 1 {
			return c.usageFailure("lex requires exactly one %s file", config.SourceCodeFileExtName)
		}
		return c.lexSource(args[0], opts)
	case "parse":
		if len(args) != 1 {
			return c.usageFailure("parse requires exactly one %s file", config.SourceCodeFileExtName)
		}
		return c.parseSource(args[0], opts)
	case "analyze":
		if len(args) != 1 {
			return c.usageFailure("analyze requires exactly one file or directory")
		}
		return c.analyzeSource(args[0], opts)
	case "codegen":
		if len(args) != 1 {
			return c.usageFailure("codegen requires exactly one file or directory")
		}
		return c.codegenSource(args[0], opts)
	case "compile":
		if len(args) != 1 {
			return c.usageFailure("compile requires exactly one file or directory")
		}
		return c.compileSource(args[0], opts)
	case "debug":
		if len(args) > 1 {
			return c.usageFailure("debug takes at most one file or directory")
		}
		path := "examples/main.sim"
		if len(args) == 1 {
			path = args[0]
		}
		return c.debugSource(path, opts)
	default:
		return c.usageFailure("unknown stage %q", stage)
	}
}

func parseArgs(raw []string) (stage string, opts cliOptions, args []string, err error) {
	opts.format = formatText
	nextValue := func(i *int, name string) (string, error) {
		if *i+1 >= len(raw) {
			return "", newArgError(true, "%s requires a value", name)
		}
		*i++
		return raw[*i], nil
	}
	for i := 0; i < len(raw); i++ {
		arg := raw[i]
		switch {
		case arg == "--error-format":
			value, err := nextValue(&i, arg)
			if err != nil {
				return "", opts, nil, err
			}
			opts.format, err = parseErrorFormat(value)
			if err != nil {
				return "", opts, nil, err
			}
		case strings.HasPrefix(arg, "--error-format="):
			value := strings.TrimPrefix(arg, "--error-format=")
			opts.format, err = parseErrorFormat(value)
			if err != nil {
				return "", opts, nil, err
			}
		case arg == "-o" || arg == "--output":
			value, err := nextValue(&i, arg)
			if err != nil {
				return "", opts, nil, err
			}
			opts.output = value
		case strings.HasPrefix(arg, "--output="):
			opts.output = strings.TrimPrefix(arg, "--output=")
		case arg == "--opt":
			value, err := nextValue(&i, arg)
			if err != nil {
				return "", opts, nil, err
			}
			opts.target.OptLevel, err = parseOptLevel(value)
			if err != nil {
				return "", opts, nil, err
			}
		case strings.HasPrefix(arg, "--opt="):
			value := strings.TrimPrefix(arg, "--opt=")
			opts.target.OptLevel, err = parseOptLevel(value)
			if err != nil {
				return "", opts, nil, err
			}
		case arg == "--target":
			value, err := nextValue(&i, arg)
			if err != nil {
				return "", opts, nil, err
			}
			opts.target.Triple = value
		case strings.HasPrefix(arg, "--target="):
			opts.target.Triple = strings.TrimPrefix(arg, "--target=")
		case arg == "--cpu":
			value, err := nextValue(&i, arg)
			if err != nil {
				return "", opts, nil, err
			}
			opts.target.CPU = value
		case strings.HasPrefix(arg, "--cpu="):
			opts.target.CPU = strings.TrimPrefix(arg, "--cpu=")
		case arg == "--features":
			value, err := nextValue(&i, arg)
			if err != nil {
				return "", opts, nil, err
			}
			opts.target.Features = value
		case strings.HasPrefix(arg, "--features="):
			opts.target.Features = strings.TrimPrefix(arg, "--features=")
		case strings.HasPrefix(arg, "-") && arg != "-":
			return "", opts, nil, newArgError(true, "unknown option %q", arg)
		default:
			args = append(args, arg)
		}
	}
	if len(args) == 0 {
		return "", opts, nil, newArgError(true, "missing stage")
	}
	return args[0], opts, args[1:], nil
}

func parseErrorFormat(value string) (errorFormat, error) {
	switch errorFormat(value) {
	case formatText, formatJSON:
		return errorFormat(value), nil
	default:
		return formatText, newArgError(true, "unknown error format %q (expected text or json)", value)
	}
}

func parseOptLevel(value string) (config.OptLevel, error) {
	level, err := config.ParseOptLevel(value)
	if err != nil {
		return config.OptDefault, newArgError(true, "%v", err)
	}
	return level, nil
}

func (c *cli) errorf(code int, format string, args ...any) int {
	fmt.Fprintf(c.stderr, "error: "+format+"\n", args...)
	return code
}

func (c *cli) usageFailure(format string, args ...any) int {
	fmt.Fprintf(c.stderr, "error: "+format+"\n", args...)
	_, _ = io.WriteString(c.stderr, usageText)
	return exitUsage
}

type stageInput struct {
	filePath    string
	projectRoot string
}

// resolveInput validates the requested path before any session or loader is created:
// a regular .sim file keeps its directory as project root, while a directory selects
// project mode for the stages that support it.
func resolveInput(path string, allowDir bool) (stageInput, error) {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return stageInput{}, fmt.Errorf("input path does not exist: %s", path)
		}
		return stageInput{}, fmt.Errorf("stat input path %s: %v", path, err)
	}
	if info.IsDir() {
		if !allowDir {
			return stageInput{}, fmt.Errorf("stage requires a regular %s file, not a directory: %s", config.SourceCodeFileExtName, path)
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			return stageInput{}, fmt.Errorf("resolve project directory %s: %v", path, err)
		}
		return stageInput{projectRoot: abs}, nil
	}
	if !info.Mode().IsRegular() {
		return stageInput{}, fmt.Errorf("input path is not a regular file or directory: %s", path)
	}
	if filepath.Ext(path) != config.SourceCodeFileExtName {
		return stageInput{}, fmt.Errorf("source file must have %s extension: %s", config.SourceCodeFileExtName, path)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return stageInput{}, fmt.Errorf("resolve source path %s: %v", path, err)
	}
	return stageInput{filePath: path, projectRoot: filepath.Dir(abs)}, nil
}

func (c *cli) readSource(path string) (*reader.Source, error) {
	src, err := reader.Load(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %v", path, err)
	}
	return src, nil
}

func (c *cli) handleDiagnostics(reporter *report.Reporter, format errorFormat) int {
	hasErrors, err := c.printDiagnostics(reporter, format)
	if err != nil {
		return c.errorf(exitFailure, "write diagnostics: %v", err)
	}
	if hasErrors {
		return exitFailure
	}
	return exitOK
}

func (c *cli) printDiagnostics(reporter *report.Reporter, format errorFormat) (bool, error) {
	if len(reporter.Diagnostics()) == 0 {
		return reporter.HasErrors(), nil
	}
	var err error
	if format == formatJSON {
		err = reporter.PrintJSON(c.stderr)
	} else {
		err = reporter.Print(c.stderr)
	}
	return reporter.HasErrors(), err
}

func (c *cli) lexSource(path string, opts cliOptions) int {
	input, err := resolveInput(path, false)
	if err != nil {
		return c.errorf(exitUsage, "%v", err)
	}
	src, err := c.readSource(input.filePath)
	if err != nil {
		return c.errorf(exitFailure, "%v", err)
	}
	reporter := report.NewReporter()
	lexer := lex.New(src, reporter)
	for {
		tok := lexer.Scan()
		if tok.Kind == token.Eof {
			break
		}
		if _, err := fmt.Fprintf(c.stdout, "%s: %s\n", tok.Pos, tok); err != nil {
			return c.errorf(exitFailure, "write tokens: %v", err)
		}
		if tok.Kind == token.Illegal {
			break
		}
	}
	return c.handleDiagnostics(reporter, opts.format)
}

func (c *cli) parseSource(path string, opts cliOptions) int {
	input, err := resolveInput(path, false)
	if err != nil {
		return c.errorf(exitUsage, "%v", err)
	}
	src, err := c.readSource(input.filePath)
	if err != nil {
		return c.errorf(exitFailure, "%v", err)
	}
	session := driver.New(config.Options{ProjectRoot: input.projectRoot, Target: opts.target})
	file := session.ParseSource(input.filePath, src.Bytes())
	if code := c.handleDiagnostics(session.Reporter(), opts.format); code != exitOK {
		return code
	}
	if err := dump.AST(c.stdout, file); err != nil {
		return c.errorf(exitFailure, "write AST: %v", err)
	}
	return exitOK
}

func (c *cli) analyzeSource(path string, opts cliOptions) int {
	input, err := resolveInput(path, true)
	if err != nil {
		return c.errorf(exitUsage, "%v", err)
	}
	session := driver.New(config.Options{ProjectRoot: input.projectRoot, Target: opts.target})
	program := session.LoadProgram()
	if code := c.handleDiagnostics(session.Reporter(), opts.format); code != exitOK {
		return code
	}
	if program == nil {
		return c.errorf(exitFailure, "analysis produced no program")
	}
	if err := dump.HIR(c.stdout, program); err != nil {
		return c.errorf(exitFailure, "write HIR: %v", err)
	}
	return exitOK
}

func (c *cli) codegenSource(path string, opts cliOptions) int {
	input, err := resolveInput(path, true)
	if err != nil {
		return c.errorf(exitUsage, "%v", err)
	}
	session := driver.New(config.Options{ProjectRoot: input.projectRoot, Target: opts.target})
	program := session.LoadProgram()
	if code := c.handleDiagnostics(session.Reporter(), opts.format); code != exitOK {
		return code
	}
	if program == nil {
		return c.errorf(exitFailure, "analysis produced no program")
	}

	backend, err := compiler.NewBackend(session.Options())
	if err != nil {
		return c.errorf(exitFailure, "initialize LLVM backend: %v", err)
	}
	defer backend.Close()

	lirProgram, err := lower.Lower(program)
	if err != nil {
		return c.errorf(exitFailure, "lowering failed: %v", err)
	}
	ctx := llvm.NewContext()
	defer ctx.Close()
	modules, err := backend.GenerateModules(ctx, lirProgram)
	if err != nil {
		return c.errorf(exitFailure, "LLVM code generation failed: %v", err)
	}
	defer func() {
		for _, module := range modules {
			module.Close()
		}
	}()
	for i, module := range modules {
		if i > 0 {
			if _, err := fmt.Fprintln(c.stdout); err != nil {
				return c.errorf(exitFailure, "write LLVM IR: %v", err)
			}
		}
		if _, err := fmt.Fprint(c.stdout, module.String()); err != nil {
			return c.errorf(exitFailure, "write LLVM IR: %v", err)
		}
	}
	return exitOK
}

func (c *cli) compileSource(path string, opts cliOptions) int {
	input, err := resolveInput(path, true)
	if err != nil {
		return c.errorf(exitUsage, "%v", err)
	}
	session := driver.New(config.Options{ProjectRoot: input.projectRoot, Target: opts.target})
	program := session.LoadProgram()
	if code := c.handleDiagnostics(session.Reporter(), opts.format); code != exitOK {
		return code
	}
	if program == nil {
		return c.errorf(exitFailure, "analysis produced no program")
	}

	output := opts.output
	if output == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return c.errorf(exitFailure, "get working directory: %v", err)
		}
		output = filepath.Join(cwd, "main.out")
	}
	if err := session.Compile(program, output); err != nil {
		return c.errorf(exitFailure, "compile failed: %v", err)
	}
	return exitOK
}

func (c *cli) debugSource(path string, opts cliOptions) int {
	input, err := resolveInput(path, true)
	if err != nil {
		return c.errorf(exitUsage, "%v", err)
	}
	session := driver.New(config.Options{ProjectRoot: input.projectRoot, Target: opts.target})
	program := session.LoadProgram()
	if code := c.handleDiagnostics(session.Reporter(), opts.format); code != exitOK {
		return code
	}
	if program == nil {
		return c.errorf(exitFailure, "analysis produced no program")
	}

	dir, err := os.MkdirTemp("", "sim-debug-*")
	if err != nil {
		return c.errorf(exitFailure, "create debug directory: %v", err)
	}
	defer os.RemoveAll(dir)

	output := filepath.Join(dir, "main.out")
	if err := session.Compile(program, output); err != nil {
		return c.errorf(exitFailure, "compile failed: %v", err)
	}

	cmd := exec.Command(output)
	cmd.Dir = dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, c.stdout, c.stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return processExitCode(exitErr.ProcessState)
		}
		return c.errorf(exitFailure, "run %s: %v", output, err)
	}
	return exitOK
}

// processExitCode maps a child process exit status to a deliberate CLI exit code.
// Signal termination uses the conventional 128+signal value instead of Go's -1.
func processExitCode(state *os.ProcessState) int {
	if state == nil {
		return exitFailure
	}
	if status, ok := state.Sys().(syscall.WaitStatus); ok {
		if status.Signaled() {
			code := 128 + int(status.Signal())
			if code > 255 {
				return 255
			}
			return code
		}
		if status.Exited() {
			return status.ExitStatus()
		}
	}
	if code := state.ExitCode(); code >= 0 {
		return code
	}
	return exitFailure
}
