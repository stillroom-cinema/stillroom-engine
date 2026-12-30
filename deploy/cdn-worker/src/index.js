import { AwsClient } from "aws4fetch";

const CORS_HEADERS = {
  "Access-Control-Allow-Origin": "*",
  "Access-Control-Allow-Methods": "GET, HEAD, OPTIONS",
  "Access-Control-Allow-Headers": "Range, Content-Type",
  "Access-Control-Expose-Headers":
    "Content-Length, Content-Range, Accept-Ranges, X-Cache",
};

function respond(response, method, cacheStatus) {
  const headers = new Headers(response.headers);

  for (const [key, value] of Object.entries(CORS_HEADERS)) {
    headers.set(key, value);
  }

  headers.set("X-Cache", cacheStatus);

  return new Response(method === "HEAD" ? null : response.body, {
    status: response.status,
    statusText: response.statusText,
    headers,
  });
}

export default {
  async fetch(request, env, ctx) {
    const { method } = request;

    // Handle CORS preflight
    if (method === "OPTIONS") {
      return new Response(null, {
        status: 204,
        headers: CORS_HEADERS,
      });
    }

    // Allow only GET and HEAD requests
    if (method !== "GET" && method !== "HEAD") {
      return new Response("Method Not Allowed", {
        status: 405,
        headers: CORS_HEADERS,
      });
    }

    const url = new URL(request.url);

    // Restrict access to HLS objects
    if (!url.pathname.startsWith("/hls/")) {
      return new Response("Forbidden", {
        status: 403,
        headers: CORS_HEADERS,
      });
    }

    // Future viewer authorization should happen before cache lookup.

    const segment = url.pathname.toLowerCase().endsWith(".ts");

    const range = method === "GET" ? request.headers.get("Range") : null;

    const cacheKey = new Request(url.href, {
      method: "GET",
    });

    let cacheStatus = "BYPASS";

    // 1. Check Cloudflare edge cache
    if (segment) {
      try {
        const lookup = range
          ? new Request(cacheKey, {
              headers: { Range: range },
            })
          : cacheKey;

        const cached = await caches.default.match(lookup);

        if (
          cached &&
          (!range || cached.status === 206 || cached.status === 416)
        ) {
          return respond(cached, method, "HIT");
        }

        cacheStatus = "MISS";
      } catch (error) {
        console.warn("Cache lookup failed", error.message);
        cacheStatus = "ERROR";
      }
    }

    // 2. Initialize GCS authentication on cache miss
    const aws = new AwsClient({
      accessKeyId: env.GCS_ACCESS_KEY_ID,
      secretAccessKey: env.GCS_SECRET_ACCESS_KEY,
      service: "s3",
      region: "auto",
    });

    const targetUrl = `https://storage.googleapis.com/${env.BUCKET_NAME}${url.pathname}`;

    // 3. Sign the GCS request
    const signedRequest = await aws.sign(targetUrl, {
      method,
      headers: range ? { Range: range } : {},
    });

    // 4. Fetch object from GCS
    const upstream = await fetch(signedRequest);

    const headers = new Headers(upstream.headers);

    // 5. Correct MPEG-TS content type
    if (upstream.ok && segment) {
      headers.set("Content-Type", "video/mp2t");
    }

    const response = new Response(upstream.body, {
      status: upstream.status,
      statusText: upstream.statusText,
      headers,
    });

    // 6. Cache successful, complete, publicly cacheable segments
    const policy = headers.get("Cache-Control") || "";

    if (
      segment &&
      method === "GET" &&
      !range &&
      response.status === 200 &&
      !headers.has("Content-Range") &&
      !headers.has("Set-Cookie") &&
      /\bpublic\b/i.test(policy) &&
      !/\b(private|no-store|no-cache)\b/i.test(policy)
    ) {
      // Store in edge cache asynchronously
      ctx.waitUntil(
        (async () => {
          try {
            await caches.default.put(cacheKey, response.clone());
          } catch (error) {
            console.warn("Cache write failed", error.message);
          }
        })(),
      );
    }

    // 7. Return response to the player
    return respond(response, method, cacheStatus);
  },
};
