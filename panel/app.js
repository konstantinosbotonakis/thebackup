"use strict";
const $ = (id) => document.getElementById(id);
const art = {
  history: "M3 11a9 9 0 1 1 2 7M3 5v6h6M12 7v5l3 2",
  accounts:
    "M3 20v-2a5 5 0 0 1 5-5h3a5 5 0 0 1 5 5v2M14 7a4 4 0 1 1-8 0 4 4 0 0 1 8 0M17 4q6 3 0 6M18 14q4 1 3 6",
  activity: "M2 12h5l3-9 4 18 3-9h5",
  policy: "M4 6h8m4 0h4M4 18h4m4 0h8M14 4v4M10 16v4M4 12h3m4 0h9M9 10v4",
  lock: "M5 10h14v11H5zM8 10V7a4 4 0 0 1 8 0v3M12 14v3",
  plus: "M12 5v14M5 12h14",
  folder: "M3 5h7l2 3h9v12H3z",
  file: "M6 3h8l4 4v14H6zM14 3v5h4",
  arrow: "M5 12h14m-6-6 6 6-6 6",
  check: "M4 12l5 5L20 6",
  mail: "M3 5h18v14H3zM3 6l9 7 9-7",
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
  compact: "Reclaim storage",
  sync: "Sync copies",
  index: "Refresh catalogue",
  check: "Integrity check",
  backup: "On-demand backup",
  scheduled: "Scheduled backup",
  copy: "Restore a copy",
  previewFiles: "Preview file restore",
  applyFiles: "Restore to original location",
  undoFiles: "Undo file restore",
  download: "Prepare download",
  downloadDatabase: "Download SQL dump",
  restoreDatabase: "Restore database copy",
  prepareMail: "Read mailbox backup",
  restoreMail: "Recover messages",
};
const tabs = { accounts: "Accounts", history: "Recovery points", activity: "Activity", policy: "Settings" };
let accounts = [],
  active,
  state,
  tab = "",
  timer,
  revision = 0,
  browseID = 0;
const isAdmin = () => active?.Role === "Administrator";
const working = () => ["Running", "Queued"].includes(state?.Jobs?.[0]?.State);
async function api(Action, data = {}, Account = active?.Name) {
  const response = await fetch(location.pathname, {
    method: "POST",
    headers: { "Content-Type": "application/json", "X-TheBackup": "1" },
    body: JSON.stringify({ Action, Account, ...data }),
  });
  if (!response.ok) {
    const reason = await response.text();
    throw new Error(reason.length < 150 ? reason : "Request failed. Refresh the page to try again.");
  }
  return response.json();
}
function notice(text = "", bad = false) {
  $("notice").className = bad ? "bad" : "";
  $("notice").replaceChildren(text);
}
function report(err) {
  if ($("dialog").open) $("dialog").close();
  $("view").setAttribute("aria-busy", "false");
  notice(err.message || "Unable to reach the backup service.", true);
  $("notice").append(btn("Refresh", () => load(), "link"));
}
async function load(name = active?.Name, next = tab) {
  clearTimeout(timer);
  const seq = ++revision;
  $("view").setAttribute("aria-busy", "true");
  const list = (await api("list")).Accounts || [];
  if (seq !== revision) return;
  accounts = list;
  const chosen = list.find((a) => a.Name === name) || list[0];
  const detail = chosen ? (await api("status", {}, chosen.Name)).State : null;
  if (seq !== revision) return;
  state = detail;
  active = chosen;
  tab = next || (accounts.length > 1 ? "accounts" : "history");
  if (tab === "policy" && !isAdmin()) tab = "history";
  $("account").hidden = !active;
  $("account").replaceChildren(...list.map((a) => new Option(a.Name, a.Name, false, a === chosen)));
  $("role").textContent = active?.Role || "Administrator";
  render();
}
$("account").onchange = () => {
  notice();
  load($("account").value, "history").catch(report);
};
function render() {
  clearTimeout(timer);
  $("view").setAttribute("aria-busy", "false");
  $("nav").replaceChildren();
  for (const [key, title] of Object.entries(tabs)) {
    if (
      (key === "accounts" && accounts.length < 2 && !isAdmin()) ||
      (key === "policy" && !isAdmin()) ||
      !active
    )
      continue;
    const b = btn(
      title,
      () => {
        notice();
        tab = key;
        render();
      },
      "",
      key,
    );
    if (tab === key) b.setAttribute("aria-current", "page");
    $("nav").append(b);
  }
  document.title = (tabs[tab] || "Accounts") + " · TheBackup";
  $("view").replaceChildren();
  if (!active) {
    empty(
      "Enrol your first account",
      "Choose a cPanel account and a storage destination. TheBackup creates a separate encrypted repository for the account.",
    );
    $("view")
      .querySelector(".empty")
      .append(btn("Enrol account", enrol, "primary", "plus"));
    return;
  }
  ({ history: points, activity: jobs, accounts: overview, policy: settings })[tab]();
  if ((working() && tab !== "policy") || (tab === "accounts" && accounts.some((a) => a.Active))) {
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
function points() {
  const list = state.Points || [],
    last = list[0];
  const actions = [btn("Refresh", () => load())];
  if (list.length > 1) actions.push(btn("Compare", () => compare(list), "", "activity"));
  if (isAdmin() || state.OnDemand)
    actions.push(btn("Back up now", () => confirmTask("backup"), "primary", "plus"));
  head(
    "Recovery points",
    active.Directory
      ? "Browse saved files for " + active.Name + "."
      : "Browse saved files or recover a separate copy for " + active.Name + ".",
    ...actions,
  );
  if (working())
    $("view").append(
      btn(
        labels[state.Jobs[0].Action] + " · " + state.Jobs[0].State + " · view activity",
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
      metric("Last backup", when(last?.Time), "history"),
      metric("Latest backup size", last ? bytes(last.Bytes) : "No snapshot", "folder"),
      metric("Encrypted storage", active.Destination, "lock"),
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
        div("stamp", el("strong", "", when(p.Time)), el("small", "", p.ID.slice(0, 12))),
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
          btn("Browse files", () => browse(p, active.Directory ? "" : "homedir"), "", "folder"),
          ...(!active.Directory && (isAdmin() || state.MailRecovery)
            ? [btn("Email", () => mailboxes(p), "", "mail")]
            : []),
          ...(!active.Directory && (isAdmin() || state.DatabaseRecovery)
            ? [btn("Databases", () => databases(p), "", "database")]
            : []),
          ...(active.Directory
            ? []
            : [
                btn(
                  "Restore",
                  () => confirmTask("copy", { ID: p.ID, Path: "homedir" }, p),
                  "primary",
                  "history",
                ),
              ]),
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
      input.append(new Option(when(p.Time) + " · " + p.ID.slice(0, 8), p.ID));
  }
  earlier.selectedIndex = 1;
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
        const restore = !active.Directory && (c.Modifier === "-" || c.Modifier === "M");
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
  const { Candidates, Destinations } = await api("discover");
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
  who.onchange = () => {
    share.checked = false;
    const owner = Candidates[who.selectedIndex].Reseller;
    grant.hidden = !owner;
    grant.replaceChildren(share, "Give reseller " + owner + " access to this account’s home backups");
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
    await api("enrol", { Destination: dest.value, Reseller: share.checked }, name);
    $("dialog").close();
    await load(name, "policy");
    notice("Enrolled " + name + ". Update the recovery vault before starting backups.");
  }
  modal(
    "Enrol account",
    div("settings", el("label", "", "Account", who), el("label", "", "Destination", dest), grant, details),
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
    ...(isAdmin() ? [btn("Enrol account", enrol, "primary", "plus")] : []),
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
    empty: "No backup",
    stale: "Over 24 hours old",
    busy: "In progress",
    failed: "Last operation failed",
  })) {
    filter.append(new Option(text, key, false, key === filterState));
  }
  const chosen = () => accounts.filter((a) => selected.has(a.Name)).map((a) => a.Name);
  const action = btn("Manage selected", () => batch(chosen()), "primary");
  const pick = btn("Select visible", () => {
    const targets = visible().filter((a) => !a.Active);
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
          empty: !a.Latest,
          stale: a.Latest && Date.now() - Date.parse(a.Latest.Time) > 86400000,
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
      check.checked = selected.has(a.Name);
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
                a.Count +
                (a.Count === 1 ? " recovery point" : " recovery points"),
            ),
          ),
          div(
            "stamp",
            el(
              "strong",
              a.Failed ? "bad" : "",
              a.Active
                ? "In progress"
                : a.Failed
                  ? "Last operation failed"
                  : a.Latest
                    ? "Latest backup"
                    : "No backup",
            ),
            el("small", "", when(a.Latest?.Time)),
          ),
          btn("Open", () => load(a.Name, "history"), "", "arrow"),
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
      "The service runs two accounts at a time. Busy accounts are skipped. A full integrity check reads all stored data.",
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
      ["Failed", "Cancelled", "Interrupted"].includes(j.State) &&
      ["backup", "scheduled", "check"].includes(j.Action)
    ) {
      tools.append(btn("Retry", () => confirmTask(j.Action === "check" ? "check" : "backup")));
    }
    if (j.CanRestoreMail) tools.append(btn("Choose messages", () => mailReview(j), "primary", "mail"));
    if (j.CanReview) tools.append(btn("Review changes", () => fileReview(j), "primary", "history"));
    if (j.CanUndo) tools.append(btn("Undo restore", () => confirmUndo(j), "", "history"));
    if (j.CanCancel && ["Running", "Queued"].includes(j.State))
      tools.append(btn("Cancel", () => confirmTask("cancel", { ID: j.ID })));
    if (
      j.CanFetch &&
      ["download", "downloadDatabase"].includes(j.Action) &&
      j.State === "Completed" &&
      Date.now() - Date.parse(j.Finished) < 1800000
    ) {
      tools.append(btn("Download", () => download(j.ID), "primary", "down"));
    }
    const msg = j.Action === "copy" && j.Result ? " · ~/" + j.Result : j.Path ? " · " + j.Path : "";
    rows.append(
      div(
        "row",
        div(
          "",
          el("strong", "", labels[j.Action]),
          el("small", "", when(j.Created) + " · " + j.ID.slice(0, 12) + msg),
          ...(j.Action === "restoreDatabase" && j.Result ? [databaseResult(j)] : []),
          ...((j.Action === "prepareMail" || j.Action === "restoreMail") && j.Path ? [mailResult(j)] : []),
          ...(j.Action === "applyFiles" && j.Result && j.CanUndo
            ? [el("small", "", "Previous files · ~/" + j.Result)]
            : []),
          ...(j.State === "Conflict" && j.Action !== "restoreMail"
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
              : "Partial · secondary copy failed"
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
  if (job.State === "Completed") {
    result.append(
      el(
        "small",
        "ok",
        job.Tables.toLocaleString() +
          (job.Tables === 1 ? " table" : " tables") +
          " restored. Review the copy in phpMyAdmin.",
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
  modal(
    "Recovery point details",
    el("p", "", active.Name + " · " + when(p.Time)),
    el("code", "", p.ID),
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
    ),
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      btn(
        "Save",
        async () => {
          await api("annotate", { ID: p.ID, Annotation: { Note: note.value, Pinned: pin.checked } });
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
  head("Settings", active.Name + " · backup policy");
  const clock = el("input", "");
  clock.type = "time";
  clock.value = state.Schedule;
  const rule = state.Calendar;
  const zone = el("input", "");
  zone.value = rule.Zone || "UTC";
  zone.required = true;
  const repeat = el("select", "");
  for (const hours of [0, 1, 2, 3, 4, 6, 8, 12]) {
    repeat.append(
      new Option(
        hours === 0 ? "Once" : hours === 1 ? "Every hour" : "Every " + hours + " hours",
        hours,
        false,
        hours === rule.EveryHours,
      ),
    );
  }
  const cycle = el("select", "");
  for (const [key, label] of [
    ["day", "Every day"],
    ["week", "Selected weekdays"],
    ["month", "Day of the month"],
  ]) {
    cycle.append(new Option(label, key));
  }
  cycle.value = rule.MonthDay ? "month" : rule.Weekdays ? "week" : "day";
  const month = el("input", "");
  month.type = "number";
  month.min = 1;
  month.max = 31;
  month.required = true;
  month.value = rule.MonthDay || 1;
  const dateInput = el("label", "", "Day", month, "Shorter months use their last day.");
  const days = div("actions");
  const weekdays = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"].map((day, i) => {
    const check = el("input", "");
    check.type = "checkbox";
    check.checked = !!(rule.Weekdays & (1 << i));
    days.append(el("label", "", check, day));
    return check;
  });
  cycle.onchange = () => {
    dateInput.hidden = cycle.value !== "month";
    days.hidden = cycle.value !== "week";
  };
  cycle.onchange();
  const email = el("input", "");
  email.type = "email";
  email.value = state.AlertEmail;
  email.autocomplete = "off";
  email.maxLength = 254;
  const allowed = el("input", "");
  allowed.type = "checkbox";
  allowed.checked = state.OnDemand;
  const mailRecovery = el("input", "");
  mailRecovery.type = "checkbox";
  mailRecovery.checked = state.MailRecovery;
  const databaseRecovery = el("input", "");
  databaseRecovery.type = "checkbox";
  databaseRecovery.checked = state.DatabaseRecovery;
  const originals = el("input", "");
  originals.type = "checkbox";
  originals.checked = state.OriginalRestore;
  const fields = {};
  const inputs = div("retention");
  for (const [key, max] of Object.entries({ Last: 10000, Daily: 3650, Weekly: 520, Monthly: 120 })) {
    const input = el("input", "");
    input.type = "number";
    input.min = 0;
    input.max = max;
    input.required = true;
    input.value = state.Retention[key];
    fields[key] = input;
    inputs.append(el("label", "", key, input));
  }
  async function save() {
    if (!clock.reportValidity() || Object.values(fields).some((i) => !i.reportValidity())) return;
    const Retention = Object.fromEntries(Object.entries(fields).map(([k, i]) => [k, i.valueAsNumber]));
    if (!zone.reportValidity() || (cycle.value === "month" && !month.reportValidity())) return;
    const Weekdays =
      cycle.value === "week" ? weekdays.reduce((bits, box, i) => bits | (box.checked ? 1 << i : 0), 0) : 0;
    if (cycle.value === "week" && !Weekdays) {
      notice("Select at least one weekday.", true);
      weekdays[0].focus();
      return;
    }
    const Calendar = {
      Zone: zone.value.trim(),
      MonthDay: cycle.value === "month" ? month.valueAsNumber : 0,
      EveryHours: Number(repeat.value),
      Weekdays,
    };
    if (!email.reportValidity()) return;
    const data = {
      Schedule: clock.value,
      OnDemand: allowed.checked,
      DatabaseRecovery: databaseRecovery.checked,
      MailRecovery: mailRecovery.checked,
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
    if (Object.values(Retention).every((n) => n === 0)) return commit();
    if (Retention.Last < 2) {
      fields.Last.focus();
      notice("Keep at least two recent backups or set every value to zero.", true);
      return;
    }
    modal(
      "Enable automatic expiry?",
      el(
        "p",
        "",
        "After a successful backup, TheBackup will remove unprotected recovery points outside these limits for " +
          active.Name +
          ". This cannot be undone.",
      ),
      el(
        "p",
        "",
        "Keep the last " +
          Retention.Last +
          " backups, plus " +
          Retention.Daily +
          " daily, " +
          Retention.Weekly +
          " weekly and " +
          Retention.Monthly +
          " monthly backups.",
      ),
      div(
        "actions",
        btn("Cancel", () => $("dialog").close()),
        btn("Save and enable expiry", commit, "primary"),
      ),
    );
  }
  $("view").append(
    div(
      "panel settings",
      el("h2", "", "Schedule"),
      div(
        "actions",
        el("label", "", "Start time", clock),
        btn(
          "Clear",
          () => {
            clock.value = "";
          },
          "link",
        ),
      ),
      el("p", "", "Leave the time empty to turn off scheduled backups."),
      el(
        "div",
        "actions",
        el("label", "", "Time zone", zone),
        btn(
          "Use my zone",
          () => {
            zone.value = Intl.DateTimeFormat().resolvedOptions().timeZone;
          },
          "link",
        ),
      ),
      el("label", "", "Run on", cycle),
      days,
      dateInput,
      el("label", "", "Repeat until midnight", repeat),
      ...(active.Directory
        ? []
        : [
            el("label", "", allowed, "Allow account and reseller backups once per hour"),
            el("label", "", originals, "Allow this account to restore files to their original locations"),
            el(
              "p",
              "",
              "This allows the account and its applications to replace live files after a preview. Resellers retain copy-only access.",
            ),
            el("label", "", mailRecovery, "Allow the account to recover email"),
            el(
              "p",
              "",
              "Account users and their applications can copy messages to another mailbox on this account or merge missing messages into the original mailbox.",
            ),
            el("label", "", databaseRecovery, "Allow the account to download and restore MySQL backups"),
            el(
              "p",
              "",
              "This also gives applications running as the account access to its SQL dumps. Resellers do not inherit this permission.",
            ),
          ]),
      el("h2", "", "Failure alerts"),
      el("label", "", "Email address", email),
      el(
        "p",
        "",
        "Leave blank to turn off alerts. Failed or partial jobs trigger at most one email per account each hour.",
      ),
      el("h2", "subhead", "Retention"),
      el(
        "p",
        "",
        "Set all values to zero to keep everything. Otherwise keep at least two recent backups. Each calendar window keeps its newest recovery point in UTC.",
      ),
      inputs,
      btn("Save settings", save, "primary"),
    ),
  );
  $("view").append(
    el("h2", "subhead", "Repository"),
    div(
      "panel settings",
      el("p", "", "Last full integrity check · " + when(state.Checked)),
      el("p", "", "Catalogue refreshed · " + when(state.Indexed)),
      div(
        "actions",
        btn("Refresh catalogue", () => submit("index", {})),
        btn("Check all data", () => confirmTask("check")),
        btn("Reclaim storage", () => confirmTask("compact")),
        ...(active.Copies?.length ? [btn("Sync copies", () => confirmTask("sync"))] : []),
      ),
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
};
function confirmTask(action, data = {}, point) {
  if (
    action === "copy" &&
    !active.Directory &&
    (isAdmin() || state.OriginalRestore) &&
    data.Path !== "homedir/mail" &&
    !data.Path.startsWith("homedir/mail/")
  ) {
    modal(
      "Restore files",
      el("p", "", active.Name + " · " + when(point.Time)),
      el("code", "", data.Path),
      div(
        "restore-choice",
        el("h3", "", "Separate copy"),
        el("p", "", "Write to a new folder in this account’s home directory. Existing files stay in place."),
        btn("Restore a copy", () => submit("copy", data), "primary", "folder"),
      ),
      div(
        "restore-choice",
        el("h3", "", "Original location"),
        el(
          "p",
          "",
          "Compare this backup with the current files. Review the differences in Activity before changing anything." +
            (data.Path === "homedir" ? " Use Email to recover messages separately." : ""),
        ),
        btn("Prepare preview", () => submit("previewFiles", data), "", "history"),
      ),
    );
    return;
  }
  const details = {
    backup: [
      "Back up " + active.Name + "?",
      active.Directory
        ? "This saves the configured server directory."
        : "This queues a full account capture. Only new blocks are added to storage.",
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
    copy: [
      "Restore a separate copy?",
      "TheBackup writes to a new folder in the selected account’s home directory. Existing files stay in place. The copy skips links and special files.",
      "Restore a copy",
    ],
    restoreDatabase: [
      "Restore a database copy?",
      "TheBackup creates a new database for " +
        active.Name +
        ". The current database and its users stay unchanged. The copy counts towards the account’s database limit.",
      "Create database copy",
    ],
    downloadDatabase: [
      "Prepare SQL download?",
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
  await api(action, data);
  $("dialog").close();
  notice();
  await load(active.Name, "activity");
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
async function databases(point) {
  const seq = ++browseID;
  modal("MySQL databases", el("p", "", "Reading the recovery point…"));
  const { Entries } = await api("databases", { ID: point.ID });
  if (seq !== browseID || !$("dialog").open) return;
  const list = div("database-list");
  for (const n of Entries || []) {
    const data = { ID: point.ID, Path: n.Path.slice(1) };
    const name = n.Name.replace(/\.sql(?:\.gz)?$/, "");
    list.append(
      div(
        "row",
        div(
          "grow",
          el("strong", "", name),
          el("small", "", bytes(n.Size) + (n.Name.endsWith(".gz") ? " · Compressed SQL" : " · SQL")),
        ),
        div(
          "actions",
          btn("Download", () => confirmTask("downloadDatabase", data, point), "", "down"),
          btn("Restore a copy", () => confirmTask("restoreDatabase", data, point), "primary", "database"),
        ),
      ),
    );
  }
  if (!Entries?.length)
    list.append(el("p", "", "No supported MySQL dumps were found in this recovery point."));
  modal(
    "MySQL databases",
    el("p", "", active.Name + " · " + when(point.Time) + " · " + point.ID.slice(0, 8)),
    list,
  );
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
            if (action === "download" || (!active.Directory && (p === "homedir" || p.startsWith("homedir/"))))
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
function download(id) {
  const form = el("form", "");
  form.method = "post";
  form.action = location.pathname;
  for (const [name, value] of Object.entries({ id, account: active.Name })) {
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
load().catch(report);
