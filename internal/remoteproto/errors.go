package remoteproto

import (
	"errors"
	"fmt"
)

// ErrorCode identifies a typed remote protocol error across the RPC boundary.
type ErrorCode string

const (
	CodeNotFound         ErrorCode = "NOT_FOUND"
	CodePermission       ErrorCode = "PERMISSION"
	CodeConflict         ErrorCode = "CONFLICT"
	CodeExists           ErrorCode = "EXISTS"
	CodeOutsideWorkspace ErrorCode = "OUTSIDE_WORKSPACE"
	CodeIntoSelf         ErrorCode = "INTO_SELF"
	CodeReadOnly         ErrorCode = "READ_ONLY"
	CodeTooLarge         ErrorCode = "TOO_LARGE"
	CodeNotRegular       ErrorCode = "NOT_REGULAR"
	CodeWatchLimit       ErrorCode = "WATCH_LIMIT"
	CodeRestricted       ErrorCode = "RESTRICTED"
	CodeUnavailable      ErrorCode = "UNAVAILABLE"

	CodeInvalidParams  ErrorCode = "INVALID_PARAMS"
	CodeMethodNotFound ErrorCode = "METHOD_NOT_FOUND"
	CodeCanceled       ErrorCode = "CANCELED"
	CodeUnauthorized   ErrorCode = "UNAUTHORIZED"
	CodeInternal       ErrorCode = "INTERNAL"
)

// Sentinel errors returned via RPCError.Unwrap so callers can use errors.Is.
var (
	ErrNotFound         = errors.New("remoteproto: not found")
	ErrPermission       = errors.New("remoteproto: permission denied")
	ErrConflict         = errors.New("remoteproto: conflict")
	ErrExists           = errors.New("remoteproto: already exists")
	ErrOutsideWorkspace = errors.New("remoteproto: outside workspace")
	ErrIntoSelf         = errors.New("remoteproto: cannot move or copy directory into itself")
	ErrReadOnly         = errors.New("remoteproto: read-only")
	ErrTooLarge         = errors.New("remoteproto: file too large")
	ErrNotRegular       = errors.New("remoteproto: not a regular file")
	ErrWatchLimit       = errors.New("remoteproto: watch limit exceeded")
	ErrRestricted       = errors.New("remoteproto: restricted mode")
	ErrUnavailable      = errors.New("remoteproto: unavailable")

	ErrInvalidParams  = errors.New("remoteproto: invalid params")
	ErrMethodNotFound = errors.New("remoteproto: method not found")
	ErrCanceled       = errors.New("remoteproto: canceled")
	ErrUnauthorized   = errors.New("remoteproto: unauthorized")
	ErrInternal       = errors.New("remoteproto: internal error")
)

var codeSentinels = map[ErrorCode]error{
	CodeNotFound:         ErrNotFound,
	CodePermission:       ErrPermission,
	CodeConflict:         ErrConflict,
	CodeExists:           ErrExists,
	CodeOutsideWorkspace: ErrOutsideWorkspace,
	CodeIntoSelf:         ErrIntoSelf,
	CodeReadOnly:         ErrReadOnly,
	CodeTooLarge:         ErrTooLarge,
	CodeNotRegular:       ErrNotRegular,
	CodeWatchLimit:       ErrWatchLimit,
	CodeRestricted:       ErrRestricted,
	CodeUnavailable:      ErrUnavailable,
	CodeInvalidParams:    ErrInvalidParams,
	CodeMethodNotFound:   ErrMethodNotFound,
	CodeCanceled:         ErrCanceled,
	CodeUnauthorized:     ErrUnauthorized,
	CodeInternal:         ErrInternal,
}

// RPCError is a structured error returned over the JSON-RPC control stream.
type RPCError struct {
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
	Data    string    `json:"data,omitempty"`
}

// NewRPCError builds a typed RPCError with the given code and message.
func NewRPCError(code ErrorCode, message string) *RPCError {
	if code == "" {
		code = CodeInternal
	}
	return &RPCError{Code: code, Message: message}
}

// NewRPCErrorf builds a typed RPCError with a formatted message.
func NewRPCErrorf(code ErrorCode, format string, args ...any) *RPCError {
	return NewRPCError(code, fmt.Sprintf(format, args...))
}

func (e *RPCError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message == "" {
		return string(e.Code)
	}
	if e.Code == "" {
		return e.Message
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// Unwrap returns the sentinel error matching e.Code, enabling errors.Is checks.
func (e *RPCError) Unwrap() error {
	if e == nil {
		return nil
	}
	if sentinel, ok := codeSentinels[e.Code]; ok {
		return sentinel
	}
	return ErrInternal
}

// SentinelForCode returns the sentinel error associated with code, or ErrInternal.
func SentinelForCode(code ErrorCode) error {
	if sentinel, ok := codeSentinels[code]; ok {
		return sentinel
	}
	return ErrInternal
}

// ErrorCodeOf extracts the ErrorCode from err if it wraps an *RPCError or
// matches a known sentinel error; otherwise it returns CodeInternal.
func ErrorCodeOf(err error) ErrorCode {
	if err == nil {
		return ""
	}
	if rpcErr, ok := errors.AsType[*RPCError](err); ok && rpcErr.Code != "" {
		return rpcErr.Code
	}
	for code, sentinel := range codeSentinels {
		if errors.Is(err, sentinel) {
			return code
		}
	}
	return CodeInternal
}
