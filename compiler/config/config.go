package config

const SourceCodeFileExtName = ".sim"

// Options 是单个编译会话的配置
type Options struct {
	// ProjectRoot 是主包所在目录，包路径相对它解析
	ProjectRoot string
}
