function restoreConditionsButton() {
  return btn(t("restore_conditions"), manageConditions, "", "check");
}

async function manageConditions() {
  const seq = ++browseID;
  modal("policy", t("restore_conditions"), el("p", "", t("loading_server_settings")));
  const result = await api("restoreConditions");
  if (seq !== browseID || !$("dialog").open) return;
  let policy = result.Conditions;
  const impact = t("changing_the_active_conditions_stops_waiting");
  function show(message = "") {
    const rows = div("condition-list conditions-private");
    const items = policy.Items || [];
    const live = items.filter((v) => !v.Disabled).length;
    for (const [index, item] of items.entries()) {
      const action = (title, run) => {
        const b = btn(title, run);
        b.setAttribute("aria-label", title + " · " + t("condition_2", { count: index + 1 }));
        return b;
      };
      rows.append(
        div(
          "condition-row",
          el(
            "small",
            item.Disabled ? "muted" : "ok",
            t("condition_2", { count: index + 1 }) + " · " + (item.Disabled ? t("disabled") : t("enabled")),
          ),
          el("div", "condition-text", item.Text),
          div(
            "actions",
            action(t("edit_2"), () => edit(item)),
            action(item.Disabled ? t("enable") : t("disable"), () => confirmChange(item, false)),
            action(t("remove_2"), () => confirmChange(item, true)),
          ),
        ),
      );
    }
    const note = el("p", "ok", message);
    note.setAttribute("role", "status");
    const add = btn(t("add_condition"), () => edit(), "primary", "plus");
    add.disabled = items.length >= 24;
    modal(
      "policy",
      t("restore_conditions"),
      el(
        "p",
        "",
        t("all_accounts_on_this_server") +
          " · " +
          t("enabled_3", { live }) +
          (policy.ActiveVersion
            ? " · " + t("version", { activeVersion: policy.ActiveVersion.slice(0, 12) })
            : ""),
      ),
      el("p", "", t("administrators_resellers_and_account_users_must")),
      note,
      items.length ? rows : el("p", "condition-empty", t("no_conditions_yet_restores_use_the")),
      ...(add.disabled ? [el("p", "", t("remove_a_condition_before_adding_another"))] : []),
      div(
        "actions condition-actions",
        btn(t("done"), () => $("dialog").close()),
        add,
      ),
    );
  }
  async function save(item, remove, message, error) {
    try {
      const answer = await api(remove ? "removeCondition" : "saveCondition", {
        Approval: policy.Revision,
        Condition: item,
      });
      if (seq !== browseID || !$("dialog").open) return;
      policy = answer.Conditions;
      show(message);
    } catch (e) {
      if (seq !== browseID || !$("dialog").open) return;
      error.replaceChildren(e.message);
      if (e.status === 409) error.append(btn(t("reload_conditions"), manageConditions, "link"));
      error.focus();
    }
  }
  function feedback() {
    const node = div("bad condition-error");
    node.setAttribute("role", "alert");
    node.tabIndex = -1;
    return node;
  }
  function edit(item) {
    const text = el("textarea", "");
    text.rows = 5;
    text.required = true;
    text.value = item?.Text || "";
    text.setAttribute("aria-label", t("condition_text"));
    text.setAttribute("aria-describedby", "condition-length");
    const counter = el("small", "muted");
    counter.id = "condition-length";
    const enabled = el("input", "");
    enabled.type = "checkbox";
    enabled.checked = !item?.Disabled;
    const error = feedback();
    const commit = btn(
      t("save_condition"),
      async () => {
        if (!text.reportValidity()) return;
        await save(
          { ID: item?.ID || "", Text: text.value.trim(), Disabled: !enabled.checked },
          false,
          t("condition_saved"),
          error,
        );
      },
      "primary",
    );
    function update() {
      const n = [...text.value.trim()].length;
      counter.textContent = t("of_1_000_characters", { n });
      text.setCustomValidity(
        !n ? t("enter_a_condition") : n > 1000 ? t("shorten_the_condition_to_1_000") : "",
      );
      commit.disabled = !n || n > 1000;
    }
    text.oninput = update;
    update();
    modal(
      "policy",
      item ? t("edit_condition") : t("add_condition"),
      el("p", "", t("all_accounts_on_this_server")),
      el("label", "condition-editor conditions-private", t("condition_text"), text, counter),
      el("label", "condition-check", enabled, t("require_acceptance_before_restores_and_undo")),
      el("p", "muted", impact),
      error,
      div(
        "actions condition-actions",
        btn(t("cancel"), () => show()),
        commit,
      ),
    );
    text.focus();
  }
  function confirmChange(item, remove) {
    const error = feedback();
    modal(
      remove ? "bin" : "policy",
      remove ? t("remove_condition") : item.Disabled ? t("enable_condition") : t("disable_condition"),
      el("p", "", t("all_accounts_on_this_server")),
      el("div", "condition-sample condition-text conditions-private", item.Text),
      ...(remove && item.Disabled ? [] : [el("p", "", impact)]),
      error,
      div(
        "actions condition-actions",
        btn(t("cancel"), () => show()),
        btn(
          remove
            ? t("remove_condition_2")
            : item.Disabled
              ? t("enable_condition_2")
              : t("disable_condition_2"),
          () =>
            save(
              remove ? { ID: item.ID } : { ...item, Disabled: !item.Disabled },
              remove,
              remove
                ? t("condition_removed")
                : item.Disabled
                  ? t("condition_enabled")
                  : t("condition_disabled"),
              error,
            ),
          "primary",
        ),
      ),
    );
  }
  show();
}

// Every condition has its own box. The button works once all are ticked.
function conditionChecks(items, title, accept) {
  const checks = [];
  const list = div("condition-list conditions-private");
  const count = el("span", "muted");
  count.setAttribute("role", "status");
  const button = btn(title, () => checks.every((input) => input.checked) && accept(), "primary", "check");
  function update() {
    const n = checks.filter((input) => input.checked).length;
    count.textContent = t("of_accepted", { n, count: checks.length });
    button.disabled = n !== checks.length;
  }
  for (const item of items) {
    const check = el("input", "");
    check.type = "checkbox";
    check.onchange = update;
    checks.push(check);
    list.append(el("label", "condition-check", check, el("span", "condition-text", item.Text)));
  }
  update();
  return { list, count, button };
}
const accepted = (review) => ({ Ticket: review.Ticket, Accepted: review.Items.map((item) => item.ID) });

function confirmConditions(account, action, data, review) {
  const { list, count, button } = conditionChecks(
    review.Items,
    action.startsWith("undo") ? t("accept_and_undo") : t("accept_and_restore"),
    () => active?.Name === account && submit(action, { ...data, Acceptance: accepted(review) }),
  );
  const target = [data.Path, data.Target].filter(Boolean).join(" → ");
  modal(
    "policy",
    t("restore_conditions"),
    el("p", "condition-text modal-note", account + " · " + labels[action]),
    ...(target ? [el("code", "condition-target", target)] : []),
    el("p", "", t("select_each_condition_to_accept_it", { date: when(review.Expires) })),
    list,
    div(
      "actions condition-actions",
      count,
      btn(t("cancel"), () => $("dialog").close()),
      button,
    ),
  );
}

function conditionReceipt(job) {
  const { Count, Role, Version } = job.Conditions;
  return el(
    "small",
    "",
    t("accepted_conditions", { role: said(Role), count: Count }) +
      " · " +
      t("version_2", { version: Version.slice(0, 12) }),
  );
}
