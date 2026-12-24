function orphanButton() {
  return btn("Orphan retention", orphanPolicies, "", "history");
}

function orphanSummary(rule) {
  const attention = ["Interrupted", "Blocked", "Review"].includes(rule.State);
  return div(
    "orphan-summary",
    el("strong", attention ? "bad" : "", rule.State === "Review" ? "Check storage" : rule.State),
    el(
      "small",
      "muted",
      "Keep for " + rule.Days + (rule.Days === 1 ? " day" : " days") + " from each backup",
    ),
    ...(rule.Next
      ? [
          el(
            "small",
            "",
            Date.parse(rule.Next) <= Date.now()
              ? "Due now · Waiting for a cleanup run"
              : "Next expiry · " + when(rule.Next),
          ),
        ]
      : []),
    ...(rule.Checked ? [el("small", "", "Last check · " + when(rule.Checked))] : []),
    ...(rule.Removed ? [el("small", "", "Verified removals across stores · " + rule.Removed)] : []),
    ...(attention
      ? [
          el(
            "small",
            "bad",
            rule.State === "Blocked"
              ? "Account or storage checks failed. Review before rescheduling."
              : "Removal may be incomplete. Inspect every copy before a new preview.",
          ),
        ]
      : []),
  );
}

async function pauseOrphan(rule) {
  await api("pauseOrphan", { HistoryID: rule.ID, Reviewed: rule.Revision }, rule.Account);
  await orphanPolicies();
}

async function orphanPolicies() {
  if (!isAdmin()) return;
  const seq = ++browseID;
  modal("Orphan retention", el("p", "", "Checking schedules…"));
  const { OrphanRules: rules = [] } = await api("orphanRules");
  if (seq !== browseID || !$("dialog").open) return;
  if ($("view").querySelector(".history-workspace:not(.reassign)")) {
    await accountHistories();
    if (seq !== browseID || !$("dialog").open) return;
  }
  const rows = div("history-private");
  if (!rules.length)
    rows.append(
      el(
        "p",
        "hook-help",
        "No expiry schedules. Open Account histories and choose Retention beside a disconnected history.",
      ),
    );
  for (const rule of rules) {
    const controls = div("actions");
    if (rule.State === "Scheduled") controls.append(btn("Pause expiry", () => pauseOrphan(rule)));
    if (accounts.some((a) => a.Name === rule.Account))
      controls.append(
        btn("View histories", async () => {
          $("dialog").close();
          await load(rule.Account, "history");
          if (active?.Name === rule.Account && (!active.Changed || active.Held)) await accountHistories();
        }),
      );
    rows.append(
      div(
        "hook-row",
        div("hook-title", el("strong", "", rule.Account), el("code", "", rule.ID.slice(0, 12))),
        orphanSummary(rule),
        controls,
      ),
    );
  }
  modal(
    "Orphan retention",
    el(
      "p",
      "",
      "Only histories you approved on this server can expire. A paused queue stops new cleanup runs.",
    ),
    rows,
    div(
      "actions condition-actions",
      btn("Refresh", orphanPolicies),
      btn("Done", () => $("dialog").close(), "primary"),
    ),
  );
}

function orphanEditor(history, entry) {
  if (!isAdmin() || active?.Name !== history.Name) return;
  const seq = ++browseID;
  const current = () => seq === browseID && $("dialog").open && active?.Name === history.Name;
  const rule = entry.Orphan;
  const days = queueNumber(rule?.Days || 180, 1, 36500);
  const fields = { HistoryID: entry.ID, Reviewed: rule?.Revision || "" };
  const err = el("p", "bad");
  err.setAttribute("role", "alert");
  err.tabIndex = -1;
  const failure = (e) => {
    if (!current() || e.locked) return;
    err.replaceChildren(
      e.message,
      btn(
        "Reload histories",
        async () => {
          $("dialog").close();
          await accountHistories();
        },
        "link",
      ),
    );
    modal("Review unavailable", err);
    err.focus();
  };
  function edit() {
    err.textContent = "";
    const inspect = btn(
      "Preview expiry",
      async () => {
        if (!days.reportValidity()) return;
        const OrphanDays = days.valueAsNumber;
        const wait = el("p", "", "Verifying the primary repository and all copies…");
        wait.setAttribute("role", "status");
        modal("Preview expiry", wait, err);
        try {
          const { Orphan: p } = await api("previewOrphan", { ...fields, OrphanDays }, history.Name);
          if (current()) preview(p);
        } catch (e) {
          failure(e);
        }
      },
      "primary",
    );
    const enabled = entry.CanExpire && rule?.State !== "Running";
    modal(
      "Orphan retention",
      historyContext(history, entry),
      ...(rule ? [orphanSummary(rule)] : []),
      ...(enabled
        ? [
            el("label", "mail-field", "Keep each backup for this many days", days),
            el(
              "p",
              "",
              "Age starts when the backup was made. Older points can expire immediately, including secondary copies. The preview checks storage without removing data.",
            ),
          ]
        : [
            el(
              "p",
              "muted",
              rule?.State === "Running"
                ? "Cleanup has started. Refresh the schedule list to check progress."
                : "This history is in use, on hold or no longer eligible.",
            ),
          ]),
      err,
      div(
        "actions condition-actions",
        btn("Cancel", () => $("dialog").close()),
        ...(rule?.State === "Scheduled" ? [btn("Pause expiry", () => pauseOrphan(rule))] : []),
        ...(enabled ? [inspect] : [orphanButton()]),
      ),
    );
  }
  function dueList(points) {
    const rows = div("orphan-dates");
    const box = el(
      "details",
      "orphan-points",
      el("summary", "", "Backups due for removal (" + points.length + ")"),
      rows,
    );
    let offset = 0;
    function more() {
      const start = offset;
      for (const pt of points.slice(start, start + 25)) {
        const date = el("time", "", when(pt.Time) + (pt.Archive ? " · Includes archive" : ""));
        date.dateTime = pt.Time;
        date.title = pt.Time;
        rows.append(div("", date, el("code", "", pt.ShortID)));
        offset++;
      }
      show.hidden = offset >= points.length;
      if (start) {
        rows.children[start].tabIndex = -1;
        rows.children[start].focus();
      }
    }
    const show = btn("Show more", more, "link");
    box.append(show);
    box.ontoggle = () => {
      if (box.open && offset === 0) more();
    };
    return box;
  }
  function preview(p) {
    const due = p.Locations.reduce((sum, l) => sum + l.Due, 0);
    const list = div("orphan-locations");
    for (const l of p.Locations) {
      list.append(
        div(
          "orphan-location",
          div(
            "grow",
            el("strong", "", (l.Label ? "Copy · " + l.Label : "Primary") + " · " + l.Type),
            el("small", "muted", l.Points + " stored · " + l.Protected + " protected"),
            ...(l.Oldest ? [el("small", "muted", "Oldest stored · " + when(l.Oldest))] : []),
          ),
          div(
            "orphan-count",
            el("strong", l.Due ? "bad" : "", l.Due + " due now"),
            el("small", "", bytes(l.Bytes)),
          ),
          ...(l.DuePoints?.length ? [dueList(l.DuePoints)] : []),
        ),
      );
    }
    const phrase = "EXPIRE " + p.Account + " " + p.ID.slice(0, 12);
    const approve = async () => {
      const wait = el("p", "", "Rechecking the selection before scheduling…");
      wait.setAttribute("role", "status");
      modal("Orphan retention", wait, err);
      try {
        await api(
          "saveOrphan",
          { ...fields, OrphanDays: p.Days, Approval: p.Approval, Confirmation: phrase },
          p.Account,
        );
        if (current()) await orphanPolicies();
      } catch (e) {
        failure(e);
      }
    };
    modal(
      "Review permanent expiry",
      div(
        "history-private",
        el("strong", "", p.Account),
        el("p", "", savedIdentity({ ...p.Saved, Domain: p.Domain })),
        el("code", "history-id", p.ID),
      ),
      el(
        "p",
        "",
        "Retention · " +
          p.Days +
          (p.Days === 1 ? " day" : " days") +
          " from each backup. Sizes show file data. Space reclaimed depends on shared blocks.",
      ),
      list,
      el(
        "p",
        due ? "bad" : "",
        due
          ? "Eligible snapshots and their archives will be removed when cleanup starts. This cannot be undone."
          : p.Next
            ? "Nothing is due now. The first expiry is scheduled for " + when(p.Next) + "."
            : "No eligible snapshots. Protected points stay in place.",
      ),
      btn("Change retention", edit, "link"),
      err,
      ...(p.Next
        ? [
            accountConfirmation(
              phrase,
              "Schedule permanent expiry",
              approve,
              "I verified the former customer and every destination listed above.",
            ),
          ]
        : [btn("Done", () => $("dialog").close())]),
    );
  }
  edit();
}
