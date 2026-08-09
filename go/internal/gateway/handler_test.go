// HTTP boundary and concurrency tests.
package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func validTestEnv() EnvGetter {
	return envGetter(map[string]string{
		"CF_ACCOUNT_ID":   testAccountID,
		"CF_API_TOKEN":    testAPIToken,
		"GATEWAY_API_KEY": testGatewayKey,
	})
}

func performRequest(handler http.Handler, method, target string, headers http.Header, body io.Reader) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, target, body)
	request.Header = headers.Clone()
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func TestHealthAndPreflightDoNotRequireSecrets(t *testing.T) {
	handler := NewHandler(envGetter(nil))
	health := performRequest(handler, http.MethodGet, "https://gateway.example/health", nil, nil)
	if health.Code != http.StatusOK {
		t.Fatalf("health status = %d", health.Code)
	}
	var body map[string]string
	if err := json.Unmarshal(health.Body.Bytes(), &body); err != nil || body["status"] != "ok" {
		t.Fatalf("health body = %q, error = %v", health.Body.String(), err)
	}

	preflight := performRequest(handler, http.MethodOptions, "https://gateway.example/v1/chat/completions", nil, nil)
	if preflight.Code != http.StatusNoContent {
		t.Fatalf("preflight status = %d", preflight.Code)
	}
	if preflight.Header().Get("Access-Control-Allow-Origin") != "*" || !strings.Contains(preflight.Header().Get("Access-Control-Allow-Headers"), "x-goog-api-key") {
		t.Fatalf("preflight headers = %#v", preflight.Header())
	}
}

func TestKnownAndUnknownRouteErrors(t *testing.T) {
	handler := NewHandler(envGetter(nil))
	unknown := performRequest(handler, http.MethodGet, "https://gateway.example/unknown?key=query-secret", nil, nil)
	if unknown.Code != http.StatusNotFound || strings.Contains(unknown.Body.String(), "query-secret") {
		t.Fatalf("unknown response = %d %q", unknown.Code, unknown.Body.String())
	}

	wrongMethod := performRequest(handler, http.MethodGet, "https://gateway.example/v1/messages", nil, nil)
	if wrongMethod.Code != http.StatusMethodNotAllowed || wrongMethod.Header().Get("Allow") != http.MethodPost {
		t.Fatalf("wrong method response = %d %#v", wrongMethod.Code, wrongMethod.Header())
	}
	if !strings.Contains(wrongMethod.Body.String(), `"type":"error"`) {
		t.Fatalf("wrong method body = %q", wrongMethod.Body.String())
	}
}

func TestProtectedRoutesAcceptProtocolCredentials(t *testing.T) {
	handler := NewHandler(validTestEnv())
	tests := []struct {
		name    string
		target  string
		headers http.Header
		status  int
	}{
		{name: "openai", target: "/v1/chat/completions", headers: http.Header{"Authorization": {"Bearer " + testGatewayKey}}, status: http.StatusBadRequest},
		{name: "openai responses validation", target: "/v1/responses", headers: http.Header{"Authorization": {"Bearer " + testGatewayKey}}, status: http.StatusBadRequest},
		{name: "anthropic header", target: "/v1/messages", headers: http.Header{"X-Api-Key": {testGatewayKey}}, status: http.StatusBadRequest},
		{name: "anthropic bearer", target: "/v1/messages", headers: http.Header{"Authorization": {"Bearer " + testGatewayKey}}, status: http.StatusBadRequest},
		{name: "gemini header", target: "/v1beta/models/gpt-oss-20b:generateContent", headers: http.Header{"X-Goog-Api-Key": {testGatewayKey}}, status: http.StatusNotImplemented},
		{name: "gemini bearer", target: "/v1beta/models/gpt-oss-20b:generateContent", headers: http.Header{"Authorization": {"Bearer " + testGatewayKey}}, status: http.StatusNotImplemented},
		{name: "gemini query", target: "/v1beta/models/gpt-oss-20b:generateContent?key=" + testGatewayKey, headers: http.Header{}, status: http.StatusNotImplemented},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response := performRequest(handler, http.MethodPost, "https://gateway.example"+test.target, test.headers, strings.NewReader("{}"))
			if response.Code != test.status {
				t.Fatalf("status = %d, body = %q", response.Code, response.Body.String())
			}
		})
	}
}

func TestAuthenticationFailuresDoNotLeakCredentials(t *testing.T) {
	handler := NewHandler(validTestEnv())
	for _, headers := range []http.Header{
		{},
		{"Authorization": {"Bearer wrong-key"}},
		{"X-Api-Key": {testGatewayKey}},
	} {
		response := performRequest(handler, http.MethodPost, "https://gateway.example/v1/responses", headers, strings.NewReader("{}"))
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d", response.Code)
		}
		for _, forbidden := range []string{testGatewayKey, testAPIToken, "wrong-key"} {
			if strings.Contains(response.Body.String(), forbidden) {
				t.Fatalf("response leaked %q: %q", forbidden, response.Body.String())
			}
		}
	}
}

func TestConfigurationFailureIsGeneric(t *testing.T) {
	handler := NewHandler(envGetter(map[string]string{
		"CF_ACCOUNT_ID":   "invalid-account",
		"CF_API_TOKEN":    testAPIToken,
		"GATEWAY_API_KEY": testGatewayKey,
	}))
	response := performRequest(handler, http.MethodPost, "https://gateway.example/v1/chat/completions", http.Header{"Authorization": {"Bearer " + testGatewayKey}}, strings.NewReader("{}"))
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", response.Code)
	}
	for _, forbidden := range []string{"CF_ACCOUNT_ID", "CF_API_TOKEN", "GATEWAY_API_KEY", "invalid-account", testAPIToken, testGatewayKey} {
		if strings.Contains(response.Body.String(), forbidden) {
			t.Fatalf("response leaked %q: %q", forbidden, response.Body.String())
		}
	}
}

func TestRequestBodyLimit(t *testing.T) {
	handler := NewHandler(validTestEnv())
	response := performRequest(
		handler,
		http.MethodPost,
		"https://gateway.example/v1/chat/completions",
		http.Header{"Authorization": {"Bearer " + testGatewayKey}},
		bytes.NewReader(make([]byte, MaxRequestBodyBytes+1)),
	)
	if response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, body = %q", response.Code, response.Body.String())
	}
}

func TestCommonHeadersAreApplied(t *testing.T) {
	handler := NewHandler(validTestEnv())
	response := performRequest(handler, http.MethodGet, "https://gateway.example/health", nil, nil)
	for name, want := range map[string]string{
		"Access-Control-Allow-Origin": "*",
		"Cache-Control":               "no-store",
	} {
		if got := response.Header().Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if response.Header().Get("X-Request-Id") == "" {
		t.Error("X-Request-Id is empty")
	}
	if response.Header().Get("Request-Id") != response.Header().Get("X-Request-Id") {
		t.Errorf("Request-Id = %q, X-Request-Id = %q", response.Header().Get("Request-Id"), response.Header().Get("X-Request-Id"))
	}
}

func TestHandlerSupportsConcurrentRequests(t *testing.T) {
	handler := NewHandler(validTestEnv())
	const requestCount = 192

	var wait sync.WaitGroup
	errorsChannel := make(chan error, requestCount)
	requestIDs := make(chan string, requestCount)
	for index := 0; index < requestCount; index++ {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			var response *httptest.ResponseRecorder
			switch index % 4 {
			case 0:
				response = performRequest(handler, http.MethodGet, "https://gateway.example/health", nil, nil)
				if response.Code != http.StatusOK {
					errorsChannel <- fmt.Errorf("health status %d", response.Code)
					return
				}
			case 1:
				response = performRequest(handler, http.MethodOptions, "https://gateway.example/v1/messages", nil, nil)
				if response.Code != http.StatusNoContent {
					errorsChannel <- fmt.Errorf("preflight status %d", response.Code)
					return
				}
			case 2:
				response = performRequest(handler, http.MethodPost, "https://gateway.example/v1/messages", http.Header{"X-Api-Key": {testGatewayKey}}, strings.NewReader("{}"))
				if response.Code != http.StatusBadRequest {
					errorsChannel <- fmt.Errorf("authorized status %d", response.Code)
					return
				}
			default:
				response = performRequest(handler, http.MethodPost, "https://gateway.example/v1/responses", http.Header{"Authorization": {"Bearer wrong"}}, strings.NewReader("{}"))
				if response.Code != http.StatusUnauthorized {
					errorsChannel <- fmt.Errorf("unauthorized status %d", response.Code)
					return
				}
			}
			requestIDs <- response.Header().Get("X-Request-Id")
		}(index)
	}
	wait.Wait()
	close(errorsChannel)
	close(requestIDs)
	for err := range errorsChannel {
		t.Error(err)
	}

	seen := make(map[string]struct{}, requestCount)
	for requestID := range requestIDs {
		if requestID == "" {
			t.Error("empty request ID")
			continue
		}
		if _, exists := seen[requestID]; exists {
			t.Errorf("duplicate request ID %q", requestID)
		}
		seen[requestID] = struct{}{}
	}
	if len(seen) != requestCount {
		t.Fatalf("unique request IDs = %d, want %d", len(seen), requestCount)
	}
}
