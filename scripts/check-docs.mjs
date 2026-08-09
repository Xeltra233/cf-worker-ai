import { readFile } from "node:fs/promises";
import { spawnSync } from "node:child_process";

const repositoryRoot = new URL("../", import.meta.url);

async function read(name) {
  return await readFile(new URL(name, repositoryRoot), "utf8");
}

function fail(message) {
  throw new Error(`documentation check failed: ${message}`);
}

function requireText(source, values, label) {
  for (const value of values) {
    if (!source.includes(value)) {
      fail(`${label} is missing ${JSON.stringify(value)}`);
    }
  }
}

function parseEnvironmentFile(source, label) {
  const values = new Map();
  for (const rawLine of source.split(/\r?\n/u)) {
    const line = rawLine.trim();
    if (line === "" || line.startsWith("#")) {
      continue;
    }
    const separator = line.indexOf("=");
    if (separator <= 0) {
      fail(`${label} contains an invalid line`);
    }
    const name = line.slice(0, separator);
    const value = line.slice(separator + 1);
    if (values.has(name) || value === "") {
      fail(`${label} contains a duplicate or empty ${name}`);
    }
    values.set(name, value);
  }
  return values;
}

function checkExampleEnvironment(source, label, allowPort) {
  const values = parseEnvironmentFile(source, label);
  const required = ["CF_ACCOUNT_ID", "CF_API_TOKEN", "GATEWAY_API_KEY"];
  for (const name of required) {
    if (!values.has(name)) {
      fail(`${label} is missing ${name}`);
    }
  }
  const allowed = new Set(allowPort ? [...required, "PORT"] : required);
  for (const name of values.keys()) {
    if (!allowed.has(name)) {
      fail(`${label} contains unexpected ${name}`);
    }
  }
  if (values.get("CF_ACCOUNT_ID") !== "00000000000000000000000000000000") {
    fail(`${label} must use the zero Account ID placeholder`);
  }
  if (!values.get("CF_API_TOKEN").startsWith("replace-with-")) {
    fail(`${label} must use a Cloudflare Token placeholder`);
  }
  if (!values.get("GATEWAY_API_KEY").startsWith("replace-with-")) {
    fail(`${label} must use a gateway Key placeholder`);
  }
}

function codeBlocks(markdown, language) {
  const expression = new RegExp(
    "```" + language + "\\r?\\n([\\s\\S]*?)```",
    "gu",
  );
  return [...markdown.matchAll(expression)].map((match) => match[1]);
}

const readme = await read("README.md");
const environmentExample = await read(".env.example");
const workerExample = await read(".dev.vars.example");

requireText(
  readme,
  [
    "普通服务器部署",
    "Cloudflare Worker 部署",
    "OpenAI compatible",
    "@anthropic-ai/sdk",
    "@google/genai",
    "10,000 Neurons",
    "00:00 UTC",
    "每分钟 300 次请求",
    "1 MiB",
    "npm run verify",
    "npx wrangler secret put CF_ACCOUNT_ID",
    "npx wrangler secret put CF_API_TOKEN",
    "npx wrangler secret put GATEWAY_API_KEY",
  ],
  "README",
);

for (const endpoint of [
  "/health",
  "/v1/models",
  "/v1/completions",
  "/v1/chat/completions",
  "/v1/responses",
  "/v1/messages",
  ":generateContent",
  ":streamGenerateContent",
]) {
  if (!readme.includes(endpoint)) {
    fail(`README is missing endpoint ${endpoint}`);
  }
}

const fenceCount = (readme.match(/```/gu) ?? []).length;
if (fenceCount === 0 || fenceCount % 2 !== 0) {
  fail("README has unbalanced fenced code blocks");
}

const curlPayloads = [...readme.matchAll(/-d\s+'([^']+)'/gu)].map(
  (match) => match[1],
);
if (curlPayloads.length < 7) {
  fail("README does not contain all expected curl JSON examples");
}
for (const payload of curlPayloads) {
  let parsed;
  try {
    parsed = JSON.parse(payload);
  } catch {
    fail(`invalid curl JSON payload: ${payload}`);
  }
  const encoded = JSON.stringify(parsed);
  if (encoded.includes("@cf/") || encoded.includes("[cf-worker-ai渠道]")) {
    fail("downstream examples must use pure model short names");
  }
}

const javascriptBlocks = codeBlocks(readme, "javascript");
if (javascriptBlocks.length < 4) {
  fail("README is missing SDK JavaScript examples");
}
for (const block of javascriptBlocks) {
  const syntax = spawnSync(
    process.execPath,
    ["--check", "--input-type=module"],
    {
      input: block,
      encoding: "utf8",
    },
  );
  if (syntax.status !== 0) {
    fail(`invalid JavaScript SDK example: ${syntax.stderr.trim()}`);
  }
}

const combined = [readme, environmentExample, workerExample].join("\n");
if (/cfut_[A-Za-z0-9]{20,}/u.test(combined)) {
  fail("documentation contains a Cloudflare Token-shaped value");
}
for (const match of combined.matchAll(/\b[a-fA-F0-9]{32}\b/gu)) {
  if (match[0] !== "00000000000000000000000000000000") {
    fail("documentation contains a non-placeholder Account ID");
  }
}

checkExampleEnvironment(environmentExample, ".env.example", true);
checkExampleEnvironment(workerExample, ".dev.vars.example", false);

console.log(
  `Documentation examples verified: ${curlPayloads.length} curl payloads, ${javascriptBlocks.length} JavaScript blocks.`,
);
