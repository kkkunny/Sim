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
	lookaheadNextNonNewline   []int
}

type parseMemoEntry uint8

const (
	parseMemoGroup parseMemoEntry = iota + 1
	parseMemoParen
)

type parseMemoKey struct {
	entry        parseMemoEntry
	state        parserState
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
}

func New(lexer *lex.Lexer, reporter *report.Reporter) *Parser {
	p := &Parser{lexer: lexer, reporter: reporter, cursor: -1, tokenNesting: []int{0}}
	p.current = p.nextToken()
	return p
}

func (p *Parser) scanToken() token.Token {
	tok := p.lexer.Scan()
	p.tokens = append(p.tokens, tok)
	depth := p.tokenNesting[len(p.tokenNesting)-1]
	switch tok.Kind {
	case token.LBrace, token.LBracket, token.LParen:
		depth++
	case token.RBrace, token.RBracket, token.RParen:
		if depth > 0 {
			depth--
		}
	}
	p.tokenNesting = append(p.tokenNesting, depth)
	return tok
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
		a.limitFailed == b.limitFailed
}

func (p *Parser) copyDiagnostics(diags []report.Diagnostic) {
	for i := range diags {
		d := diags[i]
		p.reporter.Report(&d)
	}
}

func closerRuneCount(tok token.Token) int {
	switch tok.Kind {
	case token.Gt, token.Ge:
		return 1
	case token.Shr, token.ShrAssign:
		return 2
	default:
		return 0
	}
}

// hasRemainingGtClosers 按需向前查看 token 流，报告从当前逻辑 token（包含
// 可能的合成闭合符切片）开始是否还有至少 need 个 `>` 闭合符可用，用于校验
// 嵌套泛型实参能否逐层闭合。只有在括号/方括号/花括号之外的顶层换行后紧跟
// 声明起始 token 时才提前停止，嵌套块内的语句换行不会截断闭合符计数。
// 无论处于何种嵌套深度，连续换行整段按 token 下标缓存跳过，避免块内/括号内
// 逐行重扫造成二次复杂度；查看是惰性的，找到足够的闭合符或声明边界后立即停止，
// 不会扫描文件剩余部分。
func (p *Parser) hasRemainingGtClosers(need int) bool {
	if need <= 0 {
		return true
	}
	if p.cursor < 0 {
		return false
	}
	count := 0
	for idx := p.cursor; ; {
		tok := p.lookaheadToken(idx)
		switch tok.Kind {
		case token.Eof, token.Illegal:
			return false
		case token.Newline:
			j := p.nextNonNewlineIndex(idx)
			if p.tokenNesting[idx] == 0 {
				next := p.lookaheadToken(j)
				if next.Kind == token.Eof || next.Kind == token.Illegal {
					return false
				}
				if startsDeclaration(next.Kind) {
					return false
				}
			}
			idx = j
		default:
			count += closerRuneCount(tok)
			if count >= need {
				return true
			}
			idx++
		}
	}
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
	if idx < len(p.lookaheadNextNonNewline) {
		if next := p.lookaheadNextNonNewline[idx]; next != 0 {
			return next - 1
		}
	}
	j := idx + 1
	for p.lookaheadToken(j).Kind == token.Newline {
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

func (p *Parser) consumeTypeArgAttempt(pos reader.Position) bool {
	if p.typeArgBudget == nil {
		return true
	}
	p.typeArgBudget.attempts++
	if p.typeArgBudget.attempts > maxTypeArgAttempts {
		p.typeArgLimitError(pos, "type argument disambiguation exceeds parser attempt limit")
		return false
	}
	return true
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
	return parseMemoKey{
		entry:        entry,
		state:        state,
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
			if p.tokenNesting[p.cursor] == 0 && startsDeclaration(p.current.Kind) &&
				(p.cursor == 0 || isSeparator(p.tokens[p.cursor-1].Kind)) {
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
