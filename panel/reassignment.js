// Previous generations are private to the server administrator. Never infer
// a transfer of customer access from a username or the age of a backup.
function reassignable(a) {
  return !a.Directory && (a.Changed || a.Held || a.HistoryCount || a.Missing);
}

function savedIdentity(e) {
  return [e.Domain, uidText(e.UID), creationDate(e.Created)].filter(Boolean).join(" · ");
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
  query.placeholder = t("find_a_username");
  query.setAttribute("aria-label", query.placeholder);
  const current = () => view.isConnected && isAdmin();
  $("view").replaceChildren(view);
  notice();
  const heading = (title, help) => {
    document.title = title + " · TheBackup";
    const h = el("h1", "", title);
    h.tabIndex = -1;
    view.replaceChildren(div("head", div("", h, el("p", "", help)), btn(t("accounts"), home)));
    h.focus();
  };
  const names = () => scope.filter((a) => a.Name.includes(query.value.trim().toLowerCase()));
  function confirm(choices, activate, complete) {
    const phrase = (activate ? "ACTIVATE " : "HOLD ") + choices.length;
    const message = activate
      ? t("the_current_owners_will_gain_access")
      : t("this_pauses_customer_and_reseller_access");
    const apply = async () => {
      const status = el("p", "", t("checking_identities_and_repositories_large_histories"));
      status.setAttribute("role", "status");
      modal("accounts", activate ? t("checking_activation") : t("checking_selected_histories"), status);
      const token = ++browseID;
      view.inert = true;
      const progress = el("p", "muted", t("checking_the_selected_accounts_closing_this"));
      progress.setAttribute("role", "status");
      view.prepend(progress);
      try {
        const { HistoryRows } = await api(activate ? "activateHistories" : "holdHistories", {
          Choices: choices,
          Confirmation: phrase,
        }).finally(() => {
          // Before the next step appears. An inert page takes no focus.
          view.inert = false;
          progress.remove();
        });
        if (!current()) return;
        if (token === browseID) $("dialog").close();
        selected.clear();
        complete(HistoryRows);
      } catch (err) {
        if (!current() || err.locked) return;
        if (token === browseID) $("dialog").close();
        heading(
          t("check_account_status"),
          err.status === 409
            ? t("the_selection_changed_before_the_operation")
            : t("some_accounts_may_already_have_changed"),
        );
        view.append(el("p", "bad", err.message), btn(t("refresh_accounts"), home, "primary"));
      }
    };
    modal(
      "accounts",
      activate ? t("activate_selected_histories") : t("place_selected_histories_on_hold"),
      el("p", "history-private", choices.map((c) => c.Account).join(", ")),
      el("p", "", message),
      accountConfirmation(phrase, activate ? t("activate_histories") : t("place_on_hold_2"), apply),
    );
  }

  function results(rows) {
    const count = rows.filter((r) => r.Activated).length;
    heading(
      t("activation_results"),
      t("of_activated_review_expiry_separately_and", { count, count2: rows.length }),
    );
    const table = div("panel history-rows");
    for (const row of rows)
      table.append(
        div(
          "row",
          el("strong", "", row.Account),
          row.Activated
            ? el("span", "ok", t("active") + " · " + t("expiry_suspended"))
            : el("span", "bad", said(row.Issue)),
          btn(t("review_account"), () => load(row.Account, "history")),
        ),
      );
    view.append(table, div("actions", btn(t("back_to_accounts"), home, "primary")));
  }

  function reviewAccess(held, choices) {
    const ready = held.filter((r) => r.Recovery);
    heading(
      t("review_access"),
      t("of_histories_on_hold_select_the", { count: ready.length, count2: held.length }),
    );
    const picked = new Map();
    const list = div("panel history-rows");
    const activate = btn(
      t("review_activation"),
      () => confirm([...picked.values()], true, results),
      "primary",
    );
    function update() {
      activate.textContent = t("review_activation_2", { count: picked.size });
      activate.disabled = !picked.size;
    }
    const checks = [];
    for (const row of held) {
      const name = row.Account;
      const r = row.Recovery;
      if (!r) {
        list.append(div("row", el("strong", "", name), el("span", "bad", said(row.Issue))));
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
          t("saved_2") +
            " · " +
            savedIdentity({ Domain: r.PreviousDomain, UID: r.PreviousUID, Created: r.PreviousCreated }),
        ),
        ...historyOriginLine(r.Origin),
        el(
          "small",
          "",
          t("current") +
            " · " +
            savedIdentity({ Domain: r.Domain, UID: r.CurrentUID, Created: r.CurrentCreated }),
        ),
        el(
          "small",
          "",
          t("whm_owner") +
            " · " +
            r.CurrentOwner +
            " · " +
            t("schedules_2", { schedules: r.Schedules }) +
            " · " +
            t("protected_points", { protected: r.Protected }),
        ),
        el(
          "small",
          "",
          t("customer_access") +
            " · " +
            [t("home_backups"), ...(r.Access || []).map((name) => said(name))].join(", "),
        ),
        el(
          "small",
          "",
          r.ResellerRetained
            ? t("reseller_2", { resellerName: r.ResellerName }) +
                " · " +
                [
                  t("history_and_activity"),
                  ...(r.ResellerRights || []).map((k) => resellerLabels[k] || k),
                ].join(", ")
            : t("no_reseller_access"),
        ),
        el("code", "history-id", saved.ID),
        el(
          "label",
          "condition-check",
          box,
          row.VerifyOwner ? t("i_checked_the_ownership_change_and", { name }) : t("activate_for", { name }),
        ),
      );
      if (row.VerifyOwner)
        customer.prepend(el("small", "bad", t("check_ownership_before_giving_this_customer")));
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
        btn(t("leave_on_hold"), home),
        ...(checks.length
          ? [
              btn(t("select_unchanged_accounts"), () =>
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
      t("review_selection"),
      () => {
        const chosen = [...choices.values()];
        confirm(chosen, false, (held) => reviewAccess(held, chosen));
      },
      "primary",
    );
    const clear = btn(t("clear_selection"), () => controls.forEach((c) => c.pick("")), "link");
    const exact = btn(t("select_identity_matches"), () => controls.forEach((c) => c.match()));
    const dates = btn(t("check_backup_dates"), async () => {
      const id = ++seq;
      const open = () => current() && id === seq && list.isConnected;
      actions.inert = list.inert = true;
      try {
        let verified = 0;
        for (let i = 0; i < controls.length; i++) {
          status.textContent =
            t("reading_primary_repositories") + " · " + t("of_3", { count: i + 1, count2: controls.length });
          if (await controls[i].check(open)) verified++;
          if (!open()) return;
        }
        newest.hidden = !controls.some((c) => c.hasLatest());
        status.className = verified === controls.length ? "muted" : "bad";
        status.textContent =
          t("dates_verified_for_of_accounts", { verified, count: controls.length }) +
          " " +
          (verified !== controls.length
            ? t("review_the_accounts_marked_below")
            : newest.hidden
              ? t("no_newer_history_could_be_selected")
              : t("ties_are_skipped"));
      } finally {
        actions.inert = list.inert = false;
        if (document.activeElement === document.body) dates.focus();
      }
    });
    const newest = btn(t("choose_newest_backups"), () => controls.forEach((c) => c.latest()));
    newest.hidden = true;
    const actions = div("actions reassign-actions", exact, dates, newest, clear, hold);
    const update = () => {
      hold.textContent = t("review_selection_2", { count: choices.size });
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
        list.append(div("row", el("strong", "", name), el("span", "muted", said(row.Issue))));
        continue;
      }
      const account = div(
        "grow",
        el("strong", "", name),
        el("small", "", t("current") + " · " + savedIdentity({ ...h.Live, Domain: h.Domain })),
        el("small", "", t("whm_owner") + " · " + h.Owner),
      );
      const source = el("select", "");
      source.setAttribute("aria-label", t("saved_history_for", { name }));
      const detail = div("reassign-detail");
      const feedback = el("small", "", "");
      const populate = () => {
        source.replaceChildren(new Option(t("skip_this_account"), ""));
        for (const entry of row.View.Entries) {
          const label =
            (entry.Current
              ? entry.Held
                ? t("on_hold")
                : entry.Matches
                  ? t("active")
                  : t("saved_2")
              : t("previous")) +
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
          const count = e.Count < 0 ? t("count_unavailable") : t("recovery_points_3", { count: e.Count });
          detail.append(
            el(
              "small",
              e.Matches ? "ok" : "bad",
              e.Matches
                ? t("same_cpanel_identity")
                : t("different_cpanel_identity") + " · " + t("verify_ownership"),
            ),
            ...historyOriginLine(e.Origin),
            el("small", "", count + (e.Latest ? " · " + t("last_backup", { date: when(e.Latest) }) : "")),
            el(
              "details",
              "",
              el("summary", "", t("history_id") + " · " + e.ID.slice(0, 8)),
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
              ? t("newest") + " · " + when(latest.Latest) + " · " + latest.ID.slice(0, 8)
              : t("no_single_newer_history_to_select");
            return true;
          } catch (e) {
            if (!open()) return;
            if (e.locked || e.status === 403) throw e;
            row.Recent = "";
            source.disabled = e.status === 409;
            if (viaDate || source.disabled) pick("");
            feedback.className = "bad";
            feedback.textContent = source.disabled
              ? t("this_review_is_out_of_date")
              : t("could_not_verify_every_repository_check");
            return false;
          }
        },
      });
      list.append(div("row reassign-row", account, div("reassign-source", source, feedback, detail)));
    }
    const selectionHelp = el("small", "muted", t("clear_the_selection_to_search_or"));
    update();
    body.replaceChildren(actions, selectionHelp, status, list);
  }

  const body = div("");
  const prev = btn(t("previous"), () => read(page - 1));
  const next = btn(t("next"), () => read(page + 1));
  const total = el("span", "muted", "");
  const find = btn(t("find"), () => read(0));
  const filters = div("actions filters", query, find, prev, total, next);
  async function read(index) {
    const id = ++seq;
    const entries = names();
    page = index;
    prev.hidden = page === 0;
    next.hidden = (page + 1) * limit >= entries.length;
    const slice = entries.slice(page * limit, (page + 1) * limit);
    total.textContent = slice.length
      ? t("of_5", { count: page * limit + 1, count2: page * limit + slice.length, count3: entries.length })
      : "";
    if (!slice.length) {
      body.replaceChildren(el("p", "muted", t("no_matching_accounts")));
      return;
    }
    body.replaceChildren(el("p", "muted", t("checking_current_cpanel_identities")));
    const { HistoryRows } = await api("historyCandidates", { Targets: slice.map((a) => a.Name) });
    if (id === seq && current()) choose(HistoryRows);
  }
  query.onkeydown = (e) => {
    if (e.key === "Enter") {
      e.preventDefault();
      read(0).catch(report);
    }
  };
  heading(t("reassign_histories"), t("match_saved_backups_to_current_cpanel"));
  view.append(filters, el("p", "muted", t("check_backup_dates_to_compare_primary")), body);
  await read(0);
}
