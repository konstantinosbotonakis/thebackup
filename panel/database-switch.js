function replacementPermission(parent, enabled) {
  const box = el("input", "");
  box.type = "checkbox";
  box.checked = enabled;
  parent.onchange = () => {
    box.disabled = !parent.checked;
    if (box.disabled) box.checked = false;
  };
  parent.onchange();
  return box;
}

function prepareDatabaseSwitch(point, engine, name, data) {
  modal(
    "Prepare a replacement?",
    div(
      "db-switch-private",
      el("p", "", el("strong", "", name), " · ", active.Name, " · ", when(point.Time)),
      el(
        "p",
        "",
        "First pause application writes and close database connections. TheBackup will restore this backup to a separate database and check both copies. This uses one database slot.",
      ),
      el(
        "p",
        "",
        "The live database stays in place until you review the copy in Activity and confirm the replacement.",
      ),
      div(
        "actions ftp-actions",
        btn("Back to databases", () => databases(point, engine)),
        btn(
          "Prepare copy",
          () => submit("restoreDatabase", { ...data, PrepareSwap: true }),
          "primary",
          "database",
        ),
      ),
    ),
  );
}

function switchResult(job) {
  const result = div("database-result");
  result.append(el("small", "", "Live database · ", el("code", "", job.Target)));
  if (job.State === "Completed") {
    const label = job.Action === "undoDatabase" ? "Restored copy" : "Previous data";
    result.append(el("small", "", label + " · ", el("code", "", job.Result)));
    if (job.CanUndo)
      result.append(
        el("small", "ok", "Undo is available for up to 24 hours while both databases remain unchanged."),
      );
  } else {
    result.append(el("small", "", "Second database · ", el("code", "", job.Result)));
    if (inProgress(job)) result.append(el("small", "bad", "Keep writes paused until verification finishes."));
  }
  return result;
}

function switchColumn(title, name, tables, size, unique) {
  const column = div(
    "ftp-column",
    el("small", "", title),
    el("strong", "", name),
    el(
      "span",
      "",
      tables.toLocaleString() + (tables === 1 ? " table" : " tables") + " · " + bytes(size) + " export",
    ),
  );
  if (unique?.length) {
    column.append(
      el(
        "details",
        "",
        el("summary", "", unique.length.toLocaleString() + " only here"),
        el("ul", "", ...unique.map((table) => el("li", "", el("code", "", table)))),
      ),
    );
  }
  return column;
}

async function reviewDatabaseSwitch(job, undo) {
  const seq = ++browseID,
    account = active.Name;
  const title = undo ? "Review database undo" : "Review database replacement";
  modal(title, el("p", "db-switch-private", "Checking both databases and permissions…"));
  const current = () => seq === browseID && active?.Name === account && $("dialog").open;
  let v;
  try {
    const response = await api(undo ? "databaseUndoReview" : "databaseSwapReview", { ID: job.ID });
    v = response.Swap;
  } catch (error) {
    if (!current()) return;
    if (error.status === 403 && active.Role === "Account") {
      error.message = "Database replacement is no longer available. Refresh to check your access.";
    }
    throw error;
  }
  if (!current()) return;
  const typed = el("input", "");
  typed.type = "text";
  typed.autocomplete = "off";
  typed.autocapitalize = "none";
  typed.spellcheck = false;
  const paused = el("input", "");
  paused.type = "checkbox";
  const ready = () => typed.value === v.Live && paused.checked;
  const apply = btn(
    undo ? "Undo replacement" : "Replace database",
    () => {
      if (!ready() || !current()) return;
      return submit(undo ? "undoDatabase" : "restoreDatabaseInPlace", {
        ID: job.ID,
        Approval: v.Revision,
        Confirmation: typed.value,
        Overwrite: true,
      });
    },
    "primary",
    undo ? "history" : "database",
  );
  typed.oninput = paused.onchange = () => {
    apply.disabled = !ready();
  };
  apply.disabled = true;
  const point = state.Points?.find((p) => p.ID === job.Point);
  modal(
    title,
    div(
      "db-switch-private creation-confirm",
      el(
        "p",
        "muted",
        account,
        " · ",
        partLabels[v.Engine],
        " · ",
        undo
          ? "Replaced " + when(job.Finished)
          : point
            ? "Backup from " + when(point.Time)
            : "Copy prepared " + when(job.Finished),
      ),
      div(
        "ftp-compare",
        switchColumn("Live now", v.Live, v.CurrentTables, v.CurrentBytes, v.OnlyCurrent),
        switchColumn(
          undo ? "Previous data" : "Restored copy",
          v.Copy,
          v.RestoredTables,
          v.RestoredBytes,
          v.OnlyRestored,
        ),
      ),
      el(
        "p",
        "",
        "Applications using ",
        el("strong", "", v.Live),
        " will see the ",
        undo ? "previous" : "restored",
        " data. All current tables move to ",
        el("code", "", v.Copy),
        ".",
      ),
      el(
        "p",
        "muted",
        undo
          ? "Both databases will stay on this account. This undo can run only once."
          : "Check the result before resuming writes. You can undo from Activity for up to 24 hours while both databases remain unchanged.",
      ),
      el(
        "label",
        "db-switch-confirm",
        paused,
        el("span", "", "I’ve paused writes and closed connections to both databases."),
      ),
      el("label", "mail-field", "Type " + v.Live + " to confirm", typed),
      div(
        "actions ftp-actions",
        btn("Cancel", () => $("dialog").close()),
        apply,
      ),
    ),
  );
}
