# Sim 语言特性 TODO

> 依据 `docs/` 下的最终语言规范整理；第 1–14 节只覆盖语言本身，第 15 节记录编译器实现侧的遗留事项。
>
> 组织方式：
> - 每个 `- [ ]` 是一个可独立验收的完整语言特性/能力，必须同时覆盖词法/语法解析、名称/类型/语义检查、HIR 降低、LLVM 代码生成以及正向/负向/边界测试；不允许只完成语法或声明层的“半成品”条目；
> - 特性行下方用无序列表列出其正向规则与负向规则（编译错误、禁止项、trap），规则不单列待办；
> - 负向约束与正向语义同属所属特性；跨章节重复的规则只在拥有它的特性中记录；
> - 已勾选仅当完整链路和验收测试全部通过；
> - **延迟引入语法**：关键字、运算符、标点、转义形式等只在实现第一个需要它的特性时才引入，
>   不预先一次性定义全部词法/文法；
> - 分类标题只用于分组，不是待办项；
> - 按依赖关系、难易程度、复杂度由基础到进阶排序；
> - 第 15 节工程任务使用独立编号，不参与语言特性验收。
>
> 横切验收要求（适用于所有特性，不单列待办）：
> - 每个编译错误包含源码范围与错误类别原因；缺失 trait 实现、借用冲突、非穷尽 `match`、未知属性/名字/路径需指出具体缺失或冲突项；诊断结果不依赖未指定求值顺序；
> - 求值顺序完全确定：二元运算左到右、`&&`/`||` 短路、实参从左到右；赋值先右值后 place、复合赋值单次求值、元组/数组/`if`/`match`/调用求值顺序；纯语言部分无未定义行为（有定义结果或确定性 trap）。

## 1. 最小可运行核心 **[基础]**

### 1.1 源文件与最小程序
- [x] 1. `.sim` 源文件、UTF-8 编码与 ASCII 标识符规则
  - `.sim` 源文件按 UTF-8 解码，标识符只允许 ASCII 规则
  - 此时只识别已实现特性的标识符，不预定义未实现特性的关键字
- [x] 2. 空 `fn main() {}` 函数入口
  - 引入 `fn` 关键字、圆括号 `()` 与花括号块 `{}`
  - 检查 `main` 固定签名且程序恰好有一个 `main`
- [x] 3. 块与语句序列
  - 花括号块、语句位置、空块
- [x] 4. 换行与 `;` 语句分隔及括号内换行规则
  - 换行与 `;` 作为等价语句分隔符（引入 `;`、空语句忽略）
  - 圆括号/方括号/花括号内部换行忽略
- [x] 5. 行注释 `//`
  - 引入行注释 `//` 词法
- [x] 6. 可嵌套块注释 `/* ... */`
  - 引入可嵌套块注释 `/* ... */` 词法
  - 未闭合块注释报错

### 1.2 基础值与变量
- [x] 7. 布尔类型 `bool` 与 `true`/`false` 字面量
  - 引入保留字 `true`/`false`、类型 `bool` 与 `false` 零值
  - 运行期以 0/1 表示
- [x] 8. 固定位宽整数类型与二补码语义
  - 固定位宽整数类型 `i8 i16 i32 i64 u8 u16 u32 u64`
  - 二补码语义
- [x] 9. 十进制整数字面量与默认类型 `i64`
  - 引入十进制整数字面量词法，默认类型 `i64`
  - 多进制与下划线留待后续特性
- [x] 10. `let` 不可变局部绑定与初始化
  - 引入 `let` 关键字、初始化 `=` 与局部作用域
  - 不可变绑定；未使用局部绑定报错
- [x] 11. `let mut` 可变绑定与赋值表达式
  - 引入 `mut` 修饰、赋值 `=` 右结合与可变 place 规则
  - 仅可变 place 可赋值
- [x] 12. 变量遮蔽与作用域名称解析
  - 变量遮蔽与最内层作用域优先
  - 同一作用域重复声明报错
- [x] 13. 类型标注与零值初始化
  - `let x: T` 引入类型标注 `:`；无初始值使用零值初始化
  - 无零值类型使用零值初始化时报错（为后续类型预留规则）

### 1.3 表达式与函数
- [x] 14. 整数算术运算符与优先级
  - 引入 `+ - * / %` 运算符；乘除高于加减
  - 整数溢出、除零、取余零、最小负数除以 `-1` 确定性 trap
- [x] 15. 一元运算符 `! - +`
  - 引入一元 `! - +` 语法与优先级
  - 一元 `-` 的溢出/非法输入按标量算术规则确定性 trap
- [x] 16. 表达式分组 `(Expr)`
  - 复用圆括号表示分组，区分分组与后续元组
- [x] 17. 函数参数与位置调用
  - 参数列表、`,` 分隔、实参列表与位置实参规则
  - 尾随逗号通用规则从参数/实参列表开始生效，后续列表沿用
  - 只接受位置实参；无函数重载、默认参数、变长参数
- [x] 18. 函数返回类型与显式 `return`
  - 引入 `->` 与返回类型位置、`return` 关键字
  - 支持 `return Expr` 与 `return;`；检查显式返回路径与 `unit` 返回限制
- [x] 19. `unit` 返回类型语义
  - `unit` 仅允许作返回类型，无字面量
  - `()` 后续作为空元组与 `unit` 区分
- [x] 20. `mut` 函数参数
  - 引入参数上的 `mut` 修饰
- [x] 21. 比较运算符 `== != < <= > >=`
  - 引入 `== != < <= > >=`、优先级与结果 `bool`
  - 比较链非结合限制
- [x] 22. 逻辑运算符 `&& ||` 与短路求值
  - 引入 `&&`/`||` 与短路求值
  - 最长匹配，避免与 `&`/`|` 混淆
- [x] 23. 位运算符 `& | ^ << >>`
  - 引入 `& | ^ << >>`、优先级
  - 移位量不小于位宽确定性 trap
- [x] 24. `if`/`else` 表达式
  - 引入 `if`/`else` 关键字与 `bool` 条件
  - 分支同类型；无 `else` 返回 `unit`
  - 无三元运算符
- [x] 25. 行尾续行规则
  - 已实现的一元/二元运算符、`,`、`=` 等行尾自动续行

### 1.4 基础循环
- [x] 26. 条件循环 `for Expr { ... }`
  - 引入 `for` 关键字与条件循环形式 `for Expr { ... }`
  - 循环体块必须为 `unit`
  - 解析前瞻区分 `for` 三种形式（`for-in` 在迭代器特性引入时补齐）
  - 无标签、无 `loop` 关键字
- [x] 27. 无限循环 `for { ... }` 与 `break Expr`
  - 引入无限循环 `for { ... }` 与 `break` 关键字
  - `break Expr` 值类型统一并作为循环表达式值
  - 非无限循环禁止带值 `break`
- [x] 28. `continue` 与循环跳转作用域
  - 引入 `continue`
  - `break`/`continue` 只作用于最内层循环，循环外报错

## 2. 标量扩展、类型声明与复合类型 **[基础]**

### 2.1 标量与字面量扩展
- [x] 29. 平台字长类型 `usize`/`isize`
  - 平台字长类型 `usize`/`isize` 与二补码语义
  - 与固定位宽整数转换需 `as`
- [x] 30. 多进制整数字面量
  - 引入 `0x`/`0b`/`0o` 与下划线分隔字面量词法
- [x] 31. 浮点类型 `f32`/`f64`
  - 浮点类型 `f32`/`f64` 与 IEEE-754 语义、零值 `+0.0`
  - 浮点遵循 IEEE-754，NaN 比较遵循标准
- [x] 32. 浮点字面量
  - 引入小数点/指数形式词法与 `.`
  - 默认 `f64`、期望类型适配 `f32`
- [x] 33. 字符字面量
  - 引入 `'` 与 Unicode 标量语义
  - 默认 `i32`、支持整数类型适配
- [x] 34. 字符串字面量与 `str` 类型
  - 引入 `"` 与 UTF-8 拥有所有权不可变值 `str`，零值 `""`
  - 不支持字符串插值、原始字符串、多行字符串
- [x] 35. 转义序列
  - 引入 `\`；支持 `\0 \t \n \r \\ \" \' \e \xHH \u{H...}`
  - 非法转义报错
- [x] 36. 类型标注中的字面量适配
  - 整数字面量适配任意整数/浮点、字符适配整数、字符串适配 `str`/底层为 `str` 的具名类型、布尔适配 `bool`

### 2.2 编译期常量基础与类型声明
- [x] 37. 顶层 `const` 声明
  - 引入 `const` 关键字、顶层 `const NAME: T = Expr`
  - 基础字面量/算术求值；常量初始化即编译期上下文
  - 仅顶层与 trait/impl 项；顶层普通 `const` 必须有初始化器
- [x] 38. `type Name = T` 透明类型别名
  - 引入 `type` 关键字与 `=` 别名形式 `type Name = T`
- [x] 39. `type Name T` 名义新类型
  - 无 `=` 形式 `type Name T`，与底层不隐式转换、不继承 trait、零值等于底层
  - 类型等价按名字 + 参数判定与名义为主
  - 无结构化类型等价、无联合类型语法
- [x] 40. 显式转换 `as`
  - 数值类型间转换：二补码截断、就近舍入、向零截断；浮点转整数越界 trap
  - 名义类型与底层互转、不同名义类型经由底层
  - 禁止引用↔整数、struct↔struct、enum 变体互转
  - 无隐式数值转换、无用户自定义隐式转换（规范允许的字面量适配与引用弱化除外）

### 2.3 元组与数组
- [x] 41. 空元组类型/字面量 `()` 与 `unit` 严格区分
  - 空元组类型/字面量 `()` 与 `unit` 严格区分
  - `return ();` 在 `unit` 函数中报错
- [x] 42. 元组类型与元组字面量
  - 元组类型 `(T, U, ...)` 与元组字面量；至少 2 元素、无单元素元组、`(e)` 仍为分组
  - 逐元素零值与值语义
  - 元组布局由实现决定
- [x] 43. 元组常量下标访问
  - 引入下标语法 `[ ]`；元组常量下标访问 `t[0]` 仅允许编译期整数字面量
- [x] 44. 定长数组类型 `[N]T`
  - 引入 `[N]T` 类型语法，`N` 为编译期整数常量表达式
  - 数组连续存储与对齐后的元素间距
- [x] 45. 数组字面量
  - 数组字面量 `[e1, ...]`、长度推导与元素类型期望适配/共同类型推断
  - 逐元素零值（含 `N = 0`）与值语义
- [x] 46. 数组下标访问
  - 数组下标 `a[i]` 要求 `usize`
  - 越界确定性 trap

## 3. 包、模块、导入与可见性 **[基础]**

- [x] 47. 一个目录一个包
  - 目录内所有 `.sim` 文件合并为同一顶层作用域
  - 顶层无局部 `let` 绑定语义；运行期全局变量由顶层 `let` 全局变量特性单独定义
- [x] 48. 包路径 `::` 与跨包引用
  - 引入 `::` 路径分隔符，相对项目根解析
- [x] 49. 顶层 `pub` 可见性
  - 引入 `pub` 关键字；默认私有
  - 跨包访问私有项编译错误
- [x] 50. `use` 导入与别名
  - 引入 `use` 关键字：`use a::b` 导入与默认别名 `b`
  - `use a::b as c` 指定别名；`use a::b as .` 公开名字并入当前作用域，与本地名字冲突报错
  - `use` 别名冲突检查
- [x] 51. 包依赖 DAG 与循环依赖检查
  - 包依赖 DAG；循环依赖报错
- [x] 52. 名称解析与未知名字/路径检查
  - 未知名字/未知路径报错；名称解析最内层优先
- [x] 53. 标准库位置 `std` 包路径约定
  - 标准库位置 `std` 包路径约定；预导入在标准库特性中启用

## 4. 结构体、枚举与模式匹配 **[基础→进阶]**

### 4.1 结构体
- [x] 54. `type Name struct { ... }` 声明
  - 引入 `struct` 关键字、字段列表 `:` 与逗号、空 struct
  - 与 enum 共享变体/字段尾随逗号语法规则
  - 字段 `pub` 可见性与跨包构造要求全部字段 `pub`
  - 字段无 `mut` 修饰，可变性由绑定/借用决定
  - 逐字段声明顺序零值
  - 布局由实现决定不得依赖；字段初始化/移动/Drop 顺序按声明顺序
  - 不暴露地址/布局数值供程序依赖
- [x] 55. 递归类型检查
  - 按值直接自包含 struct/数组/元组的递归类型报错
  - 允许经由 enum/函数类型间接组合
- [x] 56. struct 字面量构造
  - 引入 struct 字面量 `Name { field: expr }` 与空 struct `Empty {}`
  - 构造字段完整性检查：缺字段/多字段/未知字段报错
  - 无匿名 struct
  - `if` 条件/`for` 头部/`match` 被匹配表达式中的顶层 struct 字面量必须括号包裹
- [x] 57. 字段访问 `.` 与字段赋值
  - 引入成员访问 `.`；引用接收者自动解引用在引用特性接入
  - struct 字段赋值要求可变 place
- [x] 144. struct 字段 `mut` 修饰
  - 字段语法 `pub mut name: T` / `mut name: T`，`mut` 只能位于 `pub` 之后、字段名之前
  - 字段默认不可变；`mut` 字段只有在可变 place（`let mut`/`mut` 参数/`&mut` place）中可赋值或取 `&mut`
  - 不可变绑定与共享借用不能修改任何字段（含 `mut` 字段）；非 `mut` 字段的赋值/复合赋值/可变借用报错
  - 字段 `mut` 不改变 struct 字面量构造、Copy/Move、零值、布局与 `@repr(c)` ABI
  - HIR、LLVM codegen、正向/负向/边界测试

### 4.2 枚举
- [x] 58. `type Name enum { ... }` 声明
  - 引入 `enum` 关键字、逗号分隔变体与尾随逗号
  - 变体名在 enum 内唯一检查
  - 默认判别值按变体数量选最小整数宽度；数值不暴露且不得依赖，具体布局不暴露
  - 空 enum 为不可构造类型、单变体 enum 可省略 tag 的语义
  - enum 零值为第一个变体的零值（递归判定；负载无零值则 enum 无零值）
- [x] 59. 单元变体声明与构造
  - 单元变体声明与构造 `Enum::Variant`（复用 `::` 路径）
- [x] 60. 带负载变体声明与构造
  - 带负载变体 `Variant: T` 与构造 `Enum::Variant(expr)`
  - 禁止 `Variant: ()`（无负载必须写单元变体）
  - enum 构造始终使用 `()`；多字段语义使用具名 struct 负载
- [x] 61. 元组负载变体
  - 元组负载变体 `Variant: (A, B)` 与构造 `Enum::Variant((a, b))`
- [x] 62. enum 显式判别值
  - 引入变体 `= Integer` 语法 `Variant = Integer`
  - 仅单元变体可用；判别值唯一且可表示
  - 显式判别值存储；具体数值与布局不暴露

### 4.3 `match` 与模式
- [x] 63. `match` 表达式
  - 引入 `match` 关键字、`=>` 分支与 `,` 分隔
  - 被匹配表达式与分支同类型
  - 穷尽性检查覆盖全部变体及带负载变体子模式
- [x] 64. `_` 通配模式
  - `_` 通配模式
- [x] 65. 字面量模式
  - 字面量模式（整数/浮点/字符/字符串/布尔）
- [x] 66. 元组模式与空元组模式
  - 元组模式与空元组模式 `()`
- [x] 67. 单元变体模式
  - 单元变体模式，必须全路径 `Enum::Variant`
- [x] 68. 带负载变体模式
  - 带负载变体模式 `Enum::Variant(p)`（单子模式匹配整个负载值）
  - 元组负载模式 `Enum::Variant((a, b))`
  - 变体构造参数不匹配报错
- [x] 69. 模式裸标识符绑定
  - 模式裸标识符为不可变新绑定；禁止 `mut` 绑定

## 5. 属性与核心错误类型 **[基础→进阶]**

- [x] 70. 属性语法与校验
  - 引入 `@` 属性语法 `@name` / `@name(arg)`
  - 只能位于顶层 `fn`/`const`/`type` 且在 `pub` 之前
  - 校验未知属性名、参数不匹配、目标不匹配报错（覆盖普通属性与 C 互操作属性）
- [x] 71. `@must_use` 类型属性
  - 仅顶层 `type` 定义可用
  - 丢弃 `@must_use` 类型值报错（表达式语句未绑定/返回/传播/传参/match）
- [x] 72. `Option<T>` 枚举声明
  - `Option<T>` 枚举声明（`None`/`Some: T`、零值 `None`、标注 `@must_use`）
  - 用于“可能没有”语义
- [x] 73. `Result<T, E>` 枚举声明
  - `Result<T, E>` 枚举声明（`Ok`/`Err`、零值 `Ok(T 零值)`、标注 `@must_use`）
  - 错误类型 `E` 为普通类型（无专门错误枚举语法）
- [x] 74. `Ordering` 枚举声明
  - `Ordering` 枚举声明（`Less`/`Equal`/`Greater`、零值 `Less`）
- [x] 75. `let _ = expr` 显式丢弃绑定
  - 引入 `_` 丢弃绑定 `let _ = expr`；可放弃任意值

## 6. 函数类型与函数值 **[基础→进阶]**

- [x] 76. 函数类型 `(T, U) -> R`
  - 引入函数类型语法 `(T, U) -> R`；必须写返回类型；零参数 `() -> R`、返回 `unit` 写作 `-> unit`
  - 函数类型零值：返回 `R` 零值的占位函数（`R` 无零值则函数类型无零值）
- [x] 77. 函数一等值
  - 函数一等值：存入变量、作为参数/返回值、放入元组/数组/struct 字段

## 7. trait、impl、关联项与运算符 **[进阶]**

### 7.1 trait 声明
- [x] 78. `trait` 声明
  - 引入 `trait` 关键字与 trait 体
  - 允许无 `self` 接收者的关联函数声明（如 `fn from(x: T) -> Self`）
  - 禁止 trait 中的 `static` 关键字/字段式类成员
  - 无继承：trait 仅通过父 trait 声明组合
- [x] 79. 方法接收者 `self: Self` / `self: &Self` / `self: &mut Self`
  - 引入 `self`/`Self` 关键字与接收者 `self: Self` / `self: &Self` / `self: &mut Self`
  - 带接收者的方法必须把 `self` 作为第一个参数，类型只能是 `Self`/`&Self`/`&mut Self`；无 `self` 的函数是关联函数
  - `self`/`Self` 只在 trait/impl 方法/约束合法，其他位置报错
- [x] 80. trait 默认方法实现块
  - trait 默认方法实现块
  - 默认方法内按名字调用当前 trait 方法
- [x] 81. 关联类型 `type Item [: Bounds]`
  - 引入 trait 内 `type` 项与 bounds：`type Item [: Bounds]`
- [x] 82. 关联常量 `const NAME: Type [= Expr]`
  - 引入 trait/impl 内 `const` 项：`const NAME: Type [= Expr]`
- [x] 83. 父 trait 声明 `trait Ord: PartialOrd & Eq`
  - 父 trait 声明 `trait Ord: PartialOrd & Eq`，复用 `&` 作为约束连接

### 7.2 impl、关联项与一致性
- [x] 84. `impl Trait for Type { ... }` 声明
  - 引入 `impl` 关键字与 `impl Trait for Type { ... }` 声明，复用 `for` 关键字语法位置
  - 必须实现全部必需项、可省略默认项
  - 实现未声明项报错、impl 中的方法与关联函数必须带实现体
  - 支持泛型参数与 `where` 约束（见泛型章节）
- [x] 85. `impl Type { ... }` 固有方法与关联函数
  - 引入固有 impl 语法 `impl Type { ... }`，块内可定义带 `self` 接收者的固有方法和无 `self` 接收者的关联函数（如 `Type::new(...)`）
  - 固有 impl 只能为当前包定义的类型编写；同一类型同名固有方法/关联函数不得重复定义
  - 固有 impl 仅包含方法与关联函数（`fn`），不含关联类型与关联常量；所有项必须有实现体
  - `Self` 表示被实现的类型；支持泛型参数与 `where` 约束
- [x] 86. 关联函数声明与调用
  - trait 中的无 `self` 函数为关联函数（如 `fn from(x: T) -> Self`）
  - 关联函数调用：`Trait::func(args)` 调用 trait 关联函数，`Type::func(args)` 调用固有关联函数，`Self::func(args)` 在 impl/默认方法体内按当前类型解析
  - 关联函数不能通过 `x.func(args)` 方法语法调用（无接收者）
  - 关联函数缺失/歧义诊断指出候选 trait 与缺失约束
- [x] 87. 关联项访问 `Self::associated` 与 `Self::Item`
  - 关联项访问 `Self::associated` 与 `Self::Item`
- [x] 88. 方法调用与完全限定调用
  - 方法调用 `x.m(args)` 与接收者自动解引用
  - 同名方法解析优先固有方法，其次 trait 方法
  - 多候选同名方法必须完全限定调用 `Trait::method(receiver, args...)`
  - 调用其他 trait 方法需要作用域内约束已知或完全限定
  - 方法缺失/歧义诊断包含候选 trait 与缺失约束
- [x] 89. trait 实现一致性：孤儿规则与重叠检查
  - 孤儿规则：trait 或 type 至少一个在当前包
  - 全局重叠/唯一性检查（基础版；泛型 impl 重叠在泛型章节扩展）
  - 禁止特化优先级
  - 标准库 blanket impl 不与其他包 impl 冲突
  - 用户不得为内建类型覆盖标准库 trait 实现（孤儿规则 + 标准库独占）
  - 标准库实现遵守孤儿规则

### 7.3 运算符 trait 化
- [x] 90. 算术运算符 trait 化
  - `Add`/`Sub`/`Mul`/`Div`/`Rem` 声明与调用绑定
  - 标量/基础类型运算符 trait 实现归属标准库（适用于所有运算符 trait）
- [x] 91. 位运算符 trait 化
  - `BitAnd`/`BitOr`/`BitXor`/`Shl`/`Shr` 声明与调用绑定
- [x] 92. 一元运算符 trait 化
  - `Neg`/`Not` 声明与调用绑定
- [x] 93. 相等比较 trait 化
  - `PartialEq`/`Eq` 声明与 `!=` 作为否定
- [x] 94. 顺序比较 trait 化
  - `PartialOrd`/`Ord` 声明与 `Ordering`、比较链非结合限制
- [x] 95. 用户类型索引 trait `Index`
  - 用户类型索引 trait `Index`：关联类型 `Output`、`index` 返回 `usize`、返回值为原则
  - 内建数组/元组/`str` 索引为语言内建表达式、不经过 `Index` trait
- [x] 96. 复合赋值运算符
  - 引入 `+= -= *= /= %= &= |= ^= <<= >>=` token
  - 要求可变 place、对应二元 trait、单次求值

## 8. 泛型 **[进阶]**

- [x] 97. 泛型函数
  - 引入类型参数列表 `<T>` 语法与统一 turbofish 泛型实参 `::<...>` 语法
  - 类型位置与表达式位置统一写作 `Vec::<i32>` / `Buffer::<8>`、`f::<i32>(x)`（类型声明参数仍为 `<T>`）
  - 泛型参数推导：调用/构造时按实参类型与约束推导类型实参；泛型实参数目/种类不匹配检查；不引入 `infer` 语法
  - 单态化：不同实参组合独立实例；无运行时类型信息、无 `dyn`/trait 对象/虚表/动态分发
  - 引用可作泛型函数参数实参（如 `fn f<T: Show>(x: &T)`）；实例化后引用不得进入存储位置（`Option::<&T>`/`Vec::<&T>` 非法，与 E2 检查联动）
  - 前置实现：跨包引用改为显式符号引用（包路径 + 名字），替代直接持有其他包的 `*hir.Function`/`*hir.Const` 等节点；codegen 经程序符号表解析，为 trait/impl 一致性、孤儿规则与泛型单态化做准备；引入类型上下文（`TypeContext` 驻留与规范化），统一泛型实参与 `std::meta::struct_of`/`enum_of` 的类型身份判定，替代 `*types.Nominal` 指针相等
  - HIR、LLVM codegen、正向/负向/边界测试
- [x] 98. 泛型结构体
  - 类型参数用于 struct 声明与字段类型
  - 实例化、单态化、布局与 LLVM codegen
  - 正向/负向/边界测试
- [x] 99. 泛型枚举
  - 类型参数用于 enum 声明与变体负载
  - 实例化、单态化、判别值/负载布局与 LLVM codegen
  - 正向/负向/边界测试
- [x] 100. 泛型方法
  - trait/impl/固有方法与关联函数支持类型参数
  - 单态化与 LLVM codegen
  - 正向/负向/边界测试
- [x] 101. 泛型 trait
  - trait 声明支持类型参数
  - 实例化、单态化与 LLVM codegen
  - 正向/负向/边界测试
- [x] 102. 泛型约束与 `where` 子句
  - 引入类型参数上的 bounds `<T: Trait>` 与 `&` 组合约束 `Trait1 & Trait2`
  - 父 trait 方法在子 trait 约束下可用
  - 引入 `where` 关键字与 `where Type: Bounds` 子句
  - 约束在调用点/实例化点检查、不满足诊断指出缺失实现
  - 禁止关联类型等式约束（如 `Iterator::<Item = T>`）与约束求解递归回溯
  - 单态化、LLVM codegen 与正向/负向/边界测试
- [x] 103. 泛型 impl 与一致性
  - 泛型 impl 与孤儿/重叠规则联动
  - 泛型固有 impl 同样受当前包类型约束与同名唯一性检查
  - 单态化、LLVM codegen 与正向/负向/边界测试

## 9. 编译期求值、`const` 泛型与类型体操 **[进阶→高级]**

### 9.1 `const` 求值与编译期分支
- [x] 104. 编译期 `const` 求值
  - 编译期已知值集合：字面量/`const` 值/类型参数/`const` 参数/纯运算/纯函数结果
  - `const` 初始化完整求值与运行期内联；表达式位置 `const Expr` 一元前缀，优先级同 `!`/`-`
  - 块内 `const` 只能作表达式前缀，不存在局部 `const` 声明
  - 允许操作：字面量、常量运算、控制流、调用参数全已知的本语言纯函数
  - 允许构造元组/数组/struct/enum 值
  - 允许类型别名与类型构造
  - 禁用 `@import` 外部函数、IO、分配/allocator/arena
  - 禁用依赖运行期值、`panic`、任何 trap
  - 禁止直接/间接编译期递归：编译期调用图必须无环或深度硬上限报错
  - 禁止源码生成/宏展开/第二套元语言
  - 求值失败提供源码位置与原因、结果完全确定（不依赖随机/地址/未指定顺序）
  - 类型检查、HIR 常量折叠、无运行期求值代码、正向/负向/边界测试
- [x] 105. `const` 泛型参数 `<const N: Type>`
  - 引入 `const` 泛型参数 `<const N: Type>` 语法
  - const 泛型实参推导与显式 turbofish 传参
  - 用于数组长度等编译期整数表达式（如 `type Buffer<const N: usize> struct { data: [N]u8 }` 与 `Buffer::<4>`）
  - 单态化、LLVM codegen 与正向/负向/边界测试
- [x] 106. `if const` 编译期分支
  - 引入 `if const cond { A } else { B }` 语法
  - 未选分支编译期删除且不参与类型检查、分支无需类型一致
  - 组合编译期条件必须括号 `if const (A && B)`
  - 普通 `if`（包括条件为常量或 const 绑定变量）仍按运行期分支检查两分支类型
  - 编译期删除、LLVM codegen 与正向/负向/边界测试

### 9.2 条件类型与类型值
- [x] 107. 类型值
  - 类型名作为编译期值：`type` 编译期专用类型、`const T: type`、类型值存入常量
  - 类型别名右侧 `const` 表达式求值出类型值
  - 类型值引用：简单类型名直接写（如 `i32`），泛型类型使用 turbofish（如 `Result::<i32, str>`）
  - 编译期值与类型值不得出现在运行期位置
  - 类型检查、编译期求值与正向/负向/边界测试
- [x] 108. 条件类型
  - `fn choose<const COND: bool>() -> type` 条件类型返回与 `type A = const choose::<true>()`
  - 条件类型能力：`if const` + `has_trait`/内省谓词（未选分支不参与类型检查）
  - 类型检查、编译期求值、无运行期代码与正向/负向/边界测试

### 9.3 类型体操与 `std::meta`
- [ ] 109. `TypeSet` 编译期类型集合与运算
  - `TypeSet` 编译期类型集合与 `T1 | T2` / `T1 & T2` 运算（复用 `|`/`&`，仅限编译期）
  - 联合类型能力：`TypeSet` 的 `|`；交叉类型能力：`TypeSet` 的 `&` / `Bounds` 中的 `&`
  - 类型值/`TypeSet`/`Seq::<T>` 仅限编译期上下文，用于运行期类型报错
  - 类型体操禁止编译期递归、拒绝无法有限步归约的计算（非图灵完备）
  - 不支持结构类型/模板字面量类型/声明合并/递归类型级程序
  - 类型检查、编译期求值与正向/负向/边界测试
- [ ] 110. `Seq::<T>` 编译期序列类型
  - `Seq::<T>` 编译期序列类型与内建索引 `s[i]`
  - 编译期 `for` 遍历
  - 索引访问类型能力：内省 + 编译期元组/数组索引
  - 类型检查、编译期求值与正向/负向/边界测试
- [ ] 111. `std::meta` 类型内省 API
  - `std::meta::name_of(T: type) -> str`
  - `std::meta::size_of(T: type) -> usize`
  - `std::meta::align_of(T: type) -> usize`
  - `std::meta::fields_of(T: type) -> Seq::<(str, type)>`（按声明顺序）
  - `std::meta::variants_of(T: type) -> Seq::<(str, type)>`（单元变体负载为 `()`）
  - `std::meta::has_trait(T: type, Tr: type) -> bool`
  - `std::meta::members_of(S: TypeSet) -> Seq::<type>`
  - `keyof` 能力：`fields_of` / `variants_of`
  - `std::meta` 只读、不能修改已有类型或 trait 实现
  - 类型级计算不得影响运行期行为、不生成函数/代码
  - 标准库内建声明与编译期限定
  - 类型检查、编译期求值与正向/负向/边界测试
- [ ] 112. `std::meta` 类型构造 API
  - `std::meta::struct_of<const N: usize>(fields: [N](str, type)) -> type`
  - `std::meta::enum_of<const N: usize>(variants: [N](str, type)) -> type`
  - 生成名义类型与调用点规范化规则（同实例同输入同类型）
  - 输入非法报错
  - 映射类型能力：编译期函数遍历 `fields_of` 并调用 `struct_of`/`enum_of`
  - 类型检查、编译期求值与正向/负向/边界测试

## 10. 所有权、借用、Drop、闭包捕获与 Arena **[高级]**

### 10.1 Copy 与 Move
- [x] 113. `Copy` trait 与复制语义
  - `Copy` marker trait 声明与 `impl Copy for T {}` 语法
  - `Copy` 结构条件检查：字段/负载/元素全为 `Copy`；与 `Drop` 互斥在 `Drop` 特性中一并验收
  - 内建 `Copy` 类型清单与聚合类型显式 `impl Copy`（整数/浮点/bool/元组/数组/`()` 等；元素全 Copy 时元组/数组可 Copy）
  - Copy 类型赋值/传参/返回/聚合构造按位复制
  - 编译器只特殊识别 `Copy`/`Drop`/`Try` 的语义，其他 trait 不赋予特殊语义
  - HIR、LLVM codegen、正向/负向/边界测试
- [x] 114. Move 与部分移动/重新初始化
  - 所有类型默认 Move 语义（含 `str` 作为首个拥有型 Move 类型、`Clone` 显式复制）
  - 非 Copy 赋值/传参/返回/聚合构造移动
  - 移动后源位置未初始化、再次读取/移动报错
  - 仅 `mut` 绑定可重新初始化恢复使用
  - 部分移动：字段/元素移动后整体不可用、未移动字段仍可访问
  - 整体重新初始化恢复可用
  - 无用户自定义移动/复制构造；`Clone` 是显式方法不改变移动语义
  - 无运行时 GC，所有权静态管理
  - HIR、LLVM codegen、正向/负向/边界测试

### 10.2 引用类型与借用表达式
- [x] 115. 引用类型与借用表达式
  - 引用类型语法 `&T` / `&mut T`，单层借用视图
  - 禁止 `&&T`、`& &T`、`&mut &T` 等嵌套引用类型
  - 引入借用表达式语法 `&place` / `&mut place`，复用 `&`/`mut`
  - 对引用再取引用是重借用，不形成嵌套引用类型
  - `place` 只能是变量/字段/数组元组元素/解引用结果；禁止对临时值取引用
  - HIR、LLVM codegen、正向/负向/边界测试

### 10.3 Drop
- [x] 116. Drop trait 与 Drop 语义
  - `Drop` trait 声明 `trait Drop { fn drop(self: &mut Self) }`
  - Drop 与 Copy 互斥（含 Copy 结构条件拒绝 Drop 类型）
  - 移动不触发 `Drop`、重新初始化先 Drop 旧值
  - 作用域结束静态插入 `drop` 调用、每个已初始化值恰好 drop 一次
  - 局部变量/参数按声明顺序逆序 Drop；struct 字段按声明顺序；元组按元素顺序、数组按索引递增；enum 只 Drop 活跃变体负载；同作用域先 Drop 当前块绑定，再 Drop 外层块捕获绑定
  - `return` 提前返回按正常路径 Drop；`?` 引入的提前返回路径在 `?` 特性中一并验收
  - trap/panic 不执行任何 `Drop`、无栈展开
  - HIR、LLVM codegen、正向/负向/边界测试

### 10.4 借用检查与引用不逃逸
- [x] 117. 借用检查规则
  - 多重 `&T` 共存、`&mut T` 独占（禁止其他借用/读写/移动）
  - NLL 式最后使用点借用区域
  - `&T` 为 `Copy` 且复制出的引用仍是共享借用别名、`&mut T` 非 `Copy`
  - `&mut T` 作为函数实参自动重借用（不移动原引用直到调用返回）
  - `&mut T` 弱化为 `&T` 的隐式转换
  - 借用期间所有者不得被移动或 `Drop`
  - 借用的可变性规则与字段修改 place 规则联动
  - 借用冲突报错指出具体冲突项
  - 语义分析、HIR、LLVM codegen、正向/负向/边界测试
- [x] 118. 引用不逃逸规则 E1–E7
  - E1 引用允许出现的位置（局部绑定、函数/方法/函数类型参数、临时表达式、调用实参）
  - E2 引用禁止位置（返回类型、struct 字段、enum 负载、元组/数组元素、类型别名、`const` 类型、模块级声明）
  - E2 扩展：`Option::<&T>`、`[&T]`、引用字段、引用负载均报错
  - E3 捕获引用的闭包不得返回、存入字段/容器/全局或逃逸当前函数
  - E4 只捕获所有权值的闭包可返回/存储/传参
  - E5 传给函数的引用仅在调用期间有效、被调函数不得保存
  - E6 借用区域必须完全落在被引用值存活词法作用域内
  - E7 受限值不能跨线程/跨 FFI 保存
  - 跨函数长期数据三路径：所有权值、arena 句柄、作用域回调
  - 无生命周期语法
  - 语义分析、诊断定位与正向/负向/边界测试

### 10.5 闭包捕获
- [x] 119. 闭包：函数字面量、捕获与代码生成
  - 引入 `fn(...) [-> T] { ... }` 表达式形式
  - 闭包类型即显式函数类型、调用语法统一；表示为函数指针 + 可选捕获环境
  - 只读且 `Copy` 的按值复制捕获
  - 只读且非 `Copy` 的共享借用捕获
  - 需要修改时的可变借用捕获
  - 被移动/消费/返回时的移动捕获
  - 捕获方式按最小权限静态决定；捕获引用闭包受 E3 限制，所有权闭包可逃逸
  - 回调通过函数类型参数传递、无 `Fn`/`FnMut`/`FnOnce` trait
  - HIR、LLVM codegen、正向/负向/边界测试

### 10.6 Arena 与 Handle
- [ ] 120. `Arena::<T>` 与 `Handle::<T>` 类型与表示
  - `Arena::<T>` 拥有型值类型、零值为空 arena
  - 显式容量创建无隐式分配；无隐式 arena 释放
  - 容器统一契约：显式分配来源、值/回调访问、引用不逃逸；迭代器只产出值/句柄/索引
  - 其他容器 `Vec::<T>`/`Map::<K,V>`（后续扩展）遵守同一契约
  - `Handle::<T>` 不透明 Copy 值类型；可存储/传参/返回/作字段；无零值（`let h: Handle::<T>` 报错）；不能解引用、不包含内存能力；可跨函数/跨结构体传递且无需生命周期标注；不透明表示包含 arena 身份与槽位
  - HIR、LLVM codegen、正向/负向/边界测试
- [ ] 121. `Arena::new` 与 `alloc`/`try_alloc`
  - 引入显式容量参数契约 `Arena::new(cap: usize) -> Arena::<T>`（固有关联函数）
  - `Arena::alloc(self: &mut Self, value: T) -> Handle::<T>` 移动值入 arena
  - `alloc` 容量耗尽确定性 trap；`try_alloc -> Option::<Handle::<T>>` 不 trap
  - HIR、LLVM codegen、正向/负向/边界测试
- [ ] 122. `Arena::with` 与 `with_mut`
  - `Arena::with<R>(&self, h: &Handle::<T>, f: (&T) -> R) -> R`
  - `Arena::with_mut<R>(&mut self, h: &Handle::<T>, f: (&mut T) -> R) -> R`
  - 回调引用受 E1–E7 限制、只能回调内使用、回调只能返回所有权值
  - 句柄携带 arena 身份与槽位、`with`/`with_mut` 校验归属与有效性 trap
  - HIR、LLVM codegen、正向/负向/边界测试
- [ ] 123. `Arena::clear` 与句柄失效
  - `Arena::clear` 按分配逆序 Drop 存活值并回收槽位
  - clear 后旧句柄失效再访问 trap；Arena 自身 Drop 等同 `clear`
  - HIR、LLVM codegen、正向/负向/边界测试

## 11. 错误传播与转换 **[进阶]**

- [x] 124. `From<T>`/`Into<T>` 转换 trait 与 blanket impl
  - `From<T>` trait 声明（`fn from(x: T) -> Self`，关联函数）与恒等/显式转换要求
  - `Into<T>` trait 声明（`fn into(self: Self) -> T`）及 `From` 的 blanket impl
  - HIR、LLVM codegen、正向/负向/边界测试
- [x] 125. `?` 传播与 Try 协议
  - 引入 `?` token 后缀语法 `Expr?` 与最高优先级；不是三元运算符
  - `Result::<T, E1>`：`Ok(v)` 求值为 `v`，`Err(err)` 提前返回 `Err(From::from(err))`
  - `?` 要求当前函数返回 `Result::<_, E2>` 且 `E2: From::<E1>`（或 `E1 == E2`）
  - `Option::<T>`：`Some(v)` 求值为 `v`，`None` 提前返回 `None`，要求当前函数返回 `Option::<_>`
  - 禁止跨 `Result`/`Option` 传播（各自只在对应返回类型函数中）
  - `Try` trait 声明并由编译器识别 `?` 协议：关联类型 `Output`/`Residual`、方法 `branch(self: Self) -> Result::<Self::Output, Self::Residual>` 与 `from_residual(residual: Self::Residual) -> Self`；`Result`/`Option` 提供内建实现，用户类型也可实现 `Try` 扩展 `?`（失败残差经 `From` 转换为当前函数返回类型的 `Residual` 后调用 `from_residual`）
  - `?` 提前返回是正常返回路径、局部值正常 Drop
  - HIR、LLVM codegen、正向/负向/边界测试

## 12. 全局变量与语言侧 C 互操作 **[高级]**

- [x] 126. 顶层 `let` 全局变量
  - 顶层 `let [mut] NAME: [Type] [= Expr]` 声明运行期全局变量；与顶层 `fn`/`const`/`type` 共享命名空间，支持 `pub`、路径、`use` 与局部变量遮蔽；顶层不允许 `let _`
  - `: Type` 与 `= Expr` 至少一个；初始化器必须是编译期常量表达式并在 `main` 前静态初始化；省略初始化器使用零值，无零值报错；无运行期初始化函数与初始化顺序
  - 全局变量类型必须是 `Copy` 类型；禁止引用、`unit`、`str`、`Handle` 与 `Drop`/非 Copy 类型；读取全局变量是复制而非 move
  - `let` 全局只读；`let mut` 支持整体赋值、`mut` 字段赋值、下标赋值与复合赋值；禁止对全局变量（含字段/元素）取 `&` / `&mut`
  - 全局变量不是编译期已知值，不得用于 `const` 上下文或作为其他全局变量的初始化器引用；全局变量不执行 `Drop`，无退出析构；闭包按名字直接访问而非捕获
  - 属性解析、名称解析、类型检查、HIR、LLVM codegen 与正向/负向/边界测试
- [x] 127. `@import`/`@export` 外部函数与标量 ABI
  - `@import(c_symbol) fn ...` 外部 C 函数声明（必须无函数体）
  - `@export(c_symbol) fn ... { ... }` 指定 C 符号导出
  - `@export` 与 `@import` 互斥、`@export` 与 `pub` 正交
  - `@import`/`@export` 函数可取地址并作为函数指针参数传递
  - C ABI 标量类型映射：定长整数、`usize`/`isize`、`f32`/`f64`、`bool`
  - 函数指针跨 ABI 只能指向 ABI 兼容签名函数
  - 属性解析、类型检查、HIR、LLVM codegen、链接与正向/负向/边界测试
- [x] 128. `@import(c_symbol) let NAME: T` 外部 C 只读全局绑定
  - `@import(c_symbol) let NAME: T` 外部 C 只读全局绑定（仅不可变顶层 `let`、必须无初始化器且显式类型）
  - 类型必须是 ABI 兼容的 `Copy` 标量类型；使用原始 C 符号名、每次读取重新加载，LLVM 侧不得标记为常量
  - 属性解析、类型检查、HIR、LLVM codegen 与正向/负向/边界测试
- [x] 129. `@repr(c) type Name struct { ... }` C ABI 布局声明
  - `@repr(c) type Name struct { ... }` C ABI 布局声明（只允许 struct、参数只支持 `c`）
  - 按 C ABI 布局（声明顺序 + C 对齐）
  - `@repr(c)` struct 映射与跨 ABI 使用检查
  - 属性解析、类型检查、HIR、LLVM codegen 与正向/负向/边界测试
- [x] 130. `@opaque type Name` 不透明外部类型
  - `@opaque type Name` 无主体不透明外部类型
  - 不可构造/解引用/访问字段
  - 映射为指针宽度句柄
  - 属性解析、类型检查、HIR、LLVM codegen 与正向/负向/边界测试
- [x] 131. ABI 边界类型与禁止项
  - `unit` 仅可作返回类型并映射 C `void`
  - `&T`/`&mut T` 参数映射为指向 `T` 的指针、仅调用期间有效
  - `str` 参数映射为只读 UTF-8 视图 `(const char*, usize)`、非 NUL 结尾、仅调用期间有效
  - FFI 信任边界契约：C 侧不得保存仅调用期间有效的指针
  - 禁止 ABI 返回引用或任何含引用类型
  - 禁止 ABI 返回或按值传递 `str`
  - 禁止普通 struct/enum/元组/数组按值跨越 ABI
  - 禁止闭包值跨越 ABI
  - 引用不得出现在 ABI 返回/存储位置（与引用不逃逸联动）
  - 无裸指针语法、C 指针仅在 ABI 边界出现
  - 类型检查、HIR、LLVM codegen 与正向/负向/边界测试

## 13. 标准库 **[基础→进阶]**

### 13.1 模块与 prelude
- [x] 132. `std::prelude` 自动导入与标准库根目录
  - `std::prelude` 自动导入每个包（`Option`/`Result`/常用 trait/`panic`/基础类型 trait 实现）
  - `Option::<T>`/`Result::<T, E>`/`Ordering` 在 `std` 中声明并导出到 prelude
  - 标准库根目录与项目根解耦：`Options` 区分项目根、std 根与预导入路径，支持标准库随编译器分发而非依赖项目目录下的 `std/`
  - 包加载、分析、HIR、codegen 与正向/负向/边界测试
- [x] 133. 标准库模块划分与边界约束
  - 最小模块划分：`std::prelude`、`std::meta`、`std::io`
  - 标准库用本语言编写、仅少数内建由编译器声明在 `std`
  - 不得提供隐式分配、不得提供全局可变状态
  - 不得提供 RTTI/运行期反射（`std::meta` 仅编译期）
  - 标准库受全部语言保证约束
  - 库函数/标准库可恢复失败返回 `Result`/`Option`；无检查 API 显式命名并说明 trap 条件/文档化
  - 分析与正向/负向/边界测试
- [x] 134. `panic(msg: str)` 标准库函数
  - `panic(msg: str)` 标准库函数声明（`std::prelude` 可见、唯一 panic 入口，唯一声明在 `std`）
  - 立即终止、不展开栈、不执行任何 `Drop`、不可捕获/恢复
  - 无 `throw`/`catch`/`try` 块、无 unwind/析构展开
  - 声明、HIR、LLVM codegen 与正向/负向/边界测试

### 13.2 最小输出
- [x] 135. `std::io::print`
  - `std::io::print(s: str)` 通过 `@import` 绑定外部输出能力
  - 声明、HIR、LLVM codegen、链接与正向/负向/边界测试
- [x] 136. `std::io::println`
  - `std::io::println(s: str)`
  - 声明、HIR、LLVM codegen、链接与正向/负向/边界测试

### 13.3 核心 trait、基础类型实现与迭代协议
- [x] 137. `Clone` trait 与基础类型实现
  - `Clone` trait 声明（`fn clone(self: &Self) -> Self`）
  - `str` 等 Move 类型与基础类型实现 `Clone`
  - 声明、HIR、LLVM codegen 与正向/负向/边界测试
- [x] 138. `Show`/`Debug` trait 与基础类型实现
  - `Show` trait 声明（`fn show(self: &Self) -> str`）
  - `Debug` trait 声明（`fn debug(self: &Self) -> str`）
  - 整数/浮点/`bool`/`str`/元组/数组/`()` 实现 `Show`/`Debug`
  - 声明、HIR、LLVM codegen 与正向/负向/边界测试
- [x] 139. `str` 标准库操作
  - `str` 基本操作通过标准库 trait/方法提供（无内建 `str` 索引或拼接语法）
  - 声明、HIR、LLVM codegen 与正向/负向/边界测试
- [x] 140. 基础类型比较与运算符 trait 实现
  - 整数/浮点/`bool`/`str`/元组/数组/`()` 实现 `PartialEq`/`Eq`/`PartialOrd`/`Ord`
  - 整数/浮点实现算术与位运算 trait；`bool` 等实现对应逻辑/一元 trait
  - 行为与类型规范一致，含 HIR、LLVM codegen 与正向/负向/边界测试
- [x] 141. `Iterator`/`IntoIterator` 与 `for-in`
  - `Iterator` trait 声明（`type Item; fn next(self: &mut Self) -> Option::<Self::Item>`）
  - `IntoIterator` trait 声明（`type Iter: Iterator; fn into_iter(self: Self) -> Self::Iter`）
  - 引入 `in` 关键字：`for x in iter` / `for mut x in iter`，迭代变量默认不可变
  - `for-in` 脱糖：`IntoIterator::into_iter` + 循环 `Iterator::next`
  - `Some(x)` 执行循环体/`None` 结束；`for-in` 结果类型为 `unit`、只允许 `break;`
  - 数组 `[N]T` 的 `IntoIterator` 按值产出元素（移动/复制），不借出引用元素
  - 声明、HIR、LLVM codegen 与正向/负向/边界测试

## 14. 编译开关与运行期检查 **[进阶]**

- [ ] 142. `--no-panic` 编译开关
  - 编译开关经 `config.Options` → `driver.Session` → analyzer/codegen/`compile.Backend` 贯通，CLI 支持 `--no-panic` flag
  - 任何可达 `panic` 调用编译错误（含函数指针可达性分析）
  - 不影响 trap、可与 `--unchecked` 组合且不改变静态检查
  - CLI、分析与正向/负向/边界测试
- [ ] 143. `--unchecked` 编译开关
  - 编译开关经 `config.Options` → `driver.Session` → analyzer/codegen/`compile.Backend` 贯通，CLI 支持 `--unchecked` flag
  - 关闭运行期整数溢出与数组/元组边界检查
  - 整数溢出改为二补码 wrapping（按模 `2^N`）
  - 移位量按位宽取模
  - 数组/元组越界仍确定性终止、不得产生隐蔽越界读写
  - `--unchecked` 下除零/取余零/浮点转整数越界/arena 失效仍始终 trap
  - 不关闭任何编译期保证、所有权、借用与类型检查
  - 默认构建开启全部检查、无关闭静态检查的开关、无忽略未使用变量开关；默认模式运行期检查以确定性 trap 实现（各运算/下标/arena 规则分别在其特性中生成），默认 trap 清单（整数溢出/移位越界/除零/取余零/最小负数除 `-1`/浮点转整数越界/数组元组越界/arena 失效或耗尽/`panic`）保持确定性 trap
  - CLI、codegen 与正向/负向/边界测试

## 15. 编译器实现遗留 **[工程任务，非语言特性验收]**

> 以下事项不改变语言语义、不计入语言特性验收；在依赖它们的语言特性落地前一并完成。

- [x] 工程 1. 诊断增加 severity（error/warning）、类别（G1–G15）与 notes/suggestions 输出，在出现 warning 类诊断前完成分类
- [ ] 工程 2. 按包保留独立分析与符号边界，支持增量编译；分包 LLVM module、目标文件与跨包外部符号链接已实现（每个非空 LIR 包生成独立 module 与目标文件），剩余增量化与独立分析/符号边界
