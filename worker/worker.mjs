import "./wasm_exec.js";
import wasmModule from "./app.wasm";

import { createResponseBridge, encodeRequest } from "./bridge.mjs";

const bridgeHandlerName = "__cfWorkerAIHandle";
let goRuntime;
let runtimeStarted = false;
let runtimeUnavailable = false;

function startRuntime() {
  if (runtimeStarted) {
    return;
  }
  runtimeStarted = true;
  goRuntime = new Go();
  const instance = new WebAssembly.Instance(wasmModule, goRuntime.importObject);
  void goRuntime.run(instance).then(
    () => {
      runtimeUnavailable = true;
      console.error("cf-worker-ai: Go/Wasm runtime exited unexpectedly");
    },
    (error) => {
      runtimeUnavailable = true;
      const detail =
        error instanceof Error
          ? error.name + ": " + error.message
          : "unknown error";
      console.error("cf-worker-ai: Go/Wasm runtime failed to start: " + detail);
    },
  );
}

function binding(value) {
  return typeof value === "string" ? value : "";
}

function internalErrorResponse() {
  return Response.json(
    {
      error: {
        code: "internal_error",
        message: "Internal server error.",
      },
    },
    {
      status: 500,
      headers: {
        "Access-Control-Allow-Origin": "*",
        "Cache-Control": "no-store",
      },
    },
  );
}

export default {
  async fetch(request, env) {
    let responseBridge;
    try {
      startRuntime();
      const handle = globalThis[bridgeHandlerName];
      if (runtimeUnavailable) {
        console.error("cf-worker-ai: Go/Wasm runtime is unavailable");
        return internalErrorResponse();
      }
      if (typeof handle !== "function") {
        console.error("cf-worker-ai: Go/Wasm request bridge is unavailable");
        return internalErrorResponse();
      }

      responseBridge = createResponseBridge(request, internalErrorResponse);
      const input = await encodeRequest(request);
      const bindings = {
        CF_ACCOUNT_ID: binding(env.CF_ACCOUNT_ID),
        CF_API_TOKEN: binding(env.CF_API_TOKEN),
        GATEWAY_API_KEY: binding(env.GATEWAY_API_KEY),
      };
      handle(input, bindings, responseBridge.sink);
      return await responseBridge.response;
    } catch {
      console.error("cf-worker-ai: request bridge failed");
      if (responseBridge) {
        responseBridge.sink.fail();
        return await responseBridge.response;
      }
      return internalErrorResponse();
    }
  },
};
