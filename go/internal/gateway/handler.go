// HTTP handler composition for the gateway boundary.
package gateway

import (
	"errors"
	"net/http"
	"time"

	"github.com/xeltra233/cf-worker-ai/internal/cloudflareai"
)

const DefaultReadHeaderTimeout = 10 * time.Second

type Handler struct {
	getenv        EnvGetter
	clientFactory cloudflareClientFactory
}

func NewHandler(getenv EnvGetter) http.Handler {
	return newHandler(getenv, defaultCloudflareClientFactory)
}

func newHandler(getenv EnvGetter, factory cloudflareClientFactory) http.Handler {
	if factory == nil {
		factory = defaultCloudflareClientFactory
	}
	return &Handler{getenv: getenv, clientFactory: factory}
}

func (handler *Handler) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	requestID := newRequestID()
	if request.Method == http.MethodOptions {
		writePreflight(response, requestID)
		return
	}

	route, match := MatchRoute(request.URL.Path, request.Method)
	if match == RouteNotFound {
		writeSafeError(response, requestID, ProtocolGeneric, safeErrors.NotFound)
		return
	}
	if match == RouteMethodNotAllowed {
		response.Header().Set("Allow", route.Method)
		writeSafeError(response, requestID, route.Protocol, safeError{
			Status:  http.StatusMethodNotAllowed,
			Code:    "method_not_allowed",
			Message: "Method not allowed.",
		})
		return
	}
	if !route.RequiresAuth {
		writeJSON(response, requestID, http.StatusOK, map[string]string{"status": "ok"})
		return
	}

	config, err := LoadConfig(handler.getenv)
	if err != nil {
		writeSafeError(response, requestID, route.Protocol, safeErrors.Configuration)
		return
	}
	if !AuthenticateRequest(request, route.Protocol, config.GatewayAPIKey) {
		writeSafeError(response, requestID, route.Protocol, safeErrors.Unauthorized)
		return
	}

	var body []byte
	if route.ConsumesBody {
		defer request.Body.Close()
		body, err = ReadLimitedBody(request, MaxRequestBodyBytes)
		if err != nil {
			switch {
			case errors.Is(err, ErrRequestBodyTooLarge):
				writeSafeError(response, requestID, route.Protocol, safeErrors.TooLarge)
			default:
				writeSafeError(response, requestID, route.Protocol, safeErrors.BadBody)
			}
			return
		}
	}

	switch route.ID {
	case RouteModels, RouteChatCompletions, RouteCompletions, RouteResponses, RouteAnthropicMessages, RouteGeminiGenerate, RouteGeminiStreamGenerate:
		client, err := handler.clientFactory(config)
		if err != nil || client == nil {
			writeSafeError(response, requestID, route.Protocol, safeErrors.Configuration)
			return
		}
		switch route.ID {
		case RouteModels:
			handleOpenAIModels(response, request, requestID, client)
		case RouteChatCompletions:
			handleOpenAIChatCompletions(response, request, requestID, body, client)
		case RouteCompletions:
			handleOpenAICompletions(response, request, requestID, body, client)
		case RouteResponses:
			handleOpenAIResponses(response, request, requestID, body, client)
		case RouteAnthropicMessages:
			handleAnthropicMessages(response, request, requestID, body, client)
		case RouteGeminiGenerate:
			handleGeminiGenerateContent(response, request, requestID, body, client, false)
		case RouteGeminiStreamGenerate:
			handleGeminiGenerateContent(response, request, requestID, body, client, true)
		}
	default:
		writeSafeError(response, requestID, route.Protocol, safeErrors.NotImplemented)
	}
}

func defaultCloudflareClientFactory(config Config) (cloudflareAIClient, error) {
	return cloudflareai.NewClient(config.AccountID, config.APIToken, cloudflareai.Options{})
}
