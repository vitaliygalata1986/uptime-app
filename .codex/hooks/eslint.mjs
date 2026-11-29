import { existsSync, readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { isAbsolute, relative, resolve, sep } from "node:path";
import { fileURLToPath } from "node:url";

const event = JSON.parse(readFileSync(0, "utf8"));
const patch = event.tool_input?.command ?? "";
const frontend = fileURLToPath(new URL("../../frontend/", import.meta.url));
const files = new Set();

// Use the patch paths so a backend edit does not recheck earlier frontend changes.
for (const [, filename] of patch.matchAll(/^\*\*\* (?:Add File|Update File|Move to): (.+)$/gm)) {
  const absolutePath = resolve(event.cwd ?? process.cwd(), filename);
  const path = relative(frontend, absolutePath);

  if (isAbsolute(path) || path === ".." || path.startsWith(`..${sep}`)) {
    continue;
  }

  if (/\.[cm]?[jt]sx?$/.test(path) && existsSync(absolutePath)) {
    files.add(`./${path}`);
  }
}

if (files.size > 0) {
  const targets = files.has("./eslint.config.mjs") ? ["."] : [...files];
  let summary;
  let diagnostics;

  try {
    const frontendRequire = createRequire(new URL("../../frontend/package.json", import.meta.url));
    const { ESLint } = frontendRequire("eslint");
    const eslint = new ESLint({ cwd: frontend, globInputPaths: false, warnIgnored: false });
    const results = await eslint.lintFiles(targets);
    const formatter = await eslint.loadFormatter("stylish");
    diagnostics = (await formatter.format(results)).trim();
    summary = results.some((result) => result.errorCount > 0)
      ? "ESLint check failed."
      : "ESLint reported warnings.";
  } catch (error) {
    summary = "ESLint check failed.";
    diagnostics = error.message;
  }

  if (diagnostics) {
    console.log(JSON.stringify({
      systemMessage: summary,
      hookSpecificOutput: {
        hookEventName: "PostToolUse",
        additionalContext: `${summary}\n${diagnostics}`,
      },
    }));
  }
}
