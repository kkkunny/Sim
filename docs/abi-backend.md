# C ABI 与后端接口边界

本文件只定义语言与 C 互操作的**声明语法与 ABI 契约**，以及后端必须保持的语义接口；
不规定代码生成方式、具体 C 代码形态或运行时库实现。

## 1. C 互操作属性

C 互操作声明通过顶层属性表达（属性写在 `pub` 之前，只能出现在顶层 `fn` / `const` /
`let` / `type` 声明上）：

```sim
@import(c_puts)
pub fn puts(s: str) -> i32

@import(c_open)
fn c_open(path: str) -> Opaque

@import(c_var)
let C_VAR: i32            // 外部 C 全局变量（只读绑定）

@export(c_add)
pub fn add(a: i32, b: i32) -> i32 {
    return a + b
}

@repr(c)
type CPoint struct {      // C ABI 布局
    pub x: i32,
    pub y: i32,
}

@opaque
type Opaque               // 不透明 C 类型（语言内不可解引用）
```

规则：

- `@import(c_symbol) fn name(params) -> Ret`：声明外部 C 函数；**必须无函数体**；签名受
  下一节约束；`c_symbol` 是 C 符号的标识符名。`@import` 与 `@export` 互斥。
- `@import(c_symbol) let NAME: T`：声明外部 C 全局变量的**只读**绑定；仅允许不可变顶层
  `let`，必须无初始化器且显式写类型；类型必须是 ABI 兼容的 `Copy` 类型（标量、
  `@repr(c)` struct、`@opaque` 句柄）。每次读取都从外部符号加载当前值，LLVM 侧不得标记
  为常量；写入外部变量通过 C 函数完成。
- `@export(c_symbol) fn name(params) -> Ret { ... }`：以指定 C 符号导出带函数体的顶层
  函数；签名受下一节约束。`@export` 与 `@import` 不能同时用于同一函数；与 `pub` 正交
  （`pub` 控制 Sim 包间可见性，`@export` 控制 C 符号可见性）。
- `@repr(c) type Name struct { ... }`：C ABI 布局的 struct，字段布局与 C 一致（按声明
  顺序、C 对齐规则）；字段类型必须是 ABI 兼容类型（见第 2 节）；该类型在本包定义，参与
  孤儿规则时视为本包类型。`@repr` 的参数当前只支持 `c`。
- `@opaque type Name`：不透明外部类型，**必须无主体**；只能以值/句柄形式传递（不透明
  指针宽度由目标 ABI 决定，语言侧表示与 C 指针一致），内建 `Copy` 且无零值；语言内不能
  构造、解引用或访问字段。
- `@import` / `@export` 函数值可以取地址并作为函数指针参数传递（`(...) -> R` 中对应
  位置；ABI 兼容签名下调用约定由 ABI 保证）。跨 ABI 的函数指针只支持作为函数参数；其
  签名参数与返回值必须为 ABI 兼容标量（`unit` 仅可作返回类型）；只能传递具有匹配 ABI
  签名的命名函数，闭包与间接函数值不能跨越 ABI 边界。
- 未知属性、参数不匹配或目标不匹配（如对 enum 使用 `@repr(c)`、对带函数体的函数使用
  `@import`）都是编译错误。

## 2. ABI 兼容类型

**可作为 `@import`/`@export` 参数、返回值或 `@repr(c)` 结构体字段的类型**：

| 语言类型 | C ABI 表示 |
| --- | --- |
| `i8..u64`、`usize`、`isize` | 对应定长/字长整数类型 |
| `f32` `f64` | `float` / `double` |
| `bool` | 1 字节整数，只允许 0/1 |
| `unit` | 仅可作为返回类型（映射为 C `void`；语言没有 `void` 类型） |
| `@repr(c) type Name struct` | 按 C 结构体布局 |
| `@opaque type Name` | 不透明句柄（指针宽度） |
| `&T` / `&mut T` 参数 | 指向 `T` 的指针，仅调用期间有效 |
| `str` 参数 | (`const char*`, `usize`) 只读 UTF-8 视图，仅调用期间有效，不保证 NUL 结尾 |

**禁止**出现在 ABI 边界：

- 返回引用类型或任何含引用的类型（同时受 E2 约束）；
- 返回或按值传 `str`（拥有权归属于语言，C 侧无法表达；`str` 仅允许作为上述只读视图参数，
  C 侧按 `const char*` 与 `usize` 两个参数接收、非 NUL 结尾且仅调用期间有效；需要输出
  字符串时由 C 填充缓冲区或返回 `@opaque` 类型句柄）；
- 普通 `type Name struct` / `type Name enum` / 元组 / 数组按值跨越 ABI（要跨 ABI 必须用
  `@repr(c) type Name struct`；enum 需显式转换为整数/判别值后传递）；
- 闭包值跨越 ABI（含捕获环境的函数值）。
- 函数指针类型跨 ABI 时只能指向 ABI 兼容签名的函数。

FFI 是**信任边界**：语言保证语言侧调用约定与内存访问规则；C 侧必须遵守"参数指针仅调用
期间有效、不得保存"的契约。违反该契约造成的行为属于外部代码责任（不在语言的无 UB 保证
范围内）。

## 3. 布局与表示

- 整数：二补码；浮点：IEEE-754；`bool`：0/1。
- 普通 `type Name struct`：字段布局由实现决定（可重排/插入填充）；**不得依赖**；字段的
  初始化/移动/`Drop` 顺序按语义规则（声明顺序），与物理布局无关。
- `@repr(c) type Name struct`：C ABI 布局（字段按声明顺序、各自对齐）。
- `enum`：携带判别值；宽度由编译器按变体数量选择最小整数（可优化）；显式判别值按字面量
  存储；具体数值与内存布局不暴露（除非经 ABI 边界显式转为整数）。
- 数组：元素连续存储，间距为对齐后的元素大小；元组布局实现自定。
- `Handle::<T>`：不透明值，包含 arena 身份与槽位索引；具体表示由实现决定。
- 空 `enum`（无变体）为不可构造类型；单变体 `enum` 可省略判别值存储。

## 4. 后端必须保持的语义接口

前端完成全部静态检查后，交给后端的程序必须携带以下信息，后端必须严格保持：

1. **求值顺序**：[guarantees.md](./guarantees.md) 2.1 的左到右顺序与短路语义；
2. **所有权与 `Drop`**：每个已初始化所有权值的 drop 点与顺序（[ownership.md](./ownership.md)
   第 7 节）、move 后源不再 drop、`return`/`?` 正常返回路径上的 drop；
3. **trap 点**：越界、溢出、除零、浮点转整数越界、arena 句柄失效、`panic`（按
   [guarantees.md](./guarantees.md) 的开关语义：`--unchecked` 的 wrapping/取模语义、
   `--no-panic` 的编译错误）；
4. **判别值**：enum 的判别值分配与显式判别值；
5. **单态化结果**：所有泛型/trait 调用已解析为具体实例，无运行时类型信息、无虚表；
6. **编译期（`const`）结果**：所有 `type`/`TypeSet`/`const` 已在编译期求值，运行期不
   出现编译期值；
7. **ABI 边界**：第 1–3 节的布局、参数/返回映射与 `@import`/`@export` 指定的符号名
   （不做名字修饰）；
8. **未定义行为**：纯语言部分不得产生 UB；实现必须保证上述语义，任意优化不得改变可观察
   行为（trap 与 `panic` 也是可观察行为）。

## 5. 后端实现目标

规范只要求存在符合上述接口的后端。当前实现选择直接生成 LLVM IR 并产出原生目标文件
（通过 `github.com/kkkunny/go-llvm`），不生成 C 代码：

- 每个非空 LIR 包生成一个 LLVM 模块并输出原生 object 文件；`TargetMachine` 配置必须在
  生成 IR 之前应用到模块；
- 最终由系统链接器驱动（`clang`/`cc`/`gcc` 仅作为链接器使用）把各 object 链接为可执行
  文件；
- 当前目标 ABI 为 x86-64 System V（由 `compiler/abi` 选择并校验），不支持的 target 在
  后端生成前报错；
- 后端必须保持第 4 节的求值顺序、所有权与 `Drop`、trap、判别值、单态化与 ABI 边界语义；
  trap 通过 `llvm.trap` 或标准库 `panic` 的确定性中止路径实现，生成代码不得依赖未定义
  行为（包括 `--unchecked` 下也必须保持规范定义的 wrapping 或确定性 trap）；
- `Drop` 调用与所有权转移后的资源释放不得遗漏或重复。

上述实现方式不是语言规范的一部分；任何满足第 4 节语义接口的后端都属于合规实现。
