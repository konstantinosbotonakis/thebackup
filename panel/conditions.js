function restoreConditionsButton() {
  return btn("Restore conditions", manageConditions, "", "check");
}

async function manageConditions() {
  const seq = ++browseID;
  modal("Restore conditions", el("p", "", "Loading server settings…"));
  const result = await api("restoreConditions");
  if (seq !== browseID || !$("dialog").open) return;
  let policy = result.Conditions;
  const impact =
    "Changing the active conditions stops waiting restores that used different terms. Running restores continue.";
  function show(message = "") {
    const rows = div("condition-list conditions-private");
    const items = policy.Items || [];
    const live = items.filter((v) => !v.Disabled).length;
    for (const [index, item] of items.entries()) {
      const action = (title, run) => {
        const b = btn(title, run);
        b.setAttribute("aria-label", title + " condition " + (index + 1));
        return b;
      };
      rows.append(
        div(
          "condition-row",
          el(
            "small",
            item.Disabled ? "muted" : "ok",
            "Condition " + (index + 1) + " · " + (item.Disabled ? "Disabled" : "Enabled"),
          ),
          el("div", "condition-text", item.Text),
          div(
            "actions",
            action("Edit", () => edit(item)),
            action(item.Disabled ? "Enable" : "Disable", () => confirmChange(item, false)),
            action("Remove", () => confirmChange(item, true)),
          ),
        ),
      );
    }
    const note = el("p", "ok", message);
    note.setAttribute("role", "status");
    const add = btn("Add condition", () => edit(), "primary", "plus");
    add.disabled = items.length >= 24;
    modal(
      "Restore conditions",
      el(
        "p",
        "",
        "All accounts on this server · " +
          live +
          " enabled" +
          (policy.ActiveVersion ? " · Version " + policy.ActiveVersion.slice(0, 12) : ""),
      ),
      el(
        "p",
        "",
        "Administrators, resellers and account users must accept every enabled condition before a restore or undo. Previews and downloads stay available.",
      ),
      note,
      items.length
        ? rows
        : el("p", "condition-empty", "No conditions yet. Restores use the usual confirmation."),
      ...(add.disabled ? [el("p", "", "Remove a condition before adding another. The limit is 24.")] : []),
      div(
        "actions condition-actions",
        btn("Done", () => $("dialog").close()),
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
      if (e.status === 409) error.append(btn("Reload conditions", manageConditions, "link"));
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
    text.setAttribute("aria-label", "Condition text");
    text.setAttribute("aria-describedby", "condition-length");
    const counter = el("small", "muted");
    counter.id = "condition-length";
    const enabled = el("input", "");
    enabled.type = "checkbox";
    enabled.checked = !item?.Disabled;
    const error = feedback();
    const commit = btn(
      "Save condition",
      async () => {
        if (!text.reportValidity()) return;
        await save(
          { ID: item?.ID || "", Text: text.value.trim(), Disabled: !enabled.checked },
          false,
          "Condition saved.",
          error,
        );
      },
      "primary",
    );
    function update() {
      const n = [...text.value.trim()].length;
      counter.textContent = n.toLocaleString() + " of 1,000 characters";
      text.setCustomValidity(
        !n ? "Enter a condition." : n > 1000 ? "Shorten the condition to 1,000 characters." : "",
      );
      commit.disabled = !n || n > 1000;
    }
    text.oninput = update;
    update();
    modal(
      item ? "Edit condition" : "Add condition",
      el("p", "", "All accounts on this server"),
      el("label", "condition-editor conditions-private", "Condition text", text, counter),
      el("label", "condition-check", enabled, "Require acceptance before restores and undo"),
      el("p", "muted", impact),
      error,
      div(
        "actions condition-actions",
        btn("Cancel", () => show()),
        commit,
      ),
    );
    text.focus();
  }
  function confirmChange(item, remove) {
    const verb = remove ? "Remove" : item.Disabled ? "Enable" : "Disable";
    const error = feedback();
    modal(
      verb + " condition?",
      el("p", "", "All accounts on this server"),
      el("div", "condition-sample condition-text conditions-private", item.Text),
      ...(remove && item.Disabled ? [] : [el("p", "", impact)]),
      error,
      div(
        "actions condition-actions",
        btn("Cancel", () => show()),
        btn(
          verb + " condition",
          () =>
            save(
              remove ? { ID: item.ID } : { ...item, Disabled: !item.Disabled },
              remove,
              remove ? "Condition removed." : item.Disabled ? "Condition enabled." : "Condition disabled.",
              error,
            ),
          "primary",
        ),
      ),
    );
  }
  show();
}

function confirmConditions(account, action, data, review) {
  const checks = [];
  const list = div("condition-list conditions-private");
  const count = el("span", "muted");
  count.setAttribute("role", "status");
  const submitReview = btn(
    action.startsWith("undo") ? "Accept and undo" : "Accept and restore",
    async () => {
      if (active?.Name !== account || !checks.every((input) => input.checked)) return;
      return submit(action, {
        ...data,
        Acceptance: { Ticket: review.Ticket, Accepted: review.Items.map((item) => item.ID) },
      });
    },
    "primary",
    "check",
  );
  function update() {
    const n = checks.filter((input) => input.checked).length;
    count.textContent = n + " of " + checks.length + " accepted";
    submitReview.disabled = !checks.length || n !== checks.length;
  }
  for (const item of review.Items) {
    const check = el("input", "");
    check.type = "checkbox";
    check.onchange = update;
    checks.push(check);
    list.append(el("label", "condition-check", check, el("span", "condition-text", item.Text)));
  }
  update();
  const target = [data.Path, data.Target].filter(Boolean).join(" → ");
  modal(
    "Restore conditions",
    el("p", "condition-text", account + " · " + labels[action]),
    ...(target ? [el("code", "condition-target", target)] : []),
    el(
      "p",
      "",
      "Select each condition to accept it for this request. This review expires on " +
        when(review.Expires) +
        ".",
    ),
    list,
    div(
      "actions condition-actions",
      count,
      btn("Cancel", () => $("dialog").close()),
      submitReview,
    ),
  );
}

function conditionReceipt(job) {
  const { Count, Role, Version } = job.Conditions;
  return el(
    "small",
    "",
    Role +
      " accepted " +
      Count +
      (Count === 1 ? " condition" : " conditions") +
      " · Version " +
      Version.slice(0, 12),
  );
}
