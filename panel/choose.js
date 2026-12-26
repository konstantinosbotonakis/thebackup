// Choose which cPanel accounts have backups. An account stays off until it is
// ticked here. The window asks one thing at a time and nothing changes before
// the last question.
const rhythms = [
  {
    symbol: "moon",
    title: t("every_night_at_four"),
    note: t("keeps_seven_days"),
    then: t("then_every_night"),
    Schedule: "04:00",
    Retention: { Last: 2, Daily: 7 },
  },
  {
    symbol: "half",
    title: t("every_twelve_hours"),
    note: t("keeps_seven_days_twice"),
    then: t("then_every_twelve_hours"),
    Schedule: "04:00",
    EveryHours: 12,
    Retention: { Last: 2, Daily: 7 },
  },
  {
    symbol: "plans",
    title: t("every_sunday_at_four"),
    note: t("keeps_four_weeks"),
    then: t("then_every_sunday"),
    Schedule: "04:00",
    Weekdays: 1,
    Retention: { Last: 2, Weekly: 4 },
  },
  {
    symbol: "hand",
    title: t("only_on_request"),
    note: t("keeps_every_backup"),
    then: t("then_only_when_you_ask"),
    Schedule: "",
    Retention: {},
  },
];
const chooseButton = (tone = "", symbol = "") =>
  btn(t("choose_accounts"), () => chooseAccounts(), tone, symbol);

// name: tick this account from the start.
async function chooseAccounts(name) {
  const seq = ++browseID;
  modal("accounts", t("choose_accounts"), el("p", "", t("checking_cpanel_accounts")));
  const [{ Choices, GroupProfiles }, { Storage }] = await Promise.all([
    api("accountChoices"),
    api("storage"),
  ]);
  if (seq !== browseID || !$("dialog").open) return;
  const rows = Choices.Accounts.map((a) => ({ ...a, on: !!a.On || (a.Name === name && !a.Issue) }));
  const targets = Storage.Profiles.filter((p) => p.Available && GroupProfiles[p.Name]);
  if (!rows.length || !targets.length)
    return modal(
      "accounts",
      t("choose_accounts"),
      el("p", "", rows.length ? t("enable_a_writable_destination_in_storage") : t("no_cpanel_accounts_here")),
    );
  const rule = Choices.New;
  const matches = (r) =>
    r.Schedule === rule?.Schedule &&
    (r.EveryHours || 0) === rule.Calendar.EveryHours &&
    (r.Weekdays || 0) === rule.Calendar.Weekdays;
  const first = rhythms.find(matches) || rhythms[0];
  let how = first,
    later = !!rule,
    target = targets.find((p) => p.Name === (rule?.Destination || "local")) || targets[0];
  const open = rows.filter((r) => !r.Issue);
  const chosen = () => rows.filter((r) => r.on);
  const added = () => open.filter((r) => r.on && !r.On);
  const removed = () => open.filter((r) => !r.on && r.On);
  const encryption = encryptionChoice();
  encryption.box.checked = !!rule?.Encrypted;
  encryption.box.onchange = () => picture.mark(encryption.box.checked ? "lock" : "arrow");
  const ruleChanged = () =>
    later !== !!rule ||
    (later &&
      (how !== first || target.Name !== rule.Destination || encryption.box.checked !== !!rule.Encrypted));
  const accountsEnd = () => ({
    symbol: "site",
    title: t("accounts_in_picture", { count: chosen().length }),
    note: t("of_all_accounts", { all: rows.length }),
  });
  const storageEnd = () => ({
    symbol: target.Type === "local" ? "server" : "box",
    title: target.Name === "local" ? t("this_server") : target.Name,
    note: target.Usage ? t("free", { bytes: bytes(target.Usage.Available) }) : storageKind(target.Type),
  });
  const picture = linkPicture(accountsEnd(), storageEnd(), encryption.box.checked ? "lock" : "arrow");
  picture.element.classList.add("compact");
  const show = (title, ...items) => {
    modal("accounts", title, ...items);
    $("body").prepend(picture.element);
  };

  function pick() {
    const count = el("span", "muted");
    count.setAttribute("role", "status");
    const seen = () => open.filter((r) => !r.node.hidden);
    const every = () => seen().every((r) => r.on);
    const all = btn(
      "",
      () => {
        const on = !every();
        for (const r of seen()) r.box.checked = r.on = on;
        tally();
      },
      "link",
    );
    const tally = () => {
      picture.from(accountsEnd());
      count.textContent = t("accounts_chosen", { count: chosen().length, all: rows.length });
      all.textContent = every() ? t("nobody") : t("everybody");
    };
    const find = el("input", "choice-find");
    find.type = "search";
    find.placeholder = find.ariaLabel = t("find_an_account");
    find.oninput = () => {
      const text = find.value.toLowerCase().trim();
      for (const r of rows) r.node.hidden = !(r.Name + " " + r.Domain).toLowerCase().includes(text);
      tally();
    };
    const list = div("return-list", ...rows.map((r) => choiceRow(r, tally)));
    show(
      t("which_accounts_have_backups"),
      ...(rows.length > 12 ? [find] : []),
      div("choice-head", count, all),
      list,
      div(
        "actions",
        btn(t("close"), () => $("dialog").close()),
        btn(t("continue"), () => (removed().length && !added().length ? check() : often()), "primary"),
      ),
    );
    tally();
  }

  function often() {
    const cards = div(
      "choice-cards",
      ...rhythms.map((r) => {
        const box = el("input", "");
        box.type = "radio";
        box.name = "rhythm";
        box.checked = r === how;
        box.onchange = () => (how = r);
        return el(
          "label",
          "choice-card",
          box,
          icon(r.symbol),
          div("", el("strong", "", r.title), el("small", "", r.note)),
        );
      }),
    );
    cards.setAttribute("role", "radiogroup");
    cards.setAttribute("aria-labelledby", "modalTitle");
    const where = el("select", "");
    for (const p of targets)
      where.append(new Option(p.Name === "local" ? t("this_server") : p.Name, p.Name, false, p === target));
    where.onchange = () => {
      target = targets.find((p) => p.Name === where.value);
      picture.to(storageEnd());
    };
    const box = el("input", "");
    box.type = "checkbox";
    box.checked = later;
    box.onchange = () => (later = box.checked);
    show(
      t("how_often_question"),
      el(
        "p",
        "muted",
        added().length ? t("applies_to_accounts_starting_now") : t("applies_to_new_accounts_only"),
      ),
      cards,
      el(
        "label",
        "encryption-choice choice-later",
        box,
        div("", el("strong", "", t("new_accounts_too")), el("small", "", t("new_accounts_too_note"))),
      ),
      el(
        "details",
        "settings-more",
        el("summary", "", t("more_options")),
        ...(targets.length > 1 ? [el("label", "choice-where", t("destination"), where)] : []),
        encryption.label,
      ),
      div("actions", btn(t("back"), pick), btn(t("continue"), check, "primary")),
    );
  }

  function check() {
    const on = added(),
      off = removed(),
      fresh = on.filter((r) => !r.Known),
      size = fresh.reduce((sum, r) => sum + (r.Bytes || 0), 0),
      free = target.Usage?.Available;
    const line = (symbol, text, tone = "") => el("li", tone, icon(symbol), el("span", "", text));
    const facts = [];
    if (on.length) facts.push(line("site", accountNames(on)));
    if (size) {
      const need = fresh.every((r) => r.Bytes)
        ? t("needs_about", { size: bytes(size) })
        : t("needs_more_than", { size: bytes(size) });
      const room = !free
        ? ""
        : size > free
          ? t("it_may_not_fit", { free: bytes(free) })
          : t("space_is_free", { free: bytes(free) });
      facts.push(
        line(target.Type === "local" ? "server" : "box", need + " " + room, free && size > free ? "bad" : ""),
      );
    }
    if (on.length) facts.push(line("clock", t("first_backup_starts_now") + " " + how.then));
    if (fresh.length < on.length) facts.push(line("history", t("earlier_backups_continue")));
    if (off.length) facts.push(line("vault", t("backups_stop_for", { names: accountNames(off) })));
    if (ruleChanged())
      facts.push(
        line("plus", later ? t("new_accounts_start_with_backups") : t("new_accounts_start_without_backups")),
      );
    const title = on.length
      ? t("start_backups_for", { count: on.length })
      : off.length
        ? t("stop_backups_for", { count: off.length })
        : facts.length
          ? t("change_new_accounts")
          : t("nothing_changes");
    const go = btn(on.length ? t("begin") : off.length ? t("stop_backups") : t("save"), apply, "primary");
    go.disabled = !facts.length;
    show(
      title,
      facts.length ? el("ul", "return-facts", ...facts) : el("p", "", t("choose_an_account_first")),
      div("actions", btn(t("back"), on.length || !off.length ? often : pick), go),
    );
  }

  async function apply() {
    const on = added(),
      off = removed();
    const settings = {
      Destination: target.Name,
      Approval: GroupProfiles[target.Name],
      Encrypted: encryption.box.checked,
      Schedule: how.Schedule,
      Calendar: { Zone: browserZone(), EveryHours: how.EveryHours || 0, Weekdays: how.Weekdays || 0 },
      Retention: how.Retention,
    };
    if (ruleChanged()) await api(later ? "newAccountsOn" : "newAccountsOff", later ? settings : {});
    const list = [...off, ...on];
    for (const r of list) Object.assign(r, { step: "waiting", problem: "" });
    const box = div("return-list");
    let sent = false;
    const advice = () => (sent ? t("you_can_close_this_window") : t("keep_open_until_all_start"));
    const note = el("p", "muted", advice());
    note.setAttribute("role", "status");
    const draw = () => box.replaceChildren(...list.map((r) => progressRow(r)));
    const watching = () => $("dialog").open && box.isConnected;
    const over = (r) => ["ready", "stopped", "failed"].includes(r.step);
    if (list.length) {
      picture.phase("busy");
      show(on.length ? t("first_backups_are_running") : t("backups_are_stopping"), note, box);
      draw();
    }
    const follow = async () => {
      while (watching() && !list.every(over)) {
        await new Promise((next) => setTimeout(next, 2000));
        // Look only at accounts that had started before asking.
        const started = list.filter((r) => ["queued", "copying"].includes(r.step));
        if (!started.length) continue;
        try {
          const { Queue } = await api("queue");
          // An empty queue arrives as null.
          const jobOf = (r) =>
            Queue.Items?.find((i) => i.Account === r.Name && i.Job.Action === "backup")?.Job;
          const { Accounts } = started.every(jobOf) ? { Accounts: [] } : await api("list");
          for (const r of started) {
            const job = jobOf(r);
            const now = Accounts.find((a) => a.Name === r.Name);
            if (job) r.step = job.State === "Running" ? "copying" : "queued";
            else if (now?.Latest && !now.Failed) r.step = "ready";
            else Object.assign(r, { step: "failed", problem: t("the_last_job_needs_attention") });
          }
          note.textContent = advice();
        } catch (error) {
          if (error.locked || error.privacy) throw error;
          // The service still works on it. Show the reason and ask again.
          note.textContent = error.message;
        }
        if (watching()) draw();
      }
    };
    const following = follow();
    for (const r of list) {
      r.step = "sending";
      if (watching()) draw();
      try {
        await api(r.on ? "switchOn" : "switchOff", r.on ? settings : {}, r.Name);
        r.step = r.on ? "queued" : "stopped";
      } catch (error) {
        if (error.locked || error.privacy) throw error;
        Object.assign(r, { step: "failed", problem: error.message });
      }
    }
    sent = true;
    note.textContent = advice();
    if (watching()) draw();
    await load();
    await following;
    if (!$("dialog").open || (list.length && !box.isConnected)) return;
    await load();
    result(on, off);
  }

  function result(on, off) {
    const failed = [...on, ...off].filter((r) => r.step === "failed");
    const stopped = off.filter((r) => r.step === "stopped");
    const count = accounts.filter((a) => !a.Off && !a.Directory).length;
    for (const r of failed) r.on = !!r.On;
    picture.from(accountsEnd());
    picture.phase(failed.length ? "" : "live");
    show(
      failed.length ? t("some_accounts_need_attention") : t("accounts_have_backups", { count }),
      ...(on.length + failed.length
        ? [
            div(
              "return-list",
              ...[...new Set([...failed, ...on])].map((r) =>
                progressRow(
                  r,
                  how.title,
                  accounts.some((a) => a.Name === r.Name) &&
                    btn(
                      t("open"),
                      async () => {
                        $("dialog").close();
                        await load(r.Name, "history");
                      },
                      "link",
                    ),
                ),
              ),
            ),
          ]
        : []),
      ...(stopped.length ? [el("p", "", t("backups_stopped_for", { names: accountNames(stopped) }))] : []),
      ...(ruleChanged()
        ? [
            el(
              "p",
              "",
              later ? t("new_accounts_start_with_backups") : t("new_accounts_start_without_backups"),
            ),
          ]
        : []),
      div(
        "actions",
        btn(t("done"), () => $("dialog").close(), "primary"),
      ),
    );
  }
  pick();
}

function choiceRow(r, update) {
  r.box = el("input", "");
  r.box.type = "checkbox";
  r.box.checked = r.on;
  r.box.disabled = !!r.Issue;
  r.box.onchange = () => {
    r.on = r.box.checked;
    update();
  };
  const note = r.Problem
    ? el("small", "bad", said(r.Problem))
    : el("small", "", ...(r.Issue ? [said(r.Issue)] : addressParts(r.Domain)));
  r.node = el(
    "label",
    "return-row choice-row",
    r.box,
    div("", el("strong", "", r.Name), note),
    el("small", "muted", r.Bytes ? bytes(r.Bytes) : ""),
  );
  return r.node;
}

const choiceSteps = {
  waiting: t("step_waiting"),
  sending: t("step_starting"),
  queued: t("step_waiting"),
  copying: t("step_copying"),
  ready: t("step_ready"),
  stopped: t("step_stopped"),
};
function progressRow(r, ready = choiceSteps.ready, end) {
  const good = r.step === "ready" || r.step === "stopped",
    moving = r.step === "sending" || r.step === "copying";
  return div(
    "return-row",
    el(
      "span",
      "badge" + (good ? " good" : r.problem ? " fail" : ""),
      icon(good ? "check" : r.problem ? "problem" : "clock"),
    ),
    div(
      "",
      el("strong", "", r.Name),
      el("small", r.problem ? "bad" : "", r.problem || (r.step === "ready" ? ready : choiceSteps[r.step])),
    ),
    ...(end ? [end] : moving ? [div("band-pulse")] : []),
  );
}

function accountNames(list) {
  const names = list.slice(0, 8).map((r) => r.Name);
  const rest = list.length - names.length;
  return names.join(", ") + (rest ? " " + t("and_more_accounts", { count: rest }) : "");
}
