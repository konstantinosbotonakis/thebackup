function filterNameField(value = "") {
  const name = el("input", "");
  name.type = "text";
  name.required = true;
  name.maxLength = 80;
  name.value = value;
  name.placeholder = "e.g. Shops on the premium plan";
  name.oninput = () => name.setCustomValidity(name.value.trim() ? "" : "Enter a filter name.");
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
        throw new Error("This filter changed. Refresh the list before starting a job.");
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
  document.title = "Account filters · TheBackup";
  head(
    "Account filters",
    "Reuse a selection across shared backup jobs.",
    btn("Back to jobs", render),
    btn("New filter", () => editFilter(), "primary", "plus"),
  );
  const body = div("filter-library", el("p", "muted", "Loading saved filters…"));
  view.append(body);
  const { Filters = [] } = await api("accountFilters");
  if (seq !== revision || !body.isConnected) return;
  body.replaceChildren();
  if (!Filters.length) {
    empty(
      "No saved filters",
      "Save a set of rules here or in a shared job. You can check the matching accounts before using it.",
    );
    return;
  }
  const query = el("input", "");
  query.type = "search";
  query.placeholder = "Find a filter or linked job";
  query.setAttribute("aria-label", query.placeholder);
  const count = el("span", "muted");
  count.setAttribute("role", "status");
  const list = div("panel");
  function draw() {
    const term = query.value.trim().toLowerCase();
    const matches = Filters.filter((f) =>
      [f.Name, ...(f.UsedBy || [])].some((label) => label.toLowerCase().includes(term)),
    );
    count.textContent = matches.length + " of " + Filters.length;
    list.replaceChildren();
    if (!matches.length) list.append(div("empty", "No matching filters."));
    for (const f of matches) {
      const used = f.UsedBy || [];
      const description = div(
        "grow",
        el("strong", "", f.Name),
        el("small", "", describeGroup(f.Filter)),
        el(
          "small",
          used.length ? "" : "muted",
          used.length ? "Used by " + used.join(", ") : "No linked jobs",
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
            action("Use in job", () => newSharedJob(f)),
            action("Edit", () => editFilter(f)),
            action("Duplicate", () => editFilter({ Name: f.Name + " copy", Filter: f.Filter })),
            ...(!used.length ? [action("Remove", () => removeFilter(f), "link bad")] : []),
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
    "Remove " + f.Name + "?",
    el(
      "p",
      "filter-private",
      "This removes the unused filter from the library. It leaves existing backups in place.",
    ),
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      btn(
        "Remove filter",
        async () => {
          await api("removeAccountFilter", { SavedFilter: { ID: f.ID, Version: f.Version } });
          $("dialog").close();
          await filterLibrary("Account filter removed.");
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
      el("h3", "", job.Name + (job.Paused ? " · Paused" : "")),
      el("p", "", "Matches · " + job.Before + " → " + job.After),
    );
    for (const [key, label, style] of [
      ["Added", "Joining", "ok"],
      ["Removed", "Leaving", "bad"],
      ["New", "New repositories on " + job.Enrol, ""],
      ["Unavailable", "Could not verify", "bad"],
    ]) {
      if (job[key]?.length) item.append(el("p", style, label + " · " + job[key].join(", ")));
    }
    if (!job.Added?.length && !job.Removed?.length) item.append(el("p", "muted", "No membership changes."));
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
  const title = initial.ID ? "Edit account filter" : "New account filter";
  document.title = title + " · TheBackup";
  head(
    title,
    "Only server administrators can manage saved filters.",
    btn("Cancel", () => filterLibrary()),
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
    "Review filter",
    async () => {
      if (!name.reportValidity()) return;
      const SavedFilter = current();
      if (!SavedFilter.Filter) return;
      const snapshot = JSON.stringify(SavedFilter);
      note.textContent = "Checking accounts and linked jobs…";
      let v;
      try {
        v = (await api("previewAccountFilter", { SavedFilter })).FilterImpact;
      } finally {
        note.textContent = "";
      }
      if (!name.isConnected) return;
      if (snapshot !== JSON.stringify(current())) {
        note.textContent = "Your selection changed. Review it again.";
        return;
      }
      const jobs = v.Jobs?.length || 0;
      const save = btn(
        "Save filter",
        async () => {
          await api("saveAccountFilter", { SavedFilter, Approval: v.Approval });
          $("dialog").close();
          await filterLibrary("Saved " + SavedFilter.Name + ". Update the recovery vault.");
        },
        "primary",
      );
      modal(
        "Review " + SavedFilter.Name,
        el("p", "filter-private", describeGroup(SavedFilter.Filter)),
        ...(jobs
          ? [
              el(
                "p",
                "",
                jobs +
                  " linked " +
                  (jobs === 1 ? "job" : "jobs") +
                  ". " +
                  (v.RulesChanged
                    ? "Changing rules invalidates waiting captures and clears the previous match report. Each job keeps its schedule, storage and retention."
                    : "The membership rules are unchanged. Queued work will continue."),
              ),
              impactRows(v),
            ]
          : [el("p", "", "No jobs currently use this filter.")]),
        el(
          "p",
          "muted",
          "The preview includes active accounts that are not enrolled. Only jobs with automatic enrolment can create repositories.",
        ),
        showMembers(v.Selection, true),
        div(
          "actions condition-actions",
          btn("Back", () => $("dialog").close()),
          save,
        ),
      );
    },
    "primary",
    "check",
  );
  view.append(
    el("label", "mail-field filter-name", "Filter name", name),
    editor.element,
    div(
      "actions plan-save",
      note,
      btn("Cancel", () => filterLibrary()),
      review,
    ),
  );
  name.focus();
}

function saveInlineFilter(Filter, attach) {
  const input = filterNameField();
  const save = btn(
    "Save and link",
    async () => {
      if (!input.reportValidity()) return;
      const Name = input.value.trim();
      const { Filters } = await api("saveAccountFilter", { SavedFilter: { Name, Filter } });
      const added = Filters.find((f) => f.Name === Name);
      $("dialog").close();
      attach(added, Filters);
      notice("Saved " + Name + ". Save the job to keep this link.");
    },
    "primary",
  );
  modal(
    "Save this selection",
    el("p", "filter-private", describeGroup(Filter)),
    el(
      "p",
      "",
      "The new filter will replace these rules in the job editor. Other jobs can reuse it immediately.",
    ),
    el("label", "mail-field", "Filter name", input),
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      save,
    ),
  );
  input.focus();
}
