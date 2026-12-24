function creationDate(value) {
  const ts = Number(value) * 1000;
  return ts > 0 && ts < 8640000000000000 ? when(new Date(ts).toISOString()) : value;
}
function recoveryReview(info) {
  head(
    "Recovery on hold",
    info.Name + " · " + active.Destination,
    btn("Refresh checks", () => load()),
    ...(info.HistoryCount || info.IdentityChanged ? [historyAccessButton()] : []),
  );
  $("view").append(
    div(
      "panel summary",
      metric("Saved jobs", String(info.Plans), "plans"),
      metric("Schedules", String(info.Schedules), "history"),
      metric("Protected points", String(info.Protected), "lock"),
    ),
  );
  const content = div(
    "panel settings recovery-review",
    el("h2", "", info.Directory ? "Check the directory" : "Check the hosting account"),
    el("p", "", "Scheduled backups, customer access and automatic expiry are suspended."),
  );
  if (info.Origin) content.append(...historyOriginLine(info.Origin));
  if (info.PreviousDomain) content.append(el("p", "", "Saved domain · " + info.PreviousDomain));
  if (info.Rebuilt)
    content.append(
      el(
        "p",
        "",
        "Recovery points were verified in a new local repository. Keep an independent off-site copy.",
      ),
    );
  if (info.Directory) {
    content.append(el("code", "", info.PreviousHome));
  } else {
    content.append(
      el(
        "p",
        "",
        "Saved account · UID " +
          info.PreviousUID +
          " · " +
          info.PreviousHome +
          " · created " +
          creationDate(info.PreviousCreated),
      ),
    );
    if (info.Ready) {
      content.append(
        el(
          "p",
          "",
          "Current account · UID " +
            info.CurrentUID +
            " · " +
            info.CurrentHome +
            " · created " +
            creationDate(info.CurrentCreated),
        ),
      );
      if (info.CurrentOwner) content.append(el("p", "", "Current WHM owner · " + info.CurrentOwner));
      if (info.Domain) content.append(el("p", "", "Current domain · " + info.Domain));
      if (info.IdentityChanged)
        content.append(
          el(
            "p",
            "bad",
            "The hosting account has changed. Check who owns it before giving this account access to the recovered history.",
          ),
        );
      content.append(
        el(
          "p",
          "",
          "Customer access after activation · " + ["Home backups", ...(info.Access || [])].join(", "),
        ),
      );
      content.append(
        el(
          "p",
          "",
          info.ResellerRetained
            ? "Reseller " +
                info.ResellerName +
                " keeps access to " +
                [
                  "recovery history and activity",
                  ...(info.ResellerRights || []).map((key) => resellerLabels[key]),
                ].join(", ") +
                "."
            : "No reseller access will be granted.",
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
        info.Directory
          ? "The directory is missing or its ownership or permissions are unsafe. Check it on the server and refresh."
          : "The account is unavailable or suspended. Restore or enable it in WHM and refresh the checks.",
      ),
    );
  } else {
    content.append(
      el(
        "p",
        "",
        "Activation checks the backup repository and rebuilds the recovery list. Only future schedules run. Automatic expiry stays off until you review it separately.",
      ),
    );
    content.append(
      btn(
        info.IdentityChanged ? "Review account change" : "Review activation",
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
    info.IdentityChanged ? "Bind account and activate" : "Activate",
    async () => {
      progress.textContent = "Checking the repository and rebuilding the catalogue…";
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
      $("dialog").close();
      await load(info.Name, "history");
      notice("Recovery activated. Automatic expiry remains suspended.");
    },
    "primary",
  );
  activate.disabled = true;
  name.oninput = checked.onchange = () => {
    activate.disabled = name.value !== info.Name || (verify && !checked.checked);
  };
  modal(
    info.IdentityChanged ? "Bind a changed account?" : "Activate recovered settings?",
    el(
      "p",
      "",
      info.Directory
        ? "Confirm this is the intended directory on this server."
        : "Only continue if the current owner should have access to this backup history.",
    ),
    ...historyOriginLine(info.Origin),
    ...(info.IdentityChanged
      ? [
          div(
            "history-private",
            el(
              "p",
              "",
              "Saved · " +
                (info.PreviousDomain || info.Name) +
                " · UID " +
                info.PreviousUID +
                " · " +
                creationDate(info.PreviousCreated),
            ),
            el(
              "p",
              "",
              "Current · " +
                (info.Domain || info.Name) +
                " · UID " +
                info.CurrentUID +
                " · " +
                creationDate(info.CurrentCreated),
            ),
            el("p", "bad", "Current WHM owner · " + info.CurrentOwner),
          ),
        ]
      : []),
    ...(verify
      ? [
          el(
            "label",
            "condition-check",
            checked,
            transfer
              ? "I checked the cPanel transfer report, account ownership and recovered data."
              : "I verified that the current account may access the previous backups.",
          ),
        ]
      : []),
    el("label", "mail-field", "Type " + info.Name + " to confirm", name),
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      activate,
    ),
    progress,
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
      ? [{ Name: "Default backup", Retention: state.Retention }, ...plans]
      : plans;
    const lines = rules.map(({ Name, Retention: r }) =>
      el(
        "p",
        "",
        Name +
          " · last " +
          r.Last +
          " · daily " +
          r.Daily +
          " · weekly " +
          r.Weekly +
          " · monthly " +
          r.Monthly,
      ),
    );
    const resume = btn(
      "Resume automatic expiry",
      async () => {
        await api("resumeExpiry", { ID: target, AcknowledgeMissingPins: acknowledge.checked }, target);
        $("dialog").close();
        await load(target);
        notice("The saved retention rules are active.");
      },
      "primary",
    );
    resume.disabled = unmatched > 0;
    acknowledge.onchange = () => {
      resume.disabled = !acknowledge.checked;
    };
    modal(
      "Review automatic expiry",
      el(
        "p",
        "",
        target + " · " + count + (count === 1 ? " protected recovery point" : " protected recovery points"),
      ),
      ...(unmatched
        ? [
            el(
              "p",
              "bad",
              "The catalogue could not match " +
                unmatched +
                " saved protection records. Verify the affected backups and protect their current copies first.",
            ),
            el("label", "restore-option", acknowledge, "I have reviewed the unmatched protections."),
          ]
        : []),
      ...lines,
      el(
        "p",
        "",
        rules.length
          ? "Check for changes made since the vault backup. The next successful capture can permanently remove unprotected recovery points outside these rules."
          : "No expiry limits are configured. Removing the hold allows future retention rules to take effect.",
      ),
      div(
        "actions",
        btn("Keep suspended", () => $("dialog").close()),
        resume,
      ),
    );
  };
  return div(
    "recovery-notice",
    div(
      "grow",
      el("strong", "", "Automatic expiry suspended"),
      el("small", "", "Check protection flags and retention after recovery."),
    ),
    btn("Review expiry", review),
  );
}

async function vaultView() {
  const seq = revision;
  head(
    "Recovery vault",
    "Server-wide protection for account keys, jobs and recovery settings.",
    btn("Refresh", () => load()),
  );
  const { Vault: v } = await api("vaultStatus");
  if (seq !== revision || tab !== "vault") return;
  if (!v.Configured) {
    empty(
      "No recovery vault linked",
      "Use the server command line to initialise a separate encrypted repository, then link it with the vault schedule command. Keep a separate copy of the recovery password off site.",
    );
    return;
  }
  const running = ["Running", "Queued"].includes(v.Status);
  const clock = el("input", "");
  clock.type = "time";
  clock.value = v.Schedule;
  const run = btn(
    "Back up now",
    async () => {
      await api("vaultBackup");
      await load();
      notice();
    },
    "primary",
  );
  const save = btn("Save schedule", async () => {
    if (!clock.reportValidity()) return;
    await api("vaultSchedule", { Schedule: clock.value });
    await load();
    notice(clock.value ? "Daily vault backup scheduled." : "Automatic vault backups are off.");
  });
  run.disabled = save.disabled = clock.disabled = running;
  const clear = btn(
    "Clear",
    () => {
      clock.value = "";
    },
    "link",
  );
  clear.disabled = running;
  $("view").append(
    div(
      "panel summary",
      metric("Latest run", v.Status, "activity"),
      metric("Last attempt", when(v.LastAttempt), "history"),
      metric("Last verified here", when(v.LastSuccess), "lock"),
    ),
    div(
      "panel settings recovery-review",
      el("h2", "", "Configuration backup"),
      el(
        "p",
        "",
        "This saves keys, destinations, schedules, access settings, notes and protection flags. Account data stays in its own repositories.",
      ),
      el(
        "p",
        "",
        "Keep the vault password and SSH credentials off site. They are required to recover a replacement host.",
      ),
      run,
    ),
    div(
      "panel settings recovery-review",
      el("h2", "", "Daily schedule"),
      div("actions", el("label", "", "Start time (UTC)", clock), clear),
      el("p", "", "Clear the time for manual backups only. A missed run can start later the same day."),
      save,
    ),
  );
  if (running) renderLater();
}
