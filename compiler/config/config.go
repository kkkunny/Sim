package config

import "fmt"

const SourceCodeFileExtName = ".sim"

// OptLevel 是代码生成优化级别；零值使用目标默认优化级别（-O2）。
type OptLevel uint8

const (
	OptDefault    OptLevel = iota // -O2（默认）
	OptNone                       // -O0
	OptLess                       // -O1
	OptAggressive                 // -O3
)

func (o OptLevel) String() string {
	switch o {
	case OptNone:
		return "0"
	case OptLess:
		return "1"
	case OptAggressive:
		return "3"
	default:
		return "2"
	}
}

func ParseOptLevel(value string) (OptLevel, error) {
	switch value {
	case "0":
		return OptNone, nil
	case "1":
		return OptLess, nil
	case "2":
		return OptDefault, nil
	case "3":
		return OptAggressive, nil
	default:
		return OptDefault, fmt.Errorf("unknown optimization level %q (expected 0, 1, 2 or 3)", value)
	}
}

// Target 描述后端目标；空字段表示宿主默认值。
type Target struct {
	Triple   string
	CPU      string
	Features string
	OptLevel OptLevel
}

// Options 是单个编译会话的配置，由 CLI 构造并贯通 driver/分析/lowering/后端。
type Options struct {
	// ProjectRoot 是主包所在目录，包路径相对它解析
	ProjectRoot string
	Target      Target
}
