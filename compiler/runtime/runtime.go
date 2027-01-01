// Package runtime 集中声明代码生成所需的外部运行时支持函数。
package runtime

import (
	"fmt"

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
	err      error
}

func NewCache(support Support, ctx *llvm.Context, module *ir.Module) *Cache {
	return &Cache{support: Normalize(support), ctx: ctx, module: module}
}

// Err 返回通过兼容入口 Alloc/Free 调用时记录的首个声明冲突错误。
func (c *Cache) Err() error { return c.err }

// Declare 返回 name 对应的外部声明：若 module 中已有同名函数，仅在签名完全一致时复用，
// 否则返回确定性冲突错误，避免静默生成重名 free.1 或绑定到错误签名。
func (c *Cache) Declare(name string, ret llvm.AnyType, params []llvm.AnyType, vararg bool) (ir.Function, error) {
	if name == "" {
		return ir.Function{}, fmt.Errorf("runtime helper has an empty symbol name")
	}
	fnType := c.ctx.Fn(ret, params, vararg)
	if existing, ok := c.module.GetFunction(name); ok {
		if !existing.Signature().Equal(fnType) {
			return ir.Function{}, fmt.Errorf(
				"runtime symbol %s conflicts with existing declaration: have %s, want %s",
				name, existing.Signature(), fnType,
			)
		}
		return existing, nil
	}
	fn := c.module.NewFunction(name, fnType)
	fn.SetLinkage(llvm.LinkageExternal)
	return fn, nil
}

// AllocChecked 返回 void *(i64) 的堆分配声明（默认 malloc）。
func (c *Cache) AllocChecked() (ir.Function, error) {
	if c.hasAlloc {
		return c.alloc, nil
	}
	fn, err := c.Declare(c.support.AllocSymbol, c.ctx.Ptr(0), []llvm.AnyType{c.ctx.Int(64)}, false)
	if err != nil {
		return ir.Function{}, err
	}
	c.alloc = fn
	c.hasAlloc = true
	return fn, nil
}

// Alloc 返回 void *(i64) 的堆分配声明（默认 malloc）。
// 声明冲突时返回零函数并记录错误，调用方应使用 AllocChecked 获取错误。
func (c *Cache) Alloc() ir.Function {
	fn, err := c.AllocChecked()
	if err != nil {
		if c.err == nil {
			c.err = err
		}
		return ir.Function{}
	}
	return fn
}

// FreeChecked 返回 void (void *) 的释放声明（默认 free）。
func (c *Cache) FreeChecked() (ir.Function, error) {
	if c.hasFree {
		return c.free, nil
	}
	fn, err := c.Declare(c.support.FreeSymbol, c.ctx.Void(), []llvm.AnyType{c.ctx.Ptr(0)}, false)
	if err != nil {
		return ir.Function{}, err
	}
	c.free = fn
	c.hasFree = true
	return fn, nil
}

// Free 返回 void (void *) 的释放声明（默认 free）。
// 声明冲突时返回零函数并记录错误，调用方应使用 FreeChecked 获取错误。
func (c *Cache) Free() ir.Function {
	fn, err := c.FreeChecked()
	if err != nil {
		if c.err == nil {
			c.err = err
		}
		return ir.Function{}
	}
	return fn
}
