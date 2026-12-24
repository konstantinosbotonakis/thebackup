function mailboxLimits(box) {
  const limits = [];
  if (box.Login) limits.push("Sign-in suspended");
  if (box.Incoming) limits.push("Incoming mail blocked");
  if (box.Outgoing) limits.push("Outgoing mail blocked");
  if (box.Held) limits.push("Outgoing mail held");
  return limits.join(" · ") || "No mail restrictions";
}

async function mailboxSettings(point) {
  const seq = ++browseID;
  modal("Mailbox settings", el("p", "", "Checking addresses and quotas…"));
  const { Mailbox } = await api("mailboxReview", { ID: point.ID });
  if (seq !== browseID || !$("dialog").open) return;
  const items = Mailbox.Accounts || [];
  const context = () => el("p", "ftp-context mailbox-private", active.Name + " · " + when(point.Time));
  if (!items.length) {
    modal("Mailbox settings", context(), el("p", "", "This backup contains no individual email accounts."));
    return;
  }
  const query = el("input", "");
  query.type = "search";
  query.placeholder = "Find an email address";
  query.setAttribute("aria-label", query.placeholder);
  const list = div("ftp-list");
  const count = el("span", "muted");
  count.setAttribute("role", "status");
  const quota = (n) => (n === 0 ? "Unlimited" : n.toLocaleString() + " MiB");
  let limit = 50;
  function draw() {
    const filter = query.value.trim().toLowerCase();
    const matches = items.filter((entry) => entry.Saved.Address.includes(filter));
    const rows = document.createDocumentFragment();
    for (const entry of matches.slice(0, limit)) {
      const { Saved, Current, Issue } = entry;
      const details = div(
        "grow ftp-context",
        el("strong", "", Saved.Address),
        el(
          "small",
          "",
          (Current ? quota(Current.QuotaMB) + " now" : "Address missing") +
            " · " +
            quota(Saved.QuotaMB) +
            " saved",
        ),
        el("small", "", mailboxLimits(Current || Saved)),
        ...(Issue ? [el("small", "", Issue)] : []),
      );
      const row = div("row", details);
      if (!Issue) {
        const review = btn("Review", () => confirm(entry), "", "arrow");
        review.setAttribute("aria-label", "Review " + Saved.Address);
        row.append(review);
      }
      rows.append(row);
    }
    count.textContent = Math.min(limit, matches.length) + " of " + matches.length;
    if (!matches.length) rows.append(el("p", "muted", "No address matches this search."));
    if (limit < matches.length)
      rows.append(
        btn("Show more", () => {
          const index = limit;
          limit += 50;
          draw();
          list.children[index].tabIndex = -1;
          list.children[index].focus();
        }),
      );
    list.replaceChildren(rows);
  }
  function show() {
    modal(
      "Mailbox settings",
      context(),
      el(
        "p",
        "",
        "Recreate a missing address or restore its quota. Use Email to recover messages separately.",
      ),
      div("ftp-search", query, count),
      list,
    );
    draw();
  }
  function confirm({ Saved, Current, Revision }) {
    const create = !Current;
    const ack = el("input", "");
    ack.type = "checkbox";
    const save = btn(
      create ? "Recreate mailbox" : "Restore quota",
      () =>
        submit("restoreMailbox", {
          ID: point.ID,
          Target: Saved.Address,
          Mailbox: { Revision, Confirm: true },
        }),
      "primary",
      "mail",
    );
    save.disabled = true;
    ack.onchange = () => {
      save.disabled = !ack.checked;
    };
    modal(
      create ? "Recreate mailbox?" : "Restore mailbox quota?",
      el("p", "ftp-context mailbox-private", Saved.Address),
      div(
        "ftp-compare",
        div(
          "ftp-column",
          el("small", "", "Current"),
          el("strong", "", create ? "Address missing" : quota(Current.QuotaMB)),
        ),
        div("ftp-column", el("small", "", "After restore"), el("strong", "", quota(Saved.QuotaMB))),
      ),
      el("p", "", mailboxLimits(Current || Saved)),
      el(
        "p",
        "",
        create
          ? "This address can receive new mail immediately. Set a new password in cPanel → Email Accounts. TheBackup sends no welcome email."
          : "The current password, restrictions and messages stay in place.",
      ),
      el(
        "p",
        "muted",
        create
          ? "This creates an empty mailbox. To remove it, use Email Accounts in cPanel."
          : "You can undo this change in Activity for up to 24 hours if the mailbox settings stay the same.",
      ),
      el(
        "label",
        "restore-option ftp-check",
        ack,
        create ? "I approve creating this address." : "I approve this quota change.",
      ),
      div("actions ftp-actions", btn("Go back", show), save),
    );
  }
  query.oninput = () => {
    limit = 50;
    draw();
    list.scrollTop = 0;
  };
  show();
}

async function prepareRecreated(job) {
  const seq = ++browseID;
  modal("Recover messages", el("p", "", "Checking this backup for messages…"));
  const { Mailboxes = [] } = await api("mailboxes", { ID: job.Point });
  if (seq !== browseID || !$("dialog").open) return;
  if (!Mailboxes.includes(job.Target)) {
    modal("Recover messages", el("p", "", "This backup has no mail folder for this address."));
    return;
  }
  const [user, domain] = job.Target.split("@");
  return submit("prepareMail", { ID: job.Point, Path: "homedir/mail/" + domain + "/" + user });
}

function mailboxResult(job) {
  if (job.State !== "Completed") return el("small", "", job.Target);
  return el(
    "small",
    job.MailboxCreated ? "ftp-reset" : "ok",
    job.Target +
      " · " +
      (job.MailboxCreated
        ? "Address and quota verified. Set a new password in cPanel → Email Accounts."
        : "Quota verified.") +
      (job.CanUndo ? " Undo until " + when(new Date(Date.parse(job.Finished) + 86400000).toISOString()) : ""),
  );
}

function undoMailbox(job) {
  modal(
    "Undo quota change?",
    el("p", "ftp-context mailbox-private", job.Target + " · " + when(job.Finished)),
    el(
      "p",
      "",
      "Restore the previous quota. Undo stops if the settings have changed or the mailbox now needs more space.",
    ),
    div(
      "actions ftp-actions",
      btn("Cancel", () => $("dialog").close()),
      btn("Undo quota change", () => submit("undoMailbox", { ID: job.ID }), "primary", "history"),
    ),
  );
}
