"use strict";
const $ = (id) => document.getElementById(id);
const art = {
  history: "M3 11a9 9 0 1 1 2 7M3 5v6h6M12 7v5l3 2",
  accounts:
    "M3 20v-2a5 5 0 0 1 5-5h3a5 5 0 0 1 5 5v2M14 7a4 4 0 1 1-8 0 4 4 0 0 1 8 0M17 4q6 3 0 6M18 14q4 1 3 6",
  plans: "M4 5h16v16H4zM8 3v4M16 3v4M4 10h16M8 15h3M8 18h6",
  storage: "M3 5a9 3 0 1 0 18 0 9 3 0 1 0-18 0v7a9 3 0 0 0 18 0V5M3 12v7a9 3 0 0 0 18 0v-7",
  vault: "M4 4h16v16H4zM7 12a5 5 0 1 0 10 0 5 5 0 1 0-10 0M12 9v6m-3-3h6",
  activity: "M2 12h5l3-9 4 18 3-9h5",
  hooks:
    "M9 5H6a3 3 0 0 0-3 3v1a3 3 0 0 0 3 3h12a3 3 0 1 1 0 6h-3M9 5a2 2 0 1 0 4 0 2 2 0 1 0-4 0M11 18a2 2 0 1 0 4 0 2 2 0 1 0-4 0",
  queue: "M4 5h16M4 11h10M4 17h7M17 14l5 4-5 4z",
  policy: "M4 6h8m4 0h4M4 18h4m4 0h8M14 4v4M10 16v4M4 12h3m4 0h9M9 10v4",
  lock: "M5 10h14v11H5zM8 10V7a4 4 0 0 1 8 0v3M12 14v3",
  plus: "M12 5v14M5 12h14",
  folder: "M3 5h7l2 3h9v12H3z",
  box: "M3 8l9-5 9 5v8l-9 5-9-5zM3 8l9 5 9-5M12 13v8M7.5 5.5l9 5",
  server: "M4 4h16v7H4zM4 13h16v7H4zM7.5 7.5h.01M7.5 16.5h.01M11 7.5h6M11 16.5h6",
  bucket: "M4 6a8 3 0 0 0 16 0 8 3 0 0 0-16 0l2 13a6 2 0 0 0 12 0l2-13M5 12q7 4 14 0",
  file: "M6 3h8l4 4v14H6zM14 3v5h4",
  arrow: "M5 12h14m-6-6 6 6-6 6",
  check: "M4 12l5 5L20 6",
  forward: "M3 6h13v6M3 6v12h7M3 7l6.5 5L16 7M12 17h10m-4-4 4 4-4 4",
  mail: "M3 5h18v14H3zM3 6l9 7 9-7",
  dns: "M3 12a9 9 0 1 1 18 0 9 9 0 1 1-18 0M3 12h18M12 3q-8 9 0 18 8-9 0-18",
  cron: "M3 12a9 9 0 1 1 18 0 9 9 0 1 1-18 0M12 7v5l4 2",
  ftp: "M3 7h17m-4-4 4 4-4 4M21 17H4l4 4m-4-4 4-4",
  database: "M4 6a8 3 0 0 0 16 0 8 3 0 0 0-16 0v12a8 3 0 0 0 16 0V6M4 12a8 3 0 0 0 16 0",
  down: "M12 3v12m-5-5 5 5 5-5M4 16v4h16v-4",
};
function icon(key) {
  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("aria-hidden", "true");
  const p = document.createElementNS(svg.namespaceURI, "path");
  p.setAttribute("d", art[key]);
  svg.append(p);
  return svg;
}
function el(tag, cls, ...children) {
  const item = document.createElement(tag);
  item.className = cls;
  item.append(...children);
  return item;
}
const div = (cls, ...kids) => el("div", cls, ...kids);
function btn(label, run, cls = "", symbol = "") {
  const b = el("button", cls, label);
  b.type = "button";
  if (symbol) b.prepend(icon(symbol));
  b.onclick = async () => {
    b.disabled = true;
    try {
      await run();
    } catch (e) {
      report(e);
    } finally {
      b.disabled = false;
    }
  };
  return b;
}
const when = (t) =>
  !t || t.startsWith("0001")
    ? "Never"
    : new Date(t).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });
function bytes(n) {
  let i = 0;
  while (n >= 1024 && i < 5) {
    n /= 1024;
    i++;
  }
  return (
    n.toLocaleString(undefined, { maximumFractionDigits: 1 }) +
    " " +
    ["B", "KiB", "MiB", "GiB", "TiB", "PiB"][i]
  );
}
const labels = {
  restoreMissing: "Create missing account",
  compact: "Reclaim storage",
  sync: "Sync copies",
  index: "Refresh catalogue",
  check: "Integrity check",
  backup: "On-demand backup",
  scheduled: "Scheduled backup",
  clone: "Clone account",
  copy: "Restore a copy",
  previewFiles: "Preview file restore",
  applyFiles: "Restore to original location",
  undoFiles: "Undo file restore",
  download: "Prepare download",
  downloadArchive: "Prepare archive",
  downloadDatabase: "Download database dump",
  restoreDatabase: "Restore database copy",
  restoreDatabaseInPlace: "Replace database",
  undoDatabase: "Undo database replacement",
  restoreDBUser: "Restore database user",
  undoDBUser: "Undo database permissions",
  prepareMail: "Read mailbox backup",
  restoreMail: "Recover messages",
  restoreForwarders: "Restore email forwarders",
  undoForwarders: "Undo forwarding changes",
  restoreMailRules: "Restore mail rules",
  undoMailRules: "Undo mail rule changes",
  restoreDNS: "Restore DNS records",
  undoDNS: "Undo DNS restore",
  restoreCron: "Restore cron jobs",
  undoCron: "Undo cron restore",
  restoreSSL: "Install SSL certificate",
  undoSSL: "Undo SSL restore",
  restoreMailbox: "Restore mailbox settings",
  undoMailbox: "Undo quota change",
  restoreFTP: "Restore FTP account",
  undoFTP: "Undo FTP settings",
};
const jobTitle = (j) => (j.PrepareSwap ? "Prepare database replacement" : j.PlanName || labels[j.Action]);
const tabs = {
  accounts: "Accounts",
  history: "Recovery points",
  plans: "Backup jobs",
  activity: "Activity",
  queue: "Queue",
  storage: "Storage",
  policy: "Settings",
  vault: "Recovery vault",
};
let sessionToken = "",
  sessionTimer;
let accounts = [],
  active,
  state,
  tab = "",
  timer,
  revision = 0,
  browseID = 0;
const isAdmin = () => active?.Role === "Administrator";
const inProgress = (j) => ["Running", "Queued", "Retrying"].includes(j.State);
const working = () =>
  state?.Jobs?.find(
    (j) =>
      j.State === "Running" || j.Hooks?.some((run) => run.Status === "Running" || run.Status === "Waiting"),
  ) || state?.Jobs?.find(inProgress);
const setupTabs = ["accounts", "plans", "storage"];
const adminTabs = ["policy", "plans", "vault", "queue", "storage"];
async function api(Action, data = {}, Account = active?.Name) {
  const response = await fetch(location.pathname, {
    method: "POST",
    headers: { "Content-Type": "application/json", "X-TheBackup": "1" },
    body: JSON.stringify({ Action, Account, ...data, Session: sessionToken || undefined }),
  });
  if (response.status === 428) {
    const required = await response.json();
    if (required.Security) {
      requestFactor(required.Security);
      const error = new Error("Verification required.");
      error.locked = true;
      throw error;
    }
    if (required.Privacy) {
      const error = new Error("Review the current user notices to continue.");
      error.privacy = required.Privacy;
      throw error;
    }
    const error = new Error("Review all restore conditions before continuing.");
    error.review = required;
    throw error;
  }
  if (!response.ok) {
    // The service answers in plain text. Anything else is a page from cPanel.
    const plain = response.headers.get("Content-Type")?.startsWith("text/plain");
    const error = new Error(
      plain
        ? (await response.text()).trim()
        : "Request failed (" + response.status + "). Refresh the page to try again.",
    );
    error.status = response.status;
    throw error;
  }
  return response.json();
}
function notice(text = "", bad = false) {
  $("notice").className = bad ? "bad" : "";
  $("notice").replaceChildren(text);
}
function clearAccount(err) {
  clearTimeout(timer);
  revision++;
  // Never leave a previous account or modal visible behind an access prompt.
  browseID++;
  accounts = [];
  active = undefined;
  state = {};
  tab = filterName = "";
  filterState = "all";
  selected.clear();
  $("dialog").close();
  for (const id of ["body", "view", "nav", "security", "role", "account"]) $(id).replaceChildren();
  $("account").hidden = true;
  document.title = "Access denied · TheBackup";
  if (err) err.message = "Account access is no longer available. Refresh to check your permissions.";
}
function report(err) {
  if (err.locked) return;
  if (err.privacy) return requestNotices(err.privacy);
  if (active?.Role === "Reseller" && [401, 403].includes(err.status)) clearAccount(err);
  $("view").inert = false;
  $("nav").inert = false;
  if (active) $("account").value = active.Name;
  if ($("dialog").open) $("dialog").close();
  $("view").setAttribute("aria-busy", "false");
  notice(err.message || "Unable to reach the backup service.", true);
  $("notice").append(
    btn(
      "Refresh",
      () => {
        notice();
        return load();
      },
      "link",
    ),
  );
}
// Come back to the same page and account after a refresh. This lasts for the
// browser tab. The service still decides what the user may open.
const viewKey = "thebackup.view";
function lastView() {
  try {
    const { tab: page, account } = JSON.parse(sessionStorage.getItem(viewKey)) || {};
    return { tab: Object.hasOwn(tabs, page) ? page : "", account };
  } catch {
    return {};
  }
}
function rememberView() {
  try {
    sessionStorage.setItem(viewKey, JSON.stringify({ tab, account: active?.Name }));
  } catch {
    // Storage can be blocked. The page then opens at its usual start.
  }
}
async function load(name = active?.Name ?? lastView().account, next = tab || lastView().tab) {
  clearTimeout(timer);
  const seq = ++revision;
  if (active && name !== active.Name) {
    $("view").inert = true;
    $("nav").inert = true;
  }
  $("view").setAttribute("aria-busy", "true");
  let list, chosen, detail, secure;
  try {
    const summary = await api("list");
    secure = summary.SecurityEnabled;
    list = summary.Accounts || [];
    if (seq !== revision) return;
    chosen = list.find((a) => a.Name === name) || list[0];
    if (chosen) chosen.PrivacyEnabled = summary.PrivacyEnabled;
    detail = chosen ? await api("status", {}, chosen.Name) : null;
  } catch (error) {
    if (seq !== revision) return;
    if (error.status === 403 || error.status === 401) {
      clearAccount(error);
    }
    throw error;
  }
  if (seq !== revision) return;
  accounts = list;
  state = detail?.State || { Recovery: detail?.Recovery };
  if (chosen) chosen.HoldApproval = detail?.HoldApproval;
  if (chosen) chosen.Rights = detail?.Rights;
  if (chosen) chosen.Held = !!detail?.Recovery;
  active = chosen;
  $("view").inert = false;
  $("nav").inert = false;
  tab = next || (accounts.length > 1 ? "accounts" : "history");
  if ((active?.Held || active?.Changed) && !["accounts", "vault", "queue", "storage"].includes(tab))
    tab = "history";
  if (!active && !setupTabs.includes(tab)) tab = "accounts";
  if (active && adminTabs.includes(tab) && !isAdmin()) tab = "history";
  $("account").hidden = !active;
  $("account").replaceChildren(...list.map((a) => new Option(a.Name, a.Name, false, a === chosen)));
  $("role").textContent = (active?.Pilot ? "Restricted pilot · " : "") + (active?.Role || "Administrator");
  if (active?.Pilot) $("security").replaceChildren();
  else securityControls(secure);
  render();
}
$("account").onchange = () => {
  notice();
  load($("account").value, tab === "storage" ? "storage" : "history").catch(report);
};
function render() {
  clearTimeout(timer);
  rememberView();
  $("view").setAttribute("aria-busy", "false");
  $("nav").replaceChildren();
  for (const [key, title] of Object.entries(tabs)) {
    if (active?.Pilot && !["history", "activity", "queue", "policy", "storage"].includes(key)) continue;
    if (!active && !setupTabs.includes(key)) continue;
    if (active && adminTabs.includes(key) && !isAdmin()) continue;
    if (
      (active?.Held || active?.Changed) &&
      !["accounts", "history", "vault", "queue", "storage"].includes(key)
    )
      continue;
    if (key === "accounts" && active && accounts.length < 2 && !isAdmin()) continue;
    const b = btn(
      active?.Held && key === "history"
        ? "Recovery review"
        : active?.Changed && key === "history"
          ? "Account histories"
          : title,
      () => {
        notice();
        if (tab === "queue" && key !== tab) return load(active.Name, key);
        tab = key;
        render();
      },
      "",
      key,
    );
    if (tab === key) b.setAttribute("aria-current", "page");
    $("nav").append(b);
  }
  document.title =
    (active?.Held && tab === "history" ? "Recovery review" : tabs[tab] || "Accounts") + " · TheBackup";
  $("view").replaceChildren();
  if (tab === "storage") {
    storageView().catch(report);
    return;
  }
  if (!active && tab === "plans") return sharedPlanList();
  if (!active) {
    $("view").append(
      div(
        "panel empty setup",
        icon("accounts"),
        el("h1", "", "Enrol your first account"),
        el(
          "p",
          "",
          "Choose a cPanel account or create a shared job to enrol matching accounts on its first run. Each account gets a separate encrypted repository.",
        ),
        div(
          "actions",
          btn("Enrol account", enrol, "primary", "plus"),
          btn(
            "New shared job",
            () => {
              tab = "plans";
              render();
              return newSharedJob();
            },
            "",
            "plans",
          ),
        ),
      ),
      el("h2", "subhead", "Server settings"),
      div("setup-settings", resellerButton(), noticesButton(), restoreConditionsButton(), hookButton()),
    );
    return;
  }
  if (tab === "vault") {
    vaultView().catch(report);
    return;
  }
  if (tab === "queue") {
    queueView().catch(report);
    return;
  }
  if (active.Held && tab !== "accounts") {
    recoveryReview(state.Recovery);
    return;
  }
  if (isAdmin() && active.Changed && tab === "history") {
    accountHistories().catch(report);
    return;
  }
  if (isAdmin() && state.ExpiryHold && tab !== "accounts") $("view").append(expiryNotice());
  ({ history: points, activity: jobs, accounts: overview, plans: planList, policy: settings })[tab]();
  if (
    (working() && tab !== "policy" && tab !== "plans") ||
    (tab === "accounts" && accounts.some((a) => a.Active))
  ) {
    renderLater();
  }
}
function renderLater() {
  timer = setTimeout(() => {
    if ($("dialog").open || $("view").contains(document.activeElement)) renderLater();
    else load().catch(report);
  }, 4000);
}
function head(title, subtitle, ...actions) {
  $("view").append(
    div("head", div("", el("h1", "", title), el("p", "", subtitle)), div("actions", ...actions)),
  );
}
function empty(title, text) {
  $("view").append(div("empty panel", icon("history"), el("h2", "", title), el("p", "", text)));
}
function metric(label, value, symbol) {
  return div("", div("meta", icon(symbol), label), div("metric", value));
}
// List what this backup can restore. Skip the list when only files apply.
function restoreButton(p, liveAccount) {
  const can = (flag) => isAdmin() || state[flag];
  const choices = [];
  const add = (allowed, title, note, symbol, run) => {
    if (allowed) choices.push({ title, note, symbol, run });
  };
  add(canRecoverHome(p, "homedir") && pointFiles(p), "Files", "The home folder and websites", "folder", () =>
    confirmTask("copy", { ID: p.ID, Path: "homedir" }, p),
  );
  if (liveAccount) {
    add(pointPart(p, "mail") && can("MailRecovery"), "Email", "Messages in each mailbox", "mail", () => mailboxes(p));
    add(p.MailboxIndex && can("MailboxRecovery"), "Mailbox settings", "Addresses, passwords and quotas", "accounts", () =>
      mailboxSettings(p),
    );
    add(p.ForwardIndex && (can("ForwardRecovery") || can("DomainForwardRecovery")), "Forwarders", "Address and domain forwarding", "forward", () =>
      forwardReview(p),
    );
    choices.push(...mailRuleChoice(p));
    add(pointPart(p, "mysql") && can("DatabaseRecovery"), "MySQL databases", "Tables and data", "database", () =>
      databases(p, "mysql"),
    );
    add(p.MySQLUserIndex && can("MySQLUsers"), "MySQL users", "Logins and privileges", "accounts", () =>
      databaseUsers(p, "mysql"),
    );
    add(pointPart(p, "postgres") && can("PostgresRecovery"), "PostgreSQL databases", "Tables and data", "database", () =>
      databases(p, "postgres"),
    );
    add(p.PostgresUserIndex && can("PostgresUsers"), "PostgreSQL users", "Logins and privileges", "accounts", () =>
      databaseUsers(p, "postgres"),
    );
    add(pointPart(p, "dns") && can("DNSRecovery"), "DNS", "Zone records", "dns", () => dnsZones(p));
    add(pointPart(p, "ssl") && can("SSLRecovery"), "SSL", "Website certificates", "lock", () => sslReview(p));
    add(pointPart(p, "cron") && can("CronRecovery"), "Cron jobs", "Scheduled commands", "cron", () => cronReview(p));
    add(p.FTPIndex && can("FTPRecovery"), "FTP accounts", "Logins and folders", "ftp", () => ftpReview(p));
  }
  if (!choices.length) return [];
  const open = () => {
    const picture = restorePicture(p);
    modal("What do you want to restore?", div("places", ...choices.map((c) => place(c, c.run))));
    $("body").prepend(picture.element);
  };
  return [btn("Restore", choices.length === 1 ? choices[0].run : open, "primary", "history")];
}
function restorePicture(p) {
  return linkPicture(
    { symbol: "box", title: "Backup", note: when(p.Time) },
    { symbol: "server", title: active.Name, note: "Live account" },
    "arrow",
  );
}
// Choose where the files go. The picture says what each choice touches.
function restoreFiles(data, point, original, separate) {
  const picture = restorePicture(point);
  const name = data.Path === "homedir" ? "the home folder" : data.Path.replace(/^homedir\//, "");
  const ways = [
    ...(separate
      ? [
          {
            title: "A new folder",
            note: "Existing files stay as they are. Links and special files are skipped.",
            symbol: "folder",
            to: { symbol: "folder", title: "New folder", note: "In the home folder of " + active.Name },
            label: "Restore a copy",
            run: () => submit("copy", data),
          },
        ]
      : []),
    ...(original
      ? [
          {
            title: "Their original place",
            note:
              "You see the differences first. Nothing changes until you approve them in Activity." +
              (data.Path === "homedir" ? " Mail is restored separately." : ""),
            symbol: "server",
            to: { symbol: "server", title: active.Name, note: "Live files, after your review" },
            label: "Compare with current files",
            run: () => submit("previewFiles", data),
          },
        ]
      : []),
  ];
  let chosen = ways[0];
  const start = btn(chosen.label, () => chosen.run(), "primary");
  const pick = (way) => {
    chosen = way;
    picture.to(way.to);
    start.textContent = way.label;
  };
  const options = ways.map((way, i) => {
    const input = el("input", "");
    input.type = "radio";
    input.name = "restoreWay";
    input.checked = i === 0;
    input.onchange = () => pick(way);
    return el("label", "way", input, icon(way.symbol), div("", el("strong", "", way.title), el("small", "", way.note)));
  });
  pick(chosen);
  modal(
    "Where should the files go?",
    el("p", "", "Restoring ", el("strong", "", name)),
    div("ways", ...options),
    div(
      "actions",
      start,
      btn("Cancel", () => $("dialog").close(), "link"),
    ),
  );
  $("body").prepend(picture.element);
}
function points() {
  const list = state.Points || [],
    last = list[0];
  const actions = [btn("Refresh", () => load())];
  if (isAdmin() && (active.HistoryCount || active.Missing)) actions.push(historyAccessButton());
  const liveAccount = !active.Directory && !active.HoldApproval && !active.Pilot;
  if (active.PrivacyEnabled) actions.push(btn("Privacy and terms", viewNotices, "", "lock"));
  const files = resellerCan("browse") ? list.filter(pointFiles) : [];
  const groups = new Map();
  for (const p of files) {
    const group = pointGroup(p);
    groups.set(group, (groups.get(group) || 0) + 1);
  }
  const comparable = files.filter((p) => groups.get(pointGroup(p)) > 1);
  if (comparable.length > 1) actions.push(btn("Compare", () => compare(comparable), "", "activity"));
  if (!active.HoldApproval && (isAdmin() || state.OnDemand))
    actions.push(btn("Back up now", () => confirmTask("backup"), "primary", "plus"));
  head("Recovery points", "Choose a backup to recover data for " + active.Name + ".", ...actions);
  if (active.HoldApproval) $("view").append(missingAccountNotice(active.Name, active.HoldApproval));
  const current = working();
  if (current)
    $("view").append(
      btn(
        labels[current.Action] + " · " + (current.Paused ? "Paused" : current.State) + " · view activity",
        () => {
          tab = "activity";
          render();
        },
        "link",
        "activity",
      ),
    );
  $("view").append(
    div(
      "panel summary",
      metric("Last full backup", when(active.Full?.Time), "history"),
      last?.Partial
        ? metric("Latest partial backup", when(last.Time), "folder")
        : metric("Latest backup size", last ? bytes(last.Bytes) : "No snapshot", "folder"),
      metric("Saved to", storageKind(active.Destination), "lock"),
    ),
  );
  $("view").append(el("h2", "subhead", "Backup history (" + list.length + ")"));
  if (!last) {
    empty(
      "No recovery points yet",
      isAdmin()
        ? "Run a backup or refresh the catalogue in Settings."
        : "Backups will appear here after the first successful run.",
    );
    return;
  }
  const rows = div("panel");
  for (const p of list) {
    rows.append(
      div(
        "row",
        div(
          "stamp",
          el("strong", "", when(p.Time)),
          el("small", p.Partial ? "scope-label" : "", pointLabel(p)),
          el("small", "", p.ID.slice(0, 12)),
        ),
        div(
          "numbers",
          el("strong", "", bytes(p.Bytes)),
          el("small", "", p.Files.toLocaleString() + (p.Files === 1 ? " file" : " files")),
        ),
        div(
          "actions",
          ...(isAdmin()
            ? [
                btn(
                  state.Notes?.[p.ID]?.Pinned ? "Protected" : "Details",
                  () => annotate(p),
                  "link",
                  state.Notes?.[p.ID]?.Pinned ? "lock" : "",
                ),
              ]
            : []),
          ...(isAdmin() || (pointFiles(p) && resellerCan("download"))
            ? [btn(isAdmin() ? "Download archive" : "Download home", () => archiveDownload(p), "", "down")]
            : []),
          ...(pointFiles(p) && resellerCan("browse")
            ? [btn("Browse files", () => browse(p, active.Directory ? "" : "homedir"), "", "folder")]
            : []),
          ...restoreButton(p, liveAccount),
        ),
      ),
    );
  }
  $("view").append(rows);
}
function compare(list) {
  const earlier = el("select", ""),
    later = el("select", "");
  for (const p of list) {
    for (const input of [earlier, later])
      input.append(new Option(when(p.Time) + " · " + pointLabel(p) + " · " + p.ID.slice(0, 8), p.ID));
  }
  function pair() {
    const group = pointGroup(list[later.selectedIndex]);
    for (const [i, opt] of Array.from(earlier.options).entries())
      opt.disabled = pointGroup(list[i]) !== group || i === later.selectedIndex;
    earlier.selectedIndex = Array.from(earlier.options).findIndex((opt) => !opt.disabled);
  }
  pair();
  later.onchange = pair;
  const output = div("changes");
  const labels = {
    "+": "Added",
    "-": "Removed",
    M: "Changed",
    U: "Metadata",
    T: "Type changed",
    "?": "Check integrity",
  };
  async function run() {
    if (earlier.value === later.value) {
      output.textContent = "Select two different backups.";
      return;
    }
    const [before, after] = [earlier, later]
      .sort((a, b) => b.selectedIndex - a.selectedIndex)
      .map((i) => list[i.selectedIndex]);
    output.textContent = "Comparing recovery points…";
    const { Changes } = await api("compare", { Before: before.ID, ID: after.ID });
    const changes = Changes || [];
    output.replaceChildren(
      el(
        "p",
        "",
        changes.length +
          (changes.length === 1 ? " change" : " changes") +
          " · " +
          before.ID.slice(0, 8) +
          " → " +
          after.ID.slice(0, 8),
      ),
    );
    let cursor = 0;
    function more() {
      const end = Math.min(changes.length, cursor + 50);
      for (; cursor < end; cursor++) {
        const c = changes[cursor];
        const restore =
          canRecoverHome(before, "homedir" + c.Path.replace(/\/$/, "")) &&
          (c.Modifier === "-" || c.Modifier === "M");
        output.append(
          div(
            "row",
            div("grow", el("strong", "", c.Path), el("small", "", labels[c.Modifier] || c.Modifier)),
            restore
              ? btn("Recover earlier", () =>
                  confirmTask("copy", { ID: before.ID, Path: "homedir" + c.Path.replace(/\/$/, "") }, before),
                )
              : "",
          ),
        );
      }
      if (cursor < changes.length) {
        const b = btn(
          "Show more",
          () => {
            b.remove();
            more();
          },
          "link",
        );
        output.append(b);
      }
    }
    more();
  }
  modal(
    "Compare backups",
    el("p", "", "See which files changed between two recovery points."),
    div(
      "actions",
      el("label", "", "First backup ", earlier),
      el("label", "", "Second backup ", later),
      btn("Compare", run, "primary"),
    ),
    output,
  );
}
let filterName = "",
  filterState = "all";
const selected = new Set();
async function enrol() {
  const { Candidates, Destinations, GroupProfiles, ResellerApprovals, Rights } = await api("discover");
  if (!Destinations?.length) {
    modal(
      "Enrol account",
      el("p", "", "Enable a writable destination in Storage before enrolling accounts."),
    );
    return;
  }
  if (!Candidates?.length) {
    modal("Enrol account", el("p", "", "No other active cPanel accounts are available."));
    return;
  }
  const who = el("select", ""),
    dest = el("select", "");
  for (const a of Candidates) who.append(new Option(a.Name, a.Name));
  for (const d of Destinations) dest.append(new Option(d.Name + " · " + d.Type, d.Name));
  const share = el("input", "");
  share.type = "checkbox";
  const grant = el("label", "");
  const access = div("grant-private");
  access.setAttribute("role", "status");
  share.onchange = () => {
    access.replaceChildren();
    if (!share.checked) return;
    const actions = Object.keys(resellerLabels)
      .filter((key) => Rights?.[key])
      .map((key) => el("li", "", resellerLabels[key]));
    access.append(
      el("strong", "", "Reseller access for " + who.value),
      el("ul", "grant-review", el("li", "", "Recovery history and activity"), ...actions),
      el("p", "muted", "Home copies and downloads may contain private mail, credentials and keys."),
    );
  };
  who.onchange = () => {
    share.checked = false;
    share.onchange();
    const owner = Candidates[who.selectedIndex].Reseller;
    grant.hidden = !owner || !ResellerApprovals?.[who.value];
    grant.replaceChildren(share, "Link reseller " + owner + " with the server defaults");
  };
  who.onchange();
  const details = el("p", "");
  dest.onchange = () => {
    details.textContent =
      Destinations[dest.selectedIndex].Type === "LOCAL"
        ? "This destination is on the same server. Keep another copy off site."
        : "Check the destination before continuing. This creates a repository with a new key.";
  };
  dest.onchange();
  async function create() {
    const name = who.value;
    await api(
      "enrol",
      {
        Destination: dest.value,
        Reseller: share.checked,
        ResellerApproval: share.checked ? ResellerApprovals[name] : "",
        Approval: GroupProfiles?.[dest.value],
      },
      name,
    );
    $("dialog").close();
    await load(name, "policy");
    notice("Enrolled " + name + ". Update the recovery vault before starting backups.");
  }
  modal(
    "Enrol account",
    div(
      "settings",
      el("label", "", "Account", who),
      el("label", "", "Destination", dest),
      grant,
      access,
      details,
    ),
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      btn("Create repository", create, "primary"),
    ),
  );
}
function overview() {
  head(
    "Accounts",
    "Accounts you can manage on this server.",
    btn("Refresh", () => load()),
    ...(isAdmin()
      ? [
          ...(accounts.some(reassignable)
            ? [btn("Reassign histories", () => reassignHistories(), "", "history")]
            : []),
          resellerButton(),
          noticesButton(),
          restoreConditionsButton(),
          btn("Enrol account", enrol, "primary", "plus"),
        ]
      : []),
  );
  const rows = div("panel");
  const query = el("input", "");
  query.type = "search";
  query.value = filterName;
  query.placeholder = "Find an account";
  query.setAttribute("aria-label", "Find an account");
  const filter = el("select", "");
  filter.setAttribute("aria-label", "Filter by status");
  for (const [key, text] of Object.entries({
    all: "All accounts",
    ...(isAdmin()
      ? {
          disconnected: "Disconnected histories",
          changed: "Reused usernames",
          previous: "Multiple histories",
          missing: "Missing accounts",
          held: "Recovery on hold",
          expiry: "Expiry suspended",
        }
      : {}),
    empty: "No backup",
    partial: "Partial backups only",
    stale: "Full backup over 24 hours old",
    busy: "In progress",
    failed: "Last operation failed or incomplete",
  })) {
    filter.append(new Option(text, key, false, key === filterState));
  }
  const chosen = () =>
    accounts.filter((a) => !a.Held && !a.Missing && !a.Changed && selected.has(a.Name)).map((a) => a.Name);
  const action = btn("Manage selected", () => batch(chosen()), "primary");
  const pick = btn("Select visible", () => {
    const targets = visible().filter((a) => !a.Active && !a.Held && !a.Missing && !a.Changed);
    if (targets.length > 200) {
      notice("Narrow the list to 200 accounts or fewer.", true);
      return;
    }
    selected.clear();
    targets.forEach((a) => selected.add(a.Name));
    draw();
  });
  function update() {
    const n = chosen().length;
    action.textContent = "Manage selected (" + n + ")";
    action.disabled = n === 0 || n > 200;
  }
  function visible() {
    return accounts.filter(
      (a) =>
        a.Name.includes(filterName.toLowerCase().trim()) &&
        {
          all: true,
          disconnected: a.Missing || a.Changed || a.HistoryCount,
          changed: a.Changed,
          previous: a.HistoryCount > 0,
          missing: a.Missing,
          held: a.Held,
          expiry: a.ExpiryHold,
          empty: !a.Latest && !a.Held,
          partial: a.Latest && !a.Full,
          stale: a.Full && Date.now() - Date.parse(a.Full.Time) > 86400000,
          busy: a.Active,
          failed: a.Failed,
        }[filterState],
    );
  }
  function draw() {
    const list = visible();
    rows.replaceChildren();
    if (!list.length) rows.append(div("empty", "No matching accounts."));
    for (const a of list) {
      const check = el("input", "");
      check.type = "checkbox";
      check.disabled = !!(a.Held || a.Missing || a.Changed);
      check.checked = !a.Held && !a.Missing && !a.Changed && selected.has(a.Name);
      check.setAttribute("aria-label", "Select " + a.Name);
      check.onchange = () => {
        if (check.checked) selected.add(a.Name);
        else selected.delete(a.Name);
        update();
      };
      rows.append(
        div(
          "row",
          ...(isAdmin() ? [check] : []),
          div(
            "grow",
            el("strong", "", a.Name),
            el(
              "small",
              "",
              (a.Directory ? "Directory · " : "") +
                a.Destination +
                " · " +
                (a.Held
                  ? "Review required"
                  : a.Count + (a.Count === 1 ? " recovery point" : " recovery points")) +
                (a.ExpiryHold ? " · Expiry suspended" : "") +
                (a.HistoryCount ? " · " + (a.HistoryCount + 1) + " histories" : ""),
            ),
          ),
          div(
            "stamp",
            el(
              "strong",
              a.Failed || a.Held || a.Missing || a.Changed ? "bad" : "",
              a.Changed && !a.Held
                ? "Username reused"
                : a.Missing && !a.Held
                  ? "Account missing"
                  : a.Held
                    ? "Recovery on hold"
                    : a.Active
                      ? "In progress"
                      : a.Failed
                        ? "Last operation failed"
                        : a.Full
                          ? "Last full backup"
                          : a.Latest
                            ? "Partial backups only"
                            : "No backup",
            ),
            el(
              "small",
              "",
              a.Held || a.Changed ? "Customer access suspended" : when(a.Full?.Time || a.Latest?.Time),
            ),
          ),
          div(
            "actions",
            ...((a.HistoryCount || a.Missing) && (!a.Changed || a.Held)
              ? [
                  btn(
                    "Histories",
                    async () => {
                      await load(a.Name, "history");
                      if (active?.Name === a.Name) return accountHistories();
                    },
                    "",
                    "history",
                  ),
                ]
              : []),
            btn(
              a.Held || a.Missing || a.Changed ? "Review" : "Open",
              () => load(a.Name, "history"),
              "",
              "arrow",
            ),
          ),
        ),
      );
    }
    update();
  }
  query.oninput = () => {
    filterName = query.value;
    draw();
  };
  filter.onchange = () => {
    filterState = filter.value;
    draw();
  };
  draw();
  $("view").append(
    div(
      "actions filters",
      query,
      filter,
      ...(isAdmin()
        ? [
            pick,
            btn(
              "Clear",
              () => {
                selected.clear();
                draw();
              },
              "link",
            ),
            action,
          ]
        : []),
    ),
    rows,
  );
}
function batch(targets) {
  async function start(action) {
    const res = await api(action, { Targets: targets });
    selected.clear();
    await load(active.Name, "accounts");
    const failures = res.Batch.filter((item) => !item.Queued);
    const queued = res.Batch.length - failures.length;
    modal(
      "Batch results",
      el(
        "p",
        "",
        queued + " of " + targets.length + " queued. Check Activity on each account for the result.",
      ),
      ...failures.map((item) => el("p", "", item.Account + " · " + item.Reason)),
      btn("Done", () => $("dialog").close()),
    );
  }
  modal(
    "Manage " + targets.length + (targets.length === 1 ? " account" : " accounts"),
    el("p", "", targets.join(", ")),
    el(
      "p",
      "",
      "The server’s queue limits apply. Busy accounts are skipped. A full integrity check reads all stored data.",
    ),
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      btn("Check backups", () => start("batchCheck")),
      btn("Start backups", () => start("batchBackup"), "primary"),
    ),
  );
}
function jobs() {
  head(
    "Activity",
    "The last 100 operations for " + active.Name + ".",
    btn("Refresh", () => load()),
  );
  if (!state.Jobs?.length) {
    empty("No activity yet", "Jobs and download links will appear here.");
    return;
  }
  const rows = div("panel");
  for (const j of state.Jobs) {
    const tools = div("actions");
    if (
      isAdmin() &&
      !j.Unconfirmed &&
      !["replicate", "retention"].includes(j.Stage) &&
      ["Failed", "Cancelled", "Interrupted"].includes(j.State) &&
      ["backup", "scheduled", "check"].includes(j.Action)
    ) {
      const original = state.Plans?.find((p) => p.ID === j.PlanID);
      if (!j.PlanID) tools.append(btn("Retry", () => confirmTask(j.Action === "check" ? "check" : "backup")));
      else if (original && !original.Disabled) tools.append(btn("Run job", () => runPlan(original)));
    }
    if (
      j.MailboxCreated &&
      j.Target &&
      j.State === "Completed" &&
      (isAdmin() || state.MailRecovery) &&
      state.Points?.some((p) => p.ID === j.Point && pointPart(p, "mail"))
    ) {
      tools.append(btn("Recover messages", () => prepareRecreated(j), "", "mail"));
    }
    if (j.CanRestoreMail) tools.append(btn("Choose messages", () => mailReview(j), "primary", "mail"));
    if (j.CanReview) tools.append(btn("Review changes", () => fileReview(j), "primary", "history"));
    if (j.CanSwap)
      tools.append(btn("Review replacement", () => reviewDatabaseSwitch(j, false), "primary", "database"));
    if (j.CanUndo && j.Action === "restoreDatabaseInPlace")
      tools.append(btn("Review undo", () => reviewDatabaseSwitch(j, true), "", "history"));
    else if (j.CanUndo && j.Action === "restoreMailRules")
      tools.append(btn("Undo mail rules", () => reviewMailRules(j, j.RouteKind, true), "", "history"));
    else if (j.CanUndo && j.Action === "restoreForwarders")
      tools.append(btn("Undo forwarding", () => forwardReview(j, true), "", "history"));
    else if (j.CanUndo && j.Action === "restoreMailbox")
      tools.append(btn("Undo quota change", () => undoMailbox(j), "", "history"));
    else if (j.CanUndo && j.Action === "restoreDBUser")
      tools.append(btn("Undo grants", () => undoDBUser(j), "", "history"));
    else if (j.CanUndo && j.Action === "restoreFTP")
      tools.append(btn("Undo FTP settings", () => undoFTP(j), "", "history"));
    else if (j.CanUndo && j.Action === "restoreSSL")
      tools.append(btn("Undo SSL restore", () => undoSSL(j), "", "history"));
    else if (j.CanUndo && j.Action === "restoreCron")
      tools.append(btn("Undo cron restore", () => undoCron(j), "", "history"));
    else if (j.CanUndo && j.Action === "restoreDNS")
      tools.append(btn("Undo DNS restore", () => undoDNS(j), "", "history"));
    else if (j.CanUndo) tools.append(btn("Undo restore", () => confirmUndo(j), "", "history"));
    if (j.CanCancel && inProgress(j)) tools.append(btn("Cancel", () => confirmTask("cancel", { ID: j.ID })));
    if (
      j.CanFetch &&
      ["download", "downloadArchive", "downloadDatabase"].includes(j.Action) &&
      j.State === "Completed" &&
      Date.now() - Date.parse(j.Finished) < 1800000
    ) {
      tools.append(btn("Download", () => download(j.ID), "primary", "down"));
    }
    const msg =
      j.Action === "downloadArchive" && (j.Target || j.Result)
        ? (j.Target ? " · Secondary " + j.Target : "") + (j.Result ? " · " + j.Result : "")
        : j.Action === "copy" && j.Result
          ? " · ~/" + j.Result
          : j.Path
            ? " · " + j.Path
            : "";
    rows.append(
      div(
        "row",
        div(
          "",
          el("strong", "", j.LockSet ? "Download from protected set" : jobTitle(j)),
          el("small", "", when(j.Created) + " · " + j.ID.slice(0, 12) + msg),
          ...jobProgress(j),
          ...(j.Conditions ? [conditionReceipt(j)] : []),
          ...(j.Forwarded ? [forwardResult(j)] : []),
          ...(j.RouteKind
            ? [
                el(
                  "small",
                  "",
                  partLabels[j.RouteKind] +
                    (j.Routes ? " · " + j.Routes + " verified" : "") +
                    (j.CanUndo
                      ? " · Undo until " + when(new Date(Date.parse(j.Finished) + 86400000).toISOString())
                      : ""),
                ),
              ]
            : []),
          ...(["restoreMailbox", "undoMailbox"].includes(j.Action) && j.Target ? [mailboxResult(j)] : []),
          ...(["restoreDBUser", "undoDBUser"].includes(j.Action) && j.Target ? [dbUserResult(j)] : []),
          ...(["restoreFTP", "undoFTP"].includes(j.Action) && j.Target ? [ftpResult(j)] : []),
          ...(["restoreSSL", "undoSSL"].includes(j.Action) && j.Target
            ? [
                el(
                  "small",
                  "",
                  j.Target +
                    (j.State === "Completed" ? " · Local HTTPS verified" : "") +
                    (j.CanUndo
                      ? " · Undo until " + when(new Date(Date.parse(j.Finished) + 86400000).toISOString())
                      : ""),
                ),
              ]
            : []),
          ...(j.Action === "restoreCron" && j.State === "Completed"
            ? [
                el(
                  "small",
                  "",
                  (j.Overwrite ? "Full table restored" : "Selected jobs added") +
                    (j.CanUndo
                      ? " · Undo until " + when(new Date(Date.parse(j.Finished) + 86400000).toISOString())
                      : ""),
                ),
              ]
            : []),
          ...(["restoreDNS", "undoDNS"].includes(j.Action) && j.Target
            ? [
                el(
                  "small",
                  "",
                  j.Target +
                    (j.DNSChanges ? " · " + dnsCount(j.DNSChanges) + " verified" : "") +
                    (j.CanUndo
                      ? " · Undo until " + when(new Date(Date.parse(j.Finished) + 86400000).toISOString())
                      : ""),
                ),
              ]
            : []),
          ...(j.Action === "restoreDatabase" && j.Result ? [databaseResult(j)] : []),
          ...((j.Action === "restoreDatabaseInPlace" || j.Action === "undoDatabase") && j.Result
            ? [switchResult(j)]
            : []),
          ...((j.Action === "prepareMail" || j.Action === "restoreMail") && j.Path ? [mailResult(j)] : []),
          ...(j.Action === "applyFiles" && j.Result && j.CanUndo
            ? [el("small", "", "Previous files · ~/" + j.Result)]
            : []),
          ...(j.State === "Conflict" && ["applyFiles", "undoFiles"].includes(j.Action)
            ? [
                el(
                  "small",
                  "bad",
                  j.Action === "undoFiles"
                    ? "A restored file was edited. Check both versions before retrying."
                    : "Files changed after the preview. Review the current files and prepare a fresh preview.",
                ),
              ]
            : []),
        ),
        el(
          "strong",
          ["Failed", "Partial", "Conflict"].includes(j.State) ? "bad" : j.State === "Completed" ? "ok" : "",
          j.State === "Partial"
            ? ["copy", "applyFiles"].includes(j.Action)
              ? "Partial · unsupported items skipped"
              : "Partial"
            : j.Paused
              ? "Paused"
              : j.State,
        ),
        tools,
      ),
    );
  }
  $("view").append(rows);
}
function confirmUndo(job) {
  modal(
    "Undo file restore?",
    el("p", "", active.Name + " · " + when(job.Finished)),
    el("code", "", job.Path),
    el(
      "p",
      "",
      "The previous files will return to their original locations. Files added by this restore will move into the recovery folder. Undo stops if a file has changed.",
    ),
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      btn("Undo restore", () => submit("undoFiles", { ID: job.ID }), "primary"),
    ),
  );
}
async function fileReview(job) {
  const seq = ++browseID;
  modal("Review changes", el("p", "", "Loading preview…"));
  const { Review } = await api("fileReview", { ID: job.ID });
  if (seq !== browseID || !$("dialog").open) return;
  const totals = Review.Totals;
  const items = Review.Items || [];
  const replace = el("input", "");
  replace.type = "checkbox";
  const choice = el("label", "restore-option", replace, "Replace existing files that differ");
  choice.hidden = !totals.Replace;
  const apply = btn(
    "Restore missing files",
    () => submit("applyFiles", { ID: job.ID, Overwrite: replace.checked }),
    "primary",
  );
  const summary = el("p", "");
  summary.setAttribute("role", "status");
  const details = div("restore-list");
  const search = el("input", "");
  search.type = "search";
  search.placeholder = "Filter by file or folder";
  search.setAttribute("aria-label", search.placeholder);
  const filters = el("select", "");
  filters.setAttribute("aria-label", "Filter changes");
  const actions = {
    replace: "Different",
    create: "Missing",
    mkdir: "New folder",
    same: "Unchanged",
    skip: "Skipped",
  };
  filters.append(new Option("All changes", ""));
  for (const [key, name] of Object.entries(actions))
    if (items.some((i) => i.Action === key)) filters.append(new Option(name, key));
  function draw() {
    const shown = items.filter(
      (i) =>
        (!filters.value || i.Action === filters.value) &&
        i.Path.toLowerCase().includes(search.value.toLowerCase()),
    );
    details.replaceChildren();
    let index = 0;
    function more() {
      const end = Math.min(shown.length, index + 80);
      for (; index < end; index++) {
        const item = shown[index];
        const label =
          item.Action === "replace" ? (replace.checked ? "Replace" : "Keep current") : actions[item.Action];
        details.append(
          div(
            "row",
            div("grow", el("code", "", item.Path)),
            el("small", item.Action === "replace" && replace.checked ? "bad" : "muted", label),
          ),
        );
      }
      if (index < shown.length) {
        const b = btn(
          "Show more",
          () => {
            b.remove();
            more();
          },
          "link",
        );
        details.append(b);
      }
    }
    more();
    if (!shown.length)
      details.append(el("p", "", items.length ? "No matching paths." : "This folder is empty."));
  }
  function update() {
    const adding = totals.Create + totals.Folders;
    apply.disabled = adding === 0 && !replace.checked;
    apply.textContent = replace.checked ? "Restore and replace" : "Restore missing files";
    summary.textContent =
      adding +
      " to add · " +
      (replace.checked ? totals.Replace : 0) +
      " to replace · " +
      (totals.Same + (replace.checked ? 0 : totals.Replace)) +
      " to keep · " +
      totals.Skipped +
      " skipped";
    draw();
  }
  replace.onchange = update;
  search.oninput = draw;
  filters.onchange = draw;
  update();
  const point = state.Points?.find((p) => p.ID === job.Point);
  modal(
    "Review changes",
    el("p", "", active.Name + " · " + when(point?.Time)),
    el("code", "", job.Path),
    summary,
    div("actions restore-filter", search, filters),
    details,
    choice,
    el(
      "p",
      "muted",
      "Files outside this backup stay in place. Undo is available in Activity for up to 30 days. This preview expires 30 minutes after preparation.",
    ),
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      apply,
    ),
  );
}
function databaseResult(job) {
  const result = div("database-result");
  result.append(el("code", "", job.Result));
  if (job.State === "Completed" && job.PrepareSwap) {
    result.append(
      el(
        "small",
        "",
        job.CanSwap
          ? "Verified copy. Pause writes and close connections before review."
          : "Prepared copy. Check Activity for later changes.",
      ),
    );
  } else if (job.State === "Completed") {
    result.append(
      el(
        "small",
        "ok",
        job.Tables.toLocaleString() +
          (job.Tables === 1 ? " table" : " tables") +
          " restored. Review the copy in " +
          (job.Path.startsWith("mysql/") ? "phpMyAdmin." : "PostgreSQL before connecting your application."),
      ),
    );
  } else if (job.State !== "Running") {
    result.append(el("small", "bad", "The copy may be incomplete. Inspect it before use."));
  }
  if (job.CleanupUser && job.State !== "Running")
    result.append(el("small", "bad", "Check the temporary database login " + job.CleanupUser + " in WHM."));
  return result;
}
function annotate(p) {
  const mark = state.Notes?.[p.ID] || {};
  const note = el("input", "");
  note.value = mark.Note || "";
  note.maxLength = 100;
  const pin = el("input", "");
  pin.type = "checkbox";
  pin.checked = !!mark.Pinned;
  const period = el("select", "");
  if (mark.Until) period.append(new Option("Keep until " + when(mark.Until), "keep"));
  period.append(
    new Option("Until I remove protection", "permanent"),
    new Option("For a number of days", "days"),
  );
  const days = queueNumber(30, 1, 36500);
  const duration = el("label", "", "Days from today", days);
  const help = el("p", "muted", "");
  const details = div(
    "queue-fields protection-period",
    el("label", "", "Protection period", period),
    duration,
    help,
  );
  function showProtection() {
    duration.hidden = !pin.checked || period.value !== "days";
    details.hidden = !pin.checked && !mark.Pinned;
    period.parentElement.hidden = !pin.checked;
    help.textContent = !pin.checked
      ? "The next retention check can expire this recovery point."
      : period.value === "permanent"
        ? "This point stays protected until you remove protection."
        : "When protection ends, the job’s retention rules apply at the next check.";
  }
  pin.onchange = period.onchange = showProtection;
  showProtection();
  modal(
    "Recovery point details",
    el("p", "", active.Name + " · " + when(p.Time)),
    el("code", "", p.ID),
    el("p", "", pointLabel(p)),
    ...(p.Partial
      ? [
          el(
            "p",
            "",
            "This recovery point cannot recreate a complete account. Browse the saved components to recover individual items.",
          ),
        ]
      : []),
    el("p", "", bytes(p.Added) + " added to storage"),
    btn(
      active.Directory ? "Browse directory" : "Browse account package",
      () => browse(p, ""),
      "link",
      "folder",
    ),
    div(
      "settings",
      el("label", "", "Administrator note", note),
      el("label", "", pin, "Protect this recovery point from automatic expiry"),
      details,
    ),
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      btn(
        "Save",
        async () => {
          if (!duration.hidden && !days.reportValidity()) return;
          const Annotation = { Note: note.value, Pinned: pin.checked };
          if (pin.checked && period.value === "keep") Annotation.Until = mark.Until;
          await api("annotate", {
            ID: p.ID,
            Annotation,
            PreviousMark: mark,
            PinDays: duration.hidden ? 0 : days.valueAsNumber,
          });
          $("dialog").close();
          await load();
          notice("Recovery point updated.");
        },
        "primary",
      ),
    ),
  );
}
function settings() {
  head(
    "Settings",
    "Backup settings for " + active.Name + ".",
    ...(active.Pilot
      ? []
      : [
          ...(!active.Directory
            ? [btn("Reseller access", () => resellerSettings(active.Name), "", "accounts")]
            : []),
          activityButton(),
          hookButton(),
          restoreConditionsButton(),
        ]),
  );
  const schedule = calendarEditor(state.Schedule, state.Calendar);
  const format = formatEditor(state.Format);
  const retention = retentionEditor(state.Retention, state.LockDays);
  const monitor = monitorEditor(state.Monitor);
  const email = el("input", "");
  email.type = "email";
  email.value = state.AlertEmail;
  email.autocomplete = "off";
  email.maxLength = 254;
  const allowed = el("input", "");
  allowed.type = "checkbox";
  allowed.checked = state.OnDemand;
  const mailboxRecovery = el("input", "");
  mailboxRecovery.type = "checkbox";
  mailboxRecovery.checked = state.MailboxRecovery;
  const restrictions = el("input", "");
  restrictions.type = "checkbox";
  restrictions.checked = state.MailboxRestrictions;
  mailboxRecovery.onchange = () => {
    restrictions.disabled = !mailboxRecovery.checked;
    if (restrictions.disabled) restrictions.checked = false;
  };
  mailboxRecovery.onchange();
  const mailRecovery = el("input", "");
  mailRecovery.type = "checkbox";
  mailRecovery.checked = state.MailRecovery;
  const mailRuleGrants = rulePermissions();
  const forwardRecovery = el("input", "");
  forwardRecovery.type = "checkbox";
  forwardRecovery.checked = state.ForwardRecovery;
  const domainForwardRecovery = el("input", "");
  domainForwardRecovery.type = "checkbox";
  domainForwardRecovery.checked = state.DomainForwardRecovery;
  const databaseRecovery = el("input", "");
  databaseRecovery.type = "checkbox";
  databaseRecovery.checked = state.DatabaseRecovery;
  const postgresRecovery = el("input", "");
  postgresRecovery.type = "checkbox";
  postgresRecovery.checked = state.PostgresRecovery;
  const mysqlReplace = replacementPermission(databaseRecovery, state.MySQLReplace);
  const postgresReplace = replacementPermission(postgresRecovery, state.PostgresReplace);
  const mysqlUsers = el("input", ""),
    pgUsers = el("input", "");
  mysqlUsers.type = pgUsers.type = "checkbox";
  mysqlUsers.checked = state.MySQLUsers;
  pgUsers.checked = state.PostgresUsers;
  const dnsRecovery = el("input", "");
  dnsRecovery.type = "checkbox";
  dnsRecovery.checked = state.DNSRecovery;
  const cronRecovery = el("input", "");
  cronRecovery.type = "checkbox";
  cronRecovery.checked = state.CronRecovery;
  const sslRecovery = el("input", "");
  sslRecovery.type = "checkbox";
  sslRecovery.checked = state.SSLRecovery;
  const ftpRecovery = el("input", "");
  ftpRecovery.type = "checkbox";
  ftpRecovery.checked = state.FTPRecovery;
  const originals = el("input", "");
  originals.type = "checkbox";
  originals.checked = state.OriginalRestore;
  async function save() {
    const trigger = schedule.read();
    const Retention = retention.read();
    const Monitor = monitor.read();
    if (!trigger || !Retention || !Monitor) return;
    const { At, Calendar } = trigger;
    if (!email.reportValidity()) return;
    const data = {
      Monitor,
      Schedule: At,
      Format: format.box.value,
      LockDays: retention.lockDays(),
      OnDemand: allowed.checked,
      DatabaseRecovery: databaseRecovery.checked,
      PostgresRecovery: postgresRecovery.checked,
      MySQLReplace: mysqlReplace.checked,
      PostgresReplace: postgresReplace.checked,
      MySQLUsers: mysqlUsers.checked,
      PostgresUsers: pgUsers.checked,
      DNSRecovery: dnsRecovery.checked,
      CronRecovery: cronRecovery.checked,
      SSLRecovery: sslRecovery.checked,
      FTPRecovery: ftpRecovery.checked,
      MailboxRecovery: mailboxRecovery.checked,
      MailboxRestrictions: restrictions.checked,
      MailRecovery: mailRecovery.checked,
      ForwardRecovery: forwardRecovery.checked,
      DomainForwardRecovery: domainForwardRecovery.checked,
      MailRules: mailRuleGrants.read(),
      OriginalRestore: originals.checked,
      Retention,
      Calendar,
      AlertEmail: email.value.trim(),
    };
    async function commit() {
      await api("policy", data);
      $("dialog").close();
      await load();
      notice("Settings saved.");
    }
    return saveWithRetention(Retention, "the default backup of " + active.Name, commit);
  }
  const section = (title, note, ...items) =>
    el(
      "section",
      "settings-section",
      div("settings-about", el("h2", "", title), el("p", "", note)),
      div("settings settings-fields", ...items),
    );
  const more = (title, ...items) => el("details", "settings-more", el("summary", "", title), ...items);
  $("view").append(
    div(
      "panel settings-page",
      section(
        "Where backups are saved",
        "Backups are encrypted before they are stored. Keep at least one copy away from this server.",
        ...savedTo(active.Name),
      ),
      section(
        "When backups run",
        "Choose a start time and how often to repeat it.",
        schedule.element,
      ),
      section(
        "How long to keep them",
        "Older backups are removed automatically. Set every value to zero to keep everything.",
        retention.inputs,
        more("Object Lock for S3 storage", retention.lock),
      ),
      section(
        "Alerts",
        "One email at most per account each hour, when a backup fails or is incomplete.",
        el("label", "", "Email address", email, el("small", "muted", "Leave empty to turn alerts off.")),
        monitor.element,
      ),
      ...(active.Directory || active.Pilot
        ? []
        : [
            section(
              "What the customer can do",
              "These apply to the account in cPanel and to its applications. Resellers have separate permissions.",
              el("label", "", allowed, "Allow on-demand backups once per hour"),
              el("label", "", originals, "Allow this account to restore files to their original locations"),
              el(
                "p",
                "",
                "This allows the account and its applications to replace live files after a preview. Reseller access is set separately.",
              ),
              more(
                "Email, databases, DNS and other permissions",
              el("label", "", mailboxRecovery, "Allow the account to restore mailbox settings"),
              el(
                "p",
                "",
                "The account and its applications can recreate missing addresses and restore quotas. This requires Email Accounts access in cPanel. Resellers do not inherit this permission.",
              ),
              el("label", "", restrictions, "Allow the account to reapply saved mailbox restrictions"),
              el(
                "p",
                "",
                "Requires mailbox settings access. The account and its applications can block sign-in or delivery and hold outgoing mail. Existing restrictions stay in place.",
              ),
              el("label", "", mailRecovery, "Allow the account to recover email messages"),
              el(
                "p",
                "",
                "Account users and their applications can copy messages to another mailbox on this account or merge missing messages into the original mailbox.",
              ),
              el("label", "", forwardRecovery, "Allow the account to restore address forwarders"),
              el("label", "", domainForwardRecovery, "Allow the account to restore domain forwarders"),
              el(
                "p",
                "",
                "Each grant lets the account and its applications redirect future mail to saved destinations, including recipients outside the account. Resellers do not inherit these permissions.",
              ),
              ...mailRuleGrants.items,
              el(
                "p",
                "",
                "These permissions let the account and its applications change how new mail is delivered, including forwarding to external addresses or discarding messages. Each permission also allows undo.",
              ),
              el("label", "", databaseRecovery, "Allow the account to download and restore MySQL backups"),
              el("label", "", postgresRecovery, "Allow the account to download and restore PostgreSQL backups"),
              el(
                "p",
                "",
                "Applications running as the account can also read the enabled database dumps. Resellers do not inherit these permissions.",
              ),
              el("label", "", mysqlReplace, "Allow MySQL and MariaDB replacement and undo"),
              el("label", "", postgresReplace, "Allow PostgreSQL replacement and undo"),
              el(
                "p",
                "",
                "Requires the matching backup permission. The account and its applications can replace live data and keep the previous database as a separate copy.",
              ),
              el("label", "", mysqlUsers, "Allow MySQL and MariaDB user recovery"),
              el("label", "", pgUsers, "Allow PostgreSQL user recovery"),
              el(
                "p",
                "",
                "This lets the account and its applications download login names and privileges, recreate missing users and change database access. Reseller permissions are separate.",
              ),
              el("label", "", dnsRecovery, "Allow the account to restore DNS records"),
              el(
                "p",
                "",
                "The account and its applications can change website and email routing in its current cPanel zones. Resellers do not inherit this permission.",
              ),
              el("label", "", cronRecovery, "Allow the account to restore cron jobs"),
              el(
                "p",
                "",
                "Anyone running as this account can read backed-up commands and schedule them again. This requires Cron Jobs access in cPanel. Resellers do not inherit this permission.",
              ),
              el("label", "", sslRecovery, "Allow the account to restore SSL certificates"),
              el(
                "p",
                "",
                "This account and its applications can replace website certificates if cPanel allows SSL installation. Resellers do not inherit this permission.",
              ),
              el("label", "", ftpRecovery, "Allow the account to restore FTP accounts"),
              el(
                "p",
                "",
                "This account and its applications can recreate FTP logins and change folder access. cPanel must also allow FTP Accounts. Resellers do not inherit this permission.",
              ),
              ),
            ),
          ]),
      section("Backup format", "Incremental suits most accounts.", format.element),
      div("settings-save", btn("Save settings", save, "primary")),
    ),
    el("h2", "subhead", "Maintenance"),
    div(
      "panel settings-page",
      section(
        "Check and repair",
        "Run these when you want extra certainty or need to free space.",
        el("p", "", "Last full check · " + when(state.Checked)),
        el("p", "", "List refreshed · " + when(state.Indexed)),
        div(
          "actions",
          btn("Refresh catalogue", () => submit("index", {})),
          btn("Check all data", () => confirmTask("check")),
          btn("Reclaim storage", () => confirmTask("compact")),
          ...(active.Copies?.length ? [btn("Sync copies", () => confirmTask("sync"))] : []),
        ),
      ),
      section("Queue", "Priority and retries when several jobs are waiting.", queuePolicy()),
    ),
  );
}
function modal(title, ...items) {
  const h = el("h2", "", title);
  h.id = "modalTitle";
  $("body").replaceChildren(h, ...items);
  if (!$("dialog").open) $("dialog").showModal();
  h.tabIndex = -1;
  h.focus();
}
$("dialog").onclose = () => {
  browseID++;
  if (
    !$("dialog").open &&
    $("body").querySelector(
      ".history-private,.cron-private,.forward-private,.routing-private,.mailbox-private,.conditions-private,.hooks-private,.monitor-private,.grant-private,.notices-private,.activity-private,.db-user-private,.db-switch-private,.clone-private,.factor-private,.filter-private,.lock-private",
    )
  )
    $("body").replaceChildren();
};
function confirmTask(action, data = {}, point) {
  if (action === "copy") {
    const original =
      !active.Directory &&
      (isAdmin() || state.OriginalRestore) &&
      pointPart(point, "home") &&
      !managedMailPath(data.Path);
    restoreFiles(data, point, original, !original || resellerCan("copy"));
    return;
  }
  const details = {
    backup: [
      "Back up " + active.Name + "?",
      (active.Directory
        ? "This saves the configured server directory."
        : "This queues a full account capture.") +
        (isAdmin() ? " Format · " + backupFormat(state.Format) : ""),
      "Start backup",
    ],
    sync: [
      "Sync secondary repositories?",
      "Copy available recovery points to " +
        active.Copies?.join(", ") +
        ". This may use significant bandwidth.",
      "Sync copies",
    ],
    compact: [
      "Reclaim unused storage?",
      "This permanently removes data no longer referenced by any recovery point. It may take several hours.",
      "Reclaim storage",
    ],
    check: [
      "Check all stored data?",
      "This reads the entire repository and may use significant bandwidth.",
      "Start check",
    ],
    cancel: ["Cancel this job?", "An interrupted restore can leave a partial recovery folder.", "Cancel job"],
    restoreDatabase: [
      "Restore a database copy?",
      "TheBackup creates a new database for " +
        active.Name +
        ". The current database and its users stay unchanged. The copy counts towards the account’s database limit.",
      "Create database copy",
    ],
    downloadDatabase: [
      "Prepare database download?",
      "Database dumps can contain private information. Only you can download this copy from Activity. The link expires after 30 minutes.",
      "Prepare download",
    ],
    download: [
      "Prepare download?",
      "The download will be available in Activity for 30 minutes. Folders are packaged as tar archives.",
      "Prepare download",
    ],
  }[action];
  const children = [el("p", "", details[1])];
  if (point)
    children.push(
      el("p", "", active.Name + " · " + when(point.Time) + " · " + point.ID.slice(0, 8)),
      el("code", "", data.Path),
    );
  children.push(
    div(
      "actions",
      btn("Go back", () => $("dialog").close()),
      btn(details[2], () => submit(action, data), "primary"),
    ),
  );
  modal(details[0], ...children);
}
async function submit(action, data) {
  const account = active.Name,
    seq = browseID;
  try {
    await api(action, { ...data, Enqueue: true }, account);
  } catch (error) {
    if (!error.review || data.Acceptance) throw error;
    if (seq !== browseID || !$("dialog").open || active?.Name !== account) return;
    confirmConditions(account, action, data, error.review);
    return;
  }
  if (active?.Name !== account) return;
  $("dialog").close();
  notice();
  await load(active.Name, action === "restoreMissing" ? "history" : "activity");
}
const messageCount = (n) => n.toLocaleString() + (n === 1 ? " message" : " messages");
function mailResult(job) {
  if (job.Action === "prepareMail") {
    if (job.State !== "Completed") return el("small", "", "");
    return el(
      "small",
      "",
      messageCount(job.Messages || 0) + (job.CanRestoreMail ? " · Ready for 30 minutes" : ""),
    );
  }
  const path = job.Target + (job.Result ? " · " + job.Result : "");
  if (job.State === "Conflict")
    return el(
      "small",
      "bad",
      path + " · The recovery folder has changed. Check its contents before recovering again.",
    );
  if (job.State !== "Completed")
    return el(
      "small",
      "",
      path +
        (["Failed", "Cancelled", "Interrupted"].includes(job.State)
          ? " · Check the mailbox for partial results."
          : ""),
    );
  const summary = job.Reused
    ? job.Merge
      ? "No missing messages"
      : "Verified the existing copy"
    : messageCount(job.Messages) + " recovered";
  return el("small", "ok", summary + " · " + path);
}
async function mailboxes(point) {
  const seq = ++browseID;
  modal("Email recovery", el("p", "", "Reading mailbox names…"));
  const { Mailboxes = [] } = await api("mailboxes", { ID: point.ID });
  if (seq !== browseID || !$("dialog").open) return;
  if (!Mailboxes.length) {
    modal("Email recovery", el("p", "", "No individual mailboxes were found in this recovery point."));
    return;
  }
  const select = el("select", "");
  for (const address of Mailboxes) select.append(new Option(address, address));
  const prepare = btn(
    "Prepare mailbox",
    () => {
      const [user, domain] = select.value.split("@");
      return submit("prepareMail", { ID: point.ID, Path: "homedir/mail/" + domain + "/" + user });
    },
    "primary",
    "mail",
  );
  modal(
    "Email recovery",
    el("p", "", active.Name + " · " + when(point.Time)),
    el("label", "mail-field", "Mailbox in this backup", select),
    el(
      "p",
      "",
      "Prepare the mailbox, then choose a folder and destination in Activity. Nothing changes in the current mailbox during preparation.",
    ),
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      prepare,
    ),
  );
}
async function mailReview(job) {
  const seq = ++browseID;
  modal("Recover messages", el("p", "", "Checking available mailboxes…"));
  const { Mail } = await api("mailReview", { ID: job.ID });
  if (seq !== browseID || !$("dialog").open) return;
  const [domain, user] = job.Path.slice("homedir/mail/".length).split("/");
  const source = user + "@" + domain;
  if (!Mail.Targets?.length) {
    modal(
      "Recover messages",
      el(
        "p",
        "",
        "There’s no active destination mailbox. Create or enable one in cPanel and reopen this preview.",
      ),
    );
    return;
  }
  const folders = el("select", ""),
    targets = el("select", "");
  folders.append(new Option("Whole mailbox · " + messageCount(job.Messages), ""));
  for (const f of Mail.Folders)
    folders.append(new Option(f.Name + " · " + messageCount(f.Messages) + " · " + bytes(f.Bytes), f.Name));
  targets.append(new Option("Choose a mailbox", ""));
  for (const address of Mail.Targets) targets.append(new Option(address, address, false, address === source));
  let selectedMessage = null;
  const selection = div("message-selection");
  const find = btn("Find a message", () => openMessages(), "link", "mail");
  const overview = () => {
    modal(
      "Recover messages",
      el("p", "", source + " · " + when(point?.Time) + " · " + Mail.Format),
      el("label", "mail-field", "Messages to recover", folders),
      selection,
      el("label", "mail-field", "Destination mailbox", targets),
      choice,
      info,
      div(
        "actions",
        btn("Cancel", () => $("dialog").close()),
        confirm,
      ),
    );
    update();
  };
  function openMessages() {
    if (!folders.value) {
      folders.value = Mail.Folders.find((f) => f.Name === "INBOX")?.Name || Mail.Folders[0].Name;
    }
    const folder = folders.value;
    const page = div("message-list"),
      search = el("input", "");
    search.type = "search";
    search.placeholder = "Subject or sender";
    search.setAttribute("aria-label", search.placeholder);
    search.maxLength = 64;
    let currentSearch = "",
      loading = false;
    const run = btn("Search", () => read(0), "primary");
    const back = btn("Back", () => overview(), "link");
    async function read(cursor) {
      if (loading) return;
      loading = true;
      run.disabled = back.disabled = true;
      page.replaceChildren(el("p", "", "Reading messages…"));
      if (!cursor) currentSearch = search.value;
      try {
        const { Page } = await api("mailMessages", {
          ID: job.ID,
          Folder: folder,
          Search: currentSearch,
          Cursor: cursor,
        });
        if (seq !== browseID || !$("dialog").open) return;
        page.replaceChildren();
        for (const msg of Page.Messages || []) {
          const title = msg.Subject || "(No subject)";
          const date = msg.Received ? when(new Date(msg.Received * 1000).toISOString()) : "";
          const pick = btn("Select", () => {
            selectedMessage = msg;
            overview();
          });
          pick.setAttribute("aria-label", "Select " + title);
          page.append(
            div(
              "row",
              div(
                "grow",
                el("strong", "", title),
                el("small", "", msg.From || "Unknown sender"),
                el("small", "", date + " · " + bytes(msg.Bytes)),
              ),
              pick,
            ),
          );
        }
        if (!Page.Messages?.length) page.append(el("p", "", "No messages match your search."));
        if (cursor) page.append(btn("Newest", () => read(0), "link"));
        if (Page.Next) page.append(btn("Older messages", () => read(Page.Next), "link"));
      } finally {
        loading = false;
        run.disabled = back.disabled = false;
      }
    }
    search.onkeydown = (e) => {
      if (e.key === "Enter") {
        e.preventDefault();
        run.click();
      }
    };
    modal(
      "Find a message",
      el("p", "", source + " · " + folder),
      div("actions restore-filter", search, run),
      page,
      div("actions", back),
    );
    search.focus();
    return read(0);
  }
  folders.onchange = () => {
    selectedMessage = null;
    update();
  };
  const merge = el("input", "");
  merge.type = "checkbox";
  const choice = el("label", "restore-option", merge, "Merge missing messages into the original folders");
  const info = el("p", "");
  const confirm = btn(
    "Copy to recovery folder",
    () =>
      submit("restoreMail", {
        ID: job.ID,
        Target: targets.value,
        Folder: folders.value,
        MessageKey: selectedMessage?.Key,
        Merge: merge.checked,
      }),
    "primary",
  );
  function update() {
    if (selectedMessage) {
      selection.replaceChildren(
        el("strong", "", selectedMessage.Subject || "(No subject)"),
        el("small", "", selectedMessage.From || "Unknown sender"),
        btn(
          "Clear selection",
          () => {
            selectedMessage = null;
            update();
          },
          "link",
        ),
      );
    } else {
      selection.replaceChildren(find);
    }
    choice.hidden = targets.value !== source;
    if (choice.hidden) merge.checked = false;
    confirm.disabled = !targets.value;
    confirm.textContent = selectedMessage
      ? merge.checked
        ? "Merge one message"
        : "Copy one message"
      : merge.checked
        ? "Merge missing messages"
        : "Copy to recovery folder";
    info.textContent = merge.checked
      ? "Add missing messages to their original folders. Existing messages and flags stay unchanged."
      : "Keep the recovered messages in a separate folder. Existing mail stays in place. If the same copy is already there, TheBackup checks it instead of importing it again.";
  }
  merge.onchange = targets.onchange = update;
  const point = state.Points?.find((p) => p.ID === job.Point);
  overview();
}
async function databases(point, Engine) {
  const seq = ++browseID;
  const title = partLabels[Engine] + " databases";
  const format = Engine === "postgres" ? "PostgreSQL archive" : "SQL";
  modal(title, el("p", "", "Reading the recovery point…"));
  const { Entries } = await api("databases", { ID: point.ID, Engine });
  if (seq !== browseID || !$("dialog").open) return;
  const list = div("database-list");
  for (const n of Entries || []) {
    const data = { ID: point.ID, Path: n.Path.slice(1) };
    const name = n.Name.replace(/\.(?:sql|tar)(?:\.gz)?$/, "");
    list.append(
      div(
        "row",
        div(
          "grow",
          el("strong", "", name),
          el("small", "", bytes(n.Size) + " · " + format + (n.Name.endsWith(".gz") ? " · gzip" : "")),
        ),
        div(
          "actions",
          ...(resellerCan(Engine + "Download")
            ? [btn("Download", () => confirmTask("downloadDatabase", data, point), "", "down")]
            : []),
          ...(resellerCan(Engine + "Restore")
            ? [
                btn(
                  "Restore a copy",
                  () => confirmTask("restoreDatabase", data, point),
                  "primary",
                  "database",
                ),
              ]
            : []),
          ...(isAdmin() || (Engine === "mysql" ? state.MySQLReplace : state.PostgresReplace)
            ? [btn("Prepare replacement", () => prepareDatabaseSwitch(point, Engine, name, data))]
            : []),
        ),
      ),
    );
  }
  if (!Entries?.length)
    list.append(
      el("p", "", "No supported " + partLabels[Engine] + " dumps were found in this recovery point."),
    );
  modal(title, el("p", "", active.Name + " · " + when(point.Time) + " · " + point.ID.slice(0, 8)), list);
}
async function browse(point, path) {
  const seq = ++browseID;
  modal("Browse files", el("p", "", "Loading " + path + "…"));
  const { Entries } = await api("browse", { ID: point.ID, Path: path });
  if (seq !== browseID || !$("dialog").open) return;
  const trail = div("trail");
  if (isAdmin())
    trail.append(btn(active.Directory ? "Directory" : "Account package", () => browse(point, ""), "link"));
  const parts = path ? path.split("/") : [];
  parts.forEach((s, i) => {
    if (i || isAdmin()) trail.append("/");
    trail.append(
      i === parts.length - 1 ? s : btn(s, () => browse(point, parts.slice(0, i + 1).join("/")), "link"),
    );
  });
  const files = div("");
  files.id = "files";
  const search = el("input", "");
  search.id = "search";
  search.type = "search";
  search.placeholder = "Filter this folder";
  search.setAttribute("aria-label", "Filter this folder");
  const entries = Entries || [];
  function draw() {
    files.replaceChildren();
    const matches = entries.filter((n) => n.Name.toLowerCase().includes(search.value.toLowerCase()));
    let cursor = 0;
    function more() {
      const end = Math.min(matches.length, cursor + 100);
      for (; cursor < end; cursor++) {
        const n = matches[cursor],
          dir = n.Type === "dir",
          p = n.Path.slice(1);
        const tools = div("actions");
        if (dir || n.Type === "file") {
          for (const [action, label] of [
            ["download", "Download"],
            ["copy", "Restore"],
          ]) {
            if (
              action === "download"
                ? resellerCan("download")
                : canRecoverHome(point, p) && (p === "homedir" || p.startsWith("homedir/"))
            )
              tools.append(btn(label, () => confirmTask(action, { ID: point.ID, Path: p }, point)));
          }
        }
        files.append(
          div(
            "row",
            icon(dir ? "folder" : "file"),
            div(
              "grow",
              dir ? btn(n.Name, () => browse(point, p), "link") : el("strong", "", n.Name),
              el("small", "", n.Type === "file" ? bytes(n.Size) : dir ? "Folder" : n.Type),
            ),
            tools,
          ),
        );
      }
      if (cursor < matches.length) {
        const b = btn(
          "Show more",
          () => {
            b.remove();
            more();
          },
          "link",
        );
        files.append(b);
      }
    }
    more();
    if (!matches.length)
      files.append(el("p", "", entries.length ? "No matching files." : "This folder is empty."));
  }
  search.oninput = draw;
  draw();
  modal("Browse files", el("p", "", when(point.Time) + " · " + active.Name), trail, search, files);
}
function download(id, extra = {}) {
  const form = el("form", "");
  form.method = "post";
  form.action = location.pathname;
  for (const [name, value] of Object.entries({ id, account: active.Name, session: sessionToken, ...extra })) {
    const input = el("input", "");
    input.type = "hidden";
    input.name = name;
    input.value = value;
    form.append(input);
  }
  document.body.append(form);
  form.submit();
  form.remove();
}
window.addEventListener("pagehide", () => {
  if (sessionToken)
    fetch(location.pathname, {
      method: "POST",
      keepalive: true,
      headers: { "Content-Type": "application/json", "X-TheBackup": "1" },
      body: JSON.stringify({ Action: "mfaLock", Session: sessionToken }),
    }).catch(() => {});
  rememberSession();
  clearAccount();
});
window.addEventListener("pageshow", (e) => {
  if (e.persisted) load().catch(report);
});
load().catch(report);
