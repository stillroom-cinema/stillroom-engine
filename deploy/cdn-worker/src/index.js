import { AwsClient } from "aws4fetch";

const CORS_HEADERS = {
  "Access-Control-Allow-Origin": "*",
  "Access-Control-Allow-Methods": "GET, HEAD, OPTIONS",
  "Access-Control-Allow-Headers": "Range, Content-Type",
  "Access-Control-Expose-Headers": "Content-Length, Content-Range, Accept-Ranges",
};

export default {
  async fetch(request, env) {
    if (request.method === "OPTIONS") {
      return new Response(null, { status: 204, headers: CORS_HEADERS });
    }

    if (request.method !== "GET" && request.method !== "HEAD") {
      return new Response("Method Not Allowed", { status: 405, headers: CORS_HEADERS });
    }

    const url = new URL(request.url);
    if (!url.pathname.startsWith("/hls/")) {
      return new Response("Forbidden", { status: 403, headers: CORS_HEADERS });
    }

    const aws = new AwsClient({
      accessKeyId: env.GCS_ACCESS_KEY_ID,
      secretAccessKey: env.GCS_SECRET_ACCESS_KEY,
      service: "s3",
      region: "auto",
    });

    const targetUrl = `https://storage.googleapis.com/${env.BUCKET_NAME}${url.pathname}`;
    const forwardHeaders = {};
    const range = request.headers.get("Range");
    if (range) {
      forwardHeaders["Range"] = range;
    }

    const signedRequest = await aws.sign(targetUrl, {
      method: request.method,
      headers: forwardHeaders,
    });

    const upstream = await fetch(signedRequest);
    const headers = new Headers(upstream.headers);
    for (const [k, v] of Object.entries(CORS_HEADERS)) {
      headers.set(k, v);
    }

    return new Response(upstream.body, {
      status: upstream.status,
      statusText: upstream.statusText,
      headers,
    });
  },
};
