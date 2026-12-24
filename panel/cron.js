const cronCount = (n) =>
  n === 1 ? t("job", { n: n.toLocaleString(locale) }) : t("jobs", { n: n.toLocaleString(locale) });
const cronStatus = {
  present: t("already_scheduled"),
  duplicate: t("duplicate_in_backup"),
  environment: t("different_settings"),
  rescheduled: t("runs_at_another_time"),
  missing: t("missing"),
};

function cronTableView(label, table) {
  const block = el(
    "pre",
    "cron-raw",
    table.Present ? table.Text || t("empty_table") : t("no_table_installed"),
  );
  block.tabIndex = 0;
  block.setAttribute("aria-label", label);
  return div("cron-table", el("strong", "", label), block);
}

async function cronReview(point) {
  notice();
  const seq = ++browseID;
  modal("cron", t("cron_recovery"), el("p", "", t("comparing_the_saved_and_current_schedules")));
  const { Cron: v } = await api("cronReview", { ID: point.ID });
  if (seq !== browseID || !$("dialog").open) return;
  const jobs = v.Jobs || [],
    picked = new Set();
  const context = (download = false) =>
    div(
      "cron-private modal-note",
      el("p", "", active.Name + " · " + when(point.Time)),
      ...(download ? [btn(t("download_backup"), exportTable, "link", "down")] : []),
    );
  const matches = v.Current.Present && v.Backup.Text === v.Current.Text;
  async function exportTable() {
    modal("cron", t("download_cron_table"), context(), el("p", "", t("checking_access_to_the_saved_table")));
    const { Cron } = await api("cronReview", { ID: point.ID });
    if (seq !== browseID || !$("dialog").open) return;
    const file = "thebackup-" + active.Name + "-" + point.ID.slice(0, 12) + "-cron.txt";
    modal(
      "cron",
      t("download_cron_table_2"),
      context(),
      el("p", "", t("this_text_file_includes_saved_commands")),
      el("code", "", file),
      div(
        "actions",
        btn(matches ? t("close") : t("go_back"), () => (matches ? $("dialog").close() : show())),
        btn(
          t("download_text_file"),
          () => {
            const link = el("a", "");
            link.href = URL.createObjectURL(
              new Blob([Cron.Backup.Text], { type: "text/plain;charset=utf-8" }),
            );
            link.download = file;
            link.click();
            setTimeout(() => URL.revokeObjectURL(link.href), 1000);
            $("dialog").close();
          },
          "primary",
          "down",
        ),
      ),
    );
  }
  if (matches) {
    modal(
      "check",
      t("cron_tables_match"),
      context(true),
      el("p", "", t("this_account_already_has_the_schedule")),
    );
    return;
  }
  let revealed = false;
  const list = div("cron-list");
  const count = el("span", "muted");
  count.setAttribute("role", "status");
  const review = btn(t("review_selected"), () => confirm(false), "primary", "arrow");
  const reveal = btn(t("show_commands"), () => {
    revealed = !revealed;
    reveal.textContent = revealed ? t("hide_commands") : t("show_commands");
    draw();
  });
  const missing = btn(t("select_missing"), () => {
    jobs.forEach((j, i) => {
      if (j.Status === "missing") picked.add(i);
    });
    draw();
  });
  const clear = btn(
    t("clear"),
    () => {
      picked.clear();
      draw();
    },
    "link",
  );
  missing.disabled = !jobs.some((j) => j.Status === "missing");
  function update() {
    count.textContent = t("selected", { jobs: cronCount(picked.size) });
    review.disabled = !picked.size;
  }
  function draw() {
    const rows = document.createDocumentFragment();
    jobs.forEach((j, i) => {
      const checkbox = el("input", "");
      checkbox.type = "checkbox";
      checkbox.disabled = !["missing", "rescheduled"].includes(j.Status);
      checkbox.checked = picked.has(i);
      checkbox.onchange = () => {
        if (checkbox.checked) picked.add(i);
        else picked.delete(i);
        update();
      };
      const label = el(
        "label",
        "cron-pick",
        checkbox,
        el("code", "", j.Schedule),
        el("small", j.Status === "missing" ? "ok" : "", cronStatus[j.Status]),
      );
      checkbox.setAttribute(
        "aria-label",
        t("job_2", { count: i + 1 }) + " · " + j.Schedule + " · " + cronStatus[j.Status],
      );
      const row = div("cron-entry", label);
      if (revealed) {
        const command = el("code", "cron-command", j.Command);
        command.id = "cron-command-" + i;
        checkbox.setAttribute("aria-describedby", command.id);
        row.append(command);
      }
      rows.append(row);
    });
    list.replaceChildren(rows);
    update();
  }
  function show() {
    modal(
      "cron",
      t("compare_cron_jobs"),
      context(true),
      div(
        "cron-summary",
        div("", el("small", "", t("in_this_backup")), el("strong", "", cronCount(jobs.length))),
        div("", el("small", "", t("on_this_account")), el("strong", "", cronCount(v.CurrentJobs))),
      ),
      ...(jobs.length
        ? [
            el("p", "", t("keep_current_jobs_and_add_selected")),
            div("cron-tools", reveal, missing, clear),
            list,
            ...(jobs.some((j) => j.Status === "environment")
              ? [el("p", "muted", t("jobs_marked_different_settings_require_a"))]
              : []),
          ]
        : [el("p", "", t("the_backup_contains_no_scheduled_commands"))]),
      div(
        "actions cron-bottom",
        btn(t("compare_full_tables"), () => confirm(true), "link", "history"),
        ...(jobs.length ? [count, review] : []),
      ),
    );
    draw();
  }
  function confirm(replace) {
    const selected = replace ? [] : [...picked].sort((a, b) => a - b);
    const rows = div("cron-list");
    if (replace)
      rows.append(
        cronTableView(t("current_table"), v.Current),
        cronTableView(t("table_after_restore"), v.Backup),
      );
    else
      for (const i of selected) {
        const job = jobs[i];
        rows.append(
          div(
            "cron-entry",
            el("strong", "", job.Schedule),
            el("code", "cron-command", job.Command),
            ...(job.Status === "rescheduled"
              ? [el("small", "bad", t("this_command_already_runs_at_another"))]
              : []),
          ),
        );
      }
    const save = btn(
      replace ? t("replace_cron_table") : t("add_selected_jobs"),
      () =>
        submit("restoreCron", {
          ID: point.ID,
          Overwrite: replace,
          Cron: { Revision: v.Revision, Selected: selected, Confirm: true },
        }),
      "primary",
      "cron",
    );
    const ack = el("input", "");
    ack.type = "checkbox";
    save.disabled = true;
    ack.onchange = () => {
      save.disabled = !ack.checked;
    };
    modal(
      replace ? "problem" : "cron",
      replace ? t("replace_the_cron_table") : t("add", { jobs: cronCount(selected.length) }),
      context(),
      el("p", "", replace ? t("the_current_table_will_be_replaced") : t("current_jobs_stay_in_place_the")),
      rows,
      el("label", "restore-option", ack, t("i_reviewed_these_commands_and_trust", { name: active.Name })),
      div("actions", btn(t("go_back"), show), save),
    );
  }
  show();
}

function undoCron(job) {
  modal(
    "history",
    t("undo_cron_restore_2"),
    el("p", "modal-note", active.Name + " · " + when(job.Finished)),
    el("p", "", t("return_to_the_schedule_from_before")),
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      btn(t("undo_cron_restore"), () => submit("undoCron", { ID: job.ID }), "primary", "history"),
    ),
  );
}
