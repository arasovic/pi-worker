import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";

// git sets variables such as GIT_DIR for a hook or for the command of "git
// rebase --exec", and they come before the directory that git runs in. A test
// would then change the repository of the developer. The scripts under test start
// git too, so the variables go from the whole process.
const listed = spawnSync("git", ["rev-parse", "--local-env-vars"], { encoding: "utf8" });
for (const name of listed.stdout.trim().split("\n")) delete process.env[name];

/** Runs git in root, and fails the test when git fails. */
export function git(root, ...args) {
  const result = spawnSync("git", args, { cwd: root, encoding: "utf8" });
  assert.equal(result.status, 0, result.stderr);
}
