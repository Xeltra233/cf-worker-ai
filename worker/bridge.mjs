export const maximumRequestBodyBytes = 1024 * 1024;

const nullBodyStatuses = new Set([204, 205, 304]);

export async function encodeRequest(request) {
  return {
    method: request.method,
    url: request.url,
    headers: Array.from(request.headers.entries()),
    body: await readRequestBody(request),
  };
}

export async function readRequestBody(request) {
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
      try {
        await reader.cancel();
      } catch {
        // The bounded prefix is still useful to Go for its normal 413 response.
      }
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

export function createResponseBridge(request, internalErrorResponse) {
  if (typeof internalErrorResponse !== "function") {
    throw new TypeError("internalErrorResponse must be a function");
  }

  const transform = new TransformStream(
    undefined,
    { highWaterMark: 1 },
    { highWaterMark: 0 },
  );
  const writer = transform.writable.getWriter();
  let resolveResponse;
  const response = new Promise((resolve) => {
    resolveResponse = resolve;
  });

  let started = false;
  let responseSettled = false;
  let noBody = false;
  let terminal = "";
  let cancelCallback;
  let cancelPending = false;
  let cancelNotified = false;

  const fallback = () => {
    try {
      const value = internalErrorResponse();
      if (value instanceof Response) {
        return value;
      }
    } catch {
      // Fall through to the bridge-owned generic response.
    }
    return new Response(null, {
      status: 500,
      headers: { "Cache-Control": "no-store" },
    });
  };

  const settleFallback = () => {
    if (!responseSettled) {
      responseSettled = true;
      resolveResponse(fallback());
    }
  };

  const notifyCancel = () => {
    if (cancelNotified) {
      return;
    }
    if (typeof cancelCallback !== "function") {
      cancelPending = true;
      return;
    }
    cancelNotified = true;
    try {
      cancelCallback();
    } catch {
      // Go cancellation is best-effort and the stream rejection still unwinds writes.
    }
  };

  const signal = request?.signal;
  const abortListener = () => {
    notifyCancel();
    if (terminal !== "failed" && terminal !== "closed") {
      void writer
        .abort(new Error("Incoming request was aborted"))
        .catch(() => {});
    }
  };
  if (signal && typeof signal.addEventListener === "function") {
    signal.addEventListener("abort", abortListener, { once: true });
    if (signal.aborted) {
      abortListener();
    }
  }

  void writer.closed.catch(() => {
    if (terminal !== "failed" && terminal !== "closed") {
      notifyCancel();
    }
  });

  const sink = {
    setCancel(callback) {
      if (typeof callback !== "function") {
        throw new TypeError("cancel callback must be a function");
      }
      cancelCallback = callback;
      if (cancelPending || signal?.aborted) {
        notifyCancel();
      }
    },

    clearCancel() {
      if (signal && typeof signal.removeEventListener === "function") {
        signal.removeEventListener("abort", abortListener);
      }
      cancelCallback = undefined;
      cancelPending = false;
    },

    start(status, entries) {
      if (started || terminal !== "") {
        throw new Error("response already started");
      }
      if (
        !Number.isInteger(status) ||
        status < 200 ||
        status > 599 ||
        !Array.isArray(entries)
      ) {
        throw new TypeError("invalid response metadata");
      }

      const headers = new Headers();
      for (const entry of entries) {
        if (
          !Array.isArray(entry) ||
          entry.length !== 2 ||
          typeof entry[0] !== "string" ||
          typeof entry[1] !== "string"
        ) {
          throw new TypeError("invalid response header");
        }
        headers.append(entry[0], entry[1]);
      }

      started = true;
      noBody = nullBodyStatuses.has(status);
      responseSettled = true;
      resolveResponse(
        new Response(noBody ? null : transform.readable, { status, headers }),
      );
    },

    async write(chunk) {
      if (
        !started ||
        noBody ||
        terminal !== "" ||
        !(chunk instanceof Uint8Array)
      ) {
        throw new Error("response stream is not writable");
      }
      await writer.write(chunk.slice());
    },

    async close() {
      if (terminal === "closed") {
        return;
      }
      if (!started || terminal !== "") {
        throw new Error("response stream is not closable");
      }
      terminal = "closing";
      await writer.close();
      terminal = "closed";
    },

    fail() {
      if (terminal === "failed" || terminal === "closed") {
        return;
      }
      terminal = "failed";
      if (!started) {
        settleFallback();
      }
      void writer.abort(new Error("Go response stream failed")).catch(() => {});
      sink.clearCancel();
    },
  };

  return { response, sink };
}
