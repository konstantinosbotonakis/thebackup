function orphanButton() {
  return btn(t("orphan_retention"), orphanPolicies, "", "history");
}

function orphanSummary(rule) {
  const attention = ["Interrupted", "Blocked", "Review"].includes(rule.State);
  return div(
    "orphan-summary",
    el("strong", attention ? "bad" : "", rule.State === "Review" ? t("check_storage") : said(rule.State)),
    el(
      "small",
      "muted",
      !rule.Days
        ? t("every_backup_goes")
        : rule.Days === 1
          ? t("keep_for_day_from_each_backup", { days: rule.Days })
          : t("keep_for_days_from_each_backup", { days: rule.Days }),
    ),
    ...(rule.Next
      ? [
          el(
            "small",
            "",
            Date.parse(rule.Next) <= Date.now()
              ? t("due_now") + " · " + t("waiting_for_a_cleanup_run")
              : t("next_expiry") + " · " + when(rule.Next),
          ),
        ]
      : []),
    ...(rule.Checked ? [el("small", "", t("last_check") + " · " + when(rule.Checked))] : []),
    ...(rule.Removed ? [el("small", "", t("verified_removals_across_stores") + " · " + rule.Removed)] : []),
    ...(attention
      ? [
          el(
            "small",
            "bad",
            said(rule.Problem) ||
              (rule.State === "Blocked"
                ? t("account_or_storage_checks_failed_review")
                : t("removal_may_be_incomplete_inspect_every")),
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
  modal("history", t("orphan_retention"), el("p", "", t("checking_schedules")));
  const { OrphanRules: rules = [] } = await api("orphanRules");
  if (seq !== browseID || !$("dialog").open) return;
  if ($("view").querySelector(".history-workspace:not(.reassign)")) {
    await accountHistories();
    if (seq !== browseID || !$("dialog").open) return;
  }
  const rows = div("history-private");
  if (!rules.length) rows.append(el("p", "hook-help", t("no_expiry_schedules_open_account_histories")));
  for (const rule of rules) {
    const controls = div("actions");
    if (rule.State === "Scheduled" && rule.Days)
      controls.append(btn(t("pause_expiry"), () => pauseOrphan(rule)));
    if (accounts.some((a) => a.Name === rule.Account))
      controls.append(
        btn(t("view_histories"), async () => {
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
    "history",
    t("orphan_retention"),
    el("p", "", t("only_histories_you_approved_on_this")),
    rows,
    div(
      "actions condition-actions",
      btn(t("refresh"), orphanPolicies),
      btn(t("done"), () => $("dialog").close(), "primary"),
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
        t("reload_histories"),
        async () => {
          $("dialog").close();
          await accountHistories();
        },
        "link",
      ),
    );
    modal("problem", t("review_unavailable"), err);
    err.focus();
  };
  function edit() {
    err.textContent = "";
    const inspect = btn(
      t("preview_expiry"),
      async () => {
        if (!days.reportValidity()) return;
        const OrphanDays = days.valueAsNumber;
        const wait = el("p", "", t("verifying_the_primary_repository_and_all"));
        wait.setAttribute("role", "status");
        modal("history", t("preview_expiry"), wait, err);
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
      "history",
      t("orphan_retention"),
      historyContext(history, entry),
      ...(rule ? [orphanSummary(rule)] : []),
      ...(enabled
        ? [
            el("label", "mail-field", t("keep_each_backup_for_this_many"), days),
            el("p", "", t("age_starts_when_the_backup_was")),
          ]
        : [
            el(
              "p",
              "muted",
              rule?.State === "Running"
                ? t("cleanup_has_started_refresh_the_schedule")
                : t("this_history_is_in_use_on"),
            ),
          ]),
      err,
      div(
        "actions condition-actions",
        btn(t("cancel"), () => $("dialog").close()),
        ...(rule?.State === "Scheduled" ? [btn(t("pause_expiry"), () => pauseOrphan(rule))] : []),
        ...(enabled ? [inspect] : [orphanButton()]),
      ),
    );
  }
  function dueList(points) {
    const rows = div("orphan-dates");
    const box = el(
      "details",
      "orphan-points",
      el("summary", "", t("backups_due_for_removal", { count: points.length })),
      rows,
    );
    let offset = 0;
    function more() {
      const start = offset;
      for (const pt of points.slice(start, start + 25)) {
        const date = el("time", "", when(pt.Time) + (pt.Archive ? " · " + t("includes_archive") : ""));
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
    const show = btn(t("show_more"), more, "link");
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
            el("strong", "", (l.Label ? t("copy") + " · " + l.Label : t("primary_2")) + " · " + l.Type),
            el(
              "small",
              "muted",
              t("stored", { points: l.Points }) + " · " + t("protected_2", { protected: l.Protected }),
            ),
            ...(l.Oldest ? [el("small", "muted", t("oldest_stored") + " · " + when(l.Oldest))] : []),
          ),
          div(
            "orphan-count",
            el("strong", l.Due ? "bad" : "", t("due_now_2", { due: l.Due })),
            el("small", "", bytes(l.Bytes)),
          ),
          ...(l.DuePoints?.length ? [dueList(l.DuePoints)] : []),
        ),
      );
    }
    const phrase = "EXPIRE " + p.Account + " " + p.ID.slice(0, 12);
    const approve = async () => {
      const wait = el("p", "", t("rechecking_the_selection_before_scheduling"));
      wait.setAttribute("role", "status");
      modal("history", t("orphan_retention"), wait, err);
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
      "bin",
      t("review_permanent_expiry"),
      div(
        "history-private",
        el("strong", "", p.Account),
        el("p", "", savedIdentity({ ...p.Saved, Domain: p.Domain })),
        el("code", "history-id", p.ID),
      ),
      el(
        "p",
        "",
        t("retention") +
          " · " +
          (p.Days === 1
            ? t("day_from_each_backup_sizes_show", { days: p.Days })
            : t("days_from_each_backup_sizes_show", { days: p.Days })),
      ),
      list,
      el(
        "p",
        due ? "bad" : "",
        due
          ? t("eligible_snapshots_and_their_archives_will")
          : p.Next
            ? t("nothing_is_due_now_the_first", { date: when(p.Next) })
            : t("no_eligible_snapshots_protected_points_stay"),
      ),
      btn(t("change_retention"), edit, "link"),
      err,
      ...(p.Next
        ? [
            accountConfirmation(
              phrase,
              t("schedule_permanent_expiry"),
              approve,
              t("i_verified_the_former_customer_and"),
            ),
          ]
        : [btn(t("done"), () => $("dialog").close())]),
    );
  }
  edit();
}
