import { createServer } from "node:http"

const mode = process.argv[2]
const customer = { name: "Ada", email: "ada@example.test", updated_at: "before" }
const events = []

createServer(async (request, response) => {
  function send(status, body) {
    response.writeHead(status, { "Content-Type": "application/json", "X-Test-Tenant": "fixture" })
    response.end(JSON.stringify(body))
  }

  if (request.method === "PATCH" && request.url === "/customers/1") {
    if (mode === "status") return send(500, {})
    let body = ""
    for await (const chunk of request) body += chunk
    customer.name = JSON.parse(body).name
    customer.updated_at = "candidate time"
    if (mode === "loss") customer.email = null
    events.push("renamed")
    if (mode === "duplicate") events.push("renamed")
    return send(200, { saved: true })
  }
  if (request.url === "/customers/1") return send(200, customer)
  if (request.url === "/test/audit?customer=1") return send(200, { events })
  send(404, {})
}).listen(0, "127.0.0.1", function () {
  console.log(this.address().port)
})
