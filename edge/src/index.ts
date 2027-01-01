import { OAuthProvider } from "@cloudflare/workers-oauth-provider";
import { type Env, resourceOf } from "./env.ts";
import handler from "./handler.ts";
import proxy from "./proxy.ts";
import { supportedScopes } from "./scopes.ts";
import { PRODUCT } from "./ui.ts";

const REGISTRATIONS_PER_HOUR = 10;

/** Built per request so the options follow the env (scopes, origin) and the callback can reach KV. */
function provider(env: Env) {
  const origin = env.PUBLIC_ORIGIN.replace(/\/$/, "");
  const scopes = supportedScopes(env);
  return new OAuthProvider<Env>({
    apiRoute: "/mcp",
    apiHandler: proxy,
    defaultHandler: handler,
    authorizeEndpoint: `${origin}/authorize`,
    tokenEndpoint: `${origin}/token`,
    clientRegistrationEndpoint: `${origin}/register`,
    accessTokenTTL: 3600, // refresh tokens rotate by default in this library
    scopesSupported: scopes,
    requiredScopes: scopes, // published as scopes_supported in the protected-resource metadata
    resourceMetadata: { resource: resourceOf(env), resource_name: PRODUCT },
    // ponytail: KV counter is read-then-write, so a burst can overshoot a little. Fine for a registration limit.
    clientRegistrationCallback: async ({ request }) => {
      const ip = request.headers.get("CF-Connecting-IP") ?? "unknown";
      const key = `edge:rl:reg:${ip}:${Math.floor(Date.now() / 3_600_000)}`;
      const n = Number(await env.OAUTH_KV.get(key)) || 0;
      if (n >= REGISTRATIONS_PER_HOUR) {
        return { code: "access_denied", description: "Too many registrations. Try again later.", status: 429 };
      }
      await env.OAUTH_KV.put(key, String(n + 1), { expirationTtl: 3700 });
    },
  });
}

const HARDENING: Record<string, string> = {
  "Strict-Transport-Security": "max-age=31536000; includeSubDomains",
  "X-Content-Type-Options": "nosniff",
  "X-Frame-Options": "DENY",
  "Referrer-Policy": "no-referrer",
};

const HTML_CSP =
  "default-src 'none'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; object-src 'none'; " +
  "frame-ancestors 'none'; base-uri 'none'; form-action 'self'";

const SECURITY_TXT =
  "Contact: https://github.com/danilkotelnikov/Cammut/security/advisories/new\n" +
  "Expires: 2027-12-31T23:59:59Z\nPreferred-Languages: en\n" +
  "Canonical: https://cammut.cc/.well-known/security.txt\nPolicy: https://cammut.cc/docs/security/\n";

/** Stamps the hardening headers on every response, including error and OAuth pages. */
function harden(res: Response): Response {
  const headers = new Headers(res.headers);
  for (const [k, v] of Object.entries(HARDENING)) if (!headers.has(k)) headers.set(k, v);
  if ((headers.get("Content-Type") ?? "").includes("text/html") && !headers.has("Content-Security-Policy")) {
    headers.set("Content-Security-Policy", HTML_CSP);
  }
  return new Response(res.body, { status: res.status, statusText: res.statusText, headers });
}

export default {
  async fetch(request: Request, env: Env, ctx: ExecutionContext) {
    const { pathname } = new URL(request.url);
    if (pathname === "/.well-known/security.txt" && request.method === "GET") {
      return harden(
        new Response(SECURITY_TXT, {
          headers: { "Content-Type": "text/plain; charset=utf-8", "Cache-Control": "public, max-age=86400" },
        }),
      );
    }
    // The library answers only the path-inserted form (.../oauth-protected-resource/mcp) and 404s the
    // bare one, which some clients still try. Same document for both.
    if (pathname === "/.well-known/oauth-protected-resource" && request.method === "GET") {
      return harden(
        Response.json(
          {
            resource: resourceOf(env),
            authorization_servers: [env.PUBLIC_ORIGIN.replace(/\/$/, "")],
            scopes_supported: supportedScopes(env),
            bearer_methods_supported: ["header"],
            resource_name: PRODUCT,
          },
          { headers: { "Access-Control-Allow-Origin": "*" } },
        ),
      );
    }
    return harden(await provider(env).fetch(request, env, ctx));
  },
} satisfies ExportedHandler<Env>;
