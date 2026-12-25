// The part, the name of its permission in the service, and what it holds.
const mailRuleKinds = [
  ["defaultAddresses", "Defaults", t("mail_sent_to_an_address_that")],
  ["globalFilters", "Global", t("filters_for_incoming_mail_across_this")],
  ["mailboxFilters", "Mailbox", t("filters_for_individual_mailboxes")],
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
      modal("mail", t("mail_rules"), el("p", "routing-private", t("checking_your_current_permissions")));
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
      "mail",
      t("mail_rules"),
      el("p", "routing-private modal-note", active.Name, " · ", when(point.Time)),
      ...(!available.length ? [el("p", "muted", t("there_are_no_mail_rules_available"))] : []),
      ...available.map(([kind, , note]) =>
        div(
          "restore-choice",
          el("p", "muted", note),
          btn(partLabels[kind], () => reviewMailRules(point, kind, false, choose), "", "arrow"),
        ),
      ),
    );
  }
  return [{ title: t("mail_rules"), note: t("default_addresses_and_filters"), symbol: "mail", run: choose }];
}

function rulePermissions() {
  const fields = {};
  const items = mailRuleKinds.map(([kind, flag]) => {
    const input = el("input", "");
    input.type = "checkbox";
    input.checked = !!state.MailRules?.[flag];
    fields[flag] = input;
    return el("label", "", input, t("allow_recovery_of", { value: partLabels[kind].toLowerCase() }));
  });
  return { items, read: () => Object.fromEntries(Object.entries(fields).map(([k, v]) => [k, v.checked])) };
}

function defaultDescription(rule) {
  switch (rule.Method) {
    case "system":
      return t("deliver_to_the_system_inbox");
    case "blackhole":
      return t("discard_without_notifying_the_sender");
    case "fail":
      return t("reject_mail") + (rule.Destination ? " · " + rule.Destination : "");
    case "fwd":
      return t("forward_to", { destination: rule.Destination });
  }
}
function filterDescription(rule) {
  const fields = {
    "$header_subject:": t("subject"),
    "$header_to:": t("to"),
    "$header_from:": t("from"),
    "$reply_address:": t("reply_address"),
    $message_body: t("message_body"),
    $message_headers: t("headers"),
    "$h_x-Spam-Bar:": t("spam_level"),
    "$h_x-Spam-Score:": t("spam_score"),
    "$h_X-Spam-Status:": t("spam_status"),
    "$h_List-Id:": t("list_id"),
  };
  const test = rule.Rules.map((r) =>
    [fields[r.Part] || r.Part, said(r.Match), "“" + r.Val + "”", said(r.Opt?.toUpperCase())]
      .filter(Boolean)
      .join(" "),
  ).join(" ");
  const actions = rule.Actions.map((a) => {
    switch (a.Action) {
      case "deliver":
        return t("deliver_to", { dest: a.Dest });
      case "finish":
        return t("stop_processing");
      case "save":
        return t("discard_message");
      case "fail":
        return t("reject_message") + (a.Dest ? " · " + a.Dest : "");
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
      el("small", "", rule.Scope + (undo ? "" : " · " + t("saved_order", { position: row.Position }))),
      el("small", "", t("if", { test })),
      el("span", "", icon("arrow"), actions),
    );
    if (row.Current && row.Issue !== "Already active")
      info.append(el("small", "", t("current") + " · " + filterDescription(row.Current).join(" → ")));
  } else {
    if (row.Current) info.append(el("small", "", t("current") + " · " + defaultDescription(row.Current)));
    info.append(
      el(
        "span",
        "",
        icon("arrow"),
        (undo ? t("return_to") + " · " : t("saved_2") + " · ") + defaultDescription(rule),
      ),
    );
  }
  if (row.Issue) info.append(el("small", "muted", said(row.Issue)));
  else if (row.External || row.Loss) {
    info.append(
      el(
        "small",
        "forward-impact",
        [row.External ? t("outside_this_account") : "", row.Loss ? t("may_stop_delivery") : ""]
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
  modal("mail", title, el("p", "routing-private", t("checking_live_settings_and_account_ownership")));
  let review;
  try {
    const result = await api(undo ? "routingUndoReview" : "routingReview", { ID, Routing: { Kind: kind } });
    review = result.Routing;
  } catch (error) {
    if (!current()) return;
    if (error.status === 403 && active.Role === "Account") {
      $("dialog").close();
      await load(account, tab);
      notice(t("this_mail_rule_is_no_longer"), true);
      return;
    }
    throw error;
  }
  if (!current()) return;
  const rows = review.Rows || [];
  const selected = new Set();
  const context = () =>
    el("p", "routing-private modal-note", account + " · " + when(undo ? source.Finished : source.Time));
  const skipped = () =>
    review.Skipped
      ? [
          el(
            "p",
            "muted",
            review.Skipped === 1
              ? t("disabled_or_unsupported_rule_needs_manual", { skipped: review.Skipped })
              : t("disabled_or_unsupported_rules_need_manual", { skipped: review.Skipped }),
          ),
        ]
      : [];
  const search = el("input", "");
  search.type = "search";
  search.placeholder = defaults ? t("find_a_domain_or_recipient") : t("find_a_filter_mailbox_or_phrase");
  search.setAttribute("aria-label", search.placeholder);
  const scope = groupSelect(
    {
      all: t("all_rules"),
      available: t("available_to_restore"),
      external: t("external_recipients"),
      loss: t("may_stop_delivery"),
    },
    "all",
  );
  scope.setAttribute("aria-label", t("show_mail_rules"));
  const list = div("forward-list");
  const count = el("small", "muted");
  count.setAttribute("role", "status");
  const next = btn(t("review_changes"), confirm, "primary", "arrow");
  const clear = btn(
    t("clear_selection"),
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
    count.textContent = t("selected_2", { count: selected.size }) + " · " + t("up_to_32");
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
    if (!total) list.append(el("p", "", t("no_matching_mail_rules")));
    if (total > limit)
      list.append(
        btn(
          t("show_more"),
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
      "mail",
      title,
      context(),
      el(
        "p",
        "",
        defaults ? t("choose_which_domains_should_use_their") : t("missing_filters_will_follow_the_current"),
      ),
      div("forward-search", search, scope),
      list,
      ...skipped(),
      div("actions forward-actions", btn(t("back"), back, "link"), count, clear, next),
    );
    draw();
  }
  function confirm() {
    const indices = undo ? rows.map((_, i) => i) : [...selected].sort((a, b) => a - b);
    const chosen = indices.map((i) => rows[i]);
    if (!chosen.length || chosen.some((row) => row.Issue)) {
      modal("mail", title, context(), el("p", "bad", t("these_rules_can_no_longer_be")));
      return;
    }
    const fields = Object.entries({
      Replace: t("replace_the_current_default_addresses_for"),
      External: t("i_trust_the_external_recipients_to"),
      Loss: t("i_understand_that_these_rules_may"),
    }).filter(([key]) => chosen.some((row) => row[key]));
    if (!fields.length)
      fields.push([
        "Confirm",
        undo ? t("remove_only_the_filters_added_by") : t("apply_the_selected_rules_to_future"),
      ]);
    const boxes = [];
    const ready = () => boxes.every((box) => box.checked);
    const apply = btn(
      undo ? t("undo_changes") : defaults ? t("replace_defaults") : t("add_filters"),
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
      undo ? "history" : "mail",
      undo ? t("undo_mail_rule_changes_2") : t("review_mail_rules"),
      context(),
      el(
        "p",
        "",
        undo && !defaults
          ? t("these_filters_will_be_removed_other")
          : t("these_changes_affect_new_mail_undo"),
      ),
      div("forward-list", ...chosen.map((row) => div("forward-confirm", mailRuleDetail(row, undo)))),
      ...checks,
      div(
        "actions forward-actions",
        btn(undo ? t("cancel") : t("go_back"), undo ? () => $("dialog").close() : show),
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
      "mail",
      title,
      context(),
      el("p", "", t("no_supported_mail_rules_are_available")),
      ...skipped(),
      ...(back ? [btn(t("back"), back)] : []),
    );
  else if (undo) confirm();
  else show();
}
