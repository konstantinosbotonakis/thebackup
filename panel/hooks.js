const hookEvents = {
  backup: t("backup") + " · " + t("per_account"),
  backupJob: t("shared_backup") + " · " + t("whole_job"),
  clone: t("clone") + " · " + t("per_account"),
  cloneJob: t("clone") + " · " + t("whole_job"),
  restore: t("restore_or_undo"),
  download: t("prepare_download"),
  index: t("refresh_catalogue"),
  sync: t("sync_copies"),
  check: t("integrity_check"),
  compact: t("reclaim_storage"),
};
const hookFields = {
  plan: t("plan_id_and_shared_run_id"),
  definition: t("job_name_contents_format_and_destinations"),
  point: t("recovery_point_id"),
  timing: t("start_and_finish_times"),
  size: t("size_and_file_count_when_available"),
};
const wholeHook = (event) => event === "backupJob" || event === "cloneJob";
function hookButton() {
  return btn(t("automation_hooks"), manageHooks, "", "hooks");
}
function hookStatus(run) {
  const active = ["Waiting", "Running"].includes(run.Status);
  const style = active || run.Status === "Skipped" ? "muted" : run.Status === "Completed" ? "ok" : "bad";
  return el(
    "small",
    style,
    said(run.Status) +
      (active || run.Status === "Skipped"
        ? ""
        : " · " + t("ms", { millis: run.Millis.toLocaleString(locale) })),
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
        (job.Attempt > 1 ? t("attempt_2", { attempt: run.Attempt }) + " · " : "") +
          (run.When === "before" ? t("before") : t("after")) +
          " · " +
          run.Name,
      ),
      hookStatus(run),
    ),
  );
}
async function manageHooks() {
  const seq = ++browseID;
  modal("activity", t("automation_hooks"), el("p", "", t("checking_programs_and_current_settings")));
  const result = await api("hooks");
  if (seq !== browseID || !$("dialog").open) return;
  let state = result.Hooks;
  const scope = (name) => (state.Targets || []).find((t) => t.Account === name);
  const jobName = (account, id) => {
    if (id === "default") return t("default_backup");
    return state.Clones?.[id] || state.Shared[id] || scope(account)?.Plans[id] || t("job_unavailable");
  };
  const ready = () => state.Runner && Object.keys(state.Programs).length > 0;
  function missing(h) {
    if (!state.Runner || !state.Programs[h.Script]) return t("program_or_service_user_unavailable");
    if (h.Runner !== state.Runner || state.Programs[h.Script] !== h.SHA256)
      return t("program_or_service_user_changed");
    if (h.Account && scope(h.Account)?.Binding !== h.Binding) return t("account_changed_or_unavailable");
    if (
      h.PlanID &&
      h.PlanID !== "default" &&
      !state.Shared[h.PlanID] &&
      !state.Clones?.[h.PlanID] &&
      !scope(h.Account)?.Plans[h.PlanID]
    )
      return t("job_unavailable");
    return "";
  }
  function show(message = "") {
    const list = div("hook-list hooks-private");
    const items = state.Items || [];
    const note = el("p", "ok", message);
    note.setAttribute("role", "status");
    const add = btn(t("add_hook"), () => edit(), "primary", "plus");
    add.disabled = !ready() || items.length >= 32;
    if (!ready())
      list.append(
        div(
          "hook-help",
          el("strong", "", state.Runner ? t("no_eligible_programs") : t("service_user_unavailable")),
          el("p", "", t("a_server_administrator_must_create_the")),
          el("code", "", "/usr/local/libexec/thebackup-hooks"),
          el("p", "", t("only_programs_that_pass_ownership_and")),
        ),
      );
    else if (!items.length) list.append(el("p", "hook-help", t("no_hooks_yet_add_one_to")));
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
          el(
            "small",
            hook.Disabled ? "muted" : issue ? "bad" : "ok",
            hook.Disabled ? t("disabled") : t("enabled"),
          ),
        ),
        el(
          "div",
          "",
          (hook.When === "before" ? t("before") : t("after")) +
            " · " +
            hookEvents[hook.Event] +
            " · " +
            (wholeHook(hook.Event)
              ? hook.PlanID
                ? jobName("", hook.PlanID)
                : t("all_matching_jobs")
              : (hook.Account || t("all_accounts_and_directories")) +
                (hook.PlanID ? " · " + jobName(hook.Account, hook.PlanID) : "")),
        ),
        el("code", "", hook.Script + " · " + t("s", { timeout: hook.Timeout })),
      );
      if (issue) row.append(el("p", "bad", t("review_this_hook_before_the_next", { issue })));
      if (last)
        row.append(
          div(
            "hook-progress",
            el(
              "small",
              "",
              t("last_run_2") + " · " + (last.Account || t("whole_job_2")) + " · " + when(last.Started),
            ),
            hookStatus(last.Result),
          ),
        );
      if (ready()) action(t("edit_2"), () => edit(hook));
      if (!hook.Disabled) action(t("disable"), () => confirm(hook, false));
      action(t("remove_2"), () => confirm(hook, true));
      row.append(controls);
      list.append(row);
    }
    modal(
      "activity",
      t("automation_hooks"),
      el(
        "p",
        "",
        t("server_settings") + " · " + t("enabled_2", { count: items.filter((h) => !h.Disabled).length }),
      ),
      el("p", "", t("hooks_run_in_the_order_shown")),
      note,
      list,
      ...(items.length >= 32 ? [el("p", "muted", t("remove_a_hook_before_adding_another"))] : []),
      div(
        "actions condition-actions",
        btn(t("done"), () => $("dialog").close()),
        btn(t("refresh"), manageHooks),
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
      if (e.status === 409) error.append(btn(t("reload_hooks"), manageHooks, "link"));
      error.focus();
    }
  }
  function confirm(h, remove) {
    const error = feedback();
    modal(
      remove ? "bin" : "activity",
      remove ? t("remove_hook") : t("disable_hook"),
      el("p", "condition-text hooks-private modal-note", h.Name),
      el("p", "", t("this_stops_future_runs_a_program")),
      error,
      div(
        "actions condition-actions",
        btn(t("cancel"), () => show()),
        btn(
          remove ? t("remove_hook_2") : t("disable_hook_2"),
          () =>
            change(
              remove ? "removeHook" : "disableHook",
              { ID: h.ID },
              error,
              remove ? t("hook_removed") : t("hook_disabled"),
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
    const phase = select({ before: t("before"), after: t("after") }, h?.When || "after");
    const deadline = queueNumber(h?.Timeout || 30, 1, 120);
    const program = select(
      {
        "": t("select_a_program"),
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
    account.append(new Option(t("all_accounts_and_directories"), ""));
    for (const item of state.Targets || []) account.append(new Option(item.Account, item.Account));
    account.value = h ? h.Account : scope(active?.Name)?.Account || "";
    if (h?.Account && scope(h.Account)?.Binding !== h.Binding) account.selectedIndex = -1;
    const plan = el("select", "");
    const jobField = field(t("job_3"), plan);
    const accountField = field(t("account_or_directory"), account);
    const dataNote = el("p", "muted");
    function jobs(id = "") {
      if (event.value === "backupJob") {
        plan.replaceChildren(new Option(t("all_shared_backup_jobs"), ""));
        for (const [key, label] of Object.entries(state.Shared)) plan.append(new Option(label, key));
        plan.value = id;
        return;
      }
      if (event.value === "clone" || event.value === "cloneJob") {
        plan.replaceChildren(new Option(t("all_clone_jobs"), ""));
        for (const [key, label] of Object.entries(state.Clones || {})) plan.append(new Option(label, key));
        plan.value = id;
        return;
      }
      plan.replaceChildren(new Option(t("all_backup_jobs"), ""), new Option(t("default_backup"), "default"));
      for (const [key, label] of Object.entries(scope(account.value)?.Plans || {}))
        plan.append(new Option(label, key));
      for (const [key, label] of Object.entries(state.Shared))
        plan.append(new Option(t("shared") + " · " + label, key));
      plan.value = id;
    }
    jobs(h?.PlanID);
    const summary = el("p", "muted"),
      hash = el("code", "hook-hash");
    const enabled = el("input", "");
    enabled.type = "checkbox";
    enabled.checked = !!h && !h.Disabled && !missing(h);
    const fields = {};
    const choices = el("fieldset", "hook-fields", el("legend", "", t("optional_event_data")));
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
        ? t("runs_once_for_the_shared_job")
        : t("the_program_receives_the_account_name");
      hash.textContent = program.value ? t("sha_256") + " · " + state.Programs[program.value] : "";
      summary.textContent =
        phase.value === "before"
          ? whole
            ? t("if_this_check_fails_or_times")
            : t("a_failed_or_timed_out_program")
          : whole
            ? t("runs_after_all_accounts_and_retries")
            : t("the_operation_keeps_its_result_even");
    }
    phase.onchange = program.onchange = update;
    event.onchange = () => {
      jobs();
      update();
    };
    account.onchange = () => jobs();
    update();
    const save = btn(
      t("save_hook"),
      async () => {
        for (const input of [name, program, deadline]) if (!input.reportValidity()) return;
        if (
          (!accountField.hidden && account.selectedIndex < 0) ||
          (!jobField.hidden && plan.selectedIndex < 0)
        ) {
          error.textContent = t("select_the_account_and_job_again");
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
        await change(
          "saveHook",
          hook,
          error,
          enabled.checked ? t("hook_enabled") : t("hook_saved_as_disabled"),
        );
      },
      "primary",
    );
    modal(
      "activity",
      h ? t("edit_hook") : t("add_hook"),
      el("p", "", t("programs_run_as_thebackup_hooks_check")),
      ...(h && missing(h)
        ? [el("p", "bad", t("select_a_trusted_program_and_check", { missing: missing(h) }))]
        : []),
      div(
        "hook-grid hooks-private",
        field(t("hook_name"), name),
        field(t("program"), program),
        field(t("operation"), event),
        field(t("run"), phase),
        accountField,
        jobField,
        field(t("timeout_in_seconds"), deadline),
      ),
      hash,
      choices,
      dataNote,
      el("label", "condition-check", enabled, t("enable_this_hook")),
      summary,
      error,
      div(
        "actions condition-actions",
        btn(t("cancel"), () => show()),
        save,
      ),
    );
    name.focus();
  }
  show();
}
