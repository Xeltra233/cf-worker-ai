import type { ApiProtocol } from "./router";

const CORS_HEADERS: Readonly<Record<string, string>> = Object.freeze({
  "access-control-allow-headers":
    "Authorization, Content-Type, x-api-key, anthropic-version, anthropic-beta, x-goog-api-key",
  "access-control-allow-methods": "GET, POST, OPTIONS",
  "access-control-allow-origin": "*",
  "access-control-expose-headers": "x-request-id",
  "access-control-max-age": "86400",
  "cache-control": "no-store",
});

export interface SafeError {
  status: number;
  code: string;
  message: string;
  headers?: HeadersInit;
}

export function createRequestId(): string {
  return crypto.randomUUID();
}

function responseHeaders(requestId: string, initial?: HeadersInit): Headers {
  const headers = new Headers(initial);
  for (const [name, value] of Object.entries(CORS_HEADERS)) {
    headers.set(name, value);
  }
  headers.set("x-request-id", requestId);
  return headers;
}

export function jsonResponse(
  body: unknown,
  status: number,
  requestId: string,
  initialHeaders?: HeadersInit,
): Response {
  const headers = responseHeaders(requestId, initialHeaders);
  headers.set("content-type", "application/json; charset=utf-8");
  return new Response(JSON.stringify(body), { status, headers });
}

export function preflightResponse(requestId: string): Response {
  return new Response(null, {
    status: 204,
    headers: responseHeaders(requestId),
  });
}

function openAiError(error: SafeError): unknown {
  let type = "invalid_request_error";
  if (error.status === 401) {
    type = "authentication_error";
  } else if (error.status >= 500) {
    type = "api_error";
  }

  return {
    error: {
      message: error.message,
      type,
      param: null,
      code: error.code,
    },
  };
}

function anthropicError(error: SafeError, requestId: string): unknown {
  let type = "invalid_request_error";
  if (error.status === 401) {
    type = "authentication_error";
  } else if (error.status >= 500) {
    type = "api_error";
  }

  return {
    type: "error",
    error: { type, message: error.message },
    request_id: requestId,
  };
}

function geminiError(error: SafeError): unknown {
  const statuses: Record<number, string> = {
    400: "INVALID_ARGUMENT",
    401: "UNAUTHENTICATED",
    404: "NOT_FOUND",
    405: "METHOD_NOT_ALLOWED",
    413: "RESOURCE_EXHAUSTED",
    500: "INTERNAL",
    501: "UNIMPLEMENTED",
  };

  return {
    error: {
      code: error.status,
      message: error.message,
      status: statuses[error.status] ?? "UNKNOWN",
    },
  };
}

function genericError(error: SafeError): unknown {
  return { error: { code: error.code, message: error.message } };
}

export function errorResponse(
  protocol: ApiProtocol,
  error: SafeError,
  requestId: string,
): Response {
  let body: unknown;
  if (protocol === "openai") {
    body = openAiError(error);
  } else if (protocol === "anthropic") {
    body = anthropicError(error, requestId);
  } else if (protocol === "gemini") {
    body = geminiError(error);
  } else {
    body = genericError(error);
  }

  return jsonResponse(body, error.status, requestId, error.headers);
}
