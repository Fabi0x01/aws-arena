import { HttpError, SessionExpiredError } from "./api";

export interface ProxyRequest {
  service: string;
  action: string;
  region?: string;
  method?: string;
  path?: string;
  headers?: Record<string, string>;
  body?: string;
  body_base64?: string;
}

export interface ProxyResponse {
  status: number;
  text: string;
  headers: Headers;
}

function parseAwsError(status: number, text: string): string {
  if (!text) return `AWS API error (HTTP ${status})`;
  // Try JSON error shape (__type / message / Message / error)
  try {
    const obj = JSON.parse(text) as Record<string, unknown>;
    const msg = obj.message || obj.Message || obj.error;
    const code = obj.__type || obj.code || obj.Code;
    if (msg && code) return `${String(code)}: ${String(msg)}`;
    if (msg) return String(msg);
  } catch {
    // Fall through to XML parsing
  }
  // Try XML error shape (<Code> + <Message>)
  const code = extractXmlFirst(text, "Code");
  const message = extractXmlFirst(text, "Message");
  if (code && message) return `${code}: ${message}`;
  if (message) return message;
  return `HTTP ${status}: ${text.slice(0, 280)}`;
}

let defaultAwsRegion: string | undefined;

export function setDefaultAwsRegion(region: string | undefined): void {
  defaultAwsRegion = region && region.trim() ? region.trim() : undefined;
}

export function getDefaultAwsRegion(): string | undefined {
  return defaultAwsRegion;
}

const GLOBAL_AWS_SERVICES = new Set([
  "iam", "sts", "organizations", "controltower", "s3", "cloudfront", "route53",
  "ce", "budgets", "billing", "freetier",
  "globalaccelerator", "cur", "pricing", "bcm-data-exports", "bcm-pricing-calculator",
]);

export async function awsProxy(req: ProxyRequest): Promise<ProxyResponse> {
  const isGlobal = GLOBAL_AWS_SERVICES.has(req.service.toLowerCase());
  const payload = !req.region && !isGlobal && defaultAwsRegion ? { ...req, region: defaultAwsRegion } : req;
  const res = await fetch("/api/console/proxy", {
    method: "POST",
    credentials: "same-origin",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });
  if (res.status === 410) throw new SessionExpiredError();
  const text = await res.text();
  return { status: res.status, text, headers: res.headers };
}

export async function awsQuery(
  service: string,
  action: string,
  params: Record<string, string | number | boolean | undefined> = {},
  region?: string,
): Promise<string> {
  const sp = new URLSearchParams();
  sp.set("Action", action);
  for (const [k, v] of Object.entries(params)) {
    if (v !== undefined && v !== "") {
      sp.set(k, String(v));
    }
  }
  const resp = await awsProxy({
    service,
    action,
    region,
    method: "POST",
    path: "/",
    headers: { "Content-Type": "application/x-www-form-urlencoded" },
    body: sp.toString(),
  });
  if (resp.status >= 400) {
    throw new HttpError(resp.status, parseAwsError(resp.status, resp.text));
  }
  return resp.text;
}

export async function awsJson<T = Record<string, unknown>>(
  service: string,
  targetPrefix: string,
  action: string,
  payload: unknown = {},
  version: "1.0" | "1.1" = "1.1",
  region?: string,
  extraHeaders?: Record<string, string>,
): Promise<T> {
  const resp = await awsProxy({
    service,
    action,
    region,
    method: "POST",
    path: "/",
    headers: {
      "X-Amz-Target": `${targetPrefix}.${action}`,
      "Content-Type": `application/x-amz-json-${version}`,
      ...(extraHeaders ?? {}),
    },
    body: JSON.stringify(payload ?? {}),
  });
  if (resp.status >= 400) {
    throw new HttpError(resp.status, parseAwsError(resp.status, resp.text));
  }
  if (!resp.text.trim()) return {} as T;
  return JSON.parse(resp.text) as T;
}

export async function awsCloudWatchJson<T = Record<string, unknown>>(
  action: string,
  payload: unknown = {},
  region?: string,
): Promise<T> {
  return awsJson<T>("monitoring", "GraniteServiceVersion20100801", action, payload, "1.0", region, {
    "X-Amzn-Query-Mode": "true",
  });
}

export async function awsRest<T = string>(
  service: string,
  action: string,
  method: string,
  path: string,
  options: {
    body?: string | unknown;
    bodyBase64?: string;
    headers?: Record<string, string>;
    region?: string;
    parseJson?: boolean;
  } = {},
): Promise<T> {
  const headers: Record<string, string> = { ...(options.headers || {}) };
  let bodyStr: string | undefined;
  if (options.body !== undefined) {
    if (typeof options.body === "string") {
      bodyStr = options.body;
    } else {
      bodyStr = JSON.stringify(options.body);
      if (!headers["Content-Type"]) {
        headers["Content-Type"] = "application/json";
      }
    }
  }
  const resp = await awsProxy({
    service,
    action,
    region: options.region,
    method,
    path,
    headers,
    body: bodyStr,
    body_base64: options.bodyBase64,
  });
  if (resp.status >= 400) {
    throw new HttpError(resp.status, parseAwsError(resp.status, resp.text));
  }
  if (options.parseJson) {
    if (!resp.text.trim()) return {} as T;
    return JSON.parse(resp.text) as T;
  }
  return resp.text as T;
}

export function extractXmlFirst(xml: string, tag: string): string {
  const m = xml.match(new RegExp(`<${tag}(?:\\s[^>]*)?>([\\s\\S]*?)</${tag}>`));
  return m ? decodeXmlEntities(m[1]) : "";
}

export function extractXmlAll(xml: string, tag: string): string[] {
  const out: string[] = [];
  const re = new RegExp(`<${tag}(?:\\s[^>]*)?>([\\s\\S]*?)</${tag}>`, "g");
  let m: RegExpExecArray | null;
  while ((m = re.exec(xml)) !== null) {
    out.push(decodeXmlEntities(m[1]));
  }
  return out;
}

export function extractXmlBlocks(xml: string, blockTag: string, fields: string[]): Array<Record<string, string>> {
  const out: Array<Record<string, string>> = [];
  const re = new RegExp(`<${blockTag}(?:\\s[^>]*)?>([\\s\\S]*?)</${blockTag}>`, "g");
  let m: RegExpExecArray | null;
  while ((m = re.exec(xml)) !== null) {
    const block = m[1];
    const obj: Record<string, string> = {};
    for (const f of fields) {
      obj[f] = extractXmlFirst(block, f);
    }
    out.push(obj);
  }
  return out;
}

function decodeXmlEntities(s: string): string {
  return s
    .replace(/&lt;/g, "<")
    .replace(/&gt;/g, ">")
    .replace(/&quot;/g, '"')
    .replace(/&apos;/g, "'")
    .replace(/&amp;/g, "&");
}

export function escapeXml(s: string): string {
  return s
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&apos;");
}

export function utf8ToBase64(str: string): string {
  const bytes = new TextEncoder().encode(str);
  let bin = "";
  for (let i = 0; i < bytes.length; i += 1) {
    bin += String.fromCharCode(bytes[i]);
  }
  return btoa(bin);
}

export function base64ToUtf8(b64: string): string {
  const bin = atob(b64);
  const bytes = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i += 1) {
    bytes[i] = bin.charCodeAt(i);
  }
  return new TextDecoder().decode(bytes);
}

export interface DecodedAuthFailure {
  allowed: boolean;
  account: string;
  principal: string;
  action: string;
  resource: string;
  source: string;
  reason: string;
  region: string;
}

const ENCODED_AUTH_MARKER = "Encoded authorization failure message:";

export function parseDecodedAccessDenied(errText: string): DecodedAuthFailure | null {
  if (!errText) return null;
  const idx = errText.indexOf(ENCODED_AUTH_MARKER);
  if (idx === -1) return null;
  const rest = errText.slice(idx + ENCODED_AUTH_MARKER.length).trim();
  const b64 = rest.split(/[\s<"'.,;]+/)[0];
  if (!b64 || b64.length < 4) return null;
  try {
    const jsonStr = base64ToUtf8(b64);
    const parsed = JSON.parse(jsonStr) as unknown;
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return null;
    const obj = parsed as Record<string, unknown>;
    if (
      typeof obj.action !== "string" &&
      typeof obj.reason !== "string" &&
      typeof obj.allowed !== "boolean"
    ) {
      return null;
    }
    return {
      allowed: Boolean(obj.allowed),
      account: typeof obj.account === "string" ? obj.account : "",
      principal: typeof obj.principal === "string" ? obj.principal : "",
      action: typeof obj.action === "string" ? obj.action : "",
      resource: typeof obj.resource === "string" ? obj.resource : "",
      source: typeof obj.source === "string" ? obj.source : "",
      reason: typeof obj.reason === "string" ? obj.reason : "",
      region: typeof obj.region === "string" ? obj.region : "",
    };
  } catch {
    return null;
  }
}

export function prettyJson(val: unknown): string {
  if (typeof val === "string") {
    try {
      return JSON.stringify(JSON.parse(val), null, 2);
    } catch {
      return val;
    }
  }
  return JSON.stringify(val ?? {}, null, 2);
}

export function formatAccountId(id: string): string {
  const digits = id.replace(/\D/g, "");
  if (digits.length === 12) {
    return `${digits.slice(0, 4)}-${digits.slice(4, 8)}-${digits.slice(8, 12)}`;
  }
  return id;
}

export function escapeS3KeyPath(key: string): string {
  return key
    .replace(/^\/+/, "")
    .split("/")
    .map((seg) => encodeURIComponent(seg))
    .join("/");
}
