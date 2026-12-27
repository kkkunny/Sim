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
)
