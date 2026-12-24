function activityButton(done) {
  return btn("History retention", () => manageActivity(done), "", "history");
}

function cleanupCounts(counts) {
  const box = div("cleanup-counts");
  for (const [label, value] of [
    ["Account activity", counts.Jobs],
    ["Shared runs", counts.Runs],
    ["Last-run summaries", counts.Reports],
    ["Cleared alerts", counts.Alerts],
  ]) {
    box.append(div("", el("span", "", label), el("strong", "", value.toLocaleString())));
  }
  return box;
}

async function manageActivity(done) {
  if (!isAdmin()) return;
  const seq = ++browseID;
  const current = () => seq === browseID && $("dialog").open && isAdmin();
  modal("History retention", el("p", "", "Loading server settings…"));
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
    if (e.status === 409) message.append(btn("Reload settings", () => manageActivity(done), "link"));
    message.focus();
  };
  function edit() {
    message.textContent = "";
    modal(
      "History retention",
      el("p", "", "Applies across this server. Cleanup runs when you save, at startup and hourly."),
      div(
        "queue-fields activity-private",
        el("label", "", "Activity history (days)", logs),
        el("label", "", "Cleared alerts (days)", alerts),
      ),
      el("p", "muted", "Zero turns off age-based cleanup. The existing 100-record limits still apply."),
      el("label", "dispatch", pause, "Pause automatic cleanup"),
      div("queue-fields", el("label", "", "Recent jobs (hours)", hours)),
      el("p", "muted", "This window filters the queue history. Zero shows all retained activity."),
      ...(initial.Last
        ? [
            el(
              "small",
              initial.Last.Failed ? "bad" : "muted",
              "Last check · " +
                when(initial.Last.Checked) +
                " · " +
                initial.Last.Failed +
                " failed writes · " +
                initial.Last.Deferred +
                " deferred",
            ),
          ]
        : []),
      message,
      div(
        "actions condition-actions",
        btn("Cancel", () => $("dialog").close()),
        btn("Preview changes", preview, "primary"),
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
      const age = (n) => (n ? n + (n === 1 ? " day" : " days") : "Off");
      modal(
        "Review history retention",
        el(
          "p",
          "",
          Activity.Paused
            ? "Automatic cleanup will be paused."
            : "Activity · " + age(Activity.LogDays) + " · Cleared alerts · " + age(Activity.AlertDays),
        ),
        el(
          "p",
          "muted",
          Activity.QueueHours
            ? "Recent jobs · Last " + Activity.QueueHours + " hours"
            : "Recent jobs · All retained activity",
        ),
        el("h3", "", "Records eligible now"),
        cleanupCounts(c),
        el("p", "muted", c.Protected + " protected records · " + c.Deferred + " deferred checks"),
        el("p", "", "Backups, open alerts, active operations and pending schedules stay in place."),
        ...(cleaning
          ? [
              el(
                "p",
                "bad",
                "Removing history is permanent. New records expire as they reach the selected age.",
              ),
            ]
          : []),
        message,
        div(
          "actions condition-actions",
          btn("Back", edit),
          btn(
            cleaning ? "Save and apply" : "Save settings",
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
        "History retention saved",
        el("p", "", Activity.Paused ? "Automatic cleanup is paused." : "Records removed in this check"),
        cleanupCounts(c),
        ...(c.Failed
          ? [
              el(
                "p",
                "bad",
                c.Failed + " writes failed. Check disk space and permissions before the next cleanup.",
              ),
            ]
          : []),
        ...(c.Deferred
          ? [el("p", "muted", c.Deferred + " checks deferred. Active work can finish before the next check.")]
          : []),
        el("p", "", "Update the recovery vault to include these settings."),
        div(
          "actions condition-actions",
          btn(
            "Done",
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
  query.placeholder = "Account, job name or ID";
  query.maxLength = 80;
  query.setAttribute("aria-label", query.placeholder);
  const stateFilter = groupSelect(
    { "": "All results", attention: "Needs attention", completed: "Completed", cancelled: "Cancelled" },
    "",
  );
  stateFilter.setAttribute("aria-label", "Job result");
  const results = div("panel history-rows recent-rows");
  const status = el("p", "muted recent-status", "");
  status.setAttribute("role", "status");
  const previous = btn("Newer", () => read(Math.max(0, page - 50)));
  const next = btn("Older", () => read(page + 50));
  const controls = div(
    "actions filters",
    query,
    stateFilter,
    btn("Search", () => read(0)),
    previous,
    next,
  );
  const current = () => seq === revision && tab === "queue" && results.isConnected;
  async function read(offset) {
    const id = ++request;
    status.textContent = "Loading finished jobs…";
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
        ? "Last " + r.Hours + (r.Hours === 1 ? " hour" : " hours")
        : "All retained activity";
      status.textContent =
        period +
        " · " +
        (rows.length ? page + 1 + "–" + (page + rows.length) + " of " + r.Total : "No matching jobs");
      results.replaceChildren();
      for (const row of rows) {
        const issue = row.Unconfirmed || !["Completed", "Cancelled"].includes(row.State);
        const account = btn(row.Account, () => load(row.Account, "activity"), "link");
        account.setAttribute("aria-label", "Activity for " + row.Account);
        results.append(
          div(
            "row",
            div(
              "grow",
              el("strong", "", jobTitle(row) || row.Action),
              el("small", "", "Finished " + when(row.Finished) + " · " + row.ID.slice(0, 12)),
              ...(row.Attempt > 1 ? [el("small", "muted", row.Attempt + " attempts")] : []),
            ),
            account,
            div(
              "queue-state",
              el(
                "strong",
                issue ? "bad" : row.State === "Completed" ? "ok" : "muted",
                row.Unconfirmed ? "Unconfirmed" : row.State,
              ),
              ...(row.HookIssue ? [el("small", "bad", "Hook issue")] : []),
            ),
          ),
        );
      }
      if (!rows.length)
        results.append(
          el("p", "monitor-empty", "No finished jobs match this view. Try another account or time window."),
        );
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
  document.title = "Recent jobs · TheBackup";
  head(
    "Recent jobs",
    "Choose an account to see its activity and recovery options.",
    btn("Back to queue", queueView),
    ...(!active?.Pilot ? [activityButton(() => read(0)), orphanButton()] : []),
    btn("Refresh", () => read(0)),
  );
  $("view").append(controls, status, results);
  await read(0);
}
