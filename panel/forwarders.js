function forwardResult(job) {
  const count = job.Forwarded;
  const until = job.CanUndo
    ? t("undo_until", { date: when(new Date(Date.parse(job.Finished) + 86400000).toISOString()) })
    : "";
  return el(
    "small",
    job.State === "Completed" ? "ok" : "",
    [
      job.Action === "restoreForwarders"
        ? count === 1
          ? t("forwarder_added_and_verified", { count })
          : t("forwarders_added_and_verified", { count })
        : count === 1
          ? t("forwarder_removed_and_verified", { count })
          : t("forwarders_removed_and_verified", { count }),
      until,
    ]
      .filter(Boolean)
      .join(" · "),
  );
}

async function forwardReview(source, undo = false) {
  notice();
  const seq = ++browseID;
  const ID = source.ID;
  const title = undo ? t("undo_forwarding_changes") : t("email_forwarders");
  modal("forward", title, el("p", "", t("checking_live_destinations_and_domain_ownership")));
  const { Forward } = await api(undo ? "forwardUndoReview" : "forwardReview", { ID });
  if (seq !== browseID || !$("dialog").open) return;
  const rows = Forward.Rows || [];
  const context = () =>
    el("p", "forward-private modal-note", active.Name + " · " + when(undo ? source.Finished : source.Time));
  const selected = new Set();
  const search = el("input", "");
  search.type = "search";
  search.placeholder = t("find_an_address_or_domain");
  search.setAttribute("aria-label", search.placeholder);
  const scope = el("select", "");
  scope.setAttribute("aria-label", t("forwarder_type"));
  scope.append(
    new Option(t("all_rules"), "all"),
    new Option(t("available_to_restore"), "available"),
    new Option(t("addresses"), "addresses"),
    new Option(t("domains"), "domains"),
    new Option(t("outside_this_account"), "external"),
  );
  const count = el("small", "muted");
  count.setAttribute("role", "status");
  const list = div("forward-list");
  const next = btn(t("review_changes"), confirm, "primary", "arrow");
  const clear = btn(
    t("clear_selection"),
    () => {
      selected.clear();
      draw();
    },
    "link",
  );
  let limit = 60;
  function route(row) {
    const text = div("forward-path", el("strong", "", row.From), el("span", "", icon("arrow"), row.To));
    if (row.Domain || row.External)
      text.append(
        el(
          "small",
          "forward-impact",
          [row.Domain ? t("entire_domain") : "", row.External ? t("outside_this_account") : ""]
            .filter(Boolean)
            .join(" · "),
        ),
      );
    return text;
  }
  function update() {
    next.disabled = selected.size === 0 || selected.size > 32;
    clear.disabled = selected.size === 0;
    count.textContent =
      t("selected_2", { count: selected.size }) +
      (selected.size > 32 ? " · " + t("select_up_to_32_at_a") : "");
    count.className = selected.size > 32 ? "bad" : "muted";
  }
  function draw() {
    const filter = search.value.toLowerCase().trim();
    list.replaceChildren();
    let matches = 0;
    rows.forEach((row, index) => {
      if (!(row.From + " " + row.To).toLowerCase().includes(filter)) return;
      if (
        (scope.value === "available" && row.Issue) ||
        (scope.value === "domains" && !row.Domain) ||
        (scope.value === "addresses" && row.Domain) ||
        (scope.value === "external" && !row.External)
      )
        return;
      if (++matches > limit) return;
      const check = el("input", "");
      check.type = "checkbox";
      check.checked = selected.has(index);
      check.disabled = !!row.Issue;
      const details = route(row);
      if (row.Issue) details.append(el("small", "muted", said(row.Issue)));
      if (row.Current?.length && row.Issue !== "Already active")
        details.append(
          el(
            "small",
            "muted",
            t("current_destinations") +
              " · " +
              (row.Additional
                ? t("and_more", { current: row.Current.join(", "), additional: row.Additional })
                : row.Current.join(", ") + ""),
          ),
        );
      const line = el("label", "forward-item", check, details);
      check.onchange = () => {
        if (check.checked) selected.add(index);
        else selected.delete(index);
        update();
      };
      list.append(line);
    });
    if (!matches) list.append(el("p", "", t("no_matching_forwarders")));
    if (matches > limit)
      list.append(
        btn(
          t("show_more"),
          () => {
            limit += 60;
            draw();
          },
          "link",
        ),
      );
    update();
  }
  function show() {
    modal(
      "forward",
      title,
      context(),
      el("p", "", t("select_missing_destinations_to_add_current")),
      div("forward-search", search, scope),
      list,
      ...(Forward.Skipped
        ? [el("p", "", t("special_delivery_rules_skipped") + " · " + Forward.Skipped)]
        : []),
      div("actions forward-actions", count, clear, next),
    );
    draw();
  }
  function confirm() {
    const indices = undo ? rows.map((_, i) => i) : [...selected];
    const chosen = indices.map((i) => rows[i]);
    if (!chosen.length || chosen.some((r) => r.Issue)) return;
    const external = !undo && chosen.some((r) => r.External);
    const domain = !undo && chosen.some((r) => r.Domain);
    const acknowledgements = [];
    const submitButton = btn(
      undo ? t("remove_these_forwarders") : t("add_forwarders"),
      () =>
        submit(undo ? "undoForwarders" : "restoreForwarders", {
          ID,
          Forward: {
            Revision: Forward.Revision,
            Selected: indices,
            Confirm: true,
            External: external,
            Domain: domain,
          },
        }),
      "primary",
      undo ? "history" : "forward",
    );
    submitButton.disabled = true;
    function ack(text) {
      const check = el("input", "");
      check.type = "checkbox";
      acknowledgements.push(check);
      check.onchange = () => {
        submitButton.disabled = acknowledgements.some((box) => !box.checked);
      };
      return el("label", "restore-option forward-check", check, text);
    }
    const checks = [];
    if (domain) checks.push(ack(t("i_approve_forwarding_for_the_listed")));
    if (external) checks.push(ack(t("i_trust_the_recipients_outside_this")));
    if (!checks.length)
      checks.push(
        ack(undo ? t("remove_only_the_forwarders_added_by") : t("i_approve_these_destinations_for_future")),
      );
    modal(
      undo ? "history" : "forward",
      undo ? t("remove_these_forwarders_2") : t("review_email_forwarding"),
      context(),
      el("p", "", undo ? t("this_will_stop_forwarding_to_the") : t("these_changes_affect_new_messages_they")),
      div("forward-list", ...chosen.map((row) => div("forward-confirm", route(row)))),
      ...checks,
      div(
        "actions forward-actions",
        btn(undo ? t("cancel") : t("go_back"), undo ? () => $("dialog").close() : show),
        submitButton,
      ),
    );
  }
  search.oninput = scope.onchange = () => {
    limit = 60;
    draw();
    list.scrollTop = 0;
  };
  if (!rows.length)
    modal("forward", title, context(), el("p", "", t("no_supported_forwarders_are_available_for")));
  else if (undo) confirm();
  else show();
}
