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
	MissingMain              Code = "missing-main"
	UnknownType              Code = "unknown-type"
	TypeMismatch             Code = "type-mismatch"
	IntegerLiteralOutOfRange Code = "integer-literal-out-of-range"
	UnknownIdentifier        Code = "unknown-identifier"
	DuplicateLocal           Code = "duplicate-local"
	UnusedLocal              Code = "unused-local"
	InvalidAssignmentTarget  Code = "invalid-assignment-target"
	ImmutableAssignment      Code = "immutable-assignment"
	UnitNotStorable          Code = "unit-not-storable"
	MissingLetTypeOrValue    Code = "missing-let-type-or-value"
	MissingZeroValue         Code = "missing-zero-value"
)
