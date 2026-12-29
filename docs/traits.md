# trait 与实现

本文件定义 D3、D6、D9、D18 的抽象机制。**trait 是主要的抽象与扩展机制**：支持固有方法
（inherent method）与关联函数，没有继承、没有 `dyn`/虚表、没有运算符重载以外的魔法、
没有宏。

## 1. trait 声明

```sim
trait Show {
    fn show(self: &Self) -> str
}

trait Container {
    type Item                       // 关联类型
    const CAP: usize = 0            // 关联常量（可带默认值）
    fn get(self: &Self, i: usize) -> Self::Item
    fn is_empty(self: &Self) -> bool {  // 默认方法（可被 impl 覆盖）
        return self.len() == 0
    }
    fn len(self: &Self) -> usize
}

trait Ord: PartialOrd & Eq {         // 父 trait（实现 Ord 必须先实现其父 trait）
    fn cmp(self: &Self, rhs: &Self) -> Ordering
}
```

规则：

- trait 项只有三种：方法签名（可带默认实现块）、关联类型 `type Name [: Bounds]`、
  关联常量 `const NAME: Type [= Expr]`。
- 方法签名可以带 `self` 接收者，也可以不带接收者成为关联函数（如 `From::from`）。
  带接收者时 `self` 必须是第一个参数，类型只能是 `Self`、`&Self`、`&mut Self`
  （`self` 是关键字，不是普通形参名）。
- `Self` 在 trait 与 impl 中代表实现类型。
- trait 可以声明父 trait；实现子 trait 时编译器要求父 trait 已实现。
- trait 声明可以带泛型参数（如 `trait From<T> { fn from(x: T) -> Self }`）。
- trait 中的关联函数通过 `Trait::func(args...)` 调用（见第 2 节）。

## 2. impl

```sim
impl Point {
    fn new(x: i32, y: i32) -> Self { ... } // 关联函数（无 self）
    fn norm(self: &Self) -> i32 { ... }     // 固有方法
}

impl Show for Point {
    fn show(self: &Self) -> str {
        return "point"
    }
}

impl<T: Show> Show for Wrapper::<T> {
    fn show(self: &Self) -> str {
        return self.inner.show()
    }
}
```

- 支持两种 impl：`impl Trait for Type { ... }` 为 trait 实现，`impl Type { ... }` 为固有实现。
- trait 实现必须在块内给出 trait 要求的全部方法/关联类型/常量（默认项可省略）。多出 trait
  未声明的项是编译错误；impl 中的方法/关联函数必须提供实现体。
- 固有实现只能为当前包定义的类型编写，只能包含方法与关联函数（`fn`），不含关联类型与
  关联常量；同一类型的固有方法/关联函数名不得重复。
- 两种 impl 都可以带泛型参数与 `where` 约束（见 [grammar.md](./grammar.md)）。
- `Self` 在 trait 与两种 impl 中都代表被实现的类型。
- 方法体可以调用 `Self::associated` 与 `self.method(...)`；调用其他 trait 的方法需要该
  trait 在作用域内被约束/已知，或使用完全限定形式 `Trait::method(x, args)`。
- 在 trait 默认方法与 impl 方法体内，当前 trait 自身的方法可直接按名字调用（如
  `self.len()`）。
- 方法调用 `x.m(args)` 的解析按以下顺序（编译期静态确定）：
  1. `x` 类型（自动解引用后）的固有方法中名为 `m` 的方法；
  2. 否则为 `x` 类型实现的 trait 中名为 `m` 的方法；
  3. 若有多个 trait 候选（不同 trait 同名方法），必须写完全限定调用，否则编译错误；
  4. 找不到方法是编译错误，诊断列出候选 trait 与缺失约束。
- 完全限定调用 `Trait::method(receiver, args...)` 总是可用（receiver 作为 `self` 实参），
  用于明确选择同名 trait 方法（固有方法同名时 `x.m(args)` 优先固有方法）。
- 关联函数调用：`Type::func(args)` 调用固有关联函数；`Trait::func(args)` 调用 trait
  关联函数；`Self::func(args)` 在 impl/trait 默认方法体内按当前实现类型与当前 trait
  解析。关联函数没有接收者，不能写成 `x.func(args)`。

## 3. 孤儿规则与一致性（D9）

- **孤儿规则**：一条 `impl Trait for Type` 必须满足：`Trait` 在当前包定义，或 `Type` 在
  当前包定义（至少其一）。违反是编译错误。
- **唯一性 / 重叠检查**：对整个程序，任一组（trait，类型）最多有一条匹配的 impl；
  泛型 impl 若可能覆盖同一对也必须视为重叠并报编译错误（编译器必须检查重叠，静态拒绝，
  不做"特化优先级"）。
- 孤儿规则 + 重叠检查保证单态化时每个（trait，类型）的实现唯一，且跨包可判定；trait
  约束的求解只依赖显式实现与父 trait 传递，不做隐式推导（无自动代理实现）。
- 固有实现不适用孤儿规则，但只能为当前包定义的类型编写；同一类型的同名固有方法/关联
  函数不得重复定义。

## 4. 泛型约束

- `T: Trait1 & Trait2` 表示类型实参必须同时实现全部 trait；`&` 是约束组合。父 trait
  的方法在子 trait 约束下同样可用。
- 约束检查在调用点/实例化点进行；不满足是编译错误并指明缺失实现。
- 不支持关联类型等式约束（如 `I: Iterator::<Item = T>`）与 blanket 自动推导之外的类型级
  逻辑；需要表达"迭代器产出 T"时使用泛型方法配合 `I::Item`（见标准库）。
- 约束求解不含递归回溯；编译器只需按显式 `impl` 做直接匹配与父 trait 传递。

## 5. marker trait 与编译器内建 trait

marker trait 没有方法，只表示编译期性质：

| trait | 内建语义 |
| --- | --- |
| `Copy` | 类型按位复制（规则见 [ownership.md](./ownership.md)）；编译器检查字段约束 |
| `Drop` | `fn drop(self: &mut Self)`，编译器在作用域结束插入调用（见 ownership.md 第 7 节） |

- 这两个 trait 由标准库声明，编译器识别其语义；用户也可以为自己的类型实现它们
  （`Copy`/`Drop` 受编译器结构约束）。
- `@must_use` 不是 trait，而是类型声明上的属性（见 [errors.md](./errors.md)）。
- 编译器不依据其他 trait 做特殊语义；运算符、`?`、`for` 的行为由标准库 trait 定义
  （见第 6 节与 errors.md、stdlib.md）。

## 6. 运算符与内建语法对应的 trait

运算符是普通表达式，但要求操作数类型实现对应 trait（同一类型两侧）；内建标量类型在标准库
中实现这些 trait。**运算符仅由 trait 提供，不允许绕过 trait 的自定义勾子**。

| 语法 | trait | 方法签名 |
| --- | --- | --- |
| `a + b` `a - b` `a * b` `a / b` `a % b` | `Add` `Sub` `Mul` `Div` `Rem` | `fn add(self: Self, rhs: Self) -> Self`（同理） |
| `a & b` `a \| b` `a ^ b` `a << b` `a >> b` | `BitAnd` `BitOr` `BitXor` `Shl` `Shr` | `fn bitand(self: Self, rhs: Self) -> Self`（同理） |
| `-a` `!a` | `Neg` `Not` | `fn neg(self: Self) -> Self` / `fn not(self: Self) -> Self` |
| `a == b` `a != b` | `PartialEq` | `fn eq(self: &Self, rhs: &Self) -> bool`（`!=` 为其否定） |
| `a < b` 等 | `PartialOrd`（`Ord` 为全序） | `fn partial_cmp(self: &Self, rhs: &Self) -> Option::<Ordering>` |
| `a[i]`（用户类型） | `Index` | `type Output; fn index(self: &Self, i: usize) -> Self::Output` |
| `for x in e` | `IntoIterator` | 见标准库 |
| `e?` | `Try` | `type Output; type Residual; fn branch(self: Self) -> Result::<Self::Output, Self::Residual>; fn from_residual(residual: Self::Residual) -> Self`（见 [errors.md](./errors.md)） |
| `a += b` 等复合赋值 | 对应二元 trait | 要求 `a` 为可变 place，等价于单次求值 `a = a op b` |

说明：

- 比较运算符的优先级与结合性固定（见 [grammar.md](./grammar.md)）；比较链不具
  结合语义，必须加括号或拆分。
- 内建数组/元组/`str` 的索引是语言内建表达式，不经过 `Index` trait；用户类型的 `a[i]`
  走 `Index` trait，且 `Index::index` **返回值**（不返回引用，符合 E2）。
- 关联类型语法：trait 内 `type Item`；impl 内 `type Item = i32`；使用 `Self::Item`。
- `Ordering` 是标准库 enum（`Less`/`Equal`/`Greater`）。

## 7. 没有的东西

- 无 `dyn Trait`、无虚表、无 trait 对象、无动态分发；所有泛型与 trait 调用在编译期单态化。
- 无继承、无 blanket 隐式转换、无自动解引用外的隐式方法解析。
- 无 trait 中的 `static` 关键字或字段式类成员；无接收者的函数作为关联函数声明，类型级
  数据用关联常量/关联类型表达。
