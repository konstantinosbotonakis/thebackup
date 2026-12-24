function forwardResult(job) {
  const count = job.Forwarded;
  const action = job.Action === "restoreForwarders" ? " added" : " removed";
  const until = job.CanUndo
    ? " · Undo until " + when(new Date(Date.parse(job.Finished) + 86400000).toISOString())
    : "";
  return el(
    "small",
    job.State === "Completed" ? "ok" : "",
    count + (count === 1 ? " forwarder" : " forwarders") + action + " and verified" + until,
  );
}

async function forwardReview(source, undo = false) {
  notice();
  const seq = ++browseID;
  const ID = source.ID;
  const title = undo ? "Undo forwarding changes" : "Email forwarders";
  modal(title, el("p", "", "Checking live destinations and domain ownership…"));
  const { Forward } = await api(undo ? "forwardUndoReview" : "forwardReview", { ID });
  if (seq !== browseID || !$("dialog").open) return;
  const rows = Forward.Rows || [];
  const context = () =>
    el("p", "forward-private", active.Name + " · " + when(undo ? source.Finished : source.Time));
  const selected = new Set();
  const search = el("input", "");
  search.type = "search";
  search.placeholder = "Find an address or domain";
  search.setAttribute("aria-label", search.placeholder);
  const scope = el("select", "");
  scope.setAttribute("aria-label", "Forwarder type");
  scope.append(
    new Option("All rules", "all"),
    new Option("Available to restore", "available"),
    new Option("Addresses", "addresses"),
    new Option("Domains", "domains"),
    new Option("Outside this account", "external"),
  );
  const count = el("small", "muted");
  count.setAttribute("role", "status");
  const list = div("forward-list");
  const next = btn("Review changes", confirm, "primary", "arrow");
  const clear = btn(
    "Clear selection",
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
          [row.Domain ? "Entire domain" : "", row.External ? "Outside this account" : ""]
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
      selected.size + " selected" + (selected.size > 32 ? " · Select up to 32 at a time" : "");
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
      if (row.Issue) details.append(el("small", "muted", row.Issue));
      if (row.Current?.length && row.Issue !== "Already active")
        details.append(
          el(
            "small",
            "muted",
            "Current destinations · " +
              row.Current.join(", ") +
              (row.Additional ? " and " + row.Additional + " more" : ""),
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
    if (!matches) list.append(el("p", "", "No matching forwarders."));
    if (matches > limit)
      list.append(
        btn(
          "Show more",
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
      title,
      context(),
      el("p", "", "Select missing destinations to add. Current forwarders stay in place."),
      div("forward-search", search, scope),
      list,
      ...(Forward.Skipped ? [el("p", "", "Special delivery rules skipped · " + Forward.Skipped)] : []),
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
      undo ? "Remove these forwarders" : "Add forwarders",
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
    if (domain)
      checks.push(ack("I approve forwarding for the listed domains, including addresses without a mailbox."));
    if (external) checks.push(ack("I trust the recipients outside this account to receive future mail."));
    if (!checks.length)
      checks.push(
        ack(
          undo
            ? "Remove only the forwarders added by this restore."
            : "I approve these destinations for future mail.",
        ),
      );
    modal(
      undo ? "Remove these forwarders?" : "Review email forwarding",
      context(),
      el(
        "p",
        "",
        undo
          ? "This will stop forwarding to the listed recipients. Other routes will stay in place."
          : "These changes affect new messages. They do not move existing email. Check each destination before continuing.",
      ),
      div("forward-list", ...chosen.map((row) => div("forward-confirm", route(row)))),
      ...checks,
      div(
        "actions forward-actions",
        btn(undo ? "Cancel" : "Go back", undo ? () => $("dialog").close() : show),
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
    modal(
      title,
      context(),
      el("p", "", "No supported forwarders are available for the domains you can manage."),
    );
  else if (undo) confirm();
  else show();
}
