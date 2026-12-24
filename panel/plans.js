// Monday first. The numbers match the service's weekday bits.
const weekdayOrder = [1, 2, 3, 4, 5, 6, 0];
const weekdayNames = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];
const everyDay = 127,
  workdays = 62;
const browserZone = () => Intl.DateTimeFormat().resolvedOptions().timeZone;

// The schedule reads as a sentence. Clicking a day changes the sentence.
function calendarEditor(at = "", rule = {}, required = false) {
  const clock = el("input", "");
  clock.type = "time";
  clock.value = at || "02:00";
  clock.required = true;
  clock.setAttribute("aria-label", "Start time");
  const zone = el("input", "");
  zone.value = rule.Zone || (at ? "UTC" : browserZone());
  zone.required = true;
  zone.spellcheck = false;
  zone.setAttribute("aria-label", "Time zone");
  const zones = el("datalist", "", ...Intl.supportedValuesOf("timeZone").map((name) => new Option(name)));
  zones.id = "zones-" + Math.random().toString(36).slice(2);
  zone.setAttribute("list", zones.id);
  const cycle = groupSelect(
    {
      ...(required ? {} : { off: "only when I ask" }),
      day: "every day",
      week: "on chosen days",
      month: "every month on day",
    },
    !at && !required ? "off" : rule.MonthDay ? "month" : rule.Weekdays ? "week" : "day",
  );
  cycle.setAttribute("aria-label", "How often");
  const month = queueNumber(rule.MonthDay || 1, 1, 31);
  month.setAttribute("aria-label", "Day of the month");
  const repeat = groupSelect(
    Object.fromEntries(
      [0, 1, 2, 3, 4, 6, 8, 12].map((h) => [
        h,
        h === 0 ? "No, once is enough" : h === 1 ? "Every hour" : "Every " + h + " hours",
      ]),
    ),
    rule.EveryHours || 0,
  );
  const boxes = weekdayNames.map((name, i) => {
    const box = el("input", "");
    box.type = "checkbox";
    box.checked = !!((rule.Weekdays || everyDay) & (1 << i));
    box.onchange = () => {
      cycle.value = boxes.every((b) => b.checked) ? "day" : "week";
      update();
    };
    return box;
  });
  const setDays = (bits) => boxes.forEach((box, i) => (box.checked = !!(bits & (1 << i))));
  const strip = div(
    "week-strip",
    ...weekdayOrder.map((i) => el("label", "", boxes[i], el("span", "", weekdayNames[i]))),
  );
  strip.setAttribute("role", "group");
  strip.setAttribute("aria-label", "Days");
  const time = el("span", "", " at ", clock),
    note = el("small", "muted", "Months without this day use their last day."),
    extra = div(
      "schedule-extra",
      el("label", "", "Repeat until midnight", repeat),
      el("label", "", "Time zone", zone, zones),
    );
  function update() {
    const mode = cycle.value;
    month.hidden = note.hidden = mode !== "month";
    strip.hidden = !["day", "week"].includes(mode);
    time.hidden = extra.hidden = mode === "off";
  }
  cycle.onchange = () => {
    if (cycle.value === "day") setDays(everyDay);
    if (cycle.value === "week" && boxes.every((b) => b.checked)) setDays(workdays);
    update();
  };
  update();
  const element = div(
    "calendar-editor",
    el("p", "sentence", required ? "Run " : "Back up ", cycle, " ", month, time, "."),
    strip,
    note,
    extra,
  );
  function read() {
    const mode = cycle.value,
      off = mode === "off";
    if (!off && !clock.reportValidity()) return;
    zone.setCustomValidity("");
    if (!off && (!zone.reportValidity() || (mode === "month" && !month.reportValidity()))) return;
    try {
      new Intl.DateTimeFormat("en", { timeZone: zone.value.trim() });
    } catch {
      zone.setCustomValidity("Enter a time zone such as Europe/Athens.");
      zone.reportValidity();
      zone.oninput = () => zone.setCustomValidity("");
      return;
    }
    const Weekdays = mode === "week" ? boxes.reduce((bits, box, i) => bits | (box.checked ? 1 << i : 0), 0) : 0;
    if (mode === "week" && !Weekdays) {
      notice("Select at least one day.", true);
      boxes[1].focus();
      return;
    }
    return {
      At: off ? "" : clock.value,
      Calendar: {
        Zone: zone.value.trim(),
        MonthDay: mode === "month" ? month.valueAsNumber : 0,
        EveryHours: off ? 0 : Number(repeat.value),
        Weekdays,
      },
    };
  }
  return { element, read };
}

const keepPresets = {
  weeks: {
    title: "Two weeks",
    note: "One a day",
    text: "Go back to any of the last 14 days.",
    keep: { Last: 2, Daily: 14, Weekly: 0, Monthly: 0 },
  },
  month: {
    title: "A month",
    note: "Daily, then weekly",
    text: "Go back to any of the last 14 days, then one a week up to a month.",
    keep: { Last: 2, Daily: 14, Weekly: 5, Monthly: 0 },
  },
  quarter: {
    title: "Three months",
    note: "Daily, then weekly",
    text: "Go back to any of the last 30 days, then one a week up to three months.",
    keep: { Last: 2, Daily: 30, Weekly: 13, Monthly: 0 },
  },
  all: {
    title: "Everything",
    note: "Never remove",
    text: "Nothing is removed automatically. Storage keeps growing.",
    keep: { Last: 0, Daily: 0, Weekly: 0, Monthly: 0 },
  },
  custom: {
    title: "Exact numbers",
    note: "Choose yourself",
    text: "Keep at least two recent backups. The daily, weekly and monthly counts each keep the newest backup of that period, in UTC.",
  },
};
function retentionEditor(values = {}, currentDays = 0) {
  const fields = {};
  const inputs = div("retention");
  for (const [key, max] of Object.entries({ Last: 10000, Daily: 3650, Weekly: 520, Monthly: 120 })) {
    const input = el("input", "");
    input.type = "number";
    input.min = 0;
    input.max = max;
    input.required = true;
    input.value = values[key] || 0;
    fields[key] = input;
    inputs.append(el("label", "", key === "Last" ? "Most recent" : key, input));
  }

  const days = queueNumber(currentDays, currentDays, 36500);
  const scope = el("small", "muted");
  scope.setAttribute("role", "status");
  const ack = el("input", "");
  ack.type = "checkbox";
  const consent = el(
    "label",
    "lock-consent",
    ack,
    "I understand this job can extend storage charges and the period cannot be reduced.",
  );
  const lock = div("plan-lock", el("label", "", "Require S3 Object Lock (days)", days), scope, consent);
  function updateLock() {
    const horizon = Math.max(
      fields.Daily.valueAsNumber,
      fields.Weekly.valueAsNumber * 7,
      fields.Monthly.valueAsNumber * 31,
    );
    const minimum = Math.max(currentDays, 1, Math.ceil((horizon * 6) / 5));
    const requested = days.valueAsNumber;
    days.setCustomValidity(
      requested > 0 && requested < minimum ? "Choose at least " + minimum + " days." : "",
    );
    scope.textContent =
      requested > 0
        ? "Minimum " +
          minimum +
          " days. Calendar retention includes a 20% buffer. Last counts recovery points. Each account needs an active Compliance destination. Shared files keep the longest required period."
        : "Zero uses the destination settings. Enter a period to require a protected S3 copy for every account in this job.";
    consent.hidden = !(requested > currentDays);
    ack.checked = false;
  }
  inputs.oninput = days.oninput = updateLock;
  updateLock();
  function read() {
    if (!days.reportValidity()) return;
    if (!consent.hidden && !ack.checked) {
      notice("Confirm the Object Lock period before saving.", true);
      ack.focus();
      return;
    }
    if (Object.values(fields).some((i) => !i.reportValidity())) return;
    const value = Object.fromEntries(Object.entries(fields).map(([k, i]) => [k, i.valueAsNumber]));
    if (Object.values(value).some((n) => n > 0) && value.Last < 2) {
      fields.Last.focus();
      notice("Keep at least two recent backups or set every value to zero.", true);
      return;
    }
    return value;
  }
  // The same numbers as a plain choice.
  const text = el("p", "");
  text.setAttribute("role", "status");
  const matches = (keep) => Object.entries(keep).every(([key, n]) => (values[key] || 0) === n);
  const start = Object.keys(keepPresets).find((k) => keepPresets[k].keep && matches(keepPresets[k].keep)) || "custom";
  const pick = (key) => {
    const preset = keepPresets[key];
    text.textContent = preset.text;
    inputs.hidden = !!preset.keep;
    for (const [name, n] of Object.entries(preset.keep || {})) fields[name].value = n;
    updateLock();
  };
  const cards = div(
    "keep",
    ...Object.entries(keepPresets).map(([key, preset]) => {
      const input = el("input", "");
      input.type = "radio";
      input.name = "keep";
      input.checked = key === start;
      input.onchange = () => pick(key);
      return el("label", "", input, el("strong", "", preset.title), el("small", "", preset.note));
    }),
  );
  cards.setAttribute("role", "radiogroup");
  cards.setAttribute("aria-label", "How long to keep backups");
  const choices = () => {
    pick(start);
    return [cards, text, inputs];
  };
  return { inputs, choices, read, lock, lockDays: () => days.valueAsNumber };
}
function saveWithRetention(Retention, label, commit, shared = false) {
  if ((!shared && state.ExpiryHold) || Object.values(Retention).every((n) => n === 0)) return commit();
  modal(
    "Remove older backups automatically?",
    el(
      "p",
      "",
      "After each successful backup, TheBackup removes unprotected backups outside these limits for " +
        label +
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
      btn("Save and remove older backups", commit, "primary"),
    ),
  );
}

const partLabels = {
  account: "Full account",
  directory: "Server directory",
  home: "Home files",
  mail: "Email messages",
  mailboxes: "Mailbox settings",
  forwarders: "Email forwarders",
  defaultAddresses: "Default addresses",
  globalFilters: "Global email filters",
  mailboxFilters: "Mailbox filters",
  mysql: "MySQL / MariaDB",
  mysqlUsers: "MySQL / MariaDB users",
  postgres: "PostgreSQL",
  postgresUsers: "PostgreSQL users",
  dns: "DNS zones",
  ssl: "SSL files",
  cron: "Cron jobs",
  ftp: "FTP accounts",
  settings: "Account settings",
};
const skippedMail = "Excludes Trash, Spam, Junk and Drafts";
const pointPart = (p, part) => !p.Partial || p.Parts.includes("account") || p.Parts.includes(part);
const pointFiles = (p) => ["home", "mail", "directory"].some((part) => pointPart(p, part));
const pointGroup = (p) => (p.Partial ? p.Group : "complete");
function pointLabel(p) {
  const plan = state.Plans?.find((item) => item.ID === p.PlanID);
  const planName = plan?.Name || (p.PlanID && state.Jobs?.find((job) => job.PlanID === p.PlanID)?.PlanName);
  const parts = p.Parts?.map((k) => partLabels[k]).join(", ");
  const contents = p.Partial
    ? p.Parts.includes("account")
      ? "Filtered account"
      : parts
    : active.Directory
      ? "Server directory"
      : "Full account";
  const counts = p.SelectedDatabases
    ? p.SelectedDatabases + " included, " + p.SkippedDatabases + " skipped by database filters"
    : null;
  const format = p.Archive
    ? p.Archive.Snapshot
      ? backupFormat(p.Archive.Format) + " · " + bytes(p.Archive.Bytes)
      : "Archive missing"
    : null;
  return [
    planName,
    p.Partial ? "Partial" : null,
    contents,
    p.ExcludeJunk ? skippedMail : null,
    counts,
    format,
  ]
    .filter(Boolean)
    .join(" · ");
}
function describeTime(t) {
  const rule = t.Calendar;
  const weekdays = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"].filter(
    (d, i) => rule.Weekdays & (1 << i),
  );
  const cycle = rule.MonthDay ? "Day " + rule.MonthDay : weekdays.join(", ") || "Daily";
  const freq =
    rule.EveryHours === 1 ? " · hourly" : rule.EveryHours ? " · every " + rule.EveryHours + " hours" : "";
  return cycle + " at " + t.At + " " + (rule.Zone || "UTC") + freq;
}
function describeScope(p) {
  const parts = p.Scope.Parts.map(
    (k) =>
      partLabels[k] +
      describeDatabaseRule(k === "mysql" ? p.Scope.MySQL : k === "postgres" ? p.Scope.Postgres : null),
  ).join(", ");
  const filtered = p.Scope.Include?.length || p.Scope.Exclude?.length || p.Scope.ExcludeJunk;
  const selection = filtered && p.Scope.Parts.includes("account") ? "Filtered account" : parts;
  return [
    filtered && !p.Scope.Parts.includes("account") ? "Filtered" : null,
    selection,
    p.LockDays ? "Object Lock · " + p.LockDays + " days" : null,
    p.Scope.ExcludeJunk ? skippedMail : null,
    backupFormat(p.Scope.Format),
  ]
    .filter(Boolean)
    .join(" · ");
}
function runPlan(p) {
  modal(
    "Run " + p.Name + "?",
    el("p", "", active.Name + " · " + describeScope(p)),
    el("p", "", "This run uses the job’s saved file rules and retention limits."),
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      btn("Start backup", () => submit("backup", { PlanID: p.ID }), "primary"),
    ),
  );
}
async function storePlan(Plan) {
  await api("savePlan", { PlanID: Plan.ID, Plan });
  $("dialog").close();
  await load(active.Name, "plans");
  notice("Backup job saved.");
}
function removePlan(p) {
  modal(
    "Remove " + p.Name + "?",
    el("p", "", "This removes the job and its schedules. Existing recovery points stay in storage."),
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      btn(
        "Remove job",
        async () => {
          await api("removePlan", { PlanID: p.ID });
          $("dialog").close();
          await load();
          notice("Backup job removed. Its backups are still available.");
        },
        "bad",
      ),
    ),
  );
}
async function copyPlan(p) {
  const seq = ++browseID;
  modal("Copy backup job", el("p", "", "Finding eligible destinations…"));
  const { PlanTargets: targets = [] } = await api("planTargets", { PlanID: p.ID });
  if (seq !== browseID || !$("dialog").open) return;
  if (!targets.length) {
    modal("Copy backup job", el("p", "", "No other enrolled targets are available for this job."));
    return;
  }
  const selected = new Set();
  const search = el("input", "");
  search.type = "search";
  search.placeholder = active.Directory ? "Directory name" : "Account or domain";
  search.setAttribute("aria-label", search.placeholder);
  function filter(key, label) {
    const input = el("select", "");
    input.setAttribute("aria-label", label);
    input.append(new Option(label, ""));
    for (const value of [...new Set(targets.map((a) => a[key]).filter(Boolean))].sort())
      input.append(new Option(value, value));
    input.onchange = draw;
    input.hidden = input.options.length === 1;
    return input;
  }
  const owner = filter("Owner", "All owners"),
    pack = filter("Package", "All packages");
  const list = div("plan-targets");
  const review = btn(
    "Review",
    () => {
      const Targets = [...selected];
      modal(
        "Copy " + p.Name + "?",
        el("p", "", describeScope(p)),
        el("p", "", Targets.join(", ")),
        ...(p.Scope.MySQL?.Names?.length || p.Scope.Postgres?.Names?.length
          ? [
              el(
                "p",
                "",
                "Database names use each account’s cPanel prefix. Accounts without a matching database are skipped.",
              ),
            ]
          : []),
        el(
          "p",
          "",
          "Each copy starts paused and uses the destination account’s own storage. Existing jobs are left in place.",
        ),
        div(
          "actions",
          btn("Back", pick),
          btn(
            "Create paused copies",
            async () => {
              const { Batch } = await api("copyPlan", { PlanID: p.ID, Targets });
              const failed = Batch.filter((item) => !item.Saved);
              modal(
                "Copy results",
                el(
                  "p",
                  "",
                  Batch.length -
                    failed.length +
                    " of " +
                    Batch.length +
                    " saved. Review the paths on each account before resuming the job.",
                ),
                ...failed.map((item) => el("p", "", item.Account + " · " + item.Reason)),
                btn("Done", () => $("dialog").close()),
              );
            },
            "primary",
          ),
        ),
      );
    },
    "primary",
  );
  function update() {
    review.disabled = !selected.size || selected.size > 200;
    review.textContent = "Review (" + selected.size + ")";
  }
  function visible() {
    const term = search.value.toLowerCase().trim();
    return targets.filter(
      (a) =>
        (!owner.value || a.Owner === owner.value) &&
        (!pack.value || a.Package === pack.value) &&
        [a.Name, a.Domain].some((v) => v?.toLowerCase().includes(term)),
    );
  }
  function draw() {
    list.replaceChildren();
    for (const a of visible()) {
      const check = el("input", "");
      check.type = "checkbox";
      check.checked = selected.has(a.Name);
      check.onchange = () => {
        if (check.checked) selected.add(a.Name);
        else selected.delete(a.Name);
        update();
      };
      list.append(el("label", "", check, [a.Name, a.Domain, a.Package].filter(Boolean).join(" · ")));
    }
    if (!list.children.length) list.append(el("p", "", "No matches."));
    update();
  }
  function pick() {
    modal(
      "Copy " + p.Name,
      el("p", "", "Select up to 200 destinations. Each copy starts paused."),
      div("actions filters", search, owner, pack),
      list,
      div(
        "actions",
        btn("Select visible", () => {
          selected.clear();
          visible().forEach((a) => selected.add(a.Name));
          draw();
        }),
        btn(
          "Clear",
          () => {
            selected.clear();
            draw();
          },
          "link",
        ),
        review,
      ),
    );
  }
  search.oninput = draw;
  draw();
  pick();
}
function planList() {
  head(
    "Backup jobs",
    "Manage additional backups for " + active.Name + ".",
    btn("New job", () => editPlan(), "primary", "plus"),
  );
  const rows = div("panel plan-rows");
  rows.append(
    div(
      "row",
      div(
        "grow",
        el("strong", "", "Default backup"),
        el(
          "small",
          "",
          (active.Directory ? "Server directory" : "Full account") + " · " + backupFormat(state.Format),
        ),
        el(
          "small",
          "",
          state.Schedule ? describeTime({ At: state.Schedule, Calendar: state.Calendar }) : "Manual only",
        ),
        ...(describeMonitor(state.Monitor) ? [el("small", "muted", describeMonitor(state.Monitor))] : []),
      ),
      div(
        "actions",
        btn("Run now", () => confirmTask("backup")),
        btn("Settings", () => {
          tab = "policy";
          render();
        }),
      ),
    ),
  );
  for (const p of state.Plans || []) {
    const details = div("grow", el("strong", "", p.Name), el("small", "", describeScope(p)));
    for (const time of p.Times || []) details.append(el("small", "", describeTime(time)));
    if (!p.Times?.length) details.append(el("small", "", "Manual only"));
    if (describeMonitor(p.Monitor)) details.append(el("small", "muted", describeMonitor(p.Monitor)));
    if (p.Priority || p.NoRetry)
      details.append(
        el(
          "small",
          "",
          [p.Priority && p.Priority + " priority", p.NoRetry && "Automatic retries off"]
            .filter(Boolean)
            .join(" · "),
        ),
      );
    if (p.Disabled) details.append(el("strong", "bad", "Paused"));
    rows.append(
      div(
        "row",
        details,
        div(
          "actions",
          ...(!p.Disabled ? [btn("Run now", () => runPlan(p))] : []),
          btn("Edit", () => editPlan(p)),
          btn(p.Disabled ? "Resume" : "Pause", () =>
            p.Disabled
              ? saveWithRetention(p.Retention, p.Name, () => storePlan({ ...p, Disabled: false }))
              : storePlan({ ...p, Disabled: true }),
          ),
          btn("Duplicate", () => duplicatePlan(p)),
          ...(accounts.some((a) => a.Name !== active.Name && a.Directory === active.Directory)
            ? [btn("Copy to…", () => copyPlan(p))]
            : []),
          btn("Remove", () => removePlan(p), "link bad"),
        ),
      ),
    );
  }
  $("view").append(rows);
  if (!active.Directory)
    $("view").append(
      div(
        "group-tags",
        el("span", "muted", "Tags for " + active.Name + " · " + (state.Tags?.join(", ") || "None")),
        btn("Edit tags", editTags, "link"),
      ),
    );
  sharedPlanList();
}
function sharedPlanList() {
  const shared = div("panel plan-rows shared-jobs", div("row", "Loading shared jobs…"));
  $("view").append(
    div(
      "head",
      div(
        "",
        el(active ? "h2" : "h1", "", "Shared jobs"),
        el("p", "", "Apply one schedule to matching cPanel accounts on this server."),
      ),
      div(
        "actions",
        btn("Run history", () => sharedHistory(), "", "history"),
        btn("Account filters", () => filterLibrary(), "", "policy"),
        btn("New shared job", () => newSharedJob(), "", "plus"),
        btn("New clone job", () => editClone(), "", "arrow"),
      ),
    ),
    shared,
  );
  sharedJobs(shared).catch((e) => {
    if (shared.isConnected) shared.replaceChildren(div("row", el("p", "bad", e.message)));
  });
}
function duplicatePlan(p, group = null, library = [], jobs = []) {
  const copy = { ...p, ID: "", Name: Array.from(p.Name).slice(0, 75).join("") + " copy", Disabled: true };
  const selection = group && {
    Filter: group.Filter,
    Enrol: group.Enrol,
    Profile: group.Profile,
    After: group.After,
  };
  if (group?.Clone) return editClone({ ...selection, Plan: copy, Clone: group.Clone });
  editPlan(copy, selection, library, jobs);
  notice(
    group
      ? "This copy starts paused. Editing a saved filter still affects every job linked to it."
      : "This copy starts paused. Review the settings before enabling it.",
  );
}
function editPlan(p = {}, group = null, library = [], jobs = [], peers = []) {
  const clone = group?.Clone ? cloneEditor(group.Clone, peers) : null;
  clearTimeout(timer);
  $("view").replaceChildren();
  notice();
  const directory = !group && active.Directory;
  const filter = group ? filterEditor(group, library) : null;
  const title = clone
    ? p.ID
      ? "Edit clone job"
      : "New clone job"
    : group
      ? p.ID
        ? "Edit shared job"
        : "New shared job"
      : p.ID
        ? "Edit backup job"
        : "New backup job";
  document.title = title + " · TheBackup";
  head(
    title,
    group ? "Server-wide · cPanel accounts" : active.Name + " · " + storageKind(active.Destination),
    btn("Cancel", render),
  );
  const name = el("input", "");
  name.value = p.Name || "";
  name.required = true;
  name.maxLength = 80;
  const enabled = el("input", "");
  enabled.type = "checkbox";
  enabled.checked = !p.Disabled;
  const format = formatEditor(p.Scope?.Format);
  const priority = prioritySelect(p.Priority || "", true);
  const noRetry = el("input", "");
  noRetry.type = "checkbox";
  noRetry.checked = !!p.NoRetry;
  const full = el("input", "");
  full.type = "checkbox";
  full.checked = !p.Scope || p.Scope.Parts.includes("account");
  const parts = div("plan-parts"),
    checks = {};
  for (const [key, label] of Object.entries(partLabels)) {
    if (key === "account" || key === "directory") continue;
    const checkbox = el("input", "");
    checkbox.type = "checkbox";
    checkbox.checked = !!p.Scope?.Parts.includes(key);
    checks[key] = checkbox;
    parts.append(el("label", "", checkbox, label));
  }
  const skipJunk = el("input", "");
  skipJunk.type = "checkbox";
  skipJunk.checked = !!p.Scope?.ExcludeJunk;
  const mailNote = el(
    "p",
    "muted",
    "Skips these top-level mail folders and their subfolders. The original mail stays in place. Rebuilding mdbox storage takes extra disk space.",
  );
  mailNote.id = "mail-exclusions-note";
  skipJunk.setAttribute("aria-describedby", mailNote.id);
  const mailOption = div(
    "mail-exclusions",
    el("label", "", skipJunk, "Exclude Trash, Spam, Junk and Drafts"),
    mailNote,
  );
  const mysql = databaseRules("mysql", p.Scope?.MySQL, !!group);
  const postgres = databaseRules("postgres", p.Scope?.Postgres, !!group);
  const staging = el(
    "p",
    "muted",
    "cPanel may temporarily stage all dumps for an engine. With a filter, only matching dumps enter backup storage. Account-wide grants are omitted for that engine.",
  );
  const inputList = (list, example) => {
    const area = el("textarea", "");
    area.rows = 3;
    area.maxLength = 4200;
    area.placeholder = example;
    area.spellcheck = false;
    area.value = (list || []).join("\n");
    return area;
  };
  const include = inputList(
    p.Scope?.Include,
    directory ? "reports\nexports" : "public_html\nprivate/documents",
  );
  const exclude = inputList(p.Scope?.Exclude, directory ? "cache\n**/*.log" : "public_html/cache\n**/*.log");
  const includeBox = el("label", "path-field", "Include only these paths", include);
  const excludeBox = el("label", "path-field", "Exclude paths or patterns", exclude);
  const note = el("p", "muted", "");
  const summary = el("p", "scope-label", "");
  summary.setAttribute("role", "status");
  function sync() {
    parts.hidden = directory || full.checked;
    mailOption.hidden = directory || (!full.checked && !checks.mail.checked);
    mysql.show(!parts.hidden && checks.mysql.checked);
    postgres.show(!parts.hidden && checks.postgres.checked);
    staging.hidden = mysql.element.hidden && postgres.element.hidden;
    includeBox.hidden = !directory && (full.checked || !checks.home.checked);
    excludeBox.hidden = !directory && !full.checked && !checks.home.checked && !checks.mail.checked;
    note.hidden = excludeBox.hidden;
    note.textContent =
      "Enter one path per line, relative to the " +
      (directory ? "server directory" : "account home") +
      ". Leave blank to include everything selected. Exclusions accept * and **. Do not start a path with /.";
    const partial =
      (!directory && !full.checked) ||
      (!mailOption.hidden && skipJunk.checked) ||
      (!includeBox.hidden && include.value.trim()) ||
      (!excludeBox.hidden && exclude.value.trim());
    summary.textContent = partial
      ? "Partial backup. Rebuilding an entire account requires a separate full backup."
      : "";
  }
  skipJunk.onchange = full.onchange = include.oninput = exclude.oninput = sync;
  parts.onchange = sync;
  sync();
  const content = div(
    "panel settings",
    el("label", "path-field", "Job name", name),
    el("label", "", enabled, "Job enabled"),
    ...(clone
      ? [clone.element]
      : [
          format.element,
          el("h2", "subhead", "What to back up"),
          ...(directory
            ? []
            : [
                el("label", "", full, "Full account"),
                parts,
                mailOption,
                mysql.element,
                postgres.element,
                staging,
                el("p", "muted", "For a custom selection, choose home files and email messages separately."),
              ]),
          includeBox,
        ]),
    excludeBox,
    ...(clone
      ? [
          el(
            "p",
            "muted",
            "One path per line, relative to the account home. Use * within a folder or a name like *.log to match any folder.",
          ),
        ]
      : [note, summary]),
  );
  const link = group && linkedSchedule(p.ID, group.After, jobs);
  const schedules = div("plan-times");
  const rules = new Map();
  function add(rule = {}) {
    const field = calendarEditor(rule.At, rule.Calendar, true);
    const row = div("plan-time", field.element);
    row.append(
      btn(
        "Remove schedule",
        () => {
          rules.delete(row);
          row.remove();
        },
        "link",
      ),
    );
    schedules.append(row);
    rules.set(row, field);
  }
  for (const time of p.Times || []) add(time);
  const retention = retentionEditor(p.Retention, p.LockDays);
  const monitor = monitorEditor(p.Monitor, !!clone);
  const timing = div(
    "panel settings",
    el("h2", "", "Schedules"),
    el(
      "p",
      "",
      "Without a schedule this job runs manually. If today’s start time has passed, an enabled job can start as soon as you save.",
    ),
    schedules,
    btn("Add schedule", () => add(), "", "plus"),
    ...(link ? [link.element] : []),
    el("h2", "subhead", "Queue"),
    el("label", "", "Priority", priority),
    ...(clone
      ? [
          el(
            "p",
            "muted",
            "Clones use backup worker slots. A new run can reuse verified blocks after a disconnect. The service never retries a cPanel handoff automatically.",
          ),
        ]
      : [el("label", "", noRetry, "Disable automatic retries for this job")]),
    monitor.element,
    ...(clone
      ? []
      : [
          el("h2", "subhead", "Retention"),
          el(
            "p",
            "",
            "Zeroes keep everything. Expiry applies only to recovery points made by this job with the same contents and path rules.",
          ),
          retention.inputs,
          retention.lock,
        ]),
  );
  const lines = (box) =>
    box.hidden
      ? []
      : box
          .querySelector("textarea")
          .value.split("\n")
          .map((v) => v.trim())
          .filter(Boolean);
  async function save() {
    if (!name.reportValidity()) return;
    const Name = name.value.trim();
    if (
      !Name ||
      (!group &&
        state.Plans?.some((item) => item.ID !== p.ID && item.Name.toLowerCase() === Name.toLowerCase()))
    ) {
      notice("Use a unique job name.", true);
      name.focus();
      return;
    }
    const Parts = directory
      ? ["directory"]
      : full.checked
        ? ["account"]
        : Object.keys(checks).filter((k) => checks[k].checked);
    if (!Parts.length) {
      notice("Select at least one component.", true);
      checks.home.focus();
      return;
    }
    const Scope = { Parts, Include: lines(includeBox), Exclude: lines(excludeBox), Format: format.box.value };
    if (!mailOption.hidden && skipJunk.checked) Scope.ExcludeJunk = true;
    const MySQL = mysql.read(),
      Postgres = postgres.read();
    if (MySQL === undefined || Postgres === undefined) return;
    if (MySQL) Scope.MySQL = MySQL;
    if (Postgres) Scope.Postgres = Postgres;
    const Times = [];
    for (const field of rules.values()) {
      const value = field.read();
      if (!value) return;
      if (Times.some((t) => JSON.stringify(t) === JSON.stringify(value))) {
        notice("Each schedule must be different.", true);
        return;
      }
      Times.push(value);
    }
    const Retention = clone ? {} : retention.read();
    if (!Retention) return;
    const Monitor = monitor.read();
    if (!Monitor) return;
    const plan = {
      LockDays: clone ? 0 : retention.lockDays(),
      Monitor,
      ID: p.ID || "",
      Name,
      Scope,
      Times,
      Retention,
      Disabled: !enabled.checked,
      Priority: priority.value,
      NoRetry: noRetry.checked,
    };
    if (group) {
      const Filter = filter.read();
      if (!Filter) return;
      const After = link.read();
      if (After === false) return;
      const shared = { Version: group.Version, Plan: plan, Filter, After, ...filter.enrolment() };
      if (clone) {
        const Clone = clone.read();
        if (!Clone) return;
        return saveGroup({ ...shared, Clone }, jobs);
      }
      return saveWithRetention(Retention, Name, () => saveGroup(shared, jobs), true);
    }
    return saveWithRetention(Retention, Name, () => storePlan(plan));
  }
  const saveButton = btn("Save job", save, "primary");
  if (clone) {
    enabled.onchange = () => {
      saveButton.textContent = enabled.checked ? "Review clone job" : "Save paused clone job";
    };
    enabled.onchange();
  }
  $("view").append(
    ...(filter ? [filter.element] : []),
    div("plan-editor", content, timing),
    div("actions plan-save", btn("Cancel", render), saveButton),
  );
  if (group) filter.element.querySelector("select").focus();
  else name.focus();
}
