import process from "node:process";

import { installSkill } from "./skill-install.mjs";
import { runSkillStatus } from "./skill-status.mjs";

const EXIT_CANCELLED = 8;

/**
 * Install the skill and report on it as "skill status" does. The install
 * script of the package does the same install, but npm 12 does not run it.
 */
export async function runSkillInstall({ binary, json }) {
  const { outcome, diagnostic, interrupted } = await installSkill({ binary });
  if (interrupted) {
    process.stderr.write("pi-worker: skill cancelled\n");
    return EXIT_CANCELLED;
  }
  if (outcome !== "installed") process.stderr.write(`pi-worker: ${diagnostic}\n`);
  return runSkillStatus({ binary, json });
}
