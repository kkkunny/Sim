# 编译期求值（const）、泛型与类型体操

本文件定义 D5、D10、D14、D18 的编译期模型。核心思想：**类型是编译期一等值**，
"泛型"与"类型体操"都是同一套纯编译期求值器上的普通计算，没有第二套元语言、没有宏、
没有代码生成。

`const` 是唯一的编译期关键字，覆盖：编译期常量声明、编译期值泛型参数、强制编译期求值
表达式、编译期分支。

## 1. 编译期值

可在编译期求值的值（**编译期已知值**）：

- 字面量；`const` 声明的值；类型参数 `T`；`const` 泛型参数 `N`；
- 由上述值通过纯运算/控制流/内建操作得到的值；
- 在编译期上下文中调用纯函数得到的值。

编译期专用类型（只在编译期存在，不能出现在运行期值的位置）：

| 类型 | 含义 |
| --- | --- |
| `type` | 单个类型值，例如 `i32`、`Point`、`Option<i32>` |
| `TypeSet` | 类型集合，由 `|` / `&` 运算产生（D18） |
| `Seq<T>` | 编译期序列（长度由值决定）；支持内建索引 `s[i]` 与 `for` 遍历，仅编译期存在 |

示例：

```sim
const N: usize = 4
const T: type = i32
type Arr = [N]T
```

- `const NAME: T = Expr;` 在编译期求值，运行期直接内联其值；求值失败是编译错误。
  `const` 声明只出现在顶层与 trait/impl 项中；`const` 初始化本身就是编译期上下文，
  不需要再写 `const` 前缀。
- `type Name = TypeExpr` 的右侧可以是类型或 `const` 表达式求值出的类型值。
- 在**表达式位置**引用类型值的方式：简单类型名直接写（`i32`、`Point`）；带泛型实参的类型
  用 turbofish（`Buffer::<2>`、`Result::<i32, str>`）。类型值与 `TypeSet` 只在编译期
  存在，不能作为运行期值的类型或参数。

## 2. `const` 表达式与编译期分支

- `const Expr`：强制在编译期求值 `Expr`，要求 `Expr` 只依赖编译期已知值。`const` 是
  一元前缀表达式，优先级与 `!`/`-` 相同：`const A + B` 等价于 `(const A) + B`，整段
  表达式需要括号或 `const` 声明。
- 函数体内的编译期常量可以直接内联：`let n: usize = const size_of(Point);`；或者放在
  编译期函数中用 `let` 绑定（编译期求值时其中的 `let` 值也是编译期值）。
- **编译期分支**：`if const cond { A } else { B }`（条件是 `const` 表达式且结果为 `bool`）
  为编译期分支：未选分支在编译期删除，**不参与类型检查**，两分支不要求类型一致。
  这是条件编译/特化的唯一形式。
- 普通 `if`（即使条件是常量或 `const` 绑定的变量）仍按运行期分支处理，两分支必须类型
  一致；常量折叠只是优化。需要组合条件时用括号写成 `if const (A && B)`（`const` 是
  一元前缀，`if const A && B` 解析为 `(const A) && B`，不是编译期分支）。
- 需要参数化的条件类型时，用 `const` 泛型参数承载编译期布尔/整数值（见第 3 节）。

```sim
// 条件类型：取决于 const 泛型参数
fn choose<const COND: bool>() -> type {
    return if const COND { i32 } else { i64 }
}

type A = const choose::<true>()    // A = i32
```

## 3. 泛型（D10）

语法（与 [grammar.md](./grammar.md) 一致）：

- 类型参数：`<T: Bounds>`；编译期值参数：`<const N: Type>`。
- 函数、struct、enum、trait、impl 都可以带类型参数列表。
- 约束 `Bounds`：`Trait1 & Trait2 & ...`（`&` 是约束组合，D18）；约束是编译期谓词，
  实参类型必须实现所列全部 trait，否则编译错误。
- 类型位置直接写实例化 `Vec<i32>`、`Result<i32, str>`、`Buffer<8>`。
- 表达式位置的显式实参用 turbofish：`f::<i32>(x)`、`f::<true>()`、`make_buf::<8>()`；
  通常可由实参和约束推导而省略。
- 同一泛型不同实参组合**单态化**为独立实例；无运行时类型信息、无动态分发。
- 泛型约束不满足、实参数目/种类不匹配都是编译错误，诊断必须指出失败的约束。

```sim
fn identity<T>(x: T) -> T { return x }

fn max<T: Ord & Copy>(a: T, b: T) -> T {
    return if a > b { a } else { b }
}

type Buffer<const N: usize> struct {
    pub data: [N]u8,
}

let b: Buffer<2> = Buffer { data: [0, 0] }
```

- 引用类型可以作为泛型**函数参数**的实参（如 `fn f<T: Show>(x: &T)`），但实例化后不得
  把引用放进 struct/enum 字段/元素等存储位置（E2；`Option<&T>`、`Vec<&T>` 非法）。
- 约束不允许递归类型级求解；trait 求解只看显式 `impl` 与约束传播。

## 4. 编译期求值子集（纯度与终止性，D5）

在编译期求值（`const` 表达式、`const` 初始化、`const` 泛型实参、类型别名右侧、
`if const` 条件及其求值过程）期间：

**允许**：字面量与常量运算、控制流、构造元组/数组/struct/enum 值、调用本语言函数
（在其参数均为编译期已知值时）、`std::meta` 内建操作、类型别名与类型构造。

**禁止**（编译错误）：

1. 调用 `@import` 外部函数、IO、分配（任何需要 allocator/arena 的操作）；
2. 依赖运行期值（函数运行期参数、运行期局部变量）；
3. `panic`（编译期即报错）、任何 trap；
4. **递归调用**：编译期求值调用图（直接或间接）必须无环；编译器必须静态拒绝递归的
   编译期调用或对求值深度设硬上限并报错。
5. 生成源码/宏展开（语言不提供源码级元编程，只能产生类型值与常量值）。

编译器对编译期求值失败必须给出源码位置与失败原因；求值结果不得依赖未指定的求值顺序
（规范要求编译期求值完全确定，无随机、无地址依赖）。

## 5. 类型体操（D14）

"TS 类型体操"在本语言中的形态是 **编译期（`const`）纯函数对类型值（`type`/`TypeSet`）
的运算**，不是独立的类型级语言。`std::meta` 声明以下内建函数（编译器实现，只能用于
编译期求值）：

```sim
// 内省
fn name_of(T: type) -> str
fn size_of(T: type) -> usize
fn align_of(T: type) -> usize
fn fields_of(T: type) -> Seq<(str, type)>        // struct 字段名与类型（按声明顺序）
fn variants_of(T: type) -> Seq<(str, type)>      // enum 变体名与负载类型（单元变体负载为 ()）
fn has_trait(T: type, Tr: type) -> bool          // T 是否实现了 trait Tr

// 类型集合
fn members_of(S: TypeSet) -> Seq<type>

// 类型构造（映射类型）
fn struct_of<const N: usize>(fields: [N](str, type)) -> type
fn enum_of<const N: usize>(variants: [N](str, type)) -> type
```

- 函数/类型表达式若包含 `type`、`TypeSet` 或 `Seq<T>`，只能在编译期上下文（`const`
  表达式、`const` 初始化、类型别名右侧、`if const` 条件）中使用；拿它做运行期值的类型
  是编译错误。

特性与边界（对应 TS 概念）：

| TS 思想 | Sim 对应 | 说明 |
| --- | --- | --- |
| 类型即值 | `type` / `const T: type` | 类型可存入 `const`、作函数参数/返回值（编译期） |
| 条件类型 `T extends U ? X : Y` | `if const cond` + `has_trait`/内省谓词 | 未选分支不参与类型检查 |
| 联合 `A \| B` | `TypeSet` 的 `\|` 运算 | 仅编译期值，不产生运行期类型（D18） |
| 交叉 `A & B` | `TypeSet` 交集 / `Bounds` 中的 `&` | 不产生运行期值类型 |
| `keyof T` | `fields_of(T)` / `variants_of(T)`（返回 `Seq`） | 编译期序列，可索引与遍历 |
| 映射类型 `{[K in keyof T]: ...}` | 编译期函数遍历 `fields_of` 并调用 `struct_of`/`enum_of` | 通过普通 `for`/函数组合实现 |
| 类型推导 `infer` | 泛型实参推导（按实参类型与约束） | 不引入 `infer` 语法 |
| 索引访问类型 `T[K]` | 内省 + 编译期元组/数组索引 | 无专门类型语法 |
| 结构类型/结构化等价 | **不支持**（名义为主） | 同名同声明才等价（见 types.md 第 4 节） |
| 模板字面量类型/声明合并/递归类型级程序 | **不支持** | 保证类型检查与编译期求值可判定 |

限制（与 D14 一致）：

- 禁止编译期递归（第 4 节第 4 条），因此类型体操不是图灵完备的；编译器必须拒绝无法
  在有限步内归约的编译期计算。
- `struct_of`/`enum_of` 生成的是名义类型：按（字段/变体列表内容 + 生成位置）标识，两次
  相同调用是否等价由编译器按调用点的规范化结果判定（相同输入在**同一**编译期实例中
  产生同一类型；不同调用点不保证相同，除非经具名别名绑定）。
- 类型级计算不得影响运行期行为（不生成函数、不生成代码），只产生类型与常量。
- `std::meta` 内建只读；不能修改已有类型或 trait 实现。
