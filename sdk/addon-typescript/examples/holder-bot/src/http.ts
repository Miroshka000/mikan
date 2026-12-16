// The only place that touches the network. Everything else gets a Transport, so --dry-run
// swaps it for a printer and the same handlers run without a single socket.

export type HttpMethod = "GET" | "POST" | "PUT" | "PATCH" | "DELETE";

export interface HttpRequest {
  method: HttpMethod;
  url: string;
  headers: Record<string, string>;
  body?: unknown;
  timeoutMs: number;
  signal?: AbortSignal;
}

export interface HttpResponse {
  status: number;
  header(name: string): string | null;
  json: unknown;
}

export type Transport = (req: HttpRequest) => Promise<HttpResponse>;

// the addons-v3/runtime docs: a panel body is at most 1 MiB; a larger answer is a bug or not the panel.
const MAX_RESPONSE_BYTES = 1024 * 1024;

// Global fetch reaches the panel directly and the internet only through the egress proxy:
// the host sets HTTPS_PROXY, NO_PROXY=<bridge gateway> and NODE_USE_ENV_PROXY=1 (the addons-v3/proxy docs),
// and Node 24 honours them for fetch only with that last variable.
export const fetchTransport: Transport = async (req) => {
  const signals = [AbortSignal.timeout(req.timeoutMs)];
  if (req.signal) signals.push(req.signal);
  const res = await fetch(req.url, {
    method: req.method,
    headers: req.body === undefined ? req.headers : { "Content-Type": "application/json", ...req.headers },
    body: req.body === undefined ? undefined : JSON.stringify(req.body),
    signal: AbortSignal.any(signals),
    redirect: "manual",
  });
  const text = await res.text();
  if (text.length > MAX_RESPONSE_BYTES) {
    throw new Error(`response over ${MAX_RESPONSE_BYTES} bytes from ${new URL(req.url).host}`);
  }
  return { status: res.status, header: (name) => res.headers.get(name), json: parseJson(text) };
};

function parseJson(text: string): unknown {
  if (text.trim() === "") return null;
  try {
    return JSON.parse(text);
  } catch {
    // Kept as text: a proxy or gateway error page is still worth a line in the log.
    return { raw: text.slice(0, 200) };
  }
}
