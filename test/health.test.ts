import { exports } from "cloudflare:workers";
import { describe, expect, it } from "vitest";

describe("health endpoint", () => {
  it("returns a JSON success response from the local Worker", async () => {
    const response = await exports.default.fetch("https://example.com/health");

    expect(response.status).toBe(200);
    expect(response.headers.get("content-type")).toContain("application/json");
    await expect(response.json()).resolves.toEqual({ status: "ok" });
  });
});
