package lower_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kkkunny/Sim/compiler/config"
	"github.com/kkkunny/Sim/compiler/driver"
	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/types"
)

func nestedPairSource(depth int) string {
	var b strings.Builder
	b.WriteString(`type Pair<T> = (T, T)
type Node struct {
    value: i32,
    next: () -> Node,
}
`)
	for i := 1; i <= depth; i++ {
		if i == 1 {
			fmt.Fprintf(&b, "type P1 = Pair::<Node>\n")
		} else {
			fmt.Fprintf(&b, "type P%d = Pair::<P%d>\n", i, i-1)
		}
	}
	b.WriteString("fn leaf() -> Node {\n    return Node { value: 0, next: leaf }\n}\n")
	fmt.Fprintf(&b, "fn main() {\n    let a: Node = leaf()\n    let p: P%d\n    let _ = p\n    let _ = a\n    {}\n}\n", depth)
	return b.String()
}

func TestLowerNestedSharedPairOverRecursiveNodeStaysCompact(t *testing.T) {
	source := nestedPairSource(12)
	session := driver.New(config.Options{})
	hirProgram := session.AnalyzeSource("nested_pair.sim", []byte(source))
	if hirProgram == nil {
		t.Fatalf("frontend diagnostics: %+v", session.Reporter().Diagnostics())
	}
	type result struct {
		program *lir.Program
		err     error
	}
	done := make(chan result, 1)
	go func() {
		program, err := session.Lower(hirProgram)
		done <- result{program: program, err: err}
	}()
	var program *lir.Program
	select {
	case res := <-done:
		if res.err != nil {
			t.Fatalf("lower: %v", res.err)
		}
		program = res.program
	case <-time.After(5 * time.Second):
		t.Fatal("lowering nested shared pair over recursive Node did not finish within deadline")
	}
	mainFn := findFunction(t, program, "main")
	if len(mainFn.Blocks) > 64 {
		t.Fatalf("main has %d blocks, want compact drop state Cfg", len(mainFn.Blocks))
	}
	dropFlags := 0
	for _, local := range mainFn.Locals {
		if strings.HasSuffix(local.Name, ".drop") && types.Equal(local.Type, types.BoolType) {
			dropFlags++
		}
	}
	if dropFlags > 8 {
		t.Fatalf("main retains %d per-leaf drop flags, want collapsed aggregate flags", dropFlags)
	}
	glues := 0
	for _, fn := range program.Functions() {
		if strings.HasPrefix(fn.Symbol.Name, "$lir$drop$") {
			glues++
		}
	}
	if glues > 64 {
		t.Fatalf("program generated %d drop glue functions, want linear shared-type glues", glues)
	}
}

func TestLowerDeepPartialMoveStaysCompact(t *testing.T) {
	for _, depth := range []int{11, 12} {
		t.Run(fmt.Sprintf("depth%d", depth), func(t *testing.T) {
			source := nestedPairSource(depth)
			source = strings.Replace(source, "    let _ = p\n", "", 1)
			source = strings.Replace(source, fmt.Sprintf("    let p: P%d\n", depth), fmt.Sprintf("    let p: P%d\n    let q = p[0]\n    let _ = q\n", depth), 1)
			session := driver.New(config.Options{})
			hirProgram := session.AnalyzeSource("nested_pair_partial.sim", []byte(source))
			if hirProgram == nil {
				t.Fatalf("frontend diagnostics: %+v", session.Reporter().Diagnostics())
			}
			type result struct {
				program *lir.Program
				err     error
			}
			done := make(chan result, 1)
			go func() {
				program, err := session.Lower(hirProgram)
				done <- result{program: program, err: err}
			}()
			select {
			case res := <-done:
				if res.err != nil {
					t.Fatalf("lower: %v", res.err)
				}
				mainFn := findFunction(t, res.program, "main")
				if len(mainFn.Blocks) > 64 {
					t.Fatalf("main has %d blocks, want compact drop state CFG", len(mainFn.Blocks))
				}
				dropFlags := 0
				for _, local := range mainFn.Locals {
					if strings.HasSuffix(local.Name, ".drop") && types.Equal(local.Type, types.BoolType) {
						dropFlags++
					}
				}
				if dropFlags > 8 {
					t.Fatalf("main retains %d drop flags, want path-scoped flags only", dropFlags)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("lowering deep partial move did not finish within deadline")
			}
		})
	}
}

func deepTempPartialMoveSource(depth int) string {
	var b strings.Builder
	b.WriteString(`type Pair<T> = (T, T)
type Node struct {
    value: i32,
    next: () -> Node,
}
`)
	for i := 1; i <= depth; i++ {
		if i == 1 {
			fmt.Fprintf(&b, "type P1 = Pair::<Node>\n")
		} else {
			fmt.Fprintf(&b, "type P%d = Pair::<P%d>\n", i, i-1)
		}
	}
	fmt.Fprintf(&b, "fn make() -> P%d {\n    let p: P%d\n    return p\n}\n", depth, depth)
	fmt.Fprintf(&b, "fn main() {\n    let q = make()[0]\n    let _ = q\n    {}\n}\n")
	return b.String()
}

func TestLowerDeepTempPartialMoveStaysCompact(t *testing.T) {
	source := deepTempPartialMoveSource(12)
	session := driver.New(config.Options{})
	hirProgram := session.AnalyzeSource("deep_temp_partial.sim", []byte(source))
	if hirProgram == nil {
		t.Fatalf("frontend diagnostics: %+v", session.Reporter().Diagnostics())
	}
	type result struct {
		program *lir.Program
		err     error
	}
	done := make(chan result, 1)
	go func() {
		program, err := session.Lower(hirProgram)
		done <- result{program: program, err: err}
	}()
	select {
	case res := <-done:
		if res.err != nil {
			t.Fatalf("lower: %v", res.err)
		}
		mainFn := findFunction(t, res.program, "main")
		if len(mainFn.Blocks) > 64 {
			t.Fatalf("main has %d blocks, want compact drop state CFG", len(mainFn.Blocks))
		}
		dropFlags := 0
		for _, local := range mainFn.Locals {
			if strings.HasSuffix(local.Name, ".drop") && types.Equal(local.Type, types.BoolType) {
				dropFlags++
			}
		}
		if dropFlags > 8 {
			t.Fatalf("main retains %d drop flags, want path-scoped flags only", dropFlags)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("lowering deep temp partial move did not finish within deadline")
	}
}
