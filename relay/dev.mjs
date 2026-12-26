// Runs the relay on this computer without any Cloudflare tool:
//   GOOGLE_CLIENT_ID=id GOOGLE_CLIENT_SECRET=secret GOOGLE_ENDPOINT=http://127.0.0.1:8124 node dev.mjs 8787
// The settings are the ones wrangler.toml and README.md name.
import { createServer } from "node:http";

import worker from "./src/worker.js";

const port = Number(process.argv[2] || 8787);
createServer(async (incoming, outgoing) => {
  const chunks = [];
  for await (const chunk of incoming) chunks.push(chunk);
  const request = new Request("http://" + incoming.headers.host + incoming.url, {
    method: incoming.method, headers: incoming.headers,
    body: chunks.length ? Buffer.concat(chunks) : undefined,
  });
  const response = await worker.fetch(request, process.env);
  outgoing.writeHead(response.status, Object.fromEntries(response.headers));
  outgoing.end(Buffer.from(await response.arrayBuffer()));
}).listen(port, "127.0.0.1", () => console.log("relay on http://localhost:" + port));
