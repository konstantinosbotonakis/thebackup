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
  index: "Refresh catalogue",
  check: "Integrity check",
  backup: "On-demand backup",
  scheduled: "Scheduled backup",
  copy: "Restore a copy",
  download: "Prepare download",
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
    if ((key === "accounts" && accounts.length < 2) || (key === "policy" && !isAdmin()) || !active) continue;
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
      "Use the server command line to set up a private repository and key for each account.",
    );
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
    "Browse saved files or recover a separate copy for " + active.Name + ".",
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
      metric("Latest account size", last ? bytes(last.Bytes) : "No snapshot", "folder"),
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
          btn("Browse files", () => browse(p, "homedir"), "", "folder"),
          btn("Restore", () => confirmTask("copy", { ID: p.ID, Path: "homedir" }, p), "primary", "history"),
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
    output.textContent = "Comparing home directories…";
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
        const restore = c.Modifier === "-" || c.Modifier === "M";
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
function overview() {
  head(
    "Accounts",
    "Accounts you can manage on this server.",
    btn("Refresh", () => load()),
  );
  const rows = div("panel");
  for (const a of accounts)
    rows.append(
      div(
        "row",
        div(
          "",
          el("strong", "", a.Name),
          el(
            "small",
            "",
            a.Destination + " · " + a.Count + (a.Count === 1 ? " recovery point" : " recovery points"),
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
  $("view").append(rows);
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
    if (j.CanCancel && ["Running", "Queued"].includes(j.State))
      tools.append(btn("Cancel", () => confirmTask("cancel", { ID: j.ID })));
    if (
      j.CanFetch &&
      j.Action === "download" &&
      j.State === "Completed" &&
      Date.now() - Date.parse(j.Finished) < 1800000
    ) {
      tools.append(btn("Download", () => download(j.ID), "primary", "down"));
    }
    const msg = j.Action === "copy" && j.Result ? " · ~/" + j.Result : j.Path ? " · " + j.Path : "";
    rows.append(
      div(
        "row",
        div("", el("strong", "", labels[j.Action]), el("small", "", when(j.Created) + msg)),
        el(
          "strong",
          ["Failed", "Partial"].includes(j.State) ? "bad" : j.State === "Completed" ? "ok" : "",
          j.State === "Partial" ? "Partial · links or special files skipped" : j.State,
        ),
        tools,
      ),
    );
  }
  $("view").append(rows);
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
    btn("Browse account package", () => browse(p, ""), "link", "folder"),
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
  head("Settings", active.Name + " · daily backup policy");
  const clock = el("input", "");
  clock.type = "time";
  clock.value = state.Schedule;
  const allowed = el("input", "");
  allowed.type = "checkbox";
  allowed.checked = state.OnDemand;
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
    const data = { Schedule: clock.value, OnDemand: allowed.checked, Retention };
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
        el("label", "", "Daily at (UTC)", clock),
        btn(
          "Clear",
          () => {
            clock.value = "";
          },
          "link",
        ),
      ),
      el("p", "", "Leave the time empty to turn off scheduled backups."),
      el("label", "", allowed, "Allow account and reseller backups once per hour"),
      el("h2", "", "Retention"),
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
  const details = {
    backup: [
      "Back up " + active.Name + "?",
      "This queues a full account capture. Only new blocks are added to storage.",
      "Start backup",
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
async function browse(point, path) {
  const seq = ++browseID;
  modal("Browse files", el("p", "", "Loading " + path + "…"));
  const { Entries } = await api("browse", { ID: point.ID, Path: path });
  if (seq !== browseID || !$("dialog").open) return;
  const trail = div("trail");
  if (isAdmin()) trail.append(btn("Account package", () => browse(point, ""), "link"));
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
            if (action === "download" || p === "homedir" || p.startsWith("homedir/"))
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
