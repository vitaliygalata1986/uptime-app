import { execFileSync } from "node:child_process";
import { readFileSync, realpathSync } from "node:fs";
import { dirname, isAbsolute, matchesGlob, relative, resolve, sep } from "node:path";
import { fileURLToPath } from "node:url";

const repo = fileURLToPath(new URL("../../", import.meta.url));
const directories = ["backend/migrations", "backend/internal/store/migrations"];
const event = JSON.parse(readFileSync(0, "utf8"));
const { command } = event.tool_input ?? {};

if (typeof command === "string") {
  const committed = execFileSync("git", ["ls-tree", "-rz", "--name-only", "HEAD", "--", ...directories], {
    cwd: repo,
    encoding: "utf8",
  }).split("\0").filter(Boolean);

  const cwd = event.cwd ?? repo;
  const blocked = event.tool_name === "apply_patch"
    ? patchTarget(command, cwd, committed)
    : shellTarget(command, cwd, committed);

  if (blocked) {
    console.log(JSON.stringify({
      hookSpecificOutput: {
        hookEventName: "PreToolUse",
        permissionDecision: "deny",
        permissionDecisionReason: `Committed migration ${blocked} is immutable. Add a new Goose migration instead.`,
      },
    }));
  }
}

function patchTarget(patch, cwd, committed) {
  for (const [, filename] of patch.matchAll(/^\*\*\* (?:Add File|Update File|Delete File|Move to): (.+)$/gm)) {
    const paths = repositoryPaths(filename, cwd);
    const blocked = committed.find((file) => paths.includes(file));
    if (blocked) return blocked;
  }
}

function shellTarget(command, cwd, committed) {
  // Inspect literal shell paths as a safeguard for common edits and deletions.
  for (const part of command.split(/[\n;&|]+/)) {
    const segment = part.trim();
    const cd = segment.match(/^cd\s+(?:--\s+)?(?:"([^"]+)"|'([^']+)'|([^\s<>]+))$/);
    if (cd) {
      cwd = resolve(cwd, cd[1] ?? cd[2] ?? cd[3]);
      continue;
    }

    if (isReadOnly(segment)) continue;

    const movesTree = /^(?:rm|mv|rmdir|git\s+rm)\s/.test(segment);
    const filenames = segment.split(/[\s"'<>`()=,:]+/).filter(Boolean);
    for (const [, doubleQuoted, singleQuoted] of segment.matchAll(/"([^"]+)"|'([^']+)'/g)) {
      filenames.push(doubleQuoted ?? singleQuoted);
    }

    for (const filename of filenames) {
      for (const path of repositoryPaths(filename, cwd)) {
        const blocked = committed.find((file) => matchesTarget(file, path, movesTree));
        if (blocked) return blocked;
      }
    }
  }
}

function isReadOnly(command) {
  if (/[>`]|\$\(/.test(command)) return false;

  return /^(?:cat|ls|head|tail|wc|stat|rg|grep|diff|file|tree)\s/.test(command)
    || /^git\s+(?:show|diff|log|ls-files|ls-tree|status|add)\b/.test(command)
    || /^sed\s+-n\s+['"]\d+(?:,\d+)?p['"]\s/.test(command);
}

function matchesTarget(file, path, movesTree) {
  if (!/[*?\[]/.test(path)) {
    const directory = movesTree || directories.some((dir) => isWithin(dir, path));
    return file === path || (directory && isWithin(path, file));
  }

  if (matchesGlob(file, path)) return true;
  if (movesTree) {
    for (let parent = dirname(file); parent !== "."; parent = dirname(parent)) {
      if (matchesGlob(parent, path)) return true;
    }
  }
  return false;
}

function isWithin(parent, child) {
  return parent === "" || child === parent || child.startsWith(`${parent}${sep}`);
}

function repositoryPaths(filename, cwd) {
  const absolute = resolve(cwd, filename);
  const paths = [relative(repo, absolute)];

  try {
    const actual = realpathSync(absolute);
    if (actual !== absolute) paths.push(relative(repo, actual));
  } catch {
    // A committed file may already be missing, so always check its original path.
  }

  return paths.filter((path) => !isAbsolute(path) && path !== ".." && !path.startsWith(`..${sep}`));
}
