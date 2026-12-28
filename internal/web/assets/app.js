(() => {
  "use strict";

  const SESSION_STORAGE_KEY = "gopro_yank_session_token";

  const state = {
    token: "",
    data: null,
    filter: "all",
    search: "",
    fsID: "",
    fsParentID: "",
    fsPath: "",
    skipTargetID: "",
    stoppingClient: false,
    sseController: null,
  };

  function initSessionToken() {
    let token = "";
    const hash = window.location.hash || "";
    if (hash.startsWith("#")) {
      const params = new URLSearchParams(hash.slice(1));
      token = params.get("token") || "";
    }
    if (!token && window.location.search) {
      const params = new URLSearchParams(window.location.search);
      token = params.get("token") || "";
    }
    if (token) {
      try {
        window.sessionStorage.setItem(SESSION_STORAGE_KEY, token);
      } catch {
        // Ignore storage restrictions; keep in memory.
      }
      window.history.replaceState(null, "", "/");
    } else {
      try {
        token = window.sessionStorage.getItem(SESSION_STORAGE_KEY) || "";
      } catch {
        token = "";
      }
    }
    state.token = token;
  }

  const el = (id) => document.getElementById(id);

  function humanBytes(value) {
    if (!value || value <= 0) return "0 B";
    if (value < 1024) return `${value} B`;
    let size = value / 1024;
    const units = ["KB", "MB", "GB", "TB", "PB"];
    for (const unit of units) {
      if (size < 1024 || unit === "PB") {
        return `${size.toFixed(1)} ${unit}`;
      }
      size /= 1024;
    }
    return `${size.toFixed(1)} PB`;
  }

  function formatDuration(ms) {
    if (!ms || ms < 1000) return "0s";
    const totalSec = Math.floor(ms / 1000);
    const hrs = Math.floor(totalSec / 3600);
    const mins = Math.floor((totalSec % 3600) / 60);
    const secs = totalSec % 60;
    if (hrs > 0) return `${hrs}h ${mins}m ${secs}s`;
    if (mins > 0) return `${mins}m ${secs}s`;
    return `${secs}s`;
  }

  function makeButton(label, className, onClick, disabled) {
    const button = document.createElement("button");
    button.type = "button";
    button.className = className;
    button.textContent = label;
    button.disabled = Boolean(disabled);
    button.addEventListener("click", onClick);
    return button;
  }

  async function openReport() {
    try {
      const headers = {};
      if (state.token) {
        headers.Authorization = `Bearer ${state.token}`;
      }
      const response = await fetch("/api/report", { headers });
      if (!response.ok) {
        throw new Error(`Could not load report (${response.status})`);
      }
      const html = await response.text();
      const blob = new Blob([html], { type: "text/html; charset=utf-8" });
      const blobURL = URL.createObjectURL(blob);
      const win = window.open(blobURL, "_blank", "noopener");
      if (!win) {
        window.location.href = blobURL;
      }
      window.setTimeout(() => URL.revokeObjectURL(blobURL), 60000);
    } catch (err) {
      showLocalErrorBanner("Could not open archive report", err.message);
    }
  }

  async function apiRequest(method, url, body) {
    const headers = { "X-GoPro-Yank": "1" };
    if (state.token) {
      headers.Authorization = `Bearer ${state.token}`;
    }
    const options = { method, headers };
    if (body !== undefined) {
      headers["Content-Type"] = "application/json";
      options.body = JSON.stringify(body);
    }
    const response = await fetch(url, options);
    let payload = null;
    try {
      payload = await response.json();
    } catch {
      payload = null;
    }
    if (!response.ok) {
      const err = new Error((payload && payload.error) || `Request failed (${response.status})`);
      err.status = response.status;
      throw err;
    }
    return payload;
  }

  function showInlineError(id, message) {
    const node = el(id);
    if (!node) return;
    if (message) {
      node.textContent = message;
      node.hidden = false;
    } else {
      node.textContent = "";
      node.hidden = true;
    }
  }

  function openDialog(id) {
    const dialog = el(id);
    if (dialog && !dialog.open) {
      dialog.showModal();
    }
  }

  function closeDialog(id) {
    const dialog = el(id);
    if (dialog && dialog.open) {
      dialog.close();
    }
  }

  function renderHeader(snap) {
    el("version-badge").textContent = snap.version || "dev";
    el("demo-badge").hidden = !snap.demo;

    const pill = el("header-account-pill");
    const text = el("header-account-text");
    if (snap.connected) {
      pill.setAttribute("data-tone", "good");
      text.textContent = "Connected";
    } else {
      pill.setAttribute("data-tone", "warn");
      text.textContent = "Not connected";
    }
  }

  function renderSetupStrip(snap) {
    const busy = Boolean(snap.task);

    // Account column
    const statusLine = el("account-status-line");
    const subLine = el("account-sub-line");
    const accountActions = el("account-actions");
    accountActions.replaceChildren();

    if (snap.connected) {
      statusLine.textContent = snap.demo ? "Connected (offline demo)" : "Connected on this computer";
      statusLine.className = "setup-headline tone-good";
      subLine.textContent = snap.demo
        ? "Sample library data is active. No network requests are made."
        : "Your login stays on this computer.";
      accountActions.append(
        makeButton("Refresh library", "btn btn-secondary", () => triggerInspect(), busy),
        makeButton("Switch account", "btn btn-ghost", () => openTokenDialog(true), busy),
      );
    } else {
      statusLine.textContent = "Not connected";
      statusLine.className = "setup-headline";
      subLine.textContent = "Sign in on gopro.com or paste a cookie token to read your library.";
      accountActions.append(
        makeButton("Sign in with browser", "btn btn-primary", () => triggerBrowserLogin(), busy),
        makeButton("Paste cookie token", "btn btn-secondary", () => openTokenDialog(false), busy),
      );
    }

    // Archive folder column
    el("archive-root-display").textContent = snap.archive_root || "";
    const freePill = el("disk-free-pill");
    if (snap.free_known) {
      freePill.textContent = `${humanBytes(snap.free_bytes)} free`;
      freePill.hidden = false;
    } else {
      freePill.hidden = true;
    }

    const summaryLine = el("archive-summary-line");
    const arch = snap.archive || {};
    if (arch.exists) {
      const parts = [
        `${arch.archived} archived`,
        humanBytes(arch.bytes),
      ];
      if (arch.manual > 0) {
        parts.push(`${arch.manual} manual`);
      }
      if (arch.blockers > 0) {
        parts.push(`${arch.blockers} ${arch.blockers === 1 ? "needs" : "need"} attention`);
      }
      summaryLine.textContent = parts.join(" · ");
    } else {
      summaryLine.textContent = "No archive in this folder yet.";
    }

    const archiveActions = el("archive-actions");
    archiveActions.replaceChildren();
    archiveActions.append(
      makeButton("Choose folder", "btn btn-secondary", () => openFolderPicker(), busy),
    );
    if (arch.exists) {
      archiveActions.append(
        makeButton("Check files", "btn btn-secondary", () => triggerVerify(false), busy),
      );
      if (arch.has_report) {
        archiveActions.append(makeButton("Open report", "btn btn-secondary", () => openReport(), false));
      }
      archiveActions.append(
        makeButton("Delete local archive", "btn btn-danger-link", () => openDeleteDialog(), busy),
      );
    }
  }

  function renderTask(task) {
    const panel = el("task-panel");
    if (!task) {
      panel.hidden = true;
      return;
    }
    panel.hidden = false;
    el("task-stage").textContent = task.stopping
      ? "Stopping safely..."
      : (task.stage || "Working");

    const stopBtn = el("btn-stop");
    stopBtn.disabled = Boolean(task.stopping);
    stopBtn.textContent = task.stopping ? "Stopping..." : "Stop safely";

    const progress = el("task-progress");
    if (task.total > 0) {
      progress.max = task.total;
      progress.value = Math.min(task.current || 0, task.total);
    } else {
      progress.removeAttribute("value");
    }

    const stats = el("task-stats");
    stats.replaceChildren();
    const parts = [];
    if (task.total > 0) {
      const pct = Math.min(100, Math.round(((task.current || 0) * 100) / task.total));
      parts.push(`${task.current} / ${task.total} (${pct}%)`);
    }
    if (task.transferred_bytes > 0) {
      parts.push(humanBytes(task.transferred_bytes));
    }
    if (task.rate_bytes_per_sec > 0) {
      parts.push(`${humanBytes(Math.round(task.rate_bytes_per_sec))}/s`);
    }
    if (task.elapsed_ms > 0) {
      parts.push(formatDuration(task.elapsed_ms));
    }
    for (const part of parts) {
      const span = document.createElement("span");
      span.textContent = part;
      stats.append(span);
    }

    const recentList = el("task-recent");
    recentList.replaceChildren();
    if (Array.isArray(task.recent) && task.recent.length > 0) {
      recentList.hidden = false;
      for (const item of task.recent) {
        const li = document.createElement("li");
        li.className = "recent-row";

        const left = document.createElement("span");
        left.className = "recent-main";

        const glyph = document.createElement("span");
        if (item.status === "ok") {
          glyph.textContent = "✓";
          glyph.className = "tone-good";
        } else if (item.status === "skip") {
          glyph.textContent = "·";
        } else if (item.status === "canceled") {
          glyph.textContent = "–";
        } else {
          glyph.textContent = "✗";
          glyph.className = "tone-bad";
        }

        const label = document.createElement("span");
        label.textContent = item.media_id || "";
        left.append(glyph, label);

        const right = document.createElement("span");
        right.className = "recent-meta";
        if (item.status === "ok") {
          right.textContent = humanBytes(item.bytes);
        } else if (item.status === "skip") {
          right.textContent = "already archived";
        } else if (item.status === "canceled") {
          right.textContent = "stopped";
        } else {
          right.textContent = item.info || "failed";
        }

        li.append(left, right);
        recentList.append(li);
      }
    } else {
      recentList.hidden = true;
    }
  }

  function renderBanner(banner) {
    const panel = el("banner-panel");
    if (!banner) {
      panel.hidden = true;
      return;
    }
    panel.hidden = false;
    panel.setAttribute("data-tone", banner.tone || "muted");
    el("banner-title").textContent = banner.title || "";
    el("banner-message").textContent = banner.message || "";

    const noteEl = el("banner-note");
    if (banner.note) {
      noteEl.textContent = banner.note;
      noteEl.hidden = false;
    } else {
      noteEl.hidden = true;
    }

    el("banner-report-link").hidden = !banner.has_report;

    const countsEl = el("banner-counts");
    countsEl.replaceChildren();
    if (banner.summary) {
      const s = banner.summary;
      const items = [
        `${s.archived} archived`,
        `${s.files} ${s.files === 1 ? "file" : "files"}`,
        humanBytes(s.bytes),
        `${s.manual} manual export`,
      ];
      if (s.blockers > 0) {
        items.push(`${s.blockers} ${s.blockers === 1 ? "needs" : "need"} attention`);
      }
      if (banner.failures > 0) {
        items.push(`${banner.failures} failed ${banner.failures === 1 ? "download" : "downloads"}`);
      }
      for (const text of items) {
        const span = document.createElement("span");
        span.textContent = text;
        countsEl.append(span);
      }
      countsEl.hidden = false;
    } else {
      countsEl.hidden = true;
    }

    const issueList = el("banner-issues");
    issueList.replaceChildren();
    if (Array.isArray(banner.issues) && banner.issues.length > 0) {
      issueList.hidden = false;
      for (const issue of banner.issues.slice(0, 10)) {
        const li = document.createElement("li");
        const parts = [issue.media_id, issue.kind, issue.path, issue.message].filter(Boolean);
        li.textContent = parts.join(" · ");
        issueList.append(li);
      }
    } else {
      issueList.hidden = true;
    }
  }

  function statusLabel(status) {
    switch (status) {
      case "archived": return "Archived";
      case "ready": return "Ready";
      case "manual": return "Manual export";
      case "repair": return "Needs repair";
      default: return status || "Unknown";
    }
  }

  function renderLibrary(snap) {
    const busy = Boolean(snap.task);
    const inspection = snap.inspection;
    const emptyEl = el("library-empty");
    const loadedEl = el("library-loaded");

    if (!inspection) {
      emptyEl.hidden = false;
      loadedEl.hidden = true;
      const actions = el("library-empty-actions");
      actions.replaceChildren();
      if (snap.connected) {
        el("library-empty-copy").textContent =
          "Inspecting your library downloads nothing and changes no files. Review the plan before starting.";
        actions.append(
          makeButton("Inspect library", "btn btn-primary", () => triggerInspect(), busy),
        );
      } else {
        el("library-empty-copy").textContent =
          "Connect your GoPro account to inspect your library. Nothing downloads until you confirm.";
        actions.append(
          makeButton("Sign in with browser", "btn btn-primary", () => triggerBrowserLogin(), busy),
          makeButton("Paste cookie token", "btn btn-secondary", () => openTokenDialog(false), busy),
        );
      }
      return;
    }

    emptyEl.hidden = true;
    loadedEl.hidden = false;

    const range = inspection.earliest
      ? ` · ${inspection.earliest} to ${inspection.latest}`
      : "";
    el("library-headline").textContent =
      `${inspection.total} originals · ${humanBytes(inspection.total_bytes)}${range}`;

    const typeEntries = Object.entries(inspection.types || {}).sort(
      (a, b) => (b[1] - a[1]) || a[0].localeCompare(b[0]),
    );
    el("library-types").textContent = typeEntries.map(([kind, count]) => `${count} ${kind}`).join(" · ");

    const primaryBtn = el("btn-primary-archive");
    primaryBtn.disabled = busy;
    if (inspection.remaining > 0) {
      const noun = inspection.remaining === 1 ? "original" : "originals";
      primaryBtn.textContent = `Archive ${inspection.remaining} ${noun} (${humanBytes(inspection.remaining_bytes)})`;
      primaryBtn.className = "btn btn-primary";
    } else if (snap.archive && snap.archive.exists) {
      primaryBtn.textContent = "Up to date — check archive";
      primaryBtn.className = "btn btn-secondary";
    } else {
      primaryBtn.textContent = "Archive library";
      primaryBtn.className = "btn btn-primary";
    }

    el("metric-archived").textContent = String(inspection.archived);
    el("metric-archived-sub").textContent = humanBytes(inspection.archived_bytes);
    el("metric-remaining").textContent = String(inspection.remaining);
    el("metric-remaining-sub").textContent = humanBytes(inspection.remaining_bytes);
    el("metric-manual").textContent = String(inspection.manual);

    const spaceVal = el("metric-space");
    const spaceSub = el("metric-space-sub");
    if (snap.free_known) {
      spaceVal.textContent = humanBytes(snap.free_bytes);
      if (inspection.remaining_bytes > 0 && snap.free_bytes < inspection.remaining_bytes) {
        spaceVal.className = "metric-val tone-bad";
        spaceSub.textContent = "Not enough free space";
      } else {
        spaceVal.className = "metric-val";
        spaceSub.textContent = "Available on destination volume";
      }
    } else {
      spaceVal.textContent = "Unknown";
      spaceVal.className = "metric-val";
      spaceSub.textContent = "Could not inspect free space";
    }

    const items = Array.isArray(inspection.items) ? inspection.items : [];
    const counts = { all: items.length, ready: 0, archived: 0, manual: 0, repair: 0 };
    for (const item of items) {
      if (counts[item.status] !== undefined) {
        counts[item.status]++;
      }
    }

    const tabsEl = el("filter-tabs");
    tabsEl.replaceChildren();
    const tabDefs = [
      ["all", "All"],
      ["ready", "Ready"],
      ["archived", "Archived"],
      ["manual", "Manual export"],
      ["repair", "Needs repair"],
    ];
    for (const [key, label] of tabDefs) {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.role = "tab";
      btn.className = "tab-btn";
      btn.setAttribute("aria-selected", String(state.filter === key));

      const nameSpan = document.createElement("span");
      nameSpan.textContent = label;
      const countSpan = document.createElement("span");
      countSpan.className = "tab-count";
      countSpan.textContent = String(counts[key]);

      btn.append(nameSpan, countSpan);
      btn.addEventListener("click", () => {
        state.filter = key;
        renderLibrary(state.data);
      });
      tabsEl.append(btn);
    }

    const needle = state.search.trim().toLowerCase();
    const filtered = items.filter((item) => {
      if (state.filter !== "all" && item.status !== state.filter) {
        return false;
      }
      if (!needle) return true;
      return (
        (item.filename || "").toLowerCase().includes(needle) ||
        (item.id || "").toLowerCase().includes(needle) ||
        (item.captured_date || "").toLowerCase().includes(needle) ||
        (item.media_type || "").toLowerCase().includes(needle)
      );
    });

    const tbody = el("library-tbody");
    tbody.replaceChildren();
    const canSkip = Boolean(snap.demo || (snap.archive && snap.archive.exists));

    for (const item of filtered) {
      const tr = document.createElement("tr");

      const tdDate = document.createElement("td");
      tdDate.className = "col-date mono cell-date";
      tdDate.textContent = item.captured_date || "—";

      const tdFile = document.createElement("td");
      tdFile.className = "cell-file";
      const nameSpan = document.createElement("span");
      nameSpan.className = "file-name";
      nameSpan.textContent = item.filename || item.id;
      const idSpan = document.createElement("span");
      idSpan.className = "file-id";
      idSpan.textContent = item.id;
      tdFile.append(nameSpan, idSpan);

      const tdType = document.createElement("td");
      tdType.className = "cell-type";
      tdType.textContent = item.media_type || "Other";

      const tdSize = document.createElement("td");
      tdSize.className = "col-num mono cell-size";
      tdSize.textContent = humanBytes(item.file_size);

      const tdStatus = document.createElement("td");
      tdStatus.className = "cell-status";
      const wrap = document.createElement("div");
      wrap.className = "status-wrap";
      const badge = document.createElement("span");
      badge.className = `status-badge status-${item.status || "ready"}`;
      badge.textContent = statusLabel(item.status);
      wrap.append(badge);
      if (item.reason) {
        const reason = document.createElement("span");
        reason.className = "status-reason";
        reason.textContent = item.reason;
        wrap.append(reason);
      }
      tdStatus.append(wrap);

      const tdAction = document.createElement("td");
      tdAction.className = "col-action cell-action";
      if (canSkip && (item.status === "ready" || item.status === "repair")) {
        tdAction.append(
          makeButton("Skip", "btn btn-ghost", () => openSkipDialog(item), busy),
        );
      } else {
        tdAction.classList.add("cell-action-empty");
        const dash = document.createElement("span");
        dash.className = "setup-meta";
        dash.textContent = "—";
        tdAction.append(dash);
      }

      tr.append(tdDate, tdFile, tdType, tdSize, tdStatus, tdAction);
      tbody.append(tr);
    }

    el("library-no-matches").hidden = filtered.length > 0;

    const footnote = el("library-footnote");
    if (inspection.total > items.length) {
      footnote.textContent = snap.demo
        ? `Showing ${items.length} sample items of ${inspection.total} in offline demo.`
        : `Showing ${items.length} of ${inspection.total} items.`;
      footnote.hidden = false;
    } else {
      footnote.hidden = true;
    }
  }

  function applyState(snap) {
    state.data = snap;
    el("auth-error-view").hidden = true;
    if (!state.stoppingClient) {
      el("workspace-view").hidden = false;
      el("stopped-view").hidden = true;
    }
    renderHeader(snap);
    renderSetupStrip(snap);
    renderTask(snap.task);
    renderBanner(snap.banner);
    renderLibrary(snap);
    el("app-root").hidden = false;
  }

  function applyProgress(task) {
    if (!state.data) return;
    state.data.task = task;
    renderTask(task);
  }

  function showLocalErrorBanner(title, message) {
    if (!state.data) return;
    state.data.banner = { kind: "error", tone: "bad", title, message };
    renderBanner(state.data.banner);
  }

  async function triggerBrowserLogin() {
    try {
      const snap = await apiRequest("POST", "/api/login/browser");
      applyState(snap);
    } catch (err) {
      showLocalErrorBanner("Could not start sign-in", err.message);
    }
  }

  async function triggerInspect() {
    try {
      const snap = await apiRequest("POST", "/api/inspect");
      applyState(snap);
    } catch (err) {
      showLocalErrorBanner("Could not inspect library", err.message);
    }
  }

  async function triggerVerify(source) {
    try {
      const snap = await apiRequest("POST", "/api/verify", { source: Boolean(source) });
      applyState(snap);
    } catch (err) {
      showLocalErrorBanner("Could not verify archive", err.message);
    }
  }

  async function triggerStop() {
    try {
      const snap = await apiRequest("POST", "/api/stop");
      applyState(snap);
    } catch (err) {
      showLocalErrorBanner("Could not stop task", err.message);
    }
  }

  async function triggerDismissBanner() {
    try {
      const snap = await apiRequest("POST", "/api/dismiss");
      applyState(snap);
    } catch {
      if (state.data) {
        state.data.banner = null;
        renderBanner(null);
      }
    }
  }

  async function triggerQuit() {
    state.stoppingClient = true;
    if (state.sseController) {
      state.sseController.abort();
      state.sseController = null;
    }
    try {
      await apiRequest("POST", "/api/quit");
    } catch {
      // Server may close the socket right after responding.
    }
    el("workspace-view").hidden = true;
    el("stopped-view").hidden = false;
    el("btn-quit").disabled = true;
    const pill = el("header-account-pill");
    if (pill) {
      pill.textContent = "Stopped";
      pill.setAttribute("data-tone", "muted");
    }
  }

  // Folder picker modal
  async function loadFolderListing(dirID) {
    showInlineError("fs-error", "");
    const query = dirID ? `?id=${encodeURIComponent(dirID)}` : "";
    const listing = await apiRequest("GET", `/api/fs${query}`);
    renderFolderListing(listing);
  }

  function renderFolderListing(listing) {
    state.fsID = listing.id || "";
    state.fsParentID = listing.parent_id || "";
    state.fsPath = listing.path || "";

    el("fs-current-path").textContent = state.fsPath;
    el("btn-fs-up").disabled = !state.fsParentID;

    const freeEl = el("fs-free-space");
    if (listing.free_known) {
      freeEl.textContent = `${humanBytes(listing.free_bytes)} free`;
      freeEl.hidden = false;
    } else {
      freeEl.hidden = true;
    }

    const volEl = el("fs-volumes");
    volEl.replaceChildren();
    for (const vol of listing.volumes || []) {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "volume-btn";
      const nameSpan = document.createElement("span");
      nameSpan.textContent = vol.name;
      btn.append(nameSpan);
      if (vol.free_known) {
        const freeSpan = document.createElement("span");
        freeSpan.className = "volume-free";
        freeSpan.textContent = humanBytes(vol.free_bytes);
        btn.append(freeSpan);
      }
      btn.addEventListener("click", () => {
        loadFolderListing(vol.id).catch((err) => showInlineError("fs-error", err.message));
      });
      volEl.append(btn);
    }

    const dirsEl = el("fs-dirs");
    dirsEl.replaceChildren();
    const dirs = listing.dirs || [];
    el("fs-empty-note").hidden = dirs.length > 0;
    dirsEl.hidden = dirs.length === 0;

    for (const dir of dirs) {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "dir-row";

      const name = document.createElement("span");
      name.textContent = dir.name;
      btn.append(name);

      if (dir.has_archive) {
        const badge = document.createElement("span");
        badge.className = "status-badge status-archived";
        badge.textContent = "Archive";
        btn.append(badge);
      }

      btn.addEventListener("click", () => {
        loadFolderListing(dir.id).catch((err) => showInlineError("fs-error", err.message));
      });
      dirsEl.append(btn);
    }
  }

  async function openFolderPicker() {
    el("input-mkdir").value = "";
    showInlineError("fs-error", "");
    openDialog("dialog-folder");
    try {
      await loadFolderListing("");
    } catch (err) {
      showInlineError("fs-error", err.message);
    }
  }

  // Archive confirm modal
  function openArchiveConfirm() {
    const snap = state.data;
    if (!snap || !snap.inspection) return;
    if (snap.inspection.remaining === 0 && snap.archive && snap.archive.exists) {
      triggerVerify(false);
      return;
    }

    el("confirm-count").textContent = String(snap.inspection.remaining);
    el("confirm-size").textContent = humanBytes(snap.inspection.remaining_bytes);
    el("confirm-space").textContent = snap.free_known ? humanBytes(snap.free_bytes) : "Unknown";
    el("confirm-folder").textContent = snap.archive_root || "";

    const warnEl = el("confirm-space-warning");
    if (snap.free_known && snap.inspection.remaining_bytes > snap.free_bytes) {
      warnEl.textContent = `Available space (${humanBytes(snap.free_bytes)}) is smaller than the download plan (${humanBytes(snap.inspection.remaining_bytes)}). Choose a larger drive before starting.`;
      warnEl.hidden = false;
    } else {
      warnEl.hidden = true;
    }
    showInlineError("archive-dialog-error", "");
    openDialog("dialog-archive");
  }

  // Token / Switch account modal
  function openTokenDialog(showBrowserChoice) {
    el("token-browser-option").hidden = !showBrowserChoice;
    el("dialog-token-title").textContent = showBrowserChoice ? "Switch GoPro account" : "Paste cookie token";
    const input = el("input-token");
    input.value = "";
    showInlineError("token-error", "");
    openDialog("dialog-token");
    input.focus();
  }

  // Skip modal
  function openSkipDialog(item) {
    state.skipTargetID = item.id;
    el("skip-item-label").textContent = `${item.filename || item.id} (${item.id})`;
    const input = el("input-skip-reason");
    input.value = item.reason || "Will export manually from GoPro";
    showInlineError("skip-error", "");
    openDialog("dialog-skip");
    input.focus();
    input.select();
  }

  // Delete modal
  function openDeleteDialog() {
    const snap = state.data;
    if (!snap || !snap.archive || !snap.archive.exists) return;
    el("delete-folder").textContent = snap.archive_root || "";
    el("delete-originals").textContent = String(snap.archive.archived);
    el("delete-files").textContent = String(snap.archive.files);
    el("delete-bytes").textContent = humanBytes(snap.archive.bytes);
    const input = el("input-delete-confirm");
    input.value = "";
    el("btn-confirm-delete").disabled = true;
    showInlineError("delete-error", "");
    openDialog("dialog-delete");
    input.focus();
  }

  function handleSSEBlock(block) {
    let eventName = "message";
    const dataLines = [];
    for (const rawLine of block.split(/\r?\n/)) {
      if (!rawLine || rawLine.startsWith(":")) continue;
      if (rawLine.startsWith("event:")) {
        eventName = rawLine.slice(6).trim();
      } else if (rawLine.startsWith("data:")) {
        dataLines.push(rawLine.slice(5).trimStart());
      }
    }
    if (dataLines.length === 0) return;
    try {
      const payload = JSON.parse(dataLines.join("\n"));
      if (eventName === "state") applyState(payload);
      else if (eventName === "progress") applyProgress(payload);
    } catch {
      // Ignore malformed event.
    }
  }

  async function connectEvents() {
    if (state.stoppingClient || !state.token) return;
    if (state.sseController) {
      state.sseController.abort();
    }
    const controller = new AbortController();
    state.sseController = controller;
    try {
      const response = await fetch("/api/events", {
        headers: {
          Authorization: `Bearer ${state.token}`,
          Accept: "text/event-stream",
        },
        signal: controller.signal,
      });
      if (!response.ok || !response.body) return;
      const reader = response.body.getReader();
      const decoder = new TextDecoder();
      let buffer = "";
      while (!state.stoppingClient) {
        const { value, done } = await reader.read();
        if (done) break;
        buffer += decoder.decode(value, { stream: true });
        let sep;
        while ((sep = buffer.indexOf("\n\n")) !== -1) {
          const block = buffer.slice(0, sep);
          buffer = buffer.slice(sep + 2);
          handleSSEBlock(block);
        }
      }
    } catch {
      // Aborted on Quit or transient disconnect.
    }
    if (!state.stoppingClient && state.sseController === controller) {
      window.setTimeout(() => {
        if (!state.stoppingClient) connectEvents();
      }, 1000);
    }
  }

  function bindEvents() {
    el("btn-quit").addEventListener("click", triggerQuit);
    el("btn-stop").addEventListener("click", triggerStop);
    el("btn-dismiss-banner").addEventListener("click", triggerDismissBanner);
    el("banner-report-link").addEventListener("click", openReport);
    el("btn-primary-archive").addEventListener("click", openArchiveConfirm);

    el("library-search").addEventListener("input", (event) => {
      state.search = event.target.value;
      if (state.data) renderLibrary(state.data);
    });

    el("btn-clear-filters").addEventListener("click", () => {
      state.filter = "all";
      state.search = "";
      el("library-search").value = "";
      if (state.data) renderLibrary(state.data);
    });

    for (const btn of document.querySelectorAll("[data-close]")) {
      btn.addEventListener("click", () => closeDialog(btn.getAttribute("data-close")));
    }

    // Folder dialog actions
    el("btn-fs-up").addEventListener("click", () => {
      if (!state.fsParentID) return;
      loadFolderListing(state.fsParentID).catch((err) => showInlineError("fs-error", err.message));
    });

    el("form-mkdir").addEventListener("submit", async (event) => {
      event.preventDefault();
      const name = el("input-mkdir").value;
      showInlineError("fs-error", "");
      try {
        const res = await apiRequest("POST", "/api/fs/mkdir", {
          parent_id: state.fsID,
          name,
        });
        el("input-mkdir").value = "";
        if (res && res.listing) {
          renderFolderListing(res.listing);
        }
      } catch (err) {
        showInlineError("fs-error", err.message);
      }
    });

    el("btn-use-folder").addEventListener("click", async () => {
      if (!state.fsID) return;
      showInlineError("fs-error", "");
      try {
        const snap = await apiRequest("POST", "/api/folder", { id: state.fsID });
        closeDialog("dialog-folder");
        applyState(snap);
      } catch (err) {
        showInlineError("fs-error", err.message);
      }
    });

    // Archive confirm dialog actions
    el("btn-archive-change-folder").addEventListener("click", () => {
      closeDialog("dialog-archive");
      openFolderPicker();
    });

    el("btn-confirm-archive").addEventListener("click", async () => {
      showInlineError("archive-dialog-error", "");
      try {
        const snap = await apiRequest("POST", "/api/archive", { confirmed: true });
        closeDialog("dialog-archive");
        applyState(snap);
      } catch (err) {
        showInlineError("archive-dialog-error", err.message);
      }
    });

    // Token dialog actions
    el("btn-dialog-browser-login").addEventListener("click", () => {
      closeDialog("dialog-token");
      triggerBrowserLogin();
    });

    el("form-token").addEventListener("submit", async (event) => {
      event.preventDefault();
      const token = el("input-token").value;
      showInlineError("token-error", "");
      const submitBtn = el("btn-submit-token");
      submitBtn.disabled = true;
      try {
        const snap = await apiRequest("POST", "/api/login/token", { token });
        el("input-token").value = "";
        closeDialog("dialog-token");
        applyState(snap);
      } catch (err) {
        showInlineError("token-error", err.message);
      } finally {
        submitBtn.disabled = false;
      }
    });

    // Skip dialog actions
    el("form-skip").addEventListener("submit", async (event) => {
      event.preventDefault();
      const reason = el("input-skip-reason").value;
      showInlineError("skip-error", "");
      try {
        const snap = await apiRequest("POST", "/api/skip", {
          id: state.skipTargetID,
          reason,
        });
        closeDialog("dialog-skip");
        applyState(snap);
      } catch (err) {
        showInlineError("skip-error", err.message);
      }
    });

    // Delete dialog actions
    el("input-delete-confirm").addEventListener("input", (event) => {
      el("btn-confirm-delete").disabled = event.target.value !== "DELETE";
    });

    el("form-delete").addEventListener("submit", async (event) => {
      event.preventDefault();
      if (!state.data) return;
      showInlineError("delete-error", "");
      const confirmBtn = el("btn-confirm-delete");
      confirmBtn.disabled = true;
      try {
        const snap = await apiRequest("POST", "/api/delete", {
          confirm: el("input-delete-confirm").value,
          root: state.data.archive_root,
        });
        closeDialog("dialog-delete");
        applyState(snap);
      } catch (err) {
        showInlineError("delete-error", err.message);
        confirmBtn.disabled = el("input-delete-confirm").value !== "DELETE";
      }
    });
  }

  async function boot() {
    initSessionToken();
    bindEvents();
    try {
      const snap = await apiRequest("GET", "/api/state");
      applyState(snap);
      connectEvents();
    } catch (err) {
      el("workspace-view").hidden = true;
      el("stopped-view").hidden = true;
      el("auth-error-view").hidden = false;
      el("app-root").hidden = false;
      if (err && err.status !== 401) {
        el("auth-error-view").querySelector(".empty-title").textContent = "Could not connect to GoPro Yank.";
        el("auth-error-view").querySelector(".empty-copy").textContent = err.message;
      }
    }
  }

  boot();
})();
