package report

type Code string

const (
	InvalidUTF8              Code = "invalid-utf8"
	InvalidCharacter         Code = "invalid-character"
	UnterminatedBlockComment Code = "unterminated-block-comment"
	UnexpectedToken          Code = "unexpected-token"
	ExpectedToken            Code = "expected-token"
	ExpectedSeparator        Code = "expected-separator"
	UnclosedBlock            Code = "unclosed-block"
	DuplicateFunction        Code = "duplicate-function"
	DuplicateParameter       Code = "duplicate-parameter"
	MissingMain              Code = "missing-main"
	InvalidMainSignature     Code = "invalid-main-signature"
	UnknownType              Code = "unknown-type"
	TypeMismatch             Code = "type-mismatch"
	IntegerLiteralOutOfRange Code = "integer-literal-out-of-range"
	UnknownIdentifier        Code = "unknown-identifier"
	NotCallable              Code = "not-callable"
	ArgumentCount            Code = "argument-count"
	ReturnTypeMismatch       Code = "return-type-mismatch"
	UnitNotReturnType        Code = "unit-not-return-type"
	ChainedComparison        Code = "chained-comparison"
	DuplicateLocal           Code = "duplicate-local"
	UnusedLocal              Code = "unused-local"
	InvalidAssignmentTarget  Code = "invalid-assignment-target"
	ImmutableAssignment      Code = "immutable-assignment"
	UnitNotStorable          Code = "unit-not-storable"
	MissingLetTypeOrValue    Code = "missing-let-type-or-value"
	MissingZeroValue         Code = "missing-zero-value"
)
