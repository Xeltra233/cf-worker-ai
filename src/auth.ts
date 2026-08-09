import type { ApiProtocol } from "./router";

type ProtectedProtocol = Exclude<ApiProtocol, "generic">;

interface CredentialCollection {
  credentials: string[];
  malformed: boolean;
}

function constantWorkEqual(left: string, right: string): boolean {
  const encoder = new TextEncoder();
  const leftBytes = encoder.encode(left);
  const rightBytes = encoder.encode(right);
  const length = Math.max(leftBytes.length, rightBytes.length);
  let difference = leftBytes.length ^ rightBytes.length;

  for (let index = 0; index < length; index += 1) {
    difference |= (leftBytes[index] ?? 0) ^ (rightBytes[index] ?? 0);
  }

  return difference === 0;
}

function bearerCredential(request: Request): CredentialCollection {
  const authorization = request.headers.get("authorization");
  if (authorization === null) {
    return { credentials: [], malformed: false };
  }

  const match = /^Bearer\s+(\S+)$/i.exec(authorization);
  if (match === null) {
    return { credentials: [], malformed: true };
  }

  return { credentials: [match[1]], malformed: false };
}

function headerCredential(
  request: Request,
  name: string,
): CredentialCollection {
  const value = request.headers.get(name);
  if (value === null) {
    return { credentials: [], malformed: false };
  }

  if (value.length === 0 || value.trim().length === 0) {
    return { credentials: [], malformed: true };
  }

  return { credentials: [value], malformed: false };
}

function queryCredentials(request: Request): CredentialCollection {
  const values = new URL(request.url).searchParams.getAll("key");
  if (values.some((value) => value.length === 0 || value.trim().length === 0)) {
    return { credentials: [], malformed: true };
  }

  return { credentials: values, malformed: false };
}

function collectCredentials(
  request: Request,
  protocol: ProtectedProtocol,
): CredentialCollection {
  const sources = [bearerCredential(request)];

  if (protocol === "anthropic") {
    sources.push(headerCredential(request, "x-api-key"));
  }

  if (protocol === "gemini") {
    sources.push(
      headerCredential(request, "x-goog-api-key"),
      queryCredentials(request),
    );
  }

  return {
    credentials: sources.flatMap((source) => source.credentials),
    malformed: sources.some((source) => source.malformed),
  };
}

export function authenticateGatewayRequest(
  request: Request,
  protocol: ProtectedProtocol,
  expectedKey: string,
): boolean {
  const { credentials, malformed } = collectCredentials(request, protocol);
  if (malformed || credentials.length === 0) {
    return false;
  }

  const firstCredential = credentials[0];
  const credentialsAgree = credentials.every((credential) =>
    constantWorkEqual(credential, firstCredential),
  );

  return credentialsAgree && constantWorkEqual(firstCredential, expectedKey);
}
