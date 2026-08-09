// HTTP handler composition for the gateway boundary.
package gateway

import (
	"errors"
	"net/http"
	"time"
)

const DefaultReadHeaderTimeout = 10 * time.Second

type Handler struct {
	getenv EnvGetter
}

func NewHandler(getenv EnvGetter) http.Handler {
	return &Handler{getenv: getenv}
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

	if route.ConsumesBody {
		defer request.Body.Close()
		if _, err := ReadLimitedBody(request, MaxRequestBodyBytes); err != nil {
			switch {
			case errors.Is(err, ErrRequestBodyTooLarge):
				writeSafeError(response, requestID, route.Protocol, safeErrors.TooLarge)
			default:
				writeSafeError(response, requestID, route.Protocol, safeErrors.BadBody)
			}
			return
		}
	}

	writeSafeError(response, requestID, route.Protocol, safeErrors.NotImplemented)
}
