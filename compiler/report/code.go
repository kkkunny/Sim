package report

type Code string

const (
	InvalidUTF8                Code = "invalid-utf8"
	InvalidCharacter           Code = "invalid-character"
	UnterminatedBlockComment   Code = "unterminated-block-comment"
	UnexpectedToken            Code = "unexpected-token"
	ExpectedToken              Code = "expected-token"
	ExpectedSeparator          Code = "expected-separator"
	UnclosedBlock              Code = "unclosed-block"
	DuplicateFunction          Code = "duplicate-function"
	DuplicateDeclaration       Code = "duplicate-declaration"
	MissingConstInitializer    Code = "missing-const-initializer"
	InvalidGlobalType          Code = "invalid-global-type"
	InvalidABIType             Code = "invalid-abi-type"
	ConflictingAttributes      Code = "conflicting-attributes"
	ConstEvalError             Code = "const-eval-error"
	RecursiveType              Code = "recursive-type"
	InvalidCast                Code = "invalid-cast"
	InvalidIndex               Code = "invalid-index"
	InvalidArrayLength         Code = "invalid-array-length"
	UnknownPath                Code = "unknown-path"
	DependencyCycle            Code = "dependency-cycle"
	PrivateItem                Code = "private-item"
	ImportConflict             Code = "import-conflict"
	DuplicateParameter         Code = "duplicate-parameter"
	MissingMain                Code = "missing-main"
	InvalidMainSignature       Code = "invalid-main-signature"
	UnknownType                Code = "unknown-type"
	TypeMismatch               Code = "type-mismatch"
	ConditionTypeMismatch      Code = "condition-type-mismatch"
	OperatorTypeMismatch       Code = "operator-type-mismatch"
	AssignmentTypeMismatch     Code = "assignment-type-mismatch"
	ArgumentTypeMismatch       Code = "argument-type-mismatch"
	BreakTypeMismatch          Code = "break-type-mismatch"
	IndexTypeMismatch          Code = "index-type-mismatch"
	IntegerLiteralOutOfRange   Code = "integer-literal-out-of-range"
	InvalidIntegerLiteral      Code = "invalid-integer-literal"
	InvalidFloatLiteral        Code = "invalid-float-literal"
	FloatLiteralOutOfRange     Code = "float-literal-out-of-range"
	InvalidCharLiteral         Code = "invalid-char-literal"
	UnterminatedChar           Code = "unterminated-char"
	UnterminatedString         Code = "unterminated-string"
	InvalidEscape              Code = "invalid-escape"
	UnknownIdentifier          Code = "unknown-identifier"
	NotCallable                Code = "not-callable"
	ArgumentCount              Code = "argument-count"
	ReturnTypeMismatch         Code = "return-type-mismatch"
	TryMismatch                Code = "try-mismatch"
	MissingReturn              Code = "missing-return"
	UnitNotReturnType          Code = "unit-not-return-type"
	ChainedComparison          Code = "chained-comparison"
	BreakOutsideLoop           Code = "break-outside-loop"
	InvalidBreakValue          Code = "invalid-break-value"
	ContinueOutsideLoop        Code = "continue-outside-loop"
	UnsupportedForIn           Code = "for-in-unsupported"
	DuplicateLocal             Code = "duplicate-local"
	UnusedLocal                Code = "unused-local"
	InvalidAssignmentTarget    Code = "invalid-assignment-target"
	InvalidBorrowPlace         Code = "invalid-borrow-place"
	ImmutableBorrow            Code = "immutable-borrow"
	ImmutableAssignment        Code = "immutable-assignment"
	ImmutableFieldAssignment   Code = "immutable-field-assignment"
	InvalidDeref               Code = "invalid-deref"
	UnitNotStorable            Code = "unit-not-storable"
	MissingLetTypeOrValue      Code = "missing-let-type-or-value"
	MissingZeroValue           Code = "missing-zero-value"
	DuplicateField             Code = "duplicate-field"
	MissingField               Code = "missing-field"
	UnknownField               Code = "unknown-field"
	PrivateField               Code = "private-field"
	InvalidFieldAccess         Code = "invalid-field-access"
	NotStruct                  Code = "not-struct"
	DuplicateVariant           Code = "duplicate-variant"
	InvalidVariantPayload      Code = "invalid-variant-payload"
	InvalidDiscriminant        Code = "invalid-discriminant"
	DuplicateDiscriminant      Code = "duplicate-discriminant"
	DiscriminantOutOfRange     Code = "discriminant-out-of-range"
	NotEnum                    Code = "not-enum"
	UnknownVariant             Code = "unknown-variant"
	VariantArgCount            Code = "variant-arg-count"
	PatternTypeMismatch        Code = "pattern-type-mismatch"
	PatternArgCount            Code = "pattern-arg-count"
	InvalidPatternBinding      Code = "invalid-pattern-binding"
	NonExhaustiveMatch         Code = "non-exhaustive-match"
	UnknownAttribute           Code = "unknown-attribute"
	InvalidAttributeArgument   Code = "invalid-attribute-argument"
	InvalidAttributeTarget     Code = "invalid-attribute-target"
	MissingFunctionBody        Code = "missing-function-body"
	MissingTypeBody            Code = "missing-type-body"
	InvalidTypeArguments       Code = "invalid-type-arguments"
	NestingLimit               Code = "nesting-limit"
	TypeArgumentInference      Code = "type-argument-inference"
	NestedReference            Code = "nested-reference"
	InvalidSelfReceiver        Code = "invalid-self-receiver"
	InvalidSelfContext         Code = "invalid-self-context"
	UnknownTrait               Code = "unknown-trait"
	CyclicTrait                Code = "cyclic-trait"
	MissingTraitItem           Code = "missing-trait-item"
	UnknownTraitItem           Code = "unknown-trait-item"
	TraitSignatureMismatch     Code = "trait-signature-mismatch"
	InherentImplForeign        Code = "inherent-impl-foreign"
	InvalidInherentItem        Code = "invalid-inherent-item"
	DuplicateInherentItem      Code = "duplicate-inherent-item"
	UnknownAssociatedFunction  Code = "unknown-associated-function"
	MissingTraitImpl           Code = "missing-trait-impl"
	AssociatedFunctionAsMethod Code = "associated-function-as-method"
	InvalidReceiver            Code = "invalid-receiver"
	MethodNotFound             Code = "method-not-found"
	AmbiguousMethod            Code = "ambiguous-method"
	UnknownAssociatedItem      Code = "unknown-associated-item"
	OrphanImpl                 Code = "orphan-impl"
	TraitImplConflict          Code = "trait-impl-conflict"
	MissingSupertraitImpl      Code = "missing-supertrait-impl"
	NotCopy                    Code = "not-copy"
	CopyDropConflict           Code = "copy-drop-conflict"
	UseAfterMove               Code = "use-after-move"
	InvalidMove                Code = "invalid-move"
	BorrowConflict             Code = "borrow-conflict"
	ReferenceEscape            Code = "reference-escape"
	UnusedMustUse              Code = "unused-must-use"
)

// Category 对应 docs/guarantees.md 中的编译期保证编号
type Category string

const (
	CategoryG1  Category = "G1"
	CategoryG2  Category = "G2"
	CategoryG3  Category = "G3"
	CategoryG4  Category = "G4"
	CategoryG5  Category = "G5"
	CategoryG6  Category = "G6"
	CategoryG7  Category = "G7"
	CategoryG8  Category = "G8"
	CategoryG9  Category = "G9"
	CategoryG10 Category = "G10"
	CategoryG11 Category = "G11"
	CategoryG12 Category = "G12"
	CategoryG13 Category = "G13"
	CategoryG14 Category = "G14"
	CategoryG15 Category = "G15"
)

// FallbackCategory 是未登记诊断码的显式兜底类别（docs/guarantees.md 记录其值为 G1）；
// 新增诊断码时必须同时登记到 categoryByCode。
const FallbackCategory = CategoryG1

// categoryByCode 是每个诊断码到语言保证类别的唯一映射；G13/G14 尚无对应诊断码。
var categoryByCode = map[Code]Category{
	// G1：词法/语法错误
	InvalidUTF8:              CategoryG1,
	InvalidCharacter:         CategoryG1,
	UnterminatedBlockComment: CategoryG1,
	UnexpectedToken:          CategoryG1,
	ExpectedToken:            CategoryG1,
	ExpectedSeparator:        CategoryG1,
	UnclosedBlock:            CategoryG1,
	ChainedComparison:        CategoryG1,
	UnsupportedForIn:         CategoryG1,
	InvalidIntegerLiteral:    CategoryG1,
	InvalidFloatLiteral:      CategoryG1,
	InvalidCharLiteral:       CategoryG1,
	UnterminatedChar:         CategoryG1,
	UnterminatedString:       CategoryG1,
	InvalidEscape:            CategoryG1,
	MissingLetTypeOrValue:    CategoryG1,
	MissingFunctionBody:      CategoryG1,
	MissingTypeBody:          CategoryG1,
	NestingLimit:             CategoryG1,

	// G2：类型错误
	TypeMismatch:             CategoryG2,
	ConditionTypeMismatch:    CategoryG2,
	OperatorTypeMismatch:     CategoryG2,
	AssignmentTypeMismatch:   CategoryG2,
	ArgumentTypeMismatch:     CategoryG2,
	BreakTypeMismatch:        CategoryG2,
	IndexTypeMismatch:        CategoryG2,
	IntegerLiteralOutOfRange: CategoryG2,
	FloatLiteralOutOfRange:   CategoryG2,
	InvalidCast:              CategoryG2,
	InvalidArrayLength:       CategoryG2,
	UnitNotReturnType:        CategoryG2,
	UnitNotStorable:          CategoryG2,
	InvalidIndex:             CategoryG2,
	NotCallable:              CategoryG2,
	ArgumentCount:            CategoryG2,
	InvalidMainSignature:     CategoryG2,
	InvalidVariantPayload:    CategoryG2,
	InvalidDiscriminant:      CategoryG2,
	DiscriminantOutOfRange:   CategoryG2,
	NotEnum:                  CategoryG2,
	PatternTypeMismatch:      CategoryG2,
	InvalidTypeArguments:     CategoryG2,
	TypeArgumentInference:    CategoryG2,
	NestedReference:          CategoryG2,
	InvalidDeref:             CategoryG2,
	InvalidSelfReceiver:      CategoryG2,
	InvalidSelfContext:       CategoryG2,
	InvalidGlobalType:        CategoryG2,
	InvalidABIType:           CategoryG2,

	// G3：重复声明与未使用
	DuplicateFunction:     CategoryG3,
	DuplicateDeclaration:  CategoryG3,
	DuplicateParameter:    CategoryG3,
	DuplicateLocal:        CategoryG3,
	DuplicateField:        CategoryG3,
	DuplicateVariant:      CategoryG3,
	DuplicateDiscriminant: CategoryG3,
	UnusedLocal:           CategoryG3,
	UnusedMustUse:         CategoryG3,

	// G4：所有权错误（含 Drop 类型实现 Copy）
	ImmutableAssignment:      CategoryG4,
	ImmutableFieldAssignment: CategoryG4,
	InvalidAssignmentTarget:  CategoryG4,
	InvalidBorrowPlace:       CategoryG4,
	ImmutableBorrow:          CategoryG4,
	UseAfterMove:             CategoryG4,
	InvalidMove:              CategoryG4,
	BorrowConflict:           CategoryG4,
	CopyDropConflict:         CategoryG4,

	// G5：引用逃逸
	ReferenceEscape: CategoryG5,

	// G6：match 穷尽性与模式
	VariantArgCount:       CategoryG6,
	PatternArgCount:       CategoryG6,
	InvalidPatternBinding: CategoryG6,
	NonExhaustiveMatch:    CategoryG6,

	// G7：控制流与返回
	ReturnTypeMismatch:  CategoryG7,
	TryMismatch:         CategoryG7,
	MissingReturn:       CategoryG7,
	MissingMain:         CategoryG7,
	BreakOutsideLoop:    CategoryG7,
	InvalidBreakValue:   CategoryG7,
	ContinueOutsideLoop: CategoryG7,

	// G8：结构体字段与可见性
	PrivateItem:        CategoryG8,
	PrivateField:       CategoryG8,
	MissingField:       CategoryG8,
	UnknownField:       CategoryG8,
	InvalidFieldAccess: CategoryG8,
	NotStruct:          CategoryG8,

	// G9：零值
	MissingZeroValue: CategoryG9,

	// G10：trait/impl 违规
	MissingTraitItem:           CategoryG10,
	UnknownTraitItem:           CategoryG10,
	TraitSignatureMismatch:     CategoryG10,
	InherentImplForeign:        CategoryG10,
	InvalidInherentItem:        CategoryG10,
	DuplicateInherentItem:      CategoryG10,
	UnknownAssociatedFunction:  CategoryG10,
	MissingTraitImpl:           CategoryG10,
	AssociatedFunctionAsMethod: CategoryG10,
	InvalidReceiver:            CategoryG10,
	MethodNotFound:             CategoryG10,
	AmbiguousMethod:            CategoryG10,
	UnknownAssociatedItem:      CategoryG10,
	OrphanImpl:                 CategoryG10,
	TraitImplConflict:          CategoryG10,
	MissingSupertraitImpl:      CategoryG10,
	NotCopy:                    CategoryG10,

	// G11：递归类型
	RecursiveType: CategoryG11,

	// G12：编译期求值
	ConstEvalError:          CategoryG12,
	MissingConstInitializer: CategoryG12,

	// G15：包、名字与属性
	UnknownPath:              CategoryG15,
	DependencyCycle:          CategoryG15,
	ImportConflict:           CategoryG15,
	UnknownType:              CategoryG15,
	UnknownTrait:             CategoryG15,
	CyclicTrait:              CategoryG15,
	UnknownIdentifier:        CategoryG15,
	UnknownVariant:           CategoryG15,
	UnknownAttribute:         CategoryG15,
	InvalidAttributeArgument: CategoryG15,
	InvalidAttributeTarget:   CategoryG15,
	ConflictingAttributes:    CategoryG15,
}

// KnownCategoryFor 返回错误码的登记类别，并报告该错误码是否已登记。
func KnownCategoryFor(code Code) (Category, bool) {
	category, ok := categoryByCode[code]
	return category, ok
}

// CategoryFor 返回错误码所属的语言保证类别；未登记错误码回退到 FallbackCategory。
func CategoryFor(code Code) Category {
	if category, ok := KnownCategoryFor(code); ok {
		return category
	}
	return FallbackCategory
}
