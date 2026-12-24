// Previous generations are private to the server administrator. Never infer
// a transfer of customer access from a username or the age of a backup.
function reassignable(a) {
  return !a.Directory && (a.Changed || a.Held || a.HistoryCount || a.Missing);
}

function savedIdentity(e) {
  return [e.Domain, "UID " + e.UID, creationDate(e.Created)].filter(Boolean).join(" · ");
}

async function reassignHistories() {
  if (!isAdmin()) return;
  clearTimeout(timer);
  const scope = accounts.filter(reassignable);
  const view = div("history-workspace reassign");
  const home = () => load(active?.Name, "accounts");
  const limit = 64;
  let page = 0,
    seq = 0;
  const query = el("input", "");
  query.type = "search";
  query.placeholder = "Find a username";
  query.setAttribute("aria-label", query.placeholder);
  const current = () => view.isConnected && isAdmin();
  $("view").replaceChildren(view);
  notice();
  const heading = (title, help) => {
    document.title = title + " · TheBackup";
    const h = el("h1", "", title);
    h.tabIndex = -1;
    view.replaceChildren(div("head", div("", h, el("p", "", help)), btn("Accounts", home)));
    h.focus();
  };
  const names = () => scope.filter((a) => a.Name.includes(query.value.trim().toLowerCase()));
  function confirm(choices, activate, complete) {
    const phrase = (activate ? "ACTIVATE " : "HOLD ") + choices.length;
    const message = activate
      ? "The current owners will gain access to the selected histories. Future schedules will resume. Automatic expiry stays off."
      : "This pauses customer and reseller access, schedules and automatic expiry for the selected accounts. You will review access before activation.";
    const apply = async () => {
      const status = el(
        "p",
        "",
        "Checking identities and repositories. Large histories can take several minutes.",
      );
      status.setAttribute("role", "status");
      modal(activate ? "Checking activation" : "Checking selected histories", status);
      const token = ++browseID;
      view.inert = true;
      const progress = el(
        "p",
        "muted",
        "Checking the selected accounts. Closing this dialog does not cancel work already in progress.",
      );
      progress.setAttribute("role", "status");
      view.prepend(progress);
      try {
        const { HistoryRows } = await api(activate ? "activateHistories" : "holdHistories", {
          Choices: choices,
          Confirmation: phrase,
        });
        if (!current()) return;
        if (token === browseID) $("dialog").close();
        selected.clear();
        complete(HistoryRows);
      } catch (err) {
        if (!current() || err.locked) return;
        if (token === browseID) $("dialog").close();
        heading(
          "Check account status",
          err.status === 409
            ? "The selection changed before the operation started. Refresh and review the current accounts."
            : "Some accounts may already have changed. Refresh the list before trying again.",
        );
        view.append(el("p", "bad", err.message), btn("Refresh accounts", home, "primary"));
      } finally {
        view.inert = false;
        progress.remove();
      }
    };
    modal(
      activate ? "Activate selected histories?" : "Place selected histories on hold?",
      el("p", "history-private", choices.map((c) => c.Account).join(", ")),
      el("p", "", message),
      accountConfirmation(phrase, activate ? "Activate histories" : "Place on hold", apply),
    );
  }

  function results(rows) {
    const count = rows.filter((r) => r.Activated).length;
    heading(
      "Activation results",
      count + " of " + rows.length + " activated. Review expiry separately and refresh the recovery vault.",
    );
    const table = div("panel history-rows");
    for (const row of rows)
      table.append(
        div(
          "row",
          el("strong", "", row.Account),
          row.Activated ? el("span", "ok", "Active · Expiry suspended") : el("span", "bad", row.Issue),
          btn("Review account", () => load(row.Account, "history")),
        ),
      );
    view.append(table, div("actions", btn("Back to accounts", home, "primary")));
  }

  function reviewAccess(held, choices) {
    const ready = held.filter((r) => r.Recovery);
    heading(
      "Review access",
      ready.length +
        " of " +
        held.length +
        " histories on hold. Select the customers who should regain access.",
    );
    const picked = new Map();
    const list = div("panel history-rows");
    const activate = btn("Review activation", () => confirm([...picked.values()], true, results), "primary");
    function update() {
      activate.textContent = "Review activation (" + picked.size + ")";
      activate.disabled = !picked.size;
    }
    const checks = [];
    for (const row of held) {
      const name = row.Account;
      const r = row.Recovery;
      if (!r) {
        list.append(div("row", el("strong", "", name), el("span", "bad", row.Issue)));
        continue;
      }
      const saved = choices.find((c) => c.Account === name);
      const box = el("input", "");
      box.type = "checkbox";
      const customer = div(
        "grow",
        el("strong", "", name),
        el(
          "small",
          "",
          "Saved · " +
            savedIdentity({ Domain: r.PreviousDomain, UID: r.PreviousUID, Created: r.PreviousCreated }),
        ),
        ...historyOriginLine(r.Origin),
        el(
          "small",
          "",
          "Current · " + savedIdentity({ Domain: r.Domain, UID: r.CurrentUID, Created: r.CurrentCreated }),
        ),
        el(
          "small",
          "",
          "WHM owner · " +
            r.CurrentOwner +
            " · " +
            r.Schedules +
            " schedules · " +
            r.Protected +
            " protected points",
        ),
        el("small", "", "Customer access · " + ["Home backups", ...(r.Access || [])].join(", ")),
        el(
          "small",
          "",
          r.ResellerRetained
            ? "Reseller " +
                r.ResellerName +
                " · " +
                ["History and activity", ...(r.ResellerRights || []).map((k) => resellerLabels[k] || k)].join(
                  ", ",
                )
            : "No reseller access",
        ),
        el("code", "history-id", saved.ID),
        el(
          "label",
          "condition-check",
          box,
          row.VerifyOwner
            ? "I checked the ownership change and approve access for " + name
            : "Activate for " + name,
        ),
      );
      if (row.VerifyOwner)
        customer.prepend(el("small", "bad", "Check ownership before giving this customer access."));
      box.onchange = () => {
        if (box.checked)
          picked.set(name, {
            Account: name,
            ID: saved.ID,
            Approval: r.Approval,
            Rebind: r.IdentityChanged,
            OwnerChecked: !!row.VerifyOwner,
          });
        else picked.delete(name);
        update();
      };
      if (!row.VerifyOwner) checks.push(box);
      list.append(div("row", customer));
    }
    update();
    view.append(
      list,
      div(
        "actions reassign-actions",
        btn("Leave on hold", home),
        ...(checks.length
          ? [
              btn("Select unchanged accounts", () =>
                checks.forEach((box) => {
                  box.checked = true;
                  box.onchange();
                }),
              ),
            ]
          : []),
        activate,
      ),
    );
  }

  function choose(rows) {
    const list = div("panel history-rows");
    const choices = new Map();
    const controls = [];
    const status = el("p", "muted", "");
    status.setAttribute("role", "status");
    const hold = btn(
      "Review selection",
      () => {
        const chosen = [...choices.values()];
        confirm(chosen, false, (held) => reviewAccess(held, chosen));
      },
      "primary",
    );
    const clear = btn("Clear selection", () => controls.forEach((c) => c.pick("")), "link");
    const exact = btn("Select identity matches", () => controls.forEach((c) => c.match()));
    const dates = btn("Check backup dates", async () => {
      const id = ++seq;
      const open = () => current() && id === seq && list.isConnected;
      actions.inert = list.inert = true;
      try {
        let verified = 0;
        for (let i = 0; i < controls.length; i++) {
          status.textContent = "Reading primary repositories · " + (i + 1) + " of " + controls.length;
          if (await controls[i].check(open)) verified++;
          if (!open()) return;
        }
        newest.hidden = !controls.some((c) => c.hasLatest());
        status.className = verified === controls.length ? "muted" : "bad";
        status.textContent =
          "Dates verified for " +
          verified +
          " of " +
          controls.length +
          " accounts. " +
          (verified !== controls.length
            ? "Review the accounts marked below."
            : newest.hidden
              ? "No newer history could be selected."
              : "Ties are skipped.");
      } finally {
        actions.inert = list.inert = false;
      }
    });
    const newest = btn("Choose newest backups", () => controls.forEach((c) => c.latest()));
    newest.hidden = true;
    const actions = div("actions reassign-actions", exact, dates, newest, clear, hold);
    const update = () => {
      hold.textContent = "Review selection (" + choices.size + ")";
      hold.disabled = clear.disabled = choices.size === 0;
      exact.disabled = !controls.some((c) => c.matchID && !c.unavailable());
      dates.disabled = controls.length === 0;
      prev.disabled = next.disabled = choices.size > 0;
      query.disabled = find.disabled = choices.size > 0;
      selectionHelp.hidden = choices.size === 0;
    };
    for (let row of rows) {
      const name = row.Account,
        h = row.View;
      if (!h) {
        list.append(div("row", el("strong", "", name), el("span", "muted", row.Issue)));
        continue;
      }
      const account = div(
        "grow",
        el("strong", "", name),
        el("small", "", "Current · " + savedIdentity({ ...h.Live, Domain: h.Domain })),
        el("small", "", "WHM owner · " + h.Owner),
      );
      const source = el("select", "");
      source.setAttribute("aria-label", "Saved history for " + name);
      const detail = div("reassign-detail");
      const feedback = el("small", "", "");
      const populate = () => {
        source.replaceChildren(new Option("Skip this account", ""));
        for (const entry of row.View.Entries) {
          const label =
            (entry.Current ? (entry.Held ? "On hold" : entry.Matches ? "Active" : "Saved") : "Previous") +
            " · " +
            savedIdentity(entry) +
            " · " +
            entry.ID.slice(0, 8);
          const option = new Option(label, entry.ID);
          option.disabled = !entry.Select;
          source.append(option);
        }
      };
      const pick = (id, useLatest = false) => {
        source.value = id;
        const e = row.View.Entries.find((e) => e.ID === id && e.Select);
        detail.replaceChildren();
        choices.delete(name);
        if (e) {
          choices.set(name, { Account: name, ID: e.ID, Approval: e.Select, Latest: useLatest });
          const count =
            e.Count < 0 ? "Count unavailable" : e.Count + " recovery " + (e.Count === 1 ? "point" : "points");
          detail.append(
            el(
              "small",
              e.Matches ? "ok" : "bad",
              e.Matches ? "Same cPanel identity" : "Different cPanel identity · Verify ownership",
            ),
            ...historyOriginLine(e.Origin),
            el("small", "", count + (e.Latest ? " · Last backup " + when(e.Latest) : "")),
            el(
              "details",
              "",
              el("summary", "", "History ID · " + e.ID.slice(0, 8)),
              el("code", "history-id", e.ID),
            ),
          );
        }
        update();
      };
      populate();
      source.onchange = () => pick(source.value);
      const matches = h.Entries.filter((e) => e.Matches);
      const matchID =
        matches.length === 1 &&
        matches[0].Select &&
        !matches[0].Origin &&
        (!matches[0].Domain || matches[0].Domain === h.Domain)
          ? matches[0].ID
          : "";
      controls.push({
        pick,
        matchID,
        unavailable: () => source.disabled,
        hasLatest: () => !!row.Recent,
        match: () => {
          if (!source.disabled && !source.value && matchID) pick(matchID);
        },
        latest: () => {
          if (!source.value && row.Recent) pick(row.Recent, true);
        },
        check: async (open) => {
          const id = source.value,
            viaDate = choices.get(name)?.Latest;
          try {
            const result = await api("historyDates", { Approval: h.Revision }, name);
            if (!open()) return;
            source.disabled = false;
            row = result.HistoryRows[0];
            populate();
            pick(viaDate && row.Recent !== id ? "" : id, !!viaDate);
            feedback.className = "muted";
            const latest = row.View.Entries.find((e) => e.ID === row.Recent);
            feedback.textContent = latest
              ? "Newest · " + when(latest.Latest) + " · " + latest.ID.slice(0, 8)
              : "No single newer history to select.";
            return true;
          } catch (e) {
            if (!open()) return;
            if (e.locked || e.status === 403) throw e;
            row.Recent = "";
            source.disabled = e.status === 409;
            if (viaDate || source.disabled) pick("");
            feedback.className = "bad";
            feedback.textContent = source.disabled
              ? "This review is out of date. Refresh accounts before selecting a history."
              : "Could not verify every repository. Check storage and try again.";
            return false;
          }
        },
      });
      list.append(div("row reassign-row", account, div("reassign-source", source, feedback, detail)));
    }
    const selectionHelp = el("small", "muted", "Clear the selection to search or change pages.");
    update();
    body.replaceChildren(actions, selectionHelp, status, list);
  }

  const body = div("");
  const prev = btn("Previous", () => read(page - 1));
  const next = btn("Next", () => read(page + 1));
  const total = el("span", "muted", "");
  const find = btn("Find", () => read(0));
  const filters = div("actions filters", query, find, prev, total, next);
  async function read(index) {
    const id = ++seq;
    const entries = names();
    page = index;
    prev.hidden = page === 0;
    next.hidden = (page + 1) * limit >= entries.length;
    const slice = entries.slice(page * limit, (page + 1) * limit);
    total.textContent = slice.length
      ? page * limit + 1 + "–" + (page * limit + slice.length) + " of " + entries.length
      : "";
    if (!slice.length) {
      body.replaceChildren(el("p", "muted", "No matching accounts."));
      return;
    }
    body.replaceChildren(el("p", "muted", "Checking current cPanel identities…"));
    const { HistoryRows } = await api("historyCandidates", { Targets: slice.map((a) => a.Name) });
    if (id === seq && current()) choose(HistoryRows);
  }
  query.onkeydown = (e) => {
    if (e.key === "Enter") {
      e.preventDefault();
      read(0).catch(report);
    }
  };
  heading(
    "Reassign histories",
    "Match saved backups to current cPanel accounts. Changes apply only to the histories you select.",
  );
  view.append(
    filters,
    el(
      "p",
      "muted",
      "Check backup dates to compare primary repositories. A recent backup alone cannot confirm ownership.",
    ),
    body,
  );
  await read(0);
}
