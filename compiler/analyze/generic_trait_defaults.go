package analyze

import (
	"sort"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

// instantiateConcreteGenericTraitRefs 为源码中类型实参完全具体的泛型 trait 引用
// 建立实例，使未实例化泛型声明（例如仅出现在约束里的 Wrapper<i32>）的默认方法体
// 也能进入声明包校验。含泛型形参的引用留待真正实例化时处理。
func (a *Analyzer) instantiateConcreteGenericTraitRefs(file *ast.File) {
	if a == nil || file == nil {
		return
	}
	for _, decl := range file.Decls {
		if decl == nil {
			continue
		}
		params := make(map[string]*ast.TypeParam)
		var refs []*ast.TraitRef
		ast.Walk(&ast.File{Decls: []ast.Decl{decl}}, ast.Visitor{
			Decl: func(d ast.Decl) {
				var typeParams []*ast.TypeParam
				switch x := d.(type) {
				case *ast.FnDecl:
					typeParams = x.TypeParams
				case *ast.TypeDecl:
					typeParams = x.TypeParams
				case *ast.TraitDecl:
					typeParams = x.TypeParams
				case *ast.ImplDecl:
					typeParams = x.TypeParams
				}
				for _, p := range typeParams {
					if p != nil {
						params[p.Name.Text] = p
					}
				}
			},
			TraitRef: func(ref *ast.TraitRef) {
				if ref != nil {
					refs = append(refs, ref)
				}
			},
		})
		if len(refs) == 0 {
			continue
		}
		for _, ref := range refs {
			concrete := true
			for _, arg := range ref.Args {
				refsFound := make(map[string]bool)
				scanTypeExprParamReferences(arg, params, refsFound)
				if len(refsFound) > 0 {
					concrete = false
					break
				}
			}
			if !concrete {
				continue
			}
			quiet := a.swapReporter(report.NewReporter())
			tmpl, matched := a.resolveGenericTraitTemplate(ref, false)
			var restoreOwner func()
			if matched && tmpl != nil && !tmpl.builtin && tmpl.owner != nil && tmpl.owner != a {
				restoreOwner = tmpl.owner.swapReporter(report.NewReporter())
			}
			if matched && tmpl != nil && !tmpl.builtin {
				restoreSubst := a.swapTypeSubst(nil)
				_ = a.resolveTraitRef(ref)
				restoreSubst()
			}
			if restoreOwner != nil {
				restoreOwner()
			}
			quiet()
		}
	}
}

// validateGenericTraitDefaults 在泛型 trait 的声明包中校验尚未由合成 impl 方法体
// 覆盖的默认方法体。每个 trait 实例独立分析一次（带其实参替换与约束假设），已被
// 具体/泛型 impl 合成并分析过的同一来源声明+实例通过 traitDeclStore 标记共享，
// 避免重复分析或重复生成隐藏闭包。
func (a *Analyzer) validateGenericTraitDefaults() bool {
	if a == nil || a.traitDeclStore == nil || len(a.genericTraitInstances) == 0 {
		return false
	}
	store := a.traitDeclStore
	if store.defaultAnalyzed == nil {
		store.defaultAnalyzed = make(map[traitDefaultKey]bool)
	}
	if store.defaultValidated == nil {
		store.defaultValidated = make(map[traitDefaultKey]bool)
	}
	var tmpls []*genericTrait
	seenTmpl := make(map[*genericTrait]bool)
	for _, tmpl := range a.genericTraitOrder {
		if tmpl != nil && !seenTmpl[tmpl] {
			seenTmpl[tmpl] = true
			tmpls = append(tmpls, tmpl)
		}
	}
	var extra []*genericTrait
	for tmpl := range a.genericTraitInstances {
		if tmpl != nil && !seenTmpl[tmpl] {
			seenTmpl[tmpl] = true
			extra = append(extra, tmpl)
		}
	}
	sort.Slice(extra, func(i, j int) bool {
		if extra[i].packagePath != extra[j].packagePath {
			return extra[i].packagePath < extra[j].packagePath
		}
		return extra[i].name < extra[j].name
	})
	tmpls = append(tmpls, extra...)

	type defaultTask struct {
		trait  *hir.Trait
		method *hir.TraitMethod
		decl   *ast.FnDecl
		subst  map[string]types.Type
	}
	var tasks []defaultTask
	for _, tmpl := range tmpls {
		instances := a.genericTraitInstances[tmpl]
		if len(instances) == 0 {
			continue
		}
		keys := make([]string, 0, len(instances))
		for key := range instances {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			trait := instances[key]
			if trait == nil || traitReferencesSyntheticProbe(trait) {
				continue
			}
			for _, method := range trait.Methods {
				if method == nil || !method.HasBody || method.Fn == nil {
					continue
				}
				decl := store.decls[method]
				if decl == nil || decl.Body == nil {
					continue
				}
				markKey := traitDefaultKey{trait: trait, decl: decl}
				if store.defaultValidated[markKey] {
					continue
				}
				store.defaultValidated[markKey] = true
				if store.defaultAnalyzed[markKey] {
					continue
				}
				var subst map[string]types.Type
				if stored := store.substs[method]; stored != nil {
					subst = make(map[string]types.Type, len(stored))
					for k, v := range stored {
						subst[k] = v
					}
				}
				tasks = append(tasks, defaultTask{trait: trait, method: method, decl: decl, subst: subst})
			}
		}
	}
	if len(tasks) == 0 {
		return false
	}
	analyzedAny := false
	for _, task := range tasks {
		fn := task.method.Fn
		if fn == nil || fn.Body != nil {
			continue
		}
		if a.fnBodyStates == nil {
			a.fnBodyStates = make(map[*hir.Function]fnBodyState)
		}
		if a.fnBodyStates[fn] != fnBodyUnvisited {
			continue
		}
		markKey := traitDefaultKey{trait: task.trait, decl: task.decl}
		if store.defaultAnalyzed[markKey] {
			continue
		}
		savedBounds := a.boundTraits
		if stored := store.traitBounds[task.trait]; stored != nil {
			bounds := make(map[hir.TraitKey]bool, len(stored))
			for k := range stored {
				bounds[k] = true
			}
			a.boundTraits = bounds
		} else {
			a.boundTraits = make(map[hir.TraitKey]bool)
		}
		a.fnBodyStates[fn] = fnBodyAnalyzing
		ctx := a.enterRuntimeBodyContext()
		a.currentTrait = task.trait
		a.currentImpl = nil
		a.implSelf = nil
		a.typeSubst = task.subst
		body := a.analyzeFunctionBody(task.decl, fn)
		a.restoreCompileTimeContext(ctx)
		a.boundTraits = savedBounds
		analyzedAny = true
		if body == nil {
			a.fnBodyStates[fn] = fnBodyFailed
			continue
		}
		fn.Body = body
		a.fnBodyStates[fn] = fnBodyDone
	}
	return analyzedAny
}
