// Route contract tests.
package gateway

import "testing"

func TestMatchRoute(t *testing.T) {
	tests := []struct {
		path   string
		method string
		id     RouteID
	}{
		{path: "/health", method: "GET", id: RouteHealth},
		{path: "/v1/models", method: "GET", id: RouteModels},
		{path: "/v1/completions", method: "POST", id: RouteCompletions},
		{path: "/v1/chat/completions", method: "POST", id: RouteChatCompletions},
		{path: "/v1/responses", method: "POST", id: RouteResponses},
		{path: "/v1/messages", method: "POST", id: RouteAnthropicMessages},
		{path: "/v1beta/models/gpt-oss-20b:generateContent", method: "POST", id: RouteGeminiGenerate},
		{path: "/v1beta/models/gpt-oss-20b:streamGenerateContent", method: "POST", id: RouteGeminiStreamGenerate},
	}
	for _, test := range tests {
		route, match := MatchRoute(test.path, test.method)
		if match != RouteMatched || route.ID != test.id {
			t.Errorf("MatchRoute(%q, %q) = (%#v, %v)", test.path, test.method, route, match)
		}
	}
}

func TestMatchRouteBoundaries(t *testing.T) {
	if _, match := MatchRoute("/v1/models", "POST"); match != RouteMethodNotAllowed {
		t.Fatalf("wrong method match = %v", match)
	}
	for _, path := range []string{
		"/unknown",
		"/v1beta/models/@cf/openai/gpt-oss-20b:generateContent",
		"/v1beta/models/:generateContent",
	} {
		if _, match := MatchRoute(path, "POST"); match != RouteNotFound {
			t.Errorf("MatchRoute(%q) = %v", path, match)
		}
	}
}
