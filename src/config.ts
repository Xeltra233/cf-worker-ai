export interface GatewayBindings {
  CF_ACCOUNT_ID?: unknown;
  CF_API_TOKEN?: unknown;
  GATEWAY_API_KEY?: unknown;
}

export interface GatewayConfig {
  accountId: string;
  apiToken: string;
  gatewayApiKey: string;
}

const ACCOUNT_ID_PATTERN = /^[a-f0-9]{32}$/i;
const CONFIGURATION_ERROR_MESSAGE = "Gateway configuration is invalid.";

export class ConfigurationError extends Error {
  constructor() {
    super(CONFIGURATION_ERROR_MESSAGE);
    this.name = "ConfigurationError";
  }
}

function requireNonBlankString(value: unknown): string {
  if (
    typeof value !== "string" ||
    value.length === 0 ||
    value.trim().length === 0
  ) {
    throw new ConfigurationError();
  }

  return value;
}

export function loadGatewayConfig(env: GatewayBindings): GatewayConfig {
  const accountId = requireNonBlankString(env.CF_ACCOUNT_ID);
  const apiToken = requireNonBlankString(env.CF_API_TOKEN);
  const gatewayApiKey = requireNonBlankString(env.GATEWAY_API_KEY);

  if (!ACCOUNT_ID_PATTERN.test(accountId)) {
    throw new ConfigurationError();
  }

  return Object.freeze({ accountId, apiToken, gatewayApiKey });
}
