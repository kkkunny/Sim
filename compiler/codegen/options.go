package codegen

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/abi"
	"github.com/kkkunny/Sim/compiler/runtime"
)

// Options 是代码生成阶段的目标相关配置。
type Options struct {
	ABI     abi.Kind
	Runtime runtime.Support
}

func DefaultOptions() Options {
	return Options{ABI: abi.SysVAMD64, Runtime: runtime.Default()}
}

func (o Options) normalized() (Options, error) {
	if o.ABI == "" {
		o.ABI = abi.SysVAMD64
	}
	if o.ABI != abi.SysVAMD64 {
		return Options{}, fmt.Errorf("unsupported ABI policy %q", o.ABI)
	}
	o.Runtime = runtime.Normalize(o.Runtime)
	return o, nil
}
