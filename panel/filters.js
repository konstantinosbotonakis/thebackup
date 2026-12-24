function filterNameField(value = "") {
  const name = el("input", "");
  name.type = "text";
  name.required = true;
  name.maxLength = 80;
  name.value = value;
  name.placeholder = t("e_g_shops_on_the_premium");
  name.oninput = () => name.setCustomValidity(name.value.trim() ? "" : t("enter_a_filter_name"));
  return name;
}

function savedRule(f) {
  return { Field: "saved", Version: f.Version, Values: [f.ID] };
}

function newSharedJob(selected) {
  const owner = active?.Name;
  const seq = ++revision;
  return api("groupJobs").then(({ Filters = [], Groups = [] }) => {
    if (seq !== revision || tab !== "plans" || active?.Name !== owner) return;
    const group = {};
    if (selected) {
      const current = Filters.find((f) => f.ID === selected.ID);
      if (!current || current.Version !== selected.Version)
        throw new Error(t("this_filter_changed_refresh_the_list"));
      group.Filter = { Status: "any", Rows: [[savedRule(current)]] };
    }
    editPlan({}, group, Filters, Groups);
  });
}

async function filterLibrary(message = "") {
  clearTimeout(timer);
  notice(message);
  const seq = ++revision;
  const view = $("view");
  view.replaceChildren();
  document.title = t("account_filters") + " · TheBackup";
  head(
    t("account_filters"),
    t("reuse_a_selection_across_shared_backup"),
    btn(t("back_to_jobs"), render),
    btn(t("new_filter"), () => editFilter(), "primary", "plus"),
  );
  const body = div("filter-library", el("p", "muted", t("loading_saved_filters")));
  view.append(body);
  const { Filters = [] } = await api("accountFilters");
  if (seq !== revision || !body.isConnected) return;
  body.replaceChildren();
  if (!Filters.length) {
    empty(t("no_saved_filters"), t("save_a_set_of_rules_here"));
    return;
  }
  const query = el("input", "");
  query.type = "search";
  query.placeholder = t("find_a_filter_or_linked_job");
  query.setAttribute("aria-label", query.placeholder);
  const count = el("span", "muted");
  count.setAttribute("role", "status");
  const list = div("panel");
  function draw() {
    const term = query.value.trim().toLowerCase();
    const matches = Filters.filter((f) =>
      [f.Name, ...(f.UsedBy || [])].some((label) => label.toLowerCase().includes(term)),
    );
    count.textContent = t("of_3", { count: matches.length, count2: Filters.length });
    list.replaceChildren();
    if (!matches.length) list.append(div("empty", t("no_matching_filters")));
    for (const f of matches) {
      const used = f.UsedBy || [];
      const description = div(
        "grow",
        el("strong", "", f.Name),
        el("small", "", describeGroup(f.Filter)),
        el(
          "small",
          used.length ? "" : "muted",
          used.length ? t("used_by", { used: used.join(", ") }) : t("no_linked_jobs"),
        ),
      );
      const action = (label, run, style = "") => {
        const b = btn(label, run, style);
        b.setAttribute("aria-label", label + " · " + f.Name);
        return b;
      };
      list.append(
        div(
          "row",
          description,
          div(
            "actions",
            action(t("use_in_job"), () => newSharedJob(f)),
            action(t("edit_2"), () => editFilter(f)),
            action(t("duplicate"), () =>
              editFilter({ Name: t("copy_4", { name: f.Name }), Filter: f.Filter }),
            ),
            ...(!used.length ? [action(t("remove_2"), () => removeFilter(f), "link bad")] : []),
          ),
        ),
      );
    }
  }
  body.append(div("ftp-search", query, count), list);
  query.oninput = draw;
  draw();
}

function removeFilter(f) {
  modal(
    "bin",
    t("remove", { name: f.Name }),
    el("p", "filter-private", t("this_removes_the_unused_filter_from")),
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      btn(
        t("remove_filter"),
        async () => {
          await api("removeAccountFilter", { SavedFilter: { ID: f.ID, Version: f.Version } });
          $("dialog").close();
          await filterLibrary(t("account_filter_removed"));
        },
        "bad",
      ),
    ),
  );
}

function impactRows(impact) {
  const result = div("filter-private");
  for (const job of impact.Jobs || []) {
    const item = div(
      "filter-impact",
      el("h3", "", job.Name + (job.Paused ? " · " + t("paused") : "")),
      el("p", "", t("matches") + " · " + job.Before + " → " + job.After),
    );
    for (const [key, label, style] of [
      [t("added"), t("joining"), "ok"],
      [t("removed"), t("leaving"), "bad"],
      [t("new"), t("new_repositories_on", { enrol: job.Enrol }), ""],
      [t("unavailable_2"), t("could_not_verify_2"), "bad"],
    ]) {
      if (job[key]?.length) item.append(el("p", style, label + " · " + job[key].join(", ")));
    }
    if (!job.Added?.length && !job.Removed?.length) item.append(el("p", "muted", t("no_membership_changes")));
    result.append(item);
  }
  return result;
}

function editFilter(initial = {}) {
  clearTimeout(timer);
  notice();
  ++revision;
  const view = $("view");
  view.replaceChildren();
  const title = initial.ID ? t("edit_account_filter") : t("new_account_filter");
  document.title = title + " · TheBackup";
  head(
    title,
    t("only_server_administrators_can_manage_saved"),
    btn(t("cancel"), () => filterLibrary()),
  );
  const name = filterNameField(initial.Name);
  const editor = filterEditor(initial, [], true);
  const note = el("p", "muted");
  note.setAttribute("role", "status");
  const current = () => ({
    ID: initial.ID || "",
    Version: initial.Version || "",
    Name: name.value.trim(),
    Filter: editor.read(),
  });
  const review = btn(
    t("review_filter"),
    async () => {
      if (!name.reportValidity()) return;
      const SavedFilter = current();
      if (!SavedFilter.Filter) return;
      const snapshot = JSON.stringify(SavedFilter);
      note.textContent = t("checking_accounts_and_linked_jobs");
      let v;
      try {
        v = (await api("previewAccountFilter", { SavedFilter })).FilterImpact;
      } finally {
        note.textContent = "";
      }
      if (!name.isConnected) return;
      if (snapshot !== JSON.stringify(current())) {
        note.textContent = t("your_selection_changed_review_it_again");
        return;
      }
      const jobs = v.Jobs?.length || 0;
      const save = btn(
        t("save_filter"),
        async () => {
          await api("saveAccountFilter", { SavedFilter, Approval: v.Approval });
          $("dialog").close();
          await filterLibrary(t("saved_update_the_recovery_vault", { name: SavedFilter.Name }));
        },
        "primary",
      );
      modal(
        "policy",
        t("review_4", { name: SavedFilter.Name }),
        el("p", "filter-private", describeGroup(SavedFilter.Filter)),
        ...(jobs
          ? [
              el(
                "p",
                "",
                (jobs === 1 ? t("linked_job", { jobs }) + " " : t("linked_jobs_2", { jobs }) + " ") +
                  (v.RulesChanged
                    ? t("changing_rules_invalidates_waiting_captures_and")
                    : t("the_membership_rules_are_unchanged_queued")),
              ),
              impactRows(v),
            ]
          : [el("p", "", t("no_jobs_currently_use_this_filter"))]),
        el("p", "muted", t("the_preview_includes_active_accounts_that")),
        showMembers(v.Selection, true),
        div(
          "actions condition-actions",
          btn(t("back"), () => $("dialog").close()),
          save,
        ),
      );
    },
    "primary",
    "check",
  );
  view.append(
    el("label", "mail-field filter-name", t("filter_name"), name),
    editor.element,
    div(
      "actions plan-save",
      note,
      btn(t("cancel"), () => filterLibrary()),
      review,
    ),
  );
  name.focus();
}

function saveInlineFilter(Filter, attach) {
  const input = filterNameField();
  const save = btn(
    t("save_and_link"),
    async () => {
      if (!input.reportValidity()) return;
      const Name = input.value.trim();
      const { Filters } = await api("saveAccountFilter", { SavedFilter: { Name, Filter } });
      const added = Filters.find((f) => f.Name === Name);
      $("dialog").close();
      attach(added, Filters);
      notice(t("saved_save_the_job_to_keep", { name: Name }));
    },
    "primary",
  );
  modal(
    "policy",
    t("save_this_selection"),
    el("p", "filter-private", describeGroup(Filter)),
    el("p", "", t("the_new_filter_will_replace_these")),
    el("label", "mail-field", t("filter_name"), input),
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      save,
    ),
  );
  input.focus();
}
