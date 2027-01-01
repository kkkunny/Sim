package dump

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// typeKeyNode is one decoded node of the canonical type-graph key encoded by
// types.Key. Edges follow the node label in canonical order; back-references
// point at an ancestor node so recursive type graphs stay finite.
//
// This decoder mirrors the unexported key grammar in compiler/types/key.go
// (kept in sync by exhaustive tests in hir_typekey_test.go). Decoding never
// panics on malformed or overflowing counts: structural mismatches fall back
// to raw labels and unparseable keys render a sanitized placeholder.
type typeKeyNode struct {
	label string
	edges []*typeKeyNode
}

type typeKeyParser struct {
	src   string
	pos   int
	stack []*typeKeyNode
}

func (p *typeKeyParser) parseUint(delim byte) (uint64, error) {
	start := p.pos
	for p.pos < len(p.src) && p.src[p.pos] >= '0' && p.src[p.pos] <= '9' {
		p.pos++
	}
	if p.pos == start || p.pos >= len(p.src) || p.src[p.pos] != delim {
		return 0, fmt.Errorf("expected unsigned integer terminated by %q at offset %d", delim, start)
	}
	value, err := strconv.ParseUint(p.src[start:p.pos], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid unsigned integer at offset %d: %w", start, err)
	}
	p.pos++
	return value, nil
}

func (p *typeKeyParser) parsePart() (string, error) {
	length, err := p.parseUint(':')
	if err != nil {
		return "", err
	}
	if length > uint64(len(p.src)-p.pos) {
		return "", fmt.Errorf("part length %d exceeds remaining key bytes %d", length, len(p.src)-p.pos)
	}
	part := p.src[p.pos : p.pos+int(length)]
	p.pos += int(length)
	return part, nil
}

func (p *typeKeyParser) parseNode() (*typeKeyNode, error) {
	if p.pos >= len(p.src) {
		return nil, fmt.Errorf("unexpected end of type key")
	}
	if p.src[p.pos] == '@' {
		p.pos++
		back, err := p.parseUint(';')
		if err != nil {
			return nil, err
		}
		if back == 0 || back > uint64(len(p.stack)) {
			return nil, fmt.Errorf("invalid back-reference depth %d", back)
		}
		return p.stack[len(p.stack)-int(back)], nil
	}
	label, err := p.parsePart()
	if err != nil {
		return nil, err
	}
	edgeCount, err := p.parseUint(';')
	if err != nil {
		return nil, err
	}
	if edgeCount > uint64(len(p.src)-p.pos) {
		return nil, fmt.Errorf("edge count %d exceeds remaining key bytes %d", edgeCount, len(p.src)-p.pos)
	}
	node := &typeKeyNode{label: label, edges: make([]*typeKeyNode, edgeCount)}
	p.stack = append(p.stack, node)
	for i := range node.edges {
		child, err := p.parseNode()
		if err != nil {
			p.stack = p.stack[:len(p.stack)-1]
			return nil, err
		}
		node.edges[i] = child
	}
	p.stack = p.stack[:len(p.stack)-1]
	return node, nil
}

// parseTypeNode 解析单个类型键：先按历史嵌套格式解析，失败时回退到紧凑
// 邻接表格式（types.Key 在展开节点预算超限时使用）。两种格式均为自定界，
// 顶层键之间以逗号分隔。
func (p *typeKeyParser) parseTypeNode() (*typeKeyNode, error) {
	start := p.pos
	stackLen := len(p.stack)
	node, err := p.parseNode()
	if err == nil && len(p.stack) == stackLen && (p.pos == len(p.src) || p.src[p.pos] == ',') {
		return node, nil
	}
	p.pos = start
	p.stack = p.stack[:stackLen]
	return p.parseCompactGraph()
}

// parseCompactGraph 解析线性邻接表编码：按发现顺序为每个等价类记录
// `len:label edgeCount;edgeID;...`，节点 0 为根。返回由根可达的节点图。
func (p *typeKeyParser) parseCompactGraph() (*typeKeyNode, error) {
	start := p.pos
	type compactEntry struct {
		label string
		edges []int
	}
	var entries []compactEntry
	for p.pos < len(p.src) && p.src[p.pos] != ',' {
		label, err := p.parsePart()
		if err != nil {
			return nil, err
		}
		edgeCount, err := p.parseUint(';')
		if err != nil {
			return nil, err
		}
		remaining := uint64(len(p.src) - p.pos)
		if edgeCount > remaining/2 {
			return nil, fmt.Errorf("compact type key edge count %d exceeds remaining key bytes %d", edgeCount, remaining)
		}
		edges := make([]int, int(edgeCount))
		for i := range edges {
			id, err := p.parseUint(';')
			if err != nil {
				return nil, err
			}
			if id > uint64(math.MaxInt) {
				return nil, fmt.Errorf("compact type key edge target %d overflows int", id)
			}
			edges[i] = int(id)
		}
		entries = append(entries, compactEntry{label: label, edges: edges})
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("empty compact type key at offset %d", start)
	}
	for _, entry := range entries {
		for _, id := range entry.edges {
			if id < 0 || id >= len(entries) {
				return nil, fmt.Errorf("compact type key edge target %d out of range [0,%d)", id, len(entries))
			}
		}
	}
	reachable := make([]bool, len(entries))
	reachable[0] = true
	stack := []int{0}
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, to := range entries[id].edges {
			if !reachable[to] {
				reachable[to] = true
				stack = append(stack, to)
			}
		}
	}
	for i, ok := range reachable {
		if !ok {
			return nil, fmt.Errorf("compact type key node %d is unreachable", i)
		}
	}
	nodes := make([]*typeKeyNode, len(entries))
	for i, entry := range entries {
		nodes[i] = &typeKeyNode{label: entry.label, edges: make([]*typeKeyNode, len(entry.edges))}
	}
	for i, entry := range entries {
		for j, id := range entry.edges {
			nodes[i].edges[j] = nodes[id]
		}
	}
	return nodes[0], nil
}

func (p *typeKeyParser) parseTypeList() ([]*typeKeyNode, error) {
	var nodes []*typeKeyNode
	for {
		node, err := p.parseTypeNode()
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, node)
		if p.pos == len(p.src) {
			return nodes, nil
		}
		if p.src[p.pos] != ',' {
			return nil, fmt.Errorf("expected comma between type keys at offset %d", p.pos)
		}
		p.pos++
	}
}

func parseKeyPartString(s string) (part, rest string, err error) {
	colon := strings.IndexByte(s, ':')
	if colon <= 0 {
		return "", "", fmt.Errorf("missing part length")
	}
	length, err := strconv.ParseUint(s[:colon], 10, 64)
	if err != nil {
		return "", "", err
	}
	rest = s[colon+1:]
	if length > uint64(len(rest)) {
		return "", "", fmt.Errorf("part length %d exceeds label bytes %d", length, len(rest))
	}
	return rest[:int(length)], rest[int(length):], nil
}

func parseKeyUintString(s string) (value uint64, rest string, err error) {
	semicolon := strings.IndexByte(s, ';')
	if semicolon <= 0 {
		return 0, "", fmt.Errorf("missing uint terminator")
	}
	value, err = strconv.ParseUint(s[:semicolon], 10, 64)
	if err != nil {
		return 0, "", err
	}
	return value, s[semicolon+1:], nil
}

func parseKeyBoolString(s string) (value bool, rest string, err error) {
	if len(s) < 2 || (s[0] != '0' && s[0] != '1') || s[1] != ';' {
		return false, "", fmt.Errorf("invalid bool encoding")
	}
	return s[0] == '1', s[2:], nil
}

func formatTypeKeyInt(bits uint32, signed, word bool) string {
	if word {
		if signed {
			return "isize"
		}
		return "usize"
	}
	prefix := "u"
	if signed {
		prefix = "i"
	}
	return fmt.Sprintf("%s%d", prefix, bits)
}

const maxTypeKeyFormatNodes = 8192

// typeKeyFormatter 格式化解码后的类型图。紧凑键可能共享同一节点或包含环：
// 环在当前路径上渲染为 "..."，共享节点在预算内展开为完整嵌套类型，超出预算
// 后截断为 "..."，保证任意合法键都不会触发指数级格式化或输出爆炸。
type typeKeyFormatter struct {
	visiting  map[*typeKeyNode]bool
	remaining int
}

func newTypeKeyFormatter() *typeKeyFormatter {
	return &typeKeyFormatter{
		visiting:  make(map[*typeKeyNode]bool),
		remaining: maxTypeKeyFormatNodes,
	}
}

func (f *typeKeyFormatter) format(node *typeKeyNode) string {
	if node == nil {
		return "<nil>"
	}
	if f.visiting[node] {
		return "..."
	}
	if f.remaining <= 0 {
		return "..."
	}
	f.remaining--
	f.visiting[node] = true
	defer delete(f.visiting, node)

	label := node.label
	switch label {
	case "nil":
		return "<nil>"
	case "bool":
		return "bool"
	case "str":
		return "str"
	case "unit":
		return "unit"
	case "never":
		return "never"
	case "meta":
		return "type"
	case "self":
		return "Self"
	case "PtrRaw":
		return "ptr"
	case "Ptr":
		if len(node.edges) == 1 {
			return "*" + f.format(node.edges[0])
		}
		return "ptr"
	}
	if strings.HasPrefix(label, "nilptr:") {
		switch strings.TrimPrefix(label, "nilptr:") {
		case "Ptr":
			return "ptr"
		case "ConstArg":
			return "<const>"
		}
		return "<nil>"
	}
	if strings.HasPrefix(label, "unknown:") {
		return "<unknown>"
	}
	switch {
	case strings.HasPrefix(label, "int:"):
		bits, rest, err := parseKeyUintString(label[len("int:"):])
		if err != nil || bits > math.MaxUint32 {
			break
		}
		signed, rest, err := parseKeyBoolString(rest)
		if err != nil {
			break
		}
		word, rest, err := parseKeyBoolString(rest)
		if err != nil || rest != "" {
			break
		}
		return formatTypeKeyInt(uint32(bits), signed, word)
	case strings.HasPrefix(label, "float:"):
		bits, rest, err := parseKeyUintString(label[len("float:"):])
		if err != nil || rest != "" || bits > math.MaxUint32 {
			break
		}
		return fmt.Sprintf("f%d", bits)
	case strings.HasPrefix(label, "NominalVariant"):
		return f.formatNominal(node, label[len("NominalVariant"):], true)
	case strings.HasPrefix(label, "Nominal"):
		return f.formatNominal(node, label[len("Nominal"):], false)
	case strings.HasPrefix(label, "Tuple"):
		count, rest, err := parseKeyUintString(label[len("Tuple"):])
		if err != nil || rest != "" || count != uint64(len(node.edges)) {
			break
		}
		if len(node.edges) == 0 {
			return "()"
		}
		parts := make([]string, len(node.edges))
		for i, edge := range node.edges {
			parts[i] = f.format(edge)
		}
		return "(" + strings.Join(parts, ", ") + ")"
	case strings.HasPrefix(label, "ArrayPattern"):
		lengthParam, rest, err := parseKeyPartString(label[len("ArrayPattern"):])
		if err != nil || rest != "" || len(node.edges) != 2 {
			break
		}
		return "[" + lengthParam + "]" + f.format(node.edges[1])
	case strings.HasPrefix(label, "Array"):
		length, rest, err := parseKeyUintString(label[len("Array"):])
		if err != nil || rest != "" || len(node.edges) != 1 {
			break
		}
		return fmt.Sprintf("[%d]%s", length, f.format(node.edges[0]))
	case strings.HasPrefix(label, "Struct"):
		return f.formatStruct(node, label[len("Struct"):])
	case strings.HasPrefix(label, "Enum"):
		return f.formatEnum(node, label[len("Enum"):])
	case strings.HasPrefix(label, "Ref"):
		mutable, rest, err := parseKeyBoolString(label[len("Ref"):])
		if err != nil || rest != "" || len(node.edges) != 1 {
			break
		}
		if mutable {
			return "&mut " + f.format(node.edges[0])
		}
		return "&" + f.format(node.edges[0])
	case strings.HasPrefix(label, "Projection"):
		_, rest, err := parseKeyPartString(label[len("Projection"):])
		if err != nil {
			break
		}
		name, rest, err := parseKeyPartString(rest)
		if err != nil || rest != "" {
			break
		}
		return "Self::" + name
	case strings.HasPrefix(label, "Function"):
		paramCount, rest, err := parseKeyUintString(label[len("Function"):])
		if err != nil || rest != "" || len(node.edges) == 0 || paramCount != uint64(len(node.edges)-1) {
			break
		}
		params := make([]string, int(paramCount))
		for i := range params {
			params[i] = f.format(node.edges[i])
		}
		resultEdge := node.edges[paramCount]
		if isTypeKeyNilNode(resultEdge) {
			return "(" + strings.Join(params, ", ") + ") -> unit"
		}
		result := f.format(resultEdge)
		return "(" + strings.Join(params, ", ") + ") -> " + result
	case strings.HasPrefix(label, "ConstArg"):
		if text, ok := f.formatConstArg(node, label[len("ConstArg"):]); ok {
			return text
		}
	}
	return label
}

func isTypeKeyNilNode(node *typeKeyNode) bool {
	return node != nil && node.label == "nil" && len(node.edges) == 0
}

func (f *typeKeyFormatter) formatNominal(node *typeKeyNode, rest string, variant bool) string {
	_, rest, err := parseKeyPartString(rest) // package path is rendered unqualified like types.Type.String
	if err != nil {
		return node.label
	}
	name, rest, err := parseKeyPartString(rest)
	if err != nil {
		return node.label
	}
	argCount, rest, err := parseKeyUintString(rest)
	if err != nil || rest != "" {
		return node.label
	}
	expectedEdges := uint64(len(node.edges))
	if variant {
		if len(node.edges) == 0 {
			return node.label
		}
		expectedEdges = uint64(len(node.edges) - 1)
	}
	if argCount != expectedEdges {
		return node.label
	}
	if argCount == 0 {
		return name
	}
	args := make([]string, int(argCount))
	for i := range args {
		args[i] = f.format(node.edges[i])
	}
	return name + "<" + strings.Join(args, ", ") + ">"
}

func (f *typeKeyFormatter) formatStruct(node *typeKeyNode, rest string) string {
	_, rest, err := parseKeyPartString(rest) // package path
	if err != nil {
		return node.label
	}
	fieldCount, rest, err := parseKeyUintString(rest)
	if err != nil || fieldCount != uint64(len(node.edges)) {
		return node.label
	}
	if fieldCount == 0 {
		return "struct {}"
	}
	var b strings.Builder
	b.WriteString("struct {")
	for i := 0; i < int(fieldCount); i++ {
		var name string
		name, rest, err = parseKeyPartString(rest)
		if err != nil {
			return node.label
		}
		if _, rest, err = parseKeyBoolString(rest); err != nil {
			return node.label
		}
		if _, rest, err = parseKeyBoolString(rest); err != nil {
			return node.label
		}
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(" ")
		b.WriteString(name)
		b.WriteString(": ")
		b.WriteString(f.format(node.edges[i]))
	}
	if rest != "" {
		return node.label
	}
	b.WriteString(" }")
	return b.String()
}

func (f *typeKeyFormatter) formatEnum(node *typeKeyNode, rest string) string {
	_, rest, err := parseKeyPartString(rest) // package path
	if err != nil {
		return node.label
	}
	if _, rest, err = parseKeyUintString(rest); err != nil { // tag bits
		return node.label
	}
	variantCount, rest, err := parseKeyUintString(rest)
	if err != nil || variantCount != uint64(len(node.edges)) {
		return node.label
	}
	if variantCount == 0 {
		return "enum {}"
	}
	var b strings.Builder
	b.WriteString("enum {")
	for i := 0; i < int(variantCount); i++ {
		var name string
		name, rest, err = parseKeyPartString(rest)
		if err != nil {
			return node.label
		}
		if _, rest, err = parseKeyUintString(rest); err != nil { // discriminant
			return node.label
		}
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(" ")
		b.WriteString(name)
		if node.edges[i] != nil && node.edges[i].label != "nil" {
			b.WriteString(": ")
			b.WriteString(f.format(node.edges[i]))
		}
	}
	if rest != "" {
		return node.label
	}
	b.WriteString(" }")
	return b.String()
}

func (f *typeKeyFormatter) formatConstArg(node *typeKeyNode, rest string) (string, bool) {
	if len(node.edges) != 1 {
		return "", false
	}
	kind, rest, err := parseKeyUintString(rest)
	if err != nil || rest == "" {
		return "", false
	}
	valueType := node.edges[0]
	switch rest[0] {
	case 'i':
		value, rest, err := parseKeyUintString(rest[1:])
		if err != nil || rest != "" {
			return "", false
		}
		if isTypeKeySignedInt(valueType) {
			return strconv.FormatInt(int64(value), 10), true
		}
		return strconv.FormatUint(value, 10), true
	case 'b':
		value, rest, err := parseKeyBoolString(rest[1:])
		if err != nil || rest != "" {
			return "", false
		}
		if value {
			return "true", true
		}
		return "false", true
	case 'f':
		bits, rest, err := parseKeyUintString(rest[1:])
		if err != nil || rest != "" {
			return "", false
		}
		return fmt.Sprintf("%g", math.Float64frombits(bits)), true
	case 's':
		value, rest, err := parseKeyPartString(rest[1:])
		if err != nil || rest != "" {
			return "", false
		}
		return fmt.Sprintf("%q", value), true
	case 'x':
		value, rest, err := parseKeyUintString(rest[1:])
		if err != nil {
			return "", false
		}
		if _, rest, err = parseKeyBoolString(rest); err != nil {
			return "", false
		}
		if _, rest, err = parseKeyUintString(rest); err != nil {
			return "", false
		}
		if _, rest, err = parseKeyPartString(rest); err != nil || rest != "" {
			return "", false
		}
		if isTypeKeySignedInt(valueType) {
			return strconv.FormatInt(int64(value), 10), true
		}
		return strconv.FormatUint(value, 10), true
	default:
		_ = kind
		return "", false
	}
}

func isTypeKeySignedInt(node *typeKeyNode) bool {
	if node == nil || !strings.HasPrefix(node.label, "int:") {
		return false
	}
	_, rest, err := parseKeyUintString(node.label[len("int:"):])
	if err != nil {
		return false
	}
	signed, _, err := parseKeyBoolString(rest)
	return err == nil && signed
}

func formatTraitTypeArgs(raw string) string {
	if raw == "" {
		return ""
	}
	parser := &typeKeyParser{src: raw}
	nodes, err := parser.parseTypeList()
	if err != nil {
		return "<invalid type key>"
	}
	parts := make([]string, len(nodes))
	for i, node := range nodes {
		parts[i] = newTypeKeyFormatter().format(node)
	}
	return strings.Join(parts, ", ")
}
