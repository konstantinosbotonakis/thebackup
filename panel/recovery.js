function creationDate(value) {
  const ts = Number(value) * 1000;
  return ts > 0 && ts < 8640000000000000 ? when(new Date(ts).toISOString()) : value;
}
function recoveryReview(info) {
  head(
    t("recovery_on_hold"),
    info.Name + " · " + storageKind(active.Destination),
    btn(t("refresh_checks"), () => load()),
    ...(info.HistoryCount || info.IdentityChanged ? [historyAccessButton()] : []),
  );
  $("view").append(
    div(
      "panel summary",
      metric(t("saved_jobs"), String(info.Plans), "plans"),
      metric(t("schedules"), String(info.Schedules), "history"),
      metric(t("protected_points_2"), String(info.Protected), "lock"),
    ),
  );
  const content = div(
    "panel settings recovery-review",
    el("h2", "", info.Directory ? t("check_the_directory") : t("check_the_hosting_account")),
    el("p", "", t("scheduled_backups_customer_access_and_automatic")),
  );
  if (info.Origin) content.append(...historyOriginLine(info.Origin));
  if (info.PreviousDomain) content.append(el("p", "", t("saved_domain") + " · " + info.PreviousDomain));
  if (info.Rebuilt) content.append(el("p", "", t("recovery_points_were_verified_in_a")));
  if (info.Directory) {
    content.append(el("code", "", info.PreviousHome));
  } else {
    content.append(
      el(
        "p",
        "",
        t("saved_account") +
          " · " +
          uidText(info.PreviousUID) +
          " · " +
          info.PreviousHome +
          " · " +
          t("created_2", { date: creationDate(info.PreviousCreated) }),
      ),
    );
    if (info.Ready) {
      content.append(
        el(
          "p",
          "",
          t("current_account") +
            " · " +
            uidText(info.CurrentUID) +
            " · " +
            info.CurrentHome +
            " · " +
            t("created_2", { date: creationDate(info.CurrentCreated) }),
        ),
      );
      if (info.CurrentOwner) content.append(el("p", "", t("current_whm_owner") + " · " + info.CurrentOwner));
      if (info.Domain) content.append(el("p", "", t("current_domain") + " · " + info.Domain));
      if (info.IdentityChanged) content.append(el("p", "bad", t("the_hosting_account_has_changed_check")));
      content.append(
        el(
          "p",
          "",
          t("customer_access_after_activation") +
            " · " +
            [t("home_backups"), ...(info.Access || []).map((name) => said(name))].join(", "),
        ),
      );
      content.append(
        el(
          "p",
          "",
          info.ResellerRetained
            ? t("reseller_keeps_access_to", {
                resellerName: info.ResellerName,
                value: [
                  t("recovery_history_and_activity_2"),
                  ...(info.ResellerRights || []).map((key) => resellerLabels[key]),
                ].join(", "),
              })
            : t("no_reseller_access_will_be_granted"),
        ),
      );
    }
  }
  if (info.LastCreation) {
    const summary = recoveryStatus(info.LastCreation);
    content.append(summary.text);
    if (summary.live) {
      $("view").append(content);
      return;
    }
  }
  if (info.Missing) {
    content.append(selectAccountBackup(info));
  } else if (!info.Ready) {
    content.append(
      el(
        "p",
        "bad",
        info.Directory ? t("the_directory_is_missing_or_its") : t("the_account_is_unavailable_or_suspended"),
      ),
    );
  } else {
    content.append(el("p", "", t("activation_checks_the_backup_repository_and")));
    content.append(
      btn(
        info.IdentityChanged ? t("review_account_change") : t("review_activation"),
        () => confirmRecovery(info),
        "primary",
      ),
    );
  }
  $("view").append(content);
}

function confirmRecovery(info) {
  const name = el("input", "");
  name.type = "text";
  name.autocomplete = "off";
  const progress = el("p", "muted");
  progress.setAttribute("role", "status");
  const checked = el("input", "");
  checked.type = "checkbox";
  const transfer =
    info.LastCreation && (info.LastCreation.Unconfirmed || info.LastCreation.State === "Review");
  const verify = transfer || info.IdentityChanged || info.Origin;
  const activate = btn(
    info.IdentityChanged ? t("bind_account_and_activate") : t("activate"),
    async () => {
      const done = whenDone();
      progress.textContent = t("checking_the_repository_and_rebuilding_the");
      try {
        await api(
          "activateRecovery",
          {
            ID: name.value,
            Approval: info.Approval,
            Rebind: info.IdentityChanged,
            Reviewed: info.LastCreation?.ID || "",
          },
          info.Name,
        );
      } finally {
        progress.textContent = "";
      }
      if (!done()) return;
      await load(info.Name, "history");
      notice(t("recovery_activated_automatic_expiry_remains_suspended"));
    },
    "primary",
  );
  activate.disabled = true;
  name.oninput = checked.onchange = () => {
    activate.disabled = name.value !== info.Name || (verify && !checked.checked);
  };
  modal(
    "history",
    info.IdentityChanged ? t("bind_a_changed_account") : t("activate_recovered_settings"),
    el(
      "p",
      "",
      info.Directory ? t("confirm_this_is_the_intended_directory") : t("only_continue_if_the_current_owner"),
    ),
    ...historyOriginLine(info.Origin),
    ...(info.IdentityChanged
      ? [
          div(
            "history-private",
            el(
              "p",
              "",
              t("saved_2") +
                " · " +
                (info.PreviousDomain || info.Name) +
                " · " +
                uidText(info.PreviousUID) +
                " · " +
                creationDate(info.PreviousCreated),
            ),
            el(
              "p",
              "",
              t("current") +
                " · " +
                (info.Domain || info.Name) +
                " · " +
                uidText(info.CurrentUID) +
                " · " +
                creationDate(info.CurrentCreated),
            ),
            el("p", "bad", t("current_whm_owner") + " · " + info.CurrentOwner),
          ),
        ]
      : []),
    ...(verify
      ? [
          el(
            "label",
            "condition-check",
            checked,
            transfer ? t("i_checked_the_cpanel_transfer_report") : t("i_verified_that_the_current_account"),
          ),
        ]
      : []),
    el("label", "mail-field", t("type_to_confirm_3", { name: info.Name }), name),
    progress,
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      activate,
    ),
  );
}

function expiryNotice() {
  const target = active.Name;
  const review = () => {
    const ids = new Set((state.Points || []).map((p) => p.ID));
    const pinned = Object.keys(state.Notes || {}).filter((id) => state.Notes[id].Pinned);
    const count = pinned.filter((id) => ids.has(id)).length;
    const unmatched = pinned.length - count;
    const acknowledge = el("input", "");
    acknowledge.type = "checkbox";
    const plans = (state.Plans || []).filter((p) => p.Retention.Last);
    const rules = state.Retention.Last
      ? [{ Name: t("default_backup"), Retention: state.Retention }, ...plans]
      : plans;
    const lines = rules.map(({ Name, Retention: r }) =>
      el(
        "p",
        "",
        Name +
          " · " +
          t("last", { last: r.Last }) +
          " · " +
          t("daily_2", { daily: r.Daily }) +
          " · " +
          t("weekly", { weekly: r.Weekly }) +
          " · " +
          t("monthly", { monthly: r.Monthly }),
      ),
    );
    const resume = btn(
      t("resume_automatic_expiry"),
      async () => {
        await api("resumeExpiry", { ID: target, AcknowledgeMissingPins: acknowledge.checked }, target);
        $("dialog").close();
        await load(target);
        notice(t("the_saved_retention_rules_are_active"));
      },
      "primary",
    );
    resume.disabled = unmatched > 0;
    acknowledge.onchange = () => {
      resume.disabled = !acknowledge.checked;
    };
    modal(
      "history",
      t("review_automatic_expiry"),
      el("p", "modal-note", target + " · " + t("protected_recovery_points", { count })),
      ...(unmatched
        ? [
            el("p", "bad", t("the_catalogue_could_not_match_saved", { unmatched })),
            el("label", "restore-option", acknowledge, t("i_have_reviewed_the_unmatched_protections")),
          ]
        : []),
      ...lines,
      el(
        "p",
        "",
        rules.length ? t("check_for_changes_made_since_the") : t("no_expiry_limits_are_configured_removing"),
      ),
      div(
        "actions",
        btn(t("keep_suspended"), () => $("dialog").close()),
        resume,
      ),
    );
  };
  return div(
    "recovery-notice",
    div(
      "grow",
      el("strong", "", t("automatic_expiry_suspended")),
      el("small", "", t("check_protection_flags_and_retention_after")),
    ),
    btn(t("review_expiry"), review),
  );
}

async function vaultView() {
  const seq = revision;
  const { Vault: v } = await api("vaultStatus");
  if (seq !== revision || tab !== "vault") return;
  if (!v.Configured) {
    $("view").append(band(t("no_recovery_vault_linked"), t("vault_text")));
    empty(t("vault_link"), t("use_the_server_command_line_to"));
    $("view").append(el("p", "muted", t("vault_and_encryption")));
    return;
  }
  const running = ["Running", "Queued"].includes(v.Status);
  const clock = el("input", "");
  clock.type = "time";
  clock.ariaLabel = t("vault_every_day");
  clock.value = v.Schedule;
  const run = btn(
    t("back_up_now"),
    async () => {
      await api("vaultBackup");
      await load();
      notice();
    },
    "primary",
  );
  const save = btn(t("save_schedule"), async () => {
    if (!clock.reportValidity()) return;
    await api("vaultSchedule", { Schedule: clock.value });
    await load();
    notice(clock.value ? t("daily_vault_backup_scheduled") : t("automatic_vault_backups_are_off"));
  });
  run.disabled = save.disabled = clock.disabled = running;
  const clear = btn(
    t("clear"),
    () => {
      clock.value = "";
    },
    "link",
  );
  clear.disabled = running;
  const good = !!v.LastSuccess && !v.LastSuccess.startsWith("0001");
  const failed = ["Failed", "Interrupted"].includes(v.Status);
  $("view").append(
    band(
      running ? t("vault_running") : failed ? t("vault_failed") : good ? t("vault_good") : t("vault_empty"),
      good ? t("vault_verified", { time: ago(v.LastSuccess) }) : t("vault_text"),
      run,
      ...(running ? [div("band-pulse")] : []),
    ),
    div(
      "settings-form",
      el(
        "section",
        "panel settings card",
        el("p", "sentence", t("vault_every_day"), " ", clock, " UTC."),
        el("p", "muted", t("clear_the_time_for_manual_backups")),
        div("actions", save, clear),
      ),
      el(
        "section",
        "panel settings card",
        el("h2", "", t("configuration_backup")),
        el("p", "", t("this_saves_keys_destinations_schedules_access")),
        el("p", "", t("keep_the_vault_password_and_ssh")),
        factLine(t("last_attempt") + " " + when(v.LastAttempt), said(v.Status)),
        ...(v.Problem ? [el("p", "bad", said(v.Problem))] : []),
      ),
    ),
  );
  if (running) renderLater();
}
