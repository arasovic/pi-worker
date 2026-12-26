import { resolve } from "node:path";
import { spawn } from "node:child_process";
import { constants } from "node:os";
import process from "node:process";

export class UnsupportedPlatformError extends Error {
  constructor(platform, arch) {
    super(`Unsupported platform/architecture: ${platform}/${arch}; Pi Worker supports macOS and Linux on arm64 and x64`);
    this.name = "UnsupportedPlatformError";
  }
}

export class NativeProcessError extends Error {
  constructor(message = "native process could not be started") {
    super(message);
    this.name = "NativeProcessError";
  }
}

function nativeProcessError(error, spawned) {
  return spawned ? error : new NativeProcessError();
}

// A signal that ends the launcher makes the return value unused; a signal Node
// ignores (SIGPIPE) leaves the launcher alive, so the caller settles with the
// status a shell reports for that signal.
function reRaiseSignal(signal) {
  process.kill(process.pid, signal);
  return 128 + constants.signals[signal];
}

export function nativeTarget(platform = process.platform, arch = process.arch) {
  const combos = {
    darwin: {
      arm64: "darwin-arm64",
      x64: "darwin-x64",
    },
    linux: {
      arm64: "linux-arm64",
      x64: "linux-x64",
    },
  };

  if (!Object.hasOwn(combos, platform) || !Object.hasOwn(combos[platform], arch)) {
    throw new UnsupportedPlatformError(platform, arch);
  }

  return {
    platform,
    arch,
    relativePath: `npm/native/${combos[platform][arch]}/pi-worker`,
  };
}

export function nativePath(packageRoot, platform = process.platform, arch = process.arch) {
  const target = nativeTarget(platform, arch);
  return resolve(packageRoot, target.relativePath);
}

export function runNative(binary, args, options = {}) {
  return new Promise((resolve, reject) => {
    let child;
    try {
      child = spawn(binary, args, {
        ...options,
        detached: true,
        shell: false,
        stdio: "inherit",
      });
    } catch {
      reject(new NativeProcessError());
      return;
    }

    let spawned = false;
    let signal = null;

    child.once("spawn", () => {
      spawned = true;
    });

    const handleSignal = (signalName) => {
      if (signal) {
        return;
      }

      signal = signalName;
      child.kill(signalName);
    };

    process.on("SIGINT", handleSignal);
    process.on("SIGTERM", handleSignal);

    const cleanup = () => {
      process.off("SIGINT", handleSignal);
      process.off("SIGTERM", handleSignal);
    };

    child.once("error", (error) => {
      cleanup();
      reject(nativeProcessError(error, spawned));
    });

    child.once("close", (code, childSignal) => {
      cleanup();

      if (childSignal) {
        resolve(reRaiseSignal(childSignal));
        return;
      }

      resolve(code);
    });
  });
}
