// Historical reads use their own administrator-only endpoints. The account
// selector and ordinary recovery actions continue to address the active record.
function historyOriginLine(origin) {
  return origin
    ? [
        el(
          "small",
          "history-origin",
          t("original_account") +
            " · " +
            [origin.Domain, t("uid", { uid: origin.UID }), creationDate(origin.Created)]
              .filter(Boolean)
              .join(" · "),
        ),
      ]
    : [];
}
function historyAccessButton() {
  return btn(t("account_histories"), accountHistories, "", "history");
}

async function accountHistories() {
  if (!isAdmin() || active.Directory) return;
  clearTimeout(timer);
  const account = active.Name;
  const view = div("history-workspace", el("p", "muted", t("checking_the_current_cpanel_account")));
  view.setAttribute("aria-live", "polite");
  $("view").replaceChildren(view);
  document.title = t("account_histories") + " · TheBackup";
  const { Histories: h } = await api("histories", {}, account);
  if (!view.isConnected || active?.Name !== account) return;
  view.replaceChildren();
  const back = btn(t("accounts"), () => load(account, "accounts"));
  const title = el("h1", "", t("account_histories"));
  title.tabIndex = -1;
  const top = div(
    "head",
    div("", title, el("p", "", account + " · " + t("only_server_administrators_can_open_previous"))),
    div(
      "actions",
      back,
      orphanButton(),
      btn(t("refresh"), () =>
        load(account, "history").then(() => {
          if (!active.Changed || active.Held) return accountHistories();
        }),
      ),
    ),
  );
  view.append(top);
  const live = div(
    "panel history-identity",
    div(
      "grow",
      el(
        "strong",
        "",
        h.Missing
          ? t("no_current_cpanel_account")
          : h.Changed
            ? t("this_username_belongs_to_a_different")
            : h.Suspended
              ? t("cpanel_account_suspended")
              : t("current_cpanel_account"),
      ),
      h.Live
        ? el(
            "p",
            "",
            [
              h.Domain,
              t("owner_2", { owner: h.Owner }),
              t("uid", { uid: h.Live.UID }),
              t("created_3", { date: creationDate(h.Live.Created) }),
            ]
              .filter(Boolean)
              .join(" · "),
          )
        : el("p", "", t("select_the_history_you_want_to")),
    ),
  );
  if (h.Changed) {
    live.append(
      el(
        "p",
        "muted",
        h.Entries.some((item) => item.Matches)
          ? t("a_previous_history_matches_this_cpanel")
          : t("start_a_separate_history_for_a"),
      ),
    );
    if (h.Destinations?.length)
      live.append(btn(t("start_separate_history"), () => separateHistory(h), "primary", "plus"));
  }
  if (h.Busy) live.append(el("p", "bad", t("finish_outstanding_work_or_check_the")));
  if (h.Suspended) live.append(el("p", "muted", t("enable_the_account_in_whm_before")));
  view.append(live, el("h2", "subhead", t("saved_histories")));
  const rows = div("panel history-rows");
  for (const entry of h.Entries) {
    const label = entry.Current
      ? entry.Held
        ? t("on_hold")
        : h.Missing || h.Changed
          ? t("disconnected")
          : t("active")
      : entry.Matches
        ? t("matches_current_account")
        : t("previous");
    const name = entry.Domain || account;
    const details = div(
      "grow",
      el("small", entry.Matches ? "ok" : entry.Current ? "scope-label" : "", label),
      el("strong", "", name),
      el(
        "small",
        "",
        t("created_3", { date: creationDate(entry.Created) }) + " · " + t("uid", { uid: entry.UID }),
      ),
      ...historyOriginLine(entry.Origin),
      el("code", "history-id", entry.ID.slice(0, 12)),
    );
    const count =
      entry.Count < 0
        ? t("check_storage")
        : entry.Count === 1
          ? t("recovery_point_3", { count: entry.Count.toLocaleString(locale) })
          : t("recovery_points_3", { count: entry.Count.toLocaleString(locale) });
    const stats = div("history-stats", el("strong", "", count));
    if (entry.Latest) stats.append(el("small", "", t("last_backup_3") + " · " + when(entry.Latest)));
    if (entry.Archived) stats.append(el("small", "", t("set_aside") + " · " + when(entry.Archived)));
    const tools = div(
      "actions",
      btn(t("inspect_backups"), () => historyPoints(h, entry), "", "folder"),
    );
    if (entry.Orphan) stats.append(orphanSummary(entry.Orphan));
    if (entry.CanExpire || entry.Orphan)
      tools.append(btn(t("retention"), () => orphanEditor(h, entry), "", "history"));
    if (entry.Select) tools.append(btn(t("select_for_recovery"), () => selectHistory(h, entry)));
    if (entry.Current && entry.Held) tools.append(btn(t("recovery_review"), () => load(account, "history")));
    if (entry.Current && !entry.Held && !h.Changed && !h.Missing)
      tools.append(btn(t("recovery_points_2"), () => load(account, "history")));
    rows.append(div("row", details, stats, tools));
  }
  view.append(rows);
  title.focus();
}

function historyContext(h, entry) {
  return div(
    "history-private",
    el("strong", "", h.Name + " · " + (entry.Domain || t("history", { id: entry.ID.slice(0, 12) }))),
    el(
      "p",
      "muted",
      t("uid", { uid: entry.UID }) + " · " + t("created_3", { date: creationDate(entry.Created) }),
    ),
    ...historyOriginLine(entry.Origin),
    el("code", "history-id", entry.ID),
  );
}

function separateHistory(h) {
  const dest = el("select", "");
  for (const p of h.Destinations) dest.append(new Option(p.Name, p.Name));
  const info = el("p", "muted");
  info.setAttribute("role", "status");
  const current = h.Entries[0];
  modal(
    "history",
    t("start_a_separate_history"),
    historyContext(h, current),
    el("p", "", t("the_previous_history_stays_private_the")),
    el(
      "p",
      "",
      t("new_account") + " · " + h.Live.Name + " · " + h.Domain + " · " + creationDate(h.Live.Created),
    ),
    el("label", "mail-field", t("storage_for_new_backups"), dest),
    info,
    accountConfirmation(
      h.Name,
      t("start_separate_history"),
      async () => {
        const p = h.Destinations[dest.selectedIndex];
        dest.disabled = true;
        info.textContent = t("initialising_and_verifying_storage");
        await api(
          "separateHistory",
          { ID: current.ID, Approval: p.Approval, Confirmation: h.Name, Destination: p.Name },
          h.Name,
        );
        $("dialog").close();
        selected.delete(h.Name);
        await load(h.Name, "history");
        notice(t("separate_history_created_review_backup_schedules"));
      },
      t("i_verified_that_the_current_account_2"),
    ),
  );
}

function selectHistory(h, entry) {
  modal(
    "history",
    t("select_this_history_for_recovery"),
    historyContext(h, entry),
    el("p", "", t("thebackup_will_put_this_history_on", { name: h.Name })),
    el("p", "", h.Missing ? t("next_choose_a_full_backup_to") : t("check_the_current_cpanel_identity_on")),
    accountConfirmation(
      h.Name,
      t("select_and_hold"),
      async () => {
        await api("selectHistory", { ID: entry.ID, Approval: entry.Select, Confirmation: h.Name }, h.Name);
        $("dialog").close();
        selected.delete(h.Name);
        await load(h.Name, "history");
        notice(t("history_selected_customer_access_remains_on"));
      },
      t("i_checked_the_saved_identity_and"),
    ),
  );
}

async function historyPoints(h, entry, copy = "") {
  const seq = ++browseID;
  const query = { HistoryID: entry.ID, Approval: h.Revision, Target: copy };
  const current = () => seq === browseID && $("dialog").open && active?.Name === h.Name;
  const source = el("select", "");
  source.append(new Option(t("primary_storage"), ""));
  for (const label of entry.Copies || []) source.append(new Option(t("secondary_2") + " · " + label, label));
  source.value = copy;
  source.onchange = () => historyPoints(h, entry, source.value).catch(report);
  const list = div(
    "history-points",
    el("p", "muted", t("checking_repository_identity_and_reading_recovery")),
  );
  list.setAttribute("role", "status");
  modal(
    "history",
    t("inspect_backups"),
    historyContext(h, entry),
    el("label", "mail-field", t("source"), source),
    list,
  );
  let result;
  try {
    result = await api("historyPoints", query, h.Name);
  } catch (error) {
    if (!current()) return;
    if (error.locked || error.status === 403) throw error;
    list.replaceChildren(el("p", "bad", error.message));
    return;
  }
  if (!current()) return;
  list.replaceChildren();
  if (!result.HistoryPoints?.length) list.append(el("p", "muted", t("no_verified_recovery_points_on_this")));
  for (const p of result.HistoryPoints || []) {
    const contents = p.Partial ? (p.Parts || []).map((k) => partLabels[k]).join(", ") : t("full_account");
    list.append(
      div(
        "row",
        div(
          "grow",
          el("strong", "", when(p.Time)),
          el("small", "", contents + " · " + bytes(p.Bytes)),
          el("small", "", p.ID.slice(0, 12)),
        ),
        div(
          "actions",
          btn(t("browse"), () => browse(p, ""), "", "folder"),
          btn(t("archive"), () => save(p, ""), "", "down"),
        ),
      ),
    );
  }
  function save(point, path) {
    if (!current()) return;
    download(point.ID, { history: entry.ID, copy, approval: h.Revision, path });
  }
  async function browse(p, path) {
    const turn = ++browseID;
    modal(
      "folder",
      t("browse_historical_files"),
      historyContext(h, entry),
      el("p", "muted", t("reading_files")),
    );
    const result = await api("historyBrowse", { ...query, ID: p.ID, Path: path }, h.Name);
    if (turn !== browseID || !$("dialog").open || active?.Name !== h.Name) return;
    const folder = div("history-points");
    const search = el("input", "");
    search.type = "search";
    search.placeholder = t("find_a_file_or_folder");
    search.setAttribute("aria-label", search.placeholder);
    const saveItem = (item) => {
      if (turn === browseID && active?.Name === h.Name)
        download(p.ID, { history: entry.ID, copy, approval: h.Revision, path: item });
    };
    const names = result.Entries || [];
    let limit = 60;
    function draw() {
      folder.replaceChildren();
      const q = search.value.toLowerCase().trim();
      const items = names.filter((n) => n.Name.toLowerCase().includes(q));
      for (const n of items.slice(0, limit)) {
        const item = n.Path.slice(1),
          directory = n.Type === "dir";
        folder.append(
          div(
            "row",
            div(
              "grow",
              directory
                ? btn(plainName(n.Name), () => browse(p, item), "link", "folder")
                : el("strong", "", plainName(n.Name)),
              el("small", "", directory ? t("folder") : bytes(n.Size)),
            ),
            ...(directory || n.Type === "file"
              ? [btn(directory ? t("download_folder") : t("download"), () => saveItem(item), "", "down")]
              : [el("small", "muted", t("unsupported_item"))]),
          ),
        );
      }
      if (!items.length) folder.append(el("p", "", t("no_matching_files")));
      if (items.length > limit)
        folder.append(
          btn(
            t("show_more"),
            () => {
              limit += 60;
              draw();
            },
            "link",
          ),
        );
    }
    search.oninput = () => {
      limit = 60;
      draw();
      folder.scrollTop = 0;
    };
    draw();
    modal(
      "folder",
      t("browse_historical_files"),
      historyContext(h, entry),
      el("p", "muted", when(p.Time) + " · " + (copy || t("primary_storage"))),
      div(
        "actions",
        btn(t("all_recovery_points"), () => historyPoints(h, entry, copy)),
        ...(path ? [btn(t("up_one_folder"), () => browse(p, path.split("/").slice(0, -1).join("/")))] : []),
      ),
      el("code", "history-path", "/" + path),
      search,
      folder,
    );
  }
}
