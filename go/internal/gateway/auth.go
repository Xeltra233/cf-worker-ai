// Authentication helpers for supported downstream protocols.
package gateway

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"strings"
)

func AuthenticateRequest(request *http.Request, protocol Protocol, expectedKey string) bool {
	credentials, malformed := collectCredentials(request, protocol)
	if malformed || len(credentials) == 0 {
		return false
	}

	first := credentials[0]
	agree := true
	for _, credential := range credentials {
		if !constantTimeEqual(credential, first) {
			agree = false
		}
	}

	return agree && constantTimeEqual(first, expectedKey)
}

func collectCredentials(request *http.Request, protocol Protocol) ([]string, bool) {
	credentials, malformed := bearerCredentials(request.Header.Values("Authorization"))

	switch protocol {
	case ProtocolAnthropic:
		values, invalid := plainCredentials(request.Header.Values("x-api-key"))
		credentials = append(credentials, values...)
		malformed = malformed || invalid
	case ProtocolGemini:
		headerValues, invalidHeader := plainCredentials(request.Header.Values("x-goog-api-key"))
		queryValues, invalidQuery := plainCredentials(request.URL.Query()["key"])
		credentials = append(credentials, headerValues...)
		credentials = append(credentials, queryValues...)
		malformed = malformed || invalidHeader || invalidQuery
	case ProtocolOpenAI:
	default:
		return nil, true
	}

	return credentials, malformed
}

func bearerCredentials(values []string) ([]string, bool) {
	credentials := make([]string, 0, len(values))
	for _, value := range values {
		parts := strings.Fields(value)
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || !validCredential(parts[1]) {
			return nil, true
		}
		credentials = append(credentials, parts[1])
	}
	return credentials, false
}

func plainCredentials(values []string) ([]string, bool) {
	credentials := make([]string, 0, len(values))
	for _, value := range values {
		if !validCredential(value) {
			return nil, true
		}
		credentials = append(credentials, value)
	}
	return credentials, false
}

func validCredential(value string) bool {
	return value != "" && strings.TrimSpace(value) == value && !strings.ContainsAny(value, "\r\n")
}

func constantTimeEqual(left, right string) bool {
	leftHash := sha256.Sum256([]byte(left))
	rightHash := sha256.Sum256([]byte(right))
	return subtle.ConstantTimeCompare(leftHash[:], rightHash[:]) == 1
}
