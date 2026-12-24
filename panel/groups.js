const groupFields = {
  account: [t("account_name"), "alice, bob"],
  owner: [t("owner"), "root, partner"],
  package: [t("hosting_package"), "shop, blog"],
  domain: [t("primary_domain"), "shop.example.test"],
  tag: [t("account_tag"), "priority, retail"],
  range: [t("first_character"), "a-f"],
  regex: [t("name_expression"), "^shop[0-9]+$"],
  disk: [t("local_disk_use"), t("bytes_e_g_1073741824")],
  inodes: [t("local_inode_count"), "e.g. 100000"],
};
const groupStatuses = {
  active: t("active_accounts"),
  suspended: t("suspended_accounts"),
  any: t("active_and_suspended_accounts"),
};
const splitValues = (value) =>
  value
    .split(",")
    .map((v) => v.trim())
    .filter(Boolean);

function groupSelect(options, value) {
  const box = el("select", "");
  for (const [k, v] of Object.entries(options)) box.append(new Option(v, k));
  box.value = value;
  return box;
}

async function editTags() {
  const target = active.Name;
  const tags = el("input", "");
  tags.value = state.Tags?.join(", ") || "";
  tags.placeholder = "retail, priority";
  modal(
    "plans",
    t("account_tags_for", { target }),
    el("p", "", t("separate_tags_with_commas_shared_jobs")),
    el("label", "tag-input", t("tags"), tags),
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      btn(
        t("save_tags"),
        async () => {
          await api("accountTags", { Tags: splitValues(tags.value) }, target);
          $("dialog").close();
          await load(target, "plans");
          notice(t("account_tags_saved"));
        },
        "primary",
      ),
    ),
  );
}

function showMembers(preview, library = false) {
  const list = div("group-members");
  const count = preview.Members?.length || 0;
  list.append(
    el("strong", "", count === 1 ? t("matching_account", { count }) : t("matching_accounts", { count })),
  );
  if (preview.Unavailable?.length)
    list.append(
      el(
        "p",
        "bad",
        t("could_not_verify_these_accounts_will", { unavailable: preview.Unavailable.join(", ") }),
      ),
    );
  let cursor = 0;
  function more() {
    const end = Math.min(cursor + 60, count);
    for (; cursor < end; cursor++) {
      const m = preview.Members[cursor];
      list.append(
        div(
          "row",
          div(
            "grow",
            el(
              "strong",
              "",
              m.Name +
                (m.New
                  ? library
                    ? " · " + t("not_enrolled")
                    : " · " + t("new_repository")
                  : m.Suspended
                    ? " · " + t("suspended")
                    : ""),
            ),
            el("small", "", [m.Domain, m.Owner, m.Package, ...(m.Tags || [])].filter(Boolean).join(" · ")),
          ),
        ),
      );
    }
    if (cursor < count) {
      const next = btn(
        t("show_more_accounts"),
        () => {
          next.remove();
          more();
        },
        "link",
      );
      list.append(next);
    }
  }
  more();
  return list;
}

function filterEditor(group, library = [], definition = false) {
  const initial = group.Filter;
  const destination = el("select", "");
  destination.append(new Option(t("only_enrolled_accounts"), ""));
  const warning = el("p", "muted");
  const enrol = div("group-enrol", el("label", "", t("new_matches"), destination), warning);
  let profiles = {};
  if (group.Enrol) destination.append(new Option(group.Enrol, group.Enrol, true, true));
  destination.disabled = true;
  if (!definition)
    api("groupProfiles")
      .then(({ GroupProfiles }) => {
        profiles = GroupProfiles;
        destination.replaceChildren(new Option(t("only_enrolled_accounts"), ""));
        for (const label of Object.keys(profiles).sort())
          destination.append(new Option(t("enrol_automatically") + " · " + label, label));
        if (group.Enrol && profiles[group.Enrol] !== group.Profile) {
          destination.append(new Option(t("choose_a_destination_again"), "stale-profile"));
          destination.value = "stale-profile";
        } else destination.value = group.Enrol || "";
        destination.disabled = false;
        changed();
      })
      .catch(() => {
        warning.textContent =
          t("storage_profiles_unavailable") +
          " " +
          (group.Enrol
            ? t("refresh_before_changing_automatic_enrolment")
            : t("new_accounts_will_stay_excluded"));
      });
  const status = groupSelect(groupStatuses, initial?.Status || "active");
  const all = el("input", "");
  all.type = "checkbox";
  all.checked = !!initial?.All;
  const rows = div("group-rules");
  const info = div("group-preview");
  info.setAttribute("role", "status");
  const rules = new Map();
  let generation = 0;
  function changed() {
    generation++;
    info.replaceChildren();
    enrol.hidden = definition || status.value === "suspended";
    if (!destination.disabled)
      warning.textContent =
        destination.value === "stale-profile"
          ? t("this_profile_changed_review_the_destination")
          : destination.value
            ? t("each_new_active_match_gets_a") +
              (destination.value === "local" ? " " + t("this_destination_is_on_the_same_2") : "")
            : "";
    rows.hidden = addRow.hidden = all.checked;
    for (const [row, items] of rules) {
      row.querySelector("legend").textContent =
        row === rows.firstChild ? t("match_any_of_these_rules") : t("and_match_any_of_these_rules");
      for (const field of items.values()) field.remove.disabled = rules.size === 1 && items.size === 1;
    }
  }
  function add(items = [{}]) {
    const row = el("fieldset", "group-row", el("legend", ""));
    const options = new Map();
    rules.set(row, options);
    const more = btn(t("or_add_a_rule"), () => rule({}), "link", "plus");
    row.append(more);
    rows.append(row);
    function rule(data) {
      const field = groupSelect(
        {
          ...Object.fromEntries(Object.entries(groupFields).map(([k, v]) => [k, v[0]])),
          ...(!definition && library.length ? { saved: t("saved_filter") } : {}),
        },
        data.Field || "owner",
      );
      const action = groupSelect(
        { include: t("include"), exclude: t("exclude") },
        data.Exclude ? "exclude" : "include",
      );
      const value = el("input", "");
      value.required = true;
      value.value = data.Values?.join(", ") || "";
      value.spellcheck = false;
      const hint = el("small", "muted");
      const saved = el("select", "");
      saved.append(new Option(t("choose_a_filter"), ""));
      for (const f of library) saved.append(new Option(f.Name, f.ID));
      if (data.Field === "saved") saved.value = data.Values[0];
      saved.required = true;
      const textInput = el("label", "", t("value"), value);
      const linkedInput = el("label", "", t("saved_selection"), saved);
      saved.onchange = sync;
      function sync() {
        const linked = field.value === "saved";
        textInput.hidden = linked;
        linkedInput.hidden = !linked;
        if (linked) {
          action.options[0].textContent = t("include");
          action.options[1].textContent = t("exclude");
          const entry = library.find((f) => f.ID === saved.value);
          hint.textContent = entry ? describeGroup(entry.Filter) : t("choose_a_filter_from_the_account");
          return;
        }
        const count = ["disk", "inodes"].includes(field.value);
        action.options[0].textContent = count ? t("at_most") : t("include");
        action.options[1].textContent = count ? t("more_than") : t("exclude");
        value.type = count ? "number" : "text";
        value.min = "1";
        value.max = String(2 ** 52);
        value.placeholder = groupFields[field.value][1];
        hint.textContent = count
          ? (field.value === "disk" ? t("use_bytes") + " " : "") +
            t("unavailable_or_zero_usage_cannot_confirm")
          : field.value === "regex"
            ? t("re2_expression_on_account_names_use")
            : field.value === "range"
              ? t("enter_a_range_such_as_a")
              : t("separate_exact_values_with_commas");
      }
      field.onchange = () => {
        value.value = "";
        sync();
      };
      sync();
      const remove = btn(
        t("remove_2"),
        () => {
          options.delete(line);
          line.remove();
          if (!options.size) {
            rules.delete(row);
            row.remove();
          }
          changed();
          addRow.focus();
        },
        "link bad",
      );
      const line = div(
        "group-rule",
        el("label", "", t("filter"), field),
        el("label", "", t("condition"), action),
        textInput,
        linkedInput,
        remove,
        hint,
      );
      row.insertBefore(line, more);
      options.set(line, {
        remove,
        read() {
          if (field.value === "saved") {
            const entry = library.find((f) => f.ID === saved.value);
            if (!saved.reportValidity() || !entry) return;
            return { ...savedRule(entry), Exclude: action.value === "exclude" };
          }
          const Values = field.value === "regex" ? [value.value] : splitValues(value.value);
          value.setCustomValidity(
            !Values.length || Values.some((v) => !v.trim()) ? t("enter_a_value_for_this_rule") : "",
          );
          if (!value.reportValidity()) return;
          return { Field: field.value, Exclude: action.value === "exclude", Values };
        },
      });
      changed();
      if (line.isConnected) field.focus();
    }
    for (const item of items) rule(item);
  }
  const addRow = btn(t("add_and_group"), () => add(), "", "plus");
  if (initial?.Rows?.length) for (const row of initial.Rows) add(row);
  else add();
  function enrolment() {
    const Enrol = enrol.hidden ? "" : destination.value;
    return { Enrol, Profile: profiles[Enrol] || "" };
  }
  function read() {
    if (!enrol.hidden && destination.value && !profiles[destination.value]) {
      warning.textContent = t("select_a_current_storage_profile_before");
      destination.focus();
      return;
    }
    const Rows = [];
    if (!all.checked)
      for (const items of rules.values()) {
        const row = [];
        for (const item of items.values()) {
          const rule = item.read();
          if (!rule) return;
          row.push(rule);
        }
        Rows.push(row);
      }
    return { Status: status.value, All: all.checked, Rows };
  }
  const preview = btn(
    t("preview_accounts"),
    async () => {
      const Filter = read();
      if (!Filter) return;
      const seq = ++generation;
      info.replaceChildren(t("checking_cpanel_accounts"));
      try {
        const result = await api("previewGroup", { Group: { Filter, ...enrolment() } });
        if (seq === generation) info.replaceChildren(showMembers(result.GroupPreview));
      } catch (error) {
        if (seq === generation) info.replaceChildren(el("p", "bad", error.message));
      }
    },
    "primary",
  );
  function saveSelection() {
    const selection = read();
    if (!selection) return;
    if (selection.Rows.some((row) => row.some((r) => r.Field === "saved"))) {
      info.replaceChildren(el("p", "bad", t("this_selection_already_uses_a_saved")));
      return;
    }
    saveInlineFilter(selection, (added, allFilters) => {
      if (!element.isConnected) return;
      library = allFilters;
      rows.replaceChildren();
      rules.clear();
      all.checked = false;
      add([savedRule(added)]);
      changed();
    });
  }
  const element = div(
    "panel group-editor",
    el(
      "h2",
      "",
      definition
        ? t("account_selection")
        : group.Clone
          ? t("which_accounts_to_clone")
          : t("which_accounts_to_back_up"),
    ),
    el(
      "p",
      "muted",
      definition ? t("this_selection_can_be_reused_across") : t("each_run_checks_current_cpanel_records"),
    ),
    div(
      "group-status",
      el("label", "", t("account_status"), status),
      el("label", "", all, t("include_every_account_with_this_status")),
    ),
    enrol,
    rows,
    div("actions", addRow, ...(definition ? [] : [btn(t("save_as_filter"), saveSelection), preview])),
    info,
  );
  element.oninput = element.onchange = changed;
  changed();
  return { element, read, enrolment };
}

async function saveGroup(Group, jobs, Confirmation) {
  if (Group.Clone && !Group.Plan.Disabled && !Confirmation)
    return confirmClone(Group, false, (peer) => saveGroup(Group, jobs, peer), null, jobs);
  await api("saveGroup", { Confirmation, Group: { ...Group, Report: undefined } });
  $("dialog").close();
  await load(active?.Name, "plans");
  notice(Group.Clone ? t("clone_job_saved") : t("shared_job_saved"));
}

async function reviewGroup(g) {
  notice();
  const seq = ++browseID;
  modal("plans", t("matching_accounts_2"), el("p", "", t("checking_current_account_details")));
  const Group = {
    Plan: { ID: g.Plan.ID },
    Version: g.Version,
    Filter: g.Filter,
    Enrol: g.Enrol,
    Profile: g.Profile,
    Clone: g.Clone,
  };
  const { GroupPreview: preview } = await api("previewGroup", { Group });
  if (seq !== browseID || !$("dialog").open) return;
  const start = async (Confirmation) => {
    const { Batch, RunID } = await api("runGroup", { Group, Approval: preview.Approval, Confirmation });
    if (seq !== browseID || !$("dialog").open) return;
    const failed = Batch.filter((item) => !item.Queued);
    const count = t("of_3", { count: Batch.length - failed.length, count2: Batch.length });
    modal(
      "plans",
      g.Clone ? t("clone_job") : t("shared_job"),
      el(
        "p",
        "",
        g.Clone ? t("accounts_queued_for", { count, peer: g.Clone.Peer }) : t("backups_queued", { count }),
      ),
      ...failed.map((item) => el("p", "bad", item.Account + " · " + said(item.Reason))),
      div(
        "actions",
        btn(t("view_run"), () => sharedHistory(RunID), "primary"),
        btn(t("view_queue"), async () => {
          $("dialog").close();
          await load(active?.Name, "queue");
        }),
      ),
    );
    const shared = $("view").querySelector(".shared-jobs");
    if (shared) await sharedJobs(shared);
  };
  if (g.Clone && !g.Plan.Disabled && preview.Members?.length) {
    confirmClone(g, true, start, preview);
    return;
  }
  const actions = div(
    "actions",
    btn(t("close"), () => $("dialog").close()),
  );
  if (!g.Plan.Disabled && preview.Members?.length)
    actions.append(btn(t("start_backups"), () => start(), "primary"));
  modal(
    "plans",
    g.Plan.Name,
    el(
      "p",
      "",
      g.Clone
        ? cloneDescription(g.Clone)
        : describeScope(g.Plan) +
            " · " +
            (g.Plan.Disabled ? t("paused") : t("uses_the_saved_retention_limits")),
    ),
    ...(preview.Members?.some((m) => m.New)
      ? [el("p", "", t("this_run_creates_a_separate_repository", { enrol: g.Enrol }))]
      : []),
    showMembers(preview),
    actions,
  );
}

function removeGroup(g) {
  modal(
    "bin",
    t("remove", { name: g.Plan.Name }),
    el("p", "", g.Clone ? t("this_stops_waiting_and_future_runs") : t("this_stops_future_runs_and_prevents")),
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      btn(
        t("remove_shared_job"),
        async () => {
          await api("removeGroup", { Group: { Plan: { ID: g.Plan.ID }, Version: g.Version } });
          $("dialog").close();
          await load(active?.Name, "plans");
          notice(t("shared_job_removed"));
        },
        "bad",
      ),
    ),
  );
}

function describeGroup(filter, library = []) {
  if (filter.All) return groupStatuses[filter.Status] + " · " + t("no_additional_filters");
  const rows = filter.Rows.map((row) => {
    const choices = row.map((rule) => {
      if (rule.Field === "saved") {
        const entry = library.find((f) => f.ID === rule.Values[0]);
        return rule.Exclude
          ? t("exclude_2", { name: entry?.Name || t("unavailable_filter") })
          : t("include_2", { name: entry?.Name || t("unavailable_filter") });
      }
      const comparison = ["disk", "inodes"].includes(rule.Field)
        ? rule.Exclude
          ? " > "
          : " ≤ "
        : rule.Exclude
          ? " ≠ "
          : " = ";
      return groupFields[rule.Field][0] + comparison + rule.Values.join(", ");
    });
    return choices.length === 1 ? choices[0] : "(" + choices.join(" " + t("or") + " ") + ")";
  });
  return groupStatuses[filter.Status] + " · " + rows.join(" " + t("and") + " ");
}

async function sharedJobs(container) {
  const { Groups = [], Filters = [] } = await api("groupJobs");
  if (!container.isConnected) return;
  container.replaceChildren();
  if (!Groups.length) container.append(div("row", el("p", "muted", t("create_a_shared_job_to_back"))));
  for (const g of Groups) {
    const { Plan: p, Filter: f, Report: r } = g;
    const details = div(
      "grow",
      el("strong", "", p.Name),
      el("small", "", describeGroup(f, Filters)),
      el("small", g.Clone ? "scope-label" : "", g.Clone ? cloneDescription(g.Clone) : describeScope(p)),
      el("small", "", sharedTiming(g, Groups)),
    );
    if (describeMonitor(p.Monitor)) details.append(el("small", "muted", describeMonitor(p.Monitor)));
    if (g.Enrol) details.append(el("small", "", t("enrol_new_matches_on", { enrol: g.Enrol })));
    if (p.Disabled) details.append(el("strong", "bad", t("paused")));
    if (r) {
      details.append(
        el(
          "small",
          "",
          t("last_run", { date: when(r.Time) }) +
            " · " +
            t("of_queued", { queued: r.Queued, matched: r.Matched }),
        ),
      );
      if (r.RunID) details.append(btn(t("view_run"), () => sharedHistory(r.RunID), "link"));
      if (r.Enrolled?.length)
        details.append(
          el(
            "small",
            "scope-label",
            t("new_repositories_for_update_the_recovery", { enrolled: r.Enrolled.join(", ") }),
          ),
        );
      if (r.Unavailable?.length)
        details.append(el("small", "bad", t("could_not_verify", { unavailable: r.Unavailable.join(", ") })));
      if (r.Busy?.length) details.append(el("small", "bad", t("not_queued") + " · " + r.Busy.join(", ")));
    }
    container.append(
      div(
        "row",
        details,
        div(
          "actions",
          btn(p.Disabled ? t("preview_accounts") : t("review_and_run"), () => reviewGroup(g)),
          btn(t("edit_2"), () => (g.Clone ? editClone(g) : editPlan(p, g, Filters, Groups))),
          btn(t("duplicate"), () => duplicatePlan(p, g, Filters, Groups)),
          btn(p.Disabled ? t("resume") : t("pause"), () => {
            const save = () => saveGroup({ ...g, Plan: { ...p, Disabled: !p.Disabled } }, Groups);
            return p.Disabled ? saveWithRetention(p.Retention, p.Name, save, true) : save();
          }),
          btn(t("remove_2"), () => removeGroup(g), "link bad"),
        ),
      ),
    );
  }
}

function runNeedsAttention(r) {
  return (
    r.Phase === "Done" &&
    (!["Completed", "Skipped"].includes(r.Status) ||
      r.Next?.some((j) => ["Changed", "Failed"].includes(j.Status)) ||
      r.Hooks?.some((h) => !["Completed", "Skipped"].includes(h.Status)))
  );
}

function renderRun(row, r) {
  const c = r.Counts;
  const done = r.Phase === "Done";
  const label = done
    ? r.Status === "Review"
      ? t("review_clone")
      : said(r.Status)
    : {
        Admitting: t("adding_accounts"),
        Waiting: t("queued"),
        Before: t("checking_prerequisites"),
        Blocked: t("cancelling"),
        Accounts: t("running"),
        After: t("running_after_hooks"),
      }[r.Phase];
  const finished = c.Completed + c.Review + c.Partial + c.Failed + c.Cancelled + c.Interrupted;
  const tone = done
    ? runNeedsAttention(r) && r.Status !== "Completed"
      ? "bad"
      : r.Status === "Skipped"
        ? "muted"
        : "ok"
    : "";
  const summary = row.querySelector("summary");
  summary.replaceChildren(
    div(
      "run-name",
      el("strong", "", r.Definition.Name),
      el(
        "small",
        "muted",
        (r.ParentRun ? t("linked") : r.Scheduled ? t("scheduled") : t("manual")) + " · " + when(r.Created),
      ),
    ),
    div(
      "run-outcome",
      el("strong", tone, label),
      el(
        "small",
        "muted",
        done
          ? t("of_queued", { queued: c.Queued, matched: c.Matched })
          : t("of_finished", { finished, queued: c.Queued }),
      ),
    ),
  );
  const totals = [
    [c.Completed, t("completed")],
    [c.Review, t("to_review")],
    [c.Partial, t("partial_2")],
    [c.Failed, t("failed")],
    [c.Cancelled, t("cancelled")],
    [c.Interrupted, t("interrupted")],
    [c.Matched - c.Queued, t("not_queued_2")],
    [c.Unavailable, t("unavailable")],
  ]
    .filter(([n]) => n)
    .map(([n, label]) => n.toLocaleString(locale) + " " + label);
  const postFailed = r.Hooks?.some(
    (h) => h.When === "after" && !["Waiting", "Running", "Completed", "Skipped"].includes(h.Status),
  );
  const detail = row.lastElementChild;
  const volume = [
    c.Attempts === 1 ? t("attempt", { attempts: c.Attempts }) : t("attempts", { attempts: c.Attempts }),
  ];
  if (r.Bytes) volume.push(bytes(r.Bytes));
  if (r.Files)
    volume.push(
      r.Files === 1
        ? t("file", { files: r.Files.toLocaleString(locale) })
        : t("files_2", { files: r.Files.toLocaleString(locale) }),
    );
  detail.replaceChildren(
    el("p", "", totals.join(" · ") || (c.Queued ? t("no_accounts_finished_yet") : t("no_matching_accounts"))),
    el("small", "", volume.join(" · ")),
    el(
      "small",
      "",
      t("started", { date: r.Started ? when(r.Started) : "—" }) +
        " · " +
        t("finished", { date: r.Finished ? when(r.Finished) : "—" }),
    ),
    el("small", "", t("run_id") + " · ", el("code", "", r.ID)),
  );
  if (r.ParentRun) detail.append(el("small", "", t("preceding_run") + " · ", el("code", "", r.ParentRun)));
  if (r.Next?.length) {
    detail.append(el("strong", "run-subhead", t("linked_jobs")));
    for (const job of r.Next) {
      const problem = ["Changed", "Failed"].includes(job.Status);
      const note = {
        Waiting: t("waiting_for_this_run"),
        Scheduled: t("due", { date: when(job.Due) }),
        Changed: t("job_changed_or_paused"),
        Failed: t("could_not_start"),
        Started: t("started_2"),
        Skipped: t("skipped"),
      }[job.Status];
      detail.append(
        div("hook-progress", el("small", "", job.Name), el("small", problem ? "bad" : "muted", note)),
      );
      if (job.RunID) detail.append(el("small", "", t("run_id") + " · ", el("code", "", job.RunID)));
    }
  }
  if (r.Blocked) detail.append(el("p", "bad", t("the_run_stopped_before_account_work")));
  if (postFailed) summary.lastElementChild.append(el("small", "bad", t("after_hook_issue")));
  if (r.Hooks?.length) detail.append(el("strong", "run-subhead", t("whole_job_hooks")), ...hookProgress(r));
  if (postFailed) detail.append(el("p", "bad", t("an_after_hook_did_not_finish")));
}

async function sharedHistory(id = "") {
  const seq = ++browseID;
  let rows = [],
    timer,
    loading = false;
  const list = div("run-history hooks-private");
  const feedback = el("p", "muted", t("loading_shared_runs"));
  feedback.setAttribute("role", "status");
  const search = el("input", "");
  search.type = "search";
  search.placeholder = t("find_a_job_or_run_id");
  search.setAttribute("aria-label", search.placeholder);
  search.value = id;
  const filter = groupSelect(
    { all: t("all_runs"), active: t("in_progress"), issues: t("needs_attention") },
    "all",
  );
  filter.setAttribute("aria-label", t("run_status"));
  const activeRun = (r) => r.Phase !== "Done" || r.Next?.some((j) => j.Status === "Scheduled");
  const current = () => seq === browseID && list.isConnected && $("dialog").open;
  function show() {
    const term = search.value.trim().toLowerCase();
    const matches = rows.filter(
      (r) =>
        (r.Definition.Name.toLowerCase().includes(term) || r.ID.includes(term)) &&
        (filter.value === "all" || (filter.value === "active" ? activeRun(r) : runNeedsAttention(r))),
    );
    const message = !rows.length
      ? t("no_shared_jobs_have_run_yet")
      : !matches.length
        ? t("no_matching_runs_clear_the_filters")
        : (matches.length === 1
            ? t("run_3", { count: matches.length })
            : t("runs", { count: matches.length })) +
          " · " +
          t("updated_2", {
            time: new Date().toLocaleTimeString(locale, { timeStyle: "short", hourCycle: "h23" }),
          });
    feedback.textContent = message;
    feedback.className = "muted";
    const previous = new Map(Array.from(list.children, (node) => [node.dataset.id, node]));
    let next = list.firstElementChild;
    for (const r of matches) {
      let row = previous.get(r.ID);
      if (!row) {
        row = el("details", "", el("summary", ""), div("run-detail"));
        row.dataset.id = r.ID;
        row.open = r.ID === id;
      }
      if (row !== next) list.insertBefore(row, next);
      next = row.nextElementSibling;
      previous.delete(r.ID);
      renderRun(row, r);
    }
    for (const row of previous.values()) row.remove();
  }
  async function refresh() {
    if (loading || !current()) return;
    loading = true;
    clearTimeout(timer);
    try {
      const result = await api("groupRuns");
      if (!current()) return;
      rows = result.GroupRuns || [];
      show();
      if (rows.some(activeRun)) timer = setTimeout(refresh, 5000);
    } catch (e) {
      if (!current()) return;
      feedback.textContent = t("could_not_update_run_history", { message: e.message });
      feedback.className = "bad";
    } finally {
      loading = false;
    }
  }
  search.oninput = filter.onchange = show;
  modal(
    "history",
    t("run_history"),
    el("p", "", t("shared_backups_and_clones") + " · " + t("active_runs_pending_schedules_and_up")),
    div(
      "run-search",
      search,
      filter,
      btn(
        t("clear"),
        () => {
          search.value = "";
          filter.value = "all";
          show();
          search.focus();
        },
        "link",
      ),
    ),
    feedback,
    list,
    div(
      "actions condition-actions",
      btn(t("refresh"), refresh),
      btn(t("done"), () => $("dialog").close(), "primary"),
    ),
  );
  await refresh();
}

function sharedTiming(g, jobs) {
  const times = (g.Plan.Times || []).map(describeTime);
  if (g.After) {
    const source = jobs.find((item) => item.Plan.ID === g.After.PlanID);
    times.push(
      g.After.Minutes
        ? source?.Plan.Disabled
          ? t("after_paused", {
              time: monitorSpan(g.After.Minutes),
              name: source?.Plan.Name || t("unavailable_job"),
            })
          : t("after_2", {
              time: monitorSpan(g.After.Minutes),
              name: source?.Plan.Name || t("unavailable_job"),
            })
        : source?.Plan.Disabled
          ? t("after_paused_2", { name: source?.Plan.Name || t("unavailable_job") })
          : t("after_3", { name: source?.Plan.Name || t("unavailable_job") }),
    );
  }
  return times.join(" · ") || t("manual_only");
}

function linkedSchedule(id, previous, jobs) {
  const field = el("select", "");
  field.append(new Option(t("no_linked_schedule"), ""));
  const byID = new Map(jobs.map((g) => [g.Plan.ID, g]));
  for (const g of jobs) {
    let source = g;
    while (source && source.Plan.ID !== id) source = byID.get(source.After?.PlanID);
    if (!source)
      field.append(
        new Option(
          (g.Clone ? t("clone") + " · " : t("backup") + " · ") +
            (g.Plan.Disabled ? t("paused_2", { name: g.Plan.Name }) : g.Plan.Name + ""),
          g.Plan.ID,
        ),
      );
  }
  field.value = previous?.PlanID || "";
  const minutes = previous?.Minutes || 0;
  const unit = groupSelect(
    { 1: t("minutes"), 60: t("hours"), 1440: t("days_2") },
    String(monitorUnit(minutes)),
  );
  const delay = queueNumber(minutes / Number(unit.value), 0, 527040);
  delay.setAttribute("aria-label", t("start_delay"));
  unit.setAttribute("aria-label", t("delay_unit"));
  const timing = div("monitor-field", el("span", "", t("start_delay")), div("monitor-duration", delay, unit));
  const help = el("p", "muted", t("only_a_successful_scheduled_run_with"));
  const update = () => {
    timing.hidden = help.hidden = !field.value;
    delay.max = String(527040 / Number(unit.value));
  };
  field.onchange = unit.onchange = update;
  update();
  const element = div(
    "linked-schedule",
    el("label", "path-field", t("run_after_another_job"), field),
    timing,
    help,
  );
  const read = () => {
    if (field.selectedIndex < 0) {
      notice(t("the_preceding_job_is_unavailable_choose"), true);
      field.focus();
      return false;
    }
    if (!field.value) return undefined;
    if (!delay.reportValidity()) return false;
    return { PlanID: field.value, Minutes: delay.valueAsNumber * Number(unit.value) };
  };
  return { element, read };
}
