function accountConfirmation(account, label, run, extra) {
  const name = el("input", "");
  name.type = "text";
  name.autocomplete = "off";
  name.spellcheck = false;
  const confirm = btn(label, run, "primary");
  const check = el("input", "");
  check.type = "checkbox";
  function update() {
    confirm.disabled = name.value !== account || (extra && !check.checked);
  }
  name.oninput = check.onchange = update;
  update();
  return div(
    "creation-confirm",
    ...(extra ? [el("label", "condition-check", check, extra)] : []),
    el("label", "mail-field", "Type " + account + " to confirm", name),
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      confirm,
    ),
  );
}

function missingAccountNotice(account, Approval) {
  const review = () =>
    modal(
      "Place " + account + " on hold?",
      el(
        "p",
        "",
        "This pauses schedules, automatic expiry and access to backup history. It also removes the former reseller’s access. Recovery points stay in storage.",
      ),
      el(
        "p",
        "",
        "Afterwards you can create the missing account from a full backup or review an account created in WHM.",
      ),
      accountConfirmation(account, "Place on hold", async () => {
        await api("holdMissing", { Approval, Confirmation: account }, account);
        $("dialog").close();
        await load(account, "history");
      }),
    );
  return div(
    "panel recovery-notice",
    div(
      "grow",
      el("strong", "", "Hosting account missing"),
      el(
        "p",
        "",
        "Place " + account + " on hold to begin recovery. Check that the account was not renamed or moved.",
      ),
    ),
    btn("Start recovery", review, "primary", "history"),
  );
}

function recoveryStatus(job) {
  const live = inProgress(job) || job.Hooks?.some((run) => ["Waiting", "Running"].includes(run.Status));
  const title = job.Paused
    ? "Paused"
    : job.State === "Review"
      ? "Review required"
      : job.Unconfirmed
        ? "Check the transfer"
        : job.State;
  const text = div(
    "creation-status",
    el("strong", "", title + " · " + (job.Target || "Primary storage")),
    el("p", "muted", when(job.Created) + " · Point " + job.Point.slice(0, 12)),
    ...jobProgress(job),
    ...(job.Conditions ? [conditionReceipt(job)] : []),
  );
  text.setAttribute("role", "status");
  if (live) {
    text.append(btn("View queue", () => load(active.Name, "queue")));
    renderLater();
  }
  return { live, text };
}

function selectAccountBackup(info) {
  const source = el("select", "");
  source.append(new Option("Primary storage", ""));
  for (const label of info.Copies || []) source.append(new Option("Secondary · " + label, label));
  const results = div("creation-results");
  results.setAttribute("aria-live", "polite");
  const search = btn(
    "Find full backups",
    async () => {
      const seq = revision,
        Target = source.value;
      results.replaceChildren(el("p", "muted", "Checking the repository and reading its recovery points…"));
      try {
        const { AccountPoints: catalog } = await api("accountPoints", { Target }, info.Name);
        if (seq !== revision || Target !== source.value) return;
        const points = catalog.Points || [];
        results.replaceChildren();
        if (catalog.Skipped)
          results.append(
            el(
              "p",
              "muted",
              catalog.Skipped +
                (catalog.Skipped === 1
                  ? " partial or incomplete backup excluded."
                  : " partial or incomplete backups excluded."),
            ),
          );
        if (!points.length) {
          results.append(el("p", "", "No full account backups are available here. Check another source."));
          return;
        }
        const point = el("select", "");
        for (const p of points) point.append(new Option(when(p.Time) + " · " + p.ID.slice(0, 8), p.ID));
        const details = el("small", "");
        const selected = () => points[point.selectedIndex];
        point.onchange = () => {
          const p = selected();
          details.textContent = backupFormat(p.Format) + " · " + bytes(p.Bytes) + " before compression";
        };
        point.onchange();
        results.append(
          el("label", "mail-field", "Recovery point", point),
          details,
          btn("Review recovery", () => confirmAccountBackup(info, Target, selected()), "primary", "history"),
        );
      } catch (error) {
        if (seq === revision && Target === source.value)
          results.replaceChildren(el("p", "bad", error.message));
      }
    },
    "",
    "storage",
  );
  source.onchange = () => results.replaceChildren();
  return div(
    "creation-source",
    el("h3", "", "Create from a full backup"),
    el(
      "p",
      "",
      "The account must be absent in both WHM and Linux. A remaining home directory or suspension record stops recovery.",
    ),
    el("label", "mail-field", "Backup source", source),
    search,
    results,
  );
}

function confirmAccountBackup(info, Target, p) {
  const previous = info.LastCreation;
  modal(
    "Create " + info.Name + " from backup?",
    el("p", "", when(p.Time) + " · " + (Target || "Primary storage") + " · " + bytes(p.Bytes)),
    el("code", "condition-target", p.ID),
    el(
      "p",
      "",
      "Use only a trusted backup. cPanel’s restricted restore can skip components, including addon and parked domains. It cannot guarantee that an archive is safe.",
    ),
    el(
      "p",
      "",
      "This can restore live website, database, mail and DNS data. You cannot cancel once cPanel starts creating the account.",
    ),
    el("p", "", "Access to TheBackup stays on hold until you verify the transfer and activate the account."),
    accountConfirmation(
      info.Name,
      "Queue account recovery",
      () =>
        submit("restoreMissing", {
          Target,
          ID: p.ID,
          Approval: p.Approval,
          Confirmation: info.Name,
          Reviewed: previous?.ID || "",
        }),
      previous?.Unconfirmed
        ? "I checked cPanel and confirmed the previous transfer has stopped. Remove its staged package when I queue this request."
        : "",
    ),
  );
}
