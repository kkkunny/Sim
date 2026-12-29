// Package runtime 集中声明代码生成所需的外部运行时支持函数。
package runtime

import (
	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
)

// Support 描述运行时分配/释放函数在目标平台的符号名。
type Support struct {
	AllocSymbol string
	FreeSymbol  string
}

func Default() Support {
	return Support{AllocSymbol: "malloc", FreeSymbol: "free"}
}

func Normalize(s Support) Support {
	if s.AllocSymbol == "" {
		s.AllocSymbol = "malloc"
	}
	if s.FreeSymbol == "" {
		s.FreeSymbol = "free"
	}
	return s
}

// Cache 在单个 LLVM module 中按需声明外部运行时符号。
type Cache struct {
	support  Support
	ctx      *llvm.Context
	module   *ir.Module
	alloc    ir.Function
	hasAlloc bool
	free     ir.Function
	hasFree  bool
}

func NewCache(support Support, ctx *llvm.Context, module *ir.Module) *Cache {
	return &Cache{support: Normalize(support), ctx: ctx, module: module}
}

// Alloc 返回 void *(i64) 的堆分配声明（默认 malloc）。
func (c *Cache) Alloc() ir.Function {
	if !c.hasAlloc {
		fnType := c.ctx.Fn(c.ctx.Ptr(0), []llvm.AnyType{c.ctx.Int(64)}, false)
		fn := c.module.NewFunction(c.support.AllocSymbol, fnType)
		fn.SetLinkage(llvm.LinkageExternal)
		c.alloc = fn
		c.hasAlloc = true
	}
	return c.alloc
}

// Free 返回 void (void *) 的释放声明（默认 free）。
func (c *Cache) Free() ir.Function {
	if !c.hasFree {
		fnType := c.ctx.Fn(c.ctx.Void(), []llvm.AnyType{c.ctx.Ptr(0)}, false)
		fn := c.module.NewFunction(c.support.FreeSymbol, fnType)
		fn.SetLinkage(llvm.LinkageExternal)
		c.free = fn
		c.hasFree = true
	}
	return c.free
}
