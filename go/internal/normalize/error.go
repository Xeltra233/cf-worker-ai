// Package normalize contains protocol-neutral normalization primitives.
package normalize

import (
	"context"
	"errors"
	"net/http"
)

type ErrorKind string

const (
	ErrorInvalidRequest ErrorKind = "invalid_request"
	ErrorModelNotFound  ErrorKind = "model_not_found"
	ErrorRateLimited    ErrorKind = "rate_limited"
	ErrorTimeout        ErrorKind = "timeout"
	ErrorCancelled      ErrorKind = "cancelled"
	ErrorUpstreamAuth   ErrorKind = "upstream_authentication"
	ErrorUpstreamAccess ErrorKind = "upstream_access_denied"
	ErrorUpstream       ErrorKind = "upstream_unavailable"
)

type Problem struct {
	Kind       ErrorKind
	HTTPStatus int
	Code       string
	Message    string
}

func (problem *Problem) Error() string {
	if problem == nil {
		return "upstream request failed"
	}
	return problem.Message
}

func FromUpstreamStatus(status int) *Problem {
	switch status {
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return &Problem{Kind: ErrorInvalidRequest, HTTPStatus: http.StatusBadRequest, Code: "upstream_invalid_request", Message: "Upstream rejected the request."}
	case http.StatusNotFound:
		return &Problem{Kind: ErrorModelNotFound, HTTPStatus: http.StatusNotFound, Code: "model_not_found", Message: "Model was not found."}
	case http.StatusUnauthorized:
		return &Problem{Kind: ErrorUpstreamAuth, HTTPStatus: http.StatusBadGateway, Code: "upstream_authentication_error", Message: "Upstream authentication failed."}
	case http.StatusForbidden:
		return &Problem{Kind: ErrorUpstreamAccess, HTTPStatus: http.StatusForbidden, Code: "upstream_access_denied", Message: "Upstream denied the request."}
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return timeoutProblem()
	case http.StatusTooManyRequests:
		return &Problem{Kind: ErrorRateLimited, HTTPStatus: http.StatusTooManyRequests, Code: "rate_limit_exceeded", Message: "Upstream rate limit exceeded."}
	default:
		return unavailableProblem()
	}
}

func FromTransportError(callerContext, operationContext context.Context, err error) *Problem {
	if callerContext != nil && errors.Is(callerContext.Err(), context.Canceled) {
		return cancelledProblem()
	}
	if (callerContext != nil && errors.Is(callerContext.Err(), context.DeadlineExceeded)) ||
		(operationContext != nil && errors.Is(operationContext.Err(), context.DeadlineExceeded)) ||
		errors.Is(err, context.DeadlineExceeded) {
		return timeoutProblem()
	}
	if errors.Is(err, context.Canceled) || (operationContext != nil && errors.Is(operationContext.Err(), context.Canceled)) {
		return cancelledProblem()
	}
	return unavailableProblem()
}

func InvalidUpstreamResponse() *Problem {
	return &Problem{Kind: ErrorUpstream, HTTPStatus: http.StatusBadGateway, Code: "invalid_upstream_response", Message: "Upstream returned an invalid response."}
}

func timeoutProblem() *Problem {
	return &Problem{Kind: ErrorTimeout, HTTPStatus: http.StatusGatewayTimeout, Code: "upstream_timeout", Message: "Upstream request timed out."}
}

func cancelledProblem() *Problem {
	return &Problem{Kind: ErrorCancelled, HTTPStatus: 0, Code: "request_cancelled", Message: "Request was cancelled."}
}

func unavailableProblem() *Problem {
	return &Problem{Kind: ErrorUpstream, HTTPStatus: http.StatusBadGateway, Code: "upstream_unavailable", Message: "Upstream service is unavailable."}
}
