// Monday first. The numbers match the service's weekday bits.
const weekdayOrder = [1, 2, 3, 4, 5, 6, 0];
const weekdayNames = [t("sun"), t("mon"), t("tue"), t("wed"), t("thu"), t("fri"), t("sat")];
const everyDay = 127,
  workdays = 62;
const browserZone = () => Intl.DateTimeFormat().resolvedOptions().timeZone;

// The browser can only point at a field that is on the screen. Several of these
// fields are in a part of the page that starts closed.
function reveal(field) {
  for (let part = field.closest("details"); part; part = part.parentElement.closest("details"))
    part.open = true;
  // The bar with the save button covers the lower edge.
  field.scrollIntoView({ block: "center" });
  return field;
}

// The schedule reads as a sentence. Clicking a day changes the sentence.
function calendarEditor(at = "", rule = {}, required = false) {
  const clock = el("input", "");
  clock.type = "time";
  clock.value = at || "02:00";
  clock.required = true;
  clock.setAttribute("aria-label", t("start_time"));
  const zone = el("input", "");
  zone.value = rule.Zone || (at ? "UTC" : browserZone());
  zone.required = true;
  zone.spellcheck = false;
  zone.setAttribute("aria-label", t("time_zone"));
  const zones = el("datalist", "", ...Intl.supportedValuesOf("timeZone").map((name) => new Option(name)));
  zones.id = "zones-" + Math.random().toString(36).slice(2);
  zone.setAttribute("list", zones.id);
  const cycle = groupSelect(
    {
      ...(required ? {} : { off: t("only_when_i_ask") }),
      day: t("every_day"),
      week: t("on_chosen_days"),
      month: t("every_month_on_day"),
    },
    !at && !required ? "off" : rule.MonthDay ? "month" : rule.Weekdays ? "week" : "day",
  );
  cycle.setAttribute("aria-label", t("how_often"));
  const month = queueNumber(rule.MonthDay || 1, 1, 31);
  month.setAttribute("aria-label", t("day_of_the_month"));
  const repeat = groupSelect(
    Object.fromEntries(
      [0, 1, 2, 3, 4, 6, 8, 12].map((h) => [
        h,
        h === 0 ? t("no_once_is_enough") : t("every_hours", { n: h }),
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
  strip.setAttribute("aria-label", t("days_2"));
  const time = el("span", "", " " + t("at_2") + " ", clock),
    note = el("small", "muted", t("months_without_this_day_use_their")),
    extra = div(
      "schedule-extra",
      el("label", "", t("repeat_until_midnight"), repeat),
      el("label", "", t("time_zone"), zone, zones),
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
    el("p", "sentence", required ? t("run") + " " : t("back_up_2") + " ", cycle, " ", month, time, "."),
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
      // Browsers also accept a bare offset such as +03:00. The service needs a name.
      if (/^[+-]/.test(zone.value.trim())) throw new RangeError();
      new Intl.DateTimeFormat(locale, { timeZone: zone.value.trim() });
    } catch {
      zone.setCustomValidity(t("enter_a_time_zone_such_as"));
      zone.reportValidity();
      zone.oninput = () => zone.setCustomValidity("");
      return;
    }
    const Weekdays =
      mode === "week" ? boxes.reduce((bits, box, i) => bits | (box.checked ? 1 << i : 0), 0) : 0;
    if (mode === "week" && !Weekdays) {
      notice(t("select_at_least_one_day"), true);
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
    title: t("two_weeks"),
    note: t("one_a_day"),
    text: t("go_back_to_any_of_the"),
    keep: { Last: 2, Daily: 14, Weekly: 0, Monthly: 0 },
  },
  month: {
    title: t("a_month"),
    note: t("daily_then_weekly"),
    text: t("go_back_to_any_of_the_2"),
    keep: { Last: 2, Daily: 14, Weekly: 5, Monthly: 0 },
  },
  quarter: {
    title: t("three_months"),
    note: t("daily_then_weekly"),
    text: t("go_back_to_any_of_the_3"),
    keep: { Last: 2, Daily: 30, Weekly: 13, Monthly: 0 },
  },
  all: {
    title: t("everything"),
    note: t("never_remove"),
    text: t("nothing_is_removed_automatically_storage_keeps"),
    keep: { Last: 0, Daily: 0, Weekly: 0, Monthly: 0 },
  },
  custom: {
    title: t("exact_numbers"),
    note: t("choose_yourself"),
    text: t("keep_at_least_two_recent_backups"),
  },
};
function retentionEditor(values = {}, currentDays = 0) {
  const fields = {};
  const inputs = div("retention");
  const names = {
    Last: t("most_recent"),
    Daily: t("kept_daily"),
    Weekly: t("kept_weekly"),
    Monthly: t("kept_monthly"),
  };
  for (const [key, max] of Object.entries({ Last: 10000, Daily: 3650, Weekly: 520, Monthly: 120 })) {
    const input = el("input", "");
    input.type = "number";
    input.min = 0;
    input.max = max;
    input.required = true;
    input.value = values[key] || 0;
    fields[key] = input;
    inputs.append(el("label", "", names[key], input));
  }

  const days = queueNumber(currentDays, currentDays, 36500);
  const scope = el("small", "muted");
  scope.setAttribute("role", "status");
  const ack = el("input", "");
  ack.type = "checkbox";
  const consent = el("label", "lock-consent", ack, t("i_understand_this_job_can_extend"));
  const lock = div("plan-lock", el("label", "", t("require_s3_object_lock_days"), days), scope, consent);
  function updateLock() {
    const horizon = Math.max(
      fields.Daily.valueAsNumber,
      fields.Weekly.valueAsNumber * 7,
      fields.Monthly.valueAsNumber * 31,
    );
    const minimum = Math.max(currentDays, 1, Math.ceil((horizon * 6) / 5));
    const requested = days.valueAsNumber;
    days.setCustomValidity(
      requested > 0 && requested < minimum ? t("choose_at_least_days", { minimum }) : "",
    );
    scope.textContent =
      requested > 0
        ? t("minimum_days_calendar_retention_includes_a", { minimum })
        : t("zero_uses_the_destination_settings_enter");
    consent.hidden = !(requested > currentDays);
    ack.checked = false;
  }
  inputs.oninput = days.oninput = updateLock;
  updateLock();
  function read() {
    if (!days.checkValidity()) return void reveal(days).reportValidity();
    if (!consent.hidden && !ack.checked) {
      notice(t("confirm_the_object_lock_period_before"), true);
      reveal(ack).focus();
      return;
    }
    if (Object.values(fields).some((i) => !i.reportValidity())) return;
    const value = Object.fromEntries(Object.entries(fields).map(([k, i]) => [k, i.valueAsNumber]));
    if (Object.values(value).some((n) => n > 0) && value.Last < 2) {
      fields.Last.focus();
      notice(t("keep_at_least_two_recent_backups_2"), true);
      return;
    }
    return value;
  }
  // The same numbers as a plain choice.
  const text = el("p", "");
  text.setAttribute("role", "status");
  const matches = (keep) => Object.entries(keep).every(([key, n]) => (values[key] || 0) === n);
  const start =
    Object.keys(keepPresets).find((k) => keepPresets[k].keep && matches(keepPresets[k].keep)) || "custom";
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
  cards.setAttribute("aria-label", t("how_long_to_keep_backups"));
  const choices = () => {
    pick(start);
    return [cards, text, inputs];
  };
  return { inputs, choices, read, lock, lockDays: () => days.valueAsNumber };
}
function saveWithRetention(Retention, label, commit, shared = false) {
  if ((!shared && state.ExpiryHold) || Object.values(Retention).every((n) => n === 0)) return commit();
  modal(
    "bin",
    t("remove_older_backups_automatically"),
    el("p", "", t("after_each_successful_backup_thebackup_removes", { label })),
    el(
      "p",
      "",
      t("keep_the_last_backups_plus_daily", {
        last: Retention.Last,
        daily: Retention.Daily,
        weekly: Retention.Weekly,
        monthly: Retention.Monthly,
      }),
    ),
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      btn(t("save_and_remove_older_backups"), commit, "primary"),
    ),
  );
}

const partLabels = {
  account: t("full_account"),
  directory: t("server_directory"),
  home: t("home_files"),
  mail: t("email_messages"),
  mailboxes: t("mailbox_settings"),
  forwarders: t("email_forwarders"),
  defaultAddresses: t("default_addresses"),
  globalFilters: t("global_email_filters"),
  mailboxFilters: t("mailbox_filters"),
  mysql: "MySQL / MariaDB",
  mysqlUsers: t("mysql_mariadb_users"),
  postgres: "PostgreSQL",
  postgresUsers: t("postgresql_users"),
  dns: t("dns_zones"),
  ssl: t("ssl_files"),
  cron: t("cron_jobs"),
  ftp: t("ftp_accounts"),
  settings: t("account_settings"),
};
const skippedMail = t("excludes_trash_spam_junk_and_drafts");
const pointPart = (p, part) => !p.Partial || p.Parts.includes("account") || p.Parts.includes(part);
const pointFiles = (p) => ["home", "mail", "directory"].some((part) => pointPart(p, part));
const pointGroup = (p) => (p.Partial ? p.Group : "complete");
function pointLabel(p) {
  const plan = state.Plans?.find((item) => item.ID === p.PlanID);
  const planName = plan?.Name || (p.PlanID && state.Jobs?.find((job) => job.PlanID === p.PlanID)?.PlanName);
  const parts = p.Parts?.map((k) => partLabels[k]).join(", ");
  const contents = p.Partial
    ? p.Parts.includes("account")
      ? t("filtered_account")
      : parts
    : active.Directory
      ? t("server_directory")
      : t("full_account");
  const counts = p.SelectedDatabases
    ? t("included_skipped_by_database_filters", {
        selectedDatabases: p.SelectedDatabases,
        skippedDatabases: p.SkippedDatabases,
      })
    : null;
  const format = p.Archive
    ? p.Archive.Snapshot
      ? backupFormat(p.Archive.Format) + " · " + bytes(p.Archive.Bytes)
      : t("archive_missing")
    : null;
  return [
    planName,
    p.Partial ? t("partial") : null,
    contents,
    p.ExcludeJunk ? skippedMail : null,
    counts,
    format,
  ]
    .filter(Boolean)
    .join(" · ");
}
function describeTime(time) {
  const rule = time.Calendar;
  const weekdays = weekdayNames.filter((d, i) => rule.Weekdays & (1 << i));
  const cycle = rule.MonthDay ? t("day", { monthDay: rule.MonthDay }) : weekdays.join(", ") || t("daily");
  return [
    t("at_3", { cycle, at: time.At, zone: rule.Zone || "UTC" }),
    rule.EveryHours ? t("every_hours", { n: rule.EveryHours }) : "",
  ]
    .filter(Boolean)
    .join(" · ");
}
function describeScope(p) {
  const parts = p.Scope.Parts.map(
    (k) =>
      partLabels[k] +
      describeDatabaseRule(k === "mysql" ? p.Scope.MySQL : k === "postgres" ? p.Scope.Postgres : null),
  ).join(", ");
  const filtered = p.Scope.Include?.length || p.Scope.Exclude?.length || p.Scope.ExcludeJunk;
  const selection = filtered && p.Scope.Parts.includes("account") ? t("filtered_account") : parts;
  return [
    filtered && !p.Scope.Parts.includes("account") ? t("filtered") : null,
    selection,
    p.LockDays ? t("object_lock") + " · " + t("days", { lockDays: p.LockDays }) : null,
    p.Scope.ExcludeJunk ? skippedMail : null,
    backupFormat(p.Scope.Format),
  ]
    .filter(Boolean)
    .join(" · ");
}
function runPlan(p) {
  modal(
    "plans",
    t("run_2", { name: p.Name }),
    el("p", "modal-note", active.Name + " · " + describeScope(p)),
    el("p", "", t("this_run_uses_the_jobs_saved")),
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      btn(t("start_backup"), () => submit("backup", { PlanID: p.ID }), "primary"),
    ),
  );
}
async function storePlan(Plan) {
  await api("savePlan", { PlanID: Plan.ID, Plan });
  $("dialog").close();
  await load(active.Name, "plans");
  notice(t("backup_job_saved"));
}
function removePlan(p) {
  modal(
    "bin",
    t("remove", { name: p.Name }),
    el("p", "", t("this_removes_the_job_and_its")),
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      btn(
        t("remove_job"),
        async () => {
          await api("removePlan", { PlanID: p.ID });
          $("dialog").close();
          await load();
          notice(t("backup_job_removed_its_backups_are"));
        },
        "bad",
      ),
    ),
  );
}
async function copyPlan(p) {
  const seq = ++browseID;
  modal("copy", t("copy_backup_job"), el("p", "", t("finding_eligible_destinations")));
  const { PlanTargets: targets = [] } = await api("planTargets", { PlanID: p.ID });
  if (seq !== browseID || !$("dialog").open) return;
  if (!targets.length) {
    modal("copy", t("copy_backup_job"), el("p", "", t("no_other_enrolled_targets_are_available")));
    return;
  }
  const selected = new Set();
  const search = el("input", "");
  search.type = "search";
  search.placeholder = active.Directory ? t("directory_name") : t("account_or_domain");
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
  const owner = filter("Owner", t("all_owners")),
    pack = filter("Package", t("all_packages"));
  const list = div("plan-targets");
  const review = btn(
    t("review"),
    () => {
      const Targets = [...selected];
      modal(
        "copy",
        t("copy_2", { name: p.Name }),
        el("p", "", describeScope(p)),
        el("p", "", Targets.join(", ")),
        ...(p.Scope.MySQL?.Names?.length || p.Scope.Postgres?.Names?.length
          ? [el("p", "", t("database_names_use_each_accounts_cpanel"))]
          : []),
        el("p", "", t("each_copy_starts_paused_and_uses")),
        div(
          "actions",
          btn(t("back"), pick),
          btn(
            t("create_paused_copies"),
            async () => {
              const same = sameWindow();
              const { Batch } = await api("copyPlan", { PlanID: p.ID, Targets });
              if (!same()) return;
              const failed = Batch.filter((item) => !item.Saved);
              modal(
                "check",
                t("copy_results"),
                el(
                  "p",
                  "",
                  t("of_saved_review_the_paths_on", {
                    count: Batch.length - failed.length,
                    count2: Batch.length,
                  }),
                ),
                ...failed.map((item) => el("p", "", item.Account + " · " + said(item.Reason))),
                btn(t("done"), () => $("dialog").close()),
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
    review.textContent = t("review_2", { count: selected.size });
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
    if (!list.children.length) list.append(el("p", "", t("no_matches")));
    update();
  }
  function pick() {
    modal(
      "copy",
      t("copy_3", { name: p.Name }),
      el("p", "", t("select_up_to_200_destinations_each")),
      div("actions filters", search, owner, pack),
      list,
      div(
        "actions",
        btn(t("select_visible"), () => {
          selected.clear();
          visible().forEach((a) => selected.add(a.Name));
          draw();
        }),
        btn(
          t("clear"),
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
    t("backup_jobs"),
    t("manage_additional_backups_for", { name: active.Name }),
    btn(t("new_job"), () => editPlan(), "primary", "plus"),
  );
  const rows = div("panel plan-rows");
  rows.append(
    div(
      "row",
      div(
        "grow",
        el("strong", "", t("default_backup")),
        el(
          "small",
          "",
          (active.Directory ? t("server_directory") : t("full_account")) + " · " + backupFormat(state.Format),
        ),
        el(
          "small",
          "",
          state.Schedule ? describeTime({ At: state.Schedule, Calendar: state.Calendar }) : t("manual_only"),
        ),
        ...(describeMonitor(state.Monitor) ? [el("small", "muted", describeMonitor(state.Monitor))] : []),
      ),
      div(
        "actions",
        btn(t("run_now"), () => confirmTask("backup")),
        btn(t("settings"), () => {
          tab = "policy";
          render();
        }),
      ),
    ),
  );
  for (const p of state.Plans || []) {
    const details = div("grow", el("strong", "", p.Name), el("small", "", describeScope(p)));
    for (const time of p.Times || []) details.append(el("small", "", describeTime(time)));
    if (!p.Times?.length) details.append(el("small", "", t("manual_only")));
    if (describeMonitor(p.Monitor)) details.append(el("small", "muted", describeMonitor(p.Monitor)));
    if (p.Priority || p.NoRetry)
      details.append(
        el(
          "small",
          "",
          [
            p.Priority && t("priority", { value: priorities[p.Priority] }),
            p.NoRetry && t("automatic_retries_off"),
          ]
            .filter(Boolean)
            .join(" · "),
        ),
      );
    if (p.Disabled) details.append(el("strong", "bad", t("paused")));
    rows.append(
      div(
        "row",
        details,
        div(
          "actions",
          p.Disabled
            ? btn(t("resume"), () =>
                saveWithRetention(p.Retention, p.Name, () => storePlan({ ...p, Disabled: false })),
              )
            : btn(t("run_now"), () => runPlan(p)),
          btn(t("edit_2"), () => editPlan(p)),
          ...moreMenu(
            ...(p.Disabled ? [] : [btn(t("pause"), () => storePlan({ ...p, Disabled: true }))]),
            btn(t("duplicate"), () => duplicatePlan(p)),
            ...(accounts.some((a) => a.Name !== active.Name && a.Directory === active.Directory)
              ? [btn(t("copy_to"), () => copyPlan(p))]
              : []),
            btn(t("remove_2"), () => removePlan(p), "bad"),
          ),
        ),
      ),
    );
  }
  $("view").append(rows);
  if (!active.Directory)
    $("view").append(
      div(
        "group-tags",
        el(
          "span",
          "muted",
          t("tags_for", { name: active.Name }) + " · " + (state.Tags?.join(", ") || t("none")),
        ),
        btn(t("edit_tags"), editTags, "link"),
      ),
    );
  sharedPlanList();
}
function sharedPlanList() {
  const shared = div("panel plan-rows shared-jobs", div("row", t("loading_shared_jobs")));
  $("view").append(
    div(
      "head",
      div(
        "",
        el(active ? "h2" : "h1", "", t("shared_jobs_2")),
        el("p", "", t("apply_one_schedule_to_matching_cpanel")),
      ),
      div(
        "actions",
        btn(t("run_history"), () => sharedHistory(), "", "history"),
        btn(t("account_filters"), () => filterLibrary(), "", "policy"),
        btn(t("new_shared_job"), () => newSharedJob(), "", "plus"),
        btn(t("new_clone_job"), () => editClone(), "", "arrow"),
      ),
    ),
    shared,
  );
  sharedJobs(shared).catch((e) => {
    if (shared.isConnected) shared.replaceChildren(div("row", el("p", "bad", e.message)));
  });
}
// The service accepts names of up to 80 characters, with the added word.
const copyName = (name) =>
  t("copy_4", {
    name: Array.from(name)
      .slice(0, 80 - t("copy_4", { name: "" }).length)
      .join(""),
  });
function duplicatePlan(p, group = null, library = [], jobs = []) {
  const copy = {
    ...p,
    ID: "",
    Name: copyName(p.Name),
    Disabled: true,
  };
  const selection = group && {
    Filter: group.Filter,
    Enrol: group.Enrol,
    Profile: group.Profile,
    After: group.After,
  };
  if (group?.Clone) return editClone({ ...selection, Plan: copy, Clone: group.Clone });
  editPlan(copy, selection, library, jobs);
  notice(group ? t("this_copy_starts_paused_editing_a") : t("this_copy_starts_paused_review_the"));
}
function editPlan(p = {}, group = null, library = [], jobs = [], peers = []) {
  const clone = group?.Clone ? cloneEditor(group.Clone, peers) : null;
  // An answer that is still on its way must not replace this form.
  ++revision;
  $("view").setAttribute("aria-busy", "false");
  clearTimeout(timer);
  $("view").replaceChildren();
  notice();
  const directory = !group && active.Directory;
  const filter = group ? filterEditor(group, library) : null;
  const title = clone
    ? p.ID
      ? t("edit_clone_job")
      : t("new_clone_job")
    : group
      ? p.ID
        ? t("edit_shared_job")
        : t("new_shared_job")
      : p.ID
        ? t("edit_backup_job")
        : t("new_backup_job");
  document.title = title + " · TheBackup";
  head(
    title,
    group
      ? t("server_wide") + " · " + t("cpanel_accounts")
      : active.Name + " · " + storageKind(active.Destination),
    btn(t("cancel"), render),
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
  const mailNote = el("p", "muted", t("skips_these_top_level_mail_folders"));
  mailNote.id = "mail-exclusions-note";
  skipJunk.setAttribute("aria-describedby", mailNote.id);
  const mailOption = div(
    "mail-exclusions",
    el("label", "", skipJunk, t("exclude_trash_spam_junk_and_drafts")),
    mailNote,
  );
  const mysql = databaseRules("mysql", p.Scope?.MySQL, !!group);
  const postgres = databaseRules("postgres", p.Scope?.Postgres, !!group);
  const staging = el("p", "muted", t("cpanel_may_temporarily_stage_all_dumps"));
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
  const includeBox = el("label", "path-field", t("include_only_these_paths"), include);
  const excludeBox = el("label", "path-field", t("exclude_paths_or_patterns"), exclude);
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
    note.textContent = directory
      ? t("enter_one_path_per_line_relative")
      : t("enter_one_path_per_line_relative_2");
    const partial =
      (!directory && !full.checked) ||
      (!mailOption.hidden && skipJunk.checked) ||
      (!includeBox.hidden && include.value.trim()) ||
      (!excludeBox.hidden && exclude.value.trim());
    summary.textContent = partial ? t("partial_backup_rebuilding_an_entire_account") : "";
  }
  skipJunk.onchange = full.onchange = include.oninput = exclude.oninput = sync;
  parts.onchange = sync;
  sync();
  const content = div(
    "panel settings",
    el("label", "path-field", t("job_name"), name),
    el("label", "", enabled, t("job_enabled")),
    ...(clone
      ? [clone.element]
      : [
          format.element,
          el("h2", "subhead", t("what_to_back_up")),
          ...(directory
            ? []
            : [
                el("label", "", full, t("full_account")),
                parts,
                mailOption,
                mysql.element,
                postgres.element,
                staging,
                el("p", "muted", t("for_a_custom_selection_choose_home")),
              ]),
          includeBox,
        ]),
    excludeBox,
    ...(clone ? [el("p", "muted", t("one_path_per_line_relative_to"))] : [note, summary]),
  );
  const link = group && linkedSchedule(p.ID, group.After, jobs);
  const schedules = div("plan-times");
  const rules = new Map();
  function add(rule = {}) {
    const field = calendarEditor(rule.At, rule.Calendar, true);
    const row = div("plan-time", field.element);
    row.append(
      btn(
        t("remove_schedule"),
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
    el("h2", "", t("schedules")),
    el("p", "", t("without_a_schedule_this_job_runs")),
    schedules,
    btn(t("add_schedule"), () => add(), "", "plus"),
    ...(link ? [link.element] : []),
    el("h2", "subhead", t("queue")),
    el("label", "", t("priority_2"), priority),
    ...(clone
      ? [el("p", "muted", t("clones_use_backup_worker_slots_a"))]
      : [el("label", "", noRetry, t("disable_automatic_retries_for_this_job"))]),
    monitor.element,
    ...(clone
      ? []
      : [
          el("h2", "subhead", t("retention")),
          el("p", "", t("zeroes_keep_everything_expiry_applies_only")),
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
    const others = group ? jobs.map((job) => job.Plan) : state.Plans;
    if (!Name || others?.some((item) => item.ID !== p.ID && item.Name.toLowerCase() === Name.toLowerCase())) {
      notice(t("use_a_unique_job_name"), true);
      name.focus();
      return;
    }
    const Parts = directory
      ? ["directory"]
      : full.checked
        ? ["account"]
        : Object.keys(checks).filter((k) => checks[k].checked);
    if (!Parts.length) {
      notice(t("select_at_least_one_component"), true);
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
        notice(t("each_schedule_must_be_different"), true);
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
  const saveButton = btn(t("save_job"), save, "primary");
  if (clone) {
    enabled.onchange = () => {
      saveButton.textContent = enabled.checked ? t("review_clone_job") : t("save_paused_clone_job");
    };
    enabled.onchange();
  }
  $("view").append(
    ...(filter ? [filter.element] : []),
    div("plan-editor", content, timing),
    div("actions plan-save", btn(t("cancel"), render), saveButton),
  );
  if (group) filter.element.querySelector("select").focus();
  else name.focus();
  watchForm();
}
