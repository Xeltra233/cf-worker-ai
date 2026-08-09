import { describe, expect, it } from "vitest";

import { matchRoute, type RouteId } from "../src/router";

const ROUTES: Array<[string, string, RouteId]> = [
  ["/health", "GET", "health"],
  ["/v1/models", "GET", "models"],
  ["/v1/completions", "POST", "completions"],
  ["/v1/chat/completions", "POST", "chat-completions"],
  ["/v1/responses", "POST", "responses"],
  ["/v1/messages", "POST", "anthropic-messages"],
  ["/v1beta/models/gpt-oss-20b:generateContent", "POST", "gemini-generate"],
  [
    "/v1beta/models/gpt-oss-20b:streamGenerateContent",
    "POST",
    "gemini-stream-generate",
  ],
];

describe("route matching", () => {
  it.each(ROUTES)("recognizes %s %s", (pathname, method, expectedId) => {
    const match = matchRoute(pathname, method);

    expect(match.kind).toBe("matched");
    if (match.kind === "matched") {
      expect(match.route.id).toBe(expectedId);
    }
  });

  it("distinguishes a wrong method from an unknown path", () => {
    expect(matchRoute("/v1/models", "POST").kind).toBe("method-not-allowed");
    expect(matchRoute("/v1/not-a-real-endpoint", "POST").kind).toBe(
      "not-found",
    );
  });

  it("does not accept vendor-qualified Gemini model paths", () => {
    expect(
      matchRoute(
        "/v1beta/models/@cf/openai/gpt-oss-20b:generateContent",
        "POST",
      ).kind,
    ).toBe("not-found");
  });
});
