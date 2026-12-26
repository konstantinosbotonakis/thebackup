// Activity as a story: what runs now, then what happened, day by day.
const doneTexts = {
  backup: t("done_backup"),
  scheduled: t("done_backup"),
  index: t("done_index"),
  check: t("done_check"),
  compact: t("done_compact"),
  sync: t("done_sync"),
  clone: t("done_clone"),
  copy: t("done_copy"),
  previewFiles: t("done_preview_files"),
  applyFiles: t("done_apply_files"),
  undoFiles: t("done_undo_files"),
  download: t("done_download"),
  downloadArchive: t("done_download"),
  downloadDatabase: t("done_download"),
  restoreDatabase: t("done_restore_database"),
  restoreDatabaseInPlace: t("done_replace_database"),
  undoDatabase: t("done_undo_database"),
  restoreDBUser: t("done_restore_db_user"),
  undoDBUser: t("done_undo_db_user"),
  prepareMail: t("done_prepare_mail"),
  restoreMail: t("done_restore_mail"),
  restoreForwarders: t("done_restore_forwarders"),
  undoForwarders: t("done_undo_forwarders"),
  restoreMailRules: t("done_restore_mail_rules"),
  undoMailRules: t("done_undo_mail_rules"),
  restoreDNS: t("done_restore_dns"),
  undoDNS: t("done_undo_dns"),
  restoreCron: t("done_restore_cron"),
  undoCron: t("done_undo_cron"),
  restoreSSL: t("done_restore_ssl"),
  undoSSL: t("done_undo_ssl"),
  restoreMailbox: t("done_restore_mailbox"),
  undoMailbox: t("done_undo_mailbox"),
  restoreFTP: t("done_restore_ftp"),
  undoFTP: t("done_undo_ftp"),
  restoreMissing: t("done_restore_missing"),
};
const isBackup = (j) => ["backup", "scheduled"].includes(j.Action);
const isRestore = (j) => /^(restore|undo|apply|copy|preview|prepareMail)/.test(j.Action);
const storyKinds = {
  all: { title: t("story_all"), test: () => true },
  backup: { title: t("backups"), test: (j) => isBackup(j) || ["sync", "clone"].includes(j.Action) },
  restore: { title: t("restores"), test: isRestore },
  problem: { title: t("story_problems"), test: needsAttention },
};
// Skipped links in a finished copy are worth a note, not an alarm.
function needsAttention(j) {
  if (j.State === "Partial") return !!j.Problem || !["copy", "applyFiles"].includes(j.Action);
  return ["Failed", "Conflict", "Interrupted"].includes(j.State) || !!j.Unconfirmed || !!j.HookIssue;
}
// The backup is there, but a database in it is not complete.
const savedWithGap = (j) => isBackup(j) && j.State === "Partial" && !!j.Warning && j.Problem === j.Warning;
const gapTitle = (j) => (j.Databases ? t("story_database_gap") : t("story_databases_unknown"));
const onlyMainSaved = (j) => isBackup(j) && j.State === "Partial" && j.Stage === "replicate";
function storyTitle(j) {
  const title = j.LockSet ? t("download_from_protected_set") : jobTitle(j) || j.Action;
  if (inProgress(j)) return title;
  if (onlyMainSaved(j)) return t("story_only_main");
  if (savedWithGap(j)) return gapTitle(j);
  if (j.State === "Completed" && !j.Unconfirmed) {
    if (j.PlanName) return t("story_plan", { name: j.PlanName });
    return j.PrepareSwap ? t("done_prepare_swap") : doneTexts[j.Action] || title;
  }
  if (j.State === "Failed") return t("story_failed", { title });
  return t("story_state", { title, state: j.Unconfirmed ? t("unconfirmed") : said(j.State) });
}
function storySymbol(j) {
  if (inProgress(j)) return ["clock", "busy"];
  if (needsAttention(j)) return ["problem", "fail"];
  const good = j.State === "Completed" ? "good" : "";
  if (isBackup(j)) return [good ? "check" : "plans", good];
  if (isRestore(j)) return ["history", good];
  if (j.Action.startsWith("download")) return ["down", ""];
  return [{ check: "shield", sync: "copy", clone: "copy" }[j.Action] || "storage", ""];
}
function took(j) {
  const minutes = (Date.parse(j.Finished) - Date.parse(j.Started)) / 60000;
  if (!(minutes >= 0) || j.Started.startsWith("0001")) return "";
  if (minutes < 1) return t("took_under_a_minute");
  return t("took", {
    time: minutes < 90 ? amount(Math.round(minutes), "minute") : amount(Math.round(minutes / 60), "hour"),
  });
}

// One line of the story. Its details open below it.
let openStory, keepStory;
function storyRow({ id, symbol, title, note, bad, time, details }) {
  const [name, tone] = symbol;
  const line = el(
    "button",
    "story-line",
    el("span", "badge " + tone, icon(name)),
    div("", el("strong", "", title), ...(note ? [el("small", bad ? "bad" : "", note)] : [])),
    el("time", "", clockOf(time)),
    icon("chevron"),
  );
  line.type = "button";
  line.title = when(time);
  const item = div("story-item", line);
  const draw = () => {
    const open = openStory === id;
    item.classList.toggle("open", open);
    line.setAttribute("aria-expanded", open);
    item.replaceChildren(line, ...(open ? [div("story-more", ...details())] : []));
  };
  line.onclick = () => {
    const before = document.querySelector(".story-item.open > .story-line");
    openStory = openStory === id ? "" : id;
    if (before && before !== line) before.closest(".story-item").draw();
    draw();
  };
  item.draw = draw;
  draw();
  return item;
}
function storyDays(rows) {
  const days = new Map();
  for (const row of rows) {
    const day = dayName(row.time);
    if (!days.has(day)) days.set(day, []);
    days.get(day).push(storyRow(row));
  }
  return [...days].map(([day, items]) =>
    el("section", "story-day", el("h2", "", day), div("panel", ...items)),
  );
}
const problemBox = (j) =>
  j.Problem && j.State !== "Cancelled"
    ? [el("p", ["Review", "Completed"].includes(j.State) ? "why calm" : "why", said(j.Problem))]
    : [];
const factLine = (...parts) => el("p", "muted point-facts", parts.filter(Boolean).join(" · "));

function jobTools(j) {
  const tools = [];
  const add = (label, run, main = "", symbol = "") => tools.push(btn(label, run, main, symbol));
  const retry =
    isAdmin() &&
    !j.Unconfirmed &&
    !["replicate", "retention"].includes(j.Stage) &&
    ["Failed", "Cancelled", "Interrupted"].includes(j.State) &&
    ["backup", "scheduled", "check"].includes(j.Action);
  const original = state.Plans?.find((p) => p.ID === j.PlanID);
  if (retry && !j.PlanID)
    add(t("retry"), () => confirmTask(j.Action === "check" ? "check" : "backup"), "primary");
  else if (retry && original && !original.Disabled) add(t("run_job"), () => runPlan(original), "primary");
  if (isAdmin() && active.Copies?.length && onlyMainSaved(j)) {
    add(t("sync_copies"), () => confirmTask("sync"), "primary");
    add(t("check_storage"), () => {
      tab = "storage";
      render();
    });
  }
  if (
    j.MailboxCreated &&
    j.Target &&
    j.State === "Completed" &&
    (isAdmin() || state.MailRecovery) &&
    state.Points?.some((p) => p.ID === j.Point && pointPart(p, "mail"))
  )
    add(t("recover_messages"), () => prepareRecreated(j), "", "mail");
  if (j.CanRestoreMail) add(t("choose_messages"), () => mailReview(j), "primary", "mail");
  if (j.CanReview) add(t("review_changes"), () => fileReview(j), "primary", "history");
  if (j.CanSwap) add(t("review_replacement"), () => reviewDatabaseSwitch(j, false), "primary", "database");
  if (j.CanUndo) {
    const [label, run] = {
      restoreDatabaseInPlace: [t("review_undo"), () => reviewDatabaseSwitch(j, true)],
      restoreMailRules: [t("undo_mail_rules"), () => reviewMailRules(j, j.RouteKind, true)],
      restoreForwarders: [t("undo_forwarding"), () => forwardReview(j, true)],
      restoreMailbox: [t("undo_quota_change"), () => undoMailbox(j)],
      restoreDBUser: [t("undo_grants"), () => undoDBUser(j)],
      restoreFTP: [t("undo_ftp_settings"), () => undoFTP(j)],
      restoreSSL: [t("undo_ssl_restore"), () => undoSSL(j)],
      restoreCron: [t("undo_cron_restore"), () => undoCron(j)],
      restoreDNS: [t("undo_dns_restore"), () => undoDNS(j)],
    }[j.Action] || [t("undo_restore"), () => confirmUndo(j)];
    add(label, run, "", "history");
  }
  if (j.CanCancel && inProgress(j)) add(t("cancel"), () => confirmTask("cancel", { ID: j.ID }));
  if (
    j.CanFetch &&
    ["download", "downloadArchive", "downloadDatabase"].includes(j.Action) &&
    j.State === "Completed" &&
    Date.now() - Date.parse(j.Finished) < 1800000
  )
    add(t("download"), () => download(j.ID), "primary", "down");
  return tools;
}
function jobNotes(j) {
  const undo =
    j.CanUndo && t("undo_until", { date: when(new Date(Date.parse(j.Finished) + 86400000).toISOString()) });
  const line = (...parts) => el("small", "", parts.filter(Boolean).join(" · "));
  const did = (...actions) => actions.includes(j.Action);
  const notes = [...jobProgress(j)];
  if (j.Conditions) notes.push(conditionReceipt(j));
  if (j.Forwarded) notes.push(forwardResult(j));
  if (j.RouteKind)
    notes.push(line(partLabels[j.RouteKind], j.Routes && t("verified", { routes: j.Routes }), undo));
  if (j.Target && did("restoreMailbox", "undoMailbox")) notes.push(mailboxResult(j));
  if (j.Target && did("restoreDBUser", "undoDBUser")) notes.push(dbUserResult(j));
  if (j.Target && did("restoreFTP", "undoFTP")) notes.push(ftpResult(j));
  if (j.Target && did("restoreSSL", "undoSSL"))
    notes.push(line(j.Target, j.State === "Completed" && t("local_https_verified"), undo));
  if (j.State === "Completed" && did("restoreCron"))
    notes.push(line(j.Overwrite ? t("full_table_restored") : t("selected_jobs_added"), undo));
  if (j.Target && did("restoreDNS", "undoDNS"))
    notes.push(line(j.Target, j.DNSChanges && t("verified_2", { records: dnsCount(j.DNSChanges) }), undo));
  if (j.Result && did("restoreDatabase")) notes.push(databaseResult(j));
  if (j.Result && did("restoreDatabaseInPlace", "undoDatabase")) notes.push(switchResult(j));
  if (j.Path && did("prepareMail", "restoreMail")) notes.push(mailResult(j));
  if (j.Databases) notes.push(line(t("databases_2") + ": " + j.Databases.join(", ")));
  if (j.Result && j.CanUndo && did("applyFiles")) notes.push(line(t("previous_files"), "~/" + j.Result));
  if (j.State === "Partial" && !j.Problem && did("copy", "applyFiles")) notes.push(line(t("unsupported_items_skipped")));
  if (j.State === "Conflict" && did("applyFiles", "undoFiles"))
    notes.push(
      el(
        "small",
        "bad",
        did("undoFiles")
          ? t("a_restored_file_was_edited_check")
          : t("files_changed_after_the_preview_review"),
      ),
    );
  return notes;
}
function jobPlace(j) {
  if (j.Action === "downloadArchive")
    return [j.Target && t("secondary", { target: j.Target }), j.Result].filter(Boolean).join(" · ");
  if (j.Action === "copy" && j.Result) return "~/" + j.Result;
  const point = isBackup(j) && state.Points?.find((p) => p.RunID === j.ID);
  if (point?.Added) return t("of_changes", { bytes: bytes(point.Added) });
  return j.Path === "homedir" ? t("home_folder") : plainName((j.Path || "").replace(/^homedir\//, ""));
}
function jobStory(j) {
  const bad = needsAttention(j),
    tools = jobTools(j);
  return {
    id: j.ID,
    symbol: storySymbol(j),
    title: storyTitle(j),
    note: bad ? (tools.length ? t("story_needs_action") : t("story_look")) : jobPlace(j),
    bad,
    time: inProgress(j) ? j.Created : j.Finished,
    urgent: tools.some((b) => b.classList.contains("primary")),
    details: () => [
      ...problemBox(j),
      ...jobNotes(j),
      ...(tools.length ? [div("actions", ...tools)] : []),
      factLine(!inProgress(j) && took(j), bad && jobPlace(j), t("code", { id: j.ID.slice(0, 12) })),
    ],
  };
}

// The dark band on top answers "what is happening now?".
function band(title, text, action, ...items) {
  return div(
    "band",
    div("safety-say", div("", el("h1", "", title), el("p", "", text)), ...(action ? [action] : [])),
    ...items,
  );
}
function jobSteps(j) {
  if (!isBackup(j) || j.State !== "Running") return div("band-pulse");
  const copies = active?.Name === (j.account || active?.Name) ? state.Protection?.Copies?.length : 0;
  const steps = [
    ["capture", t("main_backup")],
    ...(copies ? [["replicate", t("second_copy")]] : []),
    ["retention", t("older_backups")],
  ];
  const now = Math.max(
    0,
    steps.findIndex(([stage]) => stage === j.Stage),
  );
  return el(
    "ol",
    "band-steps",
    ...steps.map(([, title], i) =>
      el(
        "li",
        i < now ? "done" : i === now ? "now" : "",
        title,
        el("small", "", i < now ? t("step_done") : i === now ? t("step_now") : t("step_next")),
      ),
    ),
  );
}
function liveBand(j) {
  // The job is over, but your own programs still run.
  if (!inProgress(j))
    return band(storyTitle(j), t("running_after_hooks"), "", div("band-pulse"), ...jobProgress(j));
  const running = j.State === "Running";
  return band(
    running && isBackup(j)
      ? t("backing_up_now")
      : running
        ? jobTitle(j)
        : isBackup(j)
          ? t("a_backup_is_waiting")
          : t("story_state", { title: jobTitle(j), state: j.Paused ? t("paused") : said(j.State) }),
    running
      ? t("started_you_can_close_this_page", { time: ago(j.Started) })
      : t("it_starts_when_the_job_before"),
    j.CanCancel && btn(t("cancel"), () => confirmTask("cancel", { ID: j.ID }), "quiet"),
    ...(running ? [jobSteps(j)] : []),
    ...jobProgress(isBackup(j) ? { ...j, Stage: "" } : j),
  );
}

let storyFilter = "all";
function jobs() {
  const list = state.Jobs || [],
    live = working();
  const done = list.filter((j) => !inProgress(j));
  const waiting = list.filter((j) => inProgress(j) && j !== live);
  if (live) $("view").append(liveBand(live));
  else
    head(
      t("activity"),
      t("what_happened_with_newest_first", { name: active.Name }),
      btn(t("refresh"), () => load()),
    );
  if (!list.length) return empty(t("no_activity_yet"), t("jobs_and_download_links_will_appear"));
  if (waiting.length)
    $("view").append(
      el(
        "section",
        "story-day",
        el("h2", "", t("waiting")),
        div("panel", ...waiting.map((j) => storyRow(jobStory(j)))),
      ),
    );
  const stories = new Map(done.map((j) => [j, jobStory(j)]));
  // Open what needs a decision, such as a ready download or a failed backup.
  openStory ??= [...stories.values()].find((s) => s.urgent && daysFrom(s.time) > -2)?.id || "";
  const days = div("");
  const chips = div("chips");
  const draw = () => {
    chips.replaceChildren(
      ...Object.entries(storyKinds).flatMap(([key, kind]) => {
        const count = done.filter(kind.test).length;
        if (!count && key !== "all") return [];
        const chip = btn(key === "problem" ? kind.title + " " + count : kind.title, () => {
          storyFilter = key;
          redraw(draw);
        });
        chip.setAttribute("aria-pressed", key === storyFilter);
        return [chip];
      }),
    );
    days.replaceChildren(...storyDays(done.filter(storyKinds[storyFilter].test).map((j) => stories.get(j))));
  };
  if (!done.some(storyKinds[storyFilter].test)) storyFilter = "all";
  draw();
  if (done.length) $("view").append(chips, days);
}

// Finished jobs of every account. The service searches and pages the list.
function serverStory() {
  let page = 0,
    request = 0,
    target = "";
  const query = el("input", "");
  query.type = "search";
  query.placeholder = t("account_job_name_or_id");
  query.maxLength = 80;
  query.setAttribute("aria-label", query.placeholder);
  const results = div("");
  const status = el("p", "muted recent-status", "");
  status.setAttribute("role", "status");
  const newer = btn(t("newer"), () => read(Math.max(0, page - 50)));
  const older = btn(t("older"), () => read(page + 50));
  const chips = div("chips");
  const draw = () =>
    chips.replaceChildren(
      ...Object.entries({
        "": t("story_all"),
        attention: t("needs_attention"),
        completed: t("completed_2"),
        cancelled: t("cancelled_2"),
      }).map(([key, title]) => {
        const chip = btn(title, () => {
          target = key;
          redraw(draw);
          return read(0);
        });
        chip.setAttribute("aria-pressed", key === target);
        return chip;
      }),
    );
  async function read(offset = page) {
    const id = ++request;
    results.setAttribute("aria-busy", "true");
    try {
      const { RecentJobs: r } = await api("recentJobs", {
        Search: query.value,
        Target: target,
        Cursor: offset,
      });
      if (id !== request) return;
      const rows = r.Rows || [];
      page = offset;
      newer.hidden = !page;
      older.hidden = !r.Next;
      const period = r.Hours ? t("last_hours_2", { hours: r.Hours }) : t("all_retained_activity");
      status.textContent = rows.length
        ? period + " · " + t("of_2", { count: page + 1, count2: page + rows.length, total: r.Total })
        : t("no_finished_jobs_match_this_view");
      const days = storyDays(
        rows.map((j) => ({
          id: j.ID,
          symbol: storySymbol(j),
          title: j.Account + " · " + storyTitle(j),
          note: j.HookIssue ? t("hook_issue") : needsAttention(j) ? t("story_look") : "",
          bad: needsAttention(j),
          time: j.Finished,
          details: () => [
            div(
              "actions",
              btn(t("activity_for", { account: j.Account }), () => {
                storyFilter = "all";
                openStory = j.ID;
                keepStory = true;
                return load(j.Account, "activity");
              }),
            ),
            factLine(
              j.Attempt > 1 && t("attempts_2", { attempt: j.Attempt }),
              t("code", { id: j.ID.slice(0, 12) }),
            ),
          ],
        })),
      );
      redraw(() => results.replaceChildren(...days));
    } finally {
      if (id === request) results.setAttribute("aria-busy", "false");
    }
  }
  query.onkeydown = (e) => {
    if (e.key !== "Enter") return;
    e.preventDefault();
    read(0).catch(report);
  };
  newer.hidden = older.hidden = true;
  draw();
  return {
    read,
    element: div(
      "",
      div("story-tools", chips, query),
      results,
      div("actions story-pages", status, newer, older),
    ),
  };
}
