const dbRights = (values) => (values?.length ? values.join(", ") : "No access");
const dbAll = (values) => values?.includes("ALL PRIVILEGES");
const dbGrantCount = (n) => n + " database" + (n === 1 ? "" : "s");

function dbGrantRow(name, before, after) {
  return div(
    "db-grant",
    el("strong", "", name),
    el("div", "", el("small", "", "Current"), el("span", "", dbRights(before))),
    el("div", "", el("small", "", "After"), el("span", "", dbRights(after))),
  );
}

async function databaseUsers(point, Engine) {
  const seq = ++browseID;
  const account = active.Name;
  const title = partLabels[Engine + "Users"];
  const data = { ID: point.ID, Engine };
  const context = () => el("p", "grant-context", account + " · " + when(point.Time));
  modal(title, el("p", "", "Reading saved logins…"));
  const { DBUsers: users = {} } = await api("databaseUsers", data, account);
  if (seq !== browseID || !$("dialog").open) return;
  const entries = Object.entries(users);
  const query = el("input", "");
  query.type = "search";
  query.placeholder = "Find a login or database";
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
    count.textContent = matches.length + " of " + entries.length;
    if (!matches.length)
      list.append(
        el("p", "", entries.length ? "No matching users." : "There are no database users in this backup."),
      );
    let cursor = 0;
    function more() {
      const end = Math.min(cursor + 50, matches.length);
      for (; cursor < end; cursor++) {
        const [user, grants] = matches[cursor];
        const names = Object.keys(grants);
        const select = btn("Review", () => compare(user), "", "arrow");
        select.setAttribute("aria-label", "Review " + user);
        const download = btn("JSON", () => downloadUsers(user), "link", "down");
        download.setAttribute("aria-label", "Download " + user + " as JSON");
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
                  : "No database access",
              ),
            ),
            div("actions", download, select),
          ),
        );
      }
      if (cursor < matches.length) {
        const show = btn(
          "Show more",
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
      title,
      context(),
      el(
        "p",
        "",
        "Review a login to restore its access. The JSON file contains usernames and privileges. It excludes passwords and database contents.",
      ),
      div("db-user-private", div("ftp-search", query, count), list),
      div(
        "actions",
        ...(entries.length ? [btn("Download all as JSON", downloadUsers, "", "down")] : []),
        btn("Done", () => $("dialog").close()),
      ),
    );
  }
  async function compare(Target) {
    modal("Compare access", el("p", "db-user-private", "Reading current permissions for " + Target + "…"));
    const { DBReview: review } = await api("dbUserReview", { ...data, Target }, account);
    if (seq !== browseID || !$("dialog").open) return;
    const create = review.Current === null;
    const replace = el("input", "");
    replace.type = "checkbox";
    const choices = [],
      rows = div("db-user-private");
    const description = create
      ? "This login is missing. TheBackup will create it without saving its new password. Set a password in cPanel before connecting your application."
      : "The existing login keeps its password. Only selected database permissions can change.";
    const next = btn("Review changes", summary, "primary");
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
          "Current · " + dbRights(Object.hasOwn(review.Current || {}, db) ? review.Current[db] : []);
      }
      const n = changes().length;
      status.textContent = (create ? "Create login · " : "") + dbGrantCount(n) + " will change";
      next.disabled = !create && !n;
    }
    replace.onchange = update;
    for (const [source, saved] of Object.entries(review.Saved)) {
      const checked = el("input", "");
      checked.type = "checkbox";
      const select = el("select", "");
      select.setAttribute("aria-label", "Destination for " + source);
      const live = el("small", "");
      const destinations = Object.hasOwn(review.Destinations, source) ? review.Destinations[source] : [];
      for (const db of destinations) {
        const current = Object.hasOwn(review.Current || {}, db) ? review.Current[db] : [];
        if (Engine === "postgres" && (!dbAll(saved) || (current.length && !dbAll(current)))) continue;
        select.append(new Option(db === source ? db : db + " · restored copy", db));
      }
      checked.disabled = !select.length;
      checked.onchange = select.onchange = update;
      const box = div(
        "db-user-choice",
        el("label", "", checked, el("strong", "", source)),
        el("small", "", "Saved · " + dbRights(saved)),
      );
      if (checked.disabled)
        box.append(
          el(
            "p",
            "muted",
            !destinations.length
              ? "Restore the database first."
              : "cPanel cannot safely apply or reverse partial PostgreSQL privileges.",
          ),
        );
      else {
        choices.push({ source, checked, select, live, saved });
        box.append(el("label", "mail-field", "Destination", select), live);
      }
      rows.append(box);
    }
    function edit() {
      modal(
        "Access for " + Target,
        context(),
        el("p", "db-user-private", description),
        ...(rows.children.length
          ? [rows]
          : [el("p", "", "No database permissions were saved for this login.")]),
        ...(!create && Engine === "mysql" && choices.length
          ? [
              el(
                "label",
                "condition-check",
                replace,
                "Replace current privileges on selected databases. Leave unchecked to keep existing privileges.",
              ),
            ]
          : []),
        status,
        div("actions condition-actions", btn("Back", show), next),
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
        create ? "Create database user?" : "Change database permissions?",
        context(),
        div(
          "db-user-private",
          el("strong", "", Target),
          el("p", "", description),
          ...changed.map(({ db, before, after }) => dbGrantRow(db, before, after)),
        ),
        div(
          "actions condition-actions",
          btn("Back", edit),
          btn(create ? "Create user" : "Apply privileges", () => submit("restoreDBUser", request), "primary"),
        ),
      );
    }
    edit();
  }
  draw();
  show();
}

function dbUserResult(job) {
  const text = job.DBGrants ? dbGrantCount(job.DBGrants) + " updated" : "";
  return el(
    "small",
    job.DBCreated ? "ftp-reset" : "",
    [
      job.Target,
      text,
      job.DBCreated ? "Set a new password in cPanel before connecting." : "",
      job.CanUndo
        ? "Undo grants until " + when(new Date(Date.parse(job.Finished) + 86400000).toISOString())
        : "",
    ]
      .filter(Boolean)
      .join(" · "),
  );
}

async function undoDBUser(job) {
  const seq = ++browseID;
  modal("Undo database permissions", el("p", "", "Checking current grants…"));
  const { DBUndo } = await api("dbUserUndoReview", { ID: job.ID });
  if (seq !== browseID || !$("dialog").open) return;
  modal(
    "Undo database permissions?",
    div(
      "db-user-private",
      el("strong", "", job.Target),
      el("p", "", "The login and password stay in place. Undo stops if the selected grants have changed."),
      ...DBUndo.map(({ Database, Before, After }) => dbGrantRow(Database, Before, After)),
    ),
    div(
      "actions condition-actions",
      btn("Cancel", () => $("dialog").close()),
      btn("Undo grants", () => submit("undoDBUser", { ID: job.ID }), "primary"),
    ),
  );
}
