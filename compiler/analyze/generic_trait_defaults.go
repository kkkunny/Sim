package analyze

import (
	"sort"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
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
				// Self / Self::Assoc 只在声明处（trait/impl 方法）上下文中可解析，
				// 预扫描阶段没有该上下文；含 Self 的实参留待真正声明/实例化时解析，
				// 避免推测实例化产生 invalid-self-context 噪声诊断。
				if typeExprReferencesSelfContext(arg) {
					concrete = false
					break
				}
				refsFound := make(map[string]bool)
				a.scanTypeExprParamReferences(arg, params, refsFound)
				if len(refsFound) > 0 {
					concrete = false
					break
				}
			}
			if !concrete {
				continue
			}
			originalReporter := a.reporter
			capture := report.NewReporter()
			restoreMain := a.swapReporter(capture)
			tmpl, matched := a.resolveGenericTraitTemplate(ref, false)
			var restoreOwner func()
			var originalOwner *report.Reporter
			if matched && tmpl != nil && !tmpl.builtin && tmpl.owner != nil && tmpl.owner != a {
				originalOwner = tmpl.owner.reporter
				restoreOwner = tmpl.owner.swapReporter(capture)
			}
			if matched && tmpl != nil && !tmpl.builtin {
				restoreSubst := a.swapTypeSubst(nil)
				_ = a.resolveTraitRef(ref)
				restoreSubst()
			}
			if restoreOwner != nil {
				restoreOwner()
			}
			restoreMain()
			// 真实诊断回传主报告器，由 Reporter 按规范化位置与内容去重；
			// 不再静默吞掉实例化约束/签名错误。
			diags := capture.Diagnostics()
			for i := range diags {
				diag := diags[i]
				originalReporter.Report(&diag)
				if originalOwner != nil && originalOwner != originalReporter {
					originalOwner.Report(&diag)
				}
			}
		}
	}
}

// typeExprReferencesSelfContext 报告类型表达式是否引用声明上下文的 `Self` 或 `Self::Assoc`。
// 这些表达式不能在 trait 引用的推测具体化预扫描中脱离声明上下文解析。
func typeExprReferencesSelfContext(expr ast.TypeExpr) bool {
	if expr == nil {
		return false
	}
	found := false
	isSelfToken := func(tok token.Token) bool {
		return tok.Kind == token.SelfType || tok.Kind == token.Self
	}
	ast.Walk(&ast.File{Decls: []ast.Decl{&ast.TypeDecl{Underlying: expr}}}, ast.Visitor{
		TypeExpr: func(t ast.TypeExpr) {
			if found || t == nil {
				return
			}
			switch x := t.(type) {
			case *ast.TypeName:
				if isSelfToken(x.Name) {
					found = true
				}
			case *ast.TypePath:
				if len(x.Segments) > 0 && isSelfToken(x.Segments[0]) {
					found = true
				}
			}
		},
		Expr: func(e ast.Expr) {
			if found || e == nil {
				return
			}
			switch x := e.(type) {
			case *ast.IdentExpr:
				if isSelfToken(x.Name) {
					found = true
				}
			case *ast.PathExpr:
				if len(x.Path) > 0 && isSelfToken(x.Path[0]) {
					found = true
				}
			}
		},
	})
	return found
}

type defaultValidationTask struct {
	analyzer *Analyzer
	trait    *hir.Trait
	method   *hir.TraitMethod
	decl     *ast.FnDecl
	subst    map[string]types.Type
}

// enqueueTraitDefaultTasks 把 trait 实例中尚未验证的默认方法加入共享工作队列。
// 返回是否有任务入队；重复调用由 defaultQueued/defaultValidated 去重。
func (s *traitDeclStore) enqueueTraitDefaultTasks(owner *Analyzer, trait *hir.Trait) bool {
	if s == nil || owner == nil || trait == nil || traitReferencesSyntheticProbe(trait) {
		return false
	}
	if s.defaultValidated == nil {
		s.defaultValidated = make(map[traitDefaultKey]bool)
	}
	if s.defaultQueued == nil {
		s.defaultQueued = make(map[traitDefaultKey]bool)
	}
	enqueued := false
	for _, method := range trait.Methods {
		if method == nil || !method.HasBody || method.Fn == nil {
			continue
		}
		decl := s.decls[method]
		if decl == nil || decl.Body == nil {
			// 泛型 trait 的泛型方法默认实现属于通用方法模板，仅在实例化时
			// 分析方法体（与未使用的普通泛型函数保持一致的惰性校验）。
			continue
		}
		key := traitDefaultKey{trait: trait, decl: decl}
		if s.defaultValidated[key] || s.defaultQueued[key] {
			continue
		}
		if s.defaultAnalyzed[key] {
			// 具体/generic impl 合成默认方法体时已按具体 Self 分析过同一来源声明。
			s.defaultValidated[key] = true
			continue
		}
		var subst map[string]types.Type
		if stored := s.substs[method]; stored != nil {
			subst = make(map[string]types.Type, len(stored))
			for k, v := range stored {
				subst[k] = v
			}
		}
		s.defaultQueued[key] = true
		s.defaultQueue = append(s.defaultQueue, &defaultValidationTask{
			analyzer: owner,
			trait:    trait,
			method:   method,
			decl:     decl,
			subst:    subst,
		})
		enqueued = true
	}
	return enqueued
}

func sortedGenericTraitInstances(a *Analyzer) []*hir.Trait {
	if a == nil || len(a.genericTraitInstances) == 0 {
		return nil
	}
	seen := make(map[*hir.Trait]bool)
	var traits []*hir.Trait
	for _, instances := range a.genericTraitInstances {
		for _, trait := range instances {
			if trait == nil || seen[trait] {
				continue
			}
			seen[trait] = true
			traits = append(traits, trait)
		}
	}
	sort.Slice(traits, func(i, j int) bool {
		if traits[i].PackagePath != traits[j].PackagePath {
			return traits[i].PackagePath < traits[j].PackagePath
		}
		if traits[i].Name != traits[j].Name {
			return traits[i].Name < traits[j].Name
		}
		return traits[i].TypeArgs < traits[j].TypeArgs
	})
	return traits
}

// validateGenericTraitDefaults 在泛型 trait 的声明包中校验尚未由合成 impl 方法体
// 覆盖的默认方法体。每个 trait 实例独立分析一次（带其实参替换与约束假设），
// 已经在具体/generic impl 中合成并分析过的同一来源声明+实例通过 traitDeclStore 标记共享。
func (a *Analyzer) validateGenericTraitDefaults() bool {
	return validateGenericTraitDefaultsAcross([]*Analyzer{a})
}

// validateGenericTraitDefaultsAcross 以固定点工作队列跨分析器验证默认方法体：
// 验证过程中新实例化的泛型 trait（可能属于已访问过的分析器）会即时入队，
// 直到没有待验证实例。defaultValidated 仅在分析完成或确认已由合成 impl 分析后标记。
func validateGenericTraitDefaultsAcross(analyzers []*Analyzer) bool {
	var store *traitDeclStore
	for _, a := range analyzers {
		if a != nil && a.traitDeclStore != nil {
			store = a.traitDeclStore
			break
		}
	}
	if store == nil {
		return false
	}
	if store.defaultAnalyzed == nil {
		store.defaultAnalyzed = make(map[traitDefaultKey]bool)
	}
	if store.defaultValidated == nil {
		store.defaultValidated = make(map[traitDefaultKey]bool)
	}
	if store.defaultQueued == nil {
		store.defaultQueued = make(map[traitDefaultKey]bool)
	}
	// 先收集每个分析器现有的泛型 trait 实例，随后在 validationActive 期间
	// 新创建的实例由 instantiateGenericTrait 即时入队。
	for _, a := range analyzers {
		if a == nil {
			continue
		}
		for _, trait := range sortedGenericTraitInstances(a) {
			store.enqueueTraitDefaultTasks(a, trait)
		}
	}
	store.validationActive = true
	defer func() { store.validationActive = false }()

	analyzedAny := false
	for len(store.defaultQueue) > 0 {
		task := store.defaultQueue[0]
		store.defaultQueue[0] = nil
		store.defaultQueue = store.defaultQueue[1:]
		if task == nil || task.analyzer == nil || task.trait == nil || task.method == nil || task.decl == nil {
			continue
		}
		key := traitDefaultKey{trait: task.trait, decl: task.decl}
		delete(store.defaultQueued, key)
		if store.defaultValidated[key] {
			continue
		}
		if task.analyzer.analyzeDefaultValidationTask(task) {
			analyzedAny = true
		}
	}
	return analyzedAny
}

func (a *Analyzer) analyzeDefaultValidationTask(task *defaultValidationTask) bool {
	if a == nil || task == nil {
		return false
	}
	store := a.traitDeclStore
	if store == nil {
		return false
	}
	key := traitDefaultKey{trait: task.trait, decl: task.decl}
	if store.defaultValidated[key] {
		return false
	}
	if store.defaultAnalyzed[key] {
		store.defaultValidated[key] = true
		return false
	}
	if traitReferencesSyntheticProbe(task.trait) {
		return false
	}
	fn := task.method.Fn
	if fn == nil {
		store.defaultValidated[key] = true
		return false
	}
	if a.fnBodyStates == nil {
		a.fnBodyStates = make(map[*hir.Function]fnBodyState)
	}
	if fn.Body != nil || a.fnBodyStates[fn] == fnBodyDone || a.fnBodyStates[fn] == fnBodyFailed {
		store.defaultValidated[key] = true
		return false
	}
	if a.fnBodyStates[fn] == fnBodyAnalyzing {
		return false
	}
	restoreValidation := a.enterValidationOnlyContext()
	defer restoreValidation()

	savedAssumptions := a.typeAssumptions
	a.typeAssumptions = a.buildTraitAssumptions(task.trait, task.method.Where)
	defer func() { a.typeAssumptions = savedAssumptions }()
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
	if body == nil {
		a.fnBodyStates[fn] = fnBodyFailed
		store.defaultValidated[key] = true
		return false
	}
	fn.Body = body
	a.fnBodyStates[fn] = fnBodyDone
	store.defaultValidated[key] = true
	a.registerValidationBody(fn)
	return true
}
