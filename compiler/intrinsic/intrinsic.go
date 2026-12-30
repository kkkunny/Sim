// Package intrinsic 集中声明编译器内建标准库函数的名称与固定签名。
package intrinsic

// Prefix 是标准库源码中引用内建函数的保留前缀。
const Prefix = "__sim_"

// 内建函数名（去掉 __sim_ 前缀后的规范名）。
const (
	StrLen           = "str_len"
	StrClone         = "str_clone"
	StrConcat        = "str_concat"
	StrCmp           = "str_cmp"
	StrByte          = "str_byte"
	ByteToStr        = "byte_to_str"
	I64ToStr         = "i64_to_str"
	U64ToStr         = "u64_to_str"
	F64ToStr         = "f64_to_str"
	ArrayClone       = "array_clone"
	OptionTake       = "option_take"
	ArrayWrapOptions = "array_wrap_options"
)

// TypeKind 描述内建固定签名中的参数或结果类型。
type TypeKind uint8

const (
	StrRef TypeKind = iota + 1
	Str
	Usize
	I32
	U8
	I64
	U64
	F64
)

// Signature 是固定签名内建函数的参数与结果类型。
type Signature struct {
	Params []TypeKind
	Result TypeKind
}

var signatures = map[string]Signature{
	StrLen:    {Params: []TypeKind{StrRef}, Result: Usize},
	StrClone:  {Params: []TypeKind{StrRef}, Result: Str},
	StrConcat: {Params: []TypeKind{StrRef, StrRef}, Result: Str},
	StrCmp:    {Params: []TypeKind{StrRef, StrRef}, Result: I32},
	StrByte:   {Params: []TypeKind{StrRef, Usize}, Result: U8},
	ByteToStr: {Params: []TypeKind{U8}, Result: Str},
	I64ToStr:  {Params: []TypeKind{I64}, Result: Str},
	U64ToStr:  {Params: []TypeKind{U64}, Result: Str},
	F64ToStr:  {Params: []TypeKind{F64}, Result: Str},
}

// Lookup 返回规范名对应的固定签名；动态签名或未知名字返回 false。
func Lookup(name string) (Signature, bool) {
	sig, ok := signatures[name]
	return sig, ok
}
