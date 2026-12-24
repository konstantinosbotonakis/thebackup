const mailRuleKinds = [
  ["defaultAddresses", "Defaults", "Mail sent to an address that has no mailbox"],
  ["globalFilters", "Global", "Filters for incoming mail across this account"],
  ["mailboxFilters", "Mailbox", "Filters for individual mailboxes"],
];

function mailRuleChoice(point) {
  let available = mailRuleKinds.filter(
    ([, flag]) => point.MailRules?.[flag] && (isAdmin() || state.MailRules?.[flag]),
  );
  if (!available.length) return [];
  const account = active.Name;
  async function choose() {
    if (!isAdmin()) {
      const seq = ++browseID;
      modal("Mail rules", el("p", "routing-private", "Checking your current permissions…"));
      const details = await api("status", {}, account);
      if (!$("dialog").open || active?.Name !== account || seq !== browseID) return;
      const fresh = details.State?.Points?.find((p) => p.ID === point.ID);
      const allowed = mailRuleKinds.filter(
        ([, flag]) => fresh?.MailRules?.[flag] && details.State?.MailRules?.[flag],
      );
      if (allowed.length !== available.length || allowed.some((kind, i) => kind !== available[i])) {
        available = allowed;
        await load(account, "history");
        if (!$("dialog").open || seq !== browseID || active?.Name !== account) return;
      }
    }
    modal(
      "Mail rules",
      el("p", "routing-private", active.Name, " · ", when(point.Time)),
      ...(!available.length
        ? [el("p", "muted", "There are no mail rules available with your current permissions.")]
        : []),
      ...available.map(([kind, , note]) =>
        div(
          "restore-choice",
          el("p", "muted", note),
          btn(partLabels[kind], () => reviewMailRules(point, kind, false, choose), "", "arrow"),
        ),
      ),
    );
  }
  return [{ title: "Mail rules", note: "Default addresses and filters", symbol: "mail", run: choose }];
}

function rulePermissions() {
  const fields = {};
  const items = mailRuleKinds.map(([kind, flag]) => {
    const input = el("input", "");
    input.type = "checkbox";
    input.checked = !!state.MailRules?.[flag];
    fields[flag] = input;
    return el("label", "", input, "Allow recovery of " + partLabels[kind].toLowerCase());
  });
  return { items, read: () => Object.fromEntries(Object.entries(fields).map(([k, v]) => [k, v.checked])) };
}

function defaultDescription(rule) {
  switch (rule.Method) {
    case "system":
      return "Deliver to the system inbox";
    case "blackhole":
      return "Discard without notifying the sender";
    case "fail":
      return "Reject mail" + (rule.Destination ? " · " + rule.Destination : "");
    case "fwd":
      return "Forward to " + rule.Destination;
  }
}
function filterDescription(rule) {
  const fields = {
    "$header_subject:": "Subject",
    "$header_to:": "To",
    "$header_from:": "From",
    "$reply_address:": "Reply address",
    $message_body: "Message body",
    $message_headers: "Headers",
    "$h_x-Spam-Bar:": "Spam level",
    "$h_x-Spam-Score:": "Spam score",
    "$h_X-Spam-Status:": "Spam status",
    "$h_List-Id:": "List ID",
  };
  const test = rule.Rules.map((r) =>
    [fields[r.Part] || r.Part, r.Match, "“" + r.Val + "”", r.Opt?.toUpperCase()].filter(Boolean).join(" "),
  ).join(" ");
  const actions = rule.Actions.map((a) => {
    switch (a.Action) {
      case "deliver":
        return "Deliver to " + a.Dest;
      case "finish":
        return "Stop processing";
      case "save":
        return "Discard message";
      case "fail":
        return "Reject message" + (a.Dest ? " · " + a.Dest : "");
    }
  }).join(" · ");
  return [test, actions];
}
function mailRuleDetail(row, undo) {
  const rule = row.Saved;
  const info = div("forward-path", el("strong", "", rule.Name || rule.Scope));
  if (rule.Name) {
    const [test, actions] = filterDescription(rule);
    info.append(
      el("small", "", rule.Scope + (undo ? "" : " · Saved order " + row.Position)),
      el("small", "", "If " + test),
      el("span", "", icon("arrow"), actions),
    );
    if (row.Current && row.Issue !== "Already active")
      info.append(el("small", "", "Current · " + filterDescription(row.Current).join(" → ")));
  } else {
    if (row.Current) info.append(el("small", "", "Current · " + defaultDescription(row.Current)));
    info.append(
      el("span", "", icon("arrow"), (undo ? "Return to · " : "Saved · ") + defaultDescription(rule)),
    );
  }
  if (row.Issue) info.append(el("small", "muted", row.Issue));
  else if (row.External || row.Loss) {
    info.append(
      el(
        "small",
        "forward-impact",
        [row.External ? "Outside this account" : "", row.Loss ? "May stop delivery" : ""]
          .filter(Boolean)
          .join(" · "),
      ),
    );
  }
  return info;
}

async function reviewMailRules(source, kind, undo = false, back) {
  const seq = ++browseID,
    account = active.Name,
    ID = source.ID;
  const current = () => seq === browseID && active?.Name === account && $("dialog").open;
  const title = partLabels[kind],
    defaults = kind === "defaultAddresses";
  modal(title, el("p", "routing-private", "Checking live settings and account ownership…"));
  let review;
  try {
    const result = await api(undo ? "routingUndoReview" : "routingReview", { ID, Routing: { Kind: kind } });
    review = result.Routing;
  } catch (error) {
    if (!current()) return;
    if (error.status === 403 && active.Role === "Account") {
      $("dialog").close();
      await load(account, tab);
      notice(
        "This mail rule is no longer available. Check your permissions and email features in cPanel.",
        true,
      );
      return;
    }
    throw error;
  }
  if (!current()) return;
  const rows = review.Rows || [];
  const selected = new Set();
  const context = () =>
    el("p", "routing-private", account + " · " + when(undo ? source.Finished : source.Time));
  const skipped = () =>
    review.Skipped
      ? [
          el(
            "p",
            "muted",
            review.Skipped +
              " disabled or unsupported " +
              (review.Skipped === 1 ? "rule needs" : "rules need") +
              " manual review in cPanel.",
          ),
        ]
      : [];
  const search = el("input", "");
  search.type = "search";
  search.placeholder = defaults ? "Find a domain or recipient" : "Find a filter, mailbox or phrase";
  search.setAttribute("aria-label", search.placeholder);
  const scope = groupSelect(
    {
      all: "All rules",
      available: "Available to restore",
      external: "External recipients",
      loss: "May stop delivery",
    },
    "all",
  );
  scope.setAttribute("aria-label", "Show mail rules");
  const list = div("forward-list");
  const count = el("small", "muted");
  count.setAttribute("role", "status");
  const next = btn("Review changes", confirm, "primary", "arrow");
  const clear = btn(
    "Clear selection",
    () => {
      selected.clear();
      draw();
    },
    "link",
  );
  const keys = rows.map(({ Saved: r }) =>
    [r.Scope, r.Name, ...(r.Name ? filterDescription(r) : [defaultDescription(r)])].join(" ").toLowerCase(),
  );
  let limit = 50;
  function update() {
    count.textContent = selected.size + " selected · Up to 32";
    next.disabled = selected.size === 0 || selected.size > 32;
    clear.hidden = !selected.size;
  }
  function draw() {
    const query = search.value.toLowerCase().trim();
    let total = 0;
    list.replaceChildren();
    rows.forEach((row, i) => {
      if (
        !keys[i].includes(query) ||
        (scope.value === "available" && row.Issue) ||
        (scope.value === "external" && !row.External) ||
        (scope.value === "loss" && !row.Loss)
      )
        return;
      if (++total > limit) return;
      const box = el("input", "");
      box.type = "checkbox";
      box.checked = selected.has(i);
      box.disabled = !!row.Issue;
      box.onchange = () => {
        if (box.checked) selected.add(i);
        else selected.delete(i);
        update();
      };
      list.append(el("label", "forward-item", box, mailRuleDetail(row, false)));
    });
    if (!total) list.append(el("p", "", "No matching mail rules."));
    if (total > limit)
      list.append(
        btn(
          "Show more",
          () => {
            limit += 50;
            draw();
          },
          "link",
        ),
      );
    update();
  }
  function show() {
    modal(
      title,
      context(),
      el(
        "p",
        "",
        defaults
          ? "Choose which domains should use their saved default addresses. Existing mailboxes keep receiving their own mail."
          : "Missing filters will follow the current filters in the order shown. Existing filters stay in place.",
      ),
      div("forward-search", search, scope),
      list,
      ...skipped(),
      div("actions forward-actions", btn("Back", back, "link"), count, clear, next),
    );
    draw();
  }
  function confirm() {
    const indices = undo ? rows.map((_, i) => i) : [...selected].sort((a, b) => a - b);
    const chosen = indices.map((i) => rows[i]);
    if (!chosen.length || chosen.some((row) => row.Issue)) {
      modal(
        title,
        context(),
        el("p", "bad", "These rules can no longer be changed safely. Check the current settings in cPanel."),
      );
      return;
    }
    const fields = Object.entries({
      Replace: "Replace the current default addresses for these domains.",
      External: "I trust the external recipients to receive future mail.",
      Loss: "I understand that these rules may reject, discard or stop processing messages.",
    }).filter(([key]) => chosen.some((row) => row[key]));
    if (!fields.length)
      fields.push([
        "Confirm",
        undo ? "Remove only the filters added by this restore." : "Apply the selected rules to future mail.",
      ]);
    const boxes = [];
    const ready = () => boxes.every((box) => box.checked);
    const apply = btn(
      undo ? "Undo changes" : defaults ? "Replace defaults" : "Add filters",
      () => {
        if (!current() || !ready()) return;
        const Routing = { Kind: kind, Revision: review.Revision, Selected: indices, Confirm: true };
        for (const [key] of fields) Routing[key] = true;
        return submit(undo ? "undoMailRules" : "restoreMailRules", { ID, Routing });
      },
      "primary",
      undo ? "history" : "mail",
    );
    apply.disabled = true;
    const checks = fields.map(([, text]) => {
      const box = el("input", "");
      box.type = "checkbox";
      boxes.push(box);
      box.onchange = () => {
        apply.disabled = !ready();
      };
      return el("label", "restore-option forward-check", box, text);
    });
    modal(
      undo ? "Undo mail rule changes?" : "Review mail rules",
      context(),
      el(
        "p",
        "",
        undo && !defaults
          ? "These filters will be removed. Other filters stay in place."
          : "These changes affect new mail. Undo cannot recall or recover messages already delivered or discarded.",
      ),
      div("forward-list", ...chosen.map((row) => div("forward-confirm", mailRuleDetail(row, undo)))),
      ...checks,
      div(
        "actions forward-actions",
        btn(undo ? "Cancel" : "Go back", undo ? () => $("dialog").close() : show),
        apply,
      ),
    );
  }
  search.oninput = scope.onchange = () => {
    limit = 50;
    draw();
    list.scrollTop = 0;
  };
  if (!rows.length)
    modal(
      title,
      context(),
      el("p", "", "No supported mail rules are available for this account."),
      ...skipped(),
      ...(back ? [btn("Back", back)] : []),
    );
  else if (undo) confirm();
  else show();
}
