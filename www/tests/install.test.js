import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
  existsSync,
  mkdtempSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { test } from "node:test";

const supported =
  ["darwin", "linux"].includes(process.platform) &&
  ["arm64", "x64"].includes(process.arch) &&
  !(process.platform === "darwin" && process.arch === "x64");

function createReleaseFixture(root, { corruptChecksum = false, omitFromChecksums = false, omitArchive = false } = {}) {
  const payload = join(root, "payload");
  const release = join(root, "release");
  mkdirSync(payload, { recursive: true });
  mkdirSync(release, { recursive: true });

  const binary = "#!/bin/sh\nprintf 'installed\\n'\n";
  writeFileSync(join(payload, "gopro-yank"), binary, { mode: 0o755 });

  const arch = process.arch === "x64" ? "amd64" : "arm64";
  const asset = `gopro-yank_${process.platform}_${arch}.tar.gz`;
  const archivePath = join(release, asset);
  if (!omitArchive) {
    execFileSync("tar", ["-czf", archivePath, "-C", payload, "gopro-yank"]);
  }

  let checksums = "";
  if (!omitFromChecksums && !omitArchive) {
    const digest = createHash("sha256").update(readFileSync(archivePath)).digest("hex");
    checksums = `${corruptChecksum ? "0".repeat(64) : digest}  ${asset}\n`;
  } else {
    checksums = `${"a".repeat(64)}  gopro-yank_other_arch.tar.gz\n`;
  }
  writeFileSync(join(release, "checksums.txt"), checksums);

  return { release, asset };
}

test("installs a release, verifies checksum, and runs its executable", { skip: !supported }, (t) => {
  const root = mkdtempSync(join(tmpdir(), "gopro-install-ok-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));

  const { release } = createReleaseFixture(root);
  const destination = join(root, "bin");
  mkdirSync(destination);

  const result = spawnSync("sh", [resolve("public/install.sh")], {
    env: {
      ...process.env,
      GOPRO_YANK_RELEASE_URL: `file://${release}`,
      GOPRO_YANK_INSTALL_DIR: destination,
      GOPRO_YANK_NO_PATH_UPDATE: "1",
    },
    encoding: "utf8",
  });

  assert.equal(result.status, 0, result.stdout + result.stderr);
  const installed = join(destination, "gopro-yank");
  assert.equal(execFileSync(installed, { encoding: "utf8" }), "installed\n");
  assert.deepEqual(readdirSync(destination), ["gopro-yank"]);
});

test("rejects a corrupt checksum without replacing an installed binary", { skip: !supported }, (t) => {
  const root = mkdtempSync(join(tmpdir(), "gopro-install-corrupt-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));

  const { release } = createReleaseFixture(root, { corruptChecksum: true });
  const destination = join(root, "bin");
  mkdirSync(destination);
  const installed = join(destination, "gopro-yank");
  writeFileSync(installed, "previous installation");

  const result = spawnSync("sh", [resolve("public/install.sh")], {
    env: {
      ...process.env,
      GOPRO_YANK_RELEASE_URL: `file://${release}`,
      GOPRO_YANK_INSTALL_DIR: destination,
      GOPRO_YANK_NO_PATH_UPDATE: "1",
    },
    encoding: "utf8",
  });

  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /Checksum verification failed/);
  assert.equal(readFileSync(installed, "utf8"), "previous installation");
  assert.deepEqual(readdirSync(destination), ["gopro-yank"]);
});

test("fails cleanly when the release asset is missing from checksums or storage", { skip: !supported }, (t) => {
  for (const scenario of [
    { name: "missing checksum entry", options: { omitFromChecksums: true }, pattern: /checksum list does not include/ },
    { name: "missing archive", options: { omitArchive: true }, pattern: /.+/ },
  ]) {
    const root = mkdtempSync(join(tmpdir(), "gopro-install-missing-"));
    t.after(() => rmSync(root, { recursive: true, force: true }));

    const { release } = createReleaseFixture(root, scenario.options);
    const destination = join(root, "bin");
    mkdirSync(destination);

    const result = spawnSync("sh", [resolve("public/install.sh")], {
      env: {
        ...process.env,
        GOPRO_YANK_RELEASE_URL: `file://${release}`,
        GOPRO_YANK_INSTALL_DIR: destination,
        GOPRO_YANK_NO_PATH_UPDATE: "1",
      },
      encoding: "utf8",
    });

    assert.notEqual(result.status, 0, scenario.name);
    assert.match(result.stderr, scenario.pattern, scenario.name);
    assert.equal(existsSync(join(destination, "gopro-yank")), false, scenario.name);
  }
});

test("updates zsh profile once in a temporary HOME and guards unset SHELL and fish", { skip: !supported }, (t) => {
  const root = mkdtempSync(join(tmpdir(), "gopro-install-path-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const { release } = createReleaseFixture(root);

  // 1. zsh profile update (idempotent across two runs)
  const zshHome = join(root, "home-zsh");
  mkdirSync(zshHome);
  const zshEnv = {
    ...process.env,
    HOME: zshHome,
    SHELL: "/bin/zsh",
    PATH: "/usr/bin:/bin",
    GOPRO_YANK_RELEASE_URL: `file://${release}`,
  };
  delete zshEnv.GOPRO_YANK_INSTALL_DIR;
  delete zshEnv.GOPRO_YANK_NO_PATH_UPDATE;

  const first = spawnSync("sh", [resolve("public/install.sh")], { env: zshEnv, encoding: "utf8" });
  assert.equal(first.status, 0, first.stdout + first.stderr);
  const second = spawnSync("sh", [resolve("public/install.sh")], { env: zshEnv, encoding: "utf8" });
  assert.equal(second.status, 0, second.stdout + second.stderr);

  const zprofile = readFileSync(join(zshHome, ".zprofile"), "utf8");
  const matches = zprofile.match(/export PATH="\$HOME\/\.local\/bin:\$PATH"/g) || [];
  assert.equal(matches.length, 1);

  // 2. empty or unset SHELL does not trip set -u; empty SHELL falls back to .profile
  const emptyShellHome = join(root, "home-empty-shell");
  mkdirSync(emptyShellHome);
  const emptyShellEnv = {
    ...process.env,
    HOME: emptyShellHome,
    SHELL: "",
    PATH: "/usr/bin:/bin",
    GOPRO_YANK_RELEASE_URL: `file://${release}`,
  };
  delete emptyShellEnv.GOPRO_YANK_INSTALL_DIR;
  delete emptyShellEnv.GOPRO_YANK_NO_PATH_UPDATE;

  const emptyShellRun = spawnSync("sh", [resolve("public/install.sh")], { env: emptyShellEnv, encoding: "utf8" });
  assert.equal(emptyShellRun.status, 0, emptyShellRun.stdout + emptyShellRun.stderr);
  assert.match(readFileSync(join(emptyShellHome, ".profile"), "utf8"), /export PATH="\$HOME\/\.local\/bin:\$PATH"/);

  const unsetHome = join(root, "home-unset");
  mkdirSync(unsetHome);
  const unsetEnv = {
    ...process.env,
    HOME: unsetHome,
    PATH: "/usr/bin:/bin",
    GOPRO_YANK_RELEASE_URL: `file://${release}`,
  };
  delete unsetEnv.SHELL;
  delete unsetEnv.GOPRO_YANK_INSTALL_DIR;
  delete unsetEnv.GOPRO_YANK_NO_PATH_UPDATE;

  const unsetRun = spawnSync("sh", [resolve("public/install.sh")], { env: unsetEnv, encoding: "utf8" });
  assert.equal(unsetRun.status, 0, unsetRun.stdout + unsetRun.stderr);

  // 3. fish shell prints fish_add_path guidance instead of writing POSIX ~/.profile
  const fishHome = join(root, "home-fish");
  mkdirSync(fishHome);
  const fishEnv = {
    ...process.env,
    HOME: fishHome,
    SHELL: "/opt/homebrew/bin/fish",
    PATH: "/usr/bin:/bin",
    GOPRO_YANK_RELEASE_URL: `file://${release}`,
  };
  delete fishEnv.GOPRO_YANK_INSTALL_DIR;
  delete fishEnv.GOPRO_YANK_NO_PATH_UPDATE;

  const fishRun = spawnSync("sh", [resolve("public/install.sh")], { env: fishEnv, encoding: "utf8" });
  assert.equal(fishRun.status, 0, fishRun.stdout + fishRun.stderr);
  assert.match(fishRun.stdout, /fish_add_path/);
  assert.equal(existsSync(join(fishHome, ".profile")), false);
});

test("install.ps1 enforces WOW64 ARM64 detection, atomic staging, SHA-256, and PATH guards", () => {
  const script = readFileSync(resolve("public/install.ps1"), "utf8");

  assert.match(script, /PROCESSOR_ARCHITEW6432/, "checks WOW64 architecture fallback for ARM64");
  assert.match(script, /Get-FileHash\s+-Algorithm\s+SHA256/, "verifies SHA-256 checksum");
  assert.match(script, /\$stagedBinary\s*=/, "stages binary before replacing target");
  assert.match(script, /Move-Item\s+-Force\s+\$stagedBinary\s+\$executable/, "atomically moves staged binary into place");
  assert.match(script, /finally\s*\{[\s\S]*Remove-Item\s+-Force\s+\$stagedBinary/, "cleans up staged binary in finally");
  assert.match(script, /finally\s*\{[\s\S]*Remove-Item\s+-Recurse\s+-Force\s+\$temporaryDir/, "cleans up temporary dir in finally");
  assert.match(script, /GOPRO_YANK_NO_PATH_UPDATE/, "respects GOPRO_YANK_NO_PATH_UPDATE");
  assert.match(script, /IsNullOrWhiteSpace\(\$userPath\)/, "guards empty or null user PATH");
});
