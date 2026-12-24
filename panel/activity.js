function activityButton(done) {
  return btn(t("history_retention"), () => manageActivity(done), "", "history");
}

function cleanupCounts(counts) {
  const box = div("cleanup-counts");
  for (const [label, value] of [
    [t("account_activity"), counts.Jobs],
    [t("shared_runs"), counts.Runs],
    [t("last_run_summaries"), counts.Reports],
    [t("cleared_alerts"), counts.Alerts],
  ]) {
    box.append(div("", el("span", "", label), el("strong", "", value.toLocaleString(locale))));
  }
  return box;
}

async function manageActivity(done) {
  if (!isAdmin()) return;
  const seq = ++browseID;
  const current = () => seq === browseID && $("dialog").open && isAdmin();
  modal(t("history_retention"), el("p", "", t("loading_server_settings")));
  const { Activity: initial } = await api("activityRetention");
  if (!current()) return;
  const policy = initial.Policy;
  const logs = queueNumber(policy.LogDays, 0, 36500);
  const alerts = queueNumber(policy.AlertDays, 0, 36500);
  const hours = queueNumber(policy.QueueHours, 0, 8760);
  const pause = el("input", "");
  pause.type = "checkbox";
  pause.checked = policy.Paused;
  const message = el("p", "bad");
  message.setAttribute("role", "alert");
  message.tabIndex = -1;
  const error = (e) => {
    if (!current() || e.locked) return;
    message.replaceChildren(e.message);
    if (e.status === 409) message.append(btn(t("reload_settings"), () => manageActivity(done), "link"));
    message.focus();
  };
  function edit() {
    message.textContent = "";
    modal(
      t("history_retention"),
      el("p", "", t("applies_across_this_server_cleanup_runs")),
      div(
        "queue-fields activity-private",
        el("label", "", t("activity_history_days"), logs),
        el("label", "", t("cleared_alerts_days"), alerts),
      ),
      el("p", "muted", t("zero_turns_off_age_based_cleanup")),
      el("label", "dispatch", pause, t("pause_automatic_cleanup")),
      div("queue-fields", el("label", "", t("recent_jobs_hours"), hours)),
      el("p", "muted", t("this_window_filters_the_queue_history")),
      ...(initial.Last
        ? [
            el(
              "small",
              initial.Last.Failed ? "bad" : "muted",
              t("last_check") +
                " · " +
                when(initial.Last.Checked) +
                " · " +
                t("failed_writes", { failed: initial.Last.Failed }) +
                " · " +
                t("deferred", { deferred: initial.Last.Deferred }),
            ),
          ]
        : []),
      message,
      div(
        "actions condition-actions",
        btn(t("cancel"), () => $("dialog").close()),
        btn(t("preview_changes"), preview, "primary"),
      ),
    );
  }
  async function preview() {
    for (const field of [logs, alerts, hours]) if (!field.reportValidity()) return;
    const Activity = {
      Revision: policy.Revision,
      LogDays: logs.valueAsNumber,
      AlertDays: alerts.valueAsNumber,
      QueueHours: hours.valueAsNumber,
      Paused: pause.checked,
    };
    message.textContent = "";
    try {
      const { Activity: review } = await api("previewActivityRetention", { Activity });
      if (!current()) return;
      const c = review.Counts;
      const cleaning = !Activity.Paused && (Activity.LogDays > 0 || Activity.AlertDays > 0);
      const age = (n) => (n ? (n === 1 ? t("day_2", { n }) : t("days_3", { n })) : t("off"));
      modal(
        t("review_history_retention"),
        el(
          "p",
          "",
          Activity.Paused
            ? t("automatic_cleanup_will_be_paused")
            : t("activity") +
                " · " +
                age(Activity.LogDays) +
                " · " +
                t("cleared_alerts") +
                " · " +
                age(Activity.AlertDays),
        ),
        el(
          "p",
          "muted",
          Activity.QueueHours
            ? t("recent_jobs") + " · " + t("last_hours", { queueHours: Activity.QueueHours })
            : t("recent_jobs") + " · " + t("all_retained_activity"),
        ),
        el("h3", "", t("records_eligible_now")),
        cleanupCounts(c),
        el(
          "p",
          "muted",
          t("protected_records", { protected: c.Protected }) +
            " · " +
            t("deferred_checks", { deferred: c.Deferred }),
        ),
        el("p", "", t("backups_open_alerts_active_operations_and")),
        ...(cleaning ? [el("p", "bad", t("removing_history_is_permanent_new_records"))] : []),
        message,
        div(
          "actions condition-actions",
          btn(t("back"), edit),
          btn(
            cleaning ? t("save_and_apply") : t("save_settings"),
            () => save(Activity, review.Approval),
            "primary",
          ),
        ),
      );
    } catch (e) {
      error(e);
    }
  }
  async function save(Activity, Approval) {
    try {
      const { Activity: result } = await api("saveActivityRetention", { Activity, Approval });
      if (!current()) return;
      const c = result.Counts;
      modal(
        t("history_retention_saved"),
        el("p", "", Activity.Paused ? t("automatic_cleanup_is_paused") : t("records_removed_in_this_check")),
        cleanupCounts(c),
        ...(c.Failed ? [el("p", "bad", t("writes_failed_check_disk_space_and", { failed: c.Failed }))] : []),
        ...(c.Deferred
          ? [el("p", "muted", t("checks_deferred_active_work_can_finish", { deferred: c.Deferred }))]
          : []),
        el("p", "", t("update_the_recovery_vault_to_include")),
        div(
          "actions condition-actions",
          btn(
            t("done"),
            async () => {
              $("dialog").close();
              if (done) await done();
            },
            "primary",
          ),
        ),
      );
    } catch (e) {
      error(e);
    }
  }
  edit();
}

async function recentJobs() {
  if (!isAdmin()) return;
  clearTimeout(timer);
  const seq = ++revision;
  let page = 0,
    request = 0;
  const query = el("input", "");
  query.type = "search";
  query.placeholder = t("account_job_name_or_id");
  query.maxLength = 80;
  query.setAttribute("aria-label", query.placeholder);
  const stateFilter = groupSelect(
    {
      "": t("all_results"),
      attention: t("needs_attention"),
      completed: t("completed_2"),
      cancelled: t("cancelled_2"),
    },
    "",
  );
  stateFilter.setAttribute("aria-label", t("job_result"));
  const results = div("panel history-rows recent-rows");
  const status = el("p", "muted recent-status", "");
  status.setAttribute("role", "status");
  const previous = btn(t("newer"), () => read(Math.max(0, page - 50)));
  const next = btn(t("older"), () => read(page + 50));
  const controls = div(
    "actions filters",
    query,
    stateFilter,
    btn(t("search"), () => read(0)),
    previous,
    next,
  );
  const current = () => seq === revision && tab === "queue" && results.isConnected;
  async function read(offset) {
    const id = ++request;
    status.textContent = t("loading_finished_jobs");
    results.setAttribute("aria-busy", "true");
    previous.hidden = next.hidden = true;
    try {
      const { RecentJobs: r } = await api("recentJobs", {
        Search: query.value,
        Target: stateFilter.value,
        Cursor: offset,
      });
      if (id !== request || !current()) return;
      const rows = r.Rows || [];
      page = offset;
      previous.hidden = !page;
      next.hidden = !r.Next;
      const period = r.Hours
        ? r.Hours === 1
          ? t("last_hour", { hours: r.Hours })
          : t("last_hours_2", { hours: r.Hours })
        : t("all_retained_activity");
      status.textContent =
        period +
        " · " +
        (rows.length
          ? t("of_2", { count: page + 1, count2: page + rows.length, total: r.Total })
          : t("no_matching_jobs"));
      results.replaceChildren();
      for (const row of rows) {
        const issue = row.Unconfirmed || !["Completed", "Cancelled"].includes(row.State);
        const account = btn(row.Account, () => load(row.Account, "activity"), "link");
        account.setAttribute("aria-label", t("activity_for", { account: row.Account }));
        results.append(
          div(
            "row",
            div(
              "grow",
              el("strong", "", jobTitle(row) || row.Action),
              el("small", "", t("finished", { date: when(row.Finished) }) + " · " + row.ID.slice(0, 12)),
              ...(row.Attempt > 1 ? [el("small", "muted", t("attempts_2", { attempt: row.Attempt }))] : []),
            ),
            account,
            div(
              "queue-state",
              el(
                "strong",
                issue ? "bad" : row.State === "Completed" ? "ok" : "muted",
                row.Unconfirmed ? t("unconfirmed") : said(row.State),
              ),
              ...(row.HookIssue ? [el("small", "bad", t("hook_issue"))] : []),
            ),
          ),
        );
      }
      if (!rows.length) results.append(el("p", "monitor-empty", t("no_finished_jobs_match_this_view")));
    } finally {
      if (id === request) results.setAttribute("aria-busy", "false");
    }
  }
  query.onkeydown = (e) => {
    if (e.key === "Enter") {
      e.preventDefault();
      read(0).catch(report);
    }
  };
  stateFilter.onchange = () => read(0).catch(report);
  $("view").replaceChildren();
  document.title = t("recent_jobs") + " · TheBackup";
  head(
    t("recent_jobs"),
    t("choose_an_account_to_see_its"),
    btn(t("back_to_queue"), queueView),
    ...(!active?.Pilot ? [activityButton(() => read(0)), orphanButton()] : []),
    btn(t("refresh"), () => read(0)),
  );
  $("view").append(controls, status, results);
  await read(0);
}
