const installers = {
  macos: {
    shell: "Terminal",
    help: "For Apple Silicon Macs. Paste this command into Terminal and press Return.",
    command:
      'curl -fsSL https://gopro-yank.azohra.com/install.sh | sh && "$HOME/.local/bin/gopro-yank"',
    resultPath: "~/.local/bin",
    resultPrefix: "Downloads the macOS build, verifies its SHA-256 checksum, installs to ",
    resultSuffix: ", and opens GoPro Yank in your browser.",
    sourceHref: "https://github.com/azohra/gopro-yank/blob/main/www/public/install.sh",
    sourceLabel: "Inspect install.sh",
  },
  linux: {
    shell: "Terminal",
    help: "For x86_64 and ARM64 Linux. Paste this command into a terminal and press Enter.",
    command:
      'curl -fsSL https://gopro-yank.azohra.com/install.sh | sh && "$HOME/.local/bin/gopro-yank"',
    resultPath: "~/.local/bin",
    resultPrefix: "Downloads the Linux build, verifies its SHA-256 checksum, installs to ",
    resultSuffix: ", and opens GoPro Yank in your browser.",
    sourceHref: "https://github.com/azohra/gopro-yank/blob/main/www/public/install.sh",
    sourceLabel: "Inspect install.sh",
  },
  windows: {
    shell: "PowerShell",
    help: "For x86_64 and ARM64 Windows. Paste this command into PowerShell and press Enter.",
    command: "irm https://gopro-yank.azohra.com/install.ps1 | iex",
    resultPath: "%LOCALAPPDATA%\\Programs\\gopro-yank",
    resultPrefix: "Downloads the Windows build, verifies its SHA-256 checksum, installs to ",
    resultSuffix: ", and opens GoPro Yank in your browser.",
    sourceHref: "https://github.com/azohra/gopro-yank/blob/main/www/public/install.ps1",
    sourceLabel: "Inspect install.ps1",
  },
};

const showcaseTitles = {
  library: "http://127.0.0.1 · GoPro Yank",
  folder: "~/Pictures/GoPro",
};

const copyTimers = new WeakMap();

function detectPlatform() {
  const ua = (navigator.userAgent || "").toLowerCase();
  const platform = (navigator.userAgentData?.platform || navigator.platform || ua).toLowerCase();
  if (ua.includes("android")) return "macos";
  if (platform.includes("win")) return "windows";
  if (platform.includes("mac")) return "macos";
  if (platform.includes("linux")) return "linux";
  return "macos";
}

function resetCopyButton(button) {
  if (!button) return;
  const pending = copyTimers.get(button);
  if (pending) {
    window.clearTimeout(pending);
    copyTimers.delete(button);
  }
  if (button.dataset.copyLabel) {
    button.textContent = button.dataset.copyLabel;
  }
  button.classList.remove("is-copied");
}

function attachTablistKeys(tabs, activate) {
  tabs.forEach((tab, index) => {
    tab.addEventListener("keydown", (event) => {
      let nextIndex = -1;
      if (event.key === "ArrowRight") nextIndex = (index + 1) % tabs.length;
      else if (event.key === "ArrowLeft") nextIndex = (index - 1 + tabs.length) % tabs.length;
      else if (event.key === "Home") nextIndex = 0;
      else if (event.key === "End") nextIndex = tabs.length - 1;
      if (nextIndex === -1) return;
      event.preventDefault();
      activate(tabs[nextIndex], { focus: true });
    });
  });
}

function configureInstaller() {
  const tabs = Array.from(document.querySelectorAll("[data-os]"));
  const shell = document.querySelector("[data-install-shell]");
  const help = document.querySelector("[data-install-help]");
  const command = document.querySelector("[data-install-command]");
  const result = document.querySelector("[data-install-result]");
  const source = document.querySelector("[data-installer-source]");
  const panel = document.querySelector("[data-install-tabpanel]");
  const copyButton = document.querySelector("[data-copy-command]");
  if (!tabs.length || !shell || !help || !command || !result || !source || !panel) return;

  function selectOs(tab, { focus = false } = {}) {
    const key = tab.dataset.os;
    const config = installers[key];
    if (!config) return;

    tabs.forEach((item) => {
      const selected = item === tab;
      item.setAttribute("aria-selected", String(selected));
      item.tabIndex = selected ? 0 : -1;
    });

    resetCopyButton(copyButton);

    panel.setAttribute("aria-labelledby", tab.id);
    shell.textContent = config.shell;
    help.textContent = config.help;
    command.textContent = config.command;

    result.textContent = "";
    const code = document.createElement("code");
    code.textContent = config.resultPath;
    result.append(config.resultPrefix, code, config.resultSuffix);

    source.href = config.sourceHref;
    source.textContent = config.sourceLabel;

    if (focus) tab.focus();
  }

  tabs.forEach((tab) => {
    tab.addEventListener("click", () => selectOs(tab));
  });
  attachTablistKeys(tabs, selectOs);

  const initialKey = detectPlatform();
  const initialTab = tabs.find((tab) => tab.dataset.os === initialKey) || tabs[0];
  selectOs(initialTab);
}

function configureShowcase() {
  const tabs = Array.from(document.querySelectorAll("[data-showcase]"));
  const panels = Array.from(document.querySelectorAll("[data-showcase-panel]"));
  const title = document.querySelector("[data-showcase-title]");
  if (!tabs.length || !panels.length) return;

  function selectView(tab, { focus = false } = {}) {
    const key = tab.dataset.showcase;
    tabs.forEach((item) => {
      const selected = item === tab;
      item.setAttribute("aria-selected", String(selected));
      item.tabIndex = selected ? 0 : -1;
    });

    panels.forEach((panel) => {
      const active = panel.dataset.showcasePanel === key;
      panel.dataset.active = String(active);
      if (active) {
        panel.removeAttribute("aria-hidden");
        panel.inert = false;
      } else {
        panel.setAttribute("aria-hidden", "true");
        panel.inert = true;
      }
    });

    if (title && showcaseTitles[key]) {
      title.textContent = showcaseTitles[key];
    }

    if (focus) tab.focus();
  }

  tabs.forEach((tab) => {
    tab.addEventListener("click", () => selectView(tab));
  });
  attachTablistKeys(tabs, selectView);
}

function announceCopy(message) {
  const status = document.querySelector("[data-copy-status]");
  if (!status) return;
  status.textContent = "";
  window.requestAnimationFrame(() => {
    status.textContent = message;
  });
}

async function copyText(button, value, announcement) {
  if (!button.dataset.copyLabel) {
    button.dataset.copyLabel = button.textContent.trim();
  }

  try {
    await navigator.clipboard.writeText(value);
  } catch {
    const textarea = document.createElement("textarea");
    textarea.value = value;
    textarea.setAttribute("readonly", "");
    textarea.style.position = "fixed";
    textarea.style.opacity = "0";
    document.body.append(textarea);
    textarea.select();
    document.execCommand("copy");
    textarea.remove();
  }

  const pending = copyTimers.get(button);
  if (pending) window.clearTimeout(pending);

  button.textContent = "Copied";
  button.classList.add("is-copied");
  announceCopy(announcement);

  const timer = window.setTimeout(() => {
    button.textContent = button.dataset.copyLabel;
    button.classList.remove("is-copied");
    copyTimers.delete(button);
  }, 1800);
  copyTimers.set(button, timer);
}

function configureCopyButtons() {
  const primary = document.querySelector("[data-copy-command]");
  const command = document.querySelector("[data-install-command]");
  if (primary && command) {
    primary.dataset.copyLabel = primary.textContent.trim();
    primary.addEventListener("click", () => {
      copyText(primary, command.textContent.trim(), "Copied install command to clipboard.");
    });
  }

  document.querySelectorAll("[data-copy-value]").forEach((button) => {
    button.dataset.copyLabel = button.textContent.trim();
    button.addEventListener("click", () => {
      copyText(button, button.dataset.copyValue, "Copied Homebrew command to clipboard.");
    });
  });
}

configureInstaller();
configureShowcase();
configureCopyButtons();
