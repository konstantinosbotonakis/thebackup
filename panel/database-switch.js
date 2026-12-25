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

// MySQL and MariaDB exchange the tables while the website runs. PostgreSQL
// renames whole databases and needs every connection closed.
const switchesLive = (job) => /^mysql\//.test(job.Path || "") || job.DBEngine === "mysql";

// What a replacement costs, before anyone agrees to it.
function switchRisks(v, undo, point) {
  const risks = undo
    ? [t("risk_undo_newer_data", { copy: v.Copy }), t("risk_order_numbers"), t("risk_at_that_moment")]
    : [
        point ? t("risk_newer_data", { date: when(point.Time) }) : t("risk_newer_data_undated"),
        t("risk_payments"),
        t("risk_order_numbers"),
        t("risk_at_that_moment"),
        t("risk_versions"),
      ];
  return div(
    "switch-risks",
    el("strong", "", icon("problem"), t("read_before_you_continue")),
    el("ul", "", ...risks.map((risk) => el("li", "", risk))),
    el("p", "", undo ? t("undo_works_once") : t("current_data_stays_in", { copy: v.Copy })),
  );
}

function prepareDatabaseSwitch(point, engine, name, data) {
  modal(
    "database",
    t("prepare_a_replacement"),
    div(
      "db-switch-private",
      el("p", "", el("strong", "", name), " · ", active.Name, " · ", when(point.Time)),
      el(
        "p",
        "",
        engine === "mysql" ? t("replacement_needs_a_slot") : t("first_pause_application_writes_and_close"),
      ),
      el("p", "", t("the_live_database_stays_in_place")),
      div(
        "actions ftp-actions",
        btn(t("back_to_databases"), () => databases(point, engine)),
        btn(
          t("prepare_copy"),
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
  result.append(el("small", "", t("live_database") + " · ", el("code", "", job.Target)));
  if (job.State === "Completed") {
    const label = job.Action === "undoDatabase" ? t("restored_copy") : t("previous_data");
    result.append(el("small", "", label + " · ", el("code", "", job.Result)));
    if (job.CanUndo)
      result.append(
        el("small", "ok", switchesLive(job) ? t("undo_for_a_day") : t("undo_is_available_for_up_to")),
      );
  } else {
    result.append(el("small", "", t("second_database") + " · ", el("code", "", job.Result)));
    if (inProgress(job) && !switchesLive(job))
      result.append(el("small", "bad", t("keep_writes_paused_until_verification_finishes")));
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
      (tables === 1
        ? t("table", { tables: tables.toLocaleString(locale) })
        : t("tables", { tables: tables.toLocaleString(locale) })) +
        // A busy website can prevent the measurement.
        (size ? " · " + t("export", { bytes: bytes(size) }) : ""),
    ),
  );
  if (unique?.length) {
    column.append(
      el(
        "details",
        "",
        el("summary", "", t("only_here", { count: unique.length.toLocaleString(locale) })),
        el("ul", "", ...unique.map((table) => el("li", "", el("code", "", table)))),
      ),
    );
  }
  return column;
}

async function reviewDatabaseSwitch(job, undo) {
  const seq = ++browseID,
    account = active.Name;
  const title = undo ? t("review_database_undo") : t("review_database_replacement");
  modal("database", title, el("p", "db-switch-private", t("checking_both_databases_and_permissions")));
  const current = () => seq === browseID && active?.Name === account && $("dialog").open;
  let v;
  try {
    const response = await api(undo ? "databaseUndoReview" : "databaseSwapReview", { ID: job.ID });
    v = response.Swap;
  } catch (error) {
    if (!current()) return;
    if (error.status === 403 && active.Role === "Account") {
      error.message = t("database_replacement_is_no_longer_available");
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
  // Undo covers a day. Customers confirm with one tick instead of typing a name.
  const simple = isCustomer();
  if (simple) typed.value = v.Live;
  const ready = () => typed.value === v.Live && paused.checked;
  const apply = btn(
    undo ? t("undo_replacement") : t("replace_database"),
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
    "database",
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
          ? t("replaced", { date: when(job.Finished) })
          : point
            ? t("backup_from", { date: when(point.Time) })
            : t("copy_prepared", { date: when(job.Finished) }),
      ),
      div(
        "ftp-compare",
        switchColumn(t("live_now"), v.Live, v.CurrentTables, v.CurrentBytes, v.OnlyCurrent),
        switchColumn(
          undo ? t("previous_data") : t("restored_copy"),
          v.Copy,
          v.RestoredTables,
          v.RestoredBytes,
          v.OnlyRestored,
        ),
      ),
      ...(v.Engine === "mysql"
        ? [
            switchRisks(v, undo, point),
            el("label", "db-switch-confirm", paused, el("span", "", t("i_read_the_risks"))),
          ]
        : simple
          ? [
              el("p", "", undo ? t("site_uses_previous_data") : t("site_uses_backup_data", { copy: v.Copy })),
              ...(undo ? [] : [el("p", "muted", t("undo_until_something_is_written"))]),
              el(
                "label",
                "db-switch-confirm",
                paused,
                el("span", "", undo ? t("i_want_the_previous_data") : t("i_know_newer_data_disappears")),
              ),
            ]
          : [
              el(
                "p",
                "",
                undo
                  ? t("applications_using_will_see_the_previous", { live: v.Live, copy: v.Copy })
                  : t("applications_using_will_see_the_restored", { live: v.Live, copy: v.Copy }),
              ),
              el(
                "p",
                "muted",
                undo ? t("both_databases_will_stay_on_this") : t("check_the_result_before_resuming_writes"),
              ),
              el(
                "label",
                "db-switch-confirm",
                paused,
                el("span", "", t("ive_paused_writes_and_closed_connections")),
              ),
            ]),
      ...(simple ? [] : [el("label", "mail-field", t("type_to_confirm", { live: v.Live }), typed)]),
      div(
        "actions ftp-actions",
        btn(t("cancel"), () => $("dialog").close()),
        apply,
      ),
    ),
  );
}
