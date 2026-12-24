function describeDatabaseRule(rule) {
  if (!rule) return "";
  const parts = [];
  if (rule.Mode !== "all")
    parts.push(
      rule.Mode === "only"
        ? t("selected_2", { count: rule.Names.length })
        : t("excluded", { count: rule.Names.length }),
    );
  if (rule.MaxMiB) parts.push(t("up_to_mib_each", { maxMiB: rule.MaxMiB.toLocaleString(locale) }));
  return " (" + parts.join(", ") + ")";
}

function databaseRules(engine, initial, shared = false) {
  const account = active?.Name;
  const title = partLabels[engine];
  const mode = el("select", "");
  mode.append(
    new Option(t("all_databases"), "all"),
    new Option(t("only_selected"), "only"),
    new Option(t("all_except_selected"), "except"),
  );
  mode.value = initial?.Mode || "all";
  const limit = el("input", "");
  limit.type = "number";
  limit.min = "0";
  limit.max = String(2 ** 40);
  limit.placeholder = t("no_limit");
  limit.value = initial?.MaxMiB || "";
  if (shared) {
    const suffix = el("input", "");
    suffix.value = initial?.Names?.join(", ") || "";
    suffix.placeholder = "store, reports";
    const field = el("label", "path-field", t("database_names_without_account_prefixes"), suffix);
    const note = el("p", "muted", t("thebackup_adds_each_accounts_cpanel_prefix"));
    const element = el(
      "fieldset",
      "database-rule",
      el("legend", "", title),
      el("label", "path-field", t("include"), mode),
      field,
      note,
      el("label", "path-field", t("maximum_size_per_database_mib"), limit),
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
          suffix.setCustomValidity(!Names.length ? t("enter_a_database_name") : "");
          if (!suffix.reportValidity()) return;
        }
        const MaxMiB = Number(limit.value);
        return !Names.length && !MaxMiB ? null : { Mode: mode.value, Names, MaxMiB };
      },
    };
  }
  const search = el("input", "");
  search.type = "search";
  search.placeholder = t("find_a_database");
  search.setAttribute("aria-label", t("find_a_database_2", { title }));
  const names = new Set(initial?.Names);
  const list = div("database-choices");
  const chooser = div("database-chooser", search, list);
  const status = el("p", "muted");
  status.setAttribute("role", "status");
  status.id = engine + "-selection";
  for (const field of [mode, limit, search]) field.setAttribute("aria-describedby", status.id);
  const refresh = btn(t("refresh_list"), loadRows, "link");
  const element = el(
    "fieldset",
    "database-rule",
    el("legend", "", title),
    el("label", "path-field", t("include"), mode),
    el("label", "path-field", t("maximum_size_per_database_mib"), limit),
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
    if (!filtered()) status.textContent = t("includes_current_and_future_databases_of");
    else if (loading) status.textContent = problem = t("reading_this_accounts_databases");
    else {
      const cap = Number(limit.value) * 1048576;
      const candidates =
        rows?.filter(({ Name }) => !named || names.has(Name) === (mode.value === "only")) || [];
      const count = candidates.filter(({ Bytes }) => !cap || (Bytes != null && Bytes <= cap)).length;
      if (failure) problem = failure;
      else if (!rows?.length) problem = t("no_databases_found_on_this_account");
      else if (named && !names.size)
        problem =
          mode.value === "only"
            ? t("select_at_least_one_database_to")
            : t("select_at_least_one_database_to_2");
      else if (named && rows.filter((row) => names.has(row.Name)).length !== names.size)
        problem = t("uncheck_names_marked_unavailable_or_refresh");
      else if (cap && candidates.some((row) => row.Bytes == null))
        problem = t("a_size_is_unknown_refresh_the");
      else if (!count) problem = t("these_rules_leave_no_databases_to");
      status.className = problem ? "bad" : "scope-label";
      status.textContent =
        problem ||
        t("of_included_now", { count, count2: rows.length }) +
          " " +
          (mode.value === "only" ? t("new_databases_stay_excluded") : t("new_databases_follow_these_rules"));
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
            !row ? t("unavailable_2") : row.Bytes == null ? t("size_unknown") : bytes(row.Bytes),
          ),
        ),
      );
    }
    if (choices.size && !list.childElementCount) list.append(el("p", "muted", t("no_matching_names")));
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
