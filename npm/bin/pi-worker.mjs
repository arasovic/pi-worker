#!/usr/bin/env node
import { fileURLToPath } from "node:url";
import process from "node:process";

import {
  NativeProcessError,
  UnsupportedPlatformError,
  nativePath,
  nativeTarget,
  runNative,
} from "../lib/native.mjs";

function unsupportedPlatformDiagnostic(error) {
  const message = typeof error?.message === "string" ? error.message : "";
  return message
    .replace(/\u001b\[[0-?]*[ -/]*[@-~]/g, "")
    .replace(/[^\x20-\x7e]+/g, " ")
    .replace(/\s+/g, " ")
    .trim()
    .slice(0, 200) || "Unsupported platform/architecture";
}

try {
  const packageRoot = fileURLToPath(new URL("../..", import.meta.url));
  const target = nativeTarget();
  const binary = nativePath(packageRoot, target.platform, target.arch);
  const args = process.argv.slice(2);
  const json = args[2] === "--json";

  if (args[0] === "skill" && args[1] === "install" && args.length === (json ? 3 : 2)) {
    const { runSkillInstall } = await import("../lib/skill-install-command.mjs");
    process.exitCode = await runSkillInstall({ binary, json });
  } else {
    process.exitCode = await runNative(binary, args);
  }
} catch (error) {
  if (error instanceof UnsupportedPlatformError) {
    process.stderr.write(`${unsupportedPlatformDiagnostic(error)}\n`);
    process.exitCode = 1;
  } else if (error instanceof NativeProcessError) {
    process.stderr.write(`pi-worker: ${error.message}\n`);
    process.exitCode = 9;
  } else {
    throw error;
  }
}
