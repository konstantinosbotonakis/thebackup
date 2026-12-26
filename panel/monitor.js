const monitorNames = {
  GapMinutes: t("no_backup_for"),
  RunMinutes: t("running_for"),
  WaitMinutes: t("waiting_for"),
  LimitMinutes: t("stop_attempt_after"),
};
const monitorReasons = {
  missing: t("no_backup"),
  missingClone: t("no_clone"),
  running: t("running_too_long"),
  waiting: t("waiting_too_long"),
};
const monitorUnit = (n) => (n && n % 1440 === 0 ? 1440 : n && n % 60 === 0 ? 60 : 1);
function monitorSpan(minutes) {
  const unit = monitorUnit(minutes),
    n = minutes / unit;
  return amount(n, unit === 1440 ? "day" : unit === 60 ? "hour" : "minute");
}
function describeMonitor(m) {
  const rules = Object.entries(monitorNames).filter(([key]) => m?.[key]);
  return rules.length
    ? t("thresholds") + " · " + rules.map(([key, title]) => title + " " + monitorSpan(m[key])).join(" · ")
    : "";
}
function monitorEditor(value = {}, clone = false) {
  const fields = {};
  const rows = div("monitor-fields");
  const summary = el("summary", "", clone ? t("clone_monitoring") : t("backup_monitoring"));
  const element = el(
    "details",
    "monitor-editor",
    summary,
    el("p", "", t("zero_turns_off_an_alert_each")),
    rows,
  );
  element.open = !!describeMonitor(value);
  for (const [key, title] of Object.entries(
    clone ? { ...monitorNames, GapMinutes: t("no_clone_for") } : monitorNames,
  )) {
    const current = key === "LimitMinutes" ? value[key] || 720 : value[key] || 0;
    const unit = el("select", "");
    for (const [amount, name] of [
      [1, t("minutes")],
      [60, t("hours")],
      [1440, t("days_2")],
    ])
      unit.append(new Option(name, amount));
    unit.value = String(current ? monitorUnit(current) : key === "GapMinutes" ? 1440 : 1);
    const input = queueNumber(current / Number(unit.value), key === "LimitMinutes" ? 1 : 0, 527040);
    input.setAttribute("aria-label", title);
    unit.setAttribute("aria-label", title + " · " + t("unit"));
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
        reveal(input).reportValidity();
        return null;
      }
      result[key] = input.valueAsNumber * Number(unit.value);
    }
    if (result.RunMinutes >= result.LimitMinutes) {
      fields.RunMinutes.input.setCustomValidity(t("set_the_running_alert_earlier_than"));
      reveal(fields.RunMinutes.input).reportValidity();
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
    ["", t("whm_only")],
    ["immediate", t("email_on_new_alerts")],
    ["daily", t("daily_email_summary")],
  ])
    frequency.append(new Option(title, value));
  frequency.value = settings.Frequency;
  const email = el("input", "");
  email.type = "email";
  email.autocomplete = "off";
  email.value = settings.Email;
  email.maxLength = 254;
  const hours = el("select", "");
  for (let i = 0; i < 24; i++) hours.append(new Option(t("00_utc", { n: String(i).padStart(2, "0") }), i));
  hours.value = String(settings.HourUTC);
  const recipient = el("label", "", t("server_alert_address"), email);
  const time = el("label", "", t("daily_delivery_time"), hours);
  const note = el("p", "");
  const error = div("bad condition-error");
  error.setAttribute("role", "alert");
  const update = () => {
    time.hidden = frequency.value !== "daily";
    recipient.hidden = !frequency.value;
    email.required = !!frequency.value;
    note.textContent = !frequency.value
      ? t("keep_alerts_in_whm_saving_clears")
      : frequency.value === "immediate"
        ? t("send_a_summary_when_new_alerts")
        : t("the_next_summary_includes_active_alerts");
  };
  frequency.onchange = update;
  update();
  const save = btn(
    t("save_delivery"),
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
    "activity",
    t("monitor_delivery"),
    el("p", "", t("server_wide") + " · " + t("critical_alerts_from_monitored_jobs_email")),
    div("queue-fields monitor-private", el("label", "", t("delivery"), frequency), recipient, time),
    note,
    error,
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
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
  query.placeholder = t("find_an_account_or_job");
  query.setAttribute("aria-label", query.placeholder);
  const status = el("select", "");
  status.setAttribute("aria-label", t("monitor_status"));
  for (const [key, title] of [
    ["all", t("all_monitored_jobs")],
    ["critical", t("critical_only")],
    ["cleared", t("recently_cleared")],
  ])
    status.append(new Option(title, key));
  let limit = 50;
  // Only the backup without a job has its name from the service.
  const nameOfJob = (row) => (row.PlanID ? row.Name : t("default_backup"));
  function draw() {
    const all = report.Rows || [],
      recent = report.Recent || [];
    const history = status.value === "cleared";
    const filter = query.value.trim().toLowerCase();
    const matches = (history ? recent : all).filter(
      (r) =>
        (status.value !== "critical" || r.Alerts?.length) &&
        (nameOfJob(r) + " " + r.Account).toLowerCase().includes(filter),
    );
    count.textContent = t("of_3", { count: Math.min(limit, matches.length), count2: matches.length });
    const rows = document.createDocumentFragment();
    for (const row of matches.slice(0, limit)) {
      const alerts = history ? [row.Reason] : row.Alerts || [];
      const detail = div(
        "grow",
        el("strong", "", nameOfJob(row)),
        el("small", "muted", [row.Shared ? t("shared_job") : "", row.Account].filter(Boolean).join(" · ")),
      );
      const issues = div("monitor-info");
      if (history) {
        detail.append(el("small", "", t("cleared", { date: when(row.Closed) })));
        issues.append(
          el("strong", "", monitorReasons[row.Reason] + " · " + monitorSpan(row.Minutes)),
          el("small", "muted", t("since", { date: when(row.Since) })),
        );
      } else {
        detail.append(
          el(
            "small",
            "",
            (row.Clone ? t("last_clone_handoff") + " · " : t("last_backup_3") + " · ") + when(row.LastBackup),
          ),
          el("small", "muted", describeMonitor(row.Monitor)),
        );
        if (alerts.length)
          issues.append(
            el("strong", "bad", t("critical") + " · " + alerts.map((a) => monitorReasons[a]).join(" · ")),
          );
        issues.append(
          el(
            "small",
            "",
            row.Started || row.Queued
              ? t("since_2", { status: said(row.Status), date: when(row.Started || row.Queued) })
              : said(row.Status),
          ),
        );
        if (row.Next) issues.append(el("small", "muted", t("next_threshold") + " · " + when(row.Next)));
      }
      const item = div("row monitor-row", detail, issues);
      if (row.Account && accounts.some((a) => a.Name === row.Account && !a.Held)) {
        const activity = btn(t("activity"), () => load(row.Account, "activity"), "", "activity");
        activity.setAttribute(
          "aria-label",
          t("activity_for", { account: row.Account }) + " · " + nameOfJob(row),
        );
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
            ? t("no_active_monitors_set_thresholds_in")
            : history
              ? t("no_cleared_alerts_match")
              : t("no_jobs_match_this_view"),
        ),
      );
    if (limit < matches.length)
      rows.append(
        btn(
          t("show_more"),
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
      metric(t("monitored_jobs"), String(report.Rows?.length || 0), "plans"),
      metric(t("critical_jobs"), String(report.Critical), "activity"),
      metric(t("running"), String(report.Rows?.filter((r) => r.Status === "Running").length || 0), "queue"),
    );
    stamp.textContent =
      t("checked", { date: when(report.Checked) }) + " · " + t("shared_jobs_show_the_accounts_from");
    const mode =
      d.Frequency === "immediate"
        ? t("email_on_new_alerts")
        : d.Frequency === "daily"
          ? t("daily_email") + " · " + t("00_utc_2", { hourUTC: String(d.HourUTC).padStart(2, "0") })
          : t("whm_only");
    const summary = div("grow", el("strong", "", mode));
    if (report.Sending) summary.append(el("small", "", t("sending_alert_summary")));
    else if (last.Status) {
      const label = {
        Accepted: t("accepted_by_the_local_mail_service"),
        Failed: t("mail_handoff_failed_the_service_will"),
        Unconfirmed: t("mail_delivery_unconfirmed_verify_the_last"),
      }[last.Status];
      summary.append(
        el("small", last.Status === "Accepted" ? "muted" : "bad", label + " · " + when(last.Time)),
      );
    }
    const manage = btn(t("monitor_delivery"), () => monitorDeliveryEditor(d, monitorScreen), "", "mail");
    manage.disabled = report.Unavailable;
    if (report.Unavailable) summary.append(el("small", "bad", t("monitor_history_and_email_are_paused")));
    else if (report.WriteFailed)
      summary.append(el("small", "bad", t("could_not_record_monitor_history_check")));
    delivery.replaceChildren(summary, manage);
    draw();
  }
  const reset = () => {
    limit = 50;
    draw();
  };
  query.oninput = status.onchange = reset;
  head(
    t("backup_monitoring"),
    t("critical_alerts_appear_here_for_each"),
    btn(t("back_to_queue"), queueView),
    activityButton(monitorScreen),
    btn(t("refresh"), monitorScreen),
  );
  $("view").append(totals, delivery, stamp, div("monitor-filters", query, status, count), output);
  refresh();
  async function poll() {
    if (seq !== revision || tab !== "queue") return;
    if (
      !occupied() &&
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
      stamp.textContent = t("could_not_refresh_monitoring", { message: e.message });
      schedule();
    }
  }
  schedule();
}
