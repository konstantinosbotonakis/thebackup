function prioritySelect(value, inherit = false) {
  const box = el("select", "");
  if (inherit) box.append(new Option("Account default", ""));
  for (const key of ["high", "normal", "low"])
    box.append(new Option(key[0].toUpperCase() + key.slice(1), key));
  box.value = value;
  return box;
}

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
    Backup: "Backups",
    Restore: "Restores",
    Download: "Downloads and previews",
    Maintenance: "Maintenance and copies",
  })) {
    fields[key] = prioritySelect(p[key] || "normal");
    priorities.append(el("label", "", label, fields[key]));
  }
  for (const [key, label, min, max] of [
    ["Retries", "Additional attempts", 0, 3],
    ["DelaySeconds", "First delay in seconds", 5, 3600],
    ["SlowMinutes", "Run time in minutes", 0, 10080],
    ["StaleHours", "Full backup age in hours", 0, 8760],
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
      notice("Queue policy saved for " + name + ".");
    }
  }
  return div(
    "panel settings",
    el("h3", "", "Default priority"),
    el(
      "p",
      "",
      "These settings apply to new jobs for " + active.Name + ". Named backups can override the default.",
    ),
    priorities,
    el("h3", "subhead", "Retries and queue warnings"),
    el(
      "p",
      "",
      "Only capture and secondary copy failures can retry automatically. The delay doubles after each attempt. Set attempts to zero to disable retries.",
    ),
    options,
    el(
      "p",
      "",
      "The server queue flags slow jobs and overdue full backups. Set either time limit to zero to turn off that warning.",
    ),
    div("actions", btn("Save queue policy", save, "primary")),
  );
}

function jobProgress(j) {
  const lines = [];
  if (j.Stage === "sharedStart") lines.push("Waiting for the shared job to start");
  if (j.Attempt && (j.RetryLimit || j.Attempt > 1))
    lines.push("Attempt " + j.Attempt + " of " + (1 + (j.RetryLimit || 0)));
  if (inProgress(j) && j.Stage === "replicate") lines.push("Secondary copy");
  if (inProgress(j) && j.Stage === "retention") lines.push("Retention");
  if (inProgress(j) && j.Stage === "restoreMissing") lines.push("Checking the account package");
  if (j.Action === "clone") {
    lines.push("Clone to " + j.Target);
    if (j.State === "Running")
      lines.push(
        {
          sendClone: "Sending and verifying changed blocks",
          applyClone: "Waiting for the destination’s cPanel report",
        }[j.Stage] || "Packaging the live account",
      );
    if (j.Clone) {
      const c = j.Clone;
      if (j.State === "Review") lines.push(c.Refresh ? "Refreshed" : "Created");
      lines.push(bytes(c.Sent) + " of " + bytes(c.Bytes) + " sent");
      if (c.Skipped)
        lines.push(
          c.Skipped +
            (c.Skipped === 1
              ? " unsafe link or special file skipped"
              : " unsafe links or special files skipped"),
        );
    }
  }
  if (inProgress(j) && j.Stage === "applyAccount") lines.push("Creating the account in cPanel");
  if (inProgress(j) && j.Stage === "applySSL") lines.push("Installing and checking local HTTPS");
  if (inProgress(j) && j.Stage === "applyRouting") lines.push("Checking mail delivery changes");
  if (inProgress(j) && j.Stage === "applyForwarders") lines.push("Checking mail forwarding changes");
  if (inProgress(j) && j.Stage === "applyMailbox") lines.push("Updating and checking the mailbox");
  if (inProgress(j) && j.Stage === "applyDatabase") lines.push("Switching and verifying both databases");
  if (inProgress(j) && j.Stage === "applyDBUser") lines.push("Verifying database access");
  if (inProgress(j) && j.Stage === "applyFTP") lines.push("Updating and checking FTP access");
  if (j.State === "Retrying" && !j.Paused)
    lines.push(Date.parse(j.RetryAt) > Date.now() ? "Next attempt " + when(j.RetryAt) : "Ready to retry");
  const parts = [];
  if (lines.length) parts.push(el("small", "", lines.join(" · ")));
  parts.push(...hookProgress(j));
  if (j.Problem && j.State !== "Cancelled")
    parts.push(el("small", j.State === "Review" ? "muted" : "bad", j.Problem));
  return parts;
}

function queueDialog(title, label, save, ...content) {
  modal(
    title,
    ...content,
    div(
      "actions",
      btn("Go back", () => $("dialog").close()),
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
    "Server limits",
    "Save limits",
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
      el("label", "", "Concurrent jobs", workers),
      el("label", "", "Concurrent backups and clones", backups),
    ),
    el("label", "dispatch", paused, "Pause new starts on this server"),
    el(
      "p",
      "muted",
      "Running jobs finish normally. New requests and schedules can still join the queue. Each account runs one job at a time.",
    ),
  );
}

async function queueChange(action, data, name) {
  await api(action, data, name);
  $("dialog").close();
  if (tab !== "queue") return;
  notice("Queue updated.");
  await queueView();
}

function queueRow({ Job: j, Account: name, Slow }, busy) {
  const title = jobTitle(j);
  const change = (action, extra = {}) => queueChange(action, { ID: j.ID, ...extra }, name);
  const running = j.State === "Running";
  const actions = div("actions");
  if (!running) {
    actions.append(
      btn("Priority", () => {
        const select = prioritySelect(j.Priority || "normal");
        queueDialog(
          "Change priority",
          "Save priority",
          () => change("priority", { Priority: select.value }),
          el("p", "", name + " · " + title),
          el("label", "dispatch", "Priority", select),
        );
      }),
    );
    actions.append(
      j.Paused ? btn("Resume", () => change("resumeJob")) : btn("Pause", () => change("pauseJob")),
    );
    if (!j.Paused && j.State === "Retrying" && Date.parse(j.RetryAt) > Date.now())
      actions.append(btn("Retry now", () => change("retryNow")));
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
        "Cancel",
        () =>
          queueDialog(
            "Cancel this job?",
            "Cancel job",
            () => change("cancel"),
            el("p", "", name + " · " + title + " · " + j.ID.slice(0, 12)),
            el(
              "p",
              "muted",
              "Cancelling work already in progress can leave a partial result. Check Activity before starting again.",
            ),
          ),
        "link bad",
      ),
    );
  const text = div(
    "grow",
    btn(name, () => load(name, "activity"), "link"),
    el("strong", "", title),
    el(
      "small",
      "",
      (running ? "Started " + when(j.Started) : "Requested " + when(j.Created)) + " · " + j.ID.slice(0, 12),
    ),
    ...jobProgress(j),
  );
  if (j.GroupRun) text.append(btn("View shared run", () => sharedHistory(j.GroupRun), "link"));
  if (!running && !j.Paused && busy.has(name))
    text.append(el("small", "", "Waiting for the current job on this account."));
  const status = div(
    "queue-state",
    el("strong", Slow ? "bad" : "", j.Paused ? "Paused" : Slow ? "Running long" : j.State),
    el("small", "", (j.Priority || "normal") + " priority"),
  );
  const row = div("row queue-row", text, status, actions);
  row.setAttribute("role", "group");
  row.setAttribute("aria-label", name + " · " + title + " · " + j.ID.slice(0, 12));
  return row;
}

async function queueView() {
  clearTimeout(timer);
  const seq = ++revision;
  $("view").setAttribute("aria-busy", "true");
  const {
    Queue: { Items, Limits, Warnings, Critical },
  } = await api("queue");
  if (seq !== revision || tab !== "queue") return;
  document.title = "Queue · TheBackup";
  const rows = Items || [];
  const busy = new Set(rows.filter((r) => r.Job.State === "Running").map((r) => r.Account));
  const held = rows.filter((r) => r.Job.Paused).length;
  $("view").replaceChildren();
  $("view").setAttribute("aria-busy", "false");
  head(
    "Server queue",
    Limits.Paused
      ? "New starts are paused. Running jobs can finish."
      : "One job at a time per account. Older requests gain priority as they wait.",
    btn("Refresh", () => queueView()),
    btn("Recent jobs", recentJobs, "", "history"),
    ...(!active?.Pilot ? [btn("Backup monitoring", monitorScreen, "", "activity")] : []),
    ...(!active?.Pilot
      ? [hookButton(), btn("Server limits", () => workerSettings(Limits), "primary", "policy")]
      : []),
  );
  $("view").append(
    div(
      "panel summary",
      metric("Running", busy.size + " of " + Limits.Workers, "activity"),
      metric("Waiting", String(rows.length - busy.size - held), "queue"),
      metric("Paused jobs", String(held), "history"),
    ),
  );
  if (Critical)
    $("view").append(
      div(
        "monitor-critical",
        el("strong", "bad", Critical + (Critical === 1 ? " job needs attention" : " jobs need attention")),
        btn("Review alerts", monitorScreen, "link", "arrow"),
      ),
    );
  if (Warnings?.length) {
    const warnings = div("panel");
    for (const row of Warnings)
      warnings.append(
        div(
          "row",
          div("", el("strong", "", row.Account), el("small", "", "Last full backup · " + when(row.LastFull))),
          el("strong", "bad", "Overdue · " + row.Hours + " h limit"),
          btn("Recovery points", () => load(row.Account, "history")),
        ),
      );
    $("view").append(el("h2", "subhead", "Full backups overdue"), warnings);
  }
  $("view").append(el("h2", "subhead", "Current jobs"));
  if (!rows.length) empty("Queue is empty", "Open Recent jobs to see finished operations across accounts.");
  else $("view").append(div("panel", ...rows.map((r) => queueRow(r, busy))));
  function refresh() {
    if (tab !== "queue" || seq !== revision) return;
    if ($("dialog").open || $("view").contains(document.activeElement)) timer = setTimeout(refresh, 5000);
    else queueView().catch(report);
  }
  timer = setTimeout(refresh, rows.length ? 5000 : 30000);
}
