const ftpLimit = (n) => {
  if (n === 0) return t("unlimited");
  if (n === -1) return t("no_quota_support");
  if (n < 0) return t("quota_unavailable");
  return t("mb", { n: n.toLocaleString(locale) });
};
const ftpPath = (user) => (user.Folder ? "~/" + user.Folder : t("directory_unavailable"));

async function ftpReview(point) {
  notice();
  const seq = ++browseID;
  modal("ftp", t("ftp_accounts"), el("p", "", t("comparing_saved_logins_with_current_accounts")));
  const { FTP } = await api("ftpReview", { ID: point.ID });
  if (seq !== browseID || !$("dialog").open) return;
  const items = FTP.Accounts || [];
  const context = () => el("p", "ftp-context modal-note", active.Name + " · " + when(point.Time));
  if (!items.length) {
    modal("ftp", t("ftp_accounts"), context(), el("p", "", t("there_are_no_individual_ftp_accounts")));
    return;
  }
  const query = el("input", "");
  query.type = "search";
  query.placeholder = t("find_a_login_or_folder");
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
            (said(entry.Issue) || (entry.Current ? t("settings_changed") : t("login_missing"))),
        ),
      );
      const row = div("row", details);
      if (!entry.Issue) {
        const review = btn(t("review"), () => confirm(entry), "", "arrow");
        review.setAttribute("aria-label", t("review_5", { login: user.Login }));
        row.append(review);
      }
      rows.append(row);
    }
    count.textContent = t("of_6", { n, count: items.length });
    if (!n) rows.append(el("p", "muted", t("no_login_or_directory_matches_this")));
    list.replaceChildren(rows);
  }
  function show() {
    modal(
      "ftp",
      t("ftp_accounts"),
      context(),
      el("p", "", t("choose_a_login_to_review_its")),
      div("ftp-search", query, count),
      list,
      el("p", "muted", t("primary_anonymous_and_log_access_accounts")),
    );
    draw();
  }
  function summary(title, user) {
    if (!user) return div("ftp-column", el("small", "", title), el("strong", "", t("login_missing")));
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
      create ? t("recreate_login") : t("restore_settings"),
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
        ? t("anyone_who_knows_the_previous_password")
        : t("set_a_new_password_in_cpanel_2");
    }
    keep.onchange = passwordNotice;
    passwordNotice();
    modal(
      "ftp",
      create ? t("recreate_ftp_login") : t("restore_ftp_settings"),
      el("p", "ftp-context modal-note", login),
      div("ftp-compare", summary(t("current"), entry.Current), summary(t("after_restore"), entry.Saved)),
      ...(create
        ? [
            ...(entry.CanKeepPassword
              ? [el("label", "restore-option ftp-check", keep, t("reuse_the_password_from_this_backup"))]
              : []),
            password,
            el("p", "muted", t("to_remove_a_recreated_login_use")),
          ]
        : [
            el("p", "", t("the_current_password_stays_in_place")),
            el("p", "muted", t("undo_is_available_for_up_to_3")),
          ]),
      el("p", "muted", t("files_stay_where_they_are_this")),
      el("label", "restore-option ftp-check", ack, t("i_approve_this_directory_and_quota", { login })),
      div("actions ftp-actions", btn(t("go_back"), show), save),
    );
  }
  query.oninput = draw;
  show();
}

function ftpResult(job) {
  if (job.State !== "Completed") return el("small", "", job.Target);
  const action = job.FTPCreated
    ? job.FTPReset
      ? t("set_a_new_password_in_cpanel_3")
      : t("saved_password_restored")
    : t("directory_and_quota_verified");
  return el(
    "small",
    job.FTPReset ? "ftp-reset" : "",
    job.Target +
      " · " +
      (job.CanUndo
        ? t("undo_until_2", {
            action,
            date: when(new Date(Date.parse(job.Finished) + 86400000).toISOString()),
          })
        : action + ""),
  );
}

function undoFTP(job) {
  modal(
    "history",
    t("undo_ftp_settings_2"),
    el("p", "ftp-context modal-note", job.Target + " · " + when(job.Finished)),
    el("p", "", t("return_the_login_to_its_earlier")),
    div(
      "actions ftp-actions",
      btn(t("cancel"), () => $("dialog").close()),
      btn(t("undo_ftp_settings"), () => submit("undoFTP", { ID: job.ID }), "primary", "history"),
    ),
  );
}
