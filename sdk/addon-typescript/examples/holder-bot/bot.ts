// Example bot holder for Mikan addons v3, no dependencies: Node 24 strips the types itself.
//   node bot.ts            run against the panel (inside the add-on container)
//   node bot.ts --dry-run  print the requests it would send, without network
import { buildContext, startUp } from "./src/app.ts";
import { loadConfig, readBootstrap, readBotToken } from "./src/config.ts";
import { dryRun } from "./src/dry-run.ts";
import { fetchTransport } from "./src/http.ts";
import { InboxWorker } from "./src/inbox.ts";
import { logError, logInfo } from "./src/log.ts";
import { runForever } from "./src/loop.ts";
import { UpdatesWorker } from "./src/updates-worker.ts";

async function main(): Promise<void> {
  if (process.argv.includes("--dry-run")) {
    await dryRun();
    return;
  }
  const stop = new AbortController();
  const requestStop = (reason: string): void => {
    if (stop.signal.aborted) return;
    logInfo("stopping", { reason });
    stop.abort();
  };
  // The host stops the container with SIGTERM: leave the loops between requests, so an
  // update is either handled or left for redelivery, never half-done.
  process.on("SIGTERM", () => requestStop("SIGTERM"));
  process.on("SIGINT", () => requestStop("SIGINT"));

  const config = loadConfig(process.env);
  const ctx = buildContext({
    config,
    env: process.env,
    transport: fetchTransport,
    readBootstrap: () => readBootstrap(config.bootstrapFile),
    botToken: readBotToken(config.botTokenFile),
    onStop: requestStop,
  });
  await startUp(ctx);
  const updates = new UpdatesWorker(ctx);
  const inbox = new InboxWorker(ctx);
  await Promise.all([
    runForever("updates", (signal) => updates.pollOnce(signal), stop.signal),
    runForever("inbox", (signal) => inbox.pollOnce(signal), stop.signal),
  ]);
  ctx.session.stop();
}

main().catch((err: unknown) => {
  // A refused handshake lands here too: the reason goes to the log the admin reads.
  logError("fatal", { error: String(err) });
  process.exitCode = 1;
});
