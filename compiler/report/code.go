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

// CategoryFor 返回错误码所属的语言保证类别
func CategoryFor(code Code) Category {
	switch code {
	case InvalidUTF8, InvalidCharacter, UnterminatedBlockComment,
		UnexpectedToken, ExpectedToken, ExpectedSeparator, UnclosedBlock,
		ChainedComparison, UnsupportedForIn,
		InvalidIntegerLiteral, InvalidFloatLiteral, InvalidCharLiteral,
		UnterminatedChar, UnterminatedString, InvalidEscape,
		MissingLetTypeOrValue, MissingFunctionBody, MissingTypeBody:
		return CategoryG1
	case TypeMismatch, ConditionTypeMismatch, OperatorTypeMismatch,
		AssignmentTypeMismatch, ArgumentTypeMismatch, BreakTypeMismatch,
		IndexTypeMismatch, IntegerLiteralOutOfRange, FloatLiteralOutOfRange,
		InvalidCast, InvalidArrayLength, UnitNotReturnType, UnitNotStorable,
		InvalidIndex, NotCallable, ArgumentCount, InvalidMainSignature,
		InvalidVariantPayload, InvalidDiscriminant, DiscriminantOutOfRange, NotEnum,
		PatternTypeMismatch, InvalidTypeArguments, TypeArgumentInference, NestedReference,
		InvalidDeref, InvalidSelfReceiver, InvalidSelfContext, InvalidGlobalType, InvalidABIType:
		return CategoryG2
	case DuplicateFunction, DuplicateDeclaration, DuplicateParameter,
		DuplicateLocal, DuplicateField, DuplicateVariant, DuplicateDiscriminant, UnusedLocal, UnusedMustUse:
		return CategoryG3
	case VariantArgCount, PatternArgCount, InvalidPatternBinding, NonExhaustiveMatch:
		return CategoryG6
	case ImmutableAssignment, ImmutableFieldAssignment, InvalidAssignmentTarget,
		InvalidBorrowPlace, ImmutableBorrow, UseAfterMove, InvalidMove, BorrowConflict:
		return CategoryG4
	case ReturnTypeMismatch, TryMismatch, MissingReturn, MissingMain,
		BreakOutsideLoop, InvalidBreakValue, ContinueOutsideLoop:
		return CategoryG7
	case PrivateItem, PrivateField, MissingField, UnknownField,
		InvalidFieldAccess, NotStruct:
		return CategoryG8
	case MissingTraitItem, UnknownTraitItem, TraitSignatureMismatch, InherentImplForeign, InvalidInherentItem, DuplicateInherentItem, UnknownAssociatedFunction, MissingTraitImpl, AssociatedFunctionAsMethod, InvalidReceiver, MethodNotFound, AmbiguousMethod, UnknownAssociatedItem, OrphanImpl, TraitImplConflict, MissingSupertraitImpl, NotCopy, CopyDropConflict:
		return CategoryG10
	case MissingZeroValue:
		return CategoryG9
	case ReferenceEscape:
		return CategoryG5
	case RecursiveType:
		return CategoryG11
	case ConstEvalError, MissingConstInitializer:
		return CategoryG12
	case UnknownPath, DependencyCycle, ImportConflict,
		UnknownType, UnknownTrait, CyclicTrait, UnknownIdentifier, UnknownVariant,
		UnknownAttribute, InvalidAttributeArgument, InvalidAttributeTarget, ConflictingAttributes:
		return CategoryG15
	default:
		return CategoryG1
	}
}
