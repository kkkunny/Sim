# 语法（确定性 EBNF）

> 约定：`{ x }` 表示重复 0 次或多次，`[ x ]` 表示可选，`x { "," x }` 等的分隔符按字面量。
> `Sep` 表示语句/声明分隔符：换行（NEWLINE）或 `;`，二者等价且不承载语义（见
> [lexical.md](./lexical.md) 第 7 节）。`(* ... *)` 为说明注释。
> 本文法按 LL 可解析方式编写；需要有限前瞻（2 个 token）的位置是 `for` 表达式（见 3.2）。
> 唯一的局部歧义是类型实参 `TypeArg = Type | Expr`（见第 2 节）：解析器按实参逐个做
> “贪心优先”的有界候选解析（先把 `>`/`>>` 当作运算符，失败时再在同一实参上保守闭合），
> 并以闭合后的后继 token 是否合法确定唯一结果；候选带记忆化、深度与总尝试次数上限，
> 不进行任意上下文猜测。
> 控制流头部表达式中的 struct 字面量限制见 3.2。
> 解析器对一般语法嵌套深度设有确定性上限；超过上限时按 G1 报告错误（见
> [guarantees.md](./guarantees.md)），不会因过深嵌套崩溃或无限递归。类型实参消歧的深度与
> 总尝试次数上限独立按 G2 报告 `invalid-type-arguments`（见第 2 节）。

## 1. 文件与顶层声明

```ebnf
File        = { Sep } [ TopDecl { Sep TopDecl } [ Sep ] ] EOF ;

TopDecl     = { Attr } [ "pub" ] ( UseDecl | TypeDecl
                        | TraitDecl | ImplDecl | FnDecl | ConstDecl | LetDecl ) ;
Attr        = "@" Ident [ "(" Ident ")" ] ;

UseDecl     = "use" Path [ "as" ( Ident | "." ) ] ;

TypeDecl    = "type" Ident [ TypeParams ] [ TypeBody ] ;
TypeBody    = "=" TypeExpr
            | "struct" "{" [ FieldList ] "}"
            | "enum" "{" [ VariantList ] "}"
            | Type ;
TypeExpr    = Type | "const" Expr ;

FieldList   = Field { "," Field } [ "," ] ;
Field       = [ "pub" ] [ "mut" ] Ident ":" Type ;

VariantList = Variant { "," Variant } [ "," ] ;
Variant     = Ident [ ":" Type ] [ "=" Integer ] ;

TraitDecl   = "trait" Ident [ TypeParams ] [ ":" Bounds ] "{" [ TraitBody ] "}" ;
TraitBody   = TraitItem { Sep TraitItem } [ Sep ] ;
TraitItem   = FnSig [ Block ]
            | "type" Ident [ ":" Bounds ]
            | "const" Ident ":" Type [ "=" Expr ] ;

ImplDecl    = "impl" [ TypeParams ] TraitRef "for" Type [ WhereClause ] "{" [ ImplBody ] "}"
            | "impl" [ TypeParams ] Type [ WhereClause ] "{" [ InherentBody ] "}" ;
ImplBody    = ImplItem { Sep ImplItem } [ Sep ] ;
ImplItem    = ImplFn
            | "type" Ident "=" Type
            | "const" Ident ":" Type "=" Expr ;
InherentBody = ImplFn { Sep ImplFn } [ Sep ] ;
ImplFn      = "fn" Ident [ TypeParams ] "(" [ Params ] ")" [ "->" Type ] [ WhereClause ] Block ;

FnSig       = "fn" Ident [ TypeParams ] "(" [ Params ] ")" [ "->" Type ] [ WhereClause ] ;
FnDecl      = FnSig [ Block ] ;

ConstDecl   = "const" Ident ":" Type "=" Expr ;

LetDecl     = "let" [ "mut" ] Ident [ ":" Type ] [ "=" Expr ] ;

TypeParams  = "<" TypeParam { "," TypeParam } [ "," ] ">" ;
TypeParam   = Ident [ ":" Bounds ] | "const" Ident ":" Type ;

Bounds      = TraitRef { "&" TraitRef } ;
TraitRef    = Path [ "::" TypeArgs ] ;

WhereClause = "where" Constraint { "," Constraint } [ "," ] ;
Constraint  = Type ":" Bounds ;

Params      = Param { "," Param } [ "," ] ;
Param       = [ "mut" ] ( Ident | "self" ) ":" Type ;
```

说明：

- 顶层声明包括 `const`（编译期常量）、`let`（运行期全局变量）、`fn`、`type`、trait、
  impl 与 `use`；不存在隐式全局状态，可变全局状态只能通过顶层 `let mut` 显式声明。
- 顶层 `let` 声明程序级全局变量：`let` 只读，`let mut` 可变；`: Type` 与 `= Expr` 至少
  写一个，两者都省略是语法错误；顶层不允许 `let _`。初始化器必须是编译期常量表达式，省略
  初始化器时使用零值（无零值报错）；类型必须是 `Copy` 类型（见 [ownership.md](./ownership.md)）。
  全局变量在 `main` 前静态初始化，不执行 `Drop`，也不能取 `&`/`&mut`；它不是编译期已知
  值，不能用于 `const` 上下文。
- **所有命名类型定义统一以 `type` 开头**：
  - `type Name struct { ... }` 声明 struct；
  - `type Name enum { ... }` 声明 enum；
  - `type Name T` 声明名义新类型（包装底层类型 `T`）；
  - `type Name = TypeExpr` 声明类型别名（右侧可为 `const` 表达式求值出的类型，见
    [compile-time.md](./compile-time.md)）。
  `struct` / `enum` 只作为 `type` 定义中的种类关键字出现；`=` 只表示别名。
  `type` 定义必须有主体，唯一例外是 `@opaque type Name`（不透明外部类型，省略主体）；
  `@repr(c)` 要求主体是 `struct`。
- struct 的字段与 enum 的变体用 `,` 分隔（允许尾随逗号）；不提供匿名 `struct { ... }`
  类型。struct 字段可写 `mut` 修饰（`pub mut name: T` / `mut name: T`，`mut` 位于 `pub`
  之后、字段名之前），字段默认不可变；字段赋值与可变借用要求字段为 `mut` 且所在 place
  可变。
- enum 变体与 struct 字段同形：单元变体写 `Name`，带负载变体写 `Name: Type`（恰有一个
  负载值，类型为 `Type`）；多值负载用元组类型 `(A, B)`，多字段语义用具名 struct 类型。
  `Name: ()` 不允许（无负载直接写单元变体 `Name`）。
- `enum` 变体的 `= Integer` 仅允许单元变体（无负载），用于显式指定判别值（C ABI）；语义见
  [types.md](./types.md)。
- trait 的方法签名可带默认实现块；`impl Trait for Type` 与 `impl Type` 中的函数必须
  提供实现块。
- `impl Type { ... }` 是固有实现，只能包含方法与关联函数（`fn`）；`impl Trait for Type
  { ... }` 是 trait 实现，可包含方法、关联类型与关联常量。trait 中的函数项可以没有
  `self` 接收者而成为关联函数；调用时固有关联函数用 `Type::func(...)`，trait 关联函数用
  `Trait::func(...)`，固有方法用 `x.method(...)` 且优先于同名 trait 方法。
- `const` 声明只出现在顶层、trait/impl 项中；块内 `const` 只作为表达式前缀，不存在局部
  `const` 声明。顶层 `const` 必须有初始化器。
- **属性**：写在顶层 `pub` 之前，只允许出现在顶层 `fn` / `const` / `let` / `type` 声明上；
  当前内建属性：
  - `@import(c_symbol)`：仅用于无函数体的顶层 `fn` 或无初始化器的不可变顶层 `let`，声明
    绑定到外部 C 符号；
  - `@export(c_symbol)`：仅用于带函数体的顶层 `fn`，以指定 C 符号导出；
  - `@repr(c)`：仅用于 `type Name struct { ... }`，采用 C ABI 布局；参数只能是 `c`；
  - `@opaque`：仅用于无主体的 `type Name`，声明不透明外部类型；
  - `@must_use`：用于顶层 `type` 定义（struct/enum/名义新类型），该类型的值被丢弃而未
    处理时是编译错误（见 [errors.md](./errors.md)）。
  未知属性名、属性参数或目标不匹配都是编译错误。普通顶层 `fn` 必须有函数体，`@import`
  函数必须没有；顶层 `const` 必须有初始化器，`@import` 顶层 `let` 必须没有初始化器且不能
  带 `mut`。
- 外部声明与 ABI 规则见 [abi-backend.md](./abi-backend.md)。
- `self` 只能用于 trait/impl（含固有 impl）方法体内（作为接收者表达式）；`Self` 只能用于
  trait/impl 上下文与 trait 约束，出现在其他地方是编译错误。

## 2. 类型

```ebnf
Type        = "&" [ "mut" ] Type
            | "[" Expr "]" Type
            | "(" [ Type { "," Type } [ "," ] ] ")" [ "->" Type ]
            | Path [ "::" TypeArgs ] ;

TypeArgs    = "<" TypeArg { "," TypeArg } [ "," ] ">" ;
TypeArg     = Type | Expr ;   (* 语义：类型实参或编译期值实参 *)

Path        = ( Ident | "Self" ) { "::" Ident } ;
```

说明：

- `(` ... `)` 后跟 `->` 时是函数类型：`(T, U) -> R`，括号内是参数类型列表（可为空，如
  `() -> unit`）；函数类型必须写返回类型。
- 不跟 `->` 时：`()` 是空元组类型；`(T)` 等价于 `T`（不存在单元素元组类型）；
  `(T, U)` 是元组类型。
- `unit` 是特殊返回专用类型（无字面量），只能出现在函数/方法/函数类型的返回类型位置，
  且必须是唯一返回值；`()` 是空元组值/类型，不是 `unit`。
- 数组类型 `[N]T` 的 `N` 必须是编译期可求值的整数表达式（常量、字面量、const 泛型参数、
  `const` 表达式）。
- 引用类型只有一层：`&T` / `&mut T` 的被引用类型不能是引用。`&&T`、`& &T`、`&mut &T`
  等嵌套写法均报错（`&&` 在词法上仍是最长匹配的逻辑与 token）；引用不是多级指针，
  不存在多级引用。
- 类型位置不允许 `|` / `&` 组合：类型集合与约束组合只在编译期类型体操与 `Bounds` 中出现
  （D18）。
- 类型位置与表达式位置的显式泛型实参统一使用 turbofish `::<Args>`：类型实例写作
  `Vec::<i32>`、`Result::<i32, str>`，表达式调用写作 `f::<i32>(x)`（见 3.2）。
- 类型参数声明列表（`fn f<T>`、`type Name<T>`、`impl<T>`、`trait Tr<T>`）仍使用 `<...>`。

## 3. 表达式

### 3.1 优先级分层

```ebnf
Expr        = AssignExpr ;

AssignExpr  = OrExpr [ AssignOp AssignExpr ] ;      (* 右结合 *)
AssignOp    = "=" | "+=" | "-=" | "*=" | "/=" | "%="
            | "&=" | "|=" | "^=" | "<<=" | ">>=" ;

OrExpr      = AndExpr { "||" AndExpr } ;
AndExpr     = BitOrExpr { "&&" BitOrExpr } ;
BitOrExpr   = BitXorExpr { "|" BitXorExpr } ;
BitXorExpr  = BitAndExpr { "^" BitAndExpr } ;
BitAndExpr  = EqExpr { "&" EqExpr } ;
EqExpr      = RelExpr { ( "==" | "!=" ) RelExpr } ;
RelExpr     = ShiftExpr { ( "<" | "<=" | ">" | ">=" ) ShiftExpr } ;
ShiftExpr   = AddExpr { ( "<<" | ">>" ) AddExpr } ;
AddExpr     = MulExpr { ( "+" | "-" ) MulExpr } ;
MulExpr     = UnaryExpr { ( "*" | "/" | "%" ) UnaryExpr } ;

UnaryExpr   = ( "!" | "-" | "+" | "*" | "&" [ "mut" ] | "const" ) UnaryExpr
            | PostfixExpr ;

PostfixExpr = Primary { Postfix } ;
Postfix     = "(" [ Args ] ")"
            | "[" Expr "]"
            | "." Ident
            | "as" Type
            | "?"
            | "::" TypeArgs [ "(" [ Args ] ")" ] ;   (* turbofish 显式泛型实参 *)
```

优先级由高到低：后缀（调用/索引/成员/`as`/`?`/turbofish）→ 一元 → 乘除余 → 加减 →
移位 → 比较 → 相等 → 按位与 → 异或 → 按位或 → `&&` → `||` → 赋值（右结合）。

### 3.2 基本表达式

```ebnf
Args        = Expr { "," Expr } [ "," ] ;

Primary     = Integer | Float | CharLiteral | StringLiteral | "true" | "false"
            | "self"
            | Path [ "{" [ FieldInitList ] "}" ]
            | "(" ")"
            | "(" Expr ")"
            | "(" Expr "," [ Expr { "," Expr } [ "," ] ] ")"
            | "[" [ Expr { "," Expr } [ "," ] ] "]"
            | Block
            | IfExpr
            | MatchExpr
            | ForExpr
            | FnExpr ;

FieldInitList = FieldInit { "," FieldInit } [ "," ] ;
FieldInit   = Ident ":" Expr ;

IfExpr      = "if" Expr Block [ "else" ( IfExpr | Block ) ] ;

MatchExpr   = "match" Expr "{" [ MatchBody ] "}" ;
MatchBody   = MatchArm { "," MatchArm } [ "," ] ;
MatchArm    = Pattern "=>" Expr ;

ForExpr     = "for" [ "mut" Ident "in" Expr
                    | Ident "in" Expr
                    | Expr ] Block ;

Pattern     = "_"
            | Literal
            | "(" [ Pattern { "," Pattern } [ "," ] ] ")"
            | Path [ "(" Pattern ")" ] ;

FnExpr      = "fn" "(" [ Params ] ")" [ "->" Type ] Block ;
```

规则：

- **struct 字面量**：`Point { x: 1, y: 2 }`，字段名 + `:` + 表达式，必须列出且仅列出所有
  字段各一次；空 struct 写作 `Empty {}`。`Path { ... }` 总是 struct 字面量。
- **enum 构造与函数调用使用 `()`**：`Shape::Circle(2.0)` 是带负载变体构造（一个位置
  实参，类型必须等于负载类型 `f64`），元组负载写作 `Shape::Rect((w, h))`；`UnitVariant`
  是单元变体值（无调用）。函数调用 `f(args)` 只接受位置实参，不接受具名实参。
- **struct 字面量与块的歧义**：在 `if` 条件、`for` 头部表达式、`match` 被匹配表达式中，
  顶层 struct 字面量必须用括号包住（例如 `if (Point { x: 1 }).x > 0 { ... }`）；
  括号、方括号、调用实参、块内部不受限制。
- **路径消歧**：`Path` 会贪婪吃下 `:: Ident`；当 `::` 后紧跟 `<` 时归入 turbofish 泛型实参，
  例如表达式 `f::<i32>(x)` 与类型 `Vec::<i32>`。
- **类型/常量实参消歧**：`TypeArg` 中不带括号的 `>`/`>>` 既可能是比较/移位运算符，也可能是
  实参列表闭合符（如 `Buffer::<N > 0>` 与 `Buffer::<i32>`）。解析器按实参逐个做“贪心优先”
  的候选解析：先把 `>`/`>>` 当运算符，验证本实参在列表边界结束且后继 token 合法，否则在
  该 `>`/`>>` 处保守结束实参并按列表闭合符继续；嵌套候选带记忆化缓存，未命中时按类型实参
  候选解析深度（1024）与总尝试次数（20000）设置确定性上限并报告 `invalid-type-arguments`（G2）。
  类型实参逗号列表的每个实参与候选尝试共用该总尝试次数预算（20000），超长列表同样按 G2
  报告带非空源码范围的 `invalid-type-arguments`，不按一般语法嵌套错误处理。一般语法嵌套（类型、表达式、块、
  模式、`else if` 链）超过统一上限时按 G1 报告 `nesting-limit`。在 trait
  bound 的类型实参列表中，只有闭合 `>` 后的单个 `&` 视为约束分隔符而非比较运算；
  `&&` 不是约束分隔符（它是逻辑与 token，会使当前类型实参候选在 `>` 处终止，随后
  bound 列表按语法错误拒绝），多个约束必须写成 `T: Trait1 & Trait2`。
  相邻的 `>=`/`>>=` 在泛型闭合位置按闭合符上下文拆分（`>` + `=` / `>` + `>=`），
  在普通比较/赋值位置仍保持原运算符。花括号/圆括号/方括号内部的内容不会触发声明边界截断；
  闭合符前瞻按需惰性扫描。类型实参的深度/尝试次数上限作为 `invalid-type-arguments`（G2）
  统一传播，不会被表达式回退吞掉；一般语法嵌套深度上限则报告 `nesting-limit`（G1）。
  两种候选均失败时报告具体语法错误；需要无歧义表达式时可使用括号。
- **模式**：`_` 通配；裸标识符（无 `::`）永远是新的不可变绑定；enum 变体必须写全路径
  `Enum::Variant`；单元变体写 `Enum::Variant`；带负载变体写 `Enum::Variant(p)`（一个
  子模式匹配整个负载值，元组负载用元组模式 `Enum::Variant((a, b))`）；元组模式
  `(p1, ..., pn)` 匹配元组值，`()` 匹配空元组；字面量模式支持整数/浮点/字符/字符串/布尔。
  绑定不允许带 `mut`。
- **块是表达式**：块作为表达式时，其值是最后一条 `Stmt` 若为 `Expr` 则为该表达式值，
  否则为 unit；与是否写 `;` 无关（分隔符不承载语义）。函数体中的尾表达式不构成隐式返回。
- **`if` 表达式**：条件必须为 `bool`；有 `else` 时两分支类型必须一致，表达式的值即所选
  分支的值；无 `else` 时类型为 unit。若条件是 `const` 表达式（如 `if const COND`），该
  `if` 为编译期分支：条件必须编译期可求值，未选分支在编译期删除且不参与类型检查（见
  [compile-time.md](./compile-time.md)）。普通 `if` 始终按运行期分支检查，两分支类型必须
  一致。
- **`match` 表达式**：被匹配表达式与每个分支类型必须一致；**必须穷尽**（编译错误，见
  [guarantees.md](./guarantees.md)）；分支之间用 `,` 分隔。
- **`for` 表达式**：
  - `for x in iter { ... }`（迭代变量默认不可变，`for mut x in iter` 可变）与
    `for cond { ... }` 的结果类型为 `unit`，只允许 `break;`；`break Expr` 是编译错误。
  - `for { ... }` 为无限循环（等价 Rust 的 `loop`）：各 `break Expr` 的 `Expr` 类型必须
    一致，该共同类型就是 `for` 表达式的类型；只有 `break;` 或没有 `break` 时类型为
    `unit`。
  - 循环体的块处于语句上下文，其块值必须为 `unit`。
  - 解析规则：`for` 后若为 `mut Ident in` 或 `Ident in`（2-token 前瞻）则进入范围循环，
    否则解析条件表达式；`for` 后直接 `{` 为无限循环。不存在标签与 `loop` 关键字。
  - `break` / `continue` 只作用于最内层循环。
- **函数字面量** `FnExpr` 是表达式，捕获其引用到的外层局部变量（捕获规则见
  [ownership.md](./ownership.md)）。
- **`const` 前缀**：`const Expr` 强制在编译期求值，仅可出现在编译期上下文可接受的
  位置（见 [compile-time.md](./compile-time.md)）。
- 数组字面量 `[e1, ...]` 的元素类型可由期望类型适配，否则按元素默认类型推断；长度即元素
  个数。
- 元组字面量至少 2 个元素或为空元组 `()`；`(e)` 是分组而非元组。

### 3.3 语句与块

```ebnf
Block       = "{" { Sep } [ Stmt { Sep Stmt } [ Sep ] ] "}" ;
Stmt        = LetStmt | ReturnStmt | BreakStmt | ContinueStmt | Expr ;

LetStmt     = "let" [ "mut" ] Ident [ ":" Type ] [ "=" Expr ] ;
ReturnStmt  = "return" [ Expr ] ;
BreakStmt   = "break" [ Expr ] ;
ContinueStmt= "continue" ;
```

规则：

- `let`：省略 `: Type` 时必须给出 `= Expr`；`let x: T` 用 `T` 的零值初始化（见
  [types.md](./types.md)）；省略 `mut` 则绑定不可变。标识符 `_` 是丢弃绑定
  （`let _ = expr`），不引入名字，可显式放弃任意值（包括 `@must_use` 类型值）。
- 函数体是 `Block`；每个函数都有返回类型，省略 `-> Type` 时返回类型为 `unit`。
- 返回必须显式写 `return Expr`（`Expr` 类型必须等于返回类型）或 `return;`（只在返回
  `unit` 的函数中合法）；不支持尾表达式隐式返回。
- 显式声明了 `-> Type` 的函数（包括 `-> unit` 和 `-> ()`）的所有可达路径都必须以
  `return` 结束，否则是编译错误；省略 `-> Type` 的默认 `unit` 函数可自然执行到函数体末尾。
- 返回 `unit` 的函数也可写 `return other_unit_fn();`。
- `unit` 没有字面量：`()` 是空元组而非 unit 值，因此 unit 函数中 `return ();` 是类型错误。
- 返回空元组的函数写作 `-> ()`，必须写 `return ();`，不能省略 `return`。
- `main` 的签名固定为 `fn main() { ... }`（无参数、返回 `unit`；可用 `return;` 提前结束）。

## 4. 语句分隔与解析补充

1. 顶层声明之间、块内语句之间、trait/impl 项之间均由 `Sep` 分隔。
2. `for` 头部与 `match` 分支使用由逗号或分隔符定界的列表；`match` 分支之间要求 `,`。
3. 所有列表（字段、变体、参数、实参、泛型参数、元组、数组、模式子项、`match` 分支）
   允许可选的尾随逗号。
4. 单条 `Expr` 语句的值若未被使用且其类型标注了 `@must_use`，是编译错误（见
   [errors.md](./errors.md)）。

## 5. 包与导入

- 一个目录一个包；目录内所有 `.sim` 文件合并为同一顶层作用域。
- 包路径用 `::` 分隔，相对于项目根解析；标准库位于 `std` 下。
- 每个包自动包含 `std::prelude`（无需 `use`，名字可直接使用）。
- `use a::b` 在当前包引入别名 `b`，以 `b::name` 访问；`use a::b as c` 指定别名；
  `use a::b as .` 把 `b` 的公开名字并入当前作用域（可能与本地名字冲突，冲突是编译
  错误）。
- 只有 `pub` 顶层声明可以被其他包访问；`impl` 可见性由孤儿规则约束（见
  [traits.md](./traits.md)）。
- 包依赖必须构成 DAG；循环依赖是编译错误。
