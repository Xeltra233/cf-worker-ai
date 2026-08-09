import "./wasm_exec.js";
import wasmModule from "./app.wasm";

const bridgeHandlerName = "__cfWorkerAIHandle";
const maximumRequestBodyBytes = 1024 * 1024;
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
          ? `${error.name}: ${error.message}`
          : "unknown error";
      console.error(`cf-worker-ai: Go/Wasm runtime failed to start: ${detail}`);
    },
  );
}

function binding(value) {
  return typeof value === "string" ? value : "";
}

async function encodeRequest(request) {
  return {
    method: request.method,
    url: request.url,
    headers: Array.from(request.headers.entries()),
    body: await readRequestBody(request),
  };
}

async function readRequestBody(request) {
  if (request.body === null) {
    return new Uint8Array(0);
  }

  const reader = request.body.getReader();
  const chunks = [];
  let totalBytes = 0;
  let exceeded = false;

  try {
    while (totalBytes <= maximumRequestBodyBytes) {
      const { done, value } = await reader.read();
      if (done) {
        break;
      }

      const remaining = maximumRequestBodyBytes + 1 - totalBytes;
      if (value.byteLength > remaining) {
        chunks.push(value.subarray(0, remaining));
        totalBytes += remaining;
        exceeded = true;
        break;
      }
      chunks.push(value);
      totalBytes += value.byteLength;
      if (totalBytes > maximumRequestBodyBytes) {
        exceeded = true;
        break;
      }
    }
  } finally {
    if (exceeded) {
      await reader.cancel();
    } else {
      reader.releaseLock();
    }
  }

  const body = new Uint8Array(totalBytes);
  let offset = 0;
  for (const chunk of chunks) {
    body.set(chunk, offset);
    offset += chunk.byteLength;
  }
  return body;
}

function decodeResponse(output) {
  if (
    output === null ||
    typeof output !== "object" ||
    !Number.isInteger(output.status) ||
    !Array.isArray(output.headers) ||
    !(output.body instanceof Uint8Array)
  ) {
    throw new Error("invalid Go bridge response");
  }

  const headers = new Headers();
  for (const entry of output.headers) {
    if (!Array.isArray(entry) || entry.length !== 2) {
      throw new Error("invalid Go bridge response header");
    }
    headers.append(entry[0], entry[1]);
  }
  const body = [101, 204, 205, 304].includes(output.status)
    ? null
    : output.body;
  return new Response(body, { status: output.status, headers });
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

      const input = await encodeRequest(request);
      const bindings = {
        CF_ACCOUNT_ID: binding(env.CF_ACCOUNT_ID),
        CF_API_TOKEN: binding(env.CF_API_TOKEN),
        GATEWAY_API_KEY: binding(env.GATEWAY_API_KEY),
      };
      const output = await new Promise((resolve) => {
        handle(input, bindings, resolve);
      });
      return decodeResponse(output);
    } catch {
      console.error("cf-worker-ai: request bridge failed");
      return internalErrorResponse();
    }
  },
};
