package decision

// Code classifies a failure of `clai decide`. It is the `code` of a -json
// error record, and it picks the exit status: a code whose request never
// left exits 2 (do not retry), a code of a sent request exits 1.
type Code string

const (
	// CodeInvalidDocument: the questions document is malformed or exceeds the
	// route's limits.
	CodeInvalidDocument Code = "invalid_document"
	// CodeInvalidInput: no input text, or an input image clai cannot read.
	CodeInvalidInput Code = "invalid_input"
	// CodeUnknownModel: an unknown vendor family, a chat: model, or a known
	// non-decision model.
	CodeUnknownModel Code = "unknown_model"
	// CodeMissingKey: no candidate of the ladder has its API key set.
	CodeMissingKey Code = "missing_key"
	// CodeUnsupported: the route takes no images, or no box questions.
	CodeUnsupported Code = "unsupported"
	// CodeConfig: decisionConfig.json or a vendor config cannot be used.
	CodeConfig Code = "config"
	// CodeRequestFailed: the request was sent and failed in transport or
	// with an HTTP error.
	CodeRequestFailed Code = "request_failed"
	// CodeBadReply: the provider answered with a reply clai cannot map, or
	// with a value outside its range.
	CodeBadReply Code = "bad_reply"
	// CodeWriteFailed: the reply arrived and could not be written to stdout.
	CodeWriteFailed Code = "write_failed"
)

// ExitStatus is 1 for a request that was sent and failed, 2 for everything
// that stopped before a request was sent.
func (c Code) ExitStatus() int {
	if c == CodeRequestFailed || c == CodeBadReply || c == CodeWriteFailed {
		return 1
	}
	return 2
}

// Error is a classified decide failure. It is an internal.ExitCoder through
// ExitCode, so the command exits with its code's status.
type Error struct {
	Code Code
	Err  error
}

func (e *Error) Error() string { return e.Err.Error() }

func (e *Error) Unwrap() error { return e.Err }

// ExitCode is the process exit status the failure asks for.
func (e *Error) ExitCode() int { return e.Code.ExitStatus() }

// ErrorCode is the stable code a -json error record carries.
func (e *Error) ErrorCode() string { return string(e.Code) }

// Fail wraps err with code.
func Fail(code Code, err error) error { return &Error{Code: code, Err: err} }
