package parse

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

type Parser struct {
	lexer                     *lex.Lexer
	reporter                  *report.Reporter
	current                   token.Token
	tokens                    []token.Token
	cursor                    int
	failed                    bool
	parenDepth                int
	noStructLit               bool
	typeArgExpr               int
	typeArgStop               bool
	typeArgPreferConservative bool
	typeArgBoundContext       bool
	typeArgSuppressed         token.Token
	hasTypeArgSuppressed      bool
	typeArgMemo               map[typeArgMemoKey]typeArgMemoResult
	typeArgDepth              int
	parseDepth                int
	typeArgLists              int
	typeArgBudget             *typeArgBudget
	typeArgLimitCount         int
	limitFailed               bool
	failMemo                  map[parseMemoKey]parseMemoResult
	tokenNesting              []int
	tokenAngleNesting         []int
	tokenNestingState         angleOverrideState
	tokenStructNesting        []int
	angleOverrides            angleOverrideState
	defaultCloserCache        []int8
	lookaheadNextNonNewline   []int
	closerSuffixCache         []closerSuffixCacheEntry
	contextCloserSuffixCache  []closerSuffixCacheEntry
	matchingRParenCache       []int
}

type closerSuffixCacheEntry struct {
	valid bool
	stop  int
	count int
	bound bool
}

// angleOverrideFingerprint 是当前泛型闭合/表达式运算符标注集合的确定性语义指纹。
// 两个语义相同的标注集合（与修改路径无关）拥有相同指纹，用于 memo/等价键。
type angleOverrideFingerprint struct {
	lo uint64
	hi uint64
}

// angleOverrideState 是不可变的按 token 下标持久化的标注映射。
// root 是一棵按位划分的持久线段树（叶子为 0/1/2 三个共享节点），
// 快照与恢复只需复制该值（O(1)），单次查询/更新为 O(log token 数)。
type angleOverrideState struct {
	root        *angleMapNode
	bits        uint8
	fingerprint angleOverrideFingerprint
}

type angleMapNode struct {
	left  *angleMapNode
	right *angleMapNode
	val   int8
}

var (
	angleOverrideLeaf0 = &angleMapNode{val: 0}
	angleOverrideLeaf1 = &angleMapNode{val: 1}
	angleOverrideLeaf2 = &angleMapNode{val: 2}
)

const maxAngleMapBits = 30

func mixAngleHash(z uint64) uint64 {
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func angleOverrideEntryHash(idx int, val int8) (uint64, uint64) {
	x := uint64(idx)*0x9e3779b97f4a7c15 + uint64(uint8(val)+1)*0xd6e8feb86659fd93
	return mixAngleHash(x ^ 0x243f6a8885a308d3), mixAngleHash(x ^ 0x13198a2e03707344)
}

func (s angleOverrideState) lookup(idx int) (int8, bool) {
	if idx < 0 || s.root == nil {
		return 0, false
	}
	if s.bits < 63 && uint64(idx) >= uint64(1)<<s.bits {
		return 0, false
	}
	n := s.root
	for level := int(s.bits); level > 0; level-- {
		if n == nil {
			return 0, false
		}
		if (uint64(idx)>>uint(level-1))&1 == 0 {
			n = n.left
		} else {
			n = n.right
		}
	}
	if n == nil {
		return 0, false
	}
	return n.val, true
}

// hasAtOrAfter 报告 idx 及之后是否存在显式标注覆盖；只有扫描范围内没有任何
// 覆盖时才能安全复用后缀前瞻缓存。
func (s angleOverrideState) hasAtOrAfter(idx int) bool {
	if s.root == nil || idx < 0 {
		return false
	}
	if s.bits < 63 && uint64(idx) >= uint64(1)<<s.bits {
		return false
	}
	return angleMapHasAtOrAfter(s.root, s.bits, 0, idx)
}

func angleMapHasAtOrAfter(n *angleMapNode, level uint8, base, idx int) bool {
	if n == nil {
		return false
	}
	if level == 0 {
		return base >= idx
	}
	half := int(uint64(1) << uint(level-1))
	mid := base + half
	if idx >= mid {
		return angleMapHasAtOrAfter(n.right, level-1, mid, idx)
	}
	if angleMapHasAtOrAfter(n.left, level-1, base, idx) {
		return true
	}
	return angleMapHasAtOrAfter(n.right, level-1, mid, idx)
}

func (s angleOverrideState) withOverride(idx int, oldVal int8, hadOld bool, newVal int8, present bool) angleOverrideState {
	if hadOld {
		lo, hi := angleOverrideEntryHash(idx, oldVal)
		s.fingerprint.lo ^= lo
		s.fingerprint.hi ^= hi
	}
	if present {
		lo, hi := angleOverrideEntryHash(idx, newVal)
		s.fingerprint.lo ^= lo
		s.fingerprint.hi ^= hi
	}
	s.root, s.bits = angleMapSet(s.root, s.bits, idx, newVal, present)
	if s.root == nil {
		s.bits = 0
	}
	return s
}

func angleMapSet(root *angleMapNode, bits uint8, idx int, val int8, present bool) (*angleMapNode, uint8) {
	for bits < maxAngleMapBits && uint64(idx) >= uint64(1)<<bits {
		if root != nil {
			root = &angleMapNode{left: root}
		}
		bits++
	}
	root = angleMapSetAt(root, bits, idx, val, present)
	return root, bits
}

func angleMapSetAt(n *angleMapNode, level uint8, idx int, val int8, present bool) *angleMapNode {
	if level == 0 {
		if !present {
			return nil
		}
		switch val {
		case 0:
			return angleOverrideLeaf0
		case 1:
			return angleOverrideLeaf1
		default:
			return angleOverrideLeaf2
		}
	}
	var left, right *angleMapNode
	if n != nil {
		left, right = n.left, n.right
	}
	if (uint64(idx)>>uint(level-1))&1 == 0 {
		next := angleMapSetAt(left, level-1, idx, val, present)
		if next == left {
			return n
		}
		left = next
	} else {
		next := angleMapSetAt(right, level-1, idx, val, present)
		if next == right {
			return n
		}
		right = next
	}
	if left == nil && right == nil {
		return nil
	}
	if n != nil && n.left == left && n.right == right {
		return n
	}
	return &angleMapNode{left: left, right: right}
}

// angleOverrideDiffRange 返回两个标注状态最早与最晚不同的 token 下标。
// 持久树共享未修改子树，因此只在发生差异的路径上展开；语义相同但节点指针
// 不同的状态（例如先修改再恢复）也会被识别为无差异。
func angleOverrideDiffRange(a, b angleOverrideState) (int, int, bool) {
	if a.root == b.root && a.bits == b.bits {
		return 0, 0, false
	}
	bits := a.bits
	if b.bits > bits {
		bits = b.bits
	}
	minIdx, maxIdx := -1, -1
	angleOverrideDiffNode(a.root, a.bits, b.root, b.bits, bits, 0, &minIdx, &maxIdx)
	return minIdx, maxIdx, minIdx >= 0
}

func angleOverrideDiffNode(a *angleMapNode, aLevel uint8, b *angleMapNode, bLevel uint8, level uint8, base int, minIdx, maxIdx *int) {
	if a == nil && b == nil {
		return
	}
	if a == b && aLevel == bLevel {
		return
	}
	if level == 0 {
		if *minIdx < 0 || base < *minIdx {
			*minIdx = base
		}
		if base > *maxIdx {
			*maxIdx = base
		}
		return
	}
	var al, ar, bl, br *angleMapNode
	var alLevel, arLevel, blLevel, brLevel uint8
	if a != nil {
		if aLevel == level {
			al, ar = a.left, a.right
			alLevel, arLevel = level-1, level-1
		} else {
			al, alLevel = a, aLevel
			arLevel = level - 1
		}
	} else {
		alLevel, arLevel = level-1, level-1
	}
	if b != nil {
		if bLevel == level {
			bl, br = b.left, b.right
			blLevel, brLevel = level-1, level-1
		} else {
			bl, blLevel = b, bLevel
			brLevel = level - 1
		}
	} else {
		blLevel, brLevel = level-1, level-1
	}
	angleOverrideDiffNode(al, alLevel, bl, blLevel, level-1, base, minIdx, maxIdx)
	angleOverrideDiffNode(ar, arLevel, br, brLevel, level-1, base+int(uint64(1)<<uint(level-1)), minIdx, maxIdx)
}

type parseMemoEntry uint8

const (
	parseMemoGroup parseMemoEntry = iota + 1
	parseMemoParen
)

type parseMemoKey struct {
	entry        parseMemoEntry
	state        parserState
	angle        angleOverrideFingerprint
	typeArgLists int
	typeArgDepth int
}

type parseMemoResult struct {
	state parserState
	diags []report.Diagnostic
}

// parserState 是可供类型实参消歧回退的解析器状态。
// 已扫描的 token 缓存在 Parser.tokens 中，因此回退只移动 cursor。
type parserState struct {
	reporter                  *report.Reporter
	current                   token.Token
	cursor                    int
	failed                    bool
	parenDepth                int
	noStructLit               bool
	typeArgExpr               int
	typeArgStop               bool
	typeArgPreferConservative bool
	typeArgBoundContext       bool
	typeArgSuppressed         token.Token
	hasTypeArgSuppressed      bool
	limitFailed               bool
	angleOverrides            angleOverrideState
}

func New(lexer *lex.Lexer, reporter *report.Reporter) *Parser {
	p := &Parser{
		lexer:              lexer,
		reporter:           reporter,
		cursor:             -1,
		tokenNesting:       []int{0},
		tokenAngleNesting:  []int{0},
		tokenStructNesting: []int{0},
	}
	p.current = p.nextToken()
	return p
}

func (p *Parser) scanToken() token.Token {
	tok := p.lexer.Scan()
	p.tokens = append(p.tokens, tok)
	if len(p.tokenStructNesting) == 0 {
		p.tokenStructNesting = []int{0}
	}
	depth := p.tokenStructNesting[len(p.tokenStructNesting)-1]
	switch tok.Kind {
	case token.LBrace, token.LBracket, token.LParen:
		depth++
	case token.RBrace, token.RBracket, token.RParen:
		if depth > 0 {
			depth--
		}
	}
	p.tokenStructNesting = append(p.tokenStructNesting, depth)
	return tok
}

// ensureTokenNesting 按需从已扫描 token 序列推进泛型尖括号嵌套计数，
// 使 tokenNesting[idx] 与 tokenAngleNesting[idx] 表示 token idx 之前的嵌套深度。
// 结构嵌套只依赖词法 token，单独缓存且永不失效；泛型尖括号嵌套依赖标注状态，
// 标注变化时从最早差异 token 起重算，并在越过最晚差异 token 且深度重新吻合后
// 直接复用旧后缀，避免整段重算。closerSuffixCache 与 contextCloserSuffixCache
// 分别缓存词法/上下文闭合符片段，仅在扫描范围之后没有显式标注覆盖时复用或写入，
// 因此推测解析回退不会污染结果。
func (p *Parser) ensureTokenNesting(idx int) {
	if idx <= 0 {
		return
	}
	p.rawTokenAt(idx)
	p.syncTokenNestingState(idx)
	for len(p.tokenNesting)-1 < idx {
		k := len(p.tokenNesting) - 1
		angleDepth := p.advanceAngleNesting(k, p.tokenAngleNesting[k])
		p.tokenNesting = append(p.tokenNesting, p.tokenStructNesting[k+1]+angleDepth)
		p.tokenAngleNesting = append(p.tokenAngleNesting, angleDepth)
	}
}

func (p *Parser) advanceAngleNesting(k int, angleDepth int) int {
	tok := p.tokens[k]
	switch tok.Kind {
	case token.Lt:
		if genericAngleOpen(p.tokens, k) {
			return angleDepth + 1
		}
	case token.Gt, token.Ge, token.Shr, token.ShrAssign:
		if angleDepth > 0 {
			closers := p.genericCloserCountAt(k, tok)
			if closers >= angleDepth {
				return 0
			}
			return angleDepth - closers
		}
	}
	return angleDepth
}

func (p *Parser) syncTokenNestingState(idx int) {
	if p.tokenNestingState == p.angleOverrides {
		return
	}
	minIdx, maxIdx, changed := angleOverrideDiffRange(p.tokenNestingState, p.angleOverrides)
	if !changed {
		p.tokenNestingState = p.angleOverrides
		return
	}
	if minIdx < 0 {
		minIdx = 0
	}
	computed := len(p.tokenNesting) - 1
	if minIdx >= computed {
		p.tokenNestingState = p.angleOverrides
		return
	}
	if idx <= minIdx {
		return
	}
	k := minIdx
	for k < idx {
		newAngle := p.advanceAngleNesting(k, p.tokenAngleNesting[k])
		next := k + 1
		if next <= computed {
			if k >= maxIdx && newAngle == p.tokenAngleNesting[next] {
				p.tokenNestingState = p.angleOverrides
				return
			}
			p.tokenAngleNesting[next] = newAngle
			p.tokenNesting[next] = p.tokenStructNesting[next] + newAngle
		} else {
			p.tokenAngleNesting = append(p.tokenAngleNesting, newAngle)
			p.tokenNesting = append(p.tokenNesting, p.tokenStructNesting[next]+newAngle)
		}
		k++
	}
	if len(p.tokenNesting)-1 > idx {
		p.tokenNesting = p.tokenNesting[:idx+1]
		p.tokenAngleNesting = p.tokenAngleNesting[:idx+1]
	}
	p.tokenNestingState = p.angleOverrides
}

// genericCloserCountAt 返回 token idx 在泛型尖括号上下文中消耗的闭合符数量：
// 0 表示表达式运算符（`>`/`>=`/`>>`/`>>=`），1/2 表示泛型闭合。
func (p *Parser) genericCloserCountAt(idx int, tok token.Token) int {
	if v, ok := p.angleOverrides.lookup(idx); ok {
		return int(v)
	}
	return p.defaultGenericCloserCountAt(idx, tok.Kind)
}

func (p *Parser) defaultGenericCloserCountAt(idx int, kind token.Kind) int {
	if idx < 0 {
		return closerRuneCountKind(kind)
	}
	for len(p.defaultCloserCache) <= idx {
		p.defaultCloserCache = append(p.defaultCloserCache, -1)
	}
	if cached := p.defaultCloserCache[idx]; cached >= 0 {
		return int(cached)
	}
	result := closerRuneCountKind(kind)
	switch kind {
	case token.Gt, token.Ge, token.Shr:
		if p.closerFollowedByOperandAt(idx, kind, false) {
			result = 0
		}
	}
	p.defaultCloserCache[idx] = int8(result)
	return result
}

func closerRuneCountKind(kind token.Kind) int {
	switch kind {
	case token.Gt, token.Ge:
		return 1
	case token.Shr, token.ShrAssign:
		return 2
	default:
		return 0
	}
}

// noteGenericCloser 记录 parser 已将该 token 作为泛型闭合符消费；
// 与其默认词法判定不同时更新标注。
func (p *Parser) noteGenericCloser(idx int) {
	if idx < 0 || idx >= len(p.tokens) || p.isSyntheticCurrent() {
		return
	}
	p.setAngleOverride(idx, closerRuneCount(p.tokens[idx]))
}

// noteExpressionOperator 记录 parser 已将该 token 作为表达式运算符消费。
// 若当前 token 是从 `>>`/`>>=` 拆分后剩余的合成闭合符，则只有已作为泛型闭合
// 消费掉的前缀部分仍计入闭合符数量，剩余合成部分按运算符处理。
func (p *Parser) noteExpressionOperator(idx int) {
	if p.typeArgLists == 0 || idx < 0 || idx >= len(p.tokens) {
		return
	}
	if p.isSyntheticCurrent() {
		if idx != p.cursor {
			return
		}
		raw := p.tokens[idx]
		rawClosers := closerRuneCount(raw)
		remaining := closerRuneCount(p.current)
		if rawClosers <= 0 || remaining <= 0 || remaining > rawClosers {
			return
		}
		switch raw.Kind {
		case token.Gt, token.Ge, token.Shr, token.ShrAssign:
			p.setAngleOverride(idx, rawClosers-remaining)
		}
		return
	}
	switch p.tokens[idx].Kind {
	case token.Gt, token.Ge, token.Shr, token.ShrAssign:
		p.setAngleOverride(idx, 0)
	}
}

func (p *Parser) effectiveAngleOverride(idx int) (int8, bool) {
	return p.angleOverrides.lookup(idx)
}

func (p *Parser) setAngleOverride(idx, closers int) {
	if idx < 0 || idx >= len(p.tokens) {
		return
	}
	defaultClosers := p.defaultGenericCloserCountAt(idx, p.tokens[idx].Kind)
	old, hadOld := p.angleOverrides.lookup(idx)
	if closers == defaultClosers {
		if !hadOld || int(old) == defaultClosers {
			return
		}
		p.angleOverrides = p.angleOverrides.withOverride(idx, old, true, 0, false)
		return
	}
	if hadOld && int(old) == closers {
		return
	}
	p.angleOverrides = p.angleOverrides.withOverride(idx, old, hadOld, int8(closers), true)
}

func (p *Parser) restoreAngleOverrides(saved angleOverrideState) {
	p.angleOverrides = saved
}

func genericAngleOpen(tokens []token.Token, idx int) bool {
	if idx <= 0 || idx >= len(tokens) || tokens[idx].Kind != token.Lt {
		return false
	}
	prev := tokens[idx-1]
	if prev.Kind == token.ColonColon || prev.Kind == token.Impl {
		return true
	}
	if idx >= 2 && prev.Kind == token.Ident {
		switch tokens[idx-2].Kind {
		case token.Fn, token.Type, token.Trait:
			return true
		}
	}
	return false
}

func (p *Parser) nextToken() token.Token {
	p.cursor++
	for len(p.tokens) <= p.cursor {
		p.scanToken()
	}
	return p.tokens[p.cursor]
}

// peekToken 返回当前 token 之后第 n 个 token（n 从 1 开始），不消费。
func (p *Parser) peekToken(n int) token.Token {
	idx := p.cursor + n
	for len(p.tokens) <= idx {
		p.scanToken()
	}
	return p.tokens[idx]
}

func (p *Parser) saveState() parserState {
	return parserState{
		reporter:                  p.reporter,
		current:                   p.current,
		cursor:                    p.cursor,
		failed:                    p.failed,
		parenDepth:                p.parenDepth,
		noStructLit:               p.noStructLit,
		typeArgExpr:               p.typeArgExpr,
		typeArgStop:               p.typeArgStop,
		typeArgPreferConservative: p.typeArgPreferConservative,
		typeArgBoundContext:       p.typeArgBoundContext,
		typeArgSuppressed:         p.typeArgSuppressed,
		hasTypeArgSuppressed:      p.hasTypeArgSuppressed,
		limitFailed:               p.limitFailed,
		angleOverrides:            p.angleOverrides,
	}
}

func (p *Parser) restoreState(state parserState) {
	p.reporter = state.reporter
	p.current = state.current
	p.cursor = state.cursor
	p.failed = state.failed
	p.parenDepth = state.parenDepth
	p.noStructLit = state.noStructLit
	p.typeArgExpr = state.typeArgExpr
	p.typeArgStop = state.typeArgStop
	p.typeArgPreferConservative = state.typeArgPreferConservative
	p.typeArgBoundContext = state.typeArgBoundContext
	p.typeArgSuppressed = state.typeArgSuppressed
	p.hasTypeArgSuppressed = state.hasTypeArgSuppressed
	p.limitFailed = state.limitFailed
	p.restoreAngleOverrides(state.angleOverrides)
}

func (p *Parser) restoreStatePreservingReporter(state parserState) {
	reporter := p.reporter
	p.restoreState(state)
	p.reporter = reporter
}

func parserStatesEquivalent(a, b parserState) bool {
	return a.cursor == b.cursor &&
		a.current.Kind == b.current.Kind &&
		a.current.Pos.Source == b.current.Pos.Source &&
		a.current.Pos.Begin == b.current.Pos.Begin &&
		a.current.Pos.End == b.current.Pos.End &&
		a.failed == b.failed &&
		a.parenDepth == b.parenDepth &&
		a.noStructLit == b.noStructLit &&
		a.typeArgExpr == b.typeArgExpr &&
		a.typeArgStop == b.typeArgStop &&
		a.typeArgPreferConservative == b.typeArgPreferConservative &&
		a.typeArgBoundContext == b.typeArgBoundContext &&
		a.limitFailed == b.limitFailed &&
		a.angleOverrides.fingerprint == b.angleOverrides.fingerprint
}

func (p *Parser) copyDiagnostics(diags []report.Diagnostic) {
	for i := range diags {
		d := diags[i]
		p.reporter.Report(&d)
	}
}

func closerRuneCount(tok token.Token) int {
	return closerRuneCountKind(tok.Kind)
}

// hasRemainingGtClosers 按需向前查看 token 流，报告从当前逻辑 token（包含
// 可能的合成闭合符切片）开始是否还有至少 need 个 `>` 闭合符可用，用于校验
// 嵌套泛型实参能否逐层闭合。只有在括号/方括号/花括号及泛型尖括号之外的顶层
// 换行后紧跟声明起始 token 时才提前停止，嵌套块内的语句换行不会截断闭合符计数。
// 查询按 token 下标缓存聚合的闭合符数量与停止边界，并惰性扫描；一旦找到足够
// 闭合符或声明边界立即停止，避免嵌套层重复扫描长后缀造成二次复杂度。
func (p *Parser) hasRemainingGtClosers(need int) bool {
	if need <= 0 {
		return true
	}
	if p.cursor < 0 {
		return false
	}
	count := 0
	idx := p.cursor
	if p.isSyntheticCurrent() {
		count += closerRuneCount(p.current)
		if count >= need {
			return true
		}
		idx++
	}
	return p.hasRemainingGtClosersFrom(idx, need-count)
}

// closerCountForLookaheadAt 返回上下文前瞻中 token idx 可贡献的泛型闭合符数量。
// 显式 parser 标注优先；否则后跟表达式操作数的 `>`-like token 按表达式运算符处理，
// 不计为列表闭合符。
func (p *Parser) closerCountForLookaheadAt(idx int, tok token.Token, bound bool) int {
	if v, ok := p.angleOverrides.lookup(idx); ok {
		return int(v)
	}
	return p.contextualCloserCountAt(idx, tok, bound)
}

func (p *Parser) contextualCloserCountAt(idx int, tok token.Token, bound bool) int {
	switch tok.Kind {
	case token.Gt, token.Ge, token.Shr, token.ShrAssign:
		if p.closerFollowedByOperandAt(idx, tok.Kind, bound) {
			return 0
		}
		return closerRuneCount(tok)
	default:
		return 0
	}
}

func (p *Parser) rawCloserCountForLookaheadAt(idx int, tok token.Token) int {
	if v, ok := p.angleOverrides.lookup(idx); ok {
		return int(v)
	}
	return closerRuneCount(tok)
}

func (p *Parser) hasRemainingGtClosersFrom(idx, need int) bool {
	return p.hasRemainingGtClosersFromMode(idx, need, false)
}

func (p *Parser) hasRemainingGtClosersContextualFrom(idx, need int) bool {
	return p.hasRemainingGtClosersFromMode(idx, need, true)
}

func (p *Parser) hasRemainingGtClosersFromMode(idx, need int, contextual bool) bool {
	if need <= 0 {
		return true
	}
	if idx < 0 {
		return false
	}
	remaining := need
	bound := p.typeArgBoundContext
	cacheable := !p.angleOverrides.hasAtOrAfter(idx)
	cache := &p.closerSuffixCache
	if contextual {
		cache = &p.contextCloserSuffixCache
	}
	type freshNode struct {
		idx     int
		closers int
	}
	var fresh []freshNode
	finalizeFresh := func(frontier int) {
		if !cacheable {
			return
		}
		sum := 0
		for i := len(fresh) - 1; i >= 0; i-- {
			n := fresh[i]
			sum += n.closers
			if n.idx < frontier {
				p.storeCloserSuffix(cache, n.idx, frontier, sum, bound)
			}
		}
		fresh = fresh[:0]
	}
	for {
		if cacheable {
			if e, ok := p.lookupCloserSuffix(cache, idx); ok && e.bound == bound {
				if e.count >= remaining {
					finalizeFresh(idx)
					return true
				}
				remaining -= e.count
				finalizeFresh(idx)
				idx = e.stop
				continue
			}
		}
		tok := p.rawTokenAt(idx)
		switch tok.Kind {
		case token.Eof, token.Illegal:
			finalizeFresh(idx)
			return false
		case token.Newline:
			j := p.nextNonNewlineIndex(idx)
			if p.structNestingAt(idx) == 0 {
				next := p.rawTokenAt(j)
				if next.Kind == token.Eof || next.Kind == token.Illegal ||
					(startsDeclaration(next.Kind) && !p.newlineContinuesGenericArg(idx)) {
					finalizeFresh(idx)
					return false
				}
			}
			if cacheable {
				fresh = append(fresh, freshNode{idx: idx, closers: 0})
			}
			idx = j
		default:
			var c int
			if contextual {
				c = p.closerCountForLookaheadAt(idx, tok, bound)
			} else {
				c = p.rawCloserCountForLookaheadAt(idx, tok)
			}
			if c >= remaining {
				if cacheable {
					fresh = append(fresh, freshNode{idx: idx, closers: c})
					finalizeFresh(idx + 1)
				}
				return true
			}
			remaining -= c
			if cacheable {
				fresh = append(fresh, freshNode{idx: idx, closers: c})
			}
			idx++
		}
	}
}

func (p *Parser) isSyntheticCurrent() bool {
	if p.cursor < 0 || p.cursor >= len(p.tokens) {
		return false
	}
	real := p.tokens[p.cursor]
	return p.current.Kind != real.Kind || p.current.Text != real.Text ||
		p.current.Pos.Source != real.Pos.Source ||
		p.current.Pos.Begin != real.Pos.Begin ||
		p.current.Pos.End != real.Pos.End
}

func (p *Parser) currentNestingDepth() int {
	if p.cursor < 0 || p.cursor >= len(p.tokens) {
		return 0
	}
	p.ensureTokenNesting(p.cursor)
	depth := p.tokenNesting[p.cursor]
	if p.isSyntheticCurrent() && p.cursor < len(p.tokens) {
		remaining := closerRuneCount(p.current)
		original := closerRuneCount(p.tokens[p.cursor])
		if original > remaining {
			depth -= original - remaining
			if depth < 0 {
				depth = 0
			}
		}
	}
	return depth
}

func (p *Parser) structNestingAt(idx int) int {
	if idx < 0 {
		return 0
	}
	p.rawTokenAt(idx)
	if idx >= len(p.tokenStructNesting) {
		return 0
	}
	return p.tokenStructNesting[idx]
}

func (p *Parser) tokenNestingAt(idx int) int {
	if idx < 0 {
		return 0
	}
	p.ensureTokenNesting(idx)
	if idx >= len(p.tokenNesting) {
		return 0
	}
	return p.tokenNesting[idx]
}

func (p *Parser) tokenAngleNestingAt(idx int) int {
	if idx < 0 {
		return 0
	}
	p.ensureTokenNesting(idx)
	if idx >= len(p.tokenAngleNesting) {
		return 0
	}
	return p.tokenAngleNesting[idx]
}

func (p *Parser) newlineContinuesGenericArg(idx int) bool {
	if p.tokenAngleNestingAt(idx) <= 0 {
		return false
	}
	prevIdx := idx - 1
	for prevIdx >= 0 && prevIdx < len(p.tokens) && p.tokens[prevIdx].Kind == token.Newline {
		prevIdx--
	}
	if prevIdx < 0 || prevIdx >= len(p.tokens) {
		return false
	}
	switch p.tokens[prevIdx].Kind {
	case token.Comma, token.Lt:
		return true
	case token.Gt, token.Shr:
		nextIdx := p.nextNonNewlineIndex(idx)
		next := p.rawTokenAt(nextIdx)
		if !startsExprComparisonOperand(next.Kind) {
			return false
		}
		return !p.newlineKeywordStartsDeclaration(nextIdx, next)
	default:
		return false
	}
}

func (p *Parser) rawTokenAt(idx int) token.Token {
	for len(p.tokens) <= idx {
		p.scanToken()
	}
	return p.tokens[idx]
}

func (p *Parser) lookupCloserSuffix(cache *[]closerSuffixCacheEntry, idx int) (closerSuffixCacheEntry, bool) {
	if idx < 0 || idx >= len(*cache) {
		return closerSuffixCacheEntry{}, false
	}
	e := (*cache)[idx]
	return e, e.valid
}

func (p *Parser) storeCloserSuffix(cache *[]closerSuffixCacheEntry, idx, stop, count int, bound bool) {
	if idx < 0 || stop <= idx {
		return
	}
	if idx >= len(*cache) {
		*cache = append(*cache, make([]closerSuffixCacheEntry, idx+1-len(*cache))...)
	}
	(*cache)[idx] = closerSuffixCacheEntry{valid: true, stop: stop, count: count, bound: bound}
}

// lookaheadToken 返回绝对 token 下标 idx 处的 token，不移动解析游标。
func (p *Parser) lookaheadToken(idx int) token.Token {
	if idx == p.cursor {
		return p.current
	}
	return p.peekToken(idx - p.cursor)
}

// nextNonNewlineIndex 返回从新行 token 下标 idx 起第一个非换行 token 的绝对下标。
// 同一连续换行段内的所有换行位置都会缓存结果，供嵌套泛型闭合时 O(1) 跳过。
func (p *Parser) nextNonNewlineIndex(idx int) int {
	if idx < 0 {
		return idx + 1
	}
	if idx < len(p.lookaheadNextNonNewline) {
		if next := p.lookaheadNextNonNewline[idx]; next != 0 {
			return next - 1
		}
	}
	j := idx + 1
	for p.rawTokenAt(j).Kind == token.Newline {
		j++
	}
	if need := j - len(p.lookaheadNextNonNewline); need > 0 {
		p.lookaheadNextNonNewline = append(p.lookaheadNextNonNewline, make([]int, need)...)
	}
	for k := idx; k < j; k++ {
		p.lookaheadNextNonNewline[k] = j + 1
	}
	return j
}

func (p *Parser) bumpTypeArgAttempt(pos reader.Position) bool {
	if p.typeArgBudget == nil {
		return true
	}
	p.typeArgBudget.attempts++
	p.typeArgBudget.work++
	if p.typeArgBudget.attempts > maxTypeArgAttempts {
		p.typeArgLimitError(pos, "type argument disambiguation exceeds parser attempt limit")
		return false
	}
	if p.typeArgBudget.work > maxTypeArgWork {
		p.typeArgLimitError(pos, "type argument disambiguation exceeds parser attempt limit")
		return false
	}
	return true
}

func (p *Parser) consumeTypeArgAttempt(pos reader.Position) bool {
	return p.bumpTypeArgAttempt(pos)
}

func (p *Parser) typeArgAttemptCount() int {
	if p.typeArgBudget == nil {
		return 0
	}
	return p.typeArgBudget.attempts
}

func (p *Parser) addTypeArgAttempts(delta int) {
	if p.typeArgBudget != nil {
		p.typeArgBudget.attempts += delta
	}
}

func (p *Parser) limitError(code report.Code, pos reader.Position, message string) {
	p.typeArgLimitCount++
	p.reporter.Error(pos, code, "%s", message)
	p.failed = true
	p.limitFailed = true
}

func (p *Parser) typeArgLimitError(pos reader.Position, message string) {
	p.limitError(report.InvalidTypeArguments, pos, message)
}

func (p *Parser) nestingLimitError(pos reader.Position, message string) {
	p.limitError(report.NestingLimit, pos, message)
}

// enterParseRecursion 为语法嵌套递归（类型、表达式、块、模式、条件分支等）
// 提供共享的 maxTypeArgDepth 深度上限和 typeArgBudget 尝试预算守卫。
func (p *Parser) enterParseRecursion(message string) (func(), bool) {
	pos := p.current.Pos
	if p.parseDepth >= maxTypeArgDepth {
		p.nestingLimitError(pos, message)
		return nil, false
	}
	if !p.consumeTypeArgAttempt(pos) {
		return nil, false
	}
	p.parseDepth++
	return func() { p.parseDepth-- }, true
}

func (p *Parser) makeMemoKey(entry parseMemoEntry) parseMemoKey {
	state := p.saveState()
	state.reporter = nil
	state.angleOverrides = angleOverrideState{}
	return parseMemoKey{
		entry:        entry,
		state:        state,
		angle:        p.angleOverrides.fingerprint,
		typeArgLists: p.typeArgLists,
		typeArgDepth: p.typeArgDepth,
	}
}

func (p *Parser) advance() {
	for {
		p.current = p.nextToken()
		if p.parenDepth > 0 && p.current.Kind == token.Newline {
			continue
		}
		return
	}
}

func once(fn func()) func() {
	done := false
	return func() {
		if done {
			return
		}
		done = true
		fn()
	}
}

// enterParen 进入分组上下文，组内换行按空白处理；返回的恢复函数幂等。
func (p *Parser) enterParen() func() {
	p.parenDepth++
	return once(func() { p.parenDepth-- })
}

// enterBlock 进入块体，块内换行必须保留为语句分隔符；返回的恢复函数幂等。
func (p *Parser) enterBlock() func() {
	prev := p.parenDepth
	p.parenDepth = 0
	return once(func() { p.parenDepth = prev })
}

// enterNoStructLit 设置顶层 struct 字面量限制；返回的恢复函数幂等。
func (p *Parser) enterNoStructLit(disabled bool) func() {
	prev := p.noStructLit
	p.noStructLit = disabled
	return once(func() { p.noStructLit = prev })
}

// enterTypeArgExprMode 标记正在解析泛型实参位置顶层的表达式。
// stop 为 true 时 `>`/`>>` 一律视为实参列表结束符（保守解析）；否则将其视为
// 可后接操作数的运算符（贪婪解析）。具体选择由 parseTypeArgs 对完整实参列表
// 进行候选解析并结合后继 token 校验来决定。
func (p *Parser) enterTypeArgExprMode(stop bool) func() {
	prevExpr := p.typeArgExpr
	prevStop := p.typeArgStop
	p.typeArgExpr++
	p.typeArgStop = stop
	return once(func() {
		p.typeArgExpr = prevExpr
		p.typeArgStop = prevStop
	})
}

// resetTypeArgExpr 在括号分组内清除“处于泛型实参表达式”状态；返回的恢复函数幂等。
func (p *Parser) resetTypeArgExpr() func() {
	prevExpr := p.typeArgExpr
	prevStop := p.typeArgStop
	prevPrefer := p.typeArgPreferConservative
	prevBound := p.typeArgBoundContext
	p.typeArgExpr = 0
	p.typeArgStop = false
	p.typeArgPreferConservative = false
	p.typeArgBoundContext = false
	return once(func() {
		p.typeArgExpr = prevExpr
		p.typeArgStop = prevStop
		p.typeArgPreferConservative = prevPrefer
		p.typeArgBoundContext = prevBound
	})
}

func (p *Parser) Parse() *ast.File {
	p.skipSeparators()
	file := &ast.File{}
	for p.current.Kind != token.Eof {
		if p.current.Kind == token.Illegal {
			p.failed = true
			break
		}
		if p.failed {
			if p.current.Kind == token.Eof {
				break
			}
			p.synchronizeDeclaration()
			if p.current.Kind == token.Eof {
				break
			}
		}
		var attrs []*ast.Attr
		for p.current.Kind == token.At {
			attr := p.parseAttr()
			if p.failed {
				break
			}
			attrs = append(attrs, attr)
			p.skipNewlines()
		}
		if p.failed {
			if p.current.Kind == token.Eof || p.current.Kind == token.Illegal {
				break
			}
			p.synchronizeDeclaration()
			if p.current.Kind == token.Eof {
				break
			}
			continue
		}
		pub := false
		if p.current.Kind == token.Pub {
			pub = true
			p.advance()
		}
		var decl ast.Decl
		switch p.current.Kind {
		case token.Fn:
			decl = p.parseFn(true)
		case token.Const:
			decl = p.parseConst()
		case token.Let:
			decl = p.parseTopLet()
		case token.Type:
			decl = p.parseTypeDecl()
		case token.Trait:
			decl = p.parseTrait()
		case token.Impl:
			decl = p.parseImpl()
		case token.Use:
			decl = p.parseUse()
		default:
			p.unexpected("a top-level declaration")
		}
		if p.failed {
			if p.current.Kind == token.Eof || p.current.Kind == token.Illegal {
				break
			}
			p.synchronizeDeclaration()
			if p.current.Kind == token.Eof {
				break
			}
			continue
		}
		switch d := decl.(type) {
		case *ast.FnDecl:
			d.Pub = pub
			d.Attrs = attrs
		case *ast.ConstDecl:
			d.Pub = pub
			d.Attrs = attrs
		case *ast.LetDecl:
			d.Pub = pub
			d.Attrs = attrs
		case *ast.TypeDecl:
			d.Pub = pub
			d.Attrs = attrs
		case *ast.TraitDecl:
			d.Pub = pub
			d.Attrs = attrs
		case *ast.ImplDecl:
			d.Pub = pub
			d.Attrs = attrs
		case *ast.UseDecl:
			d.Pub = pub
			d.Attrs = attrs
		}
		file.Decls = append(file.Decls, decl)

		if p.current.Kind == token.Eof {
			break
		}
		if p.current.Kind == token.Illegal {
			p.failed = true
			break
		}
		if !isSeparator(p.current.Kind) {
			p.reporter.Report(report.NewError(
				p.current.Pos, report.ExpectedSeparator,
				"expected a statement separator, found %s", describeToken(p.current),
			).WithHelp("separate declarations with a newline or `;`"))
			p.failed = true
			p.synchronizeDeclaration()
			if p.current.Kind == token.Eof {
				break
			}
			continue
		}
		p.skipSeparators()
	}
	if p.current.Kind == token.Eof {
		file.EOF = p.current
	}
	return file
}

func (p *Parser) expect(kind token.Kind, what string) token.Token {
	if p.current.Kind == kind {
		tok := p.current
		p.advance()
		return tok
	}
	if p.current.Kind == token.Illegal {
		p.failed = true
		return p.current
	}
	p.reporter.Error(p.current.Pos, report.ExpectedToken,
		"expected %s, found %s", what, describeToken(p.current))
	p.failed = true
	return p.current
}

func (p *Parser) unexpected(expected string) {
	p.reporter.Error(p.current.Pos, report.UnexpectedToken,
		"expected %s, found %s", expected, describeToken(p.current))
	p.failed = true
}

func (p *Parser) unclosedBlock(lbrace token.Token) {
	p.reporter.Report(report.NewError(
		lbrace.Pos, report.UnclosedBlock,
		"unclosed block: expected `}`",
	).WithHelp("add a matching `}` to close this block"))
	p.failed = true
}

// synchronizeDeclaration 在顶层声明解析失败后跳到下一个可能的顶层声明。
// 限深失败会从嵌套块内部一路向上展开，此前的局部深度恢复无法知道外层已打开
// 的括号，因此改用已扫描 token 的绝对嵌套深度：回到顶层后才接受声明起始 token，
// 避免把块内语句误判为新的顶层声明。普通语法错误仍按局部深度恢复，以便从未闭合
// 的签名括号中恢复后续顶层声明。
func (p *Parser) synchronizeDeclaration() {
	limitFailed := p.limitFailed
	p.failed = false
	p.limitFailed = false
	p.parenDepth = 0
	if limitFailed {
		for {
			if p.current.Kind == token.Eof {
				return
			}
			if p.currentNestingDepth() == 0 && startsDeclaration(p.current.Kind) &&
				p.separatorBeforeCurrent() {
				return
			}
			p.current = p.nextToken()
		}
	}
	depth := 0
	for {
		if depth == 0 && startsDeclaration(p.current.Kind) {
			return
		}
		switch p.current.Kind {
		case token.Eof:
			return
		case token.LParen, token.LBracket, token.LBrace:
			depth++
			p.current = p.nextToken()
		case token.RParen, token.RBracket, token.RBrace:
			if depth > 0 {
				depth--
			}
			p.current = p.nextToken()
		default:
			p.current = p.nextToken()
		}
	}
}

// recoverStatement 在当前块内跳过出错语句，停在分隔符之后或块的 `}` 前。
// 限深错误已标记为粘性失败时不再清除失败状态，让外层块继续向上展开，由顶层
// synchronizeDeclaration 统一恢复，避免在错误位置继续解析并产生级联诊断。
func (p *Parser) recoverStatement() {
	if p.limitFailed {
		return
	}
	p.parenDepth = 0
	depth := 0
	for {
		switch p.current.Kind {
		case token.Eof, token.Illegal:
			p.failed = true
			return
		case token.LParen, token.LBracket, token.LBrace:
			depth++
			p.current = p.nextToken()
		case token.RParen, token.RBracket:
			if depth > 0 {
				depth--
			}
			p.current = p.nextToken()
		case token.RBrace:
			if depth == 0 {
				p.failed = false
				return
			}
			depth--
			p.current = p.nextToken()
		case token.Newline, token.Semicolon:
			if depth == 0 {
				p.current = p.nextToken()
				p.failed = false
				p.skipSeparators()
				return
			}
			p.current = p.nextToken()
		default:
			p.current = p.nextToken()
		}
	}
}

func (p *Parser) separatorBeforeCurrent() bool {
	if p.cursor <= 0 || p.cursor-1 >= len(p.tokens) {
		return p.cursor <= 0
	}
	return isSeparator(p.tokens[p.cursor-1].Kind)
}

func startsDeclaration(kind token.Kind) bool {
	switch kind {
	case token.Fn, token.Const, token.Let, token.Type, token.Trait, token.Impl, token.Use, token.Pub, token.At:
		return true
	default:
		return false
	}
}

func (p *Parser) parseAttr() *ast.Attr {
	at := p.expect(token.At, "`@`")
	name := p.expect(token.Ident, "attribute name")
	attr := &ast.Attr{At: at, Name: name}
	if p.failed {
		return attr
	}
	if p.current.Kind == token.LParen {
		attr.LParen = p.current
		restoreParen := p.enterParen()
		defer restoreParen()
		p.advance()
		if p.current.Kind != token.Ident {
			p.reporter.Error(p.current.Pos, report.ExpectedToken,
				"expected attribute argument, found %s", describeToken(p.current))
			p.failed = true
			return attr
		}
		attr.Arg = p.current
		attr.HasArg = true
		p.advance()
		if p.current.Kind != token.RParen {
			p.reporter.Error(p.current.Pos, report.ExpectedToken,
				"expected `)`, found %s", describeToken(p.current))
			p.failed = true
			return attr
		}
		attr.RParen = p.current
		restoreParen()
		p.advance()
	}
	return attr
}

func describeToken(tok token.Token) string {
	switch tok.Kind {
	case token.Eof:
		return "end of file"
	case token.Newline:
		return "newline"
	case token.Illegal:
		return "invalid token"
	}
	if tok.Text != "" {
		return "`" + tok.Text + "`"
	}
	return tok.Kind.String()
}

func (p *Parser) skipSeparators() {
	for isSeparator(p.current.Kind) {
		p.advance()
	}
}

func (p *Parser) skipNewlines() {
	for p.current.Kind == token.Newline {
		p.advance()
	}
}

// skipImmediateNewline 只忽略紧跟在运算符后的一个换行；空行保留为语句分隔符。
func (p *Parser) skipImmediateNewline() {
	if p.current.Kind == token.Newline {
		p.advance()
	}
}

func (p *Parser) skipNewlinesIfNext(kind token.Kind) {
	if p.current.Kind != token.Newline {
		return
	}
	n := 1
	for p.peekToken(n).Kind == token.Newline {
		n++
	}
	if p.peekToken(n).Kind == kind {
		p.skipNewlines()
	}
}

func isSeparator(kind token.Kind) bool {
	return kind == token.Newline || kind == token.Semicolon
}
