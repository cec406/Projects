import path from "node:path";
import { createReleaseServer } from "./src/http.js";

const host = process.env.HOST || "127.0.0.1";
const port = parsePort(process.env.PORT || "3000");
const dataFile = path.resolve(process.env.DATA_FILE || "data/release-board.json");

const application = await createReleaseServer({
  dataFile,
  onError(error) {
    console.error("Request failed:", error);
  },
});

let shuttingDown = false;
async function shutdown(signal) {
  if (shuttingDown) return;
  shuttingDown = true;
  console.log(`\n${signal} received; finishing writes and closing connections.`);
  const forced = setTimeout(() => {
    console.error("Graceful shutdown timed out.");
    process.exitCode = 1;
    process.exit();
  }, 10_000);
  forced.unref();
  try {
    await application.close();
    clearTimeout(forced);
  } catch (error) {
    console.error("Shutdown failed:", error);
    process.exitCode = 1;
  }
}

process.on("SIGINT", () => void shutdown("SIGINT"));
process.on("SIGTERM", () => void shutdown("SIGTERM"));

const address = await application.listen(port, host);
const displayHost = typeof address === "object" && address ? address.address : host;
const displayPort = typeof address === "object" && address ? address.port : port;
console.log(`Release Board listening on http://${displayHost}:${displayPort}`);
console.log(`Data file: ${dataFile}`);
console.log("Press Ctrl+C to stop.");

function parsePort(value) {
  const number = Number(value);
  if (!Number.isInteger(number) || number < 0 || number > 65_535) {
    throw new Error("PORT must be an integer from 0 to 65535.");
  }
  return number;
}
