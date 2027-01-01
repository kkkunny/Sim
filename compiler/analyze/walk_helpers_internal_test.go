package analyze

import (
	"reflect"
	"testing"
	"time"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
)

func TestForEachPatternBindingLocalWalksNestedPatternsInOrder(t *testing.T) {
	a := &hir.Local{Name: "a"}
	b := &hir.Local{Name: "b"}
	c := &hir.Local{Name: "c"}
	d := &hir.Local{Name: "d"}
	pattern := &hir.TuplePattern{Elems: []hir.Pattern{
		&hir.BindingPattern{Local: a},
		&hir.WildcardPattern{},
		&hir.VariantPattern{Payload: &hir.TuplePattern{Elems: []hir.Pattern{
			&hir.BindingPattern{Local: b},
			&hir.BindingPattern{Local: c},
		}}},
		&hir.BindingPattern{Local: d},
	}}
	var got []string
	forEachPatternBindingLocal(pattern, func(local *hir.Local) {
		got = append(got, local.Name)
	})
	want := []string{"a", "b", "c", "d"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("binding order = %v, want %v", got, want)
	}
	forEachPatternBindingLocal(nil, func(*hir.Local) { t.Fatal("nil pattern visited a local") })
	forEachPatternBindingLocal(pattern, nil)
}

func TestPatternRefLocalsFiltersAndPreservesOrder(t *testing.T) {
	valueLocal := &hir.Local{Name: "v", Type: types.I32}
	refLocal := &hir.Local{Name: "r", Type: &types.Ref{}}
	fnLocal := &hir.Local{Name: "f", Type: &types.Function{}}
	pattern := &hir.TuplePattern{Elems: []hir.Pattern{
		&hir.BindingPattern{Local: valueLocal},
		&hir.VariantPattern{Payload: &hir.TuplePattern{Elems: []hir.Pattern{
			&hir.BindingPattern{Local: refLocal},
			&hir.BindingPattern{Local: fnLocal},
		}}},
	}}
	var got []string
	for _, local := range patternRefLocals(pattern) {
		got = append(got, local.Name)
	}
	want := []string{"r", "f"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ref locals = %v, want %v", got, want)
	}
	if locals := patternRefLocals(nil); len(locals) != 0 {
		t.Fatalf("nil pattern ref locals = %v, want empty", locals)
	}
}

func TestCollectLexicalScopesTracksNestedScopesAndPatternBindings(t *testing.T) {
	param := &hir.Local{Name: "p"}
	top := &hir.Local{Name: "top"}
	blockLocal := &hir.Local{Name: "block"}
	thenLocal := &hir.Local{Name: "then"}
	armA := &hir.Local{Name: "armA"}
	armB := &hir.Local{Name: "armB"}
	forLocal := &hir.Local{Name: "for"}
	fn := &hir.Function{
		Params: []*hir.Param{{Local: param}},
		Body: &hir.Block{Stmts: []hir.Stmt{
			&hir.LetStmt{Local: top},
			&hir.BlockStmt{Block: &hir.Block{Stmts: []hir.Stmt{
				&hir.LetStmt{Local: blockLocal},
			}}},
			&hir.ExprStmt{Value: &hir.IfExpr{
				Cond: &hir.LocalRef{Local: top},
				Then: &hir.Block{Stmts: []hir.Stmt{&hir.LetStmt{Local: thenLocal}}},
			}},
			&hir.ExprStmt{Value: &hir.MatchExpr{
				Scrutinee: &hir.LocalRef{Local: top},
				Arms: []*hir.MatchArm{
					{
						Pattern: &hir.TuplePattern{Elems: []hir.Pattern{
							&hir.BindingPattern{Local: armA},
							&hir.WildcardPattern{},
						}},
						Value: &hir.LocalRef{Local: armA},
					},
					{
						Pattern: &hir.VariantPattern{Payload: &hir.BindingPattern{Local: armB}},
						Value:   &hir.LocalRef{Local: armB},
					},
				},
			}},
			&hir.ExprStmt{Value: &hir.ForExpr{
				Cond: &hir.LocalRef{Local: top},
				Body: &hir.Block{Stmts: []hir.Stmt{&hir.LetStmt{Local: forLocal}}},
			}},
		}},
	}

	ls := collectLexicalScopes(fn)
	for _, local := range []*hir.Local{param, top, blockLocal, thenLocal, armA, armB, forLocal} {
		if _, ok := ls.locals[local]; !ok {
			t.Fatalf("local %s missing from lexical scopes", local.Name)
		}
	}
	root := ls.locals[param]
	if got := ls.locals[top]; got != root {
		t.Fatalf("top-level let scope = %d, want root %d", got, root)
	}
	for _, local := range []*hir.Local{blockLocal, thenLocal, armA, armB, forLocal} {
		scope := ls.locals[local]
		if scope == root {
			t.Fatalf("local %s should be in a child scope", local.Name)
		}
		if !ls.contains(root, scope) {
			t.Fatalf("root scope %d should contain %s scope %d", root, local.Name, scope)
		}
		if ls.contains(scope, root) {
			t.Fatalf("%s scope %d must not contain root scope %d", local.Name, scope, root)
		}
	}
	if ls.locals[blockLocal] == ls.locals[thenLocal] || ls.contains(ls.locals[blockLocal], ls.locals[thenLocal]) || ls.contains(ls.locals[thenLocal], ls.locals[blockLocal]) {
		t.Fatal("sibling block/if scopes must be distinct and unrelated")
	}
	if ls.locals[armA] == ls.locals[armB] || ls.contains(ls.locals[armA], ls.locals[armB]) || ls.contains(ls.locals[armB], ls.locals[armA]) {
		t.Fatal("distinct match arm scopes must be unrelated")
	}
	if empty := collectLexicalScopes(nil); len(empty.locals) != 0 || len(empty.parents) != 0 {
		t.Fatalf("nil function scopes = %+v, want empty", empty)
	}
}

func TestForEachLoopBreakValueSkipsNestedLoopBodies(t *testing.T) {
	breakValue := func(v uint64) *hir.BreakStmt {
		return &hir.BreakStmt{Value: &hir.IntLit{Value: v}}
	}
	exprStmt := func(expr hir.Expr) hir.Stmt {
		return &hir.ExprStmt{Value: expr}
	}
	block := func(stmts ...hir.Stmt) *hir.Block {
		return &hir.Block{Stmts: stmts}
	}
	body := block(
		exprStmt(&hir.BlockExpr{Block: block(breakValue(1))}),
		exprStmt(&hir.IfExpr{
			Cond: &hir.IntLit{Value: 0},
			Then: block(breakValue(2)),
			Else: &hir.BlockExpr{Block: block(breakValue(3))},
		}),
		exprStmt(&hir.MatchExpr{
			Scrutinee: &hir.IntLit{Value: 0},
			Arms: []*hir.MatchArm{{
				Pattern: &hir.WildcardPattern{},
				Value:   &hir.BlockExpr{Block: block(breakValue(4))},
			}},
		}),
		exprStmt(&hir.ForExpr{
			Infinite: false,
			Cond:     &hir.BlockExpr{Block: block(breakValue(5))},
			Body:     block(breakValue(6)),
		}),
		exprStmt(&hir.ForExpr{
			Infinite: true,
			Body:     block(breakValue(7)),
		}),
		exprStmt(&hir.CallExpr{Args: []hir.Expr{
			&hir.BlockExpr{Block: block(breakValue(8))},
		}}),
		breakValue(9),
	)

	var got []uint64
	forEachLoopBreakValue(body, func(expr hir.Expr) {
		lit, ok := expr.(*hir.IntLit)
		if !ok {
			t.Fatalf("break value = %T, want *hir.IntLit", expr)
		}
		got = append(got, lit.Value)
	})
	want := []uint64{1, 2, 3, 4, 5, 8, 9}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("break values = %v, want %v", got, want)
	}
	forEachLoopBreakValue(nil, func(hir.Expr) { t.Fatal("nil block visited a break value") })
	forEachLoopBreakValue(body, nil)
}

func TestFinalizeRestrictedValuesTerminatesForBodylessRestrictedClosure(t *testing.T) {
	closure := &hir.Function{Name: "$closure", Restricted: true}
	fn := &hir.Function{Name: "main", Body: &hir.Block{Stmts: []hir.Stmt{
		&hir.ExprStmt{Value: &hir.FnExpr{Function: closure}},
	}}}
	pkg := &hir.Package{Functions: []*hir.Function{fn}}
	a := &Analyzer{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.finalizeRestrictedValues(pkg, nil)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("finalizeRestrictedValues did not terminate for restricted closure without body")
	}
}

func TestClosureDepthCountsDeepChainsWithoutCap(t *testing.T) {
	const depth = 200
	fns := make([]*hir.Function, depth+1)
	for i := range fns {
		fns[i] = &hir.Function{}
	}
	parents := make(map[*hir.Function]*hir.Function, depth)
	for i := 1; i < len(fns); i++ {
		parents[fns[i]] = fns[i-1]
	}
	a := &Analyzer{closureParents: parents}
	if got := a.closureDepth(fns[depth]); got != depth {
		t.Fatalf("closureDepth = %d, want %d", got, depth)
	}
	// 防御异常 parent 环，避免深度计算死循环。
	parents[fns[0]] = fns[depth]
	if got := a.closureDepth(fns[depth]); got != depth+1 {
		t.Fatalf("cyclic closureDepth = %d, want %d", got, depth+1)
	}
}

func TestMergeUniquePointersSkipsNilAndDuplicates(t *testing.T) {
	implA, implB := &hir.TraitImpl{}, &hir.TraitImpl{}
	gotImpls := mergeTraitImpls([]*hir.TraitImpl{implA}, []*hir.TraitImpl{nil, implA, implB, implB})
	if !reflect.DeepEqual(gotImpls, []*hir.TraitImpl{implA, implB}) {
		t.Fatalf("merged impls = %v, want [A B]", gotImpls)
	}
	methodA, methodB := &hir.Method{}, &hir.Method{}
	gotMethods := mergeMethods(nil, []*hir.Method{methodA, nil, methodA, methodB})
	if !reflect.DeepEqual(gotMethods, []*hir.Method{methodA, methodB}) {
		t.Fatalf("merged methods = %v, want [A B]", gotMethods)
	}
}
