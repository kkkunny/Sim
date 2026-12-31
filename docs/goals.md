# 设计原则与已定决策

## 1. 定位

Sim 是一门**简洁、强类型的编译型语言**，五条要求的优先级如下（高 → 低）：

1. 语法简洁高效、少语法糖；
2. 高安全性、低运行时、方便 AI 编写（编译器能检测大量问题，减少运行期异常）；
3. 吸收 Rust 的所有权、可变性、万物皆 trait；
4. 吸收 Zig 的显式分配与编译期运行（**不是**运行时 GC）；
5. 语法习惯尽量通用（C 系）——**这一条为前四条让步**。

一句话概括：C/Go 式骨架 + 显式关键字（一类形式一个含义），Rust 式所有权与 trait 抽象，
Zig 式显式分配与编译期求值，TS 式类型级计算——但没有任何运行时 GC、异常、RTTI、宏、
虚表或隐式分配。

## 2. 核心原则

- **单一抽象机制**：抽象与扩展主要通过 trait 表达（运算符、迭代、析构、转换、标记）；
  允许固有方法与关联函数，但不设继承、宏、`dyn` 或第二套元语言。
- **一个形式一个含义**：每段语法只有一个解析方式和一种语义；不靠任意上下文消歧
  （例如模式中的变体必须写全路径，类型集合 `|` 只用于编译期）。类型实参中
  `TypeArg = Type | Expr` 的局部语法歧义采用有界、确定性的候选解析（见
  [grammar.md](./grammar.md) 第 2 节），不引入用户可观察的上下文规则。
- **编译期可判定**：所有权、借用、逃逸、穷尽性、零值可用性、trait 实现唯一性、编译期
  求值（`const`）终止性都在编译期检查；纯语言部分不存在未定义行为（UB）。
- **无隐藏行为**：无隐式数值转换、无隐式分配、无隐式全局可变状态（可变全局变量只能
  通过顶层 `let mut` 显式声明）、无异常展开；隐式转换仅限 [types.md](./types.md) 的白名单。
- **少糖不等于少关键字**：显式关键字让源码局部可判定；糖指"同一语法有多种展开方式"，
  规范中避免同义重复写法。
- **分隔符不承载语义**：换行与 `;` 等价；块作为表达式时值由尾表达式决定，与是否写 `;` 无关；函数返回值必须显式 `return`。

## 3. 已定决策

| 编号 | 决策 | 落点 |
| --- | --- | --- |
| D1 | 规范优先；只定义语言层，后端与实现另排 | 本目录 |
| D2 | 所有权 + 编译期插入释放，无运行时 GC；allocator/arena 是显式值 | [ownership.md](./ownership.md) |
| D3 | trait 是主要抽象机制，支持固有方法与关联函数；仅静态分发（单态化），无 `dyn`/虚表/继承/宏 | [traits.md](./traits.md) |
| D4 | 词法作用域所有权；明确 move/copy；引用不得逃逸；无 lifetime 语法 | [ownership.md](./ownership.md) |
| D5 | 纯编译期（`const`）求值子集；类型是编译期一等值；约束是编译期谓词；无宏/IO/源码生成 | [compile-time.md](./compile-time.md) |
| D6 | 错误载体来自库（`Result::<T,E>` 是 enum，传播由 trait 支撑），强制性来自编译器（`@must_use` 属性）；无异常/unwind/RTTI；`panic` 可编译期禁用 | [errors.md](./errors.md) |
| D7 | 显式关键字换确定性文法 | [lexical.md](./lexical.md) / [grammar.md](./grammar.md) |
| D8 | `enum` 是唯一运行时和类型：单元变体=枚举，带负载变体=联合/ADT；`match` 表达式且强制穷尽 | [types.md](./types.md) |
| D9 | `trait` + `impl Trait for Type` 与 `impl Type` 固有实现；允许固有方法和关联函数；孤儿规则 + 全局唯一性检查 | [traits.md](./traits.md) |
| D10 | 泛型用独立语法 `<T: Trait>`，编译期值参数用 `<const N: T>`；仅语法层分开，求值器统一 | [compile-time.md](./compile-time.md) |
| D11 | `?` 后缀传播；删除三元 `?:`；`panic` 库函数且可用 `--no-panic` 禁用 | [errors.md](./errors.md) |
| D12 | 编译期保证集（见 guarantees.md）；**允许**变量遮蔽与隐式零值；无隐式全局可变状态（全局变量只能显式顶层 `let` / `let mut` 声明） | [guarantees.md](./guarantees.md) / [ownership.md](./ownership.md) |
| D13 | 容器拥有所有权；迭代器产出值或句柄/索引；`str` 拥有 UTF-8；arena 句柄；`for ... in` 单态化 | [stdlib.md](./stdlib.md) |
| D14 | TS 类型体操 = 编译期（`const`）纯函数对类型值运算（内省、条件类型、映射构造）；名义为主；禁止图灵完备递归 | [compile-time.md](./compile-time.md) |
| D15 | （已并入 D8：枚举/和类型统一用 `enum`，Rust 式声明） | [types.md](./types.md) |
| D16 | 轻量隐式转换白名单：自动解引用、字面量适配、`&mut`→`&`、和类型注入、泛型推导；数值转换仍需 `as` | [types.md](./types.md) |
| D17 | 除引用/借用类型与 arena 句柄外全部有编译期零值；"可能没有"用 `Option::<T>` + 强制解包 | [types.md](./types.md) |
| D18 | 只有 `enum` 声明运行时值类型；`\|`/`&` 只作编译期类型集合与 trait 约束，不产生值类型 | [types.md](./types.md) / [compile-time.md](./compile-time.md) |
| D19 | 关键字表与语法细节（所有命名类型统一用 `type` 定义：struct/enum/名义包装/别名；变体仅单元与带负载 `V: T`；块/`if`/`match`/`for` 表达式；注释/字面量补齐；右结合赋值；属性 `@import`/`@export`/`@repr(c)`/`@opaque`/`@must_use`） | [lexical.md](./lexical.md) / [grammar.md](./grammar.md) |
| D20 | 标准库最小集与 trait 清单；无 RTTI/反射/异常/全局可变状态/隐式分配 | [stdlib.md](./stdlib.md) |
| D21 | 规范文档结构（即本目录） | 本目录 |
