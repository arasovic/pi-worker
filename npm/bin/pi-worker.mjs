#!/usr/bin/env node
import { fileURLToPath } from "node:url";
import { constants } from "node:os";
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

// Node ignores SIGPIPE, so a write to a pipe with no reader fails with EPIPE
// instead of ending the process. End with the status the native binary gets in
// the same pipeline.
for (const stream of [process.stdout, process.stderr]) {
  stream.on("error", (error) => {
    if (error?.code === "EPIPE") {
      process.exit(128 + constants.signals.SIGPIPE);
    }
    throw error;
  });
}

try {
  const packageRoot = fileURLToPath(new URL("../..", import.meta.url));
  const target = nativeTarget();
  const binary = nativePath(packageRoot, target.platform, target.arch);
  const args = process.argv.slice(2);
  const json = args[2] === "--json";
  const skillCommand = args[0] === "skill" && args.length === (json ? 3 : 2) ? args[1] : undefined;

  if (skillCommand === "status") {
    const { runSkillStatus } = await import("../lib/skill-status.mjs");
    process.exitCode = await runSkillStatus({ binary, json });
  } else if (skillCommand === "install") {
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
