// Backups of accounts that cPanel no longer has. The window asks one thing at a
// time and nothing changes before the last question. The accounts page shows
// what waits for each of them.
const deletedNoticeDays = 7;
const deletedItem = (a) => departed?.Accounts.find((d) => d.Name === a.Name);
const dateOf = (time) =>
  new Date(time).toLocaleDateString(locale, { day: "numeric", month: "short", year: "numeric" });

function deletedHealth(a) {
  const d = !a.Held && deletedItem(a);
  if (!d) return ["bad", t("account_missing")];
  if (d.Removing) return ["busy", t("backups_are_being_deleted")];
  if (d.Issue) return ["bad", t("deleted_needs_attention")];
  if (d.Protected) return ["none", t("deleted_protected_stay")];
  if (d.Keep) return ["none", t("deleted_and_kept")];
  if (d.Due) return ["warn", t("deleted_backups_until", { date: dateOf(d.Due) })];
  return departed.Mode === "ask" ? ["warn", t("deleted_waits_for_you")] : ["none", t("deleted_backups_stay")];
}
const inDays = (time) => relative.format(Math.max(daysFrom(time), 0), "day");

// Buttons of one deleted account on the accounts page.
function deletedActions(a) {
  const d = deletedItem(a);
  const histories = async () => {
    await load(a.Name, "history");
    if (active?.Name === a.Name) return accountHistories();
  };
  return [
    ...moreMenu(
      ...(d.Removing
        ? []
        : [
            ...(d.Blocked ? [btn(t("open"), () => load(a.Name, "history"))] : []),
            btn(t("bring_account_back"), () => load(a.Name, "history")),
            btn(d.Keep ? t("stop_keeping") : t("keep_backups"), async () => {
              await keepDeletedAccount(d, !d.Keep);
              await load();
            }),
            btn(t("delete_backups_now"), () => removeDeletedAccount(d)),
          ]),
      btn(t("histories_2"), histories),
    ),
  ];
}
const keepDeletedAccount = async (d, keep) =>
  (await api(keep ? "keepDeleted" : "releaseDeleted", { Approval: d.ID }, d.Name)).Deleted;

function deletedRuleRow() {
  const text = {
    "": t("their_backups_stay_forever"),
    ask: t("you_get_an_email_and_decide"),
    expire: t("their_backups_go_after", { days: departed.Days }),
  }[departed.Mode];
  return div(
    "row",
    div(
      "grow",
      el("strong", "", t("when_an_account_is_deleted")),
      el("small", "", text),
      ...(departed.MailFailed ? [el("small", "bad", t("the_warning_was_not_sent"))] : []),
    ),
    btn(t("change_rule"), deletedAccounts, "link"),
  );
}

function removeDeletedAccount(d) {
  const sure = el("input", "");
  sure.type = "checkbox";
  const go = btn(
    t("delete_for_good"),
    async () => {
      modal("bin", t("delete_backups_of", { name: d.Name }), el("p", "", t("checking_every_copy")));
      const same = sameWindow(),
        done = whenDone();
      try {
        await api("removeDeleted", { Approval: d.ID, Confirmation: d.Name }, d.Name);
      } catch (error) {
        if (error.locked || error.privacy) throw error;
        if (!same()) return notice(d.Name + " · " + error.message, true);
        // Without an answer from the service nobody knows whether it began.
        const refused = error.status >= 400 && error.status < 500;
        return modal(
          "problem",
          refused ? t("nothing_was_deleted") : t("delete_backups_of", { name: d.Name }),
          el("p", "bad", error.message),
          btn(t("close"), () => $("dialog").close()),
        );
      }
      if (done()) await load();
    },
    "primary",
  );
  go.disabled = true;
  sure.onchange = () => (go.disabled = !sure.checked);
  modal(
    "bin",
    t("delete_backups_of", { name: d.Name }),
    el("p", "", t("backups_go", { count: d.Count })),
    el(
      "label",
      "encryption-choice choice-later",
      sure,
      div(
        "",
        el("strong", "", t("this_cannot_be_undone")),
        el("small", "", t("neither_account_nor_files_can_return")),
      ),
    ),
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      go,
    ),
  );
}

async function deletedAccounts() {
  modal("accounts", t("deleted_accounts"), el("p", "", t("checking_cpanel_accounts")));
  const asking = sameWindow();
  let view = (await api("deletedAccounts")).Deleted;
  if (!asking()) return;
  const rows = view.Accounts;
  const kept = new Set(rows.filter((d) => d.Keep).map((d) => d.Name));
  let mode = view.Mode,
    days = view.Days || 90,
    email = view.Email || view.Suggested || "";
  const ends = {
    "": () => ({ symbol: "vault", title: t("they_stay"), note: t("forever") }),
    ask: () => ({ symbol: "hand", title: t("you_decide"), note: t("each_time") }),
    expire: () => ({ symbol: "bin", title: t("deletion"), note: t("after_days", { days }) }),
  };
  const start = {
    symbol: "site",
    title: rows.length ? t("accounts_in_picture", { count: rows.length }) : t("an_account"),
    note: rows.length ? t("no_longer_in_cpanel") : t("is_deleted_from_cpanel"),
  };
  const picture = linkPicture(start, ends[mode](), "clock");
  picture.element.classList.add("compact");
  const show = (title, ...items) => {
    modal("accounts", title, ...items);
    $("body").prepend(picture.element);
  };
  const options = (list, name, current, pick) => {
    const cards = div(
      "choice-cards" + (list.length === 3 ? " single" : ""),
      ...list.map((o) => {
        const box = el("input", "");
        box.type = "radio";
        box.name = name;
        box.checked = o.value === current;
        box.onchange = () => {
          pick(o.value);
          picture.to(ends[mode]());
        };
        return el(
          "label",
          "choice-card",
          box,
          icon(o.symbol),
          div("", el("strong", "", o.title), el("small", "", o.note)),
        );
      }),
    );
    cards.setAttribute("role", "radiogroup");
    cards.setAttribute("aria-labelledby", "modalTitle");
    return cards;
  };
  const line = (symbol, text) => el("li", "", icon(symbol), el("span", "", text));
  // The same date the service works out: never within a week from now, unless
  // the email of this very rule is out already.
  const due = (d) => {
    if (d.Due && days === view.Days) return new Date(d.Due);
    const from = (time, add) => new Date(new Date(time).setDate(new Date(time).getDate() + add));
    const end = from(d.Since, days),
      week = from(Date.now(), deletedNoticeDays);
    return end > week ? end : week;
  };

  function what() {
    show(
      t("what_happens_to_their_backups"),
      options(
        [
          {
            value: "expire",
            symbol: "clock",
            title: t("delete_them_after_a_while"),
            note: t("time_to_change_your_mind"),
          },
          { value: "ask", symbol: "hand", title: t("ask_me"), note: t("an_email_and_you_decide") },
          { value: "", symbol: "vault", title: t("keep_them_forever"), note: t("the_disk_slowly_fills") },
        ],
        "deleted-mode",
        mode,
        (value) => (mode = value),
      ),
      div(
        "actions",
        btn(t("close"), () => $("dialog").close()),
        btn(t("continue"), () => (mode === "expire" ? wait() : check()), "primary"),
      ),
    );
  }

  function wait() {
    const terms = [
      { value: 30, title: t("days_3", { n: 30 }), note: t("less_space_less_time") },
      { value: 90, title: t("days_3", { n: 90 }), note: t("suggested") },
      { value: 180, title: t("six_months"), note: t("for_customers_who_return") },
      { value: 365, title: t("one_year"), note: t("needs_the_most_space") },
    ];
    if (!terms.some((o) => o.value === days))
      terms.push({ value: days, title: t("days_3", { n: days }), note: t("as_it_is_now") });
    show(
      t("after_how_long"),
      el("p", "muted", t("counts_from_the_deletion")),
      options(
        terms.map((o) => ({ ...o, symbol: "clock" })),
        "deleted-days",
        days,
        (value) => (days = value),
      ),
      el("p", "muted", t("an_email_a_week_before")),
      div(
        "actions",
        btn(t("back"), what),
        btn(t("continue"), () => (rows.length ? keepers() : check()), "primary"),
      ),
    );
  }

  function keepers() {
    const list = rows.map((d) => {
      const box = el("input", "");
      box.type = "checkbox";
      box.checked = kept.has(d.Name);
      const side = el("small", "muted deleted-side");
      const draw = () =>
        side.replaceChildren(
          box.checked || d.Protected ? t("stays") : d.Blocked ? "" : inDays(due(d)),
          el("br", ""),
          d.Bytes ? bytes(d.Bytes) : "",
        );
      box.onchange = () => {
        if (box.checked) kept.add(d.Name);
        else kept.delete(d.Name);
        draw();
      };
      draw();
      return el(
        "label",
        "return-row choice-row",
        box,
        div(
          "",
          el("strong", "", d.Name),
          el("small", "", ...addressParts(d.Domain || "")),
          el("small", "", t("missing_since", { date: dateOf(d.Since) })),
          ...(d.Blocked ? [el("small", "bad", said(d.Blocked))] : []),
        ),
        side,
      );
    });
    show(
      t("keep_any_of_these_forever"),
      el("p", "muted", t("tick_the_ones_that_stay")),
      div("return-list", ...list),
      div("actions", btn(t("back"), wait), btn(t("continue"), check, "primary")),
    );
  }

  function check() {
    const going = rows
        .filter((d) => !kept.has(d.Name) && !d.Protected && !d.Blocked)
        .sort((a, b) => due(a) - due(b)),
      staying = rows.filter((d) => kept.has(d.Name));
    const address = el("input", "");
    address.type = "email";
    address.required = true;
    address.value = email;
    address.autocomplete = "email";
    address.oninput = () => (email = address.value.trim());
    const sure = el("input", "");
    sure.type = "checkbox";
    const problem = el("p", "bad");
    problem.setAttribute("role", "alert");
    const save = btn(
      mode === "expire" ? t("begin") : t("save"),
      async () => {
        if (mode && !address.reportValidity()) return;
        problem.textContent = "";
        const same = sameWindow();
        const Deleted = {
          Mode: mode,
          ...(mode && { Email: email }),
          ...(mode === "expire" && { Days: days }),
        };
        try {
          view = (
            await api("saveDeletedRule", {
              Deleted,
              Reviewed: view.Revision,
              Targets: [...kept],
              Agree: sure.checked,
            })
          ).Deleted;
        } catch (error) {
          if (error.locked || error.privacy) throw error;
          problem.textContent = error.message;
          return;
        }
        if (same()) result();
      },
      "primary",
    );
    save.disabled = mode === "expire";
    sure.onchange = () => (save.disabled = !sure.checked);
    const facts = {
      "": () => [line("vault", t("nothing_goes_automatically"))],
      ask: () => [line("vault", t("nothing_goes_automatically")), line("mail", t("one_email_per_deletion"))],
      expire: () => [
        line("clock", t("backups_stay_then_go", { days })),
        line("mail", t("an_email_a_week_before")),
        ...(going.length
          ? [line("site", t("first_to_go", { name: going[0].Name, date: dateOf(due(going[0])) }))]
          : []),
        ...(staying.length ? [line("vault", t("these_stay", { names: accountNames(staying) }))] : []),
        line("check", t("accounts_in_cpanel_are_safe")),
      ],
    }[mode]();
    show(
      { "": t("keep_everything_question"), ask: t("ask_me_question"), expire: t("start_deleting_question") }[
        mode
      ],
      el("ul", "return-facts", ...facts),
      ...(mode ? [el("label", "choice-where", t("email_for_the_warnings"), address)] : []),
      ...(mode === "expire"
        ? [
            el(
              "label",
              "encryption-choice choice-later",
              sure,
              div(
                "",
                el("strong", "", t("i_know_deletion_is_final")),
                el("small", "", t("i_can_stop_it_before")),
              ),
            ),
          ]
        : []),
      problem,
      div("actions", btn(t("back"), mode !== "expire" ? what : rows.length ? keepers : wait), save),
    );
  }

  function result() {
    picture.phase("live");
    const row = (d) => {
      const [mood, text] = deletedHealth(d);
      const change = async () => {
        const same = sameWindow();
        view = await keepDeletedAccount(d, !d.Keep);
        if (same()) result();
      };
      return div(
        "return-row",
        el(
          "span",
          "badge" + (mood === "bad" ? " fail" : mood === "none" ? " good" : ""),
          icon(mood === "bad" ? "problem" : mood === "none" ? "vault" : "clock"),
        ),
        div("", el("strong", "", d.Name), el("small", mood === "bad" ? "bad" : "", said(d.Issue) || text)),
        ...(d.Removing || d.Protected
          ? []
          : [btn(d.Keep ? t("stop_keeping") : t("keep_backups"), change, "link")]),
      );
    };
    // The page behind shows the rule too, and the window can close in many ways.
    departed = view;
    render();
    show(
      {
        "": t("backups_stay_forever"),
        ask: t("thebackup_will_ask"),
        expire: t("backups_stay_for", { days: view.Days }),
      }[view.Mode],
      ...(view.Accounts.length ? [div("return-list", ...view.Accounts.map(row))] : []),
      el("p", "muted", t("the_list_is_in_accounts")),
      div(
        "actions",
        btn(
          t("done"),
          async () => {
            $("dialog").close();
            await load();
          },
          "primary",
        ),
      ),
    );
  }
  what();
}
