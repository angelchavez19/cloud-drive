import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { resolve } from "node:path";

export const ROOT_DIR = resolve(import.meta.dirname, "../..");

export function parseEnvFile(filePath) {
  if (!existsSync(filePath)) {
    return {};
  }

  const content = readFileSync(filePath, "utf8");
  const result = {};

  for (const rawLine of content.split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line || line.startsWith("#")) continue;
    const eqIndex = line.indexOf("=");
    if (eqIndex === -1) continue;

    const key = line.slice(0, eqIndex).trim();
    let value = line.slice(eqIndex + 1).trim();
    if (
      (value.startsWith('"') && value.endsWith('"')) ||
      (value.startsWith("'") && value.endsWith("'"))
    ) {
      value = value.slice(1, -1);
    }
    if (key) {
      result[key] = value;
    }
  }

  return result;
}

/**
 * Updates or appends KEY=VALUE pairs in an env file while preserving comments and formatting.
 */
export function upsertEnvFile(filePath, updates) {
  const existing = existsSync(filePath) ? readFileSync(filePath, "utf8") : "";
  const lines = existing ? existing.split(/\r?\n/) : [];
  const seen = new Set();

  const nextLines = lines.map((line) => {
    const trimmed = line.trim();
    if (!trimmed || trimmed.startsWith("#")) {
      return line;
    }
    const eqIndex = line.indexOf("=");
    if (eqIndex === -1) {
      return line;
    }
    const key = line.slice(0, eqIndex).trim();
    if (Object.hasOwn(updates, key)) {
      seen.add(key);
      return `${key}=${updates[key] ?? ""}`;
    }
    return line;
  });

  for (const [key, value] of Object.entries(updates)) {
    if (!seen.has(key)) {
      nextLines.push(`${key}=${value ?? ""}`);
    }
  }

  const output = `${nextLines.join("\n").replace(/\n+$/, "")}\n`;
  writeFileSync(filePath, output, "utf8");
}

export function loadRootEnv() {
  const fromFile = parseEnvFile(resolve(ROOT_DIR, ".env"));
  return { ...fromFile, ...process.env };
}
