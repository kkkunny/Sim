package parse

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

const (
	maxTypeArgDepth    = 1024
	maxTypeArgAttempts = 20000
	maxTypeArgWork     = maxTypeArgAttempts * 8
)

type parsedTypeArg struct {
	typ   ast.TypeExpr
	expr  ast.Expr
	final bool
}

type typeArgBudget struct {
	attempts int
	work     int
}

type typeArgMemoKey struct {
	cursor      int
	parenDepth  int
	noStructLit bool
	bound       bool
	prefer      bool
	listDepth   int
	depth       int
	angle       angleOverrideFingerprint
}

type typeArgMemoResult struct {
	args           []ast.TypeExpr
	cursor         int
	current        token.Token
	failed         bool
	limitFailed    bool
	diags          []report.Diagnostic
	angleOverrides angleOverrideState
}

// parseTypeArgs 解析 turbofish 或 trait 约束中的 `<TypeArg, ...>` 实参列表。
// 每个实参默认按贪婪模式（把 `>`/`>>` 当作比较/移位运算符）解析；只有当候选结果
// 不能落在实参分隔符上，或作为列表闭合符后的后继语法不合法时，才在同一实参上
// 回退到保守模式（把 `>`/`>>` 当作列表闭合符）。整个实参列表的结果按起始游标和
// 上下文缓存，避免嵌套候选重复展开；解析深度与尝试次数均有明确上限。
func (p *Parser) parseTypeArgs() []ast.TypeExpr {
	return p.parseTypeArgsContext(false)
}

func (p *Parser) parseTypeArgsContext(bound bool) []ast.TypeExpr {
	preferConservative := p.typeArgPreferConservative
	key := typeArgMemoKey{
		cursor:      p.cursor,
		parenDepth:  p.parenDepth,
		noStructLit: p.noStructLit,
		bound:       bound,
		prefer:      preferConservative,
		listDepth:   p.typeArgLists,
		depth:       p.typeArgDepth,
		angle:       p.angleOverrides.fingerprint,
	}
	if p.typeArgMemo != nil {
		if res, ok := p.typeArgMemo[key]; ok {
			p.cursor = res.cursor
			p.current = res.current
			p.failed = res.failed
			p.limitFailed = res.limitFailed
			p.restoreAngleOverrides(res.angleOverrides)
			for i := range res.diags {
				d := res.diags[i]
				p.reporter.Report(&d)
			}
			return res.args
		}
	}
	if p.typeArgDepth >= maxTypeArgDepth {
		p.typeArgLimitError(p.current.Pos, "type argument nesting exceeds parser limit")
		return nil
	}
	if p.typeArgBudget == nil {
		p.typeArgBudget = &typeArgBudget{}
	}
	limitBefore := p.typeArgLimitCount
	if !p.bumpTypeArgAttempt(p.current.Pos) {
		return nil
	}
	p.typeArgDepth++
	p.typeArgLists++
	defer func() {
		p.typeArgLists--
		p.typeArgDepth--
		if p.typeArgDepth == 0 {
			p.typeArgBudget = nil
		}
	}()

	outerReporter := p.reporter
	outerExpr := p.typeArgExpr
	outerStop := p.typeArgStop
	outerPrefer := p.typeArgPreferConservative
	outerBound := p.typeArgBoundContext
	outerSupp := p.typeArgSuppressed
	outerHasSupp := p.hasTypeArgSuppressed

	listReporter := report.NewReporter()
	p.reporter = listReporter
	p.typeArgExpr = 0
	p.typeArgStop = false
	p.typeArgPreferConservative = preferConservative
	p.typeArgBoundContext = bound
	p.typeArgSuppressed = token.Token{}
	p.hasTypeArgSuppressed = false
	p.failed = false
	p.limitFailed = false

	args, ok := p.parseTypeArgsListBody()
	if ok && !p.failed && !p.typeArgContinuationPlausible() {
		listReporter.Error(p.current.Pos, report.ExpectedToken,
			"expected `>` to close type arguments, found %s", describeToken(p.current))
		p.failed = true
	}
	ok = ok && !p.failed
	if !ok && len(listReporter.Diagnostics()) == 0 {
		listReporter.Error(p.current.Pos, report.ExpectedToken,
			"expected `>` to close type arguments, found %s", describeToken(p.current))
	}
	diags := append([]report.Diagnostic(nil), listReporter.Diagnostics()...)

	endCursor := p.cursor
	endCurrent := p.current
	endFailed := p.failed || !ok
	endLimitFailed := p.limitFailed

	p.reporter = outerReporter
	p.typeArgExpr = outerExpr
	p.typeArgStop = outerStop
	p.typeArgPreferConservative = outerPrefer
	p.typeArgBoundContext = outerBound
	p.typeArgSuppressed = outerSupp
	p.hasTypeArgSuppressed = outerHasSupp
	p.cursor = endCursor
	p.current = endCurrent
	p.failed = endFailed
	p.limitFailed = endLimitFailed

	res := typeArgMemoResult{
		cursor:         endCursor,
		current:        endCurrent,
		failed:         endFailed,
		limitFailed:    p.limitFailed,
		diags:          diags,
		angleOverrides: p.angleOverrides,
	}
	if ok {
		res.args = args
	}
	if p.typeArgLimitCount == limitBefore && !endLimitFailed {
		if p.typeArgMemo == nil {
			p.typeArgMemo = make(map[typeArgMemoKey]typeArgMemoResult)
		}
		p.typeArgMemo[key] = res
	}
	for i := range diags {
		d := diags[i]
		outerReporter.Report(&d)
	}
	if ok {
		return args
	}
	p.failed = true
	return nil
}

type typeArgCandidate struct {
	arg         ast.TypeExpr
	ok          bool
	stop        bool
	end         parserState
	diags       []report.Diagnostic
	supp        token.Token
	hasSupp     bool
	budgetDelta int
	limitDelta  int
}

type typeArgSearchResult struct {
	args          []ast.TypeExpr
	ok            bool
	diags         []report.Diagnostic
	failState     parserState
	attemptsDelta int
	limitDelta    int
}

type typeArgListSearch struct {
	p            *Parser
	listReporter *report.Reporter
	prefer       bool
	failed       map[typeArgMemoKey]typeArgSearchResult
}

func appendTypeArgArg(args []ast.TypeExpr, arg ast.TypeExpr) []ast.TypeExpr {
	out := make([]ast.TypeExpr, len(args), len(args)+1)
	copy(out, args)
	return append(out, arg)
}

func (p *Parser) parseTypeArgsListBody() ([]ast.TypeExpr, bool) {
	listReporter := p.reporter
	p.expect(token.Lt, "`<`")
	if p.failed {
		return nil, false
	}
	p.skipNewlines()
	search := &typeArgListSearch{
		p:            p,
		listReporter: listReporter,
		prefer:       p.typeArgPreferConservative,
		failed:       make(map[typeArgMemoKey]typeArgSearchResult),
	}
	res := search.search(nil)
	if !res.ok {
		p.restoreState(res.failState)
		p.reporter = listReporter
		p.typeArgStop = false
		p.failed = true
		for i := range res.diags {
			d := res.diags[i]
			listReporter.Report(&d)
		}
		return nil, false
	}
	for i := range res.diags {
		d := res.diags[i]
		listReporter.Report(&d)
	}
	return res.args, true
}

func (p *Parser) parseTypeArgCandidate(argStart parserState, stop bool) typeArgCandidate {
	p.restoreState(argStart)
	baseAttempts := p.typeArgAttemptCount()
	baseLimit := p.typeArgLimitCount
	reporter := report.NewReporter()
	p.reporter = reporter
	p.typeArgStop = stop
	p.typeArgPreferConservative = stop
	p.typeArgSuppressed = token.Token{}
	p.hasTypeArgSuppressed = false
	p.failed = false
	var arg ast.TypeExpr
	if p.typeArgBudget != nil {
		p.bumpTypeArgAttempt(p.current.Pos)
	}
	if !p.failed {
		arg = p.parseTypeArg()
	}
	ok := arg != nil && !p.failed
	if ok {
		p.skipNewlines()
	}
	end := p.saveState()
	attemptsDelta := p.typeArgAttemptCount() - baseAttempts
	limitDelta := p.typeArgLimitCount - baseLimit
	if p.typeArgBudget != nil {
		p.typeArgBudget.attempts = baseAttempts
	}
	p.typeArgLimitCount = baseLimit
	cand := typeArgCandidate{
		arg:         arg,
		ok:          ok,
		stop:        stop,
		end:         end,
		diags:       append([]report.Diagnostic(nil), reporter.Diagnostics()...),
		supp:        p.typeArgSuppressed,
		hasSupp:     p.hasTypeArgSuppressed,
		budgetDelta: attemptsDelta,
		limitDelta:  limitDelta,
	}
	return cand
}

func (p *Parser) chainedComparisonDiagnostic(op token.Token) report.Diagnostic {
	return *report.NewError(
		op.Pos, report.ChainedComparison,
		"comparison operators cannot be chained without grouping",
	).WithHelp("group each comparison separately, for example `(a < b) && (b < c)`")
}

func chooseTypeArgFailure(current, next typeArgSearchResult) typeArgSearchResult {
	if !current.ok && len(current.diags) == 0 && len(next.diags) > 0 {
		return next
	}
	if !current.ok && len(next.diags) == 0 && next.failState.cursor > current.failState.cursor {
		cur := current
		cur.failState = next.failState
		cur.attemptsDelta = next.attemptsDelta
		cur.limitDelta = next.limitDelta
		return cur
	}
	if !current.ok && len(current.diags) == 0 && len(next.diags) == 0 &&
		next.failState.cursor > current.failState.cursor {
		return next
	}
	return current
}

type typeArgSearchFrame struct {
	pathDiags       []report.Diagnostic
	key             typeArgMemoKey
	limitBefore     int
	entryAttempts   int
	entryLimitCount int
	candidates      [2]typeArgCandidate
	next            int
	bestFail        typeArgSearchResult
	haveFail        bool
	pendingCand     typeArgCandidate
	trialAttempts   int
	trialLimitCount int
	trialActive     bool
}

func (f *typeArgSearchFrame) beginTrial(p *Parser) {
	f.trialAttempts = p.typeArgAttemptCount()
	f.trialLimitCount = p.typeArgLimitCount
	f.trialActive = true
}

func (f *typeArgSearchFrame) rollbackTrial(p *Parser) {
	if !f.trialActive {
		return
	}
	if p.typeArgBudget != nil {
		p.typeArgBudget.attempts = f.trialAttempts
	}
	p.typeArgLimitCount = f.trialLimitCount
	f.trialActive = false
}

func (s *typeArgListSearch) memoKey() typeArgMemoKey {
	p := s.p
	return typeArgMemoKey{
		cursor:      p.cursor,
		parenDepth:  p.parenDepth,
		noStructLit: p.noStructLit,
		bound:       p.typeArgBoundContext,
		prefer:      s.prefer,
		listDepth:   p.typeArgLists,
		depth:       p.typeArgDepth,
		angle:       p.angleOverrides.fingerprint,
	}
}

func (s *typeArgListSearch) recordFrameFailure(f *typeArgSearchFrame, res typeArgSearchResult) {
	if !f.haveFail {
		f.bestFail = res
		f.haveFail = true
		return
	}
	f.bestFail = chooseTypeArgFailure(f.bestFail, res)
}

func (s *typeArgListSearch) initialFrame(pathDiags []report.Diagnostic) (*typeArgSearchFrame, *typeArgSearchResult) {
	p := s.p
	key := s.memoKey()
	if res, ok := s.failed[key]; ok {
		res.attemptsDelta = 0
		res.limitDelta = 0
		return nil, &res
	}
	entryLimit := p.typeArgLimitCount
	entryAttempts := p.typeArgAttemptCount()
	argStart := p.saveState()
	greedy := p.parseTypeArgCandidate(argStart, false)
	conservative := p.parseTypeArgCandidate(argStart, true)
	p.restoreState(argStart)
	candidates := [2]typeArgCandidate{greedy, conservative}
	if s.prefer {
		candidates = [2]typeArgCandidate{conservative, greedy}
	}
	return &typeArgSearchFrame{
		pathDiags:       pathDiags,
		key:             key,
		limitBefore:     entryLimit,
		entryAttempts:   entryAttempts,
		entryLimitCount: entryLimit,
		candidates:      candidates,
	}, nil
}

// search 用显式栈展开逗号分隔实参列表的候选回溯搜索，避免长列表随参数
// 数量增长调用栈；其他递归仍由 parseType/parseTypeArgs 的共享深度上限约束。
// path 保存当前栈路径上已接受的实参，长度始终为 len(stack)-1；弹出一层栈帧时
// 同步截断 path，使回溯到父帧后不会残留子帧已接受的实参。
func (s *typeArgListSearch) search(pathDiags []report.Diagnostic) typeArgSearchResult {
	p := s.p
	first, cached := s.initialFrame(pathDiags)
	if cached != nil {
		return *cached
	}
	stack := []*typeArgSearchFrame{first}
	var path []ast.TypeExpr
	var childResult *typeArgSearchResult
	for len(stack) > 0 {
		f := stack[len(stack)-1]
		if childResult != nil {
			res := *childResult
			childResult = nil
			if res.ok {
				return res
			}
			if f.trialActive {
				res.attemptsDelta += f.pendingCand.budgetDelta
				res.limitDelta += f.pendingCand.limitDelta
				f.rollbackTrial(p)
			}
			if len(res.diags) == 0 && len(f.pendingCand.diags) > 0 {
				res.diags = f.pendingCand.diags
			}
			s.recordFrameFailure(f, res)
			continue
		}
		if f.next >= len(f.candidates) {
			f.rollbackTrial(p)
			if !f.haveFail {
				f.bestFail = typeArgSearchResult{ok: false, failState: p.saveState()}
			}
			if f.bestFail.limitDelta == 0 && !f.bestFail.failState.limitFailed {
				s.failed[f.key] = f.bestFail
			}
			res := f.bestFail
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				p.addTypeArgAttempts(res.attemptsDelta)
				p.typeArgLimitCount += res.limitDelta
				return res
			}
			path = path[:len(stack)-1]
			childResult = &res
			continue
		}
		cand := f.candidates[f.next]
		f.next++
		if !cand.ok {
			res := typeArgSearchResult{
				ok:            false,
				diags:         cand.diags,
				failState:     cand.end,
				attemptsDelta: cand.budgetDelta,
				limitDelta:    cand.limitDelta,
			}
			if cand.hasSupp && len(res.diags) == 0 {
				res.diags = []report.Diagnostic{p.chainedComparisonDiagnostic(cand.supp)}
			}
			s.recordFrameFailure(f, res)
			continue
		}
		p.restoreState(cand.end)
		p.reporter = s.listReporter
		p.failed = false
		p.typeArgStop = false
		p.typeArgSuppressed = cand.supp
		p.hasTypeArgSuppressed = cand.hasSupp
		diags := append(append([]report.Diagnostic(nil), f.pathDiags...), cand.diags...)
		switch p.current.Kind {
		case token.Assign:
			diag := *report.NewError(
				p.current.Pos, report.InvalidTypeArguments,
				"associated type equality constraints are not supported",
			).WithHelp("use a generic method with an associated type projection instead of `Trait::<Item = T>`")
			s.recordFrameFailure(f, typeArgSearchResult{
				ok:            false,
				diags:         []report.Diagnostic{diag},
				failState:     p.saveState(),
				attemptsDelta: cand.budgetDelta,
				limitDelta:    cand.limitDelta,
			})
		case token.Comma:
			p.advance()
			p.skipNewlines()
			if isTypeArgCloserToken(p.current.Kind) {
				if res, ok := s.finish(path, cand.arg, cand, diags); ok {
					p.addTypeArgAttempts(cand.budgetDelta)
					p.typeArgLimitCount += cand.limitDelta
					return res
				}
				res := typeArgSearchResult{
					ok:            false,
					diags:         cand.diags,
					failState:     p.saveState(),
					attemptsDelta: cand.budgetDelta,
					limitDelta:    cand.limitDelta,
				}
				if cand.hasSupp && len(res.diags) == 0 {
					res.diags = []report.Diagnostic{p.chainedComparisonDiagnostic(cand.supp)}
				}
				s.recordFrameFailure(f, res)
				continue
			}
			f.pendingCand = cand
			f.beginTrial(p)
			p.addTypeArgAttempts(cand.budgetDelta)
			p.typeArgLimitCount += cand.limitDelta
			child, childCached := s.initialFrame(diags)
			if childCached != nil {
				res := *childCached
				res.attemptsDelta = 0
				res.limitDelta = 0
				f.rollbackTrial(p)
				res.attemptsDelta += cand.budgetDelta
				res.limitDelta += cand.limitDelta
				if len(res.diags) == 0 && len(cand.diags) > 0 {
					res.diags = cand.diags
				}
				s.recordFrameFailure(f, res)
				continue
			}
			path = append(path, cand.arg)
			stack = append(stack, child)
		case token.Gt, token.Shr, token.Ge, token.ShrAssign:
			if res, ok := s.finish(path, cand.arg, cand, diags); ok {
				p.addTypeArgAttempts(cand.budgetDelta)
				p.typeArgLimitCount += cand.limitDelta
				return res
			}
			res := typeArgSearchResult{
				ok:            false,
				diags:         cand.diags,
				failState:     p.saveState(),
				attemptsDelta: cand.budgetDelta,
				limitDelta:    cand.limitDelta,
			}
			if cand.hasSupp && len(res.diags) == 0 {
				res.diags = []report.Diagnostic{p.chainedComparisonDiagnostic(cand.supp)}
			}
			s.recordFrameFailure(f, res)
		default:
			s.recordFrameFailure(f, typeArgSearchResult{
				ok:            false,
				diags:         cand.diags,
				failState:     cand.end,
				attemptsDelta: cand.budgetDelta,
				limitDelta:    cand.limitDelta,
			})
		}
	}
	return typeArgSearchResult{}
}

func (s *typeArgListSearch) finish(args []ast.TypeExpr, arg ast.TypeExpr, cand typeArgCandidate, diags []report.Diagnostic) (typeArgSearchResult, bool) {
	p := s.p
	savedOverrides := p.angleOverrides
	closerIdx := p.cursor
	closerKind := p.current.Kind
	closerSynthetic := p.isSyntheticCurrent()
	closerFollowed := p.closerFollowedByOperandAt(closerIdx, closerKind, p.typeArgBoundContext)
	if !cand.stop && !closerSynthetic && closerFollowed && p.greedyCloserStealsOperator(arg, closerKind) {
		return typeArgSearchResult{}, false
	}
	if !p.consumeTypeArgGt() {
		p.restoreAngleOverrides(savedOverrides)
		return typeArgSearchResult{}, false
	}
	if !p.typeArgContinuationPlausible() {
		p.restoreAngleOverrides(savedOverrides)
		return typeArgSearchResult{}, false
	}
	if !p.hasRemainingGtClosers(p.typeArgLists - 1) {
		p.restoreAngleOverrides(savedOverrides)
		return typeArgSearchResult{}, false
	}
	return typeArgSearchResult{
		args:      appendTypeArgArg(args, arg),
		ok:        true,
		diags:     diags,
		failState: p.saveState(),
	}, true
}

// greedyCloserStealsOperator 报告贪婪表达式实参若用多字符 `>`-like token 闭合，
// 是否会拆分出本应继续表达式的比较/移位/赋值运算符。
func (p *Parser) greedyCloserStealsOperator(arg ast.TypeExpr, closer token.Kind) bool {
	if _, ok := arg.(*ast.ConstArgExpr); !ok {
		return false
	}
	switch closer {
	case token.Ge:
		return true
	case token.Shr, token.ShrAssign:
		return p.typeArgLists < closerRuneCountKind(closer)
	default:
		return false
	}
}

func (p *Parser) recordTypeArgSuppressedChain(tok token.Token) {
	if !p.hasTypeArgSuppressed {
		p.typeArgSuppressed = tok
		p.hasTypeArgSuppressed = true
	}
}

func isTypeArgCloserToken(kind token.Kind) bool {
	switch kind {
	case token.Gt, token.Shr, token.Ge, token.ShrAssign:
		return true
	default:
		return false
	}
}

// typeArgContinuationPlausible 判断闭合实参列表后的 token 是否还能继续外层语法。
// 字面量、裸标识符等操作数不能直接紧跟在完整类型/表达式之后；若保守解析留下
// 这类 token，说明它把本应属于外层表达式的 `>` 误当成了列表结束符。
func (p *Parser) typeArgContinuationPlausible() bool {
	switch p.current.Kind {
	case token.Integer, token.Float, token.Char, token.String, token.True, token.False,
		token.Ident, token.Self, token.SelfType, token.Illegal:
		return false
	default:
		return true
	}
}

func (p *Parser) parseTypeArg() ast.TypeExpr {
	node := p.parseTypeArgNode(false)
	if p.failed {
		return nil
	}
	if node.expr != nil {
		return &ast.ConstArgExpr{Value: node.expr}
	}
	if node.typ != nil {
		return node.typ
	}
	p.reporter.Error(p.current.Pos, report.ExpectedToken,
		"expected a type or const expression argument, found %s", describeToken(p.current))
	p.failed = true
	return nil
}

func (p *Parser) parseTypeArgNode(inParen bool) parsedTypeArg {
	if p.current.Kind == token.Illegal {
		p.failed = true
		return parsedTypeArg{}
	}
	switch p.current.Kind {
	case token.Integer, token.Float, token.Char, token.String, token.True, token.False,
		token.Minus, token.Plus, token.Bang, token.Star, token.Const,
		token.If, token.For, token.Match, token.Fn, token.LBrace, token.Self:
		return parsedTypeArg{expr: p.parseTypeArgExpr(inParen), final: true}
	case token.BitAnd, token.AndAnd, token.LBracket:
		node := p.parseTypeOrExprFallbackArg(inParen)
		if p.failed {
			return parsedTypeArg{}
		}
		return p.resolveParsedTypeArg(node, inParen)
	case token.Type:
		tok := p.current
		p.advance()
		return p.resolveParsedTypeArg(parsedTypeArg{
			typ:  &ast.TypeName{Name: tok},
			expr: &ast.IdentExpr{Name: tok},
		}, inParen)
	case token.LParen:
		node := p.parseParenTypeArg()
		if p.failed {
			return parsedTypeArg{}
		}
		return p.resolveParsedTypeArg(node, inParen)
	case token.Ident, token.SelfType:
		node := p.parsePathTypeArg(inParen)
		if p.failed {
			return parsedTypeArg{}
		}
		return p.resolveParsedTypeArg(node, inParen)
	default:
		return parsedTypeArg{typ: p.parseType(), final: true}
	}
}

func (p *Parser) parseTypeOrExprFallbackArg(inParen bool) parsedTypeArg {
	if p.typeArgDepth >= maxTypeArgDepth {
		p.typeArgLimitError(p.current.Pos, "type argument nesting exceeds parser limit")
		return parsedTypeArg{}
	}
	if !p.consumeTypeArgAttempt(p.current.Pos) {
		return parsedTypeArg{}
	}
	p.typeArgDepth++
	defer func() { p.typeArgDepth-- }()

	outerReporter := p.reporter
	start := p.saveState()
	limitBefore := p.typeArgLimitCount

	p.reporter = report.NewReporter()
	typeReporter := p.reporter
	p.failed = false
	typ := p.parseType()
	typeEnd := p.saveState()
	typeOK := !p.failed && typ != nil && p.typeArgNodeTypeBoundary(inParen)
	typeDiags := append([]report.Diagnostic(nil), typeReporter.Diagnostics()...)
	if !typeOK && p.typeArgLimitCount != limitBefore {
		p.restoreState(typeEnd)
		p.reporter = outerReporter
		p.failed = true
		for i := range typeDiags {
			d := typeDiags[i]
			outerReporter.Report(&d)
		}
		return parsedTypeArg{}
	}

	p.restoreState(start)
	p.reporter = report.NewReporter()
	exprReporter := p.reporter
	p.failed = false
	expr := p.parseTypeArgExpr(inParen)
	exprEnd := p.saveState()
	exprOK := !p.failed && expr != nil
	exprDiags := append([]report.Diagnostic(nil), exprReporter.Diagnostics()...)

	deliver := func(diags []report.Diagnostic) {
		p.reporter = outerReporter
		for i := range diags {
			d := diags[i]
			outerReporter.Report(&d)
		}
	}
	if typeOK && exprOK {
		if parserStatesEquivalent(typeEnd, exprEnd) {
			p.restoreState(typeEnd)
			deliver(typeDiags)
			return parsedTypeArg{typ: typ, expr: expr}
		}
		if exprEnd.cursor > typeEnd.cursor {
			p.restoreState(exprEnd)
			deliver(exprDiags)
			return parsedTypeArg{expr: expr, final: true}
		}
		p.restoreState(typeEnd)
		deliver(typeDiags)
		return parsedTypeArg{typ: typ, final: true}
	}
	if typeOK {
		p.restoreState(typeEnd)
		deliver(typeDiags)
		return parsedTypeArg{typ: typ, final: true}
	}
	if exprOK {
		p.restoreState(exprEnd)
		deliver(exprDiags)
		return parsedTypeArg{expr: expr, final: true}
	}
	if len(typeDiags) > 0 {
		p.restoreState(typeEnd)
		p.reporter = outerReporter
		p.failed = true
		for i := range typeDiags {
			d := typeDiags[i]
			outerReporter.Report(&d)
		}
		return parsedTypeArg{}
	}
	if len(exprDiags) > 0 {
		p.restoreState(exprEnd)
		p.reporter = outerReporter
		p.failed = true
		for i := range exprDiags {
			d := exprDiags[i]
			outerReporter.Report(&d)
		}
		return parsedTypeArg{}
	}
	p.restoreState(typeEnd)
	p.reporter = outerReporter
	p.failed = true
	outerReporter.Error(p.current.Pos, report.ExpectedToken,
		"expected a type or const expression argument, found %s", describeToken(p.current))
	return parsedTypeArg{}
}

func (p *Parser) typeArgNodeTypeBoundary(inParen bool) bool {
	if inParen {
		return p.current.Kind == token.Comma || p.current.Kind == token.RParen
	}
	switch p.current.Kind {
	case token.Comma, token.Gt, token.Shr, token.Ge, token.ShrAssign, token.Newline, token.Eof, token.Assign:
		return true
	default:
		return false
	}
}

func (p *Parser) parseTypeArgExpr(inParen bool) ast.Expr {
	if inParen {
		return p.parseExpr()
	}
	restore := p.enterTypeArgExprMode(p.typeArgStop)
	defer restore()
	return p.parseExpr()
}

func (p *Parser) parseTypeArgExprFrom(primary ast.Expr, inParen bool) ast.Expr {
	if inParen {
		return p.parseExprFrom(primary)
	}
	restore := p.enterTypeArgExprMode(p.typeArgStop)
	defer restore()
	return p.parseExprFrom(primary)
}

// typeArgCloserFollowedByOperand 报告当前位置的 `>`/`>>` 后（跳过可续行的换行）
// 是否跟着可作为比较/移位右操作数的 token。跨行后紧跟声明关键字时按下一声明处理，
// 但 `const 1` / `fn() {}` / `type` 这类可作为比较右操作数的表达式仍视为操作数，
// 避免把类型别名结尾的 `>` 误当成与后续声明比较。
//
// 在泛型实参上下文里，`>`/`>>` 后紧跟 `(` 时可能是闭合列表后的调用实参，也可能是
// 与括号分组右操作数的比较/移位。只有把括号分组当作右操作数消费后，后面仍有足够
// 闭合符关闭所有未闭合的泛型实参列表时，才按运算符处理；否则优先闭合列表。
func (p *Parser) typeArgCloserFollowedByOperand() bool {
	if !p.closerFollowedByOperandAt(p.cursor, p.current.Kind, p.typeArgBoundContext) {
		return false
	}
	if p.typeArgLists == 0 {
		return true
	}
	idx := p.cursor + 1
	tok := p.rawTokenAt(idx)
	if tok.Kind == token.Newline {
		idx = p.nextNonNewlineIndex(idx)
		tok = p.rawTokenAt(idx)
	}
	if tok.Kind != token.LParen {
		return true
	}
	closeIdx := p.matchingRParenIndex(idx)
	if closeIdx < 0 {
		return true
	}
	return p.hasRemainingGtClosersContextualFrom(closeIdx+1, p.typeArgLists)
}

// matchingRParenIndex 返回与 lparenIdx 处 `(` 匹配的 `)` token 下标，遇到
// EOF/非法 token 时返回 -1。结果按左括号下标缓存并复用推测解析期间已配对的
// 内层括号，避免嵌套候选反复扫描同一后缀。
func (p *Parser) matchingRParenIndex(lparenIdx int) int {
	if lparenIdx < 0 {
		return -1
	}
	if lparenIdx < len(p.matchingRParenCache) {
		if cached := p.matchingRParenCache[lparenIdx]; cached != 0 {
			return cached - 2
		}
	}
	stack := []int{lparenIdx}
	idx := lparenIdx + 1
	for {
		tok := p.rawTokenAt(idx)
		switch tok.Kind {
		case token.LParen:
			if idx < len(p.matchingRParenCache) {
				if cached := p.matchingRParenCache[idx]; cached != 0 {
					closeIdx := cached - 2
					if closeIdx < 0 {
						p.storeMatchingRParenUnmatched(stack)
						return -1
					}
					idx = closeIdx + 1
					continue
				}
			}
			stack = append(stack, idx)
		case token.RParen:
			open := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			p.storeMatchingRParen(open, idx)
			if len(stack) == 0 {
				return idx
			}
		case token.Eof, token.Illegal:
			p.storeMatchingRParenUnmatched(stack)
			return -1
		}
		idx++
	}
}

func (p *Parser) storeMatchingRParen(lparenIdx, rparenIdx int) {
	if lparenIdx < 0 {
		return
	}
	if lparenIdx >= len(p.matchingRParenCache) {
		p.matchingRParenCache = append(p.matchingRParenCache, make([]int, lparenIdx+1-len(p.matchingRParenCache))...)
	}
	p.matchingRParenCache[lparenIdx] = rparenIdx + 2
}

func (p *Parser) storeMatchingRParenUnmatched(stack []int) {
	for _, open := range stack {
		p.storeMatchingRParen(open, -1)
	}
}

// closerFollowedByOperandAt 是 typeArgCloserFollowedByOperand 的按 token 下标版本，
// 同时供 parser 标注与扫描期嵌套判定复用，保证两处对运算符/闭合符的判定一致。
func (p *Parser) closerFollowedByOperandAt(tokIdx int, kind token.Kind, boundContext bool) bool {
	idx := tokIdx + 1
	tok := p.rawTokenAt(idx)
	skippedNewline := false
	if tok.Kind == token.Newline {
		skippedNewline = true
		idx = p.nextNonNewlineIndex(idx)
		tok = p.rawTokenAt(idx)
	}
	if skippedNewline && startsDeclaration(tok.Kind) {
		if (kind != token.Gt && kind != token.Shr) || !startsExprComparisonOperand(tok.Kind) ||
			p.newlineKeywordStartsDeclaration(idx, tok) {
			return false
		}
	}
	if boundContext && (tok.Kind == token.BitAnd || tok.Kind == token.AndAnd) {
		return false
	}
	return startsExprComparisonOperand(tok.Kind)
}

// newlineKeywordStartsDeclaration 区分跨行后作为比较右操作数的 const/fn/type
// 表达式与真正的顶层声明关键字：`const 1` / `fn() {}` / `type` 是表达式操作数，
// `const Name:` / `fn name` / `type Name` 则是新声明。
func (p *Parser) newlineKeywordStartsDeclaration(idx int, tok token.Token) bool {
	if !startsDeclaration(tok.Kind) {
		return false
	}
	switch tok.Kind {
	case token.Const:
		next := p.rawTokenAt(idx + 1)
		if next.Kind != token.Ident {
			return false
		}
		return p.rawTokenAt(idx+2).Kind == token.Colon
	case token.Fn:
		return p.rawTokenAt(idx+1).Kind != token.LParen
	case token.Type:
		return p.rawTokenAt(idx+1).Kind == token.Ident
	default:
		return true
	}
}

func (p *Parser) resolveParsedTypeArg(node parsedTypeArg, inParen bool) parsedTypeArg {
	if p.failed || node.final {
		return node
	}
	if node.expr == nil {
		if node.typ != nil {
			return parsedTypeArg{typ: node.typ, final: true}
		}
		return node
	}
	kind := p.current.Kind
	if inParen {
		if isTypeArgCloserToken(kind) || p.pathContinuesExpr(kind, true) {
			expr := p.parseTypeArgExprFrom(node.expr, true)
			if p.failed {
				return parsedTypeArg{}
			}
			return parsedTypeArg{expr: expr, final: true}
		}
		if node.typ != nil {
			return parsedTypeArg{typ: node.typ, expr: node.expr}
		}
		return parsedTypeArg{expr: node.expr}
	}
	if isTypeArgCloserToken(kind) {
		if p.typeArgStop {
			if node.typ != nil {
				return parsedTypeArg{typ: node.typ, final: true}
			}
			return parsedTypeArg{expr: node.expr, final: true}
		}
		if node.typ == nil {
			if p.typeArgCloserFollowedByOperand() {
				expr := p.parseTypeArgExprFrom(node.expr, false)
				if p.failed {
					return parsedTypeArg{}
				}
				return parsedTypeArg{expr: expr, final: true}
			}
			return parsedTypeArg{expr: node.expr, final: true}
		}
		if p.typeArgCloserFollowedByOperand() {
			expr := p.parseTypeArgExprFrom(node.expr, false)
			if p.failed {
				return parsedTypeArg{}
			}
			return parsedTypeArg{expr: expr, final: true}
		}
		return parsedTypeArg{typ: node.typ, final: true}
	}
	if p.pathContinuesExpr(kind, false) {
		expr := p.parseTypeArgExprFrom(node.expr, false)
		if p.failed {
			return parsedTypeArg{}
		}
		return parsedTypeArg{expr: expr, final: true}
	}
	if node.typ != nil {
		return parsedTypeArg{typ: node.typ, final: true}
	}
	return parsedTypeArg{expr: node.expr, final: true}
}

func (p *Parser) parsePathTypeArg(inParen bool) parsedTypeArg {
	first := p.current
	p.advance()
	segments := p.parsePathTail(first)
	if p.failed {
		return parsedTypeArg{}
	}
	var typeArgs []ast.TypeExpr
	hasTurbofish := false
	if p.current.Kind == token.ColonColon && p.peekToken(1).Kind == token.Lt {
		p.advance()
		typeArgs = p.parseTypeArgs()
		if p.failed {
			return parsedTypeArg{}
		}
		hasTurbofish = true
	}
	if hasTurbofish && p.current.Kind == token.ColonColon && p.peekToken(1).Kind == token.Ident {
		p.advance()
		segment := p.expect(token.Ident, "path segment")
		if p.failed {
			return parsedTypeArg{}
		}
		segments = append(segments, segment)
		more := p.parsePathTail(segment)
		if p.failed {
			return parsedTypeArg{}
		}
		segments = append(segments[:len(segments)-1], more...)
		primary := &ast.PathExpr{Path: segments, TypeArgs: typeArgs}
		expr := p.parseTypeArgExprFrom(primary, inParen)
		if p.failed {
			return parsedTypeArg{}
		}
		return parsedTypeArg{expr: expr, final: true}
	}
	if hasTurbofish && p.current.Kind == token.LParen {
		var callee ast.Expr
		if len(segments) == 1 {
			callee = &ast.IdentExpr{Name: first}
		} else {
			callee = &ast.PathExpr{Path: segments}
		}
		call := p.parseCall(callee, typeArgs)
		if p.failed {
			return parsedTypeArg{}
		}
		expr := p.parseTypeArgExprFrom(call, inParen)
		if p.failed {
			return parsedTypeArg{}
		}
		return parsedTypeArg{expr: expr, final: true}
	}
	if hasTurbofish && !p.noStructLit && p.current.Kind == token.LBrace {
		lit := p.parseStructLit(segments)
		if p.failed {
			return parsedTypeArg{}
		}
		lit.(*ast.StructLit).TypeArgs = typeArgs
		expr := p.parseTypeArgExprFrom(lit, inParen)
		if p.failed {
			return parsedTypeArg{}
		}
		return parsedTypeArg{expr: expr, final: true}
	}
	if !hasTurbofish && p.current.Kind == token.LParen {
		var callee ast.Expr
		if len(segments) == 1 {
			callee = &ast.IdentExpr{Name: first}
		} else {
			callee = &ast.PathExpr{Path: segments}
		}
		expr := p.parseTypeArgExprFrom(callee, inParen)
		if p.failed {
			return parsedTypeArg{}
		}
		return parsedTypeArg{expr: expr, final: true}
	}
	if !hasTurbofish && !p.noStructLit && p.current.Kind == token.LBrace {
		lit := p.parseStructLit(segments)
		if p.failed {
			return parsedTypeArg{}
		}
		expr := p.parseTypeArgExprFrom(lit, inParen)
		if p.failed {
			return parsedTypeArg{}
		}
		return parsedTypeArg{expr: expr, final: true}
	}
	var typ ast.TypeExpr
	var expr ast.Expr
	if hasTurbofish {
		if len(segments) == 1 {
			typ = &ast.TypeName{Name: first, Args: typeArgs}
		} else {
			typ = &ast.TypePath{Segments: segments, Args: typeArgs}
		}
		expr = &ast.PathExpr{Path: segments, TypeArgs: typeArgs}
	} else if len(segments) == 1 {
		typ = &ast.TypeName{Name: first}
		expr = &ast.IdentExpr{Name: first}
	} else {
		typ = &ast.TypePath{Segments: segments}
		expr = &ast.PathExpr{Path: segments}
	}
	return parsedTypeArg{typ: typ, expr: expr}
}

func (p *Parser) parseParenTypeArg() parsedTypeArg {
	key := p.makeMemoKey(parseMemoParen)
	if res, ok := p.failMemo[key]; ok {
		p.restoreStatePreservingReporter(res.state)
		p.copyDiagnostics(res.diags)
		p.failed = true
		return parsedTypeArg{}
	}
	limitBefore := p.typeArgLimitCount
	caller := p.reporter
	local := report.NewReporter()
	p.reporter = local
	okDepth := p.typeArgDepth < maxTypeArgDepth
	if !okDepth {
		p.typeArgLimitError(p.current.Pos, "type argument nesting exceeds parser limit")
	}
	if okDepth && !p.consumeTypeArgAttempt(p.current.Pos) {
		okDepth = false
	}
	var node parsedTypeArg
	if okDepth {
		p.typeArgDepth++
		node = p.parseParenTypeArgImpl()
		p.typeArgDepth--
	}
	p.reporter = caller
	diags := local.Diagnostics()
	p.copyDiagnostics(diags)
	if !okDepth || p.failed || (node.typ == nil && node.expr == nil) {
		if p.typeArgLimitCount == limitBefore {
			if p.failMemo == nil {
				p.failMemo = make(map[parseMemoKey]parseMemoResult)
			}
			state := p.saveState()
			state.reporter = nil
			p.failMemo[key] = parseMemoResult{
				state: state,
				diags: append([]report.Diagnostic(nil), diags...),
			}
		}
		p.failed = true
		return parsedTypeArg{}
	}
	return node
}

func (p *Parser) parseParenTypeArgImpl() parsedTypeArg {
	outerReporter := p.reporter
	start := p.saveState()
	limitBefore := p.typeArgLimitCount

	p.reporter = report.NewReporter()
	typeReporter := p.reporter
	p.failed = false
	node, ok := p.parseParenTypeArgTypeFirst()
	typeEnd := p.saveState()
	typeDiags := append([]report.Diagnostic(nil), typeReporter.Diagnostics()...)
	if ok && !p.failed {
		p.reporter = outerReporter
		for i := range typeDiags {
			d := typeDiags[i]
			outerReporter.Report(&d)
		}
		return node
	}
	if p.typeArgLimitCount != limitBefore {
		p.restoreState(typeEnd)
		p.reporter = outerReporter
		p.failed = true
		for i := range typeDiags {
			d := typeDiags[i]
			outerReporter.Report(&d)
		}
		return parsedTypeArg{}
	}

	p.restoreState(start)
	p.reporter = report.NewReporter()
	exprReporter := p.reporter
	p.failed = false
	expr := p.parseGroup()
	exprEnd := p.saveState()
	exprDiags := append([]report.Diagnostic(nil), exprReporter.Diagnostics()...)
	if !p.failed && expr != nil {
		p.reporter = outerReporter
		for i := range exprDiags {
			d := exprDiags[i]
			outerReporter.Report(&d)
		}
		return parsedTypeArg{expr: expr}
	}

	if len(typeDiags) > 0 {
		p.restoreState(typeEnd)
		p.reporter = outerReporter
		p.failed = true
		for i := range typeDiags {
			d := typeDiags[i]
			outerReporter.Report(&d)
		}
		return parsedTypeArg{}
	}
	if len(exprDiags) > 0 {
		p.restoreState(exprEnd)
		p.reporter = outerReporter
		p.failed = true
		for i := range exprDiags {
			d := exprDiags[i]
			outerReporter.Report(&d)
		}
		return parsedTypeArg{}
	}
	p.restoreState(typeEnd)
	p.reporter = outerReporter
	p.failed = true
	outerReporter.Error(p.current.Pos, report.ExpectedToken,
		"expected `)` in tuple type or tuple literal, found %s", describeToken(p.current))
	return parsedTypeArg{}
}

func (p *Parser) parseParenTypeArgTypeFirst() (parsedTypeArg, bool) {
	lparen := p.current
	restoreParen := p.enterParen()
	defer restoreParen()
	restoreTypeArg := p.resetTypeArgExpr()
	defer restoreTypeArg()
	p.advance()
	if p.failed || p.current.Kind == token.Illegal {
		p.failed = true
		return parsedTypeArg{}, false
	}
	if p.current.Kind == token.RParen {
		rparen := p.current
		restoreParen()
		restoreTypeArg()
		p.advance()
		if p.current.Kind == token.Arrow {
			return parsedTypeArg{typ: p.parseFunctionTypeTail(lparen, nil, rparen), final: true}, true
		}
		return parsedTypeArg{
			typ:  &ast.TupleType{LParen: lparen, RParen: rparen},
			expr: &ast.TupleLit{LParen: lparen, RParen: rparen},
		}, true
	}
	first := p.parseTypeArgNode(true)
	if p.failed {
		return parsedTypeArg{}, false
	}
	if p.current.Kind == token.RParen {
		rparen := p.current
		restoreParen()
		restoreTypeArg()
		p.advance()
		if p.current.Kind == token.Arrow {
			if first.typ == nil {
				p.reporter.Error(rparen.Pos, report.ExpectedToken,
					"expected `)` or `,` in tuple literal, found `->`")
				p.failed = true
				return parsedTypeArg{}, false
			}
			return parsedTypeArg{typ: p.parseFunctionTypeTail(lparen, []ast.TypeExpr{first.typ}, rparen), final: true}, true
		}
		node := parsedTypeArg{}
		if first.typ != nil {
			node.typ = first.typ
		}
		if first.expr != nil {
			node.expr = &ast.GroupExpr{LParen: lparen, Value: first.expr, RParen: rparen}
		}
		return node, true
	}
	if p.current.Kind != token.Comma {
		message := "expected `,` or `)` in tuple type"
		if first.typ == nil && first.expr != nil {
			message = "expected `)` or `,` in tuple literal"
		}
		p.reporter.Error(p.current.Pos, report.ExpectedToken,
			"%s, found %s", message, describeToken(p.current))
		p.failed = true
		return parsedTypeArg{}, false
	}
	elems := []parsedTypeArg{first}
	trailingComma := false
	for p.current.Kind == token.Comma {
		p.advance()
		if p.current.Kind == token.RParen {
			trailingComma = true
			break
		}
		elem := p.parseTypeArgNode(true)
		if p.failed {
			return parsedTypeArg{}, false
		}
		elems = append(elems, elem)
	}
	if p.current.Kind != token.RParen {
		message := "expected `)` in tuple type"
		if first.typ == nil && first.expr != nil {
			message = "expected `)` in tuple literal"
		}
		p.reporter.Error(p.current.Pos, report.ExpectedToken,
			"%s, found %s", message, describeToken(p.current))
		p.failed = true
		return parsedTypeArg{}, false
	}
	rparen := p.current
	canType := true
	canExpr := true
	for _, elem := range elems {
		if elem.typ == nil {
			canType = false
		}
		if elem.expr == nil {
			canExpr = false
		}
	}
	if !canType && !canExpr {
		// 混合元素（例如 `(1, &T)` / `(&T, 1)`）不是合法元组类型或类型元素；
		// 交给表达式回退重新解析，使后续语义分析给出明确诊断。
		return parsedTypeArg{}, false
	}
	restoreParen()
	restoreTypeArg()
	p.advance()
	if p.current.Kind == token.Arrow && canType {
		typElems := make([]ast.TypeExpr, len(elems))
		for i, elem := range elems {
			typElems[i] = elem.typ
		}
		return parsedTypeArg{typ: p.parseFunctionTypeTail(lparen, typElems, rparen), final: true}, true
	}
	if len(elems) < 2 || (len(elems) == 1 && trailingComma) {
		if canType {
			p.reporter.Error(rparen.Pos, report.UnexpectedToken, "unexpected `)` in tuple type")
		} else {
			p.reporter.Error(rparen.Pos, report.UnexpectedToken, "unexpected `)` in tuple literal: expected another tuple element")
		}
		p.failed = true
		return parsedTypeArg{}, false
	}
	var node parsedTypeArg
	if canType {
		typElems := make([]ast.TypeExpr, len(elems))
		for i, elem := range elems {
			typElems[i] = elem.typ
		}
		node.typ = &ast.TupleType{LParen: lparen, Elems: typElems, RParen: rparen}
	}
	if canExpr {
		exprElems := make([]ast.Expr, len(elems))
		for i, elem := range elems {
			exprElems[i] = elem.expr
		}
		node.expr = &ast.TupleLit{LParen: lparen, Elems: exprElems, RParen: rparen}
	}
	return node, true
}

func (p *Parser) consumeTypeArgGt() bool {
	idx := p.cursor
	switch p.current.Kind {
	case token.Gt:
		p.noteGenericCloser(idx)
		p.advance()
		return true
	case token.Ge:
		p.noteGenericCloser(idx)
		tok := p.current
		p.current = token.Token{
			Kind: token.Assign,
			Text: "=",
			Pos: reader.Position{
				Source: tok.Pos.Source,
				Begin:  tok.Pos.Begin + 1,
				End:    tok.Pos.End,
			},
		}
		return true
	case token.Shr:
		p.noteGenericCloser(idx)
		tok := p.current
		p.current = token.Token{
			Kind: token.Gt,
			Text: ">",
			Pos: reader.Position{
				Source: tok.Pos.Source,
				Begin:  tok.Pos.Begin + 1,
				End:    tok.Pos.End,
			},
		}
		return true
	case token.ShrAssign:
		p.noteGenericCloser(idx)
		tok := p.current
		p.current = token.Token{
			Kind: token.Ge,
			Text: ">=",
			Pos: reader.Position{
				Source: tok.Pos.Source,
				Begin:  tok.Pos.Begin + 1,
				End:    tok.Pos.End,
			},
		}
		return true
	default:
		return false
	}
}
