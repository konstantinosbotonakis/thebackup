const ftpLimit = (n) => {
  if (n === 0) return "Unlimited";
  if (n === -1) return "No quota support";
  if (n < 0) return "Quota unavailable";
  return n.toLocaleString() + " MB";
};
const ftpPath = (user) => (user.Folder ? "~/" + user.Folder : "Directory unavailable");

async function ftpReview(point) {
  notice();
  const seq = ++browseID;
  modal("FTP accounts", el("p", "", "Comparing saved logins with current accounts…"));
  const { FTP } = await api("ftpReview", { ID: point.ID });
  if (seq !== browseID || !$("dialog").open) return;
  const items = FTP.Accounts || [];
  const context = () => el("p", "ftp-context", active.Name + " · " + when(point.Time));
  if (!items.length) {
    modal("FTP accounts", context(), el("p", "", "There are no individual FTP accounts in this backup."));
    return;
  }
  const query = el("input", "");
  query.type = "search";
  query.placeholder = "Find a login or folder";
  query.setAttribute("aria-label", query.placeholder);
  const list = div("ftp-list");
  const count = el("span", "muted");
  count.setAttribute("role", "status");
  function draw() {
    const filter = query.value.trim().toLowerCase();
    const rows = document.createDocumentFragment();
    let n = 0;
    for (const entry of items) {
      const user = entry.Saved;
      if (!(user.Login + " " + user.Folder).toLowerCase().includes(filter)) continue;
      n++;
      const details = div(
        "grow",
        el("strong", "", user.Login),
        el("code", "", ftpPath(user)),
        el(
          "small",
          "",
          ftpLimit(user.QuotaMB) +
            " · " +
            (entry.Issue || (entry.Current ? "Settings changed" : "Login missing")),
        ),
      );
      const row = div("row", details);
      if (!entry.Issue) {
        const review = btn("Review", () => confirm(entry), "", "arrow");
        review.setAttribute("aria-label", "Review " + user.Login);
        row.append(review);
      }
      rows.append(row);
    }
    count.textContent = n + " of " + items.length;
    if (!n) rows.append(el("p", "muted", "No login or directory matches this search."));
    list.replaceChildren(rows);
  }
  function show() {
    modal(
      "FTP accounts",
      context(),
      el(
        "p",
        "",
        "Choose a login to review its directory and quota. Restore the directory’s files separately.",
      ),
      div("ftp-search", query, count),
      list,
      el("p", "muted", "Primary, anonymous and log-access accounts stay under cPanel control."),
    );
    draw();
  }
  function summary(title, user) {
    if (!user) return div("ftp-column", el("small", "", title), el("strong", "", "Login missing"));
    return div(
      "ftp-column",
      el("small", "", title),
      el("code", "", ftpPath(user)),
      el("strong", "", ftpLimit(user.QuotaMB)),
    );
  }
  function confirm(entry) {
    const create = !entry.Current,
      login = entry.Saved.Login;
    const keep = el("input", ""),
      ack = el("input", "");
    keep.type = ack.type = "checkbox";
    const password = el("p", "");
    const save = btn(
      create ? "Recreate login" : "Restore settings",
      () =>
        submit("restoreFTP", {
          ID: point.ID,
          Target: login,
          FTP: { Revision: entry.Revision, Confirm: true, KeepPassword: keep.checked },
        }),
      "primary",
      "ftp",
    );
    save.disabled = true;
    ack.onchange = () => {
      save.disabled = !ack.checked;
    };
    function passwordNotice() {
      ack.checked = false;
      save.disabled = true;
      password.className = keep.checked ? "bad" : "";
      password.textContent = keep.checked
        ? "Anyone who knows the previous password can sign in again."
        : "Set a new password in cPanel → FTP Accounts after recovery. The previous password will not work.";
    }
    keep.onchange = passwordNotice;
    passwordNotice();
    modal(
      create ? "Recreate FTP login?" : "Restore FTP settings?",
      el("p", "ftp-context", login),
      div("ftp-compare", summary("Current", entry.Current), summary("After restore", entry.Saved)),
      ...(create
        ? [
            ...(entry.CanKeepPassword
              ? [el("label", "restore-option ftp-check", keep, "Reuse the password from this backup")]
              : []),
            password,
            el("p", "muted", "To remove a recreated login, use FTP Accounts in cPanel."),
          ]
        : [
            el(
              "p",
              "",
              "The current password stays in place. The person using this login will have access to the restored directory.",
            ),
            el(
              "p",
              "muted",
              "Undo is available for up to 24 hours if the settings and directories stay unchanged.",
            ),
          ]),
      el("p", "muted", "Files stay where they are. This action only changes FTP access."),
      el("label", "restore-option ftp-check", ack, "I approve this directory and quota for " + login + "."),
      div("actions ftp-actions", btn("Go back", show), save),
    );
  }
  query.oninput = draw;
  show();
}

function ftpResult(job) {
  if (job.State !== "Completed") return el("small", "", job.Target);
  const action = job.FTPCreated
    ? job.FTPReset
      ? "Set a new password in cPanel → FTP Accounts."
      : "Saved password restored."
    : "Directory and quota verified.";
  return el(
    "small",
    job.FTPReset ? "ftp-reset" : "",
    job.Target +
      " · " +
      action +
      (job.CanUndo ? " Undo until " + when(new Date(Date.parse(job.Finished) + 86400000).toISOString()) : ""),
  );
}

function undoFTP(job) {
  modal(
    "Undo FTP settings?",
    el("p", "ftp-context", job.Target + " · " + when(job.Finished)),
    el(
      "p",
      "",
      "Return the login to its earlier directory and quota. The current password and files stay unchanged. Undo stops if the settings or directories have changed.",
    ),
    div(
      "actions ftp-actions",
      btn("Cancel", () => $("dialog").close()),
      btn("Undo FTP settings", () => submit("undoFTP", { ID: job.ID }), "primary", "history"),
    ),
  );
}
