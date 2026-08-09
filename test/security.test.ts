import { describe, expect, it } from "vitest";

import { MAX_REQUEST_BODY_BYTES } from "../src/body";
import {
  ConfigurationError,
  loadGatewayConfig,
  type GatewayBindings,
} from "../src/config";
import worker from "../src/index";

const ACCOUNT_ID = "0123456789abcdef0123456789abcdef";
const API_TOKEN = "fake-upstream-token-for-tests";
const GATEWAY_KEY = "fake-gateway-key-for-tests";

const VALID_ENV: GatewayBindings = Object.freeze({
  CF_ACCOUNT_ID: ACCOUNT_ID,
  CF_API_TOKEN: API_TOKEN,
  GATEWAY_API_KEY: GATEWAY_KEY,
});

const ANTHROPIC_AUTH_CASES: HeadersInit[] = [
  { authorization: `Bearer ${GATEWAY_KEY}` },
  { "x-api-key": GATEWAY_KEY },
  { authorization: `Bearer ${GATEWAY_KEY}`, "x-api-key": GATEWAY_KEY },
];

const GEMINI_AUTH_CASES: Array<[string, HeadersInit]> = [
  [`?key=${GATEWAY_KEY}`, {}],
  ["", { authorization: `Bearer ${GATEWAY_KEY}` }],
  ["", { "x-goog-api-key": GATEWAY_KEY }],
  [
    `?key=${GATEWAY_KEY}`,
    { authorization: `Bearer ${GATEWAY_KEY}`, "x-goog-api-key": GATEWAY_KEY },
  ],
];

function dispatch(
  path: string,
  init: RequestInit = {},
  env: GatewayBindings = VALID_ENV,
): Promise<Response> {
  return worker.fetch(new Request(`https://gateway.example${path}`, init), env);
}

function authenticatedPost(headers: HeadersInit): RequestInit {
  return { method: "POST", headers, body: "{}" };
}

describe("configuration", () => {
  it("loads all three required bindings without altering their values", () => {
    expect(loadGatewayConfig(VALID_ENV)).toEqual({
      accountId: ACCOUNT_ID,
      apiToken: API_TOKEN,
      gatewayApiKey: GATEWAY_KEY,
    });
  });

  it.each([
    {},
    { ...VALID_ENV, CF_ACCOUNT_ID: "not-an-account-id" },
    { ...VALID_ENV, CF_API_TOKEN: "   " },
    { ...VALID_ENV, GATEWAY_API_KEY: "" },
  ])("rejects missing or malformed required bindings", (env) => {
    expect(() => loadGatewayConfig(env)).toThrow(ConfigurationError);
  });
});

describe("unauthenticated routes and HTTP boundaries", () => {
  it("allows preflight requests without bindings or credentials", async () => {
    const response = await dispatch(
      "/v1/chat/completions",
      {
        method: "OPTIONS",
        headers: { "access-control-request-method": "POST" },
      },
      {},
    );

    expect(response.status).toBe(204);
    expect(response.headers.get("access-control-allow-origin")).toBe("*");
    expect(response.headers.get("access-control-allow-methods")).toContain(
      "POST",
    );
    expect(response.headers.get("access-control-allow-headers")).toContain(
      "x-goog-api-key",
    );
  });

  it("returns a safe JSON 404 for unknown paths before loading secrets", async () => {
    const response = await dispatch("/unknown?key=query-secret", {}, {});
    const body = await response.text();

    expect(response.status).toBe(404);
    expect(response.headers.get("content-type")).toContain("application/json");
    expect(response.headers.get("access-control-allow-origin")).toBe("*");
    expect(body).not.toContain("query-secret");
  });

  it("returns 405 and an Allow header for a known path with the wrong method", async () => {
    const response = await dispatch("/v1/messages", { method: "GET" }, {});
    const body = (await response.json()) as { type: string };

    expect(response.status).toBe(405);
    expect(response.headers.get("allow")).toBe("POST");
    expect(body.type).toBe("error");
  });
});

describe("gateway authentication carriers", () => {
  it("accepts OpenAI Bearer authentication", async () => {
    const response = await dispatch(
      "/v1/chat/completions",
      authenticatedPost({
        authorization: `Bearer ${GATEWAY_KEY}`,
      }),
    );

    expect(response.status).toBe(501);
  });

  it.each(ANTHROPIC_AUTH_CASES)(
    "accepts Anthropic Bearer and x-api-key authentication",
    async (headers) => {
      const response = await dispatch(
        "/v1/messages",
        authenticatedPost(headers),
      );

      expect(response.status).toBe(501);
    },
  );

  it.each(GEMINI_AUTH_CASES)(
    "accepts Gemini query, Bearer, and x-goog-api-key authentication",
    async (query, headers) => {
      const response = await dispatch(
        `/v1beta/models/gpt-oss-20b:generateContent${query}`,
        authenticatedPost(headers),
      );

      expect(response.status).toBe(501);
    },
  );

  it("rejects missing, incorrect, and nonstandard OpenAI credentials", async () => {
    const requests = [
      authenticatedPost({}),
      authenticatedPost({ authorization: "Bearer wrong-key" }),
      authenticatedPost({ "x-api-key": GATEWAY_KEY }),
    ];

    for (const init of requests) {
      const response = await dispatch("/v1/responses", init);
      const body = await response.text();
      expect(response.status).toBe(401);
      expect(response.headers.get("www-authenticate")).toContain("Bearer");
      expect(body).not.toContain(GATEWAY_KEY);
      expect(body).not.toContain("wrong-key");
    }
  });

  it("rejects conflicting or malformed multi-carrier credentials", async () => {
    const anthropic = await dispatch(
      "/v1/messages",
      authenticatedPost({
        authorization: `Bearer ${GATEWAY_KEY}`,
        "x-api-key": "different-key",
      }),
    );
    const gemini = await dispatch(
      `/v1beta/models/gpt-oss-20b:generateContent?key=${encodeURIComponent(GATEWAY_KEY)}`,
      authenticatedPost({ "x-goog-api-key": "different-key" }),
    );
    const malformed = await dispatch(
      "/v1/messages",
      authenticatedPost({
        authorization: GATEWAY_KEY,
        "x-api-key": GATEWAY_KEY,
      }),
    );

    expect(anthropic.status).toBe(401);
    expect(gemini.status).toBe(401);
    expect(malformed.status).toBe(401);
  });
});

describe("safe failures and request body limits", () => {
  it("returns a generic configuration error without leaking names or values", async () => {
    const response = await dispatch(
      "/v1/chat/completions",
      authenticatedPost({ authorization: `Bearer ${GATEWAY_KEY}` }),
      {
        CF_ACCOUNT_ID: "invalid-account",
        CF_API_TOKEN: API_TOKEN,
        GATEWAY_API_KEY: GATEWAY_KEY,
      },
    );
    const body = await response.text();

    expect(response.status).toBe(500);
    for (const forbidden of [
      "CF_ACCOUNT_ID",
      "CF_API_TOKEN",
      "GATEWAY_API_KEY",
      "invalid-account",
      API_TOKEN,
      GATEWAY_KEY,
    ]) {
      expect(body).not.toContain(forbidden);
    }
  });

  it("rejects an actual body larger than one MiB", async () => {
    const response = await dispatch("/v1/chat/completions", {
      method: "POST",
      headers: { authorization: `Bearer ${GATEWAY_KEY}` },
      body: new Uint8Array(MAX_REQUEST_BODY_BYTES + 1),
    });
    const body = await response.text();

    expect(response.status).toBe(413);
    expect(body).not.toContain(GATEWAY_KEY);
    expect(response.headers.get("access-control-allow-origin")).toBe("*");
  });

  it("does not apply the body limit to the authenticated models GET route", async () => {
    const response = await dispatch("/v1/models", {
      headers: { authorization: `Bearer ${GATEWAY_KEY}` },
    });

    expect(response.status).toBe(501);
  });
});
