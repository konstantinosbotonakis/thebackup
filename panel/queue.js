const priorities = { high: t("high"), normal: t("normal"), low: t("low") };
const prioritySelect = (value, inherit = false) =>
  groupSelect({ ...(inherit ? { "": t("account_default") } : {}), ...priorities }, value);

function queueNumber(value, min, max) {
  const input = el("input", "");
  input.type = "number";
  input.min = min;
  input.max = max;
  input.required = true;
  input.value = value;
  return input;
}

function queuePolicy() {
  const p = state.QueuePolicy || {};
  const fields = {};
  const priorities = div("queue-fields"),
    options = div("queue-fields");
  for (const [key, label] of Object.entries({
    Backup: t("backups"),
    Restore: t("restores"),
    Download: t("downloads_and_previews"),
    Maintenance: t("maintenance_and_copies"),
  })) {
    fields[key] = prioritySelect(p[key] || "normal");
    priorities.append(el("label", "", label, fields[key]));
  }
  for (const [key, label, min, max] of [
    [t("retries"), t("additional_attempts"), 0, 3],
    ["DelaySeconds", t("first_delay_in_seconds"), 5, 3600],
    ["SlowMinutes", t("run_time_in_minutes"), 0, 10080],
    ["StaleHours", t("full_backup_age_in_hours"), 0, 8760],
  ]) {
    fields[key] = queueNumber(p[key] || (key === "DelaySeconds" ? 60 : 0), min, max);
    options.append(el("label", "", label, fields[key]));
  }
  async function save() {
    const QueuePolicy = {};
    for (const [key, field] of Object.entries(fields)) {
      if (!field.reportValidity()) return;
      QueuePolicy[key] = field.type === "number" ? field.valueAsNumber : field.value;
    }
    const name = active.Name;
    const result = await api("queuePolicy", { QueuePolicy }, name);
    if (active.Name === name && tab === "policy") {
      state.QueuePolicy = result.State.QueuePolicy;
      notice(t("queue_policy_saved_for", { name }));
    }
  }
  return div(
    "panel settings",
    el("h3", "", t("default_priority")),
    el("p", "", t("these_settings_apply_to_new_jobs", { name: active.Name })),
    priorities,
    el("h3", "subhead", t("retries_and_queue_warnings")),
    el("p", "", t("only_capture_and_secondary_copy_failures")),
    options,
    el("p", "", t("the_server_queue_flags_slow_jobs")),
    div("actions", btn(t("save_queue_policy"), save, "primary")),
  );
}

function jobProgress(j) {
  const lines = [];
  if (j.Stage === "sharedStart") lines.push(t("waiting_for_the_shared_job_to"));
  if (j.Attempt && (j.RetryLimit || j.Attempt > 1))
    lines.push(t("attempt_of", { attempt: j.Attempt, count: 1 + (j.RetryLimit || 0) }));
  if (inProgress(j) && j.Stage === "replicate") lines.push(t("secondary_copy"));
  if (inProgress(j) && j.Stage === "retention") lines.push(t("retention"));
  if (inProgress(j) && j.Stage === "restoreMissing") lines.push(t("checking_the_account_package"));
  if (j.Action === "clone") {
    lines.push(t("clone_to", { target: j.Target }));
    if (j.State === "Running")
      lines.push(
        {
          sendClone: t("sending_and_verifying_changed_blocks"),
          applyClone: t("waiting_for_the_destinations_cpanel_report"),
        }[j.Stage] || t("packaging_the_live_account"),
      );
    if (j.Clone) {
      const c = j.Clone;
      if (j.State === "Review") lines.push(c.Refresh ? t("refreshed") : t("created"));
      lines.push(t("of_sent", { bytes: bytes(c.Sent), bytes2: bytes(c.Bytes) }));
      if (c.Skipped)
        lines.push(
          c.Skipped === 1
            ? t("unsafe_link_or_special_file_skipped", { skipped: c.Skipped })
            : t("unsafe_links_or_special_files_skipped", { skipped: c.Skipped }),
        );
    }
  }
  if (inProgress(j) && j.Stage === "applyAccount") lines.push(t("creating_the_account_in_cpanel"));
  if (inProgress(j) && j.Stage === "applySSL") lines.push(t("installing_and_checking_local_https"));
  if (inProgress(j) && j.Stage === "applyRouting") lines.push(t("checking_mail_delivery_changes"));
  if (inProgress(j) && j.Stage === "applyForwarders") lines.push(t("checking_mail_forwarding_changes"));
  if (inProgress(j) && j.Stage === "applyMailbox") lines.push(t("updating_and_checking_the_mailbox"));
  if (inProgress(j) && j.Stage === "applyDatabase") lines.push(t("switching_and_verifying_both_databases"));
  if (inProgress(j) && j.Stage === "applyDBUser") lines.push(t("verifying_database_access"));
  if (inProgress(j) && j.Stage === "applyFTP") lines.push(t("updating_and_checking_ftp_access"));
  if (j.State === "Retrying" && !j.Paused)
    lines.push(
      Date.parse(j.RetryAt) > Date.now() ? t("next_attempt", { date: when(j.RetryAt) }) : t("ready_to_retry"),
    );
  const parts = [];
  if (lines.length) parts.push(el("small", "", lines.join(" · ")));
  parts.push(...hookProgress(j));
  return parts;
}

function queueDialog(title, label, save, ...content) {
  modal(
    "queue",
    title,
    ...content,
    div(
      "actions",
      btn(t("go_back"), () => $("dialog").close()),
      btn(label, save, "primary"),
    ),
  );
}

function workerSettings(limits) {
  const workers = queueNumber(limits.Workers, 1, 16);
  const backups = queueNumber(limits.BackupWorkers, 1, 16);
  const paused = el("input", "");
  paused.type = "checkbox";
  paused.checked = limits.Paused;
  queueDialog(
    t("server_limits"),
    t("save_limits"),
    async () => {
      if (!workers.reportValidity()) return;
      backups.max = workers.value;
      if (!backups.reportValidity()) return;
      await queueChange("queueLimits", {
        Limits: {
          Workers: workers.valueAsNumber,
          BackupWorkers: backups.valueAsNumber,
          Paused: paused.checked,
        },
      });
    },
    div(
      "queue-fields",
      el("label", "", t("concurrent_jobs"), workers),
      el("label", "", t("concurrent_backups_and_clones"), backups),
    ),
    el("label", "dispatch", paused, t("pause_new_starts_on_this_server")),
    el("p", "muted", t("running_jobs_finish_normally_new_requests")),
  );
}

async function queueChange(action, data, name) {
  await api(action, data, name);
  $("dialog").close();
  if (tab !== "queue") return;
  notice(t("queue_updated"));
  await queueView();
}

function queueRow({ Job: j, Account: name, Slow }, busy) {
  const title = jobTitle(j);
  const change = (action, extra = {}) => queueChange(action, { ID: j.ID, ...extra }, name);
  const running = j.State === "Running";
  const actions = div("actions");
  if (!running) {
    actions.append(
      btn(t("priority_2"), () => {
        const select = prioritySelect(j.Priority || "normal");
        queueDialog(
          t("change_priority"),
          t("save_priority"),
          () => change("priority", { Priority: select.value }),
          el("p", "", name + " · " + title),
          el("label", "dispatch", t("priority_2"), select),
        );
      }),
    );
    actions.append(
      j.Paused ? btn(t("resume"), () => change("resumeJob")) : btn(t("pause"), () => change("pauseJob")),
    );
    if (!j.Paused && j.State === "Retrying" && Date.parse(j.RetryAt) > Date.now())
      actions.append(btn(t("retry_now"), () => change("retryNow")));
  }
  if (
    ![
      "applyAccount",
      "applyClone",
      "applyDNS",
      "applyCron",
      "applySSL",
      "applyFTP",
      "applyDBUser",
      "applyDatabase",
      "applyMailbox",
      "applyForwarders",
      "applyRouting",
      "afterHook",
    ].includes(j.Stage)
  )
    actions.append(
      btn(
        t("cancel"),
        () =>
          queueDialog(
            t("cancel_this_job"),
            t("cancel_job"),
            () => change("cancel"),
            el("p", "", name + " · " + title + " · " + j.ID.slice(0, 12)),
            el("p", "muted", t("cancelling_work_already_in_progress_can")),
          ),
        "link bad",
      ),
    );
  const waits = !running && !j.Paused && busy.has(name);
  const priority = t("priority", { value: priorities[j.Priority || "normal"] });
  return storyRow({
    id: j.ID,
    symbol: [running ? "activity" : "clock", Slow ? "fail" : running ? "busy" : ""],
    title: name + " · " + title,
    note: [
      j.Paused ? t("paused") : Slow ? t("running_long") : said(j.State),
      running ? ago(j.Started) : priority,
    ].join(" · "),
    bad: Slow,
    time: running ? j.Started : j.Created,
    details: () => [
      ...problemBox(j),
      ...jobProgress(j),
      ...(waits ? [el("small", "", t("waiting_for_the_current_job_on"))] : []),
      ...(j.GroupRun ? [btn(t("view_shared_run"), () => sharedHistory(j.GroupRun), "link")] : []),
      actions,
      factLine(running && priority, t("code", { id: j.ID.slice(0, 12) })),
    ],
  });
}
let finished, queueIDs;
async function queueView(again = false) {
  clearTimeout(timer);
  if (!again) finished = serverStory();
  const seq = ++revision;
  $("view").setAttribute("aria-busy", "true");
  const {
    Queue: { Items, Limits, Warnings, Critical },
  } = await api("queue");
  if (seq !== revision || tab !== "queue") return;
  document.title = t("queue") + " · TheBackup";
  const rows = Items || [];
  const busy = new Set(rows.filter((r) => r.Job.State === "Running").map((r) => r.Account));
  $("view").replaceChildren();
  $("view").setAttribute("aria-busy", "false");
  const more = moreMenu(
    btn(t("refresh"), () => queueView()),
    ...(!active?.Pilot
      ? [
          btn(t("server_limits"), () => workerSettings(Limits)),
          btn(t("backup_monitoring"), monitorScreen),
          hookButton(),
          activityButton(() => finished.read(0)),
          orphanButton(),
        ]
      : []),
  );
  $("view").append(
    band(
      busy.size
        ? t("queue_running", { count: busy.size, workers: Limits.Workers, waiting: rows.length - busy.size })
        : rows.length
          ? t("queue_waiting", { count: rows.length })
          : t("queue_idle"),
      Limits.Paused
        ? t("new_starts_are_paused_running_jobs")
        : rows.length
          ? t("one_job_at_a_time_per")
          : t("queue_idle_text"),
      div("actions", ...more),
      ...(busy.size ? [div("band-pulse")] : []),
    ),
  );
  if (Critical)
    $("view").append(
      div(
        "why band-alert",
        Critical === 1
          ? t("job_needs_attention", { critical: Critical })
          : t("jobs_need_attention", { critical: Critical }),
        btn(t("review_alerts"), monitorScreen, "link"),
      ),
    );
  if (Warnings?.length) {
    const warnings = div("panel");
    for (const row of Warnings)
      warnings.append(
        div(
          "row",
          div(
            "",
            el("strong", "", row.Account),
            el("small", "", t("last_full_backup") + " · " + when(row.LastFull)),
          ),
          el("strong", "bad", t("overdue") + " · " + t("h_limit", { hours: row.Hours })),
          btn(t("recovery_points_2"), () => load(row.Account, "history")),
        ),
      );
    $("view").append(el("section", "story-day", el("h2", "", t("full_backups_overdue")), warnings));
  }
  if (rows.length)
    $("view").append(
      el(
        "section",
        "story-day",
        el("h2", "", t("story_now")),
        div("panel", ...rows.map((r) => queueRow(r, busy))),
      ),
    );
  $("view").append(finished.element);
  // Read the finished jobs again only when the queue has changed.
  const ids = rows.map((r) => r.Job.ID).join();
  if (!again || ids !== queueIDs) finished.read(0).catch(report);
  queueIDs = ids;
  function refresh() {
    if (tab !== "queue" || seq !== revision) return;
    if ($("dialog").open || $("view").contains(document.activeElement)) timer = setTimeout(refresh, 5000);
    else queueView(true).catch(report);
  }
  timer = setTimeout(refresh, rows.length ? 5000 : 30000);
}
