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
  modal("history", t("history_retention"), el("p", "", t("loading_server_settings")));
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
      "history",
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
        "history",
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
        "check",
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
