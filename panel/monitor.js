const monitorNames = {
  GapMinutes: "No backup for",
  RunMinutes: "Running for",
  WaitMinutes: "Waiting for",
  LimitMinutes: "Stop attempt after",
};
const monitorReasons = {
  missing: "No backup",
  missingClone: "No clone",
  running: "Running too long",
  waiting: "Waiting too long",
};
const monitorUnit = (n) => (n && n % 1440 === 0 ? 1440 : n && n % 60 === 0 ? 60 : 1);
function monitorSpan(minutes) {
  const unit = monitorUnit(minutes),
    n = minutes / unit;
  return (
    n.toLocaleString() +
    " " +
    (unit === 1440 ? "day" : unit === 60 ? "hour" : "minute") +
    (n === 1 ? "" : "s")
  );
}
function describeMonitor(m) {
  const rules = Object.entries(monitorNames).filter(([key]) => m?.[key]);
  return rules.length
    ? "Thresholds · " + rules.map(([key, title]) => title + " " + monitorSpan(m[key])).join(" · ")
    : "";
}
function monitorEditor(value = {}, clone = false) {
  const fields = {};
  const rows = div("monitor-fields");
  const summary = el("summary", "", clone ? "Clone monitoring" : "Backup monitoring");
  const element = el(
    "details",
    "monitor-editor",
    summary,
    el(
      "p",
      "",
      "Zero turns off an alert. Each attempt stops at its time limit. Configure email in Queue → Backup monitoring.",
    ),
    rows,
  );
  element.open = !!describeMonitor(value);
  for (const [key, title] of Object.entries(
    clone ? { ...monitorNames, GapMinutes: "No clone for" } : monitorNames,
  )) {
    const current = key === "LimitMinutes" ? value[key] || 720 : value[key] || 0;
    const unit = el("select", "");
    for (const [amount, name] of [
      [1, "Minutes"],
      [60, "Hours"],
      [1440, "Days"],
    ])
      unit.append(new Option(name, amount));
    unit.value = String(current ? monitorUnit(current) : key === "GapMinutes" ? 1440 : 1);
    const input = queueNumber(current / Number(unit.value), key === "LimitMinutes" ? 1 : 0, 527040);
    input.setAttribute("aria-label", title);
    unit.setAttribute("aria-label", title + " · unit");
    fields[key] = { input, unit };
    rows.append(div("monitor-field", el("span", "", title), div("monitor-duration", input, unit)));
    const update = () => {
      input.max = String(527040 / Number(unit.value));
      fields.RunMinutes?.input.setCustomValidity("");
    };
    input.oninput = unit.onchange = update;
    update();
  }
  function read() {
    const result = {};
    for (const [key, { input, unit }] of Object.entries(fields)) {
      if (!input.checkValidity()) {
        element.open = true;
        input.reportValidity();
        return null;
      }
      result[key] = input.valueAsNumber * Number(unit.value);
    }
    if (result.RunMinutes >= result.LimitMinutes) {
      element.open = true;
      fields.RunMinutes.input.setCustomValidity("Set the running alert earlier than the time limit.");
      fields.RunMinutes.input.reportValidity();
      return null;
    }
    if (result.LimitMinutes === 720) result.LimitMinutes = 0;
    return result;
  }
  return { element, read };
}

function monitorDeliveryEditor(settings, done) {
  const frequency = el("select", "");
  for (const [value, title] of [
    ["", "WHM only"],
    ["immediate", "Email on new alerts"],
    ["daily", "Daily email summary"],
  ])
    frequency.append(new Option(title, value));
  frequency.value = settings.Frequency;
  const email = el("input", "");
  email.type = "email";
  email.autocomplete = "off";
  email.value = settings.Email;
  email.maxLength = 254;
  const hours = el("select", "");
  for (let i = 0; i < 24; i++) hours.append(new Option(String(i).padStart(2, "0") + ":00 UTC", i));
  hours.value = String(settings.HourUTC);
  const recipient = el("label", "", "Server alert address", email);
  const time = el("label", "", "Daily delivery time", hours);
  const note = el("p", "");
  const error = div("bad condition-error");
  error.setAttribute("role", "alert");
  const update = () => {
    time.hidden = frequency.value !== "daily";
    recipient.hidden = !frequency.value;
    email.required = !!frequency.value;
    note.textContent = !frequency.value
      ? "Keep alerts in WHM. Saving clears the delivery address."
      : frequency.value === "immediate"
        ? "Send a summary when new alerts open. Existing alerts are included when you enable delivery."
        : "The next summary includes active alerts and recently cleared alerts. No email is sent when there is nothing to report.";
  };
  frequency.onchange = update;
  update();
  const save = btn(
    "Save delivery",
    async () => {
      if (!recipient.hidden && !email.reportValidity()) return;
      const Delivery = {
        Revision: settings.Revision,
        Email: frequency.value ? email.value.trim() : "",
        Frequency: frequency.value,
        HourUTC: Number(hours.value),
      };
      try {
        await api("saveMonitorDelivery", { Delivery });
        $("dialog").close();
        await done();
      } catch (e) {
        error.textContent = e.message;
      }
    },
    "primary",
  );
  modal(
    "Monitor delivery",
    el(
      "p",
      "",
      "Server-wide · Critical alerts from monitored jobs. Email contains counts only. Account failure alerts are configured separately.",
    ),
    div("queue-fields monitor-private", el("label", "", "Delivery", frequency), recipient, time),
    note,
    error,
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      save,
    ),
  );
}

async function monitorScreen() {
  clearTimeout(timer);
  const seq = ++revision;
  $("view").setAttribute("aria-busy", "true");
  let { Monitoring: report } = await api("monitoring");
  if (seq !== revision || tab !== "queue") return;
  $("view").replaceChildren();
  $("view").setAttribute("aria-busy", "false");
  const stamp = el("p", "muted");
  const totals = div("panel summary");
  const output = div("panel");
  const count = el("span", "muted");
  count.setAttribute("role", "status");
  const delivery = div("monitor-mail");
  const query = el("input", "");
  query.type = "search";
  query.placeholder = "Find an account or job";
  query.setAttribute("aria-label", query.placeholder);
  const status = el("select", "");
  status.setAttribute("aria-label", "Monitor status");
  for (const [key, title] of [
    ["all", "All monitored jobs"],
    ["critical", "Critical only"],
    ["cleared", "Recently cleared"],
  ])
    status.append(new Option(title, key));
  let limit = 50;
  function draw() {
    const all = report.Rows || [],
      recent = report.Recent || [];
    const history = status.value === "cleared";
    const filter = query.value.trim().toLowerCase();
    const matches = (history ? recent : all).filter(
      (r) =>
        (status.value !== "critical" || r.Alerts?.length) &&
        (r.Name + " " + r.Account).toLowerCase().includes(filter),
    );
    count.textContent = Math.min(limit, matches.length) + " of " + matches.length;
    const rows = document.createDocumentFragment();
    for (const row of matches.slice(0, limit)) {
      const alerts = history ? [row.Reason] : row.Alerts || [];
      const detail = div(
        "grow",
        el("strong", "", row.Name),
        el("small", "muted", [row.Shared ? "Shared job" : "", row.Account].filter(Boolean).join(" · ")),
      );
      const issues = div("monitor-info");
      if (history) {
        detail.append(el("small", "", "Cleared " + when(row.Closed)));
        issues.append(
          el("strong", "", monitorReasons[row.Reason] + " · " + monitorSpan(row.Minutes)),
          el("small", "muted", "Since " + when(row.Since)),
        );
      } else {
        detail.append(
          el("small", "", (row.Clone ? "Last clone handoff · " : "Last backup · ") + when(row.LastBackup)),
          el("small", "muted", describeMonitor(row.Monitor)),
        );
        if (alerts.length)
          issues.append(
            el("strong", "bad", "Critical · " + alerts.map((a) => monitorReasons[a]).join(" · ")),
          );
        issues.append(
          el(
            "small",
            "",
            row.Status + (row.Started || row.Queued ? " since " + when(row.Started || row.Queued) : ""),
          ),
        );
        if (row.Next) issues.append(el("small", "muted", "Next threshold · " + when(row.Next)));
      }
      const item = div("row monitor-row", detail, issues);
      if (row.Account && accounts.some((a) => a.Name === row.Account && !a.Held)) {
        const activity = btn("Activity", () => load(row.Account, "activity"), "", "activity");
        activity.setAttribute("aria-label", "Activity for " + row.Account + " · " + row.Name);
        item.append(activity);
      }
      rows.append(item);
    }
    if (!matches.length)
      rows.append(
        el(
          "p",
          "monitor-empty",
          !all.length && !history
            ? "No active monitors. Set thresholds in a backup job or in Settings for the default backup."
            : history
              ? "No cleared alerts match."
              : "No jobs match this view.",
        ),
      );
    if (limit < matches.length)
      rows.append(
        btn(
          "Show more",
          () => {
            const index = limit;
            limit += 50;
            draw();
            output.children[index].tabIndex = -1;
            output.children[index].focus();
          },
          "link monitor-more",
        ),
      );
    output.replaceChildren(rows);
  }
  function refresh() {
    const d = report.Delivery,
      last = report.Last;
    totals.replaceChildren(
      metric("Monitored jobs", String(report.Rows?.length || 0), "plans"),
      metric("Critical jobs", String(report.Critical), "activity"),
      metric("Running", String(report.Rows?.filter((r) => r.Status === "Running").length || 0), "queue"),
    );
    stamp.textContent =
      "Checked " + when(report.Checked) + " · Shared jobs show the accounts from the last run.";
    const mode =
      d.Frequency === "immediate"
        ? "Email on new alerts"
        : d.Frequency === "daily"
          ? "Daily email · " + String(d.HourUTC).padStart(2, "0") + ":00 UTC"
          : "WHM only";
    const summary = div("grow", el("strong", "", mode));
    if (report.Sending) summary.append(el("small", "", "Sending alert summary…"));
    else if (last.Status) {
      const label = {
        Accepted: "Accepted by the local mail service",
        Failed: "Mail handoff failed. The service will retry pending alerts.",
        Unconfirmed: "Mail delivery unconfirmed. Verify the last handoff.",
      }[last.Status];
      summary.append(
        el("small", last.Status === "Accepted" ? "muted" : "bad", label + " · " + when(last.Time)),
      );
    }
    const manage = btn("Monitor delivery", () => monitorDeliveryEditor(d, monitorScreen), "", "mail");
    manage.disabled = report.Unavailable;
    if (report.Unavailable)
      summary.append(
        el(
          "small",
          "bad",
          "Monitor history and email are paused. Check the private monitor files and restart the service.",
        ),
      );
    else if (report.WriteFailed)
      summary.append(
        el("small", "bad", "Could not record monitor history. Check available disk space and permissions."),
      );
    delivery.replaceChildren(summary, manage);
    draw();
  }
  const reset = () => {
    limit = 50;
    draw();
  };
  query.oninput = status.onchange = reset;
  head(
    "Backup monitoring",
    "Critical alerts appear here for each monitored backup job.",
    btn("Back to queue", queueView),
    activityButton(monitorScreen),
    btn("Refresh", monitorScreen),
  );
  $("view").append(totals, delivery, stamp, div("monitor-filters", query, status, count), output);
  refresh();
  async function poll() {
    if (seq !== revision || tab !== "queue") return;
    if (
      !$("dialog").open &&
      !output.contains(document.activeElement) &&
      !delivery.contains(document.activeElement)
    ) {
      const next = await api("monitoring");
      if (seq !== revision || tab !== "queue") return;
      report = next.Monitoring;
      refresh();
    }
    schedule();
  }
  function schedule() {
    timer = setTimeout(() => poll().catch(reportError), 15000);
  }
  function reportError(e) {
    if (seq === revision) {
      stamp.textContent = "Could not refresh monitoring. " + e.message;
      schedule();
    }
  }
  schedule();
}
