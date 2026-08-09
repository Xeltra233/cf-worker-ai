// Safe response and error envelope helpers.
package gateway

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
)

type safeError struct {
	Status  int
	Code    string
	Message string
	Headers map[string]string
}

var safeErrors = struct {
	BadBody        safeError
	Configuration  safeError
	Internal       safeError
	NotFound       safeError
	NotImplemented safeError
	TooLarge       safeError
	Unauthorized   safeError
}{
	BadBody:        safeError{Status: 400, Code: "invalid_request_body", Message: "Invalid request body."},
	Configuration:  safeError{Status: 500, Code: "configuration_error", Message: "Gateway configuration error."},
	Internal:       safeError{Status: 500, Code: "internal_error", Message: "Internal server error."},
	NotFound:       safeError{Status: 404, Code: "not_found", Message: "Not found."},
	NotImplemented: safeError{Status: 501, Code: "not_implemented", Message: "Endpoint implementation is pending."},
	TooLarge:       safeError{Status: 413, Code: "request_too_large", Message: "Request body is too large."},
	Unauthorized: safeError{
		Status:  401,
		Code:    "invalid_api_key",
		Message: "Invalid or missing API key.",
		Headers: map[string]string{"WWW-Authenticate": `Bearer realm="cf-worker-ai"`},
	},
}

func applyCommonHeaders(header http.Header, requestID string) {
	header.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, x-api-key, anthropic-version, anthropic-beta, x-goog-api-key")
	header.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	header.Set("Access-Control-Allow-Origin", "*")
	header.Set("Access-Control-Expose-Headers", "x-request-id, request-id")
	header.Set("Access-Control-Max-Age", "86400")
	header.Set("Cache-Control", "no-store")
	header.Set("X-Request-Id", requestID)
	header.Set("Request-Id", requestID)
}

func writePreflight(response http.ResponseWriter, requestID string) {
	applyCommonHeaders(response.Header(), requestID)
	response.WriteHeader(http.StatusNoContent)
}

func writeJSON(response http.ResponseWriter, requestID string, status int, body any) {
	applyCommonHeaders(response.Header(), requestID)
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(body)
}

func writeSafeError(response http.ResponseWriter, requestID string, protocol Protocol, problem safeError) {
	for name, value := range problem.Headers {
		response.Header().Set(name, value)
	}

	body := safeErrorBody(requestID, protocol, problem)
	writeJSON(response, requestID, problem.Status, body)
}

func safeErrorBody(requestID string, protocol Protocol, problem safeError) any {
	switch protocol {
	case ProtocolOpenAI:
		return map[string]any{"error": map[string]any{
			"message": problem.Message,
			"type":    errorType(problem.Status),
			"param":   nil,
			"code":    problem.Code,
		}}
	case ProtocolAnthropic:
		return map[string]any{
			"type": "error",
			"error": map[string]any{
				"type":    anthropicErrorType(problem.Status),
				"message": problem.Message,
			},
			"request_id": requestID,
		}
	case ProtocolGemini:
		return map[string]any{"error": map[string]any{
			"code":    problem.Status,
			"message": problem.Message,
			"status":  geminiErrorStatus(problem.Status),
		}}
	default:
		return map[string]any{"error": map[string]any{
			"code":    problem.Code,
			"message": problem.Message,
		}}
	}
}

func anthropicErrorType(status int) string {
	switch status {
	case http.StatusBadRequest, http.StatusMethodNotAllowed, http.StatusUnsupportedMediaType, http.StatusUnprocessableEntity:
		return "invalid_request_error"
	case http.StatusUnauthorized:
		return "authentication_error"
	case http.StatusForbidden:
		return "permission_error"
	case http.StatusNotFound:
		return "not_found_error"
	case http.StatusConflict:
		return "conflict_error"
	case http.StatusRequestEntityTooLarge:
		return "request_too_large"
	case http.StatusTooManyRequests:
		return "rate_limit_error"
	case http.StatusGatewayTimeout:
		return "timeout_error"
	case 529:
		return "overloaded_error"
	default:
		if status >= http.StatusInternalServerError {
			return "api_error"
		}
		return "invalid_request_error"
	}
}

func errorType(status int) string {
	if status == http.StatusUnauthorized {
		return "authentication_error"
	}
	if status >= http.StatusInternalServerError {
		return "api_error"
	}
	return "invalid_request_error"
}

func geminiErrorStatus(status int) string {
	switch status {
	case http.StatusBadRequest, http.StatusUnsupportedMediaType, http.StatusUnprocessableEntity:
		return "INVALID_ARGUMENT"
	case http.StatusUnauthorized:
		return "UNAUTHENTICATED"
	case http.StatusForbidden:
		return "PERMISSION_DENIED"
	case http.StatusNotFound:
		return "NOT_FOUND"
	case http.StatusConflict:
		return "FAILED_PRECONDITION"
	case http.StatusMethodNotAllowed:
		return "METHOD_NOT_ALLOWED"
	case http.StatusRequestEntityTooLarge, http.StatusTooManyRequests:
		return "RESOURCE_EXHAUSTED"
	case http.StatusNotImplemented:
		return "UNIMPLEMENTED"
	case http.StatusBadGateway, http.StatusServiceUnavailable:
		return "UNAVAILABLE"
	case http.StatusGatewayTimeout:
		return "DEADLINE_EXCEEDED"
	case http.StatusInternalServerError:
		return "INTERNAL"
	default:
		return "UNKNOWN"
	}
}

func newRequestID() string {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "request-id-unavailable"
	}
	value[6] = (value[6] & 0x0f) | 0x40
	value[8] = (value[8] & 0x3f) | 0x80
	encoded := make([]byte, 32)
	hex.Encode(encoded, value[:])
	return string(encoded)
}
