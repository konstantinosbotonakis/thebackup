function describeDatabaseRule(rule) {
  if (!rule) return "";
  const parts = [];
  if (rule.Mode !== "all") parts.push(rule.Names.length + (rule.Mode === "only" ? " selected" : " excluded"));
  if (rule.MaxMiB) parts.push("up to " + rule.MaxMiB.toLocaleString() + " MiB each");
  return " (" + parts.join(", ") + ")";
}

function databaseRules(engine, initial, shared = false) {
  const account = active?.Name;
  const title = partLabels[engine];
  const mode = el("select", "");
  mode.append(
    new Option("All databases", "all"),
    new Option("Only selected", "only"),
    new Option("All except selected", "except"),
  );
  mode.value = initial?.Mode || "all";
  const limit = el("input", "");
  limit.type = "number";
  limit.min = "0";
  limit.max = String(2 ** 40);
  limit.placeholder = "No limit";
  limit.value = initial?.MaxMiB || "";
  if (shared) {
    const suffix = el("input", "");
    suffix.value = initial?.Names?.join(", ") || "";
    suffix.placeholder = "store, reports";
    const field = el("label", "path-field", "Database names without account prefixes", suffix);
    const note = el(
      "p",
      "muted",
      "TheBackup adds each account’s cPanel prefix. Missing required databases stop that account’s backup.",
    );
    const element = el(
      "fieldset",
      "database-rule",
      el("legend", "", title),
      el("label", "path-field", "Include", mode),
      field,
      note,
      el("label", "path-field", "Maximum size per database (MiB)", limit),
    );
    mode.onchange = () => {
      field.hidden = note.hidden = mode.value === "all";
    };
    mode.onchange();
    return {
      element,
      show(visible) {
        element.hidden = !visible;
      },
      read() {
        if (element.hidden) return null;
        if (!limit.reportValidity()) return;
        const Names = field.hidden ? [] : splitValues(suffix.value);
        if (!field.hidden) {
          suffix.setCustomValidity(!Names.length ? "Enter a database name." : "");
          if (!suffix.reportValidity()) return;
        }
        const MaxMiB = Number(limit.value);
        return !Names.length && !MaxMiB ? null : { Mode: mode.value, Names, MaxMiB };
      },
    };
  }
  const search = el("input", "");
  search.type = "search";
  search.placeholder = "Find a database";
  search.setAttribute("aria-label", "Find a " + title + " database");
  const names = new Set(initial?.Names);
  const list = div("database-choices");
  const chooser = div("database-chooser", search, list);
  const status = el("p", "muted");
  status.setAttribute("role", "status");
  status.id = engine + "-selection";
  for (const field of [mode, limit, search]) field.setAttribute("aria-describedby", status.id);
  const refresh = btn("Refresh list", loadRows, "link");
  const element = el(
    "fieldset",
    "database-rule",
    el("legend", "", title),
    el("label", "path-field", "Include", mode),
    el("label", "path-field", "Maximum size per database (MiB)", limit),
    chooser,
    status,
    refresh,
  );
  let rows,
    loading = false,
    failure = "";
  function filtered() {
    return mode.value !== "all" || Number(limit.value) > 0;
  }
  function preview() {
    const named = mode.value !== "all";
    chooser.hidden = !named;
    refresh.hidden = !filtered() || loading;
    status.className = "muted";
    let problem = "";
    if (!filtered()) status.textContent = "Includes current and future databases of this type.";
    else if (loading) status.textContent = problem = "Reading this account’s databases…";
    else {
      const cap = Number(limit.value) * 1048576;
      const candidates =
        rows?.filter(({ Name }) => !named || names.has(Name) === (mode.value === "only")) || [];
      const count = candidates.filter(({ Bytes }) => !cap || (Bytes != null && Bytes <= cap)).length;
      if (failure) problem = failure;
      else if (!rows?.length) problem = "No databases found on this account.";
      else if (named && !names.size)
        problem =
          mode.value === "only"
            ? "Select at least one database to include."
            : "Select at least one database to exclude.";
      else if (named && rows.filter((row) => names.has(row.Name)).length !== names.size)
        problem = "Uncheck names marked unavailable or refresh the list.";
      else if (cap && candidates.some((row) => row.Bytes == null))
        problem = "A size is unknown. Refresh the list or clear the size limit.";
      else if (!count) problem = "These rules leave no databases to back up.";
      status.className = problem ? "bad" : "scope-label";
      status.textContent =
        problem ||
        count +
          " of " +
          rows.length +
          " included now. " +
          (mode.value === "only" ? "New databases stay excluded." : "New databases follow these rules.");
    }
    return problem;
  }
  function draw() {
    const choices = new Map((rows || []).map((row) => [row.Name, row]));
    for (const name of names) if (!choices.has(name)) choices.set(name, null);
    list.replaceChildren();
    for (const [name, row] of choices) {
      if (!name.toLowerCase().includes(search.value.trim().toLowerCase())) continue;
      const check = el("input", "");
      check.type = "checkbox";
      check.setAttribute("aria-describedby", status.id);
      check.checked = names.has(name);
      check.onchange = () => {
        if (check.checked) names.add(name);
        else names.delete(name);
        preview();
      };
      list.append(
        el(
          "label",
          "",
          check,
          el("span", "", name),
          el(
            "small",
            row ? "" : "bad",
            !row ? "Unavailable" : row.Bytes == null ? "Size unknown" : bytes(row.Bytes),
          ),
        ),
      );
    }
    if (choices.size && !list.childElementCount) list.append(el("p", "muted", "No matching names."));
  }
  async function loadRows() {
    if (loading) return;
    loading = true;
    preview();
    try {
      const result = await api("databaseInventory", { Engine: engine }, account);
      rows = result.Databases || [];
      failure = "";
    } catch (e) {
      failure = e.message;
    } finally {
      loading = false;
      draw();
      preview();
    }
  }
  function update() {
    if (!element.hidden && filtered() && !rows && !failure && !loading) loadRows();
    else preview();
  }
  mode.onchange = limit.oninput = update;
  search.oninput = draw;
  return {
    element,
    show(visible) {
      element.hidden = !visible;
      if (visible) update();
    },
    read() {
      if (element.hidden) return null;
      if (!limit.reportValidity()) return;
      if (!filtered()) return null;
      if (preview()) {
        search.value = "";
        draw();
        const focus = chooser.hidden
          ? limit
          : list.querySelector("input:checked") || list.querySelector("input") || mode;
        focus.focus();
        return;
      }
      return { Mode: mode.value, Names: mode.value === "all" ? [] : [...names], MaxMiB: Number(limit.value) };
    },
  };
}
