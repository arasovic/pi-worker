import assert from "node:assert/strict";
import {
  copyFileSync,
  cpSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { ChildProcess, spawn, spawnSync } from "node:child_process";
import process from "node:process";
import { describe, test } from "node:test";

import {
  NativeProcessError,
  nativePath,
  nativeTarget,
  runNative,
  runNativeCaptured,
} from "../lib/native.mjs";

const fixturesDir = mkdtempSync(join(tmpdir(), "pi-worker-native-test-"));
const bin = process.execPath;
const nativeModuleUrl = new URL("../lib/native.mjs", import.meta.url).href;

function writeExecutable(path, body) {
  writeFileSync(path, `#!/usr/bin/env node\n${body}\n`, { mode: 0o755 });
}

const fixture = (name) => join(fixturesDir, name);
const argsFixture = fixture("args.mjs");
const stdioFixture = fixture("stdio.mjs");
const exitFixture = fixture("exit.mjs");
const signalFixture = fixture("signal.mjs");
const optionFixture = fixture("option fixture.mjs");
const harnessFixture = fixture("harness.mjs");
const cancelFixture = fixture("cancel.mjs");
const idleFixture = fixture("idle.mjs");
const pipeFixture = fixture("pipe.sh");

function waitForFile(path, timeoutMs = 4_000) {
  return new Promise((resolve, reject) => {
    const deadline = Date.now() + timeoutMs;
    const poll = () => {
      if (existsSync(path)) {
        resolve();
        return;
      }
      if (Date.now() >= deadline) {
        reject(new Error(`timed out waiting for ${path}`));
        return;
      }
      setTimeout(poll, 10);
    };
    poll();
  });
}

function launcherFixture(name, { status = false } = {}) {
  const packageRoot = fixture(name);
  const binDir = join(packageRoot, "npm", "bin");
  const libDir = join(packageRoot, "npm", "lib");
  mkdirSync(binDir, { recursive: true });
  mkdirSync(libDir, { recursive: true });
  copyFileSync(new URL("../bin/pi-worker.mjs", import.meta.url), join(binDir, "pi-worker.mjs"));
  copyFileSync(new URL("../lib/native.mjs", import.meta.url), join(libDir, "native.mjs"));
  if (status) {
    for (const module of ["external-inspection.mjs", "skill-receipt.mjs", "skill-rules.mjs", "skill-status.mjs", "skill-tree.mjs"]) {
      copyFileSync(new URL(`../lib/${module}`, import.meta.url), join(libDir, module));
    }
    const generatedDir = join(packageRoot, "npm", "generated");
    mkdirSync(generatedDir, { recursive: true });
    copyFileSync(
      new URL("../generated/skills-rules.json", import.meta.url),
      join(generatedDir, "skills-rules.json"),
    );
  }
  return {
    packageRoot,
    launcher: join(binDir, "pi-worker.mjs"),
    binary: join(packageRoot, nativeTarget().relativePath),
  };
}

function nativeStatusDocument() {
  return {
    schemaVersion: 1,
    receiptPath: "/receipt.json",
    status: "verified",
    verifiedTargets: [],
    trackedTargets: [],
    affectedTargets: [],
    recovery: [],
    externalInspection: { state: "unavailable", targets: [] },
  };
}

// A package with the real installer. Its native binary reports the outcome in
// the receipt as the status.
function skillPackage(name) {
  const packageRoot = fixture(name);
  for (const path of ["npm/bin", "npm/generated", "npm/lib", "skills"]) {
    cpSync(new URL(`../../${path}`, import.meta.url), join(packageRoot, path), { recursive: true });
  }
  mkdirSync(join(packageRoot, "node_modules"));
  const home = join(packageRoot, "home");
  mkdirSync(home);
  const binary = join(packageRoot, nativeTarget().relativePath);
  mkdirSync(join(binary, ".."), { recursive: true });
  const receiptPath = join(home, "receipt.json");
  writeExecutable(binary, `
    let answer = { schemaVersion: 1, receiptPath: ${JSON.stringify(receiptPath)} };
    if (process.argv[3] === "status") {
      const { outcome } = JSON.parse(require("node:fs").readFileSync(answer.receiptPath, "utf8"));
      const status = outcome === "installed" ? "verified" : outcome;
      answer = { ...${JSON.stringify(nativeStatusDocument())}, status };
      process.exitCode = status === "verified" ? 0 : 3;
    }
    process.stdout.write(JSON.stringify(answer));`);
  return {
    home,
    skillsCLI: join(packageRoot, "node_modules", "skills"),
    args: [join(packageRoot, "npm", "bin", "pi-worker.mjs"), "skill", "install", "--json"],
    options: { cwd: home, encoding: "utf8", env: { HOME: home, PATH: process.env.PATH } },
  };
}

writeExecutable(
  argsFixture,
  "const args = process.argv.slice(2);\n" +
    "process.stdout.write(JSON.stringify(args));"
);

writeExecutable(
  stdioFixture,
  "let output = '';\n" +
    "process.stdin.on('data', (chunk) => {\n" +
    "  const payload = chunk.toString();\n" +
    "  process.stdout.write(`stdout:${payload}`);\n" +
    "  process.stderr.write(`stderr:${payload}`);\n" +
    "});\n" +
    "process.stdin.on('end', () => process.exit(0));\n" +
    "process.stdin.resume();"
);

writeExecutable(
  exitFixture,
  "const code = Number(process.argv[2] ?? 0);\n" +
    "process.exit(Number.isFinite(code) ? code : 0);"
);

// `ready` must be the last thing this fixture does before idling: it is the
// signal the tests wait on before killing the launcher, so anything printed
// before the handlers exist lets a forwarded signal land on the default
// disposition and kill the fixture silently. Exiting by clearing the idle
// timer instead of process.exit keeps the pending stdout write from being
// discarded, while the delay still leaves a window to observe a second
// delivery.
writeExecutable(
  signalFixture,
  "let count = 0;\n" +
    "const idle = setInterval(() => {}, 1_000_000);\n" +
    "for (const signal of ['SIGINT', 'SIGTERM']) {\n" +
    "  process.on(signal, () => {\n" +
    "    count += 1;\n" +
    "    process.stdout.write(`${signal}:${count}\\n`);\n" +
    "    setTimeout(() => clearInterval(idle), 100);\n" +
    "  });\n" +
    "}\n" +
    "process.stdout.write('ready\\n');"
);

// Handles SIGTERM by writing `cancelled` and exiting with the documented
// cancellation code 8. The optional argument is a ready file used by the
// in-process captured-helper test to know the handler is installed before the
// test signals itself.
writeExecutable(
  cancelFixture,
  'import { writeFileSync } from "node:fs";\n' +
    "const idle = setInterval(() => {}, 1_000_000);\n" +
    "process.on('SIGTERM', () => {\n" +
    "  process.stdout.write('cancelled\\n');\n" +
    "  process.exitCode = 8;\n" +
    "  clearInterval(idle);\n" +
    "});\n" +
    "if (process.argv[2]) writeFileSync(process.argv[2], 'ready');\n" +
    "process.stdout.write('ready\\n');"
);

// Does not handle any signal: a forwarded SIGTERM reaches the default
// disposition and kills the child by signal.
writeExecutable(
  idleFixture,
  "setInterval(() => {}, 1_000_000);\n" +
    "process.stdout.write('ready\\n');"
);

// Node ignores SIGPIPE, so a shell script is the only way to make a child die
// by it.
writeFileSync(pipeFixture, "#!/bin/sh\nkill -PIPE $$\n", { mode: 0o755 });

writeExecutable(optionFixture, "process.stdout.write('native\\n');");

writeExecutable(
  harnessFixture,
  `import { runNative } from \"${nativeModuleUrl}\";\n` +
    "const printExit = process.env.PI_WORKER_PRINT_EXIT === '1';\n" +
    "const forceUnsafeOptions = process.env.PI_WORKER_FORCE_UNSAFE_OPTIONS === '1';\n" +
    "const [binary, ...args] = process.argv.slice(2);\n" +
    "const options = forceUnsafeOptions ? { shell: true, stdio: 'ignore' } : {};\n" +
    "const code = await runNative(binary, args, options);\n" +
    "if (printExit) {\n" +
    "  console.log(`exit:${code}`);\n" +
    "  process.exit(code);\n" +
    "}\n"
);

describe("native target selection", () => {
  test("maps darwin/arm64", () => {
    const target = nativeTarget("darwin", "arm64");

    assert.equal(target.platform, "darwin");
    assert.equal(target.arch, "arm64");
    assert.equal(target.relativePath, "npm/native/darwin-arm64/pi-worker");
  });

  test("maps darwin/x64", () => {
    const target = nativeTarget("darwin", "x64");

    assert.equal(target.platform, "darwin");
    assert.equal(target.arch, "x64");
    assert.equal(target.relativePath, "npm/native/darwin-x64/pi-worker");
  });

  test("maps linux/arm64", () => {
    const target = nativeTarget("linux", "arm64");

    assert.equal(target.platform, "linux");
    assert.equal(target.arch, "arm64");
    assert.equal(target.relativePath, "npm/native/linux-arm64/pi-worker");
  });

  test("maps linux/x64", () => {
    const target = nativeTarget("linux", "x64");

    assert.equal(target.platform, "linux");
    assert.equal(target.arch, "x64");
    assert.equal(target.relativePath, "npm/native/linux-x64/pi-worker");
  });

  test("resolves absolute native path", () => {
    const packageRoot = "/tmp/pi-worker";
    const absolute = nativePath(packageRoot, "linux", "x64");

    assert.equal(absolute, "/tmp/pi-worker/npm/native/linux-x64/pi-worker");
  });

  test("rejects unsupported Windows", () => {
    assert.throws(
      () => nativeTarget("win32", "x64"),
      (error) => {
        assert.equal(error.name, "UnsupportedPlatformError");
        assert.equal(error.message, "Unsupported platform/architecture: win32/x64; Pi Worker supports macOS and Linux on arm64 and x64");
        return true;
      },
      "expected windows platform to be rejected"
    );
  });

  test("rejects unsupported FreeBSD", () => {
    assert.throws(
      () => nativeTarget("freebsd", "x64"),
      (error) => {
        assert.equal(error.name, "UnsupportedPlatformError");
        assert.equal(error.message, "Unsupported platform/architecture: freebsd/x64; Pi Worker supports macOS and Linux on arm64 and x64");
        return true;
      },
      "expected freebsd platform to be rejected"
    );
  });

  test("rejects unsupported architecture", () => {
    assert.throws(
      () => nativeTarget("linux", "ia32"),
      (error) => {
        assert.equal(error.name, "UnsupportedPlatformError");
        assert.equal(error.message, "Unsupported platform/architecture: linux/ia32; Pi Worker supports macOS and Linux on arm64 and x64");
        return true;
      },
      "expected unsupported architecture to be rejected"
    );
  });

  test("rejects unknown platform", () => {
    assert.throws(
      () => nativeTarget("plan9", "x64"),
      (error) => {
        assert.equal(error.name, "UnsupportedPlatformError");
        assert.equal(error.message, "Unsupported platform/architecture: plan9/x64; Pi Worker supports macOS and Linux on arm64 and x64");
        return true;
      },
      "expected unknown platform to be rejected"
    );
  });
});

describe("launcher process behavior", () => {
  const unsupportedNativeSkip =
    !["darwin", "linux"].includes(process.platform) || !["arm64", "x64"].includes(process.arch)
      ? "requires a supported npm platform and architecture"
      : undefined;
	// Captured mode is reserved for the bounded skill-status projection.
	test("captures bounded native status output without changing exit code", async () => {
		const result = await runNativeCaptured(argsFixture, ["one", "two"], { maxOutputBytes: 1024 });

		assert.equal(result.code, 0);
		assert.equal(result.signal, null);
		assert.equal(result.stdout, '["one","two"]');
		assert.equal(result.stderr, "");
	});

	test("rejects oversized captured status output", async () => {
		await assert.rejects(
			runNativeCaptured(argsFixture, ["x".repeat(2048)], { maxOutputBytes: 64 }),
			(error) => {
				assert.ok(error instanceof NativeProcessError);
				assert.match(error.message, /capture limit/);
				return true;
			},
		);
	});

  for (const [name, run] of [
    ["uncaptured", (binary) => runNative(binary, [])],
    ["captured", (binary) => runNativeCaptured(binary, [], { maxOutputBytes: 1024 })],
  ]) {
    test(`${name} helper sanitizes an asynchronous pre-spawn error`, async () => {
      await assert.rejects(
        run(fixture(`missing-${name}-binary`)),
        (error) => error instanceof NativeProcessError,
      );
    });

    test(`${name} helper preserves an error after spawn`, async () => {
      const failure = new Error(`${name} post-spawn failure`);
      const originalEmit = ChildProcess.prototype.emit;
      ChildProcess.prototype.emit = function (event, ...args) {
        const result = originalEmit.call(this, event, ...args);
        if (event === "spawn") originalEmit.call(this, "error", failure);
        return result;
      };

      try {
        await assert.rejects(
          run(exitFixture),
          (error) => error === failure,
        );
      } finally {
        ChildProcess.prototype.emit = originalEmit;
      }
    });
  }

  test("entrypoint preserves the native child exit code", () => {
    const packageRoot = join(fixturesDir, "package-exit-code");
    const binDir = join(packageRoot, "npm", "bin");
    const libDir = join(packageRoot, "npm", "lib");
    const target = nativeTarget();
    const binary = join(packageRoot, target.relativePath);

    mkdirSync(binDir, { recursive: true });
    mkdirSync(libDir, { recursive: true });
    mkdirSync(join(binary, ".."), { recursive: true });
    copyFileSync(new URL("../bin/pi-worker.mjs", import.meta.url), join(binDir, "pi-worker.mjs"));
    copyFileSync(new URL("../lib/native.mjs", import.meta.url), join(libDir, "native.mjs"));
    writeExecutable(binary, "process.exit(42);");

    const child = spawnSync(bin, [join(binDir, "pi-worker.mjs")], {
      encoding: "utf8",
    });

    assert.equal(child.status, 42, child.stderr);
    assert.equal(child.signal, null);
    assert.equal(child.stdout, "");
    assert.equal(child.stderr, "");
  });

  test("routes skill status JSON through the augmentation path", { skip: unsupportedNativeSkip }, () => {

    const fixture = launcherFixture("status-routing", { status: true });
    const home = join(fixture.packageRoot, "home");
    const external = join(home, ".agents", "skills", "pi-worker");
    mkdirSync(external, { recursive: true });
    writeFileSync(join(external, "PI_WORKER_IDENTITY"), "pi-worker-skill/v1\n");
    writeFileSync(join(external, "SKILL.md"), "---\nname: pi-worker\n---\nexternal\n");
    mkdirSync(join(fixture.binary, ".."), { recursive: true });
    writeExecutable(
      fixture.binary,
      `process.stdout.write(${JSON.stringify(`${JSON.stringify(nativeStatusDocument())}\n`)});`,
    );

    const child = spawnSync(bin, [fixture.launcher, "skill", "status", "--json"], {
      encoding: "utf8",
      env: { HOME: home, PATH: process.env.PATH },
    });

    assert.equal(child.status, 0, child.stderr);
    assert.equal(child.signal, null);
    assert.equal(child.stderr, "");
    const result = JSON.parse(child.stdout);
    assert.deepEqual(result.externalInspection, {
      state: "performed",
      targets: [{ path: external, identity: "current" }],
    });
  });

  test("skill install reports like skill status and says why it did not install", { skip: unsupportedNativeSkip }, () => {
    const { home, skillsCLI, args, options } = skillPackage("skill-install");
    symlinkSync(new URL("../../node_modules/skills", import.meta.url), skillsCLI, "dir");
    const skill = join(home, ".agents", "skills", "pi-worker", "SKILL.md");

    spawnSync(bin, [...args.slice(0, 3), "--help"], options);
    assert.equal(existsSync(skill), false, "a question for help installs nothing");

    const installed = spawnSync(bin, args, options);
    assert.equal(installed.status, 0, installed.stderr);
    assert.equal(JSON.parse(installed.stdout).status, "verified");
    assert.equal(installed.stderr, "");
    assert.ok(existsSync(skill));

    writeFileSync(skill, "changed");
    const refused = spawnSync(bin, args, options);
    assert.equal(refused.status, 3, refused.stderr);
    assert.equal(JSON.parse(refused.stdout).status, "blocked");
    assert.equal(refused.stderr, "pi-worker: skill installation is blocked\n");
    assert.equal(readFileSync(skill, "utf8"), "changed");
  });

  test("a cancelled skill install exits 8 without a document", { skip: unsupportedNativeSkip, timeout: 10_000 }, async () => {
    const { home, skillsCLI, args, options } = skillPackage("skill-install-cancelled");
    const started = join(home, "started");
    mkdirSync(join(skillsCLI, "bin"), { recursive: true });
    writeFileSync(join(skillsCLI, "bin", "cli.mjs"), `
      import { writeFileSync } from "node:fs";
      writeFileSync(${JSON.stringify(started)}, "");
      setTimeout(() => {}, 5_000);`);

    const child = spawn(bin, args, options);
    const output = { stdout: "", stderr: "" };
    for (const stream of ["stdout", "stderr"]) child[stream].on("data", (chunk) => { output[stream] += chunk; });
    await waitForFile(started);
    child.kill("SIGINT");

    assert.deepEqual(await new Promise((resolve) => child.on("close", (...end) => resolve(end))), [8, null]);
    assert.deepEqual(output, { stdout: "", stderr: "pi-worker: skill cancelled\n" });
  });

  for (const [name, args] of [
    ["human", ["skill", "status"]],
    ["JSON", ["skill", "status", "--json"]],
  ]) {
    test(`ends quietly when its own stdout write hits a closed pipe for ${name}`, { skip: unsupportedNativeSkip, timeout: 10_000 }, async () => {
      const fixture = launcherFixture(`closed-stdout-${name}`, { status: true });
      const home = join(fixture.packageRoot, "home");
      mkdirSync(home, { recursive: true });
      mkdirSync(join(fixture.binary, ".."), { recursive: true });
      writeExecutable(
        fixture.binary,
        `process.stdout.write(${JSON.stringify(`${JSON.stringify(nativeStatusDocument())}\n`)});`,
      );

      const child = spawn(bin, [fixture.launcher, ...args], {
        stdio: ["ignore", "pipe", "pipe"],
        env: { HOME: home, PATH: process.env.PATH },
      });
      child.stdout.destroy();
      let stderr = "";
      child.stderr.setEncoding("utf8");
      child.stderr.on("data", (chunk) => {
        stderr += chunk;
      });

      const close = await new Promise((resolve) => {
        child.on("close", (code, signal) => resolve({ code, signal }));
      });

      assert.equal(close.code, 141, stderr);
      assert.equal(close.signal, null);
      assert.equal(stderr, "");
    });
  }

  test("ends quietly when its own stderr write hits a closed pipe", { skip: unsupportedNativeSkip, timeout: 10_000 }, async () => {
    const fixture = launcherFixture("closed-stderr", { status: true });
    const home = join(fixture.packageRoot, "home");
    mkdirSync(home, { recursive: true });
    mkdirSync(join(fixture.binary, ".."), { recursive: true });
    writeExecutable(
      fixture.binary,
      `process.stdout.write(${JSON.stringify(`${JSON.stringify(nativeStatusDocument())}\n`)});\n` +
        `process.stderr.write("native diagnostic\\n");`,
    );

    const child = spawn(bin, [fixture.launcher, "skill", "status", "--json"], {
      stdio: ["ignore", "pipe", "pipe"],
      env: { HOME: home, PATH: process.env.PATH },
    });
    child.stderr.destroy();
    child.stdout.resume();

    const close = await new Promise((resolve) => {
      child.on("close", (code, signal) => resolve({ code, signal }));
    });

    assert.equal(close.code, 141);
    assert.equal(close.signal, null);
  });

  test("oversized native status document has the documented failure shape", { skip: unsupportedNativeSkip }, () => {
    const fixture = launcherFixture("oversized-status-document", { status: true });
    mkdirSync(join(fixture.binary, ".."), { recursive: true });
    writeFileSync(
      fixture.binary,
      "#!/bin/sh\nhead -c 1100000 /dev/zero | tr '\\0' a\n",
      { mode: 0o755 },
    );

    const child = spawnSync(bin, [fixture.launcher, "skill", "status", "--json"], {
      encoding: "utf8",
    });

    assert.equal(child.status, 9);
    assert.equal(child.signal, null);
    assert.equal(child.stdout, "");
    assert.equal(child.stderr, "pi-worker: stdout exceeded the native capture limit\n");
    assert.doesNotMatch(child.stderr, /stack|at /i);
  });

  for (const [name, args] of [
    ["ordinary command", ["version"]],
    ["skill status human", ["skill", "status"]],
    ["skill status JSON", ["skill", "status", "--json"]],
  ]) {
    test(`missing staged binary has the documented failure shape for ${name}`, { skip: unsupportedNativeSkip }, () => {
      const fixture = launcherFixture(`missing-binary-${name.replaceAll(" ", "-")}`, {
        status: args[0] === "skill",
      });
      assert.equal(existsSync(fixture.binary), false);

      const child = spawnSync(bin, [fixture.launcher, ...args], {
        encoding: "utf8",
      });

      assert.equal(child.status, 9);
      assert.equal(child.signal, null);
      assert.equal(child.stdout, "");
      assert.equal(child.stderr, "pi-worker: native process could not be started\n");
      assert.doesNotMatch(child.stderr, /stack|at /i);
      for (const installPath of [fixture.packageRoot, realpathSync(fixture.packageRoot)]) {
        assert.doesNotMatch(child.stderr, new RegExp(installPath.replace(/[.*+?^${}()|[\\]\\\\]/g, "\\\\$&")));
      }
      if (args[2] === "--json") assert.equal(child.stdout.trim(), "", "internal failure emits no JSON document");
    });
  }

  test("entrypoint renders one sanitized unsupported-platform diagnostic without spawning", () => {
    const packageRoot = join(fixturesDir, "package-unsupported-platform");
    const binDir = join(packageRoot, "npm", "bin");
    const libDir = join(packageRoot, "npm", "lib");
    const marker = join(packageRoot, "spawned");

    mkdirSync(binDir, { recursive: true });
    mkdirSync(libDir, { recursive: true });
    copyFileSync(new URL("../bin/pi-worker.mjs", import.meta.url), join(binDir, "pi-worker.mjs"));
    writeFileSync(join(libDir, "native.mjs"), [
      "import { writeFileSync } from \"node:fs\";",
      "export class UnsupportedPlatformError extends Error {",
      "  constructor() {",
      "    super(\"Unsupported platform/architecture: freebsd/x64\");",
      "    this.name = \"UnsupportedPlatformError\";",
      "  }",
      "}",
      "export class NativeProcessError extends Error {}",
      "export function nativeTarget() { throw new UnsupportedPlatformError(); }",
      `export function nativePath() { writeFileSync(${JSON.stringify(marker)}, \"spawned\"); }`,
      `export function runNative() { writeFileSync(${JSON.stringify(marker)}, \"spawned\"); }`,
      "",
    ].join("\n"));

    const child = spawnSync(bin, [join(binDir, "pi-worker.mjs")], {
      encoding: "utf8",
    });

    assert.equal(child.status, 1);
    assert.equal(child.signal, null);
    assert.equal(child.stdout, "");
    assert.equal(child.stderr, "Unsupported platform/architecture: freebsd/x64\n");
    assert.equal(existsSync(marker), false);
    assert.doesNotMatch(child.stderr, /stack|at /i);
  });

  test("preserves argument boundaries", () => {
    const args = ["simple", "with space", "line\nbreak", 'quoted"arg'];

    const child = spawnSync(bin, [harnessFixture, argsFixture, ...args], {
      encoding: "utf8",
    });

    assert.equal(child.status, 0);
    assert.equal(child.signal, null);
    assert.equal(child.stderr, "");
    assert.deepStrictEqual(
      JSON.parse(child.stdout),
      args
    );
  });

  test("inherits stdin/stdout/stderr", () => {
    const message = "payload with newline\nand spaces";
    const child = spawnSync(bin, [harnessFixture, stdioFixture], {
      encoding: "utf8",
      input: message,
    });

    assert.equal(child.status, 0);
    assert.equal(child.signal, null);
    assert.equal(child.stdout, `stdout:${message}`);
    assert.equal(child.stderr, `stderr:${message}`);
  });

  test("returns child exit code", () => {
    const child = spawnSync(bin, [harnessFixture, exitFixture, "42"], {
      encoding: "utf8",
      env: {
        ...process.env,
        PI_WORKER_PRINT_EXIT: "1",
      },
    });

    assert.equal(child.status, 42);
    assert.equal(child.stderr, "");
    assert.equal(child.stdout, "exit:42\n");
  });

  test("does not allow callers to override shell or inherited stdio", () => {
    const child = spawnSync(bin, [harnessFixture, optionFixture], {
      encoding: "utf8",
      env: {
        ...process.env,
        PI_WORKER_FORCE_UNSAFE_OPTIONS: "1",
        PI_WORKER_PRINT_EXIT: "1",
      },
    });

    assert.equal(child.status, 0, child.stderr);
    assert.equal(child.signal, null);
    assert.equal(child.stdout, "native\nexit:0\n");
    assert.equal(child.stderr, "");
  });

  for (const signal of ["SIGINT", "SIGTERM"]) {
    test(`forwards ${signal} once when sent to the launcher`, { timeout: 5_000 }, async (t) => {
      const child = spawn(bin, [harnessFixture, signalFixture], {
        stdio: ["ignore", "pipe", "pipe"],
      });
      let stdout = "";
      child.stdout.setEncoding("utf8");
      child.stdout.on("data", (chunk) => {
        stdout += chunk;
      });
      t.after(() => {
        if (child.exitCode === null && child.signalCode === null) {
          child.kill("SIGKILL");
        }
      });

      await new Promise((resolve) => {
        child.stdout.on("data", () => {
          if (stdout.includes("ready\n")) {
            resolve();
          }
        });
      });

      const closePromise = new Promise((resolve) => {
        child.on("close", (code, childSignal) => resolve({ code, signal: childSignal }));
      });
      assert.equal(child.kill(signal), true);
      const close = await closePromise;

      assert.equal(close.code, 0);
      assert.equal(close.signal, null);
      assert.equal(stdout, `ready\n${signal}:1\n`);
    });
  }

  test("resolves the child exit code after forwarding a handled signal", { timeout: 5_000 }, async (t) => {
    const child = spawn(bin, [harnessFixture, cancelFixture], {
      stdio: ["ignore", "pipe", "pipe"],
      env: { ...process.env, PI_WORKER_PRINT_EXIT: "1" },
    });
    let stdout = "";
    child.stdout.setEncoding("utf8");
    child.stdout.on("data", (chunk) => {
      stdout += chunk;
    });
    t.after(() => {
      if (child.exitCode === null && child.signalCode === null) {
        child.kill("SIGKILL");
      }
    });

    await new Promise((resolve) => {
      child.stdout.on("data", () => {
        if (stdout.includes("ready\n")) {
          resolve();
        }
      });
    });

    const closePromise = new Promise((resolve) => {
      child.on("close", (code, childSignal) => resolve({ code, signal: childSignal }));
    });
    assert.equal(child.kill("SIGTERM"), true);
    const close = await closePromise;

    assert.equal(close.code, 8);
    assert.equal(close.signal, null);
    assert.match(stdout, /ready\n/);
    assert.match(stdout, /cancelled\n/);
    assert.match(stdout, /exit:8\n/);
  });

  test("re-raises the signal when the child does not handle it", { timeout: 5_000 }, async (t) => {
    const child = spawn(bin, [harnessFixture, idleFixture], {
      stdio: ["ignore", "pipe", "pipe"],
    });
    let stdout = "";
    child.stdout.setEncoding("utf8");
    child.stdout.on("data", (chunk) => {
      stdout += chunk;
    });
    t.after(() => {
      if (child.exitCode === null && child.signalCode === null) {
        child.kill("SIGKILL");
      }
    });

    await new Promise((resolve) => {
      child.stdout.on("data", () => {
        if (stdout.includes("ready\n")) {
          resolve();
        }
      });
    });

    const closePromise = new Promise((resolve) => {
      child.on("close", (code, childSignal) => resolve({ code, signal: childSignal }));
    });
    assert.equal(child.kill("SIGTERM"), true);
    const close = await closePromise;

    assert.equal(close.code, null);
    assert.equal(close.signal, "SIGTERM");
  });

  test("settles with the SIGPIPE status when the child dies by it", { timeout: 5_000 }, () => {
    const child = spawnSync(bin, [harnessFixture, pipeFixture], {
      encoding: "utf8",
      env: { ...process.env, PI_WORKER_PRINT_EXIT: "1" },
    });

    assert.equal(child.status, 141);
    assert.equal(child.signal, null);
    assert.equal(child.stderr, "");
  });

  test("captured helper settles with the SIGPIPE status when the child dies by it", { timeout: 5_000 }, async () => {
    const result = await runNativeCaptured(pipeFixture, [], { maxOutputBytes: 1024 });

    assert.equal(result.code, 141);
  });

  test("captured helper resolves the child exit code after forwarding a handled signal", { timeout: 5_000 }, async (t) => {
    const ready = fixture(`captured-cancel-ready-${process.pid}`);
    rmSync(ready, { force: true });
    // A regression that re-raises the forwarded signal would otherwise kill
    // this test process before the assertion below can run.
    const guard = () => {};
    process.on("SIGTERM", guard);
    t.after(() => {
      process.off("SIGTERM", guard);
      rmSync(ready, { force: true });
    });

    let timer;
    const timeout = new Promise((resolve) => {
      timer = setTimeout(() => resolve(null), 2_000);
    });
    const resultPromise = runNativeCaptured(cancelFixture, [ready], { maxOutputBytes: 1024 });
    await waitForFile(ready);
    assert.equal(process.kill(process.pid, "SIGTERM"), true);
    const result = await Promise.race([resultPromise, timeout]);
    clearTimeout(timer);

    assert.ok(result, "runNativeCaptured did not resolve after the child exited with a code");
    assert.equal(result.code, 8);
    assert.equal(result.signal, null);
    assert.match(result.stdout, /cancelled/);
  });

  test("forwards a terminal process-group SIGINT exactly once", { timeout: 5_000 }, async (t) => {
    const child = spawn(bin, [harnessFixture, signalFixture], {
      stdio: ["ignore", "pipe", "pipe"],
      detached: true,
    });
    let stdout = "";
    child.stdout.setEncoding("utf8");
    child.stdout.on("data", (chunk) => {
      stdout += chunk;
    });
    t.after(() => {
      if (child.exitCode === null && child.signalCode === null) {
        process.kill(-child.pid, "SIGKILL");
      }
    });

    await new Promise((resolve) => {
      child.stdout.on("data", () => {
        if (stdout.includes("ready\n")) {
          resolve();
        }
      });
    });

    const closePromise = new Promise((resolve) => {
      child.on("close", (code, signal) => resolve({ code, signal }));
    });
    process.kill(-child.pid, "SIGINT");
    const close = await closePromise;

    assert.equal(close.code, 0);
    assert.equal(close.signal, null);
    assert.equal(stdout, "ready\nSIGINT:1\n");
  });

  test("does not invoke shell for execution", () => {
    const args = ["$PATH", "$(echo ignored)", "`echo ignored`", "\\n\\n"];

    const child = spawnSync(bin, [harnessFixture, argsFixture, ...args], {
      encoding: "utf8",
    });

    assert.equal(child.status, 0);
    assert.equal(child.signal, null);
    assert.equal(child.stderr, "");
    assert.deepStrictEqual(
      JSON.parse(child.stdout),
      args
    );
  });

  test("unsupported platform gives stable diagnostic", () => {
    assert.throws(
      () => nativeTarget("freebsd", "x64"),
      {
        name: "UnsupportedPlatformError",
        message: "Unsupported platform/architecture: freebsd/x64; Pi Worker supports macOS and Linux on arm64 and x64",
      },
      "expected stable unsupported-platform diagnostic"
    );
  });
});

process.on("exit", () => {
  rmSync(fixturesDir, { recursive: true, force: true });
});
