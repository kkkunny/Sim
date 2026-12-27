# Sim 语言文档

Sim 是一门简洁、强类型的编译型语言。本目录是 Sim 的**最终语言规范**，涵盖词法、文法、
类型系统、所有权、编译期求值、trait、错误模型、编译期保证、标准库边界与 C ABI 接口。

规范只定义语言本身，不规定编译器与后端的具体实现；[abi-backend.md](./abi-backend.md)
只给出后端必须保持的语义接口。

## 文档索引

| 文件 | 内容 |
| --- | --- |
| [goals.md](./goals.md) | 语言定位、设计原则与已定决策 |
| [lexical.md](./lexical.md) | 词法、关键字表、字面量、注释、分隔与续行 |
| [grammar.md](./grammar.md) | 确定性 EBNF 文法、包与导入 |
| [types.md](./types.md) | 类型系统、名义类型、struct/enum、零值、转换 |
| [ownership.md](./ownership.md) | 所有权、借用、引用不逃逸、Drop、arena 句柄 |
| [compile-time.md](./compile-time.md) | 编译期求值（`const`）、泛型、类型体操边界 |
| [traits.md](./traits.md) | trait/impl、孤儿规则、运算符与核心 trait |
| [errors.md](./errors.md) | Result/Option、`?`、`@must_use`、panic |
| [guarantees.md](./guarantees.md) | 编译期保证集、运行期检查、编译开关、求值顺序 |
| [stdlib.md](./stdlib.md) | 标准库最小集与 trait 清单 |
| [abi-backend.md](./abi-backend.md) | C ABI 与后端接口边界 |
| [examples.md](./examples.md) | 示例集与应编译失败反例集 |

阅读顺序即上表顺序。示例代码见 [examples.md](./examples.md)，文中短代码块均为规范片段，
用 ```sim 标记。

## 规范用语

- **必须 / 禁止**：规范强制要求，违反即不合规。
- **应当**：推荐做法；不遵循不影响合规性，但应记录理由。
- **可以**：允许的实现选择或写法。
- **编译错误**：编译器必须在编译期诊断并拒绝的输入（具体诊断文案不限）。
- **trap**：运行期确定性立即终止，不执行任何 `Drop`（见 [guarantees.md](./guarantees.md)）。
