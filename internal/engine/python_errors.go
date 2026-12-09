package engine

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
)

type UpstreamError struct {
	Method string
	Path   string
	Status int
	Body   string
}

func (e *UpstreamError) Error() string {
	return fmt.Sprintf("python %s %s returned %d: %s", e.Method, e.Path, e.Status, e.Body)
}

func (e *UpstreamError) StatusCode() int { return e.Status }

type TransportError struct {
	Method string
	Path   string
	Err    error
}

func (e *TransportError) Error() string {
	return fmt.Sprintf("call python engine: %v", e.Err)
}

func (e *TransportError) Unwrap() error { return e.Err }

type FailureKind int

const (
	FailureUnknown FailureKind = iota
	FailureTimeout
	FailureUnreachable
	FailureUpstream
)

func FailureKindOf(err error) FailureKind {
	if err == nil {
		return FailureUnknown
	}
	var up *UpstreamError
	if errors.As(err, &up) {
		return FailureUpstream
	}
	var te *TransportError
	if !errors.As(err, &te) {
		return FailureUnknown
	}
	if IsTimeout(err) {
		return FailureTimeout
	}
	if isConnectFailure(te.Err) {
		return FailureUnreachable
	}
	return FailureUnknown
}

func IsTimeout(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "timeout") || strings.Contains(msg, "timed out") ||
		strings.Contains(msg, "deadline exceeded") || strings.Contains(msg, "awaiting headers")
}

func isConnectFailure(err error) bool {
	var op *net.OpError
	if errors.As(err, &op) {
		switch op.Op {
		case "dial", "read", "write":
			return true
		}
	}
	msg := strings.ToLower(err.Error())
	for _, s := range []string{
		"connection refused", "actively refused", "connectex",
		"no route to host", "connection reset", "broken pipe",
		"network is unreachable", "no such host",
	} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	var dnsErr *net.DNSError
	return errors.As(err, &dnsErr)
}
