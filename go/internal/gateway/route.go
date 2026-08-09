// Public route definitions and matching.
package gateway

import "strings"

type Protocol string

const (
	ProtocolGeneric   Protocol = "generic"
	ProtocolOpenAI    Protocol = "openai"
	ProtocolAnthropic Protocol = "anthropic"
	ProtocolGemini    Protocol = "gemini"
)

type RouteID string

const (
	RouteHealth               RouteID = "health"
	RouteModels               RouteID = "models"
	RouteCompletions          RouteID = "completions"
	RouteChatCompletions      RouteID = "chat-completions"
	RouteResponses            RouteID = "responses"
	RouteAnthropicMessages    RouteID = "anthropic-messages"
	RouteGeminiGenerate       RouteID = "gemini-generate"
	RouteGeminiStreamGenerate RouteID = "gemini-stream-generate"
)

type Route struct {
	ID           RouteID
	Protocol     Protocol
	Method       string
	RequiresAuth bool
	ConsumesBody bool
}

type RouteMatch int

const (
	RouteNotFound RouteMatch = iota
	RouteMethodNotAllowed
	RouteMatched
)

func MatchRoute(path, method string) (Route, RouteMatch) {
	route, found := routeForPath(path)
	if !found {
		return Route{}, RouteNotFound
	}
	if !strings.EqualFold(method, route.Method) {
		return route, RouteMethodNotAllowed
	}
	return route, RouteMatched
}

func routeForPath(path string) (Route, bool) {
	switch path {
	case "/health":
		return Route{ID: RouteHealth, Protocol: ProtocolGeneric, Method: "GET"}, true
	case "/v1/models":
		return protectedRoute(RouteModels, ProtocolOpenAI, "GET", false), true
	case "/v1/completions":
		return protectedRoute(RouteCompletions, ProtocolOpenAI, "POST", true), true
	case "/v1/chat/completions":
		return protectedRoute(RouteChatCompletions, ProtocolOpenAI, "POST", true), true
	case "/v1/responses":
		return protectedRoute(RouteResponses, ProtocolOpenAI, "POST", true), true
	case "/v1/messages":
		return protectedRoute(RouteAnthropicMessages, ProtocolAnthropic, "POST", true), true
	}

	const prefix = "/v1beta/models/"
	if !strings.HasPrefix(path, prefix) {
		return Route{}, false
	}
	remainder := strings.TrimPrefix(path, prefix)
	if model, ok := strings.CutSuffix(remainder, ":generateContent"); ok && validGeminiModelPath(model) {
		return protectedRoute(RouteGeminiGenerate, ProtocolGemini, "POST", true), true
	}
	if model, ok := strings.CutSuffix(remainder, ":streamGenerateContent"); ok && validGeminiModelPath(model) {
		return protectedRoute(RouteGeminiStreamGenerate, ProtocolGemini, "POST", true), true
	}
	return Route{}, false
}

func protectedRoute(id RouteID, protocol Protocol, method string, consumesBody bool) Route {
	return Route{
		ID:           id,
		Protocol:     protocol,
		Method:       method,
		RequiresAuth: true,
		ConsumesBody: consumesBody,
	}
}

func validGeminiModelPath(model string) bool {
	return model != "" && !strings.ContainsAny(model, "/:")
}
