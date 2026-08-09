import { authenticateGatewayRequest } from "./auth";
import {
  InvalidRequestBodyError,
  readLimitedRequestBody,
  RequestBodyTooLargeError,
} from "./body";
import {
  ConfigurationError,
  loadGatewayConfig,
  type GatewayBindings,
} from "./config";
import {
  createRequestId,
  errorResponse,
  jsonResponse,
  preflightResponse,
  type SafeError,
} from "./http";
import { matchRoute, type ApiProtocol } from "./router";

const SAFE_ERRORS = {
  badBody: {
    status: 400,
    code: "invalid_request_body",
    message: "Invalid request body.",
  },
  configuration: {
    status: 500,
    code: "configuration_error",
    message: "Gateway configuration error.",
  },
  internal: {
    status: 500,
    code: "internal_error",
    message: "Internal server error.",
  },
  notFound: { status: 404, code: "not_found", message: "Not found." },
  notImplemented: {
    status: 501,
    code: "not_implemented",
    message: "Endpoint implementation is pending.",
  },
  tooLarge: {
    status: 413,
    code: "request_too_large",
    message: "Request body is too large.",
  },
  unauthorized: {
    status: 401,
    code: "invalid_api_key",
    message: "Invalid or missing API key.",
    headers: { "www-authenticate": 'Bearer realm="cf-worker-ai"' },
  },
} as const satisfies Record<string, SafeError>;

const worker = {
  async fetch(request: Request, env: GatewayBindings): Promise<Response> {
    const requestId = createRequestId();

    if (request.method.toUpperCase() === "OPTIONS") {
      return preflightResponse(requestId);
    }

    const { pathname } = new URL(request.url);
    const routeMatch = matchRoute(pathname, request.method);

    if (routeMatch.kind === "not-found") {
      return errorResponse("generic", SAFE_ERRORS.notFound, requestId);
    }

    if (routeMatch.kind === "method-not-allowed") {
      return errorResponse(
        routeMatch.route.protocol,
        {
          status: 405,
          code: "method_not_allowed",
          message: "Method not allowed.",
          headers: { allow: routeMatch.route.allowedMethods.join(", ") },
        },
        requestId,
      );
    }

    const { route } = routeMatch;
    if (!route.requiresAuth) {
      return jsonResponse({ status: "ok" }, 200, requestId);
    }

    try {
      const config = loadGatewayConfig(env);
      const protocol = route.protocol as Exclude<ApiProtocol, "generic">;
      if (
        !authenticateGatewayRequest(request, protocol, config.gatewayApiKey)
      ) {
        return errorResponse(protocol, SAFE_ERRORS.unauthorized, requestId);
      }

      if (route.consumesBody) {
        await readLimitedRequestBody(request);
      }
    } catch (error) {
      if (error instanceof ConfigurationError) {
        return errorResponse(
          route.protocol,
          SAFE_ERRORS.configuration,
          requestId,
        );
      }
      if (error instanceof RequestBodyTooLargeError) {
        return errorResponse(route.protocol, SAFE_ERRORS.tooLarge, requestId);
      }
      if (error instanceof InvalidRequestBodyError) {
        return errorResponse(route.protocol, SAFE_ERRORS.badBody, requestId);
      }
      return errorResponse(route.protocol, SAFE_ERRORS.internal, requestId);
    }

    return errorResponse(route.protocol, SAFE_ERRORS.notImplemented, requestId);
  },
} satisfies ExportedHandler<Env>;

export default worker;
