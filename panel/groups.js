const groupFields = {
  account: ["Account name", "alice, bob"],
  owner: ["Owner", "root, partner"],
  package: ["Hosting package", "shop, blog"],
  domain: ["Primary domain", "shop.example.test"],
  tag: ["Account tag", "priority, retail"],
  range: ["First character", "a-f"],
  regex: ["Name expression", "^shop[0-9]+$"],
  disk: ["Local disk use", "Bytes, e.g. 1073741824"],
  inodes: ["Local inode count", "e.g. 100000"],
};
const groupStatuses = {
  active: "Active accounts",
  suspended: "Suspended accounts",
  any: "Active and suspended accounts",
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
    "Account tags for " + target,
    el("p", "", "Separate tags with commas. Shared jobs use these tags on their next run."),
    el("label", "tag-input", "Tags", tags),
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      btn(
        "Save tags",
        async () => {
          await api("accountTags", { Tags: splitValues(tags.value) }, target);
          $("dialog").close();
          await load(target, "plans");
          notice("Account tags saved.");
        },
        "primary",
      ),
    ),
  );
}

function showMembers(preview, library = false) {
  const list = div("group-members");
  const count = preview.Members?.length || 0;
  list.append(el("strong", "", count + " matching " + (count === 1 ? "account" : "accounts")));
  if (preview.Unavailable?.length)
    list.append(
      el(
        "p",
        "bad",
        "Could not verify " + preview.Unavailable.join(", ") + ". These accounts will be skipped.",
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
                    ? " · Not enrolled"
                    : " · New repository"
                  : m.Suspended
                    ? " · Suspended"
                    : ""),
            ),
            el("small", "", [m.Domain, m.Owner, m.Package, ...(m.Tags || [])].filter(Boolean).join(" · ")),
          ),
        ),
      );
    }
    if (cursor < count) {
      const next = btn(
        "Show more accounts",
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
  destination.append(new Option("Only enrolled accounts", ""));
  const warning = el("p", "muted");
  const enrol = div("group-enrol", el("label", "", "New matches", destination), warning);
  let profiles = {};
  if (group.Enrol) destination.append(new Option(group.Enrol, group.Enrol, true, true));
  destination.disabled = true;
  if (!definition)
    api("groupProfiles")
      .then(({ GroupProfiles }) => {
        profiles = GroupProfiles;
        destination.replaceChildren(new Option("Only enrolled accounts", ""));
        for (const label of Object.keys(profiles).sort())
          destination.append(new Option("Enrol automatically · " + label, label));
        if (group.Enrol && profiles[group.Enrol] !== group.Profile) {
          destination.append(new Option("Choose a destination again", "stale-profile"));
          destination.value = "stale-profile";
        } else destination.value = group.Enrol || "";
        destination.disabled = false;
        changed();
      })
      .catch(() => {
        warning.textContent =
          "Storage profiles unavailable. " +
          (group.Enrol ? "Refresh before changing automatic enrolment." : "New accounts will stay excluded.");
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
          ? "This profile changed. Review the destination before saving."
          : destination.value
            ? "Each new active match gets a separate repository and key. Reseller access stays off. Update the recovery vault after enrolment." +
              (destination.value === "local" ? " This destination is on the same server." : "")
            : "";
    rows.hidden = addRow.hidden = all.checked;
    for (const [row, items] of rules) {
      row.querySelector("legend").textContent =
        row === rows.firstChild ? "Match any of these rules" : "And match any of these rules";
      for (const field of items.values()) field.remove.disabled = rules.size === 1 && items.size === 1;
    }
  }
  function add(items = [{}]) {
    const row = el("fieldset", "group-row", el("legend", ""));
    const options = new Map();
    rules.set(row, options);
    const more = btn("Or add a rule", () => rule({}), "link", "plus");
    row.append(more);
    rows.append(row);
    function rule(data) {
      const field = groupSelect(
        {
          ...Object.fromEntries(Object.entries(groupFields).map(([k, v]) => [k, v[0]])),
          ...(!definition && library.length ? { saved: "Saved filter" } : {}),
        },
        data.Field || "owner",
      );
      const action = groupSelect(
        { include: "Include", exclude: "Exclude" },
        data.Exclude ? "exclude" : "include",
      );
      const value = el("input", "");
      value.required = true;
      value.value = data.Values?.join(", ") || "";
      value.spellcheck = false;
      const hint = el("small", "muted");
      const saved = el("select", "");
      saved.append(new Option("Choose a filter", ""));
      for (const f of library) saved.append(new Option(f.Name, f.ID));
      if (data.Field === "saved") saved.value = data.Values[0];
      saved.required = true;
      const textInput = el("label", "", "Value", value);
      const linkedInput = el("label", "", "Saved selection", saved);
      saved.onchange = sync;
      function sync() {
        const linked = field.value === "saved";
        textInput.hidden = linked;
        linkedInput.hidden = !linked;
        if (linked) {
          action.options[0].textContent = "Include";
          action.options[1].textContent = "Exclude";
          const entry = library.find((f) => f.ID === saved.value);
          hint.textContent = entry
            ? describeGroup(entry.Filter)
            : "Choose a filter from the account library.";
          return;
        }
        const count = ["disk", "inodes"].includes(field.value);
        action.options[0].textContent = count ? "At most" : "Include";
        action.options[1].textContent = count ? "More than" : "Exclude";
        value.type = count ? "number" : "text";
        value.min = "1";
        value.max = String(2 ** 52);
        value.placeholder = groupFields[field.value][1];
        hint.textContent = count
          ? (field.value === "disk" ? "Use bytes. " : "") +
            "Unavailable or zero usage cannot confirm this rule."
          : field.value === "regex"
            ? "RE2 expression on account names. Use ^ and $ for an exact match."
            : field.value === "range"
              ? "Enter a range such as a-f."
              : "Separate exact values with commas.";
      }
      field.onchange = () => {
        value.value = "";
        sync();
      };
      sync();
      const remove = btn(
        "Remove",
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
        el("label", "", "Filter", field),
        el("label", "", "Condition", action),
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
            !Values.length || Values.some((v) => !v.trim()) ? "Enter a value for this rule." : "",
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
  const addRow = btn("Add AND group", () => add(), "", "plus");
  if (initial?.Rows?.length) for (const row of initial.Rows) add(row);
  else add();
  function enrolment() {
    const Enrol = enrol.hidden ? "" : destination.value;
    return { Enrol, Profile: profiles[Enrol] || "" };
  }
  function read() {
    if (!enrol.hidden && destination.value && !profiles[destination.value]) {
      warning.textContent = "Select a current storage profile before continuing.";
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
    "Preview accounts",
    async () => {
      const Filter = read();
      if (!Filter) return;
      const seq = ++generation;
      info.replaceChildren("Checking cPanel accounts…");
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
      info.replaceChildren(
        el("p", "bad", "This selection already uses a saved filter. Edit it in Account filters."),
      );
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
        ? "Account selection"
        : group.Clone
          ? "Which accounts to clone"
          : "Which accounts to back up",
    ),
    el(
      "p",
      "muted",
      definition
        ? "This selection can be reused across shared jobs. Rules on the same row are alternatives. Every group must match."
        : "Each run checks current cPanel records. The account status applies alongside any saved filters.",
    ),
    div(
      "group-status",
      el("label", "", "Account status", status),
      el("label", "", all, "Include every account with this status"),
    ),
    enrol,
    rows,
    div("actions", addRow, ...(definition ? [] : [btn("Save as filter", saveSelection), preview])),
    info,
  );
  element.oninput = element.onchange = changed;
  changed();
  return { element, read, enrolment };
}

async function saveGroup(Group, Confirmation) {
  if (Group.Clone && !Group.Plan.Disabled && !Confirmation)
    return confirmClone(Group, false, (peer) => saveGroup(Group, peer));
  await api("saveGroup", { Confirmation, Group: { ...Group, Report: undefined } });
  $("dialog").close();
  await load(active?.Name, "plans");
  notice(Group.Clone ? "Clone job saved." : "Shared job saved.");
}

async function reviewGroup(g) {
  notice();
  const seq = ++browseID;
  modal("Matching accounts", el("p", "", "Checking current account details…"));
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
  if (g.Clone && !g.Plan.Disabled && preview.Members?.length) {
    confirmClone(
      g,
      true,
      async (Confirmation) => {
        const { Batch } = await api("runGroup", { Group, Approval: preview.Approval, Confirmation });
        const failed = Batch.filter((item) => !item.Queued);
        modal(
          "Clone job",
          el(
            "p",
            "",
            Batch.length -
              failed.length +
              " of " +
              Batch.length +
              " accounts queued for " +
              g.Clone.Peer +
              ".",
          ),
          ...failed.map((item) => el("p", "bad", item.Account + " · " + item.Reason)),
          btn("View queue", async () => {
            $("dialog").close();
            await load(active?.Name, "queue");
          }),
        );
      },
      preview,
    );
    return;
  }
  const actions = div(
    "actions",
    btn("Close", () => $("dialog").close()),
  );
  if (!g.Plan.Disabled && preview.Members?.length)
    actions.append(
      btn(
        "Start backups",
        async () => {
          const { Batch } = await api("runGroup", { Group, Approval: preview.Approval });
          const failed = Batch.filter((item) => !item.Queued);
          modal(
            "Shared job",
            el("p", "", Batch.length - failed.length + " of " + Batch.length + " backups queued."),
            ...failed.map((item) => el("p", "bad", item.Account + " · " + item.Reason)),
            btn("View queue", async () => {
              $("dialog").close();
              await load(active?.Name, "queue");
            }),
          );
        },
        "primary",
      ),
    );
  modal(
    g.Plan.Name,
    el(
      "p",
      "",
      g.Clone
        ? cloneDescription(g.Clone)
        : describeScope(g.Plan) + " · " + (g.Plan.Disabled ? "Paused" : "Uses the saved retention limits."),
    ),
    ...(preview.Members?.some((m) => m.New)
      ? [
          el(
            "p",
            "",
            "This run creates a separate repository for each new match on " +
              g.Enrol +
              ". Update the recovery vault afterwards.",
          ),
        ]
      : []),
    showMembers(preview),
    actions,
  );
}

function removeGroup(g) {
  modal(
    "Remove " + g.Plan.Name + "?",
    el(
      "p",
      "",
      g.Clone
        ? "This stops waiting and future runs. Accounts and data on the destination stay in place."
        : "This stops future runs and prevents waiting captures from starting. Existing backups stay in each account’s storage.",
    ),
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      btn(
        "Remove shared job",
        async () => {
          await api("removeGroup", { Group: { Plan: { ID: g.Plan.ID }, Version: g.Version } });
          $("dialog").close();
          await load(active?.Name, "plans");
          notice("Shared job removed.");
        },
        "bad",
      ),
    ),
  );
}

function describeGroup(filter, library = []) {
  if (filter.All) return groupStatuses[filter.Status] + " · No additional filters";
  const rows = filter.Rows.map((row) => {
    const choices = row.map((rule) => {
      if (rule.Field === "saved") {
        const entry = library.find((f) => f.ID === rule.Values[0]);
        return (rule.Exclude ? "Exclude " : "Include ") + (entry?.Name || "unavailable filter");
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
    return choices.length === 1 ? choices[0] : "(" + choices.join(" or ") + ")";
  });
  return groupStatuses[filter.Status] + " · " + rows.join(" and ");
}

async function sharedJobs(container) {
  const { Groups = [], Filters = [] } = await api("groupJobs");
  if (!container.isConnected) return;
  container.replaceChildren();
  if (!Groups.length)
    container.append(
      div(
        "row",
        el("p", "muted", "Create a shared job to back up accounts by owner, package, tag or usage."),
      ),
    );
  for (const g of Groups) {
    const { Plan: p, Filter: f, Report: r } = g;
    const details = div(
      "grow",
      el("strong", "", p.Name),
      el("small", "", describeGroup(f, Filters)),
      el("small", g.Clone ? "scope-label" : "", g.Clone ? cloneDescription(g.Clone) : describeScope(p)),
      el("small", "", p.Times?.map(describeTime).join(" · ") || "Manual only"),
    );
    if (describeMonitor(p.Monitor)) details.append(el("small", "muted", describeMonitor(p.Monitor)));
    if (g.Enrol) details.append(el("small", "", "Enrol new matches on " + g.Enrol));
    if (p.Disabled) details.append(el("strong", "bad", "Paused"));
    if (r) {
      details.append(
        el("small", "", "Last run " + when(r.Time) + " · " + r.Queued + " of " + r.Matched + " queued"),
      );
      if (r.Enrolled?.length)
        details.append(
          el(
            "small",
            "scope-label",
            "New repositories for " + r.Enrolled.join(", ") + ". Update the recovery vault.",
          ),
        );
      if (r.Unavailable?.length)
        details.append(el("small", "bad", "Could not verify " + r.Unavailable.join(", ")));
      if (r.Busy?.length) details.append(el("small", "bad", "Not queued · " + r.Busy.join(", ")));
    }
    container.append(
      div(
        "row",
        details,
        div(
          "actions",
          btn(p.Disabled ? "Preview accounts" : "Review and run", () => reviewGroup(g)),
          btn("Edit", () => (g.Clone ? editClone(g, Filters) : editPlan(p, g, Filters))),
          btn("Duplicate", () => duplicatePlan(p, g, Filters)),
          btn(p.Disabled ? "Resume" : "Pause", () => {
            const save = () => saveGroup({ ...g, Plan: { ...p, Disabled: !p.Disabled } });
            return p.Disabled ? saveWithRetention(p.Retention, p.Name, save, true) : save();
          }),
          btn("Remove", () => removeGroup(g), "link bad"),
        ),
      ),
    );
  }
}
