package lex

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

func parseIntegerLiteral(text string) (uint64, bool) {
	base := 10
	digits := text
	if len(text) >= 2 && text[0] == '0' {
		switch text[1] {
		case 'x', 'X':
			base = 16
			digits = text[2:]
		case 'b', 'B':
			base = 2
			digits = text[2:]
		case 'o', 'O':
			base = 8
			digits = text[2:]
		}
	}
	cleaned := make([]byte, 0, len(digits))
	for i := 0; i < len(digits); i++ {
		if digits[i] != '_' {
			cleaned = append(cleaned, digits[i])
		}
	}
	value, err := strconv.ParseUint(string(cleaned), base, 64)
	if err != nil {
		return 0, false
	}
	return value, true
}

func parseFloatLiteral(text string) (float64, bool, float32, bool) {
	cleaned := strings.ReplaceAll(text, "_", "")
	v64, err64 := strconv.ParseFloat(cleaned, 64)
	v32, err32 := strconv.ParseFloat(cleaned, 32)
	return v64, err64 == nil, float32(v32), err32 == nil
}

// escapeError 的 offset 与 length 相对 token 起始（含开头引号）
type escapeError struct {
	offset int
	length int
}

func decodeCharLiteral(raw string) (rune, bool, *escapeError) {
	if len(raw) < 2 || raw[0] != '\'' || raw[len(raw)-1] != '\'' {
		return 0, false, nil
	}
	decoded, escErr := decodeEscapedContent(raw[1 : len(raw)-1])
	if escErr != nil {
		escErr.offset++
		return 0, false, escErr
	}
	if !utf8.ValidString(decoded) {
		return 0, false, nil
	}
	runes := []rune(decoded)
	if len(runes) != 1 {
		return 0, false, nil
	}
	return runes[0], true, nil
}

func decodeStringLiteral(raw string) (string, *escapeError) {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return "", nil
	}
	decoded, escErr := decodeEscapedContent(raw[1 : len(raw)-1])
	if escErr != nil {
		escErr.offset++
		return "", escErr
	}
	return decoded, nil
}

func hexDigitValue(c byte) (int, bool) {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0'), true
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10, true
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10, true
	default:
		return 0, false
	}
}

func decodeEscapedContent(content string) (string, *escapeError) {
	var b strings.Builder
	for i := 0; i < len(content); {
		if content[i] != '\\' {
			r, size := utf8.DecodeRuneInString(content[i:])
			if r == utf8.RuneError && size == 1 {
				return "", &escapeError{offset: i, length: 1}
			}
			b.WriteString(content[i : i+size])
			i += size
			continue
		}
		start := i
		i++
		if i >= len(content) {
			return "", &escapeError{offset: start, length: 1}
		}
		esc := content[i]
		i++
		switch esc {
		case '0':
			b.WriteByte(0)
		case 't':
			b.WriteByte('\t')
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case '\\':
			b.WriteByte('\\')
		case '"':
			b.WriteByte('"')
		case '\'':
			b.WriteByte('\'')
		case 'e':
			b.WriteByte(0x1b)
		case 'x':
			if i+2 > len(content) {
				return "", &escapeError{offset: start, length: len(content) - start}
			}
			hi, ok1 := hexDigitValue(content[i])
			lo, ok2 := hexDigitValue(content[i+1])
			if !ok1 || !ok2 {
				return "", &escapeError{offset: start, length: 4}
			}
			i += 2
			val := hi*16 + lo
			if val >= 0x80 {
				return "", &escapeError{offset: start, length: 4}
			}
			b.WriteByte(byte(val))
		case 'u':
			if i >= len(content) || content[i] != '{' {
				length := len(content) - start
				if length > 2 {
					length = 2
				}
				return "", &escapeError{offset: start, length: length}
			}
			i++
			val := 0
			digits := 0
			valid := true
			for i < len(content) && content[i] != '}' {
				d, ok := hexDigitValue(content[i])
				if !ok {
					valid = false
					break
				}
				digits++
				if digits > 6 {
					valid = false
					break
				}
				val = val*16 + d
				i++
			}
			if !valid || i >= len(content) || content[i] != '}' || digits == 0 {
				return "", &escapeError{offset: start, length: len(content) - start}
			}
			i++
			if val > 0x10FFFF || (val >= 0xD800 && val <= 0xDFFF) {
				return "", &escapeError{offset: start, length: i - start}
			}
			b.WriteRune(rune(val))
		default:
			return "", &escapeError{offset: start, length: 2}
		}
	}
	return b.String(), nil
}
