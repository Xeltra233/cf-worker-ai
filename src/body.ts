export const MAX_REQUEST_BODY_BYTES = 1024 * 1024;

export class RequestBodyTooLargeError extends Error {
  constructor() {
    super("Request body is too large.");
    this.name = "RequestBodyTooLargeError";
  }
}

export class InvalidRequestBodyError extends Error {
  constructor() {
    super("Request body could not be read.");
    this.name = "InvalidRequestBodyError";
  }
}

function assertDeclaredLengthWithinLimit(
  request: Request,
  maximumBytes: number,
): void {
  const contentLength = request.headers.get("content-length");
  if (contentLength === null) {
    return;
  }

  if (!/^\d+$/.test(contentLength)) {
    throw new InvalidRequestBodyError();
  }

  if (BigInt(contentLength) > BigInt(maximumBytes)) {
    throw new RequestBodyTooLargeError();
  }
}

export async function readLimitedRequestBody(
  request: Request,
  maximumBytes = MAX_REQUEST_BODY_BYTES,
): Promise<Uint8Array> {
  assertDeclaredLengthWithinLimit(request, maximumBytes);

  if (request.body === null) {
    return new Uint8Array();
  }

  const reader = request.body.getReader();
  const chunks: Uint8Array[] = [];
  let totalBytes = 0;

  try {
    while (true) {
      const { done, value } = await reader.read();
      if (done) {
        break;
      }

      totalBytes += value.byteLength;
      if (totalBytes > maximumBytes) {
        try {
          await reader.cancel();
        } catch {
          // The size error below is the only client-visible failure.
        }
        throw new RequestBodyTooLargeError();
      }

      chunks.push(value);
    }
  } catch (error) {
    if (error instanceof RequestBodyTooLargeError) {
      throw error;
    }
    throw new InvalidRequestBodyError();
  } finally {
    reader.releaseLock();
  }

  const body = new Uint8Array(totalBytes);
  let offset = 0;
  for (const chunk of chunks) {
    body.set(chunk, offset);
    offset += chunk.byteLength;
  }

  return body;
}
