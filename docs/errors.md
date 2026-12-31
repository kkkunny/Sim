# 错误模型（D6、D11）

语言**没有异常、没有栈展开、没有运行时错误类型信息**。错误是普通值，通过标准库的和
类型表达；编译器强制处理未消费的错误值；不可恢复失败只有可关闭的 `panic` 与确定性 trap。

## 1. 标准库类型

```sim
@must_use
type Option<T> enum { None, Some: T }

@must_use
type Result<T, E> enum { Ok: T, Err: E }
```

- 零值：`Option::<T>` 的零值是 `None`（第一个变体）；`Result::<T, E>` 的零值是 `Ok(T 的零值)`。
- 错误类型 `E` 就是普通类型（可以是 `enum`、`str`、具名类型等）；错误集合就是 `E` 的
  取值范围，无需专门的错误枚举语法。
- `Option::<T>` 用于"可能没有"（替代 null/空引用）；引用不可作为 `T` 放入 `Option`
  （E2），需要"可能没有的引用"用局部 `if` 分支或 arena 句柄。

## 2. `@must_use`：强制处理（D6 的强制性）

- `@must_use` 是顶层 `type` 定义上的属性（见 [grammar.md](./grammar.md)），不是 trait。
- 若一个**标注了 `@must_use` 的类型值**作为表达式语句被丢弃（既未绑定、未返回、未传播、
  未作为实参传递，也未用于 `match`），是**编译错误**。
- 显式丢弃使用 `let _ = expr`（`_` 绑定是唯一的显式放弃通道）；对 `must_use` 值使用
  `let _ = ...` 表示有意忽略，属于合规写法。
- 未使用的普通绑定本身也是编译错误（见 [guarantees.md](./guarantees.md)），因此
  `let r = fallible()` 而不使用 `r` 会被诊断，无需特殊规则。

```sim
fallible();            // 编译错误：Result 值被丢弃
let _ = fallible();    // 允许：显式放弃
let r = fallible();
match r { Result::Ok(v) => use_value(v), Result::Err(e) => handle(e) }
```

## 3. `?` 传播（D11）

语法：`Expr?` 是最高优先级后缀（不是三元运算符的一部分，三元已删除）。

规则：

- `e?` 要求 `e` 的类型 `S` 实现 `Try`，且当前函数返回类型 `R` 也实现 `Try`：
  - `Try` 声明为
    ```sim
    trait Try {
        type Output
        type Residual
        fn branch(self: Self) -> Result::<Self::Output, Self::Residual>
        fn from_residual(residual: Self::Residual) -> Self
    }
    ```
  - 若 `Try::branch(e)` 为 `Result::Ok(v)`，整个表达式求值为 `v`，类型为 `S::Output`。
  - 若为 `Result::Err(residual)`，设源残差 `RS = S::Residual`、返回类型残差 `RR = R::Residual`；
    当 `RS == RR` 时直接调用 `R::from_residual(residual)`，否则要求 `RR: From<RS>`，调用
    `R::from_residual(From::from(residual))`，然后**提前返回**；不满足时编译错误。
  - `Result::<T, E1>`：`Output = T`、`Residual = E1`，因此返回 `Result::<_, E2>` 要求
    `E2: From<E1>`（或 `E1 == E2`）；成功 `Ok(v)` 求值为 `v`，失败提前返回
    `Result::Err(From::from(err))`。
  - `Option::<T>`：`Output = T`、`Residual = ()`，`Some(v)` 求值为 `v`，`None` 提前返回
    `Option::None`；要求当前函数返回 `Option::<_>`。
  - 用户类型可以实现 `Try` 来扩展 `?`；其残差通过 `From` 与返回类型的残差互操作。
- 不允许内置 `Result` 与 `Option` 跨类型传播（`Result?` 在返回 `Option` 的函数中、
  `Option?` 在返回 `Result` 的函数中）——必须显式 `match`。
- 提前返回是正常返回路径：局部值按 [ownership.md](./ownership.md) 规则正常 `Drop`。
- `?` 只用于表达式；`match` 仍是显式穷尽处理的主要方式，`?` 是错误传播的简写。

示例：

```sim
type ParseErr enum { Empty, Invalid }

type MyErr enum { NotFound, BadInput }

impl From::<ParseErr> for MyErr {
    fn from(e: ParseErr) -> Self {
        return match e {
            ParseErr::Empty => MyErr::BadInput,
            ParseErr::Invalid => MyErr::BadInput,
        }
    }
}

fn parse_all(s: str) -> Result::<i32, MyErr> {
    let n: i32 = parse_i32(s)?;      // ParseErr -> MyErr（经 From）
    return Result::Ok(n)
}
```

## 4. panic、trap 与编译开关

- `panic(msg: str)` 是标准库函数（`std::prelude` 可见）；调用后先向 stderr 写出
  `panic: <msg>\n`，再调用 `abort` 立即终止：**不展开栈、不执行任何 `Drop`**，没有可捕获/
  恢复的语义。
- `--no-panic` 编译开关：该开关下任何对 `panic` 的调用是**编译错误**（包括通过函数指针
  可达的调用无法静态证明时，按可达性分析报错）。
- trap 是运行期确定性立即终止（同样不执行 `Drop`）：数组/元组下标越界、整数溢出/除零、
  arena 句柄失效、FFI 约定违反等；具体清单见 [guarantees.md](./guarantees.md)。
- trap **不受** `--no-panic` 影响；`--unchecked` 可关闭部分检查（见 guarantees.md）。
- 库函数需要报告可恢复失败时返回 `Result`/`Option`，需要提供无检查版本时使用显式命名
  （如 `unchecked_get`），不得静默产生 UB。
- 没有 `throw` / `catch` / `try` 块 / `?` 之外的错误控制流；没有 unwind 与析构展开。

## 5. Try trait 的定位

- 标准库声明 `Try` trait 供编译器识别 `?` 协议；`Result::<T,E>` 与 `Option::<T>` 提供内建
  实现。
- `Try` 是普通 trait，用户类型也可以实现它来扩展 `?`；`branch` 返回的 `Result::Err` 携带
  残差，当前函数返回类型必须也实现 `Try`，残差不同时通过 `From<源残差>` 转换到返回类型的
  `Residual` 后调用其 `from_residual`。
- `From<T>` 是普通 trait：`trait From<T> { fn from(x: T) -> Self }`；`?` 的错误转换
  必须存在对应的 `From` 实现（显式或恒等），不存在即编译错误。
