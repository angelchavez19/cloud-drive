import { copyFileSync, existsSync } from "node:fs";
import { resolve } from "node:path";
import { ROOT_DIR } from "./lib/env.mjs";

const ENV_PAIRS = [
  [".env.example", ".env"],
  ["backend/.env.example", "backend/.env"],
  ["frontend/web/.env.example", "frontend/web/.env.local"],
];

export function initEnvFiles() {
  for (const [sourceRel, targetRel] of ENV_PAIRS) {
    const source = resolve(ROOT_DIR, sourceRel);
    const target = resolve(ROOT_DIR, targetRel);

    if (!existsSync(source)) {
      console.warn(`[env:init] Skipping missing template: ${sourceRel}`);
      continue;
    }

    if (existsSync(target)) {
      console.log(`[env:init] Exists, keeping: ${targetRel}`);
      continue;
    }

    copyFileSync(source, target);
    console.log(`[env:init] Created: ${targetRel} (from ${sourceRel})`);
  }
}

if (import.meta.main) {
  initEnvFiles();
}
