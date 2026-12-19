import { spawn } from "node:child_process";
import { ROOT_DIR } from "./lib/env.mjs";

const COLORS = {
  api: "\x1b[36m", // cyan
  web: "\x1b[35m", // magenta
  reset: "\x1b[0m",
};

const children = [];
let shuttingDown = false;

function pipeLines(stream, label, color, output) {
  let buffer = "";
  stream.on("data", (chunk) => {
    buffer += chunk.toString();
    const lines = buffer.split(/\r?\n/);
    buffer = lines.pop() ?? "";
    for (const line of lines) {
      output.write(`${color}[${label}]${COLORS.reset} ${line}\n`);
    }
  });
  stream.on("end", () => {
    if (buffer) {
      output.write(`${color}[${label}]${COLORS.reset} ${buffer}\n`);
    }
  });
}

function startService(label, command, args) {
  const child = spawn(command, args, {
    cwd: ROOT_DIR,
    env: process.env,
    stdio: ["ignore", "pipe", "pipe"],
  });

  pipeLines(child.stdout, label, COLORS[label], process.stdout);
  pipeLines(child.stderr, label, COLORS[label], process.stderr);

  child.on("exit", (code, signal) => {
    if (!shuttingDown) {
      console.error(
        `[${label}] exited (${signal || `code ${code ?? 0}`}), stopping all services...`,
      );
      shutdown(code ?? 1);
    }
  });

  children.push(child);
}

function shutdown(exitCode = 0) {
  if (shuttingDown) return;
  shuttingDown = true;

  for (const child of children) {
    if (!child.killed) {
      child.kill("SIGTERM");
    }
  }

  setTimeout(() => {
    for (const child of children) {
      if (!child.killed) {
        child.kill("SIGKILL");
      }
    }
    process.exit(exitCode);
  }, 3000).unref();
}

process.on("SIGINT", () => shutdown(0));
process.on("SIGTERM", () => shutdown(0));

startService("api", "go", ["-C", "backend", "run", "./cmd/server"]);
startService("web", "pnpm", ["--filter", "web", "dev"]);
