import assert from "node:assert/strict";
import { existsSync, readdirSync, readFileSync, statSync } from "node:fs";
import { join, resolve } from "node:path";
import { test } from "node:test";

const distDir = resolve("dist");

function readAllTextFiles(dir) {
  const files = [];
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = join(dir, entry.name);
    if (entry.isDirectory()) {
      files.push(...readAllTextFiles(full));
    } else if (/\.(html|js|css|txt|xml)$/i.test(entry.name)) {
      files.push({ path: full, content: readFileSync(full, "utf8") });
    }
  }
  return files;
}

test("built dist contains every required static file and no legacy root copies remain", () => {
  assert.equal(existsSync(distDir), true, "www/dist missing — run `npm run build` first");

  const required = [
    "index.html",
    "404.html",
    "robots.txt",
    "sitemap.xml",
    "favicon.svg",
    "og.png",
    "install.sh",
    "install.ps1",
    "_headers",
  ];

  for (const file of required) {
    assert.equal(existsSync(join(distDir, file)), true, `missing dist/${file}`);
  }

  assert.equal(existsSync(resolve("robots.txt")), false, "stale www/robots.txt should be deleted");
  assert.equal(existsSync(resolve("sitemap.xml")), false, "stale www/sitemap.xml should be deleted");
});

test("og.png is a 1200x630 PNG under 100 KB", () => {
  const ogPath = join(distDir, "og.png");
  const stat = statSync(ogPath);
  assert.ok(stat.size < 100 * 1024, `og.png is ${stat.size} bytes; expected < 102400 bytes`);

  const buf = readFileSync(ogPath);
  assert.equal(buf.subarray(0, 8).toString("hex"), "89504e470d0a1a0a", "valid PNG signature");
  const width = buf.readUInt32BE(16);
  const height = buf.readUInt32BE(20);
  assert.equal(width, 1200);
  assert.equal(height, 630);
});

test("built site has zero dead site/public/ references and valid installer GitHub URLs", () => {
  const textFiles = readAllTextFiles(distDir);
  assert.ok(textFiles.length > 0);

  let foundSh = false;
  let foundPs1 = false;
  for (const file of textFiles) {
    assert.equal(
      file.content.includes("site/public/"),
      false,
      `dead site/public/ reference found in ${file.path}`
    );
    if (file.content.includes("https://github.com/azohra/gopro-yank/blob/main/www/public/install.sh")) {
      foundSh = true;
    }
    if (file.content.includes("https://github.com/azohra/gopro-yank/blob/main/www/public/install.ps1")) {
      foundPs1 = true;
    }
  }

  assert.equal(foundSh, true, "expected valid install.sh GitHub source URL in built site");
  assert.equal(foundPs1, true, "expected valid install.ps1 GitHub source URL in built site");
});

function textContent(html) {
  let out = "";
  let inTag = false;
  for (const ch of html) {
    if (ch === "<") inTag = true;
    else if (ch === ">") inTag = false;
    else if (!inTag) out += ch;
  }
  return out;
}

test("index.html and 404.html preserve brand metadata, themes, and navigation", () => {
  const indexHtml = readFileSync(join(distDir, "index.html"), "utf8");
  const notFoundHtml = readFileSync(join(distDir, "404.html"), "utf8");
  const sitemapXml = readFileSync(join(distDir, "sitemap.xml"), "utf8");
  const robotsTxt = readFileSync(join(distDir, "robots.txt"), "utf8");

  const indexText = textContent(indexHtml);
  assert.match(indexHtml, /Bring your GoPro library home\./);
  assert.match(indexHtml, /prefers-color-scheme: light/);
  assert.match(indexHtml, /prefers-color-scheme: dark/);
  assert.match(indexHtml, /data-os="macos"/);
  assert.match(indexHtml, /data-os="linux"/);
  assert.match(indexHtml, /data-os="windows"/);
  assert.match(indexText, /MultiClipEdit/);
  assert.match(indexText, /GoPro\/originals\//);
  assert.match(indexText, /GoPro\/\.gopro-yank\/report\.html/);
  assert.match(indexText, /GoPro\/\.gopro-yank\/manifest\.json/);
  assert.match(indexText, /GoPro\/\.gopro-yank\/checksums\.sha256/);
  assert.match(indexText, /GoPro\/\.gopro-yank\/snapshots\//);
  assert.match(indexText, /GoPro\/\.gopro-yank\/recovery\//);
  assert.equal(indexHtml.includes("Free · open source"), false);

  assert.match(notFoundHtml, /prefers-color-scheme: light/);
  assert.match(notFoundHtml, /prefers-color-scheme: dark/);
  assert.match(notFoundHtml, /site-header/);
  assert.match(notFoundHtml, /site-footer/);
  assert.equal(notFoundHtml.includes('class="eyebrow"'), false);
  assert.match(notFoundHtml, /href="\/"/);

  assert.match(sitemapXml, /https:\/\/gopro-yank\.azohra\.com\//);
  assert.match(robotsTxt, /Sitemap: https:\/\/gopro-yank\.azohra\.com\/sitemap\.xml/);
});
