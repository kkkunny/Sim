package codegen_test

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/codegen"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/mangle"
	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
)

func TestGenerateDropsStructFieldsInDeclarationOrder(t *testing.T) {
	program := frontendProgram(t, `type A struct {
    mut x: i32,
}
impl Drop for A {
    fn drop(self: &mut Self) {
        let seen: bool = self.x == 0
        let _ = seen
    }
}
type B struct {
    mut y: i32,
}
impl Drop for B {
    fn drop(self: &mut Self) {
        let seen: bool = self.y == 0
        let _ = seen
    }
}
type Pair struct {
    a: A,
    b: B,
}
fn main() {
    let pair = Pair { a: A { x: 1 }, b: B { y: 2 } }
    let seen: bool = pair.a.x == 1 && pair.b.y == 2
    let _ = seen
    {}
}`)
	symA := dropMethodSymbol(t, program, "A")
	symB := dropMethodSymbol(t, program, "B")
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "drop-order")
	defer module.Close()
	module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
	if err := codegen.Generate(ctx, module, program); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	text := module.String()
	posA := strings.Index(text, "call void @"+symA+"(")
	posB := strings.Index(text, "call void @"+symB+"(")
	if posA < 0 || posB < 0 {
		t.Fatalf("missing drop calls for A (%d) or B (%d):\n%s", posA, posB, text)
	}
	if posA >= posB {
		t.Fatalf("field drop order should be a then b, got A at %d and B at %d:\n%s", posA, posB, text)
	}
}

func TestGenerateTrapPathHasNoDropCalls(t *testing.T) {
	program := frontendProgram(t, `type Guard struct {
    mut trap: bool,
}
impl Drop for Guard {
    fn drop(self: &mut Self) {
        let seen: bool = self.trap
        let _ = seen
    }
}
fn main() {
    let guard = Guard { trap: true }
    let seen: bool = guard.trap
    let _ = seen
    let bad: i32 = 1 / 0
    let _ = bad
    {}
}`)
	sym := dropMethodSymbol(t, program, "Guard")
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "drop-trap")
	defer module.Close()
	module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
	if err := codegen.Generate(ctx, module, program); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	text := module.String()
	if !strings.Contains(text, "call void @"+sym+"(") {
		t.Fatalf("expected drop call in normal cleanup path:\n%s", text)
	}
	trapBlock := findBlock(text, "trap:")
	if trapBlock == "" {
		t.Fatalf("missing trap block:\n%s", text)
	}
	if strings.Contains(trapBlock, "@"+sym) {
		t.Fatalf("trap block must not call Drop:\n%s", trapBlock)
	}
}

func dropMethodSymbol(t *testing.T, program *hir.Program, typeName string) string {
	t.Helper()
	for _, pkg := range program.Packages {
		for _, impl := range pkg.Impls {
			if impl == nil || impl.Trait == nil || impl.Trait.Name != "Drop" || !impl.Trait.Builtin {
				continue
			}
			if impl.SelfType.String() != typeName {
				continue
			}
			method := impl.Methods["drop"]
			if method == nil || method.Fn == nil {
				t.Fatalf("Drop impl for %s has no drop method", typeName)
			}
			return mangle.FunctionSymbol(method.Fn)
		}
	}
	t.Fatalf("drop method for %s not found", typeName)
	return ""
}

func findBlock(moduleText, label string) string {
	lines := strings.Split(moduleText, "\n")
	start := -1
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == label || strings.HasPrefix(trimmed, label+" ") || strings.HasPrefix(trimmed, label+";") {
			start = i
			break
		}
	}
	if start < 0 {
		return ""
	}
	var b strings.Builder
	for i := start + 1; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if trimmed == "}" {
			break
		}
		if strings.HasSuffix(strings.TrimSpace(strings.SplitN(trimmed, ";", 2)[0]), ":") {
			break
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}
