# 示例集与应编译失败反例集

> 本文件的代码是 Sim 语言的示例。正例应通过类型检查；反例标注 `// ERROR Gx`，其中
> `Gx` 对应 [guarantees.md](./guarantees.md) 第 1 节的保证编号。

## 1. 正例

### 1.1 Hello World

```sim
use std::io

fn main() {
    io::println("hello, sim")
}
```

### 1.2 enum 与穷尽 match

```sim
type Shape enum {
    Circle: f64,
    Rect: (f64, f64),
}

fn area(s: Shape) -> f64 {
    return match s {
        Shape::Circle(r) => 3.14159 * r * r,
        Shape::Rect((w, h)) => w * h,
    }
}
```

### 1.3 struct、trait、impl 与自动解引用

```sim
use std::io

type Point struct {
    pub mut x: i32,
    pub y: i32,
}

trait Describe {
    fn describe(self: &Self) -> str
}

impl Describe for Point {
    fn describe(self: &Self) -> str {
        return "point"
    }
}

fn describe_it(p: &Point) -> str {
    return p.describe()       // 自动解引用后找到 Describe::describe
}

fn main() {
    let p = Point { x: 1, y: 2 }
    let mut q: Point          // 零值：x = 0, y = 0
    q.x = 3                   // mut 绑定可修改 mut 字段
    io::println(describe_it(&p))
    io::println(describe_it(&q))
}
```

### 1.4 错误传播 `?` 与 `From`

```sim
type Err1 enum { Bad }
type Err2 enum { Bad, Other }

impl From::<Err1> for Err2 {
    fn from(e: Err1) -> Self {
        return match e {
            Err1::Bad => Err2::Bad,
        }
    }
}

fn step(flag: bool) -> Result::<i32, Err1> {
    if flag {
        return Result::Ok(7)
    }
    return Result::Err(Err1::Bad)
}

fn run(flag: bool) -> Result::<i32, Err2> {
    let n: i32 = step(flag)?    // Err1 经 From 转为 Err2
    return Result::Ok(n + 1)
}
```

### 1.5 所有权与移动

```sim
use std::io

fn pass(s: str) -> str {
    return s
}

fn main() {
    let s: str = "hello"
    let t = pass(s)      // s 被移动
    let u = t            // t 被移动
    io::println(u)
}
```

### 1.6 Arena 与句柄

```sim
fn demo() {
    let mut arena: Arena::<i32> = Arena::new(4)
    let h = arena.alloc(10)
    let v: i32 = arena.with(&h, fn(x: &i32) -> i32 { return *x })
    let h2 = arena.alloc(v)
    let _ = h2                   // 显式放弃未使用的句柄
}
```

### 1.7 泛型、const 泛型与编译期条件

#### 1.7.1 泛型函数与约束

```sim
fn identity<T>(x: T) -> T {
    return x
}

fn max<T: PartialOrd & Copy>(a: T, b: T) -> T {
    return if a > b { a } else { b }
}
```

#### 1.7.2 const 泛型与条件类型

```sim
type Buffer<const N: usize> struct {
    pub data: [N]u8,
}

fn choose<const COND: bool>() -> type {
    return if const COND { i32 } else { i64 }
}

type Chosen = const choose::<true>()      // Chosen = i32
```

#### 1.7.3 std::meta 类型内省与构造（待实现）

```sim
const SIZE: usize = size_of(Buffer::<2>)   // const 初始化本身是编译期上下文
type Pair = const struct_of([("a", i32), ("b", i64)])
```

### 1.8 闭包与函数类型

```sim
fn apply(f: (i32) -> i32, x: i32) -> i32 {
    return f(x)
}

fn demo() -> i32 {
    let k: i32 = 10
    return apply(fn(x: i32) -> i32 { return x + k }, 5)    // k 为 Copy 且只读，按值复制捕获
}
```

### 1.9 `Option` 与零值

```sim
fn find(flag: bool) -> Option::<i32> {
    if flag {
        return Option::Some(42)
    }
    return Option::None
}

fn demo() -> i32 {
    let x: Option::<i32>                  // 零值为 None
    let _ = x
    return match find(true) {
        Option::None => 0,
        Option::Some(v) => v,
    }
}
```

### 1.10 属性与 C 互操作

```sim
@import(c_puts)
pub fn puts(s: str) -> i32

@import(c_var)
let C_VAR: i32

@export(c_add)
pub fn add(a: i32, b: i32) -> i32 {
    return a + b
}

@must_use
type Token struct {
    pub value: i32,
}

@repr(c)
type CPoint struct {
    pub x: i32,
    pub y: i32,
}

@opaque
type File
```

### 1.11 unit 与 return

```sim
fn log_once() -> unit {
    return;               // 直接 return; 仅用于 unit 函数
}

fn log_twice() -> unit {
    log_once();
    return log_once();    // 返回另一个返回 unit 的函数结果
}

fn make_empty_tuple() -> () {
    let x: () = ();       // () 是空元组类型及其值，不是 unit
    let _ = x;
    return ();            // 返回空元组
}

fn use_fn_type() {
    let f: () -> unit = fn() -> unit { return; };
    let _ = f;
}
```

### 1.12 `if` 与 `for` 表达式

```sim
fn choose(flag: bool) -> i32 {
    return if flag { 1 } else { 2 }
}

fn count_until() -> i32 {
    let mut i: i32 = 0
    let result: i32 = for {
        if i == 5 {
            break i
        }
        i = i + 1
    }
    return result
}

fn run_until(flag: bool) {
    for {
        if flag {
            break;
        }
    }
}

fn sum(xs: [3]i32) -> i32 {
    let mut sum: i32 = 0
    for x in xs {
        sum = sum + x
    }
    return sum
}
```

### 1.13 顶层 `let` 全局变量

```sim
const LIMIT: i32 = 10

let BASE: i32 = 2 * LIMIT      // 编译期常量初始化
let mut counter: i32           // 零值初始化为 0
let mut flags: [3]bool         // 聚合零值

fn main() {
    counter = counter + BASE
    flags[0] = true          // 全局数组可直接改元素（元素类型 Copy）
    let local: i32 = counter   // 读取全局变量复制值
    local;
    {}
}
```

## 2. 反例（应编译失败）

### 2.1 隐式数值转换（G2）

```sim
fn bad() {
    let a: i32 = 1
    let b: i64 = a          // ERROR G2: i32 -> i64 需要 as
    let _ = b
}
```

### 2.2 返回引用（G5 / E2）

```sim
fn bad(x: &i32) -> &i32 {   // ERROR G5: 返回类型不得含引用
    return x
}
```

### 2.3 引用字段 / 引用放入容器（G5 / E2）

```sim
type Holder struct {
    r: &i32,            // ERROR G5: 字段不得为引用
}

type MaybeRef enum {
    None,
    Some: &i32,         // ERROR G5: enum 负载不得为引用
}
```

### 2.4 使用已移动的值（G4）

```sim
fn bad() {
    let s: str = "a"
    let t = s
    let u = s           // ERROR G4: s 已被移动到 t
    let _ = t
    let _ = u
}
```

### 2.5 借用冲突（G4）

```sim
fn bad() {
    let mut x: i32 = 1
    let r = &mut x
    let s = &x          // ERROR G4: 独占借用期间不能共享借用
    *r = 2
    let _ = s
}
```

### 2.6 丢弃 `@must_use` 值（G3）

```sim
fn fallible() -> Result::<i32, i32> {
    return Result::Ok(1)
}

fn bad() {
    fallible()          // ERROR G3: Result 被丢弃（@must_use）；应处理或 let _
    let _ = 0
}
```

### 2.7 非穷尽 match（G6）

```sim
type E enum { A, B }

fn bad(e: E) -> i32 {
    match e {               // ERROR G6: 缺少 E::B
        E::A => 1,
    }
}
```

### 2.8 孤儿规则（G10）

```sim
// 假设本包既未定义 Show，也未定义 Option
impl Show for Option::<i32> {    // ERROR G10: 孤儿规则（trait 与类型都在 std）
    fn show(self: &Self) -> str {
        return "opt"
    }
}
```

### 2.9 约束不满足（G10）

```sim
fn max<T: PartialOrd & Copy>(a: T, b: T) -> T {
    return if a > b { a } else { b }
}

type NoOrd struct { v: i32 }

impl Copy for NoOrd {}

fn bad(a: NoOrd, b: NoOrd) -> NoOrd {
    return max(a, b)    // ERROR G10: NoOrd 未实现 PartialOrd
}
```

### 2.10 编译期（`const`）递归与依赖运行期值（G12）

```sim
fn loop_const<const N: usize>() -> usize {
    return loop_const::<N>()                 // ERROR G12: 编译期递归
}

const RECURSIVE: usize = loop_const::<1>()

fn bad(x: usize) -> usize {
    return const x + 1                      // ERROR G12: 依赖运行期参数 x
}
```

### 2.11 引用无零值（G9）

```sim
fn bad() {
    let r: &i32           // ERROR G9: 引用类型没有零值
    let _ = r
}
```

### 2.11.1 句柄无零值（G9，待实现）

```sim
fn bad() {
    let h: Handle::<i32>    // ERROR G9: Handle 没有零值
    let _ = h
}
```

### 2.12 `?` 与返回类型不匹配（G7）

```sim
fn step() -> Result::<i32, i32> {
    return Result::Ok(1)
}

fn bad() -> i32 {
    let x = step()?       // ERROR G7: 当前函数返回 i32，不支持 Result 的 ?
    return x
}
```

### 2.13 类型集合不能作为值类型（G1 / G13）

```sim
let x: i32 | str          // ERROR G1: | 只用于编译期 TypeSet，不是值类型

const S: TypeSet = i32 | str   // 合法：编译期类型集合
type T = const S               // ERROR G13: TypeSet 不是单个类型值
```

### 2.14 结构体构造缺字段（G8）

```sim
type P struct { pub x: i32, pub y: i32 }

fn bad() -> P {
    return P { x: 1 }     // ERROR G8: 缺少字段 y
}
```

### 2.15 `--no-panic` 下调用 panic（G14）

```sim
// 以 --no-panic 构建时：
fn bad() {
    panic("never")        // ERROR G14: --no-panic 禁用 panic
}
```

### 2.16 属性参数或目标非法（G15）

```sim
@repr(c)                      // ERROR G15: @repr(c) 只能用于 struct 定义
type BadEnum enum { A }

@must_use                     // ERROR G15: @must_use 只能用于顶层 type 定义
fn not_a_type() -> i32 {
    return 0
}

@import(c_puts)               // ERROR G15: @import 函数必须无函数体
fn puts(s: str) -> i32 {
    return 0
}
```

### 2.17 unit 误用（G2 / G7）

```sim
fn bad1() -> unit {
    return ();            // ERROR G7: () 是空元组，不是 unit 值
}

fn bad2(x: unit) { }      // ERROR G2: unit 只能用作返回类型

fn bad3() -> (unit, i32) {  // ERROR G2: unit 必须是唯一返回类型
    return ((), 0)
}

fn bad4() -> i32 {
    return;               // ERROR G7: 非 unit 函数必须返回一个值
}

fn bad5() {
    let u: unit           // ERROR G2: unit 不能作为变量类型
    let _ = u
}
```

### 2.18 `break` 带值规则错误（G7）

```sim
fn bad1() -> i32 {
    for x in [1, 2] {
        let _ = x
        break x;              // ERROR G7: for-in 循环不允许带值 break
    }
    return 0
}

fn bad2() {
    for {
        if true {
            break 1;          // 类型 i32
        }
        if false {
            break "x";        // ERROR G7: break 值类型不一致
        }
    }
}

fn bad3() {
    for {
        if true {
            break;            // unit
        }
        if false {
            break 1;          // ERROR G7: unit 与 i32 类型不一致
        }
    }
}
```
