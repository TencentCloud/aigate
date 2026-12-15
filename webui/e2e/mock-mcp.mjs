// 最小 MCP 上游：手写 JSON-RPC 应答 initialize / notifications/initialized / tools/list / tools/call。
// mock-upstream.mjs 是 OpenAI 兼容 mock，协议不同，不能复用；本 mock 仅供 MCP 页的连通性探测与目录拉取。
import http from "node:http";

const port = Number(process.env.MOCK_MCP_PORT ?? 19091);

const tools = [
  {
    name: "echo",
    description: "Echo a message",
    inputSchema: { type: "object", properties: { msg: { type: "string" } } },
  },
  {
    name: "ping",
    description: "Reply with pong",
    inputSchema: { type: "object", properties: {} },
  },
];

function result(id, value) {
  return JSON.stringify({ jsonrpc: "2.0", id, result: value });
}

function failure(id, code, message) {
  return JSON.stringify({ jsonrpc: "2.0", id, error: { code, message } });
}

const server = http.createServer((req, res) => {
  // run.sh 的端口就绪探测用 GET /；SDK 客户端关闭了 standalone SSE，不会发 GET。
  if (req.method === "GET") {
    res.writeHead(200, { "Content-Type": "text/plain" });
    res.end("mock mcp upstream");
    return;
  }
  let body = "";
  req.on("data", (chunk) => (body += chunk));
  req.on("end", () => {
    let msg;
    try {
      msg = JSON.parse(body || "{}");
    } catch {
      res.writeHead(400, { "Content-Type": "application/json" });
      res.end(failure(null, -32700, "parse error"));
      return;
    }
    // 通知类消息（如 notifications/initialized）没有 id，按协议只回 202 空体。
    if (msg.id === undefined) {
      res.writeHead(202);
      res.end();
      return;
    }
    let payload;
    switch (msg.method) {
      case "initialize":
        payload = result(msg.id, {
          protocolVersion: msg.params?.protocolVersion ?? "2025-03-26",
          capabilities: { tools: {} },
          serverInfo: { name: "mock-mcp-upstream", version: "v0.0.1" },
        });
        break;
      case "tools/list":
        payload = result(msg.id, { tools });
        break;
      case "tools/call":
        payload = result(msg.id, {
          content: [{ type: "text", text: msg.params?.arguments?.msg ?? "pong" }],
          isError: false,
        });
        break;
      default:
        payload = failure(msg.id, -32601, "method not found: " + String(msg.method));
    }
    res.writeHead(200, {
      "Content-Type": "application/json",
      "Mcp-Session-Id": "mock-mcp-session",
    });
    res.end(payload);
  });
});

server.listen(port, "127.0.0.1", () => {
  console.log("mock mcp upstream listening on " + port);
});
