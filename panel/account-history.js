// Historical reads use their own administrator-only endpoints. The account
// selector and ordinary recovery actions continue to address the active record.
function historyOriginLine(origin) {
  return origin
    ? [
        el(
          "small",
          "history-origin",
          "Original account · " +
            [origin.Domain, "UID " + origin.UID, creationDate(origin.Created)].filter(Boolean).join(" · "),
        ),
      ]
    : [];
}
function historyAccessButton() {
  return btn("Account histories", accountHistories, "", "history");
}

async function accountHistories() {
  if (!isAdmin() || active.Directory) return;
  clearTimeout(timer);
  const account = active.Name;
  const view = div("history-workspace", el("p", "muted", "Checking the current cPanel account…"));
  view.setAttribute("aria-live", "polite");
  $("view").replaceChildren(view);
  document.title = "Account histories · TheBackup";
  const { Histories: h } = await api("histories", {}, account);
  if (!view.isConnected || active?.Name !== account) return;
  view.replaceChildren();
  const back = btn("Accounts", () => load(account, "accounts"));
  const title = el("h1", "", "Account histories");
  title.tabIndex = -1;
  const top = div(
    "head",
    div("", title, el("p", "", account + " · Only server administrators can open previous histories.")),
    div(
      "actions",
      back,
      orphanButton(),
      btn("Refresh", () =>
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
          ? "No current cPanel account"
          : h.Changed
            ? "This username belongs to a different account"
            : h.Suspended
              ? "cPanel account suspended"
              : "Current cPanel account",
      ),
      h.Live
        ? el(
            "p",
            "",
            [h.Domain, "Owner " + h.Owner, "UID " + h.Live.UID, "Created " + creationDate(h.Live.Created)]
              .filter(Boolean)
              .join(" · "),
          )
        : el(
            "p",
            "",
            "Select the history you want to recover. Verify that the account hasn’t moved or been renamed.",
          ),
    ),
  );
  if (h.Changed) {
    live.append(
      el(
        "p",
        "muted",
        h.Entries.some((item) => item.Matches)
          ? "A previous history matches this cPanel account. Select the matching history to review it before activation."
          : "Start a separate history for a new customer. Choose an earlier history only if you intend to give this account access to its backups.",
      ),
    );
    if (h.Destinations?.length)
      live.append(btn("Start separate history", () => separateHistory(h), "primary", "plus"));
  }
  if (h.Busy)
    live.append(
      el("p", "bad", "Finish outstanding work or check the last cPanel restore before changing histories."),
    );
  if (h.Suspended)
    live.append(
      el(
        "p",
        "muted",
        "Enable the account in WHM before starting a separate history or activating a recovery.",
      ),
    );
  view.append(live, el("h2", "subhead", "Saved histories"));
  const rows = div("panel history-rows");
  for (const entry of h.Entries) {
    const label = entry.Current
      ? entry.Held
        ? "On hold"
        : h.Missing || h.Changed
          ? "Disconnected"
          : "Active"
      : entry.Matches
        ? "Matches current account"
        : "Previous";
    const name = entry.Domain || account;
    const details = div(
      "grow",
      el("small", entry.Matches ? "ok" : entry.Current ? "scope-label" : "", label),
      el("strong", "", name),
      el("small", "", "Created " + creationDate(entry.Created) + " · UID " + entry.UID),
      ...historyOriginLine(entry.Origin),
      el("code", "history-id", entry.ID.slice(0, 12)),
    );
    const count =
      entry.Count < 0
        ? "Check storage"
        : entry.Count.toLocaleString() + (entry.Count === 1 ? " recovery point" : " recovery points");
    const stats = div("history-stats", el("strong", "", count));
    if (entry.Latest) stats.append(el("small", "", "Last backup · " + when(entry.Latest)));
    if (entry.Archived) stats.append(el("small", "", "Set aside · " + when(entry.Archived)));
    const tools = div(
      "actions",
      btn("Inspect backups", () => historyPoints(h, entry), "", "folder"),
    );
    if (entry.Orphan) stats.append(orphanSummary(entry.Orphan));
    if (entry.CanExpire || entry.Orphan)
      tools.append(btn("Retention", () => orphanEditor(h, entry), "", "history"));
    if (entry.Select) tools.append(btn("Select for recovery", () => selectHistory(h, entry)));
    if (entry.Current && entry.Held) tools.append(btn("Recovery review", () => load(account, "history")));
    if (entry.Current && !entry.Held && !h.Changed && !h.Missing)
      tools.append(btn("Recovery points", () => load(account, "history")));
    rows.append(div("row", details, stats, tools));
  }
  view.append(rows);
  title.focus();
}

function historyContext(h, entry) {
  return div(
    "history-private",
    el("strong", "", h.Name + " · " + (entry.Domain || "History " + entry.ID.slice(0, 12))),
    el("p", "muted", "UID " + entry.UID + " · Created " + creationDate(entry.Created)),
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
    "Start a separate history?",
    historyContext(h, current),
    el(
      "p",
      "",
      "The previous history stays private. The new account gets an empty repository with a new key. Saved schedules, customer permissions and reseller access stay off.",
    ),
    el("p", "", "New account · " + h.Live.Name + " · " + h.Domain + " · " + creationDate(h.Live.Created)),
    el("label", "mail-field", "Storage for new backups", dest),
    info,
    accountConfirmation(
      h.Name,
      "Start separate history",
      async () => {
        const p = h.Destinations[dest.selectedIndex];
        dest.disabled = true;
        info.textContent = "Initialising and verifying storage…";
        await api(
          "separateHistory",
          { ID: current.ID, Approval: p.Approval, Confirmation: h.Name, Destination: p.Name },
          h.Name,
        );
        $("dialog").close();
        selected.delete(h.Name);
        await load(h.Name, "history");
        notice("Separate history created. Review backup schedules and update the recovery vault.");
      },
      "I verified that the current account needs a new, empty history.",
    ),
  );
}

function selectHistory(h, entry) {
  modal(
    "Select this history for recovery?",
    historyContext(h, entry),
    el(
      "p",
      "",
      "TheBackup will put this history on hold. Customer access, reseller access, schedules and automatic expiry will stop for " +
        h.Name +
        ". Existing backups stay in storage.",
    ),
    el(
      "p",
      "",
      h.Missing
        ? "Next, choose a full backup to recreate the missing account."
        : "Check the current cPanel identity on the next screen. Activation is a separate step and will grant access to the selected history.",
    ),
    accountConfirmation(
      h.Name,
      "Select and hold",
      async () => {
        await api("selectHistory", { ID: entry.ID, Approval: entry.Select, Confirmation: h.Name }, h.Name);
        $("dialog").close();
        selected.delete(h.Name);
        await load(h.Name, "history");
        notice("History selected. Customer access remains on hold.");
      },
      "I checked the saved identity and the effect on current access.",
    ),
  );
}

async function historyPoints(h, entry, copy = "") {
  const seq = ++browseID;
  const query = { HistoryID: entry.ID, Approval: h.Revision, Target: copy };
  const current = () => seq === browseID && $("dialog").open && active?.Name === h.Name;
  const source = el("select", "");
  source.append(new Option("Primary storage", ""));
  for (const label of entry.Copies || []) source.append(new Option("Secondary · " + label, label));
  source.value = copy;
  source.onchange = () => historyPoints(h, entry, source.value).catch(report);
  const list = div(
    "history-points",
    el("p", "muted", "Checking repository identity and reading recovery points…"),
  );
  list.setAttribute("role", "status");
  modal("Inspect backups", historyContext(h, entry), el("label", "mail-field", "Source", source), list);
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
  if (!result.HistoryPoints?.length)
    list.append(el("p", "muted", "No verified recovery points on this source."));
  for (const p of result.HistoryPoints || []) {
    const contents = p.Partial ? (p.Parts || []).map((k) => partLabels[k]).join(", ") : "Full account";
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
          btn("Browse", () => browse(p, ""), "", "folder"),
          btn("Archive", () => save(p, ""), "", "down"),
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
    modal("Browse historical files", historyContext(h, entry), el("p", "muted", "Reading files…"));
    const result = await api("historyBrowse", { ...query, ID: p.ID, Path: path }, h.Name);
    if (turn !== browseID || !$("dialog").open || active?.Name !== h.Name) return;
    const folder = div("history-points");
    const search = el("input", "");
    search.type = "search";
    search.placeholder = "Find a file or folder";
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
              directory ? btn(n.Name, () => browse(p, item), "link", "folder") : el("strong", "", n.Name),
              el("small", "", directory ? "Folder" : bytes(n.Size)),
            ),
            ...(directory || n.Type === "file"
              ? [btn(directory ? "Download folder" : "Download", () => saveItem(item), "", "down")]
              : [el("small", "muted", "Unsupported item")]),
          ),
        );
      }
      if (!items.length) folder.append(el("p", "", "No matching files."));
      if (items.length > limit)
        folder.append(
          btn(
            "Show more",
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
      "Browse historical files",
      historyContext(h, entry),
      el("p", "muted", when(p.Time) + " · " + (copy || "Primary storage")),
      div(
        "actions",
        btn("All recovery points", () => historyPoints(h, entry, copy)),
        ...(path ? [btn("Up one folder", () => browse(p, path.split("/").slice(0, -1).join("/")))] : []),
      ),
      el("code", "history-path", "/" + path),
      search,
      folder,
    );
  }
}
