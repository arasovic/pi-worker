import assert from "node:assert/strict";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { spawnSync } from "node:child_process";
import { tmpdir } from "node:os";
import process from "node:process";
import { describe, test } from "node:test";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

import {
  EXPECTED_AGENT_COUNT,
  EXPECTED_GLOBAL_TARGET_COUNT,
  EXPECTED_NO_GLOBAL_TARGET_COUNT,
  extractRulesFromSource,
  PINNED_SKILLS_VERSION,
  resolvePinnedSource,
} from "../scripts/extract-skills-rules.mjs";

const npmRoot = dirname(dirname(fileURLToPath(import.meta.url)));
const generatedPath = join(npmRoot, "..", "internal", "skillinstall", "agents.json");
const extractorPath = join(npmRoot, "scripts", "extract-skills-rules.mjs");

function sourceFixture() {
  const { distPath } = resolvePinnedSource();
  return readFileSync(distPath, "utf8");
}

function expectExtractionFailure(source, pattern) {
  assert.throws(
    () => extractRulesFromSource(source),
    (error) => {
      assert.match(error.message, pattern);
      return true;
    }
  );
}

describe("pinned skills target-rule extraction contract", () => {
  test("resolves the bin entry and derives the sibling dist bundle", () => {
    const resolved = resolvePinnedSource();

    assert.match(resolved.cliPath, /node_modules[\\/]skills[\\/]bin[\\/]cli\.mjs$/);
    assert.match(resolved.distPath, /node_modules[\\/]skills[\\/]dist[\\/]cli\.mjs$/);
    assert.notEqual(resolved.cliPath, resolved.distPath);
  });

  test("extracts the exact pinned inventory", () => {
    const document = extractRulesFromSource(sourceFixture());
    const ids = document.agents.map((agent) => agent.id);
    const rules = document.agents.map((agent) => agent.rule);
    const codex = document.agents.find((agent) => agent.id === "codex");
    const claudeCode = document.agents.find((agent) => agent.id === "claude-code");

    assert.equal(document.schemaVersion, 3);
    assert.equal(document.skillsVersion, PINNED_SKILLS_VERSION);
    assert.equal(document.agentCount, EXPECTED_AGENT_COUNT);
    assert.equal(document.globalTargetCount, EXPECTED_GLOBAL_TARGET_COUNT);
    assert.equal(document.noGlobalTargetCount, EXPECTED_NO_GLOBAL_TARGET_COUNT);
    assert.equal(ids.length, EXPECTED_AGENT_COUNT);
    assert.equal(new Set(ids).size, EXPECTED_AGENT_COUNT);
    assert.equal(rules.length, EXPECTED_AGENT_COUNT);
    assert.equal(rules.filter((rule) => rule.kind === "no-global-target").length, EXPECTED_NO_GLOBAL_TARGET_COUNT);
    assert.equal(rules.filter((rule) => rule.kind !== "no-global-target").length, EXPECTED_GLOBAL_TARGET_COUNT);
    assert.ok(rules.every((rule) => [
      "home-relative",
      "config-home-relative",
      "environment-or-home",
      "first-existing-home-relative",
      "no-global-target",
    ].includes(rule.kind)));
    assert.ok(document.agents.every((agent) => agent.detector));
    assert.equal(codex.usesUniversalTarget, true);
    assert.equal(claudeCode.usesUniversalTarget, false);
  });

  test("checked-in JSON exactly matches the pinned source", () => {
    const document = JSON.parse(readFileSync(generatedPath, "utf8"));
    assert.deepEqual(document, extractRulesFromSource(sourceFixture()));
  });

  test("rejects an unknown global target expression", () => {
    const source = sourceFixture().replace(
      'globalSkillsDir: join(home, ".aider-desk/skills")',
      "globalSkillsDir: getMysteryTarget()"
    );
    expectExtractionFailure(source, /unknown|unrecognized/i);
  });

  test("rejects a missing agent name", () => {
    const source = sourceFixture().replace('name: "aider-desk",', "");
    expectExtractionFailure(source, /missing|name|agent/i);
  });

  test("rejects duplicate agent IDs", () => {
    const source = sourceFixture()
      .replace('\tamp: {', '\t"aider-desk": {')
      .replace('name: "amp",', 'name: "aider-desk",');
    expectExtractionFailure(source, /duplicate/i);
  });

  test("rejects an empty agents result", () => {
    const source = sourceFixture().replace(
      /const agents = \{[\s\S]*?\n\};\nasync function detectInstalledAgents/,
      "const agents = {};\nasync function detectInstalledAgents"
    );
    expectExtractionFailure(source, /empty|count|agent|anchor/i);
  });

  test("rejects a bundle version mismatch", () => {
    const source = sourceFixture().replace(
      `var version$1 = "${PINNED_SKILLS_VERSION}";`,
      'var version$1 = "1.5.21";'
    );
    expectExtractionFailure(source, /version/i);
  });

  test("rejects a rule count mismatch", () => {
    const source = sourceFixture().replace(
      'globalSkillsDir: join(home, ".aider-desk/skills")',
      "globalSkillsDir: void 0"
    );
    expectExtractionFailure(source, /count/i);
  });

  test("rejects an oversized source before parsing it", () => {
    expectExtractionFailure(`${sourceFixture()}${" ".repeat(1024 * 1024)}`, /size|oversized|large/i);
  });

  test("rejects duplicate anchors", () => {
    expectExtractionFailure(`${sourceFixture()}\nconst agents = {};\n`, /duplicate|anchor/i);
  });

  test("rejects an unterminated recognized section", () => {
    const source = sourceFixture().replace(/\n\};\nasync function detectInstalledAgents/, "\nasync function detectInstalledAgents");
    expectExtractionFailure(source, /unterminated|section|agent|missing/i);
  });

  test("the generator supports write followed by check", () => {
    const temporaryDirectory = mkdtempSync(join(tmpdir(), "pi-worker-skill-rules-write-test-"));
    try {
      const writePath = join(temporaryDirectory, "skills-rules.json");
      const write = spawnSync(process.execPath, [extractorPath, "--write", writePath], {
        cwd: dirname(npmRoot),
        encoding: "utf8",
      });
      assert.equal(write.status, 0, write.stderr);

      const check = spawnSync(process.execPath, [extractorPath, "--check", writePath], {
        cwd: dirname(npmRoot),
        encoding: "utf8",
      });
      assert.equal(check.status, 0, check.stderr);
    } finally {
      rmSync(temporaryDirectory, { recursive: true, force: true });
    }
  });
});
