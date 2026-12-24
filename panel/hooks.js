const hookEvents = {
  backup: "Backup · per account",
  backupJob: "Shared backup · whole job",
  clone: "Clone · per account",
  cloneJob: "Clone · whole job",
  restore: "Restore or undo",
  download: "Prepare download",
  index: "Refresh catalogue",
  sync: "Sync copies",
  check: "Integrity check",
  compact: "Reclaim storage",
};
const hookFields = {
  plan: "Plan ID and shared run ID",
  definition: "Job name, contents, format and destinations",
  point: "Recovery point ID",
  timing: "Start and finish times",
  size: "Size and file count when available",
};
const wholeHook = (event) => event === "backupJob" || event === "cloneJob";
function hookButton() {
  return btn("Automation hooks", manageHooks, "", "hooks");
}
function hookStatus(run) {
  const active = ["Waiting", "Running"].includes(run.Status);
  const style = active || run.Status === "Skipped" ? "muted" : run.Status === "Completed" ? "ok" : "bad";
  return el(
    "small",
    style,
    run.Status + (active || run.Status === "Skipped" ? "" : " · " + run.Millis.toLocaleString() + " ms"),
  );
}
function hookProgress(job) {
  if (!job.Hooks?.length) return [];
  return job.Hooks.map((run) =>
    div(
      "hook-progress",
      el(
        "small",
        "",
        (job.Attempt > 1 ? "Attempt " + run.Attempt + " · " : "") +
          (run.When === "before" ? "Before" : "After") +
          " · " +
          run.Name,
      ),
      hookStatus(run),
    ),
  );
}
async function manageHooks() {
  const seq = ++browseID;
  modal("Automation hooks", el("p", "", "Checking programs and current settings…"));
  const result = await api("hooks");
  if (seq !== browseID || !$("dialog").open) return;
  let state = result.Hooks;
  const scope = (name) => (state.Targets || []).find((t) => t.Account === name);
  const jobName = (account, id) => {
    if (id === "default") return "Default backup";
    return state.Clones?.[id] || state.Shared[id] || scope(account)?.Plans[id] || "Job unavailable";
  };
  const ready = () => state.Runner && Object.keys(state.Programs).length > 0;
  function missing(h) {
    if (!state.Runner || !state.Programs[h.Script]) return "Program or service user unavailable";
    if (h.Runner !== state.Runner || state.Programs[h.Script] !== h.SHA256)
      return "Program or service user changed";
    if (h.Account && scope(h.Account)?.Binding !== h.Binding) return "Account changed or unavailable";
    if (
      h.PlanID &&
      h.PlanID !== "default" &&
      !state.Shared[h.PlanID] &&
      !state.Clones?.[h.PlanID] &&
      !scope(h.Account)?.Plans[h.PlanID]
    )
      return "Job unavailable";
    return "";
  }
  function show(message = "") {
    const list = div("hook-list hooks-private");
    const items = state.Items || [];
    const note = el("p", "ok", message);
    note.setAttribute("role", "status");
    const add = btn("Add hook", () => edit(), "primary", "plus");
    add.disabled = !ready() || items.length >= 32;
    if (!ready())
      list.append(
        div(
          "hook-help",
          el("strong", "", state.Runner ? "No eligible programs" : "Service user unavailable"),
          el(
            "p",
            "",
            "A server administrator must create the locked user and group thebackup-hooks and install root-owned executables in",
          ),
          el("code", "", "/usr/local/libexec/thebackup-hooks"),
          el("p", "", "Only programs that pass ownership and permission checks appear here."),
        ),
      );
    else if (!items.length)
      list.append(
        el("p", "hook-help", "No hooks yet. Add one to run a local program before or after a job."),
      );
    for (const hook of items) {
      const row = div("hook-row");
      const controls = div("actions");
      const action = (title, run) => {
        const b = btn(title, run);
        b.setAttribute("aria-label", title + " " + hook.Name);
        controls.append(b);
      };
      const issue = missing(hook);
      const last = state.Latest[hook.ID];
      row.append(
        div(
          "hook-title",
          el("strong", "", hook.Name),
          el("small", hook.Disabled ? "muted" : issue ? "bad" : "ok", hook.Disabled ? "Disabled" : "Enabled"),
        ),
        el(
          "div",
          "",
          (hook.When === "before" ? "Before" : "After") +
            " · " +
            hookEvents[hook.Event] +
            " · " +
            (wholeHook(hook.Event)
              ? hook.PlanID
                ? jobName("", hook.PlanID)
                : "All matching jobs"
              : (hook.Account || "All accounts and directories") +
                (hook.PlanID ? " · " + jobName(hook.Account, hook.PlanID) : "")),
        ),
        el("code", "", hook.Script + " · " + hook.Timeout + " s"),
      );
      if (issue) row.append(el("p", "bad", issue + ". Review this hook before the next run."));
      if (last)
        row.append(
          div(
            "hook-progress",
            el("small", "", "Last run · " + (last.Account || "Whole job") + " · " + when(last.Started)),
            hookStatus(last.Result),
          ),
        );
      if (ready()) action("Edit", () => edit(hook));
      if (!hook.Disabled) action("Disable", () => confirm(hook, false));
      action("Remove", () => confirm(hook, true));
      row.append(controls);
      list.append(row);
    }
    modal(
      "Automation hooks",
      el("p", "", "Server settings · " + items.filter((h) => !h.Disabled).length + " enabled"),
      el(
        "p",
        "",
        "Hooks run in the order shown. Check Run history for whole jobs and Activity for individual accounts.",
      ),
      note,
      list,
      ...(items.length >= 32
        ? [el("p", "muted", "Remove a hook before adding another. The limit is 32.")]
        : []),
      div(
        "actions condition-actions",
        btn("Done", () => $("dialog").close()),
        btn("Refresh", manageHooks),
        add,
      ),
    );
  }
  const feedback = () => {
    const text = div("bad condition-error");
    text.setAttribute("role", "alert");
    text.tabIndex = -1;
    return text;
  };
  async function change(action, Hook, error, message) {
    try {
      const updated = await api(action, { Hook, Approval: state.Revision });
      if (seq !== browseID || !$("dialog").open) return;
      state = updated.Hooks;
      show(message);
    } catch (e) {
      if (seq !== browseID || !$("dialog").open) return;
      error.replaceChildren(e.message);
      if (e.status === 409) error.append(btn("Reload hooks", manageHooks, "link"));
      error.focus();
    }
  }
  function confirm(h, remove) {
    const verb = remove ? "Remove" : "Disable";
    const error = feedback();
    modal(
      verb + " hook?",
      el("p", "condition-text hooks-private", h.Name),
      el(
        "p",
        "",
        "This stops future runs. A program already running can finish. The program file stays on the server.",
      ),
      error,
      div(
        "actions condition-actions",
        btn("Cancel", () => show()),
        btn(
          verb + " hook",
          () =>
            change(
              remove ? "removeHook" : "disableHook",
              { ID: h.ID },
              error,
              remove ? "Hook removed." : "Hook disabled.",
            ),
          "primary",
        ),
      ),
    );
  }
  function edit(h) {
    const field = (title, control) => el("label", "hook-field", title, control);
    const select = (options, value) => {
      const s = el("select", "");
      for (const [key, label] of Object.entries(options)) s.append(new Option(label, key));
      s.value = value;
      return s;
    };
    const error = feedback();
    const name = el("input", "");
    name.required = true;
    name.maxLength = 80;
    name.value = h?.Name || "";
    const event = select(hookEvents, h?.Event || "backup");
    const phase = select({ before: "Before", after: "After" }, h?.When || "after");
    const deadline = queueNumber(h?.Timeout || 30, 1, 120);
    const program = select(
      {
        "": "Select a program",
        ...Object.fromEntries(
          Object.keys(state.Programs)
            .sort()
            .map((key) => [key, key]),
        ),
      },
      h && !missing(h) ? h.Script : "",
    );
    program.required = true;
    const account = el("select", "");
    account.append(new Option("All accounts and directories", ""));
    for (const item of state.Targets || []) account.append(new Option(item.Account, item.Account));
    account.value = h ? h.Account : scope(active?.Name)?.Account || "";
    if (h?.Account && scope(h.Account)?.Binding !== h.Binding) account.selectedIndex = -1;
    const plan = el("select", "");
    const jobField = field("Job", plan);
    const accountField = field("Account or directory", account);
    const dataNote = el("p", "muted");
    function jobs(id = "") {
      if (event.value === "backupJob") {
        plan.replaceChildren(new Option("All shared backup jobs", ""));
        for (const [key, label] of Object.entries(state.Shared)) plan.append(new Option(label, key));
        plan.value = id;
        return;
      }
      if (event.value === "clone" || event.value === "cloneJob") {
        plan.replaceChildren(new Option("All clone jobs", ""));
        for (const [key, label] of Object.entries(state.Clones || {})) plan.append(new Option(label, key));
        plan.value = id;
        return;
      }
      plan.replaceChildren(new Option("All backup jobs", ""), new Option("Default backup", "default"));
      for (const [key, label] of Object.entries(scope(account.value)?.Plans || {}))
        plan.append(new Option(label, key));
      for (const [key, label] of Object.entries(state.Shared))
        plan.append(new Option("Shared · " + label, key));
      plan.value = id;
    }
    jobs(h?.PlanID);
    const summary = el("p", "muted"),
      hash = el("code", "hook-hash");
    const enabled = el("input", "");
    enabled.type = "checkbox";
    enabled.checked = !!h && !h.Disabled && !missing(h);
    const fields = {};
    const choices = el("fieldset", "hook-fields", el("legend", "", "Optional event data"));
    for (const [key, label] of Object.entries(hookFields)) {
      const input = el("input", "");
      input.type = "checkbox";
      input.checked = h?.Fields?.includes(key) || false;
      fields[key] = input;
      choices.append(el("label", "", input, label));
    }
    function update() {
      const whole = wholeHook(event.value);
      jobField.hidden = !whole && !["backup", "clone"].includes(event.value);
      accountField.hidden = whole;
      fields.definition.parentElement.hidden = !whole;
      fields.point.parentElement.hidden = whole;
      dataNote.textContent = whole
        ? "Runs once for the shared job. The program receives the run ID, status and account totals without account names."
        : "The program receives the account name, action, job ID, attempt and status as JSON on standard input.";
      hash.textContent = program.value ? "SHA-256 · " + state.Programs[program.value] : "";
      summary.textContent =
        phase.value === "before"
          ? whole
            ? "If this check fails or times out, no account in this run will start."
            : "A failed or timed-out program stops this operation."
          : whole
            ? "Runs after all accounts and retries finish. A failed hook leaves the job result intact."
            : "The operation keeps its result even if the program fails.";
    }
    phase.onchange = program.onchange = update;
    event.onchange = () => {
      jobs();
      update();
    };
    account.onchange = () => jobs();
    update();
    const save = btn(
      "Save hook",
      async () => {
        for (const input of [name, program, deadline]) if (!input.reportValidity()) return;
        if (
          (!accountField.hidden && account.selectedIndex < 0) ||
          (!jobField.hidden && plan.selectedIndex < 0)
        ) {
          error.textContent = "Select the account and job again.";
          error.focus();
          return;
        }
        const hook = {
          ID: h?.ID || "",
          Name: name.value.trim(),
          Script: program.value,
          SHA256: state.Programs[program.value],
          Runner: state.Runner,
          Event: event.value,
          When: phase.value,
          Account: accountField.hidden ? "" : account.value,
          Binding: accountField.hidden ? "" : scope(account.value)?.Binding || "",
          PlanID: jobField.hidden ? "" : plan.value,
          Timeout: deadline.valueAsNumber,
          Disabled: !enabled.checked,
          Fields: Object.keys(fields).filter(
            (key) => !fields[key].parentElement.hidden && fields[key].checked,
          ),
        };
        await change("saveHook", hook, error, enabled.checked ? "Hook enabled." : "Hook saved as disabled.");
      },
      "primary",
    );
    modal(
      h ? "Edit hook" : "Add hook",
      el("p", "", "Programs run as thebackup-hooks. Check the program fingerprint before enabling."),
      ...(h && missing(h)
        ? [el("p", "bad", missing(h) + ". Select a trusted program and check the scope again.")]
        : []),
      div(
        "hook-grid hooks-private",
        field("Hook name", name),
        field("Program", program),
        field("Operation", event),
        field("Run", phase),
        accountField,
        jobField,
        field("Timeout in seconds", deadline),
      ),
      hash,
      choices,
      dataNote,
      el("label", "condition-check", enabled, "Enable this hook"),
      summary,
      error,
      div(
        "actions condition-actions",
        btn("Cancel", () => show()),
        save,
      ),
    );
    name.focus();
  }
  show();
}
