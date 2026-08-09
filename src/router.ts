export type ApiProtocol = "generic" | "openai" | "anthropic" | "gemini";

export type RouteId =
  | "health"
  | "models"
  | "completions"
  | "chat-completions"
  | "responses"
  | "anthropic-messages"
  | "gemini-generate"
  | "gemini-stream-generate";

export interface RouteDefinition {
  id: RouteId;
  protocol: ApiProtocol;
  allowedMethods: readonly string[];
  requiresAuth: boolean;
  consumesBody: boolean;
}

export type RouteMatch =
  | { kind: "not-found" }
  | { kind: "method-not-allowed"; route: RouteDefinition }
  | { kind: "matched"; route: RouteDefinition };

const HEALTH_ROUTE: RouteDefinition = {
  id: "health",
  protocol: "generic",
  allowedMethods: ["GET"],
  requiresAuth: false,
  consumesBody: false,
};

const EXACT_ROUTES = new Map<string, RouteDefinition>([
  [
    "/v1/models",
    {
      id: "models",
      protocol: "openai",
      allowedMethods: ["GET"],
      requiresAuth: true,
      consumesBody: false,
    },
  ],
  [
    "/v1/completions",
    {
      id: "completions",
      protocol: "openai",
      allowedMethods: ["POST"],
      requiresAuth: true,
      consumesBody: true,
    },
  ],
  [
    "/v1/chat/completions",
    {
      id: "chat-completions",
      protocol: "openai",
      allowedMethods: ["POST"],
      requiresAuth: true,
      consumesBody: true,
    },
  ],
  [
    "/v1/responses",
    {
      id: "responses",
      protocol: "openai",
      allowedMethods: ["POST"],
      requiresAuth: true,
      consumesBody: true,
    },
  ],
  [
    "/v1/messages",
    {
      id: "anthropic-messages",
      protocol: "anthropic",
      allowedMethods: ["POST"],
      requiresAuth: true,
      consumesBody: true,
    },
  ],
]);

const GEMINI_ROUTE_PATTERN =
  /^\/v1beta\/models\/[^/:]+:(generateContent|streamGenerateContent)$/;

function findRoute(pathname: string): RouteDefinition | undefined {
  if (pathname === "/health") {
    return HEALTH_ROUTE;
  }

  const exactRoute = EXACT_ROUTES.get(pathname);
  if (exactRoute !== undefined) {
    return exactRoute;
  }

  const geminiMatch = GEMINI_ROUTE_PATTERN.exec(pathname);
  if (geminiMatch === null) {
    return undefined;
  }

  return {
    id:
      geminiMatch[1] === "generateContent"
        ? "gemini-generate"
        : "gemini-stream-generate",
    protocol: "gemini",
    allowedMethods: ["POST"],
    requiresAuth: true,
    consumesBody: true,
  };
}

export function matchRoute(pathname: string, method: string): RouteMatch {
  const route = findRoute(pathname);
  if (route === undefined) {
    return { kind: "not-found" };
  }

  if (!route.allowedMethods.includes(method.toUpperCase())) {
    return { kind: "method-not-allowed", route };
  }

  return { kind: "matched", route };
}
