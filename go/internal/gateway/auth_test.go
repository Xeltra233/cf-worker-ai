// Authentication contract tests.
package gateway

import (
	"net/http"
	"net/url"
	"testing"
)

func TestAuthenticateRequest(t *testing.T) {
	tests := []struct {
		name       string
		protocol   Protocol
		headers    http.Header
		query      url.Values
		authorized bool
	}{
		{name: "openai bearer", protocol: ProtocolOpenAI, headers: http.Header{"Authorization": {"Bearer " + testGatewayKey}}, authorized: true},
		{name: "openai rejects x api key", protocol: ProtocolOpenAI, headers: http.Header{"X-Api-Key": {testGatewayKey}}},
		{name: "anthropic bearer", protocol: ProtocolAnthropic, headers: http.Header{"Authorization": {"Bearer " + testGatewayKey}}, authorized: true},
		{name: "anthropic x api key", protocol: ProtocolAnthropic, headers: http.Header{"X-Api-Key": {testGatewayKey}}, authorized: true},
		{name: "anthropic matching carriers", protocol: ProtocolAnthropic, headers: http.Header{"Authorization": {"Bearer " + testGatewayKey}, "X-Api-Key": {testGatewayKey}}, authorized: true},
		{name: "anthropic conflicting carriers", protocol: ProtocolAnthropic, headers: http.Header{"Authorization": {"Bearer " + testGatewayKey}, "X-Api-Key": {"different"}}},
		{name: "gemini bearer", protocol: ProtocolGemini, headers: http.Header{"Authorization": {"Bearer " + testGatewayKey}}, authorized: true},
		{name: "gemini header", protocol: ProtocolGemini, headers: http.Header{"X-Goog-Api-Key": {testGatewayKey}}, authorized: true},
		{name: "gemini query", protocol: ProtocolGemini, query: url.Values{"key": {testGatewayKey}}, authorized: true},
		{name: "gemini matching carriers", protocol: ProtocolGemini, headers: http.Header{"X-Goog-Api-Key": {testGatewayKey}}, query: url.Values{"key": {testGatewayKey, testGatewayKey}}, authorized: true},
		{name: "gemini conflicting carriers", protocol: ProtocolGemini, headers: http.Header{"X-Goog-Api-Key": {"different"}}, query: url.Values{"key": {testGatewayKey}}},
		{name: "malformed bearer", protocol: ProtocolAnthropic, headers: http.Header{"Authorization": {testGatewayKey}, "X-Api-Key": {testGatewayKey}}},
		{name: "wrong key", protocol: ProtocolOpenAI, headers: http.Header{"Authorization": {"Bearer wrong"}}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requestURL := &url.URL{Scheme: "https", Host: "gateway.example", Path: "/"}
			requestURL.RawQuery = test.query.Encode()
			request := &http.Request{Header: test.headers, URL: requestURL}
			if got := AuthenticateRequest(request, test.protocol, testGatewayKey); got != test.authorized {
				t.Fatalf("AuthenticateRequest() = %v, want %v", got, test.authorized)
			}
		})
	}
}
