# 标准库最小集（D13、D20）

标准库本身用本语言编写（少数内建由编译器实现并声明在 `std` 中），同样受全部规范约束。
最小的内建类型/操作之外的**所有扩展能力都由 trait 提供**；本文件规定语言落地所需的最小
类型与 trait 清单，完整 API 属于标准库实现阶段。

## 1. 模块与 prelude

- `std::prelude` 自动导入（见 [grammar.md](./grammar.md) 第 5 节）。
- 标准库模块划分（最小）：
  - `std::prelude`：`Option`、`Result`、常用 trait、`panic`、基础类型相关 trait 实现；
  - `std::meta`：类型体操内建（见 [compile-time.md](./compile-time.md) 第 5 节）；
  - `std::io`：`print(s: str)`、`println(s: str)` 等最小输出（实现可通过 `@import` 绑定外部函数）。
- 其他 I/O、文件、网络、集合扩展不属于最小集；它们必须遵守本规范的约束（显式分配、无隐式
  转换、引用不逃逸、错误用 `Result`）。

## 2. 核心类型

```sim
@must_use
type Option<T> enum {
    None,
    Some: T,
}

@must_use
type Result<T, E> enum {
    Ok: T,
    Err: E,
}

type Ordering enum { Less, Equal, Greater }
```

- `Option::<T>` 零值 `None`；`Result::<T,E>` 零值 `Ok(T 零值)`；`Ordering` 零值 `Less`。
- `Option::<T>` / `Result::<T,E>` 标注 `@must_use`（见 [errors.md](./errors.md)）。
- `str`：拥有 UTF-8 的值类型，零值 `""`；基本操作（长度等）由标准库 trait/方法提供，
  语言不内建 `str` 索引或拼接语法。
- `[N]T`、`(T, U)`、`()` 是语言内建类型；数组/元组索引是语言内建表达式。
- **Arena**：最小标准分配设施（见 [ownership.md](./ownership.md) 第 6 节）：

```sim
type Arena<T> struct { ... }      // 拥有存储；零值 = 空 arena
type Handle<T> struct { ... }     // 不透明句柄；Copy；无零值
```

- `Arena::<T>` 的配套操作由标准库以固有实现（如 `impl<T> Arena::<T> { ... }`）提供（允许
  固有方法与关联函数），最小契约：
  - `new(cap: usize) -> Arena::<T>`（显式容量）
  - `alloc(self: &mut Self, value: T) -> Handle::<T>`
  - `try_alloc(self: &mut Self, value: T) -> Option::<Handle::<T>>`
  - `with(self: &Self, h: &Handle::<T>, f: (&T) -> R) -> R`
  - `with_mut(self: &mut Self, h: &Handle::<T>, f: (&mut T) -> R) -> R`
  - `clear(self: &mut Self)`
- 句柄与引用规则见 [ownership.md](./ownership.md) 第 6 节：句柄可自由复制/存储/
  传递，无零值；访问经 arena 借用；回调返回所有权值；失效/跨 arena 句柄确定性 trap。

- 拥有所有权的容器：本版最小集以 `Arena::<T>` 作为拥有型容器（显式容量、句柄访问、
  统一释放）。`Vec::<T>`、`Map::<K,V>` 作为后续标准库扩展，必须遵守同一契约：
  拥有存储、分配来源显式、元素访问通过作用域回调或值返回、引用不逃逸。
- 迭代器产出**值或句柄/索引**，不得产出引用（E2 禁止引用出现在
  `Option::<Item>` 等 enum 负载中）。

## 3. 核心 trait 清单

所有 trait 由标准库声明；内建类型（整数/浮点/`bool`/`str`/数组/元组等）在标准库中实现
对应 trait；用户类型可显式实现。**编译器只特殊识别 `Copy`、`Drop`、`Try`**
（[traits.md](./traits.md) 第 5 节、[errors.md](./errors.md) 第 5 节）。

| trait | 定义要点 | 说明 |
| --- | --- | --- |
| `Copy` | marker | 按位复制（编译器检查结构） |
| `Drop` | `fn drop(self: &mut Self)` | 作用域结束自动调用 |
| `Clone` | `fn clone(self: &Self) -> Self` | 显式复制（`str` 等 Move 类型） |
| `PartialEq` | `fn eq(self: &Self, rhs: &Self) -> bool` | `==` / `!=` |
| `Eq` | marker（父 `PartialEq`） | 等价关系 |
| `PartialOrd` | `fn partial_cmp(self: &Self, rhs: &Self) -> Option::<Ordering>` | `<` 等 |
| `Ord` | `fn cmp(self: &Self, rhs: &Self) -> Ordering` | 全序，父 `PartialOrd & Eq` |
| `Show` | `fn show(self: &Self) -> str` | 面向用户的文本表示 |
| `Debug` | `fn debug(self: &Self) -> str` | 调试表示 |
| `From<T>` | `fn from(x: T) -> Self` | 转换；`?` 的错误转换依赖它 |
| `Into<T>` | `fn into(self: Self) -> T` | 由 `From` 的 blanket impl 提供 |
| `Try` | `type Output; type Residual; fn branch(self: Self) -> Result::<Self::Output, Self::Residual>; fn from_residual(residual: Self::Residual) -> Self` | `?` 协议；`Result`/`Option` 内建实现，用户类型可自定义实现 |
| `Add` `Sub` `Mul` `Div` `Rem` | 二元算术（见 traits.md 第 6 节） | 内建数值类型实现 |
| `Neg` `Not` | 一元算术/逻辑 | 内建数值/`bool` 实现 |
| `BitAnd` `BitOr` `BitXor` `Shl` `Shr` | 位运算 | 内建整数实现 |
| `Index` | `type Output; fn index(self: &Self, i: usize) -> Self::Output` | 用户类型索引（返回值为原则） |
| `Iterator` | `type Item; fn next(self: &mut Self) -> Option::<Self::Item>` | 迭代器 |
| `IntoIterator` | `type Iter: Iterator; fn into_iter(self: Self) -> Self::Iter` | `for ... in` 协议 |

- `for x in e` 的语义：`let it = IntoIterator::into_iter(e);` 循环调用
  `Iterator::next(&mut it)`，`Option::Some(x)` 时执行循环体（`x` 默认不可变，
  `for mut x` 可变），`Option::None` 结束。该 `for` 表达式的结果类型为 `unit`（只允许
  `break;`）。数组 `[N]T` 实现 `IntoIterator` 时按值产出元素（`T` 被移动/复制）；不存在
  借出引用元素的迭代器。
- 基础类型的 `Copy`/比较/算术/`Show` 等实现由标准库提供，行为与 [types.md](./types.md)、
  [guarantees.md](./guarantees.md) 一致。
- 用户不得为内建类型实现/覆盖标准库 trait（孤儿规则与唯一性约束下，内建类型的实现由
  `std` 独占）。

## 4. 标准库约束

- 标准库不得提供隐式分配、全局可变状态（不得声明顶层 `let mut`）、RTTI、反射
  （`std::meta` 只在编译期）、异常。
- 标准库函数失败时返回 `Option`/`Result`；提供无检查变体时必须显式命名并文档化 trap
  条件。
- 标准库的 trait 实现必须遵守孤儿规则；`std` 中的 blanket impl（如 `Into`）不得与用户
  包中的 impl 冲突（全局重叠检查）。
- `panic(msg: str)` 在 `std::prelude` 中声明，是唯一的 panic 入口。

> 包路径解析提示：`std/prelude` 中由编译器合成的内建类型（`Option`/`Result`/`Ordering`）
> 同样视为该包的公开类型声明，因此别名限定路径如 `p::Option` 不会误加载项目中同名的
> 无关 `p/Option` 目录。
