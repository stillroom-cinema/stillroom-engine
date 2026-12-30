import { AwsClient } from "aws4fetch";

const cors = {
  "Access-Control-Allow-Origin": "*",
  "Access-Control-Allow-Methods": "GET, HEAD, OPTIONS",
  "Access-Control-Allow-Headers": "Range, Content-Type",
  "Access-Control-Expose-Headers":
    "Content-Length, Content-Range, Accept-Ranges, X-Cache",
};

function respond(res, method, status) {
  const headers = new Headers(res.headers);

  for (const [key, value] of Object.entries(cors)) {
    headers.set(key, value);
  }

  headers.set("X-Cache", status);

  return new Response(method === "HEAD" ? null : res.body, {
    status: res.status,
    statusText: res.statusText,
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
        headers: cors,
      });
    }

    // Allow only GET and HEAD
    if (method !== "GET" && method !== "HEAD") {
      return new Response("Method Not Allowed", {
        status: 405,
        headers: cors,
      });
    }

    const url = new URL(request.url);

    // Restrict access to HLS objects
    if (!url.pathname.startsWith("/hls/")) {
      return new Response("Forbidden", {
        status: 403,
        headers: cors,
      });
    }

    // Add viewer authorization here before serving
    // cache hits or generating signed URLs.

    const segment = /\.ts$/i.test(url.pathname);

    const direct = String(env.DIRECT_GCS_PLAYBACK).toLowerCase() === "true";

    const range = method === "GET" ? request.headers.get("Range") : null;

    const key = new Request(url.href, {
      method: "GET",
    });

    // 1. Check existing Cloudflare edge cache
    if (segment) {
      try {
        const lookup = range
          ? new Request(key, {
              headers: { Range: range },
            })
          : key;

        const hit = await caches.default.match(lookup);

        if (hit && (!range || hit.status === 206 || hit.status === 416)) {
          return respond(hit, method, "HIT");
        }
      } catch {
        console.warn("Cache lookup failed");
      }
    }

    try {
      // 2. Initialize GCS authentication
      const aws = new AwsClient({
        accessKeyId: env.GCS_ACCESS_KEY_ID,
        secretAccessKey: env.GCS_SECRET_ACCESS_KEY,
        service: "s3",
        region: "auto",
      });

      const target = new URL(
        `https://storage.googleapis.com/${env.BUCKET_NAME}${url.pathname}`,
      );

      // 3. Direct GCS playback mode
      // Redirect uncached segments to GCS
      if (segment && direct) {
        target.searchParams.set("X-Amz-Expires", "300");

        const signed = await aws.sign(target.href, {
          method,
          aws: {
            signQuery: true,
          },
        });

        return new Response(null, {
          status: 302,
          headers: {
            ...cors,
            Location: signed.url,
            "Cache-Control": "private, no-store",
            "X-Cache": "REDIRECT",
          },
        });
      }

      // 4. Proxy playlists in both modes.
      // Proxy segment misses when direct mode is disabled.
      const signed = await aws.sign(target.href, {
        method,
        headers: range ? { Range: range } : {},
      });

      const upstream = await fetch(signed);

      const headers = new Headers(upstream.headers);

      // 5. Correct MPEG-TS content type
      if (upstream.ok && segment) {
        headers.set("Content-Type", "video/mp2t");
      }

      const res = new Response(upstream.body, {
        status: upstream.status,
        statusText: upstream.statusText,
        headers,
      });

      // 6. Cache complete, publicly cacheable segments
      const policy = headers.get("Cache-Control") || "";

      if (
        segment &&
        method === "GET" &&
        !range &&
        res.status === 200 &&
        !headers.has("Content-Range") &&
        !headers.has("Set-Cookie") &&
        /\bpublic\b/i.test(policy) &&
        !/\b(private|no-store|no-cache)\b/i.test(policy)
      ) {
        ctx.waitUntil(
          caches.default.put(key, res.clone()).catch(() => {
            console.warn("Cache write failed");
          }),
        );
      }

      // 7. Return proxied response
      return respond(res, method, segment ? "MISS" : "BYPASS");
    } catch {
      return new Response("Origin or signing error", {
        status: 502,
        headers: {
          ...cors,
          "Cache-Control": "no-store",
        },
      });
    }
  },
};
