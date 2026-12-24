const cronCount = (n) => n.toLocaleString() + (n === 1 ? " job" : " jobs");
const cronStatus = {
  present: "Already scheduled",
  duplicate: "Duplicate in backup",
  environment: "Different settings",
  rescheduled: "Runs at another time",
  missing: "Missing",
};

function cronTableView(label, table) {
  const block = el("pre", "cron-raw", table.Present ? table.Text || "Empty table" : "No table installed");
  block.tabIndex = 0;
  block.setAttribute("aria-label", label);
  return div("cron-table", el("strong", "", label), block);
}

async function cronReview(point) {
  notice();
  const seq = ++browseID;
  modal("Cron recovery", el("p", "", "Comparing the saved and current schedules…"));
  const { Cron: v } = await api("cronReview", { ID: point.ID });
  if (seq !== browseID || !$("dialog").open) return;
  const jobs = v.Jobs || [],
    picked = new Set();
  const context = (download = false) =>
    div(
      "cron-private",
      el("p", "", active.Name + " · " + when(point.Time)),
      ...(download ? [btn("Download backup", exportTable, "link", "down")] : []),
    );
  const matches = v.Current.Present && v.Backup.Text === v.Current.Text;
  async function exportTable() {
    modal("Download cron table", context(), el("p", "", "Checking access to the saved table…"));
    const { Cron } = await api("cronReview", { ID: point.ID });
    if (seq !== browseID || !$("dialog").open) return;
    const file = "thebackup-" + active.Name + "-" + point.ID.slice(0, 12) + "-cron.txt";
    modal(
      "Download cron table?",
      context(),
      el(
        "p",
        "",
        "This text file includes saved commands and settings. It may contain credentials. Store it privately.",
      ),
      el("code", "", file),
      div(
        "actions",
        btn(matches ? "Close" : "Go back", () => (matches ? $("dialog").close() : show())),
        btn(
          "Download text file",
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
      "Cron tables match",
      context(true),
      el("p", "", "This account already has the schedule in the backup."),
    );
    return;
  }
  let revealed = false;
  const list = div("cron-list");
  const count = el("span", "muted");
  count.setAttribute("role", "status");
  const review = btn("Review selected", () => confirm(false), "primary", "arrow");
  const reveal = btn("Show commands", () => {
    revealed = !revealed;
    reveal.textContent = revealed ? "Hide commands" : "Show commands";
    draw();
  });
  const missing = btn("Select missing", () => {
    jobs.forEach((j, i) => {
      if (j.Status === "missing") picked.add(i);
    });
    draw();
  });
  const clear = btn(
    "Clear",
    () => {
      picked.clear();
      draw();
    },
    "link",
  );
  missing.disabled = !jobs.some((j) => j.Status === "missing");
  function update() {
    count.textContent = cronCount(picked.size) + " selected";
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
        "Job " + (i + 1) + " · " + j.Schedule + " · " + cronStatus[j.Status],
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
      "Compare cron jobs",
      context(true),
      div(
        "cron-summary",
        div("", el("small", "", "In this backup"), el("strong", "", cronCount(jobs.length))),
        div("", el("small", "", "On this account"), el("strong", "", cronCount(v.CurrentJobs))),
      ),
      ...(jobs.length
        ? [
            el("p", "", "Keep current jobs and add selected ones. Review commands privately."),
            div("cron-tools", reveal, missing, clear),
            list,
            ...(jobs.some((j) => j.Status === "environment")
              ? [el("p", "muted", "Jobs marked “Different settings” require a full table restore.")]
              : []),
          ]
        : [el("p", "", "The backup contains no scheduled commands.")]),
      div(
        "actions cron-bottom",
        btn("Compare full tables", () => confirm(true), "link", "history"),
        ...(jobs.length ? [count, review] : []),
      ),
    );
    draw();
  }
  function confirm(replace) {
    const selected = replace ? [] : [...picked].sort((a, b) => a - b);
    const rows = div("cron-list");
    if (replace)
      rows.append(cronTableView("Current table", v.Current), cronTableView("Table after restore", v.Backup));
    else
      for (const i of selected) {
        const job = jobs[i];
        rows.append(
          div(
            "cron-entry",
            el("strong", "", job.Schedule),
            el("code", "cron-command", job.Command),
            ...(job.Status === "rescheduled"
              ? [el("small", "bad", "This command already runs at another time. Both schedules will run.")]
              : []),
          ),
        );
      }
    const save = btn(
      replace ? "Replace cron table" : "Add selected jobs",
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
      replace ? "Replace the cron table?" : "Add " + cronCount(selected.length) + "?",
      context(),
      el(
        "p",
        "",
        replace
          ? "The current table will be replaced. Jobs absent from the backup will stop running."
          : "Current jobs stay in place. The selected commands will run on their saved schedules.",
      ),
      rows,
      el(
        "label",
        "restore-option",
        ack,
        "I reviewed these commands and trust them to run as " + active.Name + ".",
      ),
      div("actions", btn("Go back", show), save),
    );
  }
  show();
}

function undoCron(job) {
  modal(
    "Undo cron restore?",
    el("p", "", active.Name + " · " + when(job.Finished)),
    el(
      "p",
      "",
      "Return to the schedule from before this restore. The undo stops if the table has changed. It cannot reverse work a command has already done.",
    ),
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      btn("Undo cron restore", () => submit("undoCron", { ID: job.ID }), "primary", "history"),
    ),
  );
}
