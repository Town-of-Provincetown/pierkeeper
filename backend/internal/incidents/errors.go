package incidents

import "errors"

var (
	ErrNotFound           = errors.New("not found")
	ErrForbidden          = errors.New("forbidden")
	ErrEntrySuperseded    = errors.New("log entry has already been superseded")
	ErrAlreadyShared      = errors.New("this report version is already shared with that municipality")
	ErrShareAlreadyRevoked = errors.New("this share has already been revoked")
	ErrInvalidField       = errors.New("invalid field")
)

// FieldError reports a validation refusal tied to one input field.
type FieldError struct {
	Field   string
	Message string
	Cause   error
}

func (e *FieldError) Error() string { return e.Message }
func (e *FieldError) Unwrap() error { return e.Cause }

func invalidField(field, msg string) error {
	return &FieldError{
		Field:   field,
		Message: msg,
		Cause:   ErrInvalidField,
	}
}

// AsFieldError extracts a FieldError if err represents a validation failure.
func AsFieldError(err error) (*FieldError, bool) {
	var fe *FieldError
	ok := errors.As(err, &fe)
	return fe, ok
}
