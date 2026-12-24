const dbRights = (values) => (values?.length ? values.join(", ") : t("no_access"));
const dbAll = (values) => values?.includes("ALL PRIVILEGES");
const dbGrantCount = (n) => (n === 1 ? t("database", { n }) : t("databases_4", { n }));

function dbGrantRow(name, before, after) {
  return div(
    "db-grant",
    el("strong", "", name),
    el("div", "", el("small", "", t("current")), el("span", "", dbRights(before))),
    el("div", "", el("small", "", t("after")), el("span", "", dbRights(after))),
  );
}

async function databaseUsers(point, Engine) {
  const seq = ++browseID;
  const account = active.Name;
  const title = partLabels[Engine + "Users"];
  const data = { ID: point.ID, Engine };
  const context = () => el("p", "grant-context modal-note", account + " · " + when(point.Time));
  modal("database", title, el("p", "", t("reading_saved_logins")));
  const { DBUsers: users = {} } = await api("databaseUsers", data, account);
  if (seq !== browseID || !$("dialog").open) return;
  const entries = Object.entries(users);
  const query = el("input", "");
  query.type = "search";
  query.placeholder = t("find_a_login_or_database");
  query.setAttribute("aria-label", query.placeholder);
  const list = div("ftp-list");
  const count = el("small", "");
  count.setAttribute("role", "status");
  async function downloadUsers(Target = "") {
    // Recheck access even if the dialog has been open for a long time.
    const current = await api("databaseUsers", { ...data, Target }, account);
    if (seq !== browseID || !$("dialog").open || active.Name !== account) return;
    const content = { Version: 1, Account: account, Engine, Point: point.ID, Users: current.DBUsers || {} };
    const link = el("a", "");
    const url = URL.createObjectURL(
      new Blob([JSON.stringify(content, null, 2)], { type: "application/json" }),
    );
    link.href = url;
    link.download =
      account + "-" + Engine + "-" + (Target || "users") + "-" + point.ID.slice(0, 12) + ".json";
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  }
  function draw() {
    const term = query.value.trim().toLowerCase();
    const matches = entries.filter(([user, grants]) =>
      [user, ...Object.keys(grants)].some((name) => name.toLowerCase().includes(term)),
    );
    list.replaceChildren();
    count.textContent = t("of_3", { count: matches.length, count2: entries.length });
    if (!matches.length)
      list.append(el("p", "", entries.length ? t("no_matching_users") : t("there_are_no_database_users_in")));
    let cursor = 0;
    function more() {
      const end = Math.min(cursor + 50, matches.length);
      for (; cursor < end; cursor++) {
        const [user, grants] = matches[cursor];
        const names = Object.keys(grants);
        const select = btn(t("review"), () => compare(user), "", "arrow");
        select.setAttribute("aria-label", t("review_3", { user }));
        const download = btn("JSON", () => downloadUsers(user), "link", "down");
        download.setAttribute("aria-label", t("download_as_json", { user }));
        list.append(
          div(
            "row",
            div(
              "grow",
              el("strong", "", user),
              el(
                "small",
                "",
                names.length
                  ? dbGrantCount(names.length) +
                      " · " +
                      names.slice(0, 3).join(", ") +
                      (names.length > 3 ? "…" : "")
                  : t("no_database_access"),
              ),
            ),
            div("actions", download, select),
          ),
        );
      }
      if (cursor < matches.length) {
        const show = btn(
          t("show_more"),
          () => {
            show.remove();
            more();
          },
          "link",
        );
        list.append(show);
      }
    }
    more();
  }
  query.oninput = draw;
  function show() {
    modal(
      "database",
      title,
      context(),
      el("p", "", t("review_a_login_to_restore_its")),
      div("db-user-private", div("ftp-search", query, count), list),
      div(
        "actions",
        ...(entries.length ? [btn(t("download_all_as_json"), downloadUsers, "", "down")] : []),
        btn(t("done"), () => $("dialog").close()),
      ),
    );
  }
  async function compare(Target) {
    modal(
      "database",
      t("compare_access"),
      el("p", "db-user-private", t("reading_current_permissions_for", { target: Target })),
    );
    const { DBReview: review } = await api("dbUserReview", { ...data, Target }, account);
    if (seq !== browseID || !$("dialog").open) return;
    const create = review.Current === null;
    const replace = el("input", "");
    replace.type = "checkbox";
    const choices = [],
      rows = div("db-user-private");
    const description = create
      ? t("this_login_is_missing_thebackup_will")
      : t("the_existing_login_keeps_its_password");
    const next = btn(t("review_changes"), summary, "primary");
    const status = el("p", "muted");
    status.setAttribute("role", "status");
    function changes() {
      return choices
        .filter((row) => row.checked.checked)
        .map((row) => {
          const db = row.select.value;
          const before = Object.hasOwn(review.Current || {}, db) ? review.Current[db] : [];
          const after =
            replace.checked || dbAll(row.saved)
              ? row.saved
              : dbAll(before)
                ? before
                : [...new Set([...before, ...row.saved])].sort();
          return { source: row.source, db, before, after };
        })
        .filter(({ before, after }) => dbRights(before) !== dbRights(after));
    }
    function update() {
      for (const row of choices) {
        const db = row.select.value;
        row.live.textContent =
          t("current") + " · " + dbRights(Object.hasOwn(review.Current || {}, db) ? review.Current[db] : []);
      }
      const n = changes().length;
      status.textContent =
        (create ? t("create_login") + " · " : "") + t("will_change", { databases: dbGrantCount(n) });
      next.disabled = !create && !n;
    }
    replace.onchange = update;
    for (const [source, saved] of Object.entries(review.Saved)) {
      const checked = el("input", "");
      checked.type = "checkbox";
      const select = el("select", "");
      select.setAttribute("aria-label", t("destination_for", { source }));
      const live = el("small", "");
      const destinations = Object.hasOwn(review.Destinations, source) ? review.Destinations[source] : [];
      for (const db of destinations) {
        const current = Object.hasOwn(review.Current || {}, db) ? review.Current[db] : [];
        if (Engine === "postgres" && (!dbAll(saved) || (current.length && !dbAll(current)))) continue;
        select.append(new Option(db === source ? db : db + " · " + t("restored_copy_2"), db));
      }
      checked.disabled = !select.length;
      checked.onchange = select.onchange = update;
      const box = div(
        "db-user-choice",
        el("label", "", checked, el("strong", "", source)),
        el("small", "", t("saved_2") + " · " + dbRights(saved)),
      );
      if (checked.disabled)
        box.append(
          el(
            "p",
            "muted",
            !destinations.length
              ? t("restore_the_database_first")
              : t("cpanel_cannot_safely_apply_or_reverse"),
          ),
        );
      else {
        choices.push({ source, checked, select, live, saved });
        box.append(el("label", "mail-field", t("destination"), select), live);
      }
      rows.append(box);
    }
    function edit() {
      modal(
        "database",
        t("access_for", { target: Target }),
        context(),
        el("p", "db-user-private", description),
        ...(rows.children.length ? [rows] : [el("p", "", t("no_database_permissions_were_saved_for"))]),
        ...(!create && Engine === "mysql" && choices.length
          ? [el("label", "condition-check", replace, t("replace_current_privileges_on_selected_databases"))]
          : []),
        status,
        div("actions condition-actions", btn(t("back"), show), next),
      );
      update();
    }
    function summary() {
      const changed = changes();
      const request = {
        ...data,
        Target,
        DBUser: {
          Revision: review.Revision,
          Confirm: true,
          Replace: replace.checked,
          Targets: Object.fromEntries(changed.map((v) => [v.source, v.db])),
        },
      };
      modal(
        "database",
        create ? t("create_database_user") : t("change_database_permissions"),
        context(),
        div(
          "db-user-private",
          el("strong", "", Target),
          el("p", "", description),
          ...changed.map(({ db, before, after }) => dbGrantRow(db, before, after)),
        ),
        div(
          "actions condition-actions",
          btn(t("back"), edit),
          btn(
            create ? t("create_user") : t("apply_privileges"),
            () => submit("restoreDBUser", request),
            "primary",
          ),
        ),
      );
    }
    edit();
  }
  draw();
  show();
}

function dbUserResult(job) {
  const text = job.DBGrants ? t("updated", { databases: dbGrantCount(job.DBGrants) }) : "";
  return el(
    "small",
    job.DBCreated ? "ftp-reset" : "",
    [
      job.Target,
      text,
      job.DBCreated ? t("set_a_new_password_in_cpanel") : "",
      job.CanUndo
        ? t("undo_grants_until", { date: when(new Date(Date.parse(job.Finished) + 86400000).toISOString()) })
        : "",
    ]
      .filter(Boolean)
      .join(" · "),
  );
}

async function undoDBUser(job) {
  const seq = ++browseID;
  modal("history", t("undo_database_permissions"), el("p", "", t("checking_current_grants")));
  const { DBUndo } = await api("dbUserUndoReview", { ID: job.ID });
  if (seq !== browseID || !$("dialog").open) return;
  modal(
    "history",
    t("undo_database_permissions_2"),
    div(
      "db-user-private",
      el("strong", "", job.Target),
      el("p", "", t("the_login_and_password_stay_in")),
      ...DBUndo.map(({ Database, Before, After }) => dbGrantRow(Database, Before, After)),
    ),
    div(
      "actions condition-actions",
      btn(t("cancel"), () => $("dialog").close()),
      btn(t("undo_grants"), () => submit("undoDBUser", { ID: job.ID }), "primary"),
    ),
  );
}
