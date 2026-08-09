import assert from "node:assert/strict";
import test from "node:test";

import {
  createResponseBridge,
  maximumRequestBodyBytes,
  readRequestBody,
} from "./bridge.mjs";

const encoder = new TextEncoder();
const decoder = new TextDecoder();

function internalErrorResponse() {
  return Response.json(
    { error: { code: "internal_error", message: "Internal server error." } },
    { status: 500, headers: { "Cache-Control": "no-store" } },
  );
}

function nextTurn() {
  return new Promise((resolve) => setImmediate(resolve));
}

test("response bridge exposes chunks incrementally and propagates backpressure", async () => {
  const bridge = createResponseBridge(
    new Request("https://gateway.example/v1/responses"),
    internalErrorResponse,
  );
  bridge.sink.setCancel(() => {});
  bridge.sink.start(200, [
    ["content-type", "text/event-stream"],
    ["x-test", "stream"],
  ]);
  const response = await bridge.response;
  assert.equal(response.status, 200);
  assert.equal(response.headers.get("x-test"), "stream");

  let firstWriteResolved = false;
  const firstWrite = bridge.sink.write(encoder.encode("first"));
  void firstWrite.then(() => {
    firstWriteResolved = true;
  });
  await nextTurn();
  assert.equal(firstWriteResolved, false);

  const reader = response.body.getReader();
  const first = await reader.read();
  await firstWrite;
  assert.equal(decoder.decode(first.value), "first");

  const secondWrite = bridge.sink.write(encoder.encode("second"));
  const second = await reader.read();
  await secondWrite;
  assert.equal(decoder.decode(second.value), "second");

  const close = bridge.sink.close();
  const end = await reader.read();
  await close;
  assert.equal(end.done, true);
  bridge.sink.clearCancel();
});

test("response body cancellation invokes Go cancellation", async () => {
  let cancellations = 0;
  const bridge = createResponseBridge(
    new Request("https://gateway.example/v1/responses"),
    internalErrorResponse,
  );
  bridge.sink.setCancel(() => {
    cancellations += 1;
  });
  bridge.sink.start(200, [["content-type", "text/event-stream"]]);
  const response = await bridge.response;
  await response.body.cancel("client stopped reading");
  await nextTurn();
  assert.equal(cancellations, 1);
  bridge.sink.fail();
});

test("incoming request AbortSignal invokes Go cancellation once", async () => {
  const controller = new AbortController();
  let cancellations = 0;
  const bridge = createResponseBridge(
    new Request("https://gateway.example/v1/responses", {
      signal: controller.signal,
    }),
    internalErrorResponse,
  );
  bridge.sink.setCancel(() => {
    cancellations += 1;
  });
  bridge.sink.start(200, [["content-type", "text/event-stream"]]);
  await bridge.response;
  const pendingWrite = bridge.sink.write(encoder.encode("pending"));
  controller.abort();
  controller.abort();
  await assert.rejects(pendingWrite);
  await nextTurn();
  assert.equal(cancellations, 1);
  bridge.sink.fail();
});

test("request body reader returns only the configured bounded prefix", async () => {
  let cancelled = false;
  const chunks = [
    new Uint8Array(700_000),
    new Uint8Array(700_000),
  ];
  const stream = new ReadableStream({
    pull(controller) {
      const chunk = chunks.shift();
      if (chunk) {
        controller.enqueue(chunk);
      } else {
        controller.close();
      }
    },
    cancel() {
      cancelled = true;
    },
  });
  const request = new Request("https://gateway.example/v1/responses", {
    method: "POST",
    body: stream,
    duplex: "half",
  });
  const body = await readRequestBody(request);
  assert.equal(body.byteLength, maximumRequestBodyBytes + 1);
  assert.equal(cancelled, true);
});

test("failure before headers resolves a safe fallback response", async () => {
  const bridge = createResponseBridge(
    new Request("https://gateway.example/"),
    internalErrorResponse,
  );
  bridge.sink.fail();
  const response = await bridge.response;
  assert.equal(response.status, 500);
  assert.equal(response.headers.get("cache-control"), "no-store");
});

test("null-body statuses remain bodyless", async () => {
  const bridge = createResponseBridge(
    new Request("https://gateway.example/"),
    internalErrorResponse,
  );
  bridge.sink.setCancel(() => {});
  bridge.sink.start(204, [["x-test", "no-body"]]);
  const response = await bridge.response;
  assert.equal(response.body, null);
  await bridge.sink.close();
  bridge.sink.clearCancel();
});
