function accountConfirmation(account, label, run, extra) {
  const name = el("input", "");
  name.type = "text";
  name.autocomplete = "off";
  name.spellcheck = false;
  const confirm = btn(label, run, "primary");
  const check = el("input", "");
  check.type = "checkbox";
  function update() {
    confirm.disabled = name.value !== account || (extra && !check.checked);
  }
  name.oninput = check.onchange = update;
  update();
  return div(
    "creation-confirm",
    ...(extra ? [el("label", "condition-check", check, extra)] : []),
    el("label", "mail-field", t("type_to_confirm_2", { account }), name),
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      confirm,
    ),
  );
}

function missingAccountNotice(account, Approval) {
  const review = () =>
    modal(
      "lock",
      t("place_on_hold", { account }),
      el("p", "", t("this_pauses_schedules_automatic_expiry_and")),
      el("p", "", t("afterwards_you_can_create_the_missing")),
      accountConfirmation(account, t("place_on_hold_2"), async () => {
        await api("holdMissing", { Approval, Confirmation: account }, account);
        $("dialog").close();
        await load(account, "history");
      }),
    );
  return div(
    "panel recovery-notice",
    div(
      "grow",
      el("strong", "", t("hosting_account_missing")),
      el("p", "", t("place_on_hold_to_begin_recovery", { account })),
    ),
    btn(t("start_recovery"), review, "primary", "history"),
  );
}

function recoveryStatus(job) {
  const live = inProgress(job) || job.Hooks?.some((run) => ["Waiting", "Running"].includes(run.Status));
  const title = job.Paused
    ? t("paused")
    : job.State === "Review"
      ? t("review_required")
      : job.Unconfirmed
        ? t("check_the_transfer")
        : said(job.State);
  const text = div(
    "creation-status",
    el("strong", "", title + " · " + (job.Target || t("primary_storage"))),
    el("p", "muted", when(job.Created) + " · " + t("point", { point: job.Point.slice(0, 12) })),
    ...jobProgress(job),
    ...(job.Conditions ? [conditionReceipt(job)] : []),
  );
  text.setAttribute("role", "status");
  if (live) {
    text.append(btn(t("view_queue"), () => load(active.Name, "queue")));
    renderLater();
  }
  return { live, text };
}

function selectAccountBackup(info) {
  const source = el("select", "");
  source.append(new Option(t("primary_storage"), ""));
  for (const label of info.Copies || []) source.append(new Option(t("secondary_2") + " · " + label, label));
  const results = div("creation-results");
  results.setAttribute("aria-live", "polite");
  const search = btn(
    t("find_full_backups"),
    async () => {
      const seq = revision,
        Target = source.value;
      results.replaceChildren(el("p", "muted", t("checking_the_repository_and_reading_its")));
      try {
        const { AccountPoints: catalog } = await api("accountPoints", { Target }, info.Name);
        if (seq !== revision || Target !== source.value) return;
        const points = catalog.Points || [];
        results.replaceChildren();
        if (catalog.Skipped)
          results.append(
            el(
              "p",
              "muted",
              catalog.Skipped === 1
                ? t("partial_or_incomplete_backup_excluded", { skipped: catalog.Skipped })
                : t("partial_or_incomplete_backups_excluded", { skipped: catalog.Skipped }),
            ),
          );
        if (!points.length) {
          results.append(el("p", "", t("no_full_account_backups_are_available")));
          return;
        }
        const point = el("select", "");
        for (const p of points) point.append(new Option(when(p.Time) + " · " + p.ID.slice(0, 8), p.ID));
        const details = el("small", "");
        const selected = () => points[point.selectedIndex];
        point.onchange = () => {
          const p = selected();
          details.textContent =
            backupFormat(p.Format) + " · " + t("before_compression", { bytes: bytes(p.Bytes) });
        };
        point.onchange();
        results.append(
          el("label", "mail-field", t("recovery_point"), point),
          details,
          btn(
            t("review_recovery"),
            () => confirmAccountBackup(info, Target, selected()),
            "primary",
            "history",
          ),
        );
      } catch (error) {
        if (seq === revision && Target === source.value)
          results.replaceChildren(el("p", "bad", error.message));
      }
    },
    "",
    "storage",
  );
  source.onchange = () => results.replaceChildren();
  return div(
    "creation-source",
    el("h3", "", t("create_from_a_full_backup")),
    el("p", "", t("the_account_must_be_absent_in")),
    el("label", "mail-field", t("backup_source"), source),
    search,
    results,
  );
}

function confirmAccountBackup(info, Target, p) {
  const previous = info.LastCreation;
  modal(
    "history",
    t("create_from_backup", { name: info.Name }),
    el("p", "modal-note", when(p.Time) + " · " + (Target || t("primary_storage")) + " · " + bytes(p.Bytes)),
    el("code", "condition-target", p.ID),
    el("p", "", t("use_only_a_trusted_backup_cpanels")),
    el("p", "", t("this_can_restore_live_website_database")),
    el("p", "", t("access_to_thebackup_stays_on_hold")),
    accountConfirmation(
      info.Name,
      t("queue_account_recovery"),
      () =>
        submit("restoreMissing", {
          Target,
          ID: p.ID,
          Approval: p.Approval,
          Confirmation: info.Name,
          Reviewed: previous?.ID || "",
        }),
      previous?.Unconfirmed ? t("i_checked_cpanel_and_confirmed_the") : "",
    ),
  );
}
