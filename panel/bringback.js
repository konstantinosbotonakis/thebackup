// Bring accounts back from a storage place on a new server. The window asks
// one thing at a time. The service does the work, so once every account has
// started, closing the window changes nothing.
function pickAccounts(picture, place, found, again) {
  const rows = found.map((f) => ({ ...f, key: "", state: f.Present ? "present" : "reading" }));
  const pair = () => rows.forEach((r) => (r.twins = rows.filter((o) => o !== r && o.Name === r.Name)));
  pair();
  const waiting = rows.filter((r) => r.state === "reading");
  const chosen = () => rows.filter((r) => r.on);
  const show = (title, ...items) => {
    modal("box", title, ...items);
    $("body").prepend(picture.element);
  };
  let nightly = true,
    conditions = [];

  function choose() {
    picture.phase("");
    const count = el("span", "muted");
    count.setAttribute("role", "status");
    const next = btn(t("continue"), review, "primary");
    const list = div("return-list", ...rows.map((r) => (r.node = div("return-row"))));
    const tally = () => {
      const reading = rows.filter((r) => r.state === "reading").length;
      count.textContent = reading
        ? t("reading_accounts", { count: reading })
        : t("accounts_chosen", { count: chosen().length, all: rows.length });
      next.disabled = !chosen().length;
    };
    // Draw one row at a time. Another one can hold a half-typed key.
    const draw = (r) => {
      const node = document.activeElement;
      const held = r.node.contains(node) || (r.held && node === document.body);
      r.node.replaceChildren(
        ...accountRow(r, () => {
          for (const o of r.on ? [r, ...r.twins] : [r]) draw(o);
          tally();
        }),
      );
      // The new row has new fields. While it is being read it has none to use.
      const next = held && r.node.querySelector("input:enabled, button");
      if (next) next.focus();
      r.held = held && !next;
    };
    const read = async (r) => {
      r.state = "reading";
      draw(r);
      tally();
      try {
        const data = { Destination: place, Path: r.Folder, Key: r.key };
        const [seen] = (await api("readFound", data)).Found;
        r.points = seen.Points || [];
        r.point = r.points[0]?.ID;
        r.state = seen.Encrypted ? "locked" : seen.Present ? "present" : r.point ? "ready" : "empty";
        // The folder keeps an older name when cPanel renamed the account.
        r.Name = seen.Name;
        pair();
        // The same account can be here twice. Start with one of them.
        r.on = r.state === "ready" && !r.twins.some((o) => o.on);
      } catch (error) {
        if (error.locked || error.privacy) throw error;
        r.state = r.key ? "locked" : "failed";
        r.problem = error.message;
        r.key = "";
      }
      if (!list.isConnected) return;
      draw(r);
      tally();
    };
    const reader = async () => {
      while (list.isConnected && waiting.length) await read(waiting.shift());
    };
    for (const r of rows) r.read = () => read(r).catch(report);
    show(
      rows.length ? t("which_accounts_come_back") : t("no_accounts_found"),
      ...(rows.length ? [list] : [el("p", "", t("no_accounts_found_help"))]),
      div("actions", count, btn(t("back"), again), ...(rows.length ? [next] : [])),
    );
    rows.forEach(draw);
    tally();
    Promise.all([reader(), reader()]).catch(report);
  }

  async function review() {
    const same = sameWindow();
    const { Items } = (await api("restoreConditions")).Conditions;
    if (!same()) return;
    conditions = (Items || []).filter((item) => !item.Disabled);
    // An account that is still being read chooses itself later. Only the ones
    // that this question names come back.
    const list = chosen();
    const terms = conditionChecks(conditions, t("bring_accounts_back"), () => start(list));
    const box = el("input", "");
    box.type = "checkbox";
    box.checked = nightly;
    box.onchange = () => (nightly = box.checked);
    const line = (symbol, text) => el("li", "", icon(symbol), el("span", "", text));
    const names = list.map((r) => r.Name);
    show(
      names.length === 1
        ? t("bring_one_back", { name: names[0] })
        : t("bring_back_count", { count: names.length }),
      el(
        "ul",
        "return-facts",
        line("accounts", t("created_in_cpanel_again")),
        line("database", t("files_databases_and_email")),
        line("dns", t("dns_is_not_changed")),
      ),
      el(
        "label",
        "encryption-choice",
        box,
        div(
          "",
          el("strong", "", t("nightly_backup_from_tomorrow")),
          el("small", "", t("nightly_backup_note")),
        ),
      ),
      ...(conditions.length ? [el("h3", "", t("restore_conditions")), terms.list] : []),
      div("actions", ...(conditions.length ? [terms.count] : []), btn(t("back"), choose), terms.button),
    );
  }

  async function start(list) {
    const box = div("return-list");
    let sent = false;
    const advice = () => (sent ? t("you_can_close_this_window") : t("keep_open_until_all_start"));
    const note = el("p", "muted", advice());
    note.setAttribute("role", "status");
    for (const r of list) Object.assign(r, { step: "waiting", problem: "" });
    const draw = () =>
      box.replaceChildren(
        ...list.map((r) =>
          div(
            "return-row",
            el("span", "badge " + (stepTones[r.step] || ""), icon(stepIcons[r.step] || "clock")),
            div(
              "",
              el("strong", "", r.Name),
              el("small", r.problem ? "bad" : "", r.problem || stepTexts[r.step]),
            ),
            ...(settled(r) || r.step === "waiting" ? [] : [div("band-pulse")]),
          ),
        ),
      );
    picture.phase("busy");
    show(t("accounts_are_coming_back"), note, box);
    draw();
    const open = () => $("dialog").open && box.isConnected;
    const follow = async () => {
      while (open() && !(sent && list.every(settled))) {
        await new Promise((next) => setTimeout(next, 2000));
        for (const r of list) {
          if (r.step === "waiting" || r.step === "sending" || settled(r)) continue;
          try {
            Object.assign(r, returnStep((await api("status", {}, r.Name)).Recovery));
            note.textContent = advice();
          } catch (error) {
            if (error.locked || error.privacy) throw error;
            // The service still works on it. Show the reason and ask again.
            note.textContent = error.message;
          }
        }
        if (open()) draw();
      }
      if (open()) done(list);
    };
    const following = follow();
    for (const r of list) {
      r.step = "sending";
      if (open()) draw();
      const send = (Acceptance) =>
        api(
          "bringBack",
          {
            Destination: place,
            Path: r.Folder,
            ID: r.point,
            Key: r.key,
            ...(nightly ? { Schedule: "04:00", Calendar: { Zone: browserZone() } } : {}),
            Acceptance,
          },
          r.Name,
        );
      try {
        await send().catch((error) => {
          // The service asks again for every account. The answer was given
          // before the start, as long as the conditions are still the same.
          if (JSON.stringify(error.review?.Items) !== JSON.stringify(conditions)) throw error;
          return send(accepted(error.review));
        });
        r.step = "queued";
      } catch (error) {
        if (error.locked || error.privacy) throw error;
        Object.assign(r, { step: "failed", problem: error.message });
      }
      r.key = "";
    }
    sent = true;
    note.textContent = advice();
    await following;
  }

  async function done(list) {
    const good = list.filter((r) => r.step === "back");
    picture.phase(good.length === list.length ? "live" : "");
    await load(active?.Name, tab);
    const visit = (r, title) =>
      btn(title, async () => {
        $("dialog").close();
        await load(r.Name, "history");
      });
    show(
      good.length === list.length
        ? t("accounts_are_back", { count: good.length })
        : t("some_accounts_are_back", { count: good.length, all: list.length }),
      el("p", "", good.length ? t("check_each_website_before_dns") : t("nothing_came_back")),
      div(
        "return-list",
        ...list.map((r) =>
          div(
            "return-row",
            el("span", "badge " + stepTones[r.step], icon(stepIcons[r.step])),
            div(
              "",
              el("strong", "", r.Name),
              el("small", r.problem ? "bad" : "", r.problem || stepTexts.back),
            ),
            ...(accounts.some((a) => a.Name === r.Name)
              ? [visit(r, r.step === "back" ? t("open") : t("review"))]
              : []),
          ),
        ),
      ),
      ...(good.length ? [el("p", "muted", t("nothing_is_deleted_after_return"))] : []),
      div(
        "actions",
        btn(t("done"), () => $("dialog").close(), "primary"),
      ),
    );
  }
  choose();
}

const stepTexts = {
  waiting: t("step_waiting"),
  sending: t("step_sending"),
  queued: t("step_waiting"),
  fetching: t("step_fetching"),
  creating: t("step_creating"),
  checking: t("step_checking"),
  back: t("step_back"),
};
const stepTones = { back: "good", failed: "fail" };
const stepIcons = { back: "check", failed: "problem" };
const settled = (r) => r.step === "back" || r.step === "failed";

// An account without a recovery review is active again.
function returnStep(recovery) {
  if (!recovery) return { step: "back" };
  const job = recovery.LastCreation;
  if (job?.State === "Queued") return { step: "queued" };
  if (job?.State === "Running") return { step: job.Stage === "applyAccount" ? "creating" : "fetching" };
  if (job?.State === "Review" && job.Return) return { step: "checking" };
  return { step: "failed", problem: said(job?.Problem) || t("return_needs_review") };
}

function accountRow(r, update) {
  const box = el("input", "");
  box.type = "checkbox";
  box.checked = !!r.on;
  box.disabled = r.state !== "ready";
  box.setAttribute("aria-label", r.Name);
  const text = (note, tone = "") => div("", el("strong", "", r.Name), el("small", tone, note));
  if (r.state === "ready") {
    const dates = el("select", "");
    dates.setAttribute("aria-label", t("backup_date_for", { name: r.Name }));
    for (const p of r.points) dates.append(new Option(when(p.Time), p.ID, false, p.ID === r.point));
    const size = el("small", "");
    const measure = () =>
      (size.textContent =
        bytes(r.points.find((p) => p.ID === r.point).Bytes) +
        " · " +
        t("backups_2", { count: r.points.length }));
    measure();
    dates.onchange = () => {
      r.point = dates.value;
      measure();
    };
    box.onchange = () => {
      r.on = box.checked;
      if (r.on) for (const o of r.twins) o.on = false;
      update();
    };
    return [box, div("", el("strong", "", r.Name), size), dates];
  }
  if (r.state !== "locked") {
    const notes = {
      present: t("already_on_this_server"),
      reading: t("reading_this_backup"),
      empty: t("no_full_backup_here"),
      failed: r.problem,
    };
    return [box, text(notes[r.state], r.state === "failed" ? "bad" : "")];
  }
  if (!r.asking)
    return [
      box,
      text(t("encrypted_needs_old_key")),
      btn(
        t("i_have_the_key"),
        () => {
          r.asking = true;
          update();
        },
        "link",
      ),
    ];
  const key = field("", "password");
  key.setAttribute("aria-label", t("key_of_the_old_server"));
  key.placeholder = t("key_of_the_old_server");
  const open = btn(t("open"), () => {
    if (!key.reportValidity()) return;
    r.key = key.value.trim();
    r.problem = "";
    return r.read();
  });
  return [box, text(r.problem || t("key_help"), r.problem ? "bad" : ""), div("return-key", key, open)];
}
